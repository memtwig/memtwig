package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/embed"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/vault"
	"github.com/memtwig/memtwig/internal/vecindex"
)

// episodeScopeData bundles one scope's reconstructed state and, when it has
// active episodes, the synthetic document record used for FTS5/embeddings.
type episodeScopeData struct {
	scope string
	state *episodic.State
	doc   *docRecord
}

// loadVaultEpisodes reads every episode log in a vault. A vault without a
// .episodes directory yields no data (the common case).
func loadVaultEpisodes(vaultName, vaultRoot string) ([]episodeScopeData, error) {
	scopes, err := episodic.ListScopes(vaultRoot)
	if err != nil {
		return nil, err
	}
	datas := make([]episodeScopeData, 0, len(scopes))
	for _, scope := range scopes {
		st, err := episodic.LoadState(vaultRoot, scope)
		if err != nil {
			return nil, fmt.Errorf("episodes of vault %s scope %s: %w", vaultName, scope, err)
		}
		d := episodeScopeData{scope: scope, state: st}
		if doc := buildEpisodeDocRecord(vaultName, scope, st); doc != nil {
			d.doc = doc
		}
		datas = append(datas, d)
	}
	return datas, nil
}

// buildEpisodeDocRecord synthesizes one document + one chunk per active
// episode for a scope, so episodes flow through BM25 (chunks_fts triggers),
// stems, embeddings and hybrid search exactly like note chunks. Forgotten
// episodes never reach the index. Returns nil when no episode is active.
func buildEpisodeDocRecord(vaultName, scope string, st *episodic.State) *docRecord {
	if st == nil {
		return nil
	}
	actives := make([]episodic.Episode, 0)
	var canon strings.Builder
	earliest, latest := "", ""
	for _, ep := range st.Episodes {
		if ep.Forgotten {
			continue // excluded from canon: forgetting changes the doc SHA
		}
		if _, err := fmt.Fprintf(&canon, "%d\x00%s\x00%s\x00%s\n", ep.Idx, ep.Date, ep.Text, ep.CreatedAt); err != nil {
			return nil
		}
		actives = append(actives, ep)
		if ep.Date != "" {
			if earliest == "" || ep.Date < earliest {
				earliest = ep.Date
			}
			if ep.Date > latest {
				latest = ep.Date
			}
		}
	}
	if len(actives) == 0 {
		return nil
	}
	rel, err := episodic.RelPath(scope)
	if err != nil {
		return nil
	}
	title := fmt.Sprintf("Episodes (%s)", scope)
	tags := []string{"episode", "episodic"}
	sum := sha256.Sum256([]byte(canon.String()))
	updated := latest
	if updated == "" && len(actives) > 0 {
		updated = actives[len(actives)-1].Date
	}
	validFrom := earliest
	if validFrom == "" {
		validFrom = "0000-01-01"
	}
	note := vault.Note{
		VaultName: vaultName,
		RelPath:   rel,
		Title:     title,
		Status:    "active",
		ValidFrom: validFrom,
		Updated:   updated,
		Trust:     "human",
		SHA256:    hex.EncodeToString(sum[:]),
		SizeBytes: int64(canon.Len()),
	}
	d := &docRecord{
		note:       note,
		summary:    fmt.Sprintf("%d active episodes (scope %s)", len(actives), scope),
		folder:     episodic.EpisodesDirName,
		trust:      "human",
		tags:       tags,
		validFrom:  validFrom,
		validUntil: "9999-12-31",
	}
	for _, ep := range actives {
		heading := fmt.Sprintf("episode #%d (%s)", ep.Idx, ep.Date)
		vf := ep.Date
		if vf == "" {
			vf = "0000-01-01"
		}
		sec := Section{
			Heading:     heading,
			HeadingPath: heading,
			Content:     ep.Text,
			LineStart:   ep.Idx + 1,
			LineEnd:     ep.Idx + 1,
			EventDate:   ep.Date,
			FirstDate:   ep.Date,
		}
		embedText := ContextHeader(vaultName, rel, title, heading, tags, note.Status) + "\n" + ep.Text
		d.chunks = append(d.chunks, chunkRecord{
			sec:        sec,
			embedText:  embedText,
			sha:        ChunkSHA(embedText),
			stems:      StemText(heading + "\n" + ep.Text),
			sourceKind: "episode",
			validFrom:  vf,
			validUntil: "9999-12-31",
		})
	}
	return d
}

type execerContext interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// insertEpisodeTables replaces the vault's episodes/episode_nodes rows with
// the freshly loaded canonical logs (forgotten episodes included, flagged).
func insertEpisodeTables(ctx context.Context, ex execerContext, vaultName string, datas []episodeScopeData) error {
	if _, err := ex.ExecContext(ctx, `DELETE FROM episodes WHERE vault_id = ?`, vaultName); err != nil {
		return err
	}
	if _, err := ex.ExecContext(ctx, `DELETE FROM episode_nodes WHERE vault_id = ?`, vaultName); err != nil {
		return err
	}
	for _, d := range datas {
		if d.state == nil {
			continue
		}
		for _, ep := range d.state.Episodes {
			if _, err := ex.ExecContext(ctx,
				`INSERT INTO episodes(vault_id, scope, idx, date, text, created_at, forgotten) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				vaultName, d.scope, ep.Idx, ep.Date, ep.Text, ep.CreatedAt, boolInt(ep.Forgotten)); err != nil {
				return err
			}
		}
		for _, n := range d.state.Summaries {
			if _, err := ex.ExecContext(ctx,
				`INSERT INTO episode_nodes(vault_id, scope, start_idx, end_idx, summary, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
				vaultName, d.scope, n.Start, n.End, n.Summary, n.UpdatedAt); err != nil {
				return err
			}
		}
	}
	return nil
}

// episodesFingerprint hashes a vault's canonical episode state so rebuild
// passes can skip rewriting episodes/episode_nodes when nothing changed
// (EnsureFresh runs on every search/hook turn).
func episodesFingerprint(vaultName string, datas []episodeScopeData) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", vaultName)
	for _, d := range datas {
		fmt.Fprintf(h, "scope\x00%s\x00", d.scope)
		if d.state == nil {
			continue
		}
		for _, ep := range d.state.Episodes {
			fmt.Fprintf(h, "ep\x00%d\x00%s\x00%s\x00%s\x00%t\x00", ep.Idx, ep.Date, ep.Text, ep.CreatedAt, ep.Forgotten)
		}
		for _, n := range d.state.Summaries {
			fmt.Fprintf(h, "node\x00%d\x00%d\x00%s\x00%s\x00", n.Start, n.End, n.Summary, n.UpdatedAt)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// syncEpisodeTablesTx refreshes the derived episode tables for one vault,
// skipping the rewrite entirely when the canonical logs are unchanged.
func (s *Store) syncEpisodeTablesTx(ctx context.Context, vaultName string, datas []episodeScopeData) error {
	fp := episodesFingerprint(vaultName, datas)
	if s.Meta("episodes_sig:"+vaultName) == fp {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertEpisodeTables(ctx, tx, vaultName, datas); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.setMeta(s.DB, "episodes_sig:"+vaultName, fp)
}

// SyncVaultEpisodes refreshes one vault's episode rows and synthetic episode
// documents/chunks in SQLite from its .episodes logs, without walking notes.
// Call it after episodic Add/Compress/Forget so search sees the change at
// once; a later RebuildOrUpdate reconciles everything incrementally.
func (s *Store) SyncVaultEpisodes(ctx context.Context, vaultName, vaultRoot string, cfg *config.Config) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if cfg == nil {
		cfg = config.Default()
	}
	datas, err := loadVaultEpisodes(vaultName, vaultRoot)
	if err != nil {
		return err
	}

	// Previous synthetic documents for this vault.
	existing := map[string]prevDoc{}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, rel_path, sha256 FROM documents WHERE vault_id = ? AND rel_path LIKE ?`, vaultName, episodic.EpisodesDirName+"/%")
	if err != nil {
		return err
	}
	for rows.Next() {
		var p prevDoc
		var rel string
		if err := rows.Scan(&p.id, &rel, &p.sha); err == nil {
			existing[rel] = p
		}
	}
	rows.Close()

	embedSig := embed.Signature(cfg.Embeddings.Provider, cfg.Embeddings.Model, cfg.Embeddings.Dimensions)
	prov := embed.New(cfg.Embeddings)
	useEmbed := prov.Name() != "none"
	expectedDim := 0
	if useEmbed && cfg.Embeddings.Dimensions > 0 {
		expectedDim = cfg.Embeddings.Dimensions
	}
	var missingEmb map[int64]bool
	if useEmbed {
		missingEmb = s.docsMissingEmbeddings(ctx, vaultName)
	}

	currentRels := map[string]bool{}
	var changed []docRecord
	for i := range datas {
		if datas[i].doc == nil {
			continue
		}
		d := *datas[i].doc
		currentRels[d.note.RelPath] = true
		if p, ok := existing[d.note.RelPath]; ok && p.sha == d.note.SHA256 && !missingEmb[p.id] {
			continue // unchanged and embedded: keep stored rows (and vectors) as they are
		}
		changed = append(changed, d)
	}

	// Resolve vectors for changed synthetic chunks (carry-over, embedding
	// cache, then fresh provider calls) exactly like RebuildOrUpdate.
	hits, fresh := map[string]bool{}, map[string]bool{}
	// Carry-over runs when embeddings are disabled (Cloud "none" provider) or when
	// the stored embed_signature still matches; never carry over old-model vectors
	// across a same-dimension model switch or they would poison embedding_cache.
	sameSig := !useEmbed || s.Meta("embed_signature") == embedSig
	if len(changed) > 0 && sameSig {
		s.carryOver(ctx, changed, existing, expectedDim)
	}
	if useEmbed && len(changed) > 0 {
		s.cacheLookup(ctx, embedSig, changed, hits, expectedDim)
		var pending []*chunkRecord
		var pendingTitle []string
		for i := range changed {
			for j := range changed[i].chunks {
				c := &changed[i].chunks[j]
				if c.vec == nil {
					pending = append(pending, c)
					pendingTitle = append(pendingTitle, changed[i].note.Title)
				}
			}
		}
		for start := 0; start < len(pending); start += EmbedBatchSize {
			end := min(start+EmbedBatchSize, len(pending))
			docs := make([]embed.EmbedDoc, end-start)
			for k := range docs {
				docs[k] = embed.EmbedDoc{Title: pendingTitle[start+k], Text: pending[start+k].embedText}
			}
			vecs, err := embed.EmbedDocuments(ctx, prov, docs)
			if err != nil || len(vecs) != len(docs) {
				break // chunks stay BM25-only until the next rebuild pass
			}
			for k, v := range vecs {
				if len(v) == 0 || (expectedDim > 0 && len(v) != expectedDim) {
					continue
				}
				c := pending[start+k]
				c.vec = v
				c.sq8, c.sq8Scale = vecindex.EncodeSQ8(v)
				fresh[c.sha] = true
			}
		}
	}

	// Load the quantizer before BeginTx: the pool may hold a single
	// connection, and Meta() inside the tx would deadlock waiting for it.
	quant := s.loadQuantizer()

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Drop synthetic documents that are gone (no active episodes) or changed.
	for rel, p := range existing {
		if currentRels[rel] && p.sha == currentDocSHA(datas, rel) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, p.id); err != nil {
			return err
		}
	}
	if err := insertEpisodeTables(ctx, tx, vaultName, datas); err != nil {
		return err
	}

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

	ingestedAt := time.Now().UTC().Format(time.RFC3339)
	for i := range changed {
		d := &changed[i]
		n := d.note
		res, err := insDoc.ExecContext(ctx, vaultName, n.RelPath, n.SHA256, n.Title, d.summary, d.folder, d.hub, n.Status, d.trust, n.Owner,
			strings.Join(d.tags, " "), d.validFrom, d.validUntil, n.Updated, ingestedAt, 0, n.SizeBytes)
		if err != nil {
			return err
		}
		docID, _ := res.LastInsertId()
		// Keep the doc graph node pointing at the new document row.
		if _, err := tx.ExecContext(ctx, `INSERT INTO graph_nodes(vault_id, node_key, kind, doc_id, label) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(vault_id, node_key) DO UPDATE SET doc_id = excluded.doc_id, label = excluded.label`,
			vaultName, docNodeKey(n.RelPath), "doc", docID, n.Title); err != nil {
			return err
		}
		tagsText := strings.Join(d.tags, " ")
		for j := range d.chunks {
			c := &d.chunks[j]
			var f32, sq []byte
			var code []byte
			var sqNorm, sumLvl, invCorr float64
			if c.vec != nil && (expectedDim <= 0 || len(c.sq8) == expectedDim) {
				if !cfg.Embeddings.CompactVectors {
					f32 = EncodeFloat32s(c.vec)
				}
				sq = vecindex.CodesToBytes(c.sq8)
				if quant != nil && quant.Dim == len(c.sq8) {
					cd := quant.EncodeSQ8Unit(c.sq8, c.sq8Scale)
					code = vecindex.MarshalPlanes(cd.Planes)
					sqNorm, sumLvl, invCorr = float64(cd.SqNorm), float64(cd.SumLvl), float64(cd.InvCorr)
				}
				if hits[c.sha] || fresh[c.sha] {
					if _, err := insCache.ExecContext(ctx, embedSig, c.sha, len(c.sq8), sq, float64(c.sq8Scale), ingestedAt, ingestedAt); err != nil {
						return err
					}
				}
			}
			if _, err := insChunk.ExecContext(ctx, docID, vaultName, n.RelPath, n.Title, c.sec.Heading, c.sec.HeadingPath, tagsText, c.sec.Content, c.stems,
				c.sec.LineStart, c.sec.LineEnd, c.sha, c.sourceKind, c.sec.EventDate, c.validFrom, c.validUntil, ingestedAt, nil, 0,
				nullBytes(f32), nullBytes(sq), float64(c.sq8Scale), nullBytes(code), sqNorm, sumLvl, invCorr); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_ = s.setMeta(s.DB, "episodes_sig:"+vaultName, episodesFingerprint(vaultName, datas))
	return nil
}

func currentDocSHA(datas []episodeScopeData, rel string) string {
	for i := range datas {
		if datas[i].doc != nil && datas[i].doc.note.RelPath == rel {
			return datas[i].doc.note.SHA256
		}
	}
	return ""
}
