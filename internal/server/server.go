package server

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/memtwig/memtwig/internal/audit"
	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/install"
	"github.com/memtwig/memtwig/internal/lint"
	"github.com/memtwig/memtwig/internal/mcp"
	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/scope"
	"github.com/memtwig/memtwig/internal/search"
	"github.com/memtwig/memtwig/internal/vault"
)

type Server struct {
	Cfg        *config.Config
	ConfigPath string
	Store      *index.Store
	Audit      *audit.Logger
	StaticUI   fs.FS
	Version    string
	cfgMu      sync.RWMutex
}

type principal struct {
	Name      string
	Role      string // reader | proposer | writer | admin
	Vaults    map[string]bool
	PathGlobs []string
}

func (p principal) allowsRole(required string) bool {
	rank := map[string]int{
		"reader":   1,
		"proposer": 2,
		"writer":   3,
		"admin":    4,
	}
	return rank[p.Role] >= rank[required]
}

func (p principal) allowsVault(name string) bool {
	if len(p.Vaults) == 0 || p.Vaults["*"] {
		return true
	}
	return p.Vaults[name]
}

// Handler returns the HTTP mux exposing Streamable HTTP MCP (/mcp) and REST API (/api/v1/*) with RBAC + audit.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "version": s.Version})
	})
	mux.HandleFunc("/mcp", s.withAuth("reader", s.handleMCP))
	mux.HandleFunc("/api/v1/status", s.withAuth("reader", s.handleStatus))
	mux.HandleFunc("/api/v1/notes", s.withAuth("reader", s.handleNotes))
	mux.HandleFunc("/api/v1/note", s.withAuth("reader", s.handleNote))
	mux.HandleFunc("/api/v1/graph", s.withAuth("reader", s.handleGraph))
	mux.HandleFunc("/api/v1/search", s.withAuth("reader", s.handleSearch))
	mux.HandleFunc("/api/v1/proposals", s.withAuth("reader", s.handleProposals))
	mux.HandleFunc("/api/v1/proposals/", s.withAuth("writer", s.handleProposalAction))
	mux.HandleFunc("/api/v1/reindex", s.withAuth("writer", s.handleReindex))
	mux.HandleFunc("/api/v1/episodes", s.withAuth("reader", s.handleEpisodes))
	mux.HandleFunc("/api/v1/episodes/zoom", s.withAuth("reader", s.handleEpisodesZoom))
	mux.HandleFunc("/api/v1/episodes/compress", s.withAuth("writer", s.handleEpisodesCompress))
	mux.HandleFunc("/api/v1/episodes/forget", s.withAuth("writer", s.handleEpisodesForget))
	mux.HandleFunc("/api/v1/curate", s.withAuth("writer", s.handleCurate))
	mux.HandleFunc("/api/v1/curate/brief", s.withAuth("reader", s.handleCurateBrief))
	mux.HandleFunc("/api/v1/config", s.withAuth("admin", s.handleConfig))
	mux.HandleFunc("/api/v1/vaults", s.withAuth("admin", s.handleVaults))
	mux.HandleFunc("/api/v1/vaults/", s.withAuth("admin", s.handleVaultItem))
	mux.HandleFunc("/api/v1/harnesses", s.withAuth("admin", s.handleHarnesses))
	mux.HandleFunc("/api/v1/harnesses/", s.withAuth("admin", s.handleHarnessInstall))
	mux.HandleFunc("/api/v1/audit", s.withAuth("admin", s.handleAudit))
	if s.StaticUI != nil {
		fileSrv := http.FileServer(http.FS(s.StaticUI))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
				return
			}
			clean := strings.TrimPrefix(filepath.Clean(r.URL.Path), "/")
			if clean == "" || clean == "." {
				clean = "index.html"
			}
			if _, err := fs.Stat(s.StaticUI, clean); err == nil {
				fileSrv.ServeHTTP(w, r)
				return
			}
			// SPA fallback to index.html
			raw, err := fs.ReadFile(s.StaticUI, "index.html")
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(raw)
		})
	}
	return mux
}

func (s *Server) authenticate(r *http.Request) (principal, bool) {
	s.cfgMu.RLock()
	tokens := append(s.Cfg.Server.Tokens[:0:0], s.Cfg.Server.Tokens...)
	s.cfgMu.RUnlock()
	// If no tokens are configured, allow local-only admin access (developer mode).
	if len(tokens) == 0 {
		return principal{Name: "local", Role: "admin", Vaults: map[string]bool{"*": true}}, true
	}
	authz := r.Header.Get("Authorization")
	if !strings.HasPrefix(authz, "Bearer ") {
		return principal{}, false
	}
	given := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	if given == "" {
		return principal{}, false
	}
	for _, tp := range tokens {
		expected := tp.Token
		if tp.TokenEnv != "" {
			expected = os.Getenv(tp.TokenEnv)
		}
		if expected == "" {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(given), []byte(expected)) == 1 {
			vset := map[string]bool{}
			for _, v := range tp.Vaults {
				vset[v] = true
			}
			role := tp.Role
			if role == "" {
				role = "reader"
			}
			return principal{
				Name:      tp.Name,
				Role:      role,
				Vaults:    vset,
				PathGlobs: tp.PathGlobs,
			}, true
		}
	}
	return principal{}, false
}

// isAllowedOrigin blocks cross-site browser CSRF requests against the unauthenticated
// local server while allowing same-host (including tailnet) and loopback origins as well
// as non-browser callers that omit Origin.
func isAllowedOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return true
	}
	reqHost := strings.ToLower(r.Host)
	if h, _, ok := strings.Cut(reqHost, ":"); ok && !strings.HasPrefix(reqHost, "[") {
		reqHost = h
	}
	return host != "" && host == reqHost
}

func (s *Server) withAuth(requiredRole string, next func(http.ResponseWriter, *http.Request, principal)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if !isAllowedOrigin(r) {
				_ = s.Audit.Log(audit.Event{Actor: "cross-origin", Action: r.Method + " " + r.URL.Path, Outcome: "denied", Detail: "disallowed Origin header"})
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: cross-origin request blocked"})
				return
			}
		}
		p, ok := s.authenticate(r)
		if !ok {
			_ = s.Audit.Log(audit.Event{Actor: "anonymous", Action: r.Method + " " + r.URL.Path, Outcome: "denied", Detail: "invalid or missing bearer token"})
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if !p.allowsRole(requiredRole) {
			_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: r.Method + " " + r.URL.Path, Outcome: "denied", Detail: "insufficient role"})
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: requires role " + requiredRole})
			return
		}
		next(w, r, p)
	}
}

func (s *Server) scopedConfigFor(p principal) *config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	cloned := *s.Cfg
	cloned.Vaults = map[string]config.VaultConfig{}
	for name, vc := range s.Cfg.Vaults {
		if !p.allowsVault(name) {
			continue
		}
		// Enforce role ceiling on write permissions
		switch p.Role {
		case "reader":
			vc.DefaultWrite = "readonly"
		case "proposer":
			if vc.DefaultWrite == "direct" {
				vc.DefaultWrite = "propose"
			}
		}
		cloned.Vaults[name] = vc
	}
	return &cloned
}

func (s *Server) activeVaultsFor(p principal, vaultOverride string) []scope.ActiveVault {
	cfg := s.scopedConfigFor(p)
	var out []scope.ActiveVault
	for name, vc := range cfg.Vaults {
		if vaultOverride != "" && name != vaultOverride {
			continue
		}
		av := scope.ActiveVault{
			Name:        name,
			Config:      vc,
			FullAccess:  len(p.PathGlobs) == 0,
			PathGlobs:   p.PathGlobs,
			MatchReason: "rbac:" + p.Role,
		}
		out = append(out, av)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	scopedCfg := s.scopedConfigFor(p)
	forced := s.activeVaultsFor(p, "")
	if forced == nil {
		forced = []scope.ActiveVault{} // non-nil: never fall back to scope.Resolve
	}
	mcpSrv := &mcp.Server{
		Cfg:                scopedCfg,
		Store:              s.Store,
		Cwd:                r.Header.Get("X-Memtwig-Cwd"),
		Version:            s.Version,
		PrincipalRole:      p.Role,
		ForcedActiveVaults: forced,
	}
	var out bytes.Buffer
	if err := mcpSrv.ServeStdio(r.Context(), bytes.NewReader(append(bytes.TrimSpace(body), '\n')), &out); err != nil {
		_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Harness: r.Header.Get("X-Memtwig-Harness"), Action: "mcp", Outcome: "error", Detail: err.Error()})
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Harness: r.Header.Get("X-Memtwig-Harness"), Action: "mcp", Outcome: "ok"})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out.Bytes())
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request, p principal) {
	active := s.activeVaultsFor(p, r.URL.Query().Get("vault"))
	type vInfo struct {
		Name          string `json:"name"`
		Kind          string `json:"kind"`
		DefaultWrite  string `json:"default_write"`
		OpenProposals int    `json:"open_proposals"`
	}
	var vaults []vInfo
	for _, av := range active {
		props, _ := proposal.List(config.ExpandHome(av.Config.Path), false)
		vaults = append(vaults, vInfo{
			Name:          av.Name,
			Kind:          av.Config.Kind,
			DefaultWrite:  av.Config.DefaultWrite,
			OpenProposals: len(props),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"actor":  p.Name,
		"role":   p.Role,
		"vaults": vaults,
	})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request, p principal) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing q parameter"})
		return
	}
	limit := s.Cfg.Retrieval.DefaultTopK
	if raw := r.URL.Query().Get("n"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 50 {
			limit = v
		}
	}
	active := s.activeVaultsFor(p, r.URL.Query().Get("vault"))
	results, warn, err := search.Query(r.Context(), s.Store, s.Cfg, active, q, search.Options{TopK: limit})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "search", Vault: r.URL.Query().Get("vault"), Outcome: "ok", Detail: q})
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "warning": warn})
}

func (s *Server) handleProposals(w http.ResponseWriter, r *http.Request, p principal) {
	vFilter := r.URL.Query().Get("vault")
	includeClosed := r.URL.Query().Get("all") == "1" || r.URL.Query().Get("all") == "true"
	active := s.activeVaultsFor(p, vFilter)

	switch r.Method {
	case http.MethodGet:
		type item struct {
			Vault string `json:"vault"`
			Diff  string `json:"diff"`
			Stale bool   `json:"stale"`
			proposal.Proposal
		}
		var out []item
		for _, av := range active {
			root := config.ExpandHome(av.Config.Path)
			props, _ := proposal.List(root, includeClosed)
			for _, pr := range props {
				if !av.AllowsPath(pr.Path) {
					continue
				}
				out = append(out, item{
					Vault:    av.Name,
					Diff:     proposal.FormatDiff(root, pr),
					Stale:    proposal.IsStale(root, pr),
					Proposal: pr,
				})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"proposals": out})

	case http.MethodPost:
		if !p.allowsRole("proposer") {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "requires proposer role"})
			return
		}
		var req struct {
			Vault   string `json:"vault"`
			Path    string `json:"path"`
			Kind    string `json:"kind"`
			EditOp  string `json:"edit_op"`
			Section string `json:"section"`
			OldStr  string `json:"old_str"`
			Content string `json:"content"`
			Reason  string `json:"reason"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if req.Kind == "replace" {
			req.Kind = "update"
		}
		if !p.allowsVault(req.Vault) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "vault not allowed"})
			return
		}
		s.cfgMu.RLock()
		vc, ok := s.Cfg.Vaults[req.Vault]
		s.cfgMu.RUnlock()
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "vault not found"})
			return
		}
		req.Path = filepath.ToSlash(strings.TrimPrefix(req.Path, "/"))
		if hasDotPrefixedSegment(req.Path) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "hidden path not allowed"})
			return
		}
		if !s.principalAllowsPath(p, req.Vault, req.Path) {
			_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "propose", Vault: req.Vault, Path: req.Path, Outcome: "denied", Detail: "path outside principal scope"})
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "path not allowed"})
			return
		}
		if vc.DefaultWrite == "readonly" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "vault is readonly"})
			return
		}
		if findings := s.scanWriteSecrets(req.Content + "\n" + req.Reason + "\n" + req.OldStr); len(findings) > 0 {
			_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "propose", Vault: req.Vault, Path: req.Path, Outcome: "denied", Detail: "secret scan: " + strings.Join(lint.SecretFindingKinds(findings), ",")})
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": lint.SecretRejectionMessage(findings), "secret_kinds": lint.SecretFindingKinds(findings)})
			return
		}
		root := config.ExpandHome(vc.Path)
		if req.Kind == "delete" {
			if err := vault.ValidateDeletableNotePath(req.Path); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		}
		if _, err := safeJoin(root, req.Path); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		pr, created, err := proposal.Add(root, proposal.Proposal{
			Kind:    req.Kind,
			Path:    req.Path,
			EditOp:  req.EditOp,
			Section: req.Section,
			OldStr:  req.OldStr,
			Content: req.Content,
			Reason:  req.Reason,
			Author:  p.Name,
		})
		var openErr *proposal.OpenOnPathError
		if errors.As(err, &openErr) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "open_ids": openErr.IDs})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "propose", Vault: req.Vault, Path: req.Path, Outcome: "ok", Detail: pr.ID})
		writeJSON(w, http.StatusCreated, map[string]any{"proposal": pr, "created": created})

	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET or POST required"})
	}
}

func (s *Server) handleProposalAction(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	// Path: /api/v1/proposals/<vault>/<id>/<approve|reject>
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/v1/proposals/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 3 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expected /api/v1/proposals/<vault>/<id>/<approve|reject>"})
		return
	}
	vName, id, action := parts[0], parts[1], parts[2]
	if !p.allowsVault(vName) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "vault not allowed"})
		return
	}
	vc, ok := s.Cfg.Vaults[vName]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "vault not found"})
		return
	}
	if vc.DefaultWrite == "readonly" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "vault is readonly"})
		return
	}
	root := config.ExpandHome(vc.Path)
	target, found, err := proposal.Get(root, id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "proposal not found"})
		return
	}
	if !s.principalAllowsPath(p, vName, target.Path) {
		_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "proposal_" + action, Vault: vName, Path: target.Path, Outcome: "denied", Detail: "path outside principal scope"})
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "path not allowed"})
		return
	}
	switch action {
	case "approve":
		pr, err := proposal.Approve(root, id)
		if errors.Is(err, proposal.ErrStale) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		_, _ = s.Store.RebuildOrUpdate(r.Context(), s.Cfg, false)
		_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "proposal_approve", Vault: vName, Path: pr.Path, Outcome: "ok", Detail: id})
		writeJSON(w, http.StatusOK, map[string]any{"proposal": pr})
	case "reject":
		var body struct {
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		pr, err := proposal.Reject(root, id, body.Reason)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "proposal_reject", Vault: vName, Path: pr.Path, Outcome: "ok", Detail: id})
		writeJSON(w, http.StatusOK, map[string]any{"proposal": pr})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown action: " + action})
	}
}

func (s *Server) handleNotes(w http.ResponseWriter, r *http.Request, p principal) {
	active := s.activeVaultsFor(p, r.URL.Query().Get("vault"))
	type noteSummary struct {
		Vault     string `json:"vault"`
		Path      string `json:"path"`
		Title     string `json:"title"`
		Status    string `json:"status"`
		Updated   string `json:"updated"`
		Owner     string `json:"owner"`
		SizeBytes int64  `json:"size_bytes"`
	}
	var out []noteSummary
	for _, av := range active {
		notes, err := vault.WalkNotes(av.Name, config.ExpandHome(av.Config.Path))
		if err != nil {
			continue
		}
		for _, n := range notes {
			if !av.AllowsPath(n.RelPath) {
				continue
			}
			out = append(out, noteSummary{
				Vault:     av.Name,
				Path:      n.RelPath,
				Title:     n.Title,
				Status:    n.Status,
				Updated:   n.Updated,
				Owner:     n.Owner,
				SizeBytes: n.SizeBytes,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"notes": out})
}

var (
	reMDLink   = regexp.MustCompile(`\]\(([^)#\s]+\.md)\)`)
	reWikiLink = regexp.MustCompile(`\[\[([^\]]+)\]\]`)
	reDecArrow = regexp.MustCompile(`->\s+([A-Za-z0-9_./-]+\.md)`)
	rePathRef  = regexp.MustCompile(`\b([A-Za-z0-9_-]+/[A-Za-z0-9_./-]+\.md)\b`)
)

// graphNode / graphEdge are the Studio /api/v1/graph payload (shared by the SQLite
// fast path in graph_sqlite.go and the legacy WalkNotes fallback below).
type graphNode struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"` // vault | note
	Vault         string `json:"vault"`
	VaultKind     string `json:"vault_kind"`
	Label         string `json:"label"`
	Path          string `json:"path,omitempty"`
	Folder        string `json:"folder,omitempty"`
	Status        string `json:"status,omitempty"`
	Owner         string `json:"owner,omitempty"`
	DefaultWrite  string `json:"default_write,omitempty"`
	SizeBytes     int64  `json:"size_bytes,omitempty"`
	OpenProposals int    `json:"open_proposals,omitempty"`
}

type graphEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Kind   string `json:"kind"` // contains | link | decision
}

func (s *Server) handleGraph(w http.ResponseWriter, r *http.Request, p principal) {
	active := s.activeVaultsFor(p, r.URL.Query().Get("vault"))

	// Fast path: the derived SQLite graph (no full-disk walk per Studio refresh).
	if nodes, edges, ok := s.graphFromSQLite(r.Context(), active); ok {
		w.Header().Set("X-Memtwig-Graph-Source", "sqlite")
		writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes, "edges": edges})
		return
	}
	w.Header().Set("X-Memtwig-Graph-Source", "walk")

	var nodes []graphNode
	var edges []graphEdge
	edgeSeen := map[string]bool{}
	addEdge := func(src, dst, kind string) {
		if src == dst || src == "" || dst == "" {
			return
		}
		k := src + "->" + dst
		if kind == "contains" {
			k += ":contains"
		}
		if edgeSeen[k] {
			return
		}
		edgeSeen[k] = true
		edges = append(edges, graphEdge{Source: src, Target: dst, Kind: kind})
	}

	for _, av := range active {
		root := config.ExpandHome(av.Config.Path)
		props, _ := proposal.List(root, false)
		propByPath := map[string]int{}
		for _, pr := range props {
			propByPath[pr.Path]++
		}

		vaultNodeID := "vault:" + av.Name
		nodes = append(nodes, graphNode{
			ID:            vaultNodeID,
			Kind:          "vault",
			Vault:         av.Name,
			VaultKind:     av.Config.Kind,
			Label:         av.Name,
			DefaultWrite:  av.Config.DefaultWrite,
			OpenProposals: len(props),
		})

		notes, err := vault.WalkNotes(av.Name, root)
		if err != nil {
			continue
		}

		byPath := map[string]string{}
		byBase := map[string]string{}
		var visible []vault.Note
		for _, n := range notes {
			if !av.AllowsPath(n.RelPath) {
				continue
			}
			visible = append(visible, n)
			nid := "note:" + av.Name + ":" + n.RelPath
			byPath[n.RelPath] = nid
			base := strings.TrimSuffix(filepath.Base(n.RelPath), ".md")
			byBase[strings.ToLower(base)] = nid

			folder := "root"
			if idx := strings.Index(n.RelPath, "/"); idx != -1 {
				folder = n.RelPath[:idx]
			}
			label := n.Title
			if label == "" {
				label = n.RelPath
			}
			nodes = append(nodes, graphNode{
				ID:            nid,
				Kind:          "note",
				Vault:         av.Name,
				VaultKind:     av.Config.Kind,
				Label:         label,
				Path:          n.RelPath,
				Folder:        folder,
				Status:        n.Status,
				Owner:         n.Owner,
				SizeBytes:     n.SizeBytes,
				OpenProposals: propByPath[n.RelPath],
			})
			addEdge(vaultNodeID, nid, "contains")
		}

		// Extract intra-vault note links (markdown links, wikilinks, decision arrows, path references)
		for _, n := range visible {
			srcID := byPath[n.RelPath]
			noteDir := filepath.Dir(n.RelPath)

			resolveRef := func(ref string) string {
				ref = strings.TrimSpace(strings.TrimPrefix(filepath.ToSlash(ref), "/"))
				if id, ok := byPath[ref]; ok {
					return id
				}
				joined := filepath.ToSlash(filepath.Clean(filepath.Join(noteDir, ref)))
				if id, ok := byPath[joined]; ok {
					return id
				}
				base := strings.ToLower(strings.TrimSuffix(filepath.Base(ref), ".md"))
				if id, ok := byBase[base]; ok {
					return id
				}
				return ""
			}

			for _, m := range reDecArrow.FindAllStringSubmatch(n.Raw, -1) {
				if dst := resolveRef(m[1]); dst != "" {
					addEdge(srcID, dst, "decision")
				}
			}
			for _, m := range reMDLink.FindAllStringSubmatch(n.Raw, -1) {
				if dst := resolveRef(m[1]); dst != "" {
					addEdge(srcID, dst, "link")
				}
			}
			for _, m := range reWikiLink.FindAllStringSubmatch(n.Raw, -1) {
				if dst := resolveRef(m[1]); dst != "" {
					addEdge(srcID, dst, "link")
				}
			}
			for _, m := range rePathRef.FindAllStringSubmatch(n.Raw, -1) {
				if dst := resolveRef(m[1]); dst != "" {
					addEdge(srcID, dst, "link")
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes, "edges": edges})
}

func (s *Server) handleNote(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method == http.MethodPut {
		if !p.allowsRole("writer") {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "requires writer role"})
			return
		}
		var req struct {
			Vault   string `json:"vault"`
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		relPath := filepath.ToSlash(strings.TrimPrefix(req.Path, "/"))
		if req.Vault == "" || relPath == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "vault and path are required"})
			return
		}
		if hasDotPrefixedSegment(relPath) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": hiddenNotePathMessage(relPath)})
			return
		}
		for _, av := range s.activeVaultsFor(p, req.Vault) {
			if av.Name != req.Vault || !av.AllowsPath(relPath) {
				continue
			}
			if av.Config.DefaultWrite != "direct" {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "vault requires proposals; use POST /api/v1/proposals"})
				return
			}
			root := config.ExpandHome(av.Config.Path)
			target, err := safeJoin(root, relPath)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			if existing, err := vault.ParseNote(req.Vault, root, relPath); err == nil && existing.Owner != "" {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "note is owner-locked (" + existing.Owner + "); use POST /api/v1/proposals"})
				return
			}
			if findings := s.scanWriteSecrets(req.Content); len(findings) > 0 {
				_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "note_write", Vault: req.Vault, Path: relPath, Outcome: "denied", Detail: "secret scan: " + strings.Join(lint.SecretFindingKinds(findings), ",")})
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": lint.SecretRejectionMessage(findings), "secret_kinds": lint.SecretFindingKinds(findings)})
				return
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			if err := os.WriteFile(target, []byte(req.Content), 0o644); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			_, _ = s.Store.EnsureFresh(r.Context(), s.Cfg)
			_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "note_write", Vault: req.Vault, Path: relPath, Outcome: "ok"})
			writeJSON(w, http.StatusOK, map[string]any{"saved": true, "vault": req.Vault, "path": relPath})
			return
		}
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "access denied"})
		return
	}

	if r.Method == http.MethodDelete {
		if !p.allowsRole("writer") {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "requires writer role"})
			return
		}
		vName := r.URL.Query().Get("vault")
		rawPath := r.URL.Query().Get("path")
		if vName == "" || rawPath == "" {
			var req struct {
				Vault string `json:"vault"`
				Path  string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if vName == "" {
				vName = req.Vault
			}
			if rawPath == "" {
				rawPath = req.Path
			}
		}
		relPath := filepath.ToSlash(strings.TrimPrefix(rawPath, "/"))
		if vName == "" || relPath == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "vault and path are required"})
			return
		}
		for _, av := range s.activeVaultsFor(p, vName) {
			if av.Name != vName || !av.AllowsPath(relPath) {
				continue
			}
			if err := vault.ValidateDeletableNotePath(relPath); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			if av.Config.DefaultWrite != "direct" {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "vault requires proposals; use POST /api/v1/proposals with kind=delete"})
				return
			}
			root := config.ExpandHome(av.Config.Path)
			target, err := safeJoin(root, relPath)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			info, err := os.Stat(target)
			if err != nil {
				if os.IsNotExist(err) {
					writeJSON(w, http.StatusNotFound, map[string]string{"error": "note not found"})
					return
				}
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			if info.IsDir() {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot delete directory"})
				return
			}
			if existing, err := vault.ParseNote(vName, root, relPath); err == nil && existing.Owner != "" {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "note is owner-locked (" + existing.Owner + "); use POST /api/v1/proposals with kind=delete"})
				return
			}
			if err := os.Remove(target); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			_ = s.Store.DeleteDocument(vName, relPath)
			_, _ = s.Store.EnsureFresh(r.Context(), s.Cfg)
			_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "note_delete", Vault: vName, Path: relPath, Outcome: "ok"})
			writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "vault": vName, "path": relPath})
			return
		}
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "access denied"})
		return
	}

	vName := r.URL.Query().Get("vault")
	relPath := filepath.ToSlash(strings.TrimPrefix(r.URL.Query().Get("path"), "/"))
	if vName == "" || relPath == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "vault and path are required"})
		return
	}
	if hasDotPrefixedSegment(relPath) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": hiddenNotePathMessage(relPath)})
		return
	}
	for _, av := range s.activeVaultsFor(p, vName) {
		if av.Name != vName || !av.AllowsPath(relPath) {
			continue
		}
		root := config.ExpandHome(av.Config.Path)
		if _, err := safeJoin(root, relPath); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		n, err := vault.ParseNote(vName, root, relPath)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"vault":         n.VaultName,
			"path":          n.RelPath,
			"title":         n.Title,
			"status":        n.Status,
			"valid_from":    n.ValidFrom,
			"updated":       n.Updated,
			"owner":         n.Owner,
			"size_bytes":    n.SizeBytes,
			"max_bytes":     av.Config.MaxNoteBytes,
			"default_write": av.Config.DefaultWrite,
			"raw":           n.Raw,
		})
		return
	}
	writeJSON(w, http.StatusForbidden, map[string]string{"error": "access denied"})
}

func (s *Server) handleReindex(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	stats, err := s.Store.EnsureFresh(r.Context(), s.Cfg)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "reindex", Outcome: "ok"})
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleCurate(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	var reports []curator.CurateReport
	var errs []string
	for _, av := range s.activeVaultsFor(p, "") {
		if !av.FullAccess || av.Config.DefaultWrite == "readonly" {
			continue
		}
		rep, err := curator.CurateWithOptions(av.Name, config.ExpandHome(av.Config.Path), curator.CurateOptions{
			MaxNoteBytes:       av.Config.MaxNoteBytes,
			StaleDays:          90,
			ProposalMaxAgeDays: av.Config.ProposalExpiryDays(),
			OversizeExempt:     av.Config.OversizeExempt,
		})
		if err != nil {
			errs = append(errs, av.Name+": "+err.Error())
			continue
		}
		reports = append(reports, rep)
	}
	_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "curate", Outcome: "ok"})
	resp := map[string]any{"reports": reports}
	if len(errs) > 0 {
		resp["errors"] = errs
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCurateBrief(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET required"})
		return
	}
	vaultFilter := strings.TrimSpace(r.URL.Query().Get("vault"))
	full := r.URL.Query().Get("full") == "1" || strings.EqualFold(r.URL.Query().Get("full"), "true")
	dbPath := ""
	if s.Store != nil {
		dbPath = s.Store.Path
	}
	briefs := make([]*curator.SleepBrief, 0)
	var errs []string
	for _, av := range s.activeVaultsFor(p, vaultFilter) {
		if !av.FullAccess {
			continue
		}
		b, err := curator.BuildSleepBrief(av.Name, config.ExpandHome(av.Config.Path), curator.BriefOptions{
			DBPath:       dbPath,
			Full:         full,
			MaxNoteBytes: av.Config.MaxNoteBytes,
		})
		if err != nil {
			errs = append(errs, av.Name+": "+err.Error())
			continue
		}
		briefs = append(briefs, b)
	}
	resp := map[string]any{"briefs": briefs}
	if len(errs) > 0 {
		resp["errors"] = errs
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request, p principal) {
	limit := 50
	if raw := r.URL.Query().Get("n"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 500 {
			limit = v
		}
	}
	events, err := s.Audit.Tail(limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func envPresent(varName string) bool {
	if strings.TrimSpace(varName) == "" {
		return false
	}
	return strings.TrimSpace(os.Getenv(strings.TrimSpace(varName))) != ""
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request, p principal) {
	switch r.Method {
	case http.MethodGet:
		cfgPath := s.ConfigPath
		if cfgPath == "" {
			cfgPath, _ = config.DefaultConfigPath()
		}
		type vaultRow struct {
			Name            string   `json:"name"`
			Path            string   `json:"path"`
			Kind            string   `json:"kind"`
			DefaultWrite    string   `json:"default_write"`
			MatchPaths      []string `json:"match_paths"`
			MatchGitRemotes []string `json:"match_git_remotes"`
			AlwaysInclude   []string `json:"always_include"`
			MaxNoteBytes    int      `json:"max_note_bytes"`
		}
		names := make([]string, 0, len(s.Cfg.Vaults))
		for k := range s.Cfg.Vaults {
			names = append(names, k)
		}
		sort.Strings(names)
		vaults := make([]vaultRow, 0, len(names))
		for _, n := range names {
			v := s.Cfg.Vaults[n]
			vaults = append(vaults, vaultRow{
				Name:            n,
				Path:            v.Path,
				Kind:            v.Kind,
				DefaultWrite:    v.DefaultWrite,
				MatchPaths:      v.MatchPaths,
				MatchGitRemotes: v.MatchGitRemotes,
				AlwaysInclude:   v.AlwaysInclude,
				MaxNoteBytes:    v.MaxNoteBytes,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"config_path": cfgPath,
			"embeddings":  s.Cfg.Embeddings,
			"llm":         s.Cfg.LLM,
			"identity":    s.Cfg.Identity,
			"retrieval":   s.Cfg.Retrieval,
			"vaults":      vaults,
			"env_status": map[string]bool{
				"embeddings": envPresent(s.Cfg.Embeddings.APIKeyEnv),
				"llm":        envPresent(s.Cfg.LLM.APIKeyEnv),
			},
		})

	case http.MethodPut:
		var req struct {
			Embeddings *config.EmbeddingsConfig `json:"embeddings"`
			LLM        *config.LLMConfig        `json:"llm"`
			Identity   *config.IdentityConfig   `json:"identity"`
			Retrieval  *config.RetrievalConfig  `json:"retrieval"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if req.Embeddings != nil {
			e := *req.Embeddings
			if e.Provider == "" {
				e.Provider = "none"
			}
			if e.Dimensions <= 0 {
				e.Dimensions = 1024
			}
			if e.TimeoutMS <= 0 {
				e.TimeoutMS = 3000
			}
			if e.CosineThreshold <= 0 {
				e.CosineThreshold = 0.45
			}
			s.Cfg.Embeddings = e
		}
		if req.LLM != nil {
			l := *req.LLM
			if l.Provider == "" {
				l.Provider = "none"
			}
			if l.TimeoutMS <= 0 {
				l.TimeoutMS = 15000
			}
			s.Cfg.LLM = l
		}
		if req.Identity != nil {
			s.Cfg.Identity = *req.Identity
		}
		if req.Retrieval != nil {
			rt := *req.Retrieval
			if rt.DefaultTopK <= 0 {
				rt.DefaultTopK = 5
			}
			if rt.MaxSnippetChars <= 0 {
				rt.MaxSnippetChars = 400
			}
			if rt.RRFK <= 0 {
				rt.RRFK = 60
			}
			s.Cfg.Retrieval = rt
		}
		if err := config.Save(s.ConfigPath, s.Cfg); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		stats, _ := s.Store.EnsureFresh(r.Context(), s.Cfg)
		_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "config_update", Outcome: "ok", Detail: "embeddings=" + s.Cfg.Embeddings.Provider + " llm=" + s.Cfg.LLM.Provider})
		writeJSON(w, http.StatusOK, map[string]any{
			"saved": true,
			"stats": stats,
			"env_status": map[string]bool{
				"embeddings": envPresent(s.Cfg.Embeddings.APIKeyEnv),
				"llm":        envPresent(s.Cfg.LLM.APIKeyEnv),
			},
		})

	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET or PUT required"})
	}
}

func (s *Server) handleVaults(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	var req struct {
		Name            string   `json:"name"`
		Path            string   `json:"path"`
		Kind            string   `json:"kind"`
		DefaultWrite    string   `json:"default_write"`
		MatchPaths      []string `json:"match_paths"`
		MatchGitRemotes []string `json:"match_git_remotes"`
		AlwaysInclude   []string `json:"always_include"`
		InitIfMissing   bool     `json:"init_if_missing"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	name := strings.TrimSpace(req.Name)
	rawPath := strings.TrimSpace(req.Path)
	if name == "" || rawPath == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name and path are required"})
		return
	}
	abs, err := filepath.Abs(config.ExpandHome(rawPath))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	kind := req.Kind
	if kind != "org" {
		kind = "personal"
	}
	dw := req.DefaultWrite
	if dw == "" {
		if kind == "org" {
			dw = "propose"
		} else {
			dw = "direct"
		}
	}
	if req.InitIfMissing {
		if _, statErr := os.Stat(abs); os.IsNotExist(statErr) {
			if err := vault.InitWithOptions(abs, vault.InitOptions{NoScaffold: kind == "org", GitInit: true}); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
		}
	}
	s.cfgMu.Lock()
	s.Cfg.Vaults[name] = config.VaultConfig{
		Path:            abs,
		Kind:            kind,
		DefaultWrite:    dw,
		MatchPaths:      req.MatchPaths,
		MatchGitRemotes: req.MatchGitRemotes,
		AlwaysInclude:   req.AlwaysInclude,
		MaxNoteBytes:    8192,
	}
	saveErr := config.Save(s.ConfigPath, s.Cfg)
	snapCfg := s.scopedConfigForLocked(p)
	s.cfgMu.Unlock()
	if saveErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": saveErr.Error()})
		return
	}
	stats, _ := s.Store.RebuildOrUpdate(r.Context(), snapCfg, false)
	_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "vault_save", Vault: name, Outcome: "ok", Detail: abs})
	writeJSON(w, http.StatusOK, map[string]any{"vault": name, "path": abs, "stats": stats})
}

func (s *Server) scopedConfigForLocked(p principal) *config.Config {
	cloned := *s.Cfg
	cloned.Vaults = map[string]config.VaultConfig{}
	for name, vc := range s.Cfg.Vaults {
		if !p.allowsVault(name) {
			continue
		}
		cloned.Vaults[name] = vc
	}
	return &cloned
}

func (s *Server) handleVaultItem(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodDelete {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "DELETE required"})
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/v1/vaults/")
	name = strings.TrimSpace(strings.Trim(name, "/"))
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "vault name required"})
		return
	}
	s.cfgMu.Lock()
	if _, ok := s.Cfg.Vaults[name]; !ok {
		s.cfgMu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "vault not found"})
		return
	}
	delete(s.Cfg.Vaults, name)
	saveErr := config.Save(s.ConfigPath, s.Cfg)
	snapCfg := s.scopedConfigForLocked(p)
	s.cfgMu.Unlock()
	if saveErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": saveErr.Error()})
		return
	}
	if s.Store != nil && s.Store.DB != nil {
		_, _ = s.Store.DB.ExecContext(r.Context(), `DELETE FROM documents WHERE vault_id = ?`, name)
		_, _ = s.Store.DB.ExecContext(r.Context(), `DELETE FROM episodes WHERE vault_id = ?`, name)
		_, _ = s.Store.DB.ExecContext(r.Context(), `DELETE FROM episode_nodes WHERE vault_id = ?`, name)
		s.Store.InvalidateHot()
	}
	_, _ = s.Store.RebuildOrUpdate(r.Context(), snapCfg, false)
	_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "vault_remove", Vault: name, Outcome: "ok"})
	writeJSON(w, http.StatusOK, map[string]any{"removed": name})
}

func (s *Server) handleHarnesses(w http.ResponseWriter, r *http.Request, p principal) {
	home, _ := os.UserHomeDir()
	type hInfo struct {
		ID        string `json:"id"`
		Label     string `json:"label"`
		Detected  bool   `json:"detected"`
		Connected bool   `json:"connected"`
		Marker    string `json:"marker"`
	}
	defs := []struct{ id, label, rel string }{
		{"claude", "Claude Code", ".claude"},
		{"cursor", "Cursor", ".cursor"},
		{"codex", "Codex", ".codex"},
		{"antigravity", "Antigravity", ".gemini"},
		{"hermes", "Hermes", ".hermes"},
		{"pi", "Pi", ".pi"},
	}
	out := make([]hInfo, 0, len(defs))
	for _, d := range defs {
		marker := filepath.Join(home, d.rel)
		_, err := os.Stat(marker)
		info := hInfo{ID: d.id, Label: d.label, Detected: err == nil, Marker: "~/" + d.rel}
		if info.Detected {
			// A dry run that would change nothing means memtwig is already wired in.
			if res, ierr := install.Install(d.id, "", home, true); ierr == nil && !res.Changed {
				info.Connected = true
			}
		}
		out = append(out, info)
	}
	writeJSON(w, http.StatusOK, map[string]any{"harnesses": out})
}

func (s *Server) handleHarnessInstall(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/v1/harnesses/")
	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) != 2 || parts[1] != "install" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expected /api/v1/harnesses/<id>/install"})
		return
	}
	res, err := install.Install(parts[0], "", "", false)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "harness_install", Outcome: "ok", Detail: parts[0]})
	writeJSON(w, http.StatusOK, res)
}

func ListenAndServe(ctx context.Context, addr string, srv *Server) error {
	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()
	return httpSrv.ListenAndServe()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func safeJoin(root, rel string) (string, error) {
	cleanRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	target, err := filepath.Abs(filepath.Join(cleanRoot, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	if target != cleanRoot && !strings.HasPrefix(target, cleanRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("path traversal rejected: %s", rel)
	}
	return target, nil
}

// hasDotPrefixedSegment reports whether any slash-separated segment of rel
// starts with ".". Note endpoints must never touch those paths: episodic
// logs under .episodes/ are only reachable through /api/v1/episodes.
func hasDotPrefixedSegment(rel string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func hiddenNotePathMessage(rel string) string {
	return fmt.Sprintf("refusing to access hidden path %q: dot-prefixed segments are not notes. Episodic memory under .episodes/ is only available through the episodic endpoints (/api/v1/episodes, /api/v1/episodes/compress, ...)", rel)
}

// principalAllowsPath reports whether p's RBAC scope (vault allowlist + PathGlobs) covers relPath in vName.
func (s *Server) principalAllowsPath(p principal, vName, relPath string) bool {
	for _, av := range s.activeVaultsFor(p, vName) {
		if av.Name == vName && av.AllowsPath(relPath) {
			return true
		}
	}
	return false
}

// scanWriteSecrets runs the shared write-time secret scanner (patterns + configured env literals).
func (s *Server) scanWriteSecrets(content string) []lint.SecretFinding {
	return lint.ScanSecrets(content, config.ExtractSecretLiterals(s.Cfg.EffectiveScanEnvFiles()))
}
