package eval

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/cloud"
	"github.com/memtwig/memtwig/internal/config"
)

const cloudLabOrigin = "https://eval.memtwig.invalid"

type noopMailer struct{}

func (noopMailer) SendMagicLink(context.Context, string, string, string) error { return nil }

// runCloudImport drives the real Memtwig Cloud import path end to end over HTTP
// (POST /api/v1/imports -> worker job -> parseMarkdownZIP / parseConversationJSON* ->
// tenant vault) and returns every exported vault file (path -> content) via ExportZIP.
func runCloudImport(ctx context.Context, lab *secLab, filename, contentType string, body []byte) (map[string]string, error) {
	now := time.Now
	store := cloud.NewMemStore()
	rl := cloud.NewRateLimiter(now)
	tm, err := cloud.NewTenantManager(cloud.TenantManagerConfig{
		DataRoot:   lab.newDir("cloud-" + strings.ReplaceAll(filename, ".", "-")),
		MaxOpen:    4,
		Embeddings: config.EmbeddingsConfig{Provider: "none"},
		Now:        now,
	})
	if err != nil {
		return nil, fmt.Errorf("tenant manager: %w", err)
	}
	defer tm.Close()
	sess, err := cloud.NewSessionManager(cloud.SessionManagerConfig{
		Store: store, Tenants: tm, Mailer: noopMailer{}, RateLimiter: rl,
		AppBaseURL: cloudLabOrigin, AllowedOrigins: []string{cloudLabOrigin}, SecureCookie: true, MaxTenants: 10, Now: now,
	})
	if err != nil {
		return nil, fmt.Errorf("sessions: %w", err)
	}
	oa, err := cloud.NewOAuthServer(cloud.OAuthConfig{
		Store: store, Sessions: sess, RateLimiter: rl, Issuer: cloudLabOrigin,
		ResourceURL: cloudLabOrigin + "/mcp", LoginURL: cloudLabOrigin + "/login", SecureCookie: true, Now: now,
	})
	if err != nil {
		return nil, fmt.Errorf("oauth: %w", err)
	}
	workers, err := cloud.NewWorkerPool(cloud.WorkerPoolConfig{Store: store, Tenants: tm, Workers: 1, Now: now})
	if err != nil {
		return nil, fmt.Errorf("workers: %w", err)
	}
	srv, err := cloud.NewCloudServer(cloud.ServerConfig{
		Store: store, Tenants: tm, Sessions: sess, OAuth: oa, Workers: workers, RateLimiter: rl,
		MaxTenantBytes: 64 << 20, Version: "eval", Now: now,
	})
	if err != nil {
		return nil, fmt.Errorf("cloud server: %w", err)
	}
	u, tenant, err := store.CreateUserWithTenant(ctx, "redteam@eval.memtwig.invalid", "Redteam", 10, now().UTC())
	if err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	rec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, rec, u.ID, tenant.ID); err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		return nil, fmt.Errorf("create session: no cookie")
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/imports?filename="+url.QueryEscape(filename), bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Origin", cloudLabOrigin)
	req.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		return nil, fmt.Errorf("import upload: HTTP %d %s", rec.Code, truncate(rec.Body.String(), 200))
	}
	processed, err := workers.ProcessOnce(ctx, "eval-worker")
	if err != nil {
		return nil, fmt.Errorf("import job: %w", err)
	}
	if !processed {
		return nil, fmt.Errorf("import job: nothing processed")
	}

	var zb bytes.Buffer
	if err := tm.ExportZIP(ctx, tenant.ID, &zb); err != nil {
		return nil, fmt.Errorf("export: %w", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zb.Bytes()), int64(zb.Len()))
	if err != nil {
		return nil, fmt.Errorf("export zip: %w", err)
	}
	files := map[string]string{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || !strings.HasPrefix(f.Name, "imported/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(rc, 4<<20))
		rc.Close()
		files[f.Name] = string(b)
	}
	return files, nil
}
