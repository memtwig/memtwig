package cloud

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
)

type zipTestEntry struct {
	Name    string
	Body    []byte
	Mode    fs.FileMode
	Method  uint16
	NoMode  bool
}

func buildTestZIP(t *testing.T, entries []zipTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{
			Name:   e.Name,
			Method: zip.Deflate,
		}
		if e.Method != 0 {
			hdr.Method = e.Method
		}
		if !e.NoMode {
			mode := e.Mode
			if mode == 0 {
				mode = 0o644
			}
			hdr.SetMode(mode)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip create %q: %v", e.Name, err)
		}
		if _, err := w.Write(e.Body); err != nil {
			t.Fatalf("zip write %q: %v", e.Name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func makeMultipartUpload(t *testing.T, fieldName, filename string, data []byte, target string) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if target != "" {
		if err := mw.WriteField("target", target); err != nil {
			t.Fatalf("write target field: %v", err)
		}
	}
	fw, err := mw.CreateFormFile(fieldName, filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return &body, mw.FormDataContentType()
}

func createImportTestUser(t *testing.T, store *MemStore, sess *SessionManager, email string) (Tenant, *http.Cookie) {
	t.Helper()
	ctx := context.Background()
	u, tenant, err := store.CreateUserWithTenant(ctx, email, "Importer", 40, time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateUserWithTenant: %v", err)
	}
	rec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, rec, u.ID, tenant.ID); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return tenant, rec.Result().Cookies()[0]
}

func TestImportObsidianZIPEndToEnd(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, workers := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := createImportTestUser(t, store, sess, "obsidian@example.com")

	zipBytes := buildTestZIP(t, []zipTestEntry{
		{Name: ".obsidian/app.json", Body: []byte(`{"theme":"moonstone"}`)},
		{Name: ".trash/old.md", Body: []byte("# Deleted")},
		{Name: "__MACOSX/._note.md", Body: []byte("appledouble")},
		{Name: "assets/photo.png", Body: []byte("\x89PNG\r\n\x1a\nfake")},
		{Name: "Projects/Alpha Plan.md", Body: []byte("# Alpha Plan\n\nShip cold-start import.")},
		{Name: "Daily/2026-12-01.md", Body: []byte("---\nstatus: active\nupdated: 2026-12-01\n---\n\n# Daily\n\nAll good.\n")},
	})

	body, ct := makeMultipartUpload(t, "file", "my-vault.zip", zipBytes, "imported")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/imports", body)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Origin", "https://staging.memtwig.com")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/imports status=%d body=%s", rec.Code, rec.Body.String())
	}
	var accepted struct {
		ImportID   string `json:"import_id"`
		Status     string `json:"status"`
		SourceKind string `json:"source_kind"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatalf("decode 202 body: %v", err)
	}
	if accepted.ImportID == "" || accepted.Status != "queued" || accepted.SourceKind != ImportSourceObsidianZIP {
		t.Fatalf("unexpected 202 payload: %+v", accepted)
	}

	// Process the queued import job.
	processed, err := workers.ProcessOnce(ctx, "test-worker")
	if err != nil {
		t.Fatalf("ProcessOnce import: %v", err)
	}
	if !processed {
		t.Fatalf("expected import job to be processed")
	}

	// Verify GET /api/v1/imports/{id}.
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/imports/"+accepted.ImportID, nil)
	getReq.AddCookie(cookie)
	getRec := httptest.NewRecorder()
	srv.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/imports/{id} status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	var ij ImportJob
	if err := json.Unmarshal(getRec.Body.Bytes(), &ij); err != nil {
		t.Fatalf("decode import job: %v", err)
	}
	if ij.Status != "completed" {
		t.Fatalf("expected completed, got %+v", ij)
	}
	if ij.NotesImported != 2 || ij.NotesSkipped != 4 || ij.FilesTotal != 6 {
		t.Fatalf("unexpected counts: total=%d imported=%d skipped=%d", ij.FilesTotal, ij.NotesImported, ij.NotesSkipped)
	}
	if len(ij.Warnings) < 4 {
		t.Fatalf("expected warnings for ignored entries, got %v", ij.Warnings)
	}
	if ij.FinishedAt == nil {
		t.Fatalf("expected finished_at to be set")
	}

	// Verify GET /api/v1/imports lists the job.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/imports", nil)
	listReq.AddCookie(cookie)
	listRec := httptest.NewRecorder()
	srv.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/imports status=%d", listRec.Code)
	}
	var listResp struct {
		Imports []ImportJob `json:"imports"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listResp.Imports) != 1 || listResp.Imports[0].ID != accepted.ImportID {
		t.Fatalf("unexpected list response: %+v", listResp.Imports)
	}

	// Verify files written, frontmatter added, git commit created, and .tmp removed.
	rootDir, vaultDir, gitDir, _, err := tm.tenantDirs(tenant.ID)
	if err != nil {
		t.Fatalf("tenantDirs: %v", err)
	}
	tmpPath := filepath.Join(rootDir, importDirName, accepted.ImportID+".tmp")
	if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
		t.Fatalf("expected staging tmp file %s to be deleted, err=%v", tmpPath, err)
	}

	alphaPath := filepath.Join(vaultDir, "imported/obsidian/projects/alpha-plan.md")
	alphaBytes, err := os.ReadFile(alphaPath)
	if err != nil {
		t.Fatalf("read alpha note: %v", err)
	}
	if !strings.Contains(string(alphaBytes), "status: active") || !strings.Contains(string(alphaBytes), "trust: imported") || !strings.Contains(string(alphaBytes), "Ship cold-start import.") {
		t.Fatalf("unexpected alpha note content:\n%s", string(alphaBytes))
	}

	// Ignored binary must not exist in vault.
	if _, err := os.Stat(filepath.Join(vaultDir, "imported/obsidian/assets/photo.png")); !os.IsNotExist(err) {
		t.Fatalf("expected binary file not to be imported")
	}

	// Verify the atomic import commit, followed by the single profile bootstrap commit
	// (Stage 0 import never shares a commit with the bootstrap, so each is undoable alone).
	logOut, err := runGit(ctx, gitDir, vaultDir, "log", "-n", "2", "--format=%s")
	if err != nil {
		t.Fatalf("git log: %v", err)
	}
	subjects := strings.Split(strings.TrimSpace(logOut), "\n")
	if len(subjects) != 2 || subjects[1] != "import: obsidian_zip (2 notes)" || !strings.HasPrefix(subjects[0], "import-distill: obsidian_zip profile bootstrap") {
		t.Fatalf("unexpected git commit messages: %q", subjects)
	}

	// Verify async embed job was queued by OnTenantMutated.
	embedJob, ok, err := store.ClaimNextJob(ctx, "test-worker", []string{"embed"}, time.Minute, time.Now().UTC())
	if err != nil || !ok {
		t.Fatalf("expected embed job to be queued after import (ok=%v, err=%v)", ok, err)
	}
	if embedJob.TenantID != tenant.ID || embedJob.Kind != "embed" {
		t.Fatalf("unexpected embed job: %+v", embedJob)
	}

	// Verify tenant storage_bytes was updated.
	updatedTenant, err := store.GetTenantByID(ctx, tenant.ID)
	if err != nil {
		t.Fatalf("GetTenantByID: %v", err)
	}
	if updatedTenant.StorageBytes <= 0 {
		t.Fatalf("expected tenant storage_bytes > 0, got %d", updatedTenant.StorageBytes)
	}
}

func TestImportZIPSecurityRejections(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name    string
		entries []zipTestEntry
		wantErr string
	}{
		{
			name: "zip_bomb_ratio",
			entries: []zipTestEntry{
				{Name: "bomb.md", Body: bytes.Repeat([]byte("A"), 200*1024)},
			},
			wantErr: "compression ratio",
		},
		{
			name: "path_traversal",
			entries: []zipTestEntry{
				{Name: "../evil.md", Body: []byte("# pwned")},
			},
			wantErr: "path traversal",
		},
		{
			name: "symlink_entry",
			entries: []zipTestEntry{
				{Name: "link.md", Body: []byte("/etc/passwd"), Mode: fs.ModeSymlink | 0o777},
			},
			wantErr: "symlink",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, store, sess, tm, workers := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
			tenant, cookie := createImportTestUser(t, store, sess, tc.name+"@example.com")

			zipBytes := buildTestZIP(t, tc.entries)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/imports", bytes.NewReader(zipBytes))
			req.Header.Set("Content-Type", "application/zip")
			req.Header.Set("Origin", "https://staging.memtwig.com")
			req.Header.Set("X-Filename", tc.name+".zip")
			req.AddCookie(cookie)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("POST status=%d body=%s", rec.Code, rec.Body.String())
			}
			var accepted struct {
				ImportID string `json:"import_id"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &accepted)

			processed, runErr := workers.ProcessOnce(ctx, "test-worker")
			if !processed || runErr == nil {
				t.Fatalf("expected import job to fail for %s (processed=%v, err=%v)", tc.name, processed, runErr)
			}
			if !strings.Contains(strings.ToLower(runErr.Error()), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, runErr.Error())
			}

			ij, err := store.GetImportJob(ctx, tenant.ID, accepted.ImportID)
			if err != nil {
				t.Fatalf("GetImportJob: %v", err)
			}
			if ij.Status != "failed" || !strings.Contains(strings.ToLower(ij.ErrorMessage), tc.wantErr) {
				t.Fatalf("expected failed import job with %q, got %+v", tc.wantErr, ij)
			}

			// Staging tmp file must always be cleaned up even on failure.
			rootDir, _, _, _, _ := tm.tenantDirs(tenant.ID)
			tmpPath := filepath.Join(rootDir, importDirName, accepted.ImportID+".tmp")
			if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
				t.Fatalf("expected staging tmp file %s to be deleted on failure", tmpPath)
			}
		})
	}
}

func TestImportChatGPTAndClaudeStreamingAndRedaction(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, workers := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := createImportTestUser(t, store, sess, "ai@example.com")

	// 1. ChatGPT conversations.json (with active branch vs abandoned sibling, trivial convo, and secrets).
	chatgptJSON := `[
		{
			"title": "API Key Architecture",
			"create_time": 1764547200,
			"update_time": 1764633600,
			"current_node": "n3",
			"mapping": {
				"root": {"id": "root", "parent": "", "message": null},
				"n1": {
					"id": "n1", "parent": "root",
					"message": {"author": {"role": "user"}, "content": {"parts": ["Here is my test key sk-proj-1234567890abcdef123456 and github token ghp_1234567890abcdefghij1234567890"]}}
				},
				"abandoned": {
					"id": "abandoned", "parent": "n1",
					"message": {"author": {"role": "assistant"}, "content": {"parts": ["THIS ABANDONED BRANCH MUST NOT APPEAR"]}}
				},
				"n2": {
					"id": "n2", "parent": "n1",
					"message": {"author": {"role": "assistant"}, "content": {"parts": ["Never commit secrets or -----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA\n-----END RSA PRIVATE KEY----- into notes."]}}
				},
				"n3": {
					"id": "n3", "parent": "n2",
					"message": {"author": {"role": "user"}, "content": {"parts": ["Understood, please store the architecture decision cleanly."]}}
				}
			}
		},
		{
			"title": "Trivial",
			"create_time": 1764547200,
			"update_time": 1764547200,
			"current_node": "t1",
			"mapping": {
				"t1": {"id": "t1", "parent": "", "message": {"author": {"role": "user"}, "content": {"parts": ["hi"]}}}
			}
		}
	]`

	req := httptest.NewRequest(http.MethodPost, "/api/v1/imports?filename=conversations.json", strings.NewReader(chatgptJSON))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://staging.memtwig.com")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("ChatGPT POST status=%d body=%s", rec.Code, rec.Body.String())
	}
	var gptResp struct {
		ImportID   string `json:"import_id"`
		SourceKind string `json:"source_kind"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &gptResp)
	if gptResp.SourceKind != ImportSourceChatGPTJSON {
		t.Fatalf("expected %s, got %s", ImportSourceChatGPTJSON, gptResp.SourceKind)
	}

	if ok, err := workers.ProcessOnce(ctx, "w1"); !ok || err != nil {
		t.Fatalf("ProcessOnce chatgpt: ok=%v err=%v", ok, err)
	}
	ijGPT, err := store.GetImportJob(ctx, tenant.ID, gptResp.ImportID)
	if err != nil {
		t.Fatalf("GetImportJob chatgpt: %v", err)
	}
	if ijGPT.Status != "completed" || ijGPT.NotesImported != 1 || ijGPT.NotesSkipped != 1 {
		t.Fatalf("unexpected chatgpt import job: %+v", ijGPT)
	}
	if len(ijGPT.Warnings) == 0 || !strings.Contains(ijGPT.Warnings[0], "redacted") {
		t.Fatalf("expected secret redaction warning, got %v", ijGPT.Warnings)
	}

	_, vaultDir, _, _, _ := tm.tenantDirs(tenant.ID)
	gptPath := filepath.Join(vaultDir, "imported/raw/chatgpt/2025-12/api-key-architecture.md")
	gptNote, err := os.ReadFile(gptPath)
	if err != nil {
		t.Fatalf("read chatgpt note: %v", err)
	}
	gptText := string(gptNote)
	if strings.Contains(gptText, "sk-proj-") || strings.Contains(gptText, "ghp_") || strings.Contains(gptText, "BEGIN RSA PRIVATE KEY") {
		t.Fatalf("expected secrets to be redacted:\n%s", gptText)
	}
	if strings.Contains(gptText, "ABANDONED BRANCH") {
		t.Fatalf("abandoned ChatGPT branch should not be included:\n%s", gptText)
	}
	if !strings.Contains(gptText, "[REDACTED_SECRET]") || !strings.Contains(gptText, "architecture decision cleanly") {
		t.Fatalf("unexpected ChatGPT note content:\n%s", gptText)
	}

	// 2. Claude conversations.json wrapped inside a ZIP.
	claudeJSON := `[
		{
			"name": "Postgres Migration Plan",
			"created_at": "2026-11-15T10:00:00Z",
			"updated_at": "2026-11-20T12:00:00Z",
			"chat_messages": [
				{"sender": "human", "text": "How should we structure idempotent Postgres migrations for Memtwig Cloud?"},
				{"sender": "assistant", "text": "Use transactional SQL files with IF NOT EXISTS and DROP CONSTRAINT IF EXISTS before adding updated CHECK constraints."}
			]
		}
	]`
	claudeZIP := buildTestZIP(t, []zipTestEntry{
		{Name: "conversations.json", Body: []byte(claudeJSON)},
	})

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/imports", bytes.NewReader(claudeZIP))
	req2.Header.Set("Content-Type", "application/zip")
	req2.Header.Set("Origin", "https://staging.memtwig.com")
	req2.AddCookie(cookie)
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("Claude ZIP POST status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var claudeResp struct {
		ImportID   string `json:"import_id"`
		SourceKind string `json:"source_kind"`
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &claudeResp)
	if claudeResp.SourceKind != ImportSourceClaudeZIP {
		t.Fatalf("expected %s, got %s", ImportSourceClaudeZIP, claudeResp.SourceKind)
	}

	// Drain embed job from ChatGPT first, then run Claude import job.
	for i := 0; i < 3; i++ {
		_, _ = workers.ProcessOnce(ctx, "w1")
	}

	ijClaude, err := store.GetImportJob(ctx, tenant.ID, claudeResp.ImportID)
	if err != nil {
		t.Fatalf("GetImportJob claude: %v", err)
	}
	if ijClaude.Status != "completed" || ijClaude.NotesImported != 1 {
		t.Fatalf("unexpected claude import job: %+v", ijClaude)
	}

	claudePath := filepath.Join(vaultDir, "imported/raw/claude/2026-11/postgres-migration-plan.md")
	claudeNote, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatalf("read claude note: %v", err)
	}
	if !strings.Contains(string(claudeNote), "idempotent Postgres migrations") || !strings.Contains(string(claudeNote), "source: claude") ||
		!strings.Contains(string(claudeNote), "status: archived") || !strings.Contains(string(claudeNote), "trust: imported") {
		t.Fatalf("unexpected claude note:\n%s", string(claudeNote))
	}
}

func TestImportGuardsAndStaleCleanup(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, _ := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := createImportTestUser(t, store, sess, "guards@example.com")

	validZIP := buildTestZIP(t, []zipTestEntry{{Name: "hello.md", Body: []byte("# Hello")}})

	// 1. Missing/bad Origin rejected for cookie auth.
	badOriginReq := httptest.NewRequest(http.MethodPost, "/api/v1/imports", bytes.NewReader(validZIP))
	badOriginReq.Header.Set("Content-Type", "application/zip")
	badOriginReq.Header.Set("Origin", "https://evil.example")
	badOriginReq.AddCookie(cookie)
	badOriginRec := httptest.NewRecorder()
	srv.ServeHTTP(badOriginRec, badOriginReq)
	if badOriginRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad origin, got %d", badOriginRec.Code)
	}

	// 2. Rate limit: 5/hour allowed, 6th returns 429.
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/imports", bytes.NewReader(validZIP))
		req.Header.Set("Content-Type", "application/zip")
		req.Header.Set("Origin", "https://staging.memtwig.com")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("request %d expected 202, got %d (%s)", i+1, rec.Code, rec.Body.String())
		}
	}
	req6 := httptest.NewRequest(http.MethodPost, "/api/v1/imports", bytes.NewReader(validZIP))
	req6.Header.Set("Content-Type", "application/zip")
	req6.Header.Set("Origin", "https://staging.memtwig.com")
	req6.AddCookie(cookie)
	rec6 := httptest.NewRecorder()
	srv.ServeHTTP(rec6, req6)
	if rec6.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 6th import in hour, got %d", rec6.Code)
	}

	// 3. Stale .imports/*.tmp cleanup (>24h removed, fresh kept).
	rootDir, _, _, _, err := tm.tenantDirs(tenant.ID)
	if err != nil {
		t.Fatalf("tenantDirs: %v", err)
	}
	impDir := filepath.Join(rootDir, importDirName)
	_ = os.MkdirAll(impDir, 0o700)
	staleFile := filepath.Join(impDir, "imp_stale.tmp")
	freshFile := filepath.Join(impDir, "imp_fresh.tmp")
	_ = os.WriteFile(staleFile, []byte("old"), 0o600)
	_ = os.WriteFile(freshFile, []byte("new"), 0o600)
	// newPanelTestServer clock is 2026-12-02T13:30:00Z.
	oldTime := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	newTime := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	_ = os.Chtimes(staleFile, oldTime, oldTime)
	_ = os.Chtimes(freshFile, newTime, newTime)

	removed, err := tm.CleanupStaleImports(24 * time.Hour)
	if err != nil {
		t.Fatalf("CleanupStaleImports: %v", err)
	}
	if removed != 1 {
		t.Fatalf("expected 1 stale file removed, got %d", removed)
	}
	if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
		t.Fatalf("expected stale file to be removed")
	}
	if _, err := os.Stat(freshFile); err != nil {
		t.Fatalf("expected fresh file to remain, err=%v", err)
	}

	// 4. Readonly tenant rejected.
	_ = store.UpdateTenantPlanStatus(ctx, tenant.ID, "readonly", "readonly", nil, time.Now().UTC())
	roReq := httptest.NewRequest(http.MethodPost, "/api/v1/imports", bytes.NewReader(validZIP))
	roReq.Header.Set("Content-Type", "application/zip")
	roReq.Header.Set("Origin", "https://staging.memtwig.com")
	roReq.AddCookie(cookie)
	roRec := httptest.NewRecorder()
	srv.ServeHTTP(roRec, roReq)
	if roRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for readonly tenant, got %d", roRec.Code)
	}
}
