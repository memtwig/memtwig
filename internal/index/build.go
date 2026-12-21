package index

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/embed"
	"github.com/memtwig/memtwig/internal/graph"
	"github.com/memtwig/memtwig/internal/vault"
	"github.com/memtwig/memtwig/internal/vecindex"
)

// EmbedBatchSize is the number of cache-miss chunks sent per provider call.
const EmbedBatchSize = 32

// maxConsecutiveEmbedFailures stops calling a provider that is clearly down for
// the rest of one pass (chunks stay BM25/graph-only and are retried next pass).
const maxConsecutiveEmbedFailures = 3

type prevDoc struct {
	id  int64
	sha string
}

// RebuildOrUpdate indexes all vaults in cfg incrementally (or fully when full=true
// or the embedding signature changed). Unchanged notes are skipped by sha256;
// changed notes reuse vectors from the previous version (same chunk hash) and the
// content-addressed embedding_cache, so only genuinely new chunk text is embedded.
func (s *Store) RebuildOrUpdate(ctx context.Context, cfg *config.Config, full bool) (Stats, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	stats := Stats{}
	embedSig := embed.Signature(cfg.Embeddings.Provider, cfg.Embeddings.Model, cfg.Embeddings.Dimensions)
	prov := embed.New(cfg.Embeddings)
	useEmbed := prov.Name() != "none"
	// expectedDim is the vector width the configured model must produce (0 = not
	// enforced, i.e. embeddings disabled). Every stored vector, cache row and
	// quantizer has to agree with it; anything else is a leftover of another model.
	expectedDim := 0
	if useEmbed && cfg.Embeddings.Dimensions > 0 {
		expectedDim = cfg.Embeddings.Dimensions
	}
	quant := s.loadQuantizer()
	// embed_signature is only committed at the very end of a clean pass (see below):
	// an interrupted or partially failed switch keeps prev != embedSig, so the next
	// pass redoes the whole switch instead of trusting half-converted data.
	sigChanged := false
	if prev := s.Meta("embed_signature"); prev != embedSig {
		full = true
		sigChanged = prev != ""
	}
	// Self-heal: vectors, cache rows or a quantizer of the wrong width (poisoned by an
	// older build that committed the signature early) force the same path as a switch.
	if expectedDim > 0 {
		if !sigChanged && s.vectorDimMismatch(ctx, expectedDim, quant) {
			full, sigChanged = true, true
		}
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM embedding_cache WHERE embed_sig = ? AND dim != ?`, embedSig, expectedDim); err != nil {
			return stats, err
		}
	}
	// A chunk-format change (what text enters chunks/FTS5/embeddings) must re-chunk
	// every note even when its file sha256 is unchanged; vectors still come from
	// carry-over and embedding_cache wherever the chunk hash is stable.
	formatChanged := s.Meta("chunk_format") != ChunkFormat
	if formatChanged {
		full = true
	}
	chunkChars := cfg.Retrieval.ChunkChars
	if chunkChars <= 0 {
		chunkChars = DefaultChunkChars
	}
	today := time.Now().UTC().Format("2006-01-02")
	now := time.Now().UTC().Format(time.RFC3339)
	embedFailures := 0

	for name, vc := range cfg.Vaults {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		root := config.ExpandHome(vc.Path)
		if _, err := os.Stat(root); err != nil {
			continue
		}
		stats.Vaults++
		live, err := vault.WalkNotes(name, root)
		if err != nil {
			return stats, err
		}
		archived, _ := WalkArchives(name, root)

		existing := map[string]prevDoc{}
		rows, err := s.DB.QueryContext(ctx, `SELECT id, rel_path, sha256 FROM documents WHERE vault_id = ?`, name)
		if err != nil {
			return stats, err
		}
		for rows.Next() {
			var p prevDoc
			var rel string
			if err := rows.Scan(&p.id, &rel, &p.sha); err == nil {
				existing[rel] = p
			}
		}
		rows.Close()

		// Identify live documents that still have NULL embeddings (e.g. from a prior
		// transient provider outage) so steady-state incremental passes self-heal.
		var missingEmb map[int64]bool
		if useEmbed && !full {
			missingEmb = s.docsMissingEmbeddings(ctx, name)
		}

		seen := map[string]bool{}
		var changed []docRecord
		collect := func(notes []vault.Note, isArchive bool) {
			for _, n := range notes {
				if seen[n.RelPath] {
					continue
				}
				seen[n.RelPath] = true
				if p, ok := existing[n.RelPath]; ok && !full && p.sha == n.SHA256 && (isArchive || !missingEmb[p.id]) {
					stats.Skipped++
					continue
				}
				changed = append(changed, buildDocRecord(name, n, isArchive, chunkChars, today))
			}
		}
		collect(live, false)
		collect(archived, true)

		// Episodic logs: one synthetic document per scope (one chunk per
		// active episode) flows through the same FTS5/embeddings pipeline
		// as notes; the episodes/episode_nodes tables are synced below.
		episodeDatas, err := loadVaultEpisodes(name, root)
		if err != nil {
			return stats, err
		}
		for i := range episodeDatas {
			if episodeDatas[i].doc == nil {
				continue
			}
			d := episodeDatas[i].doc
			rel := d.note.RelPath
			if seen[rel] {
				continue
			}
			seen[rel] = true
			if p, ok := existing[rel]; ok && !full && p.sha == d.note.SHA256 && !missingEmb[p.id] {
				stats.Skipped++
				continue
			}
			changed = append(changed, *d)
		}

		// Resolve vectors outside the write transaction (HTTP calls must not hold locks).
		hits, fresh := map[string]bool{}, map[string]bool{}
		if !sigChanged {
			s.carryOver(ctx, changed, existing, expectedDim)
		}
		if useEmbed {
			s.cacheLookup(ctx, embedSig, changed, hits, expectedDim)
			var pending []*chunkRecord
			var pendingTitle []string
			for i := range changed {
				if changed[i].archived {
					continue // cold partition: FTS + graph only, never embedded
				}
				for j := range changed[i].chunks {
					c := &changed[i].chunks[j]
					if c.vec == nil {
						pending = append(pending, c)
						pendingTitle = append(pendingTitle, changed[i].note.Title)
					}
				}
			}
			for start := 0; start < len(pending) && embedFailures < maxConsecutiveEmbedFailures; start += EmbedBatchSize {
				end := min(start+EmbedBatchSize, len(pending))
				docs := make([]embed.EmbedDoc, end-start)
				for k := start; k < end; k++ {
					docs[k-start] = embed.EmbedDoc{Title: pendingTitle[k], Text: pending[k].embedText}
				}
				stats.EmbedCalls++
				vecs, err := embed.EmbedDocuments(ctx, prov, docs)
				if err != nil || len(vecs) != len(docs) {
					stats.EmbedErrors++
					embedFailures++
					continue
				}
				embedFailures = 0
				for k, v := range vecs {
					if len(v) == 0 {
						continue
					}
					if expectedDim > 0 && len(v) != expectedDim {
						// The provider answered with another width than configured:
						// storing it would poison the index, so count it as a failure.
						stats.EmbedErrors++
						continue
					}
					c := pending[start+k]
					c.vec = v
					c.sq8, c.sq8Scale = vecindex.EncodeSQ8(v)
					fresh[c.sha] = true
				}
			}
		}

		if len(changed) > 0 || len(existing) > len(seen) {
			if err := s.writeVault(ctx, name, changed, existing, seen, embedSig, now, quant, cfg.Embeddings.CompactVectors, hits, fresh, &stats, expectedDim); err != nil {
				return stats, err
			}
		}
		if err := s.syncEpisodeTablesTx(ctx, name, episodeDatas); err != nil {
			return stats, err
		}
	}
	if stats.Indexed > 0 || stats.Removed > 0 || sigChanged {
		_, _ = s.DB.ExecContext(ctx, `DELETE FROM graph_nodes WHERE id NOT IN (SELECT src_id FROM graph_edges UNION SELECT dst_id FROM graph_edges)`)
	}
	if err := s.refreshCodes(ctx, sigChanged, expectedDim); err != nil {
		return stats, fmt.Errorf("rabitq codes: %w", err)
	}
	if formatChanged {
		if err := s.setMeta(s.DB, "chunk_format", ChunkFormat); err != nil {
			return stats, err
		}
	}
	// Commit the signature only after a clean pass (not cancelled, no failed or
	// rejected embedding batch). Otherwise the next pass still sees the previous
	// signature and finishes the model switch from scratch (embedding_cache keeps
	// the vectors already computed).
	if ctx.Err() == nil && stats.EmbedErrors == 0 {
		if err := s.setMeta(s.DB, "embed_signature", embedSig); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

// docsMissingEmbeddings returns the set of live document IDs in vaultID that
// have at least one chunk missing both SQ8 and legacy float32 vectors.
func (s *Store) docsMissingEmbeddings(ctx context.Context, vaultID string) map[int64]bool {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT DISTINCT c.doc_id
		FROM chunks c
		JOIN documents d ON d.id = c.doc_id
		WHERE d.vault_id = ? AND d.is_archived = 0 AND c.emb_sq8 IS NULL AND c.embedding IS NULL`, vaultID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			out[id] = true
		}
	}
	return out
}

// carryOver copies vectors from the previous version of each changed note for
// chunks whose contextualized text hash is unchanged (also covers vectors written
// by external workers into the legacy chunks.embedding column).
func (s *Store) carryOver(ctx context.Context, changed []docRecord, existing map[string]prevDoc, expectedDim int) {
	for i := range changed {
		p, ok := existing[changed[i].note.RelPath]
		if !ok || changed[i].archived {
			continue
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT chunk_sha256, emb_sq8, emb_sq8_scale, embedding FROM chunks WHERE doc_id = ? AND (emb_sq8 IS NOT NULL OR embedding IS NOT NULL)`, p.id)
		if err != nil {
			continue
		}
		old := map[string][]float32{}
		oldSQ := map[string][2]any{}
		for rows.Next() {
			var sha string
			var sq, f32 []byte
			var scale float64
			if rows.Scan(&sha, &sq, &scale, &f32) != nil {
				continue
			}
			if len(f32) > 0 {
				if expectedDim > 0 && len(f32)/4 != expectedDim {
					continue // vector of another model: never carry it over
				}
				old[sha] = DecodeFloat32s(f32)
			} else if len(sq) > 0 {
				if expectedDim > 0 && len(sq) != expectedDim {
					continue
				}
				codes := vecindex.BytesToCodes(sq)
				old[sha] = vecindex.DecodeSQ8(codes, float32(scale))
				oldSQ[sha] = [2]any{codes, float32(scale)}
			}
		}
		rows.Close()
		for j := range changed[i].chunks {
			c := &changed[i].chunks[j]
			if v, ok := old[c.sha]; ok && len(v) > 0 {
				c.vec = v
				if sq, ok := oldSQ[c.sha]; ok {
					c.sq8, c.sq8Scale = sq[0].([]int8), sq[1].(float32)
				} else {
					c.sq8, c.sq8Scale = vecindex.EncodeSQ8(v)
				}
			}
		}
	}
}

// cacheLookup fills vectors from embedding_cache for (embed_sig, chunk_sha256).
func (s *Store) cacheLookup(ctx context.Context, sig string, changed []docRecord, hits map[string]bool, expectedDim int) {
	var need []string
	byHash := map[string][]*chunkRecord{}
	for i := range changed {
		if changed[i].archived {
			continue
		}
		for j := range changed[i].chunks {
			c := &changed[i].chunks[j]
			if c.vec != nil {
				hits[c.sha] = true
				continue
			}
			if _, ok := byHash[c.sha]; !ok {
				need = append(need, c.sha)
			}
			byHash[c.sha] = append(byHash[c.sha], c)
		}
	}
	for start := 0; start < len(need); start += 400 {
		end := min(start+400, len(need))
		args := []any{sig}
		ph := make([]string, 0, end-start)
		for _, h := range need[start:end] {
			args = append(args, h)
			ph = append(ph, "?")
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT chunk_sha256, emb_sq8, emb_sq8_scale FROM embedding_cache WHERE embed_sig = ? AND chunk_sha256 IN (`+strings.Join(ph, ",")+`)`, args...)
		if err != nil {
			return
		}
		for rows.Next() {
			var sha string
			var blob []byte
			var scale float64
			if rows.Scan(&sha, &blob, &scale) != nil || len(blob) == 0 {
				continue
			}
			if expectedDim > 0 && len(blob) != expectedDim {
				continue // poisoned/mismatched cache row: re-embed instead of reusing
			}
			codes := vecindex.BytesToCodes(blob)
			vec := vecindex.DecodeSQ8(codes, float32(scale))
			for _, c := range byHash[sha] {
				c.vec, c.sq8, c.sq8Scale = vec, codes, float32(scale)
			}
			hits[sha] = true
		}
		rows.Close()
	}
}

func (s *Store) writeVault(ctx context.Context, name string, changed []docRecord, existing map[string]prevDoc, seen map[string]bool, sig, now string, quant *vecindex.Quantizer, compact bool, hits, fresh map[string]bool, stats *Stats, expectedDim int) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	insDoc, err := tx.PrepareContext(ctx, `INSERT INTO documents(vault_id, rel_path, sha256, title, summary, folder, hub_rel_path, status, trust, owner, tags_text, valid_from, valid_until, updated_at, ingested_at, is_archived, size_bytes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer insDoc.Close()
	insChunk, err := tx.PrepareContext(ctx, `INSERT INTO chunks(doc_id, vault_id, rel_path, title, heading, heading_path, tags_text, content, stems, line_start, line_end, chunk_sha256, source_kind, event_date, valid_from, valid_until, ingested_at, superseded_at, is_superseded, embedding, emb_sq8, emb_sq8_scale, rabitq_code, rabitq_sq_norm, rabitq_sum_lvl, rabitq_inv_corr)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer insChunk.Close()
	insCache, err := tx.PrepareContext(ctx, `INSERT INTO embedding_cache(embed_sig, chunk_sha256, dim, emb_sq8, emb_sq8_scale, first_seen_at, last_used_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(embed_sig, chunk_sha256) DO UPDATE SET last_used_at = excluded.last_used_at`)
	if err != nil {
		return err
	}
	defer insCache.Close()
	upNode, err := tx.PrepareContext(ctx, `INSERT INTO graph_nodes(vault_id, node_key, kind, doc_id, label) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(vault_id, node_key) DO UPDATE SET doc_id = COALESCE(excluded.doc_id, graph_nodes.doc_id),
		label = CASE WHEN excluded.label <> '' THEN excluded.label ELSE graph_nodes.label END
		RETURNING id`)
	if err != nil {
		return err
	}
	defer upNode.Close()
	insEdge, err := tx.PrepareContext(ctx, `INSERT INTO graph_edges(src_id, dst_id, owner_doc_id, vault_id, kind, weight, event_date, valid_until)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(src_id, dst_id, kind) DO UPDATE SET weight = MAX(weight, excluded.weight)`)
	if err != nil {
		return err
	}
	defer insEdge.Close()

	nodeID := func(key, kind string, docID any, label string) (int64, error) {
		var id int64
		err := upNode.QueryRowContext(ctx, name, key, kind, docID, label).Scan(&id)
		return id, err
	}

	for i := range changed {
		d := &changed[i]
		n := d.note
		if p, ok := existing[n.RelPath]; ok {
			if _, err := tx.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, p.id); err != nil {
				return err
			}
		}
		res, err := insDoc.ExecContext(ctx, name, n.RelPath, n.SHA256, n.Title, d.summary, d.folder, d.hub, n.Status, d.trust, n.Owner,
			strings.Join(d.tags, " "), d.validFrom, d.validUntil, n.Updated, now, boolInt(d.archived), n.SizeBytes)
		if err != nil {
			return err
		}
		docID, _ := res.LastInsertId()
		tagsText := strings.Join(d.tags, " ")
		for j := range d.chunks {
			c := &d.chunks[j]
			var f32, sq []byte
			var code []byte
			var sqNorm, sumLvl, invCorr float64
			// Never persist (or cache) a vector whose width disagrees with the configured model.
			if c.vec != nil && !d.archived && (expectedDim <= 0 || len(c.sq8) == expectedDim) {
				if !compact {
					f32 = EncodeFloat32s(c.vec)
				}
				sq = vecindex.CodesToBytes(c.sq8)
				if quant != nil && quant.Dim == len(c.sq8) {
					cd := quant.EncodeSQ8Unit(c.sq8, c.sq8Scale)
					code = vecindex.MarshalPlanes(cd.Planes)
					sqNorm, sumLvl, invCorr = float64(cd.SqNorm), float64(cd.SumLvl), float64(cd.InvCorr)
				}
				stats.Embeds++
				if hits[c.sha] {
					stats.CacheHits++
				}
				if hits[c.sha] || fresh[c.sha] {
					if _, err := insCache.ExecContext(ctx, sig, c.sha, len(c.sq8), sq, float64(c.sq8Scale), now, now); err != nil {
						return err
					}
				}
			}
			var supAt any
			if c.superseded {
				supAt = c.supAt
			}
			if _, err := insChunk.ExecContext(ctx, docID, name, n.RelPath, n.Title, c.sec.Heading, c.sec.HeadingPath, tagsText, c.sec.Content, c.stems,
				c.sec.LineStart, c.sec.LineEnd, c.sha, c.sourceKind, c.sec.EventDate, c.validFrom, c.validUntil, now, supAt, boolInt(c.superseded),
				nullBytes(f32), nullBytes(sq), float64(c.sq8Scale), nullBytes(code), sqNorm, sumLvl, invCorr); err != nil {
				return err
			}
			stats.Chunks++
		}
		// Derived graph edges owned by this document.
		src, err := nodeID(docNodeKey(n.RelPath), "doc", docID, n.Title)
		if err != nil {
			return err
		}
		for _, r := range d.refs {
			kind := "doc"
			if i := strings.Index(r.Target, ":"); i > 0 {
				kind = r.Target[:i]
			}
			dst, err := nodeID(r.Target, kind, nil, strings.TrimPrefix(r.Target, kind+":"))
			if err != nil {
				return err
			}
			if dst == src {
				continue
			}
			w, _ := graph.Weights(r.Kind)
			vu := r.ValidUntil
			if vu == "" {
				vu = "9999-12-31"
			}
			if _, err := insEdge.ExecContext(ctx, src, dst, docID, name, r.Kind, float64(w), r.EventDate, vu); err != nil {
				return err
			}
		}
		stats.Indexed++
		if d.archived {
			stats.Archived++
		}
	}
	for rel, p := range existing {
		if !seen[rel] {
			if _, err := tx.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, p.id); err != nil {
				return err
			}
			stats.Removed++
		}
	}
	return tx.Commit()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

var _ = sql.ErrNoRows
