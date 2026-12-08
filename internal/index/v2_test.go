package index

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/embed"
)

func TestChunkMarkdownNeverSplitsFencesTablesOrDatedBullets(t *testing.T) {
	fence := "```go\n" + strings.Repeat("fmt.Println(\"x\") // long line of code\n", 40) + "## not a heading inside code\n```"
	table := "| a | b |\n|---|---|\n" + strings.Repeat("| cella lunga | valore |\n", 20)
	bullet := "- [2026-11-30 · tess] " + strings.Repeat("dettaglio ", 60)
	body := "# Titolo\n\nIntro.\n\n## Sezione A\n\n### Sub\n\n" + fence + "\n\n" + table + "\n\n" + bullet + "\n- [2026-12-01 · tess] altro punto\n"
	secs := ChunkMarkdown("Titolo", body, 300)
	var fenceSec, tableSec, bulletSec *Section
	for i := range secs {
		s := &secs[i]
		if strings.Contains(s.Content, "```go") {
			fenceSec = s
		}
		if strings.Contains(s.Content, "|---|") {
			tableSec = s
		}
		if strings.Contains(s.Content, "2026-11-30") {
			bulletSec = s
		}
		if strings.Count(s.Content, "```")%2 != 0 {
			t.Fatalf("chunk splits a fenced block: %q", s.Content)
		}
	}
	if fenceSec == nil || !strings.HasSuffix(fenceSec.Content, "```") || !strings.Contains(fenceSec.Content, "## not a heading inside code") {
		t.Fatalf("fenced block not intact: %+v", fenceSec)
	}
	if fenceSec.HeadingPath != "Titolo > Sezione A > Sub" {
		t.Fatalf("heading path = %q", fenceSec.HeadingPath)
	}
	if tableSec == nil || strings.Count(tableSec.Content, "| cella lunga |") != 20 {
		t.Fatal("table was split")
	}
	if bulletSec == nil || strings.Count(bulletSec.Content, "dettaglio") != 60 || bulletSec.EventDate == "" {
		t.Fatalf("dated bullet split or undated: %+v", bulletSec)
	}
	lines := strings.Split(body, "\n")
	if got := strings.TrimSpace(strings.Join(lines[fenceSec.LineStart-1:fenceSec.LineEnd], "\n")); got != fenceSec.Content {
		t.Fatalf("line range %d-%d does not match content", fenceSec.LineStart, fenceSec.LineEnd)
	}
}

func TestChunkMarkdownOversizedProseOverlapAndSuperseded(t *testing.T) {
	var para []string
	for i := 0; i < 60; i++ {
		para = append(para, "riga di prosa numero "+strings.Repeat("x", 30))
	}
	body := "## Lungo\n" + strings.Join(para, "\n") + "\n\n## Storia\n\n- ~~vecchio deploy su heroku~~\n- SUPERATO: usavamo MySQL\n\n- nuovo deploy su fly\n"
	secs := ChunkMarkdown("T", body, 600)
	prose := 0
	for _, s := range secs {
		if s.Heading == "Lungo" {
			prose++
			if len(s.Content) > 600 {
				t.Fatalf("oversized chunk %d chars", len(s.Content))
			}
		}
	}
	if prose < 3 {
		t.Fatalf("expected the long paragraph to be split, got %d pieces", prose)
	}
	var sup, live int
	for _, s := range secs {
		if s.Heading == "Storia" {
			if s.Superseded {
				sup++
				if strings.Contains(s.Content, "fly") {
					t.Fatal("live bullet merged into superseded chunk")
				}
			} else {
				live++
			}
		}
	}
	if sup == 0 || live == 0 {
		t.Fatalf("superseded/live separation failed: sup=%d live=%d", sup, live)
	}
}

func TestTokenizeItalianElisionsAndIdentifiers(t *testing.T) {
	got := strings.Join(Tokenize("Dell'API nell'indice l'utente quest'anno un'altra getUserID snake_case"), " ")
	for _, want := range []string{"api", "indice", "utente", "anno", "altra", "getuserid", "user", "snake_case", "snake"} {
		if !strings.Contains(" "+got+" ", " "+want+" ") {
			t.Fatalf("Tokenize missing %q in %q", want, got)
		}
	}
	for _, bad := range []string{"dell", "nell", "quest"} {
		if strings.Contains(" "+got+" ", " "+bad+" ") {
			t.Fatalf("elision prefix %q leaked: %q", bad, got)
		}
	}
	st := StemText("configurazioni deploying")
	if !strings.Contains(st, "configur") || !strings.Contains(st, "deploy") {
		t.Fatalf("stems = %q", st)
	}
}

type countingProvider struct {
	calls, texts atomic.Int64
	fail         bool
}

func (p *countingProvider) Name() string { return "stub" }
func (p *countingProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	p.calls.Add(1)
	p.texts.Add(int64(len(texts)))
	return embed.New(config.EmbeddingsConfig{Provider: "stub"}).Embed(ctx, texts)
}

func writeNote(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func stubCfg(root string) *config.Config {
	cfg := config.Default()
	cfg.Embeddings = config.EmbeddingsConfig{Provider: "stub", Model: "stub", Dimensions: embed.StubDimensions}
	cfg.Vaults = map[string]config.VaultConfig{"v": {Path: root}}
	return cfg
}

func TestEmbeddingCacheHitRateOnOneLineEdit(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	var sb strings.Builder
	sb.WriteString("---\nstatus: active\nupdated: 2026-12-01\n---\n# Infra\n")
	for i := 0; i < 8; i++ {
		sb.WriteString("\n## Sezione " + string(rune('A'+i)) + "\n\n" + strings.Repeat("Il server di produzione gira su hetzner con backup notturni. ", 20) + "\n")
	}
	writeNote(t, root, "infra/server.md", sb.String())
	st, err := Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := stubCfg(root)
	s1, err := st.RebuildOrUpdate(context.Background(), cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if s1.Embeds == 0 || s1.CacheHits != 0 || s1.EmbedCalls == 0 {
		t.Fatalf("first pass stats %+v", s1)
	}
	// One-line edit in the last section only.
	edited := strings.Replace(sb.String(), "## Sezione H\n\n", "## Sezione H\n\nNuova riga: aggiunto monitoraggio.\n", 1)
	writeNote(t, root, "infra/server.md", edited)
	s2, err := st.RebuildOrUpdate(context.Background(), cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Indexed != 1 {
		t.Fatalf("expected 1 re-indexed doc, got %+v", s2)
	}
	hitRate := float64(s2.CacheHits) / float64(s2.Embeds)
	t.Logf("1-line edit: %d/%d chunk vectors reused (%.0f%%)", s2.CacheHits, s2.Embeds, hitRate*100)
	if hitRate < 0.8 {
		t.Fatalf("cache hit rate %.2f < 0.80 on a 1-line edit (%+v)", hitRate, s2)
	}
	var cached int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM embedding_cache`).Scan(&cached)
	if cached < s1.Embeds {
		t.Fatalf("embedding_cache has %d rows, want >= %d", cached, s1.Embeds)
	}
	// Delete + recreate the note: everything comes from embedding_cache.
	if err := st.DeleteDocument("v", "infra/server.md"); err != nil {
		t.Fatal(err)
	}
	s3, err := st.RebuildOrUpdate(context.Background(), cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if s3.CacheHits != s3.Embeds || s3.EmbedCalls != 0 {
		t.Fatalf("re-add should be served fully by cache: %+v", s3)
	}
}

func TestV2SchemaColumnsSQ8RaBitQAndContextHeader(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	writeNote(t, root, "projects/memtwig.md", "---\nstatus: active\nupdated: 2026-12-01\ntags: [go, sqlite]\n---\n# Memtwig\n\n## Motore\n\n- [2026-11-20 · tess] Indice v2 con RaBitQ.\n")
	st, err := Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.RebuildOrUpdate(context.Background(), stubCfg(root), true); err != nil {
		t.Fatal(err)
	}
	var hp, sha, stems, tags, ev string
	var sq8, code, f32 []byte
	var ls, le int
	if err := st.DB.QueryRow(`SELECT heading_path, chunk_sha256, stems, tags_text, event_date, emb_sq8, rabitq_code, embedding, line_start, line_end FROM chunks WHERE heading = 'Motore'`).
		Scan(&hp, &sha, &stems, &tags, &ev, &sq8, &code, &f32, &ls, &le); err != nil {
		t.Fatal(err)
	}
	if hp != "Memtwig > Motore" || len(sha) != 64 || !strings.Contains(stems, "rabitq") || tags != "go sqlite" || ev != "2026-11-20" {
		t.Fatalf("hp=%q sha=%q stems=%q tags=%q ev=%q", hp, sha, stems, tags, ev)
	}
	if len(sq8) != embed.StubDimensions || len(code) != embed.StubDimensions/2 || len(f32) != embed.StubDimensions*4 {
		t.Fatalf("vector blobs sq8=%d code=%d f32=%d", len(sq8), len(code), len(f32))
	}
	if ls != 10 || le != 10 {
		t.Fatalf("line range = %d-%d, want 10-10 (frontmatter offset)", ls, le)
	}
	hdr := ContextHeader("v", "projects/memtwig.md", "Memtwig", "Memtwig > Motore", []string{"go", "sqlite"}, "active")
	if ChunkSHA(hdr+"\n- [2026-11-20 · tess] Indice v2 con RaBitQ.") != sha {
		t.Fatal("chunk_sha256 must hash the canonical contextualized embed text")
	}
	hot := st.Hot(context.Background())
	if hot.Plane == nil || hot.Plane.N == 0 || hot.Plane.Encoded != 0 {
		t.Fatalf("hot plane should load persisted RaBitQ codes: %+v", hot.Plane)
	}
	if st.Hot(context.Background()) != hot {
		t.Fatal("hot state must be reused while data generation is unchanged")
	}
}

func TestMigrateV1DatabaseToV2(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "index.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE index_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		INSERT INTO index_meta VALUES ('embed_signature', 'none||1024');
		CREATE TABLE documents (id INTEGER PRIMARY KEY, vault_id TEXT, rel_path TEXT, sha256 TEXT, title TEXT, status TEXT, owner TEXT, updated_at TEXT, size_bytes INTEGER);
		CREATE TABLE chunks (id INTEGER PRIMARY KEY, doc_id INTEGER, vault_id TEXT, rel_path TEXT, title TEXT, heading TEXT, content TEXT, embedding BLOB);
		CREATE VIRTUAL TABLE chunks_fts USING fts5(title, heading, content, content='chunks', content_rowid='id');
		INSERT INTO documents VALUES (1, 'v', 'old.md', 'x', 'Old', '', '', '', 1);`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("v1 -> v2 migration failed: %v", err)
	}
	defer st.Close()
	if st.Meta("schema_version") != SchemaVersion {
		t.Fatalf("schema_version = %q", st.Meta("schema_version"))
	}
	var n int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM documents`).Scan(&n)
	if n != 0 {
		t.Fatal("derived v1 rows must be dropped (rebuildable from Markdown)")
	}
	for _, col := range []string{"emb_sq8", "rabitq_code", "stems", "is_superseded", "embedding"} {
		var c int
		_ = st.DB.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('chunks') WHERE name = ?`, col).Scan(&c)
		if c != 1 {
			t.Fatalf("chunks.%s missing", col)
		}
	}
	root := filepath.Join(tmp, "vault")
	writeNote(t, root, "a.md", "# A\nciao\n")
	cfg := config.Default()
	cfg.Vaults = map[string]config.VaultConfig{"v": {Path: root}}
	if s, err := st.RebuildOrUpdate(context.Background(), cfg, false); err != nil || s.Indexed != 1 {
		t.Fatalf("rebuild after migration: %+v %v", s, err)
	}
}

func TestArchivePartitionIsColdAndBiTemporal(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	writeNote(t, root, "infra/db.md", "---\nstatus: active\nupdated: 2026-12-01\n---\n# DB\n\nProduzione su PostgreSQL 17.\n\n- [2026-11-02 · invalidated] 1 line(s) moved to `infra/archive/db.md`.\n")
	writeNote(t, root, "infra/archive/db.md", "# DB (archivio)\n\n## Archived 2026-11-02 (superseded)\n\n- [2026-03-01 · tess] Produzione su MySQL 5.7.\n")
	st, err := Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s, err := st.RebuildOrUpdate(context.Background(), stubCfg(root), false)
	if err != nil {
		t.Fatal(err)
	}
	if s.Archived != 1 {
		t.Fatalf("archive note not indexed: %+v", s)
	}
	var arch, sup int
	var vf, vu string
	var emb []byte
	if err := st.DB.QueryRow(`SELECT d.is_archived, c.is_superseded, c.valid_from, c.valid_until, c.emb_sq8 FROM chunks c JOIN documents d ON d.id = c.doc_id WHERE d.rel_path = 'infra/archive/db.md'`).
		Scan(&arch, &sup, &vf, &vu, &emb); err != nil {
		t.Fatal(err)
	}
	if arch != 1 || sup != 1 || vf != "2026-03-01" || vu != "2026-11-02" || emb != nil {
		t.Fatalf("archive chunk arch=%d sup=%d [%s,%s) emb=%d", arch, sup, vf, vu, len(emb))
	}
	hot := st.Hot(context.Background())
	var archDoc int64
	_ = st.DB.QueryRow(`SELECT id FROM documents WHERE rel_path = 'infra/archive/db.md'`).Scan(&archDoc)
	for r := 0; hot.Plane != nil && r < hot.Plane.N; r++ {
		if hot.Plane.DocIDs[r] == archDoc {
			t.Fatal("archive chunk loaded into the RaBitQ hot plane")
		}
	}
	// archived_to edge exists in the derived graph.
	var kind string
	if err := st.DB.QueryRow(`SELECT e.kind FROM graph_edges e JOIN graph_nodes d ON d.id = e.dst_id WHERE d.node_key = 'doc:infra/archive/db.md'`).Scan(&kind); err != nil || kind != "archived_to" {
		t.Fatalf("archived_to edge missing: %q %v", kind, err)
	}
}

func TestEmbedFailureDegradesPerBatchNotGlobally(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	writeNote(t, root, "a.md", "# A\n\nalpha\n")
	writeNote(t, root, "b.md", "# B\n\nbeta\n")
	st, err := Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := stubCfg(root)
	cfg.Embeddings = config.EmbeddingsConfig{Provider: "openai", Model: "m", Endpoint: "http://127.0.0.1:1/unreachable", APIKeyEnv: "NOPE_KEY", TimeoutMS: 200}
	t.Setenv("NOPE_KEY", "x")
	s, err := st.RebuildOrUpdate(context.Background(), cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if s.Indexed != 2 || s.EmbedErrors == 0 || s.Embeds != 0 {
		t.Fatalf("expected BM25-only indexing with recorded embed errors: %+v", s)
	}
	var n int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH 'beta'`).Scan(&n)
	if n != 1 {
		t.Fatal("FTS must still index notes whose embedding failed")
	}
}

func TestLegacyFloat32WriterStaysCoherent(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	writeNote(t, root, "a.md", "# A\n\nalpha\n")
	writeNote(t, root, "b.md", "# B\n\nbeta\n")
	st, err := Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.Default()
	cfg.Vaults = map[string]config.VaultConfig{"v": {Path: root}}
	if _, err := st.EnsureFresh(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if h := st.Hot(context.Background()); h.Plane != nil {
		t.Fatal("no vectors yet")
	}
	// External worker (cloud) writes legacy float32 embeddings directly.
	if _, err := st.DB.Exec(`UPDATE chunks SET embedding = ? WHERE rel_path = 'a.md'`, EncodeFloat32s([]float32{1, 0})); err != nil {
		t.Fatal(err)
	}
	h := st.Hot(context.Background())
	if h.Plane == nil || h.Plane.N != 1 || h.Plane.Dim != 2 {
		t.Fatalf("hot plane must pick up external float32 writes: %+v", h.Plane)
	}
	// Next EnsureFresh backfills SQ8 + RaBitQ codes; a later re-embed invalidates them.
	if _, err := st.EnsureFresh(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	var sq, code []byte
	_ = st.DB.QueryRow(`SELECT emb_sq8, rabitq_code FROM chunks WHERE rel_path = 'a.md'`).Scan(&sq, &code)
	if len(sq) != 2 || len(code) == 0 {
		t.Fatalf("backfill missing sq8=%d code=%d", len(sq), len(code))
	}
	if _, err := st.DB.Exec(`UPDATE chunks SET embedding = ? WHERE rel_path = 'a.md'`, EncodeFloat32s([]float32{0, 1})); err != nil {
		t.Fatal(err)
	}
	_ = st.DB.QueryRow(`SELECT emb_sq8, rabitq_code FROM chunks WHERE rel_path = 'a.md'`).Scan(&sq, &code)
	if sq != nil || code != nil {
		t.Fatal("stale SQ8/RaBitQ copies must be invalidated by a new float32 vector")
	}
	h2 := st.Hot(context.Background())
	if h2 == h || h2.Plane.Cosine(0, []float32{0, 1}) < 0.99 {
		t.Fatal("hot plane must reflect the re-embedded vector")
	}
}

func TestConcurrentOpenMigratesOnce(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "index.db")
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		go func() {
			st, err := Open(dbPath)
			if err == nil {
				_, err = st.DB.Exec(`SELECT COUNT(*) FROM chunks_fts`)
				st.Close()
			}
			errs <- err
		}()
	}
	for i := 0; i < 6; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent Open: %v", err)
		}
	}
}

// Editing one bullet on a NEW day (updated: bumped) must still reuse the vectors of every
// untouched chunk: `updated` is not part of the hashed contextual header.
func TestEmbeddingCacheSurvivesUpdatedDateBump(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	var sb strings.Builder
	for i := 0; i < 8; i++ {
		sb.WriteString("\n## Sezione " + string(rune('A'+i)) + "\n\n" + strings.Repeat("Il server di produzione gira su hetzner con backup notturni. ", 20) + "\n")
	}
	body := "# Infra\n" + sb.String()
	writeNote(t, root, "infra/server.md", "---\nstatus: active\nupdated: 2026-12-01\n---\n"+body)
	st, err := Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := stubCfg(root)
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, false); err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(body, "## Sezione H\n\n", "## Sezione H\n\nNuova riga: aggiunto monitoraggio.\n", 1)
	writeNote(t, root, "infra/server.md", "---\nstatus: active\nupdated: 2026-12-08\n---\n"+edited)
	s2, err := st.RebuildOrUpdate(context.Background(), cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if hit := float64(s2.CacheHits) / float64(s2.Embeds); hit < 0.85 {
		t.Fatalf("cache hit rate %.2f < 0.85 after an updated: bump (%+v)", hit, s2)
	}
	var updated string
	_ = st.DB.QueryRow(`SELECT updated_at FROM documents WHERE rel_path = 'infra/server.md'`).Scan(&updated)
	if updated != "2026-12-08" {
		t.Fatalf("documents.updated_at = %q, want 2026-12-08 (recency still sees the new date)", updated)
	}
}

// <private> spans never reach chunks, FTS5 or embeddings, and line ranges stay exact.
func TestPrivateBlocksNeverIndexed(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	writeNote(t, root, "persona/diario.md", "# Diario\n\nPubblico: lavoro su memtwig.\n<private>\nSEGRETOPRIVATO zebra\n</private>\n\n## Dopo\n\nRiga finale visibile.\n")
	st, err := Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.RebuildOrUpdate(context.Background(), stubCfg(root), false); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM chunks WHERE content LIKE '%SEGRETOPRIVATO%' OR stems LIKE '%zebra%'`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d chunks still carry <private> text", n)
	}
	var ls int
	_ = st.DB.QueryRow(`SELECT line_start FROM chunks WHERE content LIKE '%Riga finale%'`).Scan(&ls)
	if ls != 10 {
		t.Fatalf("line_start of the line after the private block = %d, want 10 (real file line)", ls)
	}
	if got := st.Meta("chunk_format"); got != ChunkFormat {
		t.Fatalf("chunk_format meta = %q, want %q", got, ChunkFormat)
	}
}
