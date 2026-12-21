package index

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/graph"
	"github.com/memtwig/memtwig/internal/vecindex"
)

// quantizerSeed is the fixed rotation seed ("memtwig" in ASCII) so codes are
// reproducible from the Markdown vaults alone.
const quantizerSeed uint64 = 0x6d656d74776967

// HotState is an immutable snapshot of the in-RAM retrieval structures.
type HotState struct {
	Gen     int64
	Plane   *vecindex.HotPlane // nil when no live chunk has a vector
	Graph   *GraphIndex        // never nil (may be empty)
	BuiltAt time.Time
}

// GraphIndex is the CSR graph plus document/tag/entity lookup tables. Node keys are
// vault-qualified, so links never resolve across vaults.
type GraphIndex struct {
	CSR      *graph.CSR
	NodeDoc  []int64 // node -> document id (0 for tag nodes)
	DocNode  map[int64]int32
	tagNode  map[string]int32   // vault \x00 tag
	entities map[string][]int32 // vault \x00 lower(title or stem)
}

// TagNode returns the node of a tag in a vault.
func (g *GraphIndex) TagNode(vault, tag string) (int32, bool) {
	if g == nil {
		return 0, false
	}
	n, ok := g.tagNode[vault+"\x00"+strings.ToLower(tag)]
	return n, ok
}

// EntityNodes returns document nodes whose title or file stem equals name (case-folded).
func (g *GraphIndex) EntityNodes(vault, name string) []int32 {
	if g == nil {
		return nil
	}
	return g.entities[vault+"\x00"+strings.ToLower(strings.TrimSpace(name))]
}

// Hot returns the current hot snapshot, rebuilding it when the DB data
// generation moved (local re-index, deletes, or external vector writers).
func (s *Store) Hot(ctx context.Context) *HotState {
	cur := s.hot.Load()
	gen, err := s.DataGenerationErr(ctx)
	if err != nil {
		if cur != nil {
			return cur
		}
		return &HotState{BuiltAt: time.Now(), Graph: &GraphIndex{CSR: graph.NewBuilder().Build(), DocNode: map[int64]int32{}}}
	}
	if cur != nil && cur.Gen == gen {
		return cur
	}
	s.hotMu.Lock()
	defer s.hotMu.Unlock()
	cur = s.hot.Load()
	gen, err = s.DataGenerationErr(ctx)
	if err != nil {
		if cur != nil {
			return cur
		}
		return &HotState{BuiltAt: time.Now(), Graph: &GraphIndex{CSR: graph.NewBuilder().Build(), DocNode: map[int64]int32{}}}
	}
	if cur != nil && cur.Gen == gen {
		return cur
	}
	hs := &HotState{Gen: gen, BuiltAt: time.Now()}
	plane, pErr := s.buildPlane(ctx)
	gr, gErr := s.buildGraph(ctx)
	hs.Plane = plane
	hs.Graph = gr
	if hs.Graph == nil {
		hs.Graph = &GraphIndex{CSR: graph.NewBuilder().Build(), DocNode: map[int64]int32{}}
	}
	// Never poison the shared cache with a failed or cancelled build.
	if pErr == nil && gErr == nil && ctx.Err() == nil {
		s.hot.Store(hs)
	} else if cur != nil {
		return cur
	}
	return hs
}

// InvalidateHot drops the cached snapshot (next Hot call rebuilds).
func (s *Store) InvalidateHot() { s.hot.Store(nil) }

type quantMeta struct {
	Dim      int    `json:"dim"`
	Seed     uint64 `json:"seed"`
	N        int    `json:"n"`
	Centroid string `json:"centroid"` // base64 little-endian float32
}

func (s *Store) loadQuantizer() *vecindex.Quantizer {
	raw := s.Meta("rabitq_quantizer")
	if raw == "" {
		return nil
	}
	var m quantMeta
	if json.Unmarshal([]byte(raw), &m) != nil {
		return nil
	}
	cb, err := base64.StdEncoding.DecodeString(m.Centroid)
	if err != nil {
		return nil
	}
	c := DecodeFloat32s(cb)
	if len(c) != m.Dim {
		return nil
	}
	q, err := vecindex.NewQuantizer(m.Dim, m.Seed, c)
	if err != nil {
		return nil
	}
	return q
}

func (s *Store) quantizerN() int {
	var m quantMeta
	_ = json.Unmarshal([]byte(s.Meta("rabitq_quantizer")), &m)
	return m.N
}

type vecRow struct {
	id, doc  int64
	vault    string
	flags    uint8
	sq8      []byte
	scale    float64
	f32      []byte
	code     []byte
	sqNorm   float64
	sumLvl   float64
	invCorr  float64
	codesBuf []int8
}

func (r *vecRow) entry() vecindex.Entry {
	e := vecindex.Entry{ChunkID: r.id, DocID: r.doc, Vault: r.vault, Flags: r.flags}
	if len(r.sq8) > 0 {
		e.SQ8 = vecindex.BytesToCodes(r.sq8)
		e.SQ8Scale = float32(r.scale)
	} else {
		e.Vec = DecodeFloat32s(r.f32)
	}
	return e
}

const liveVecQuery = `SELECT c.id, c.doc_id, c.vault_id, c.is_superseded, c.emb_sq8, c.emb_sq8_scale, c.embedding, c.rabitq_code, c.rabitq_sq_norm, c.rabitq_sum_lvl, c.rabitq_inv_corr
	FROM chunks c JOIN documents d ON d.id = c.doc_id
	WHERE d.is_archived = 0 AND (c.emb_sq8 IS NOT NULL OR c.embedding IS NOT NULL)
	ORDER BY c.id`

func (s *Store) buildPlane(ctx context.Context) (*vecindex.HotPlane, error) {
	q := s.loadQuantizer() // before opening rows: callers may cap the pool at 1 connection
	rows, err := s.DB.QueryContext(ctx, liveVecQuery)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []vecindex.Entry
	for rows.Next() {
		var r vecRow
		var sup int
		if err := rows.Scan(&r.id, &r.doc, &r.vault, &sup, &r.sq8, &r.scale, &r.f32, &r.code, &r.sqNorm, &r.sumLvl, &r.invCorr); err != nil {
			continue
		}
		if sup != 0 {
			r.flags |= vecindex.FlagSuperseded
		}
		e := r.entry()
		if len(e.SQ8) == 0 && len(e.Vec) == 0 {
			continue
		}
		if q != nil && len(r.code) > 0 && len(r.sq8) == q.Dim {
			if planes := vecindex.UnmarshalPlanes(r.code); len(planes) == q.CodeWords() {
				e.Code = &vecindex.Code{Planes: planes, SqNorm: float32(r.sqNorm), SumLvl: float32(r.sumLvl), InvCorr: float32(r.invCorr)}
			}
		}
		entries = append(entries, e)
	}
	if len(entries) == 0 {
		return nil, rows.Err()
	}
	return vecindex.Build(entries, q, quantizerSeed)
}

// refreshCodes persists the quantizer (centroid over live unit vectors; rebuilt
// when the corpus doubled or the embedding space changed) and backfills SQ8 +
// RaBitQ codes for rows lacking them (e.g. float32 written by the cloud worker).
func (s *Store) refreshCodes(ctx context.Context, reset bool, expectedDim int) error {
	if expectedDim > 0 {
		// Vectors left over from another model (wrong width) can never be searched with
		// the current query embeddings; drop them so the quantizer is built only from
		// consistent rows (those chunks fall back to BM25 until re-embedded).
		if _, err := s.DB.ExecContext(ctx, `UPDATE chunks SET embedding = NULL, emb_sq8 = NULL, emb_sq8_scale = 0,
			rabitq_code = NULL, rabitq_sq_norm = 0, rabitq_sum_lvl = 0, rabitq_inv_corr = 0
			WHERE (emb_sq8 IS NOT NULL AND LENGTH(emb_sq8) != ?) OR (emb_sq8 IS NULL AND embedding IS NOT NULL AND LENGTH(embedding)/4 != ?)`, expectedDim, expectedDim); err != nil {
			return err
		}
	}
	var n, dim int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(COALESCE(LENGTH(c.emb_sq8), LENGTH(c.embedding)/4)), 0) FROM chunks c JOIN documents d ON d.id = c.doc_id
		WHERE d.is_archived = 0 AND (c.emb_sq8 IS NOT NULL OR c.embedding IS NOT NULL)`).Scan(&n, &dim); err != nil {
		return err
	}
	if expectedDim > 0 && n > 0 {
		dim = expectedDim
	}
	q := s.loadQuantizer()
	if n == 0 {
		if q != nil && (reset || (expectedDim > 0 && q.Dim != expectedDim)) {
			_, err := s.DB.ExecContext(ctx, `DELETE FROM index_meta WHERE key = 'rabitq_quantizer'`)
			return err
		}
		return nil
	}
	if q == nil || reset || q.Dim != dim || n > 2*s.quantizerN()+16 {
		// Recompute the centroid from all live unit vectors of the majority dimension.
		rows, err := s.DB.QueryContext(ctx, liveVecQuery)
		if err != nil {
			return err
		}
		sum := make([]float64, dim)
		cnt := 0
		for rows.Next() {
			var r vecRow
			var sup int
			if rows.Scan(&r.id, &r.doc, &r.vault, &sup, &r.sq8, &r.scale, &r.f32, &r.code, &r.sqNorm, &r.sumLvl, &r.invCorr) != nil {
				continue
			}
			v := rowUnit(&r)
			if len(v) != dim {
				continue
			}
			for i, x := range v {
				sum[i] += float64(x)
			}
			cnt++
		}
		rows.Close()
		if cnt == 0 {
			return nil
		}
		c := make([]float32, dim)
		for i := range c {
			c[i] = float32(sum[i] / float64(cnt))
		}
		nq, err := vecindex.NewQuantizer(dim, quantizerSeed, c)
		if err != nil {
			return err
		}
		meta, _ := json.Marshal(quantMeta{Dim: dim, Seed: quantizerSeed, N: cnt, Centroid: base64.StdEncoding.EncodeToString(EncodeFloat32s(c))})
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if err := s.setMeta(tx, "rabitq_quantizer", string(meta)); err != nil {
			tx.Rollback()
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE chunks SET rabitq_code = NULL WHERE rabitq_code IS NOT NULL`); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		q = nq
	}
	return s.backfillCodes(ctx, q)
}

func rowUnit(r *vecRow) []float32 {
	var v []float32
	if len(r.sq8) > 0 {
		v = vecindex.DecodeSQ8(vecindex.BytesToCodes(r.sq8), float32(r.scale))
	} else {
		v = DecodeFloat32s(r.f32)
	}
	var ss float64
	for _, x := range v {
		ss += float64(x) * float64(x)
	}
	if ss == 0 {
		return v
	}
	inv := float32(1 / sqrt(ss))
	for i := range v {
		v[i] *= inv
	}
	return v
}

func (s *Store) backfillCodes(ctx context.Context, q *vecindex.Quantizer) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, emb_sq8, emb_sq8_scale, embedding FROM chunks
		WHERE rabitq_code IS NULL AND (emb_sq8 IS NOT NULL OR embedding IS NOT NULL)`)
	if err != nil {
		return err
	}
	type upd struct {
		id    int64
		sq    []byte
		scale float32
		setSQ bool
		code  vecindex.Code
		ok    bool
	}
	var ups []upd
	for rows.Next() {
		var id int64
		var sq, f32 []byte
		var scale float64
		if rows.Scan(&id, &sq, &scale, &f32) != nil {
			continue
		}
		u := upd{id: id}
		var codes []int8
		if len(sq) > 0 {
			codes, u.scale = vecindex.BytesToCodes(sq), float32(scale)
		} else if v := DecodeFloat32s(f32); len(v) > 0 {
			codes, u.scale = vecindex.EncodeSQ8(v)
			u.sq, u.setSQ = vecindex.CodesToBytes(codes), true
		}
		if len(codes) == q.Dim {
			u.code, u.ok = q.EncodeSQ8Unit(codes, u.scale), true
		}
		if u.ok || u.setSQ {
			ups = append(ups, u)
		}
	}
	rows.Close()
	if len(ups) == 0 {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, u := range ups {
		if u.setSQ {
			if _, err := tx.ExecContext(ctx, `UPDATE chunks SET emb_sq8 = ?, emb_sq8_scale = ? WHERE id = ?`, u.sq, float64(u.scale), u.id); err != nil {
				return err
			}
		}
		if u.ok {
			if _, err := tx.ExecContext(ctx, `UPDATE chunks SET rabitq_code = ?, rabitq_sq_norm = ?, rabitq_sum_lvl = ?, rabitq_inv_corr = ? WHERE id = ?`,
				vecindex.MarshalPlanes(u.code.Planes), float64(u.code.SqNorm), float64(u.code.SumLvl), float64(u.code.InvCorr), u.id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

type docInfo struct {
	id       int64
	vault    string
	rel      string
	title    string
	archived bool
}

func (s *Store) buildGraph(ctx context.Context) (*GraphIndex, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, vault_id, rel_path, title, is_archived FROM documents ORDER BY vault_id, rel_path`)
	if err != nil {
		return nil, err
	}
	var docs []docInfo
	for rows.Next() {
		var d docInfo
		var arch int
		if rows.Scan(&d.id, &d.vault, &d.rel, &d.title, &arch) == nil {
			d.archived = arch != 0
			docs = append(docs, d)
		}
	}
	rows.Close()
	b := graph.NewBuilder()
	gi := &GraphIndex{DocNode: map[int64]int32{}, tagNode: map[string]int32{}, entities: map[string][]int32{}}
	byRel := map[string]int32{}
	byName := map[string][]int32{} // vault \x00 stem|title -> doc nodes (live first)
	for _, d := range docs {
		n := b.Node(d.vault + "\x00doc:" + d.rel)
		gi.DocNode[d.id] = n
		byRel[d.vault+"\x00"+d.rel] = n
		for _, nm := range []string{graph.Stem(d.rel), strings.ToLower(strings.TrimSpace(d.title))} {
			if nm == "" {
				continue
			}
			k := d.vault + "\x00" + nm
			if !containsNode(byName[k], n) {
				if d.archived {
					byName[k] = append(byName[k], n)
				} else {
					byName[k] = append([]int32{n}, byName[k]...)
				}
			}
		}
	}
	gi.entities = byName

	type rawEdge struct {
		vault, src, dst, kind string
		weight                float32
	}
	erows, err := s.DB.QueryContext(ctx, `SELECT e.vault_id, sn.node_key, dn.node_key, e.kind, e.weight
		FROM graph_edges e JOIN graph_nodes sn ON sn.id = e.src_id JOIN graph_nodes dn ON dn.id = e.dst_id
		ORDER BY e.vault_id, sn.node_key, dn.node_key, e.kind`)
	if err != nil {
		return nil, err
	}
	var edges []rawEdge
	tagDeg := map[string]int{}
	for erows.Next() {
		var e rawEdge
		var w float64
		if erows.Scan(&e.vault, &e.src, &e.dst, &e.kind, &w) == nil {
			e.weight = float32(w)
			edges = append(edges, e)
			if strings.HasPrefix(e.dst, "tag:") {
				tagDeg[e.vault+"\x00"+e.dst]++
			}
		}
	}
	erows.Close()
	tagKeys := make([]string, 0, len(tagDeg))
	for k := range tagDeg {
		tagKeys = append(tagKeys, k)
	}
	sort.Strings(tagKeys)
	for _, k := range tagKeys {
		n := b.Node(k)
		parts := strings.SplitN(k, "\x00", 2)
		gi.tagNode[parts[0]+"\x00"+strings.TrimPrefix(parts[1], "tag:")] = n
	}
	for _, e := range edges {
		src, ok := byRel[e.vault+"\x00"+strings.TrimPrefix(e.src, "doc:")]
		if !ok {
			continue
		}
		var dst int32
		switch {
		case strings.HasPrefix(e.dst, "doc:"):
			if dst, ok = byRel[e.vault+"\x00"+strings.TrimPrefix(e.dst, "doc:")]; !ok {
				continue
			}
		case strings.HasPrefix(e.dst, "wiki:"):
			cands := byName[e.vault+"\x00"+strings.TrimPrefix(e.dst, "wiki:")]
			if len(cands) == 0 {
				continue
			}
			dst = cands[0]
		case strings.HasPrefix(e.dst, "tag:"):
			dst = gi.tagNode[e.vault+"\x00"+strings.TrimPrefix(e.dst, "tag:")]
			b.AddEdge(src, dst, e.kind, graph.TagWeight(tagDeg[e.vault+"\x00"+e.dst]))
			continue
		default:
			continue
		}
		b.AddEdge(src, dst, e.kind, 0)
	}
	gi.CSR = b.Build()
	gi.NodeDoc = make([]int64, gi.CSR.NumNodes())
	for id, n := range gi.DocNode {
		gi.NodeDoc[n] = id
	}
	return gi, nil
}

func containsNode(xs []int32, n int32) bool {
	for _, x := range xs {
		if x == n {
			return true
		}
	}
	return false
}

// vectorDimMismatch reports whether the index holds anything that disagrees with
// expectedDim: live chunk vectors or a persisted RaBitQ quantizer of another width.
func (s *Store) vectorDimMismatch(ctx context.Context, expectedDim int, q *vecindex.Quantizer) bool {
	if q != nil && q.Dim != expectedDim {
		return true
	}
	var bad int
	_ = s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chunks
		WHERE (emb_sq8 IS NOT NULL AND LENGTH(emb_sq8) != ?) OR (emb_sq8 IS NULL AND embedding IS NOT NULL AND LENGTH(embedding)/4 != ?))`, expectedDim, expectedDim).Scan(&bad)
	return bad == 1
}
