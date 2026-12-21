package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/memtwig/memtwig/internal/audit"
	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/index"
)

func TestBatch5CurateBriefEndpoint(t *testing.T) {
	tmp := t.TempDir()
	vaultDir := filepath.Join(tmp, "vault")
	if err := os.MkdirAll(filepath.Join(vaultDir, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "projects", "demo.md"), []byte("# Demo\nAggiornato: 2026-12-20\n- See [Missing](missing-target.md)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Embeddings.Provider = "none"
	cfg.Vaults = map[string]config.VaultConfig{
		"personal": {Path: vaultDir, Kind: "personal", DefaultWrite: "direct"},
	}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := &Server{
		Cfg:   cfg,
		Store: st,
		Audit: audit.New(filepath.Join(tmp, "audit.jsonl")),
	}
	h := srv.Handler()

	// POST must be rejected with 405.
	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/curate/brief", nil)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/v1/curate/brief status = %d, want 405", postRec.Code)
	}

	// GET returns JSON with briefs array.
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/curate/brief?vault=personal&full=1", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/curate/brief status = %d, body=%s", getRec.Code, getRec.Body.String())
	}
	var payload struct {
		Briefs []struct {
			Vault       string `json:"vault"`
			BrokenLinks []any  `json:"broken_links"`
		} `json:"briefs"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode brief response: %v", err)
	}
	if len(payload.Briefs) != 1 || payload.Briefs[0].Vault != "personal" {
		t.Fatalf("unexpected briefs payload: %+v", payload)
	}
	if len(payload.Briefs[0].BrokenLinks) == 0 {
		t.Fatalf("expected broken link to missing-target in sleep brief, got: %s", getRec.Body.String())
	}
}
