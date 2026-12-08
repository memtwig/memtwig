package cloud

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed all:webdist
var cloudWebDist embed.FS

const spaCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'"

// handleWebUI serves the embedded Cloud Panel SPA from internal/cloud/webdist.
// - Unknown /api/* routes always return 404 JSON.
// - Reserved backend prefixes never fall back to index.html.
// - GET/HEAD on static assets serve the asset (immutable cache under /assets/).
// - GET/HEAD on app routes fall back to index.html with strict SPA security headers.
func (s *CloudServer) handleWebUI(w http.ResponseWriter, r *http.Request) {
	reqPath := r.URL.Path

	if reqPath == "/api" || strings.HasPrefix(reqPath, "/api/") {
		writeJSONError(w, http.StatusNotFound, "not_found")
		return
	}
	if isReservedBackendPath(reqPath) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}

	sub, err := fs.Sub(cloudWebDist, "webdist")
	if err != nil {
		http.NotFound(w, r)
		return
	}

	clean := path.Clean("/" + reqPath)
	rel := strings.TrimPrefix(clean, "/")

	if rel != "" && rel != "index.html" {
		if data, rErr := fs.ReadFile(sub, rel); rErr == nil {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Referrer-Policy", "same-origin")
			if strings.HasPrefix(rel, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "public, max-age=300")
			}
			http.ServeContent(w, r, path.Base(rel), time.Time{}, bytes.NewReader(data))
			return
		}
		// Missing asset under /assets/ should 404 instead of returning HTML.
		if strings.HasPrefix(rel, "assets/") {
			http.NotFound(w, r)
			return
		}
	}

	indexBytes, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", spaCSP)
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(indexBytes)
}

func isReservedBackendPath(p string) bool {
	if p == "/mcp" || strings.HasPrefix(p, "/mcp/") ||
		p == "/healthz" || p == "/readyz" || p == "/login" ||
		strings.HasPrefix(p, "/oauth/") ||
		strings.HasPrefix(p, "/.well-known/") ||
		strings.HasPrefix(p, "/webhooks/") ||
		strings.HasPrefix(p, "/billing/stub/") {
		return true
	}
	return false
}
