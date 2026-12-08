package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/memtwig/memtwig/internal/audit"
	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/server"
)

type graphResp struct {
	Nodes []struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Vault  string `json:"vault"`
		Path   string `json:"path"`
		Status string `json:"status"`
		Owner  string `json:"owner"`
		Label  string `json:"label"`
	} `json:"nodes"`
	Edges []struct {
		Source string `json:"source"`
		Target string `json:"target"`
		Kind   string `json:"kind"`
	} `json:"edges"`
}

func writeNote(t *testing.T, root, rel, body string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func getGraph(t *testing.T, url, token string) (graphResp, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url+"/api/v1/graph", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("graph status %d", resp.StatusCode)
	}
	var g graphResp
	if err := json.NewDecoder(resp.Body).Decode(&g); err != nil {
		t.Fatal(err)
	}
	return g, resp.Header.Get("X-Memtwig-Graph-Source")
}

func edgeSet(g graphResp) []string {
	var out []string
	for _, e := range g.Edges {
		out = append(out, e.Source+" -"+e.Kind+"-> "+e.Target)
	}
	sort.Strings(out)
	return out
}

func TestGraphFromSQLiteWithRBAC(t *testing.T) {
	tmp := t.TempDir()
	acme := filepath.Join(tmp, "acme")
	beta := filepath.Join(tmp, "beta")
	writeNote(t, acme, "projects/api.md", "---\nstatus: active\nowner: vittorio\n---\n# Acme API\nSee [deploy](../infra/deploy.md) and [[runbook]].\n")
	writeNote(t, acme, "infra/deploy.md", "---\nstatus: active\n---\n# Deploy\nPart of: [api](../projects/api.md)\n")
	writeNote(t, acme, "infra/runbook.md", "# Runbook\nSteps.\n")
	writeNote(t, acme, "decisions/2026-11.md", "# Decisions\n- 2026-11-20 Use Postgres 17 -> projects/api.md\n")
	writeNote(t, acme, "secret/keys.md", "# Keys\nLinks to [api](../projects/api.md).\n")
	writeNote(t, acme, "archive/projects/old.md", "# Old\nArchived [api](../../projects/api.md).\n")
	writeNote(t, beta, "projects/beta.md", "# Beta\nBeta only.\n")

	cfg := config.Default()
	cfg.Vaults["acme"] = config.VaultConfig{Path: acme, Kind: "org", DefaultWrite: "propose"}
	cfg.Vaults["beta"] = config.VaultConfig{Path: beta, Kind: "org", DefaultWrite: "propose"}
	cfg.Server.Tokens = []config.TokenPolicy{
		{Name: "acme-scoped", Token: "tok-scoped", Role: "reader", Vaults: []string{"acme"}, PathGlobs: []string{"projects/**", "infra/**", "decisions/**"}},
		{Name: "admin", Token: "tok-admin", Role: "admin", Vaults: []string{"*"}},
	}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, true); err != nil {
		t.Fatal(err)
	}
	srv := &server.Server{Cfg: cfg, Store: st, Audit: audit.New(filepath.Join(tmp, "audit.jsonl")), Version: "test"}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Scoped reader: SQLite path, only acme, never secret/ or archive/ or beta.
	g, source := getGraph(t, ts.URL, "tok-scoped")
	if source != "sqlite" {
		t.Fatalf("expected sqlite graph source, got %q", source)
	}
	paths := map[string]bool{}
	for _, n := range g.Nodes {
		if n.Vault != "acme" {
			t.Fatalf("scoped principal saw vault %q", n.Vault)
		}
		if n.Kind == "note" {
			paths[n.Path] = true
		}
		if n.Path == "projects/api.md" && (n.Owner != "vittorio" || n.Status != "active" || n.Label != "Acme API") {
			t.Fatalf("api node metadata wrong: %+v", n)
		}
	}
	for _, want := range []string{"projects/api.md", "infra/deploy.md", "infra/runbook.md", "decisions/2026-11.md"} {
		if !paths[want] {
			t.Fatalf("missing node %s in %v", want, paths)
		}
	}
	for _, bad := range []string{"secret/keys.md", "archive/projects/old.md"} {
		if paths[bad] {
			t.Fatalf("node %s must not be visible", bad)
		}
	}
	edges := edgeSet(g)
	want := []string{
		"note:acme:decisions/2026-11.md -decision-> note:acme:projects/api.md",
		"note:acme:infra/deploy.md -link-> note:acme:projects/api.md",
		"note:acme:projects/api.md -link-> note:acme:infra/deploy.md",
		"note:acme:projects/api.md -link-> note:acme:infra/runbook.md",
		"vault:acme -contains-> note:acme:projects/api.md",
	}
	have := map[string]bool{}
	for _, e := range edges {
		have[e] = true
		if e == "note:acme:secret/keys.md -link-> note:acme:projects/api.md" {
			t.Fatalf("edge from an out-of-scope note leaked: %s", e)
		}
	}
	for _, w := range want {
		if !have[w] {
			t.Fatalf("missing edge %q in %v", w, edges)
		}
	}

	// Admin sees both vaults, including secret/ (but never archive/).
	ga, _ := getGraph(t, ts.URL, "tok-admin")
	vaults := map[string]bool{}
	sawSecret := false
	for _, n := range ga.Nodes {
		vaults[n.Vault] = true
		if n.Path == "secret/keys.md" {
			sawSecret = true
		}
		if n.Path == "archive/projects/old.md" {
			t.Fatal("archived note must not be a Studio node")
		}
	}
	if !vaults["acme"] || !vaults["beta"] || !sawSecret {
		t.Fatalf("admin graph incomplete: vaults=%v secret=%v", vaults, sawSecret)
	}
}

func TestGraphFallsBackToWalkWithoutIndex(t *testing.T) {
	tmp := t.TempDir()
	acme := filepath.Join(tmp, "acme")
	writeNote(t, acme, "projects/api.md", "# Acme API\nSee [deploy](../infra/deploy.md).\n")
	writeNote(t, acme, "infra/deploy.md", "# Deploy\n")
	cfg := config.Default()
	cfg.Vaults["acme"] = config.VaultConfig{Path: acme, Kind: "org", DefaultWrite: "propose"}
	cfg.Server.Tokens = []config.TokenPolicy{{Name: "admin", Token: "tok-admin", Role: "admin", Vaults: []string{"*"}}}

	// Empty (never built) index: graph_nodes is empty -> legacy walker.
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, store := range []*index.Store{nil, st} {
		srv := &server.Server{Cfg: cfg, Store: store, Audit: audit.New(filepath.Join(tmp, "audit.jsonl")), Version: "test"}
		ts := httptest.NewServer(srv.Handler())
		g, source := getGraph(t, ts.URL, "tok-admin")
		ts.Close()
		if source != "walk" {
			t.Fatalf("expected walk fallback, got %q", source)
		}
		found := false
		for _, e := range g.Edges {
			if e.Source == "note:acme:projects/api.md" && e.Target == "note:acme:infra/deploy.md" && e.Kind == "link" {
				found = true
			}
		}
		if !found {
			t.Fatalf("fallback graph missing link edge: %+v", g.Edges)
		}
	}

	// After indexing, the same request switches to SQLite with the same link edge.
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, true); err != nil {
		t.Fatal(err)
	}
	srv := &server.Server{Cfg: cfg, Store: st, Audit: audit.New(filepath.Join(tmp, "audit.jsonl")), Version: "test"}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	g, source := getGraph(t, ts.URL, "tok-admin")
	if source != "sqlite" {
		t.Fatalf("expected sqlite after indexing, got %q", source)
	}
	found := false
	for _, e := range g.Edges {
		if e.Source == "note:acme:projects/api.md" && e.Target == "note:acme:infra/deploy.md" && e.Kind == "link" {
			found = true
		}
	}
	if !found {
		t.Fatalf("sqlite graph missing link edge: %+v", g.Edges)
	}
}
