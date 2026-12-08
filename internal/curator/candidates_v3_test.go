package curator_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/vecindex"
)

func writeV3(t *testing.T, root, rel, content string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func v3Vault(t *testing.T) string {
	root := t.TempDir()
	writeV3(t, root, "clients/acme.md", "---\nstatus: active\nupdated: 2026-05-10\n---\n# Acme Srl\n\nIl sito di Acme gira sul VPS `vps-nord-2` con database MySQL 8 locale.\n")
	writeV3(t, root, "infra/servers.md", "---\nstatus: active\nupdated: 2026-11-20\n---\n# Server\n\nIl VPS `vps-nord-2` è stato dismesso: il sito di Acme ora gira sul server dedicato `orione`.\n")
	writeV3(t, root, "infra/server-orione.md", "---\nstatus: active\nupdated: 2026-11-18\n---\n# Server `orione`\n\nServer dedicato con 64 GB di RAM che ospita i siti WooCommerce dei clienti.\n")
	writeV3(t, root, "infra/server-vega.md", "---\nstatus: active\nupdated: 2026-11-18\n---\n# Server `vega`\n\nServer dedicato di staging con 32 GB di RAM per testare gli aggiornamenti.\n")
	writeV3(t, root, "projects/billing.md", "---\nstatus: active\nupdated: 2026-03-01\n---\n# Billing\n\n- [2026-03-01 · decisione] Pagamenti con Stripe, commissione 1,5%.\n")
	writeV3(t, root, "projects/billing-switch.md", "---\nstatus: active\nupdated: 2026-11-01\n---\n# Billing switch\n\n- [2026-11-01 · decisione] I pagamenti sono migrati da Stripe a Polar, commissione 4%.\n")
	writeV3(t, root, "topics/ricette.md", "---\nstatus: active\nupdated: 2026-06-01\n---\n# Ricette\n\nPane con lievito madre, cottura a 250 gradi.\n")
	writeV3(t, root, "projects/closed.md", "---\nstatus: closed\nupdated: 2026-06-01\n---\n# Closed\n\nIl sito di Acme gira sul VPS `vps-nord-2`.\n")
	return root
}

func pairOf(ps []curator.CandidatePair, a, b string) *curator.CandidatePair {
	for i := range ps {
		if (ps[i].NoteA == a && ps[i].NoteB == b) || (ps[i].NoteA == b && ps[i].NoteB == a) {
			return &ps[i]
		}
	}
	return nil
}

func TestConflictEngineCrossFolderKeywordMode(t *testing.T) {
	root := v3Vault(t)
	pairs, err := curator.FindCandidatePairs("v", root, curator.CandidateOptions{MaxPairs: 50, IgnoreJudged: true})
	if err != nil {
		t.Fatal(err)
	}
	p := pairOf(pairs, "clients/acme.md", "infra/servers.md")
	if p == nil {
		t.Fatalf("cross-folder conflict clients/acme.md <-> infra/servers.md not surfaced: %+v", pairs)
	}
	if p.Method != "keyword" || p.Kind != curator.PairKindConflict || len(p.Signals) == 0 || p.LineA == 0 || p.LineB == 0 {
		t.Fatalf("unexpected evidence: %+v", *p)
	}
	if p.Newer != "infra/servers.md" {
		t.Fatalf("newer = %q", p.Newer)
	}
	if q := pairOf(pairs, "projects/billing.md", "projects/billing-switch.md"); q == nil || !slices.Contains(q.Signals, "date_gap") {
		t.Fatalf("dated provider switch not surfaced with date_gap: %+v", q)
	}
	if q := pairOf(pairs, "infra/server-orione.md", "infra/server-vega.md"); q != nil {
		t.Fatalf("benign sibling servers flagged: %+v", *q)
	}
	for _, c := range pairs {
		if c.NoteA == "projects/closed.md" || c.NoteB == "projects/closed.md" {
			t.Fatalf("closed note surfaced: %+v", c)
		}
		if c.NoteA == "topics/ricette.md" || c.NoteB == "topics/ricette.md" {
			t.Fatalf("unrelated note surfaced: %+v", c)
		}
	}
}

func TestConflictEngineDirtyOnlyMode(t *testing.T) {
	root := v3Vault(t)
	old := time.Now().Add(-48 * time.Hour)
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			_ = os.Chtimes(p, old, old)
		}
		return nil
	})
	pairs, err := curator.FindCandidatePairs("v", root, curator.CandidateOptions{MaxPairs: 50, IgnoreJudged: true, DirtyPaths: []string{"projects/billing-switch.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) == 0 {
		t.Fatal("dirty note conflict not found")
	}
	for _, p := range pairs {
		if p.NoteA != "projects/billing-switch.md" && p.NoteB != "projects/billing-switch.md" {
			t.Fatalf("dirty mode returned a pair without dirty notes: %+v", p)
		}
	}
	// Watermark in the future: nothing is dirty.
	none, err := curator.FindCandidatePairs("v", root, curator.CandidateOptions{MaxPairs: 50, IgnoreJudged: true, DirtySince: time.Now().Add(time.Hour)})
	if err != nil || len(none) != 0 {
		t.Fatalf("want no pairs past the watermark, got %v %+v", err, none)
	}
}

func TestConflictEngineSQ8VectorsAndSupersededChunks(t *testing.T) {
	root := v3Vault(t)
	dbFile := filepath.Join(t.TempDir(), "index.db")
	st, err := index.Open(dbFile)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	vec := func(seed int) []float32 {
		v := make([]float32, 16)
		for i := range v {
			v[i] = float32((i*seed)%7) + 0.1
		}
		return v
	}
	notes := []string{"clients/acme.md", "infra/servers.md", "infra/server-orione.md", "infra/server-vega.md", "projects/billing.md", "projects/billing-switch.md", "topics/ricette.md"}
	for i, rel := range notes {
		res, err := st.DB.Exec(`INSERT INTO documents(vault_id, rel_path, sha256, title, status, owner, updated_at, size_bytes) VALUES ('v', ?, 'x', ?, 'active', '', '', 1)`, rel, rel)
		if err != nil {
			t.Fatal(err)
		}
		docID, _ := res.LastInsertId()
		v := vec(i + 2)
		if rel == "infra/servers.md" {
			v = vec(2) // same direction as clients/acme.md
		}
		codes, scale := vecindex.EncodeSQ8(v)
		if _, err := st.DB.Exec(`INSERT INTO chunks(doc_id, vault_id, rel_path, title, heading, content, emb_sq8, emb_sq8_scale, line_start, line_end, chunk_sha256) VALUES (?, 'v', ?, ?, '', 'x', ?, ?, 6, 6, ?)`,
			docID, rel, rel, vecindex.CodesToBytes(codes), float64(scale), rel); err != nil {
			t.Fatal(err)
		}
		if rel == "topics/ricette.md" {
			// A superseded chunk pointing at acme's direction must be ignored by Stage 1.
			c2, s2 := vecindex.EncodeSQ8(vec(2))
			if _, err := st.DB.Exec(`INSERT INTO chunks(doc_id, vault_id, rel_path, title, heading, content, emb_sq8, emb_sq8_scale, line_start, line_end, chunk_sha256, is_superseded) VALUES (?, 'v', ?, ?, '', 'old', ?, ?, 7, 7, 'sup', 1)`,
				docID, rel, rel, vecindex.CodesToBytes(c2), float64(s2)); err != nil {
				t.Fatal(err)
			}
		}
	}
	pairs, err := curator.FindCandidatePairs("v", root, curator.CandidateOptions{DBPath: dbFile, MaxPairs: 50, IgnoreJudged: true})
	if err != nil {
		t.Fatal(err)
	}
	p := pairOf(pairs, "clients/acme.md", "infra/servers.md")
	if p == nil || p.Method != "vector" || p.Cosine <= 0.9 {
		t.Fatalf("SQ8 chunk k-NN evidence missing: %+v", p)
	}
	if q := pairOf(pairs, "clients/acme.md", "topics/ricette.md"); q != nil {
		t.Fatalf("superseded chunk leaked into Stage 1: %+v", *q)
	}
}
