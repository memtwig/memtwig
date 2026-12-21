package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/embed"
	"github.com/memtwig/memtwig/internal/scope"
	"github.com/memtwig/memtwig/internal/search"
	"github.com/memtwig/memtwig/internal/vault"
)

const (
	maxPanelNoteBodyBytes = 1 << 20 // 1 MiB
	defaultPanelSearchN   = 20
	maxPanelSearchN       = 100
)

var (
	rePanelMDLink   = regexp.MustCompile(`\]\(([^)#\s]+\.md)\)`)
	rePanelWikiLink = regexp.MustCompile(`\[\[([^\]]+)\]\]`)
	rePanelDecArrow = regexp.MustCompile(`->\s+([A-Za-z0-9_./-]+\.md)`)
	rePanelPathRef  = regexp.MustCompile(`\b([A-Za-z0-9_-]+/[A-Za-z0-9_./-]+\.md)\b`)
)

// handleAuthMe serves GET /api/v1/auth/me with enriched account, subscription,
// storage, MCP URL, and staging stub metadata while staying backwards-compatible
// with {user, tenant, passkeys_count}.
func (s *CloudServer) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	u, t, readOnly, sess, err := s.authenticateUserAndTenantSession(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	creds, _ := s.store.ListWebAuthnCredentialsByUser(r.Context(), u.ID)

	// 1-tap passkey prompt eligibility: only a fresh cookie session may register
	// (same bound as passkey registration, PasskeyRegisterMaxSessionAge); OAuth
	// Bearer callers have no cookie session (sess == nil) and never qualify.
	passkeyCanRegister := s.passkeys != nil && sess != nil && !sess.CreatedAt.IsZero() &&
		s.now().UTC().Sub(sess.CreatedAt) <= PasskeyRegisterMaxSessionAge
	passkeyPromptEligible := passkeyCanRegister && len(creds) == 0

	mcpURL := ""
	if s.oauth != nil {
		mcpURL = s.oauth.resourceURL
		if mcpURL == "" && s.oauth.issuer != "" {
			mcpURL = strings.TrimRight(s.oauth.issuer, "/") + "/mcp"
		}
	}

	subPayload := map[string]any{
		"plan":               t.Plan,
		"status":             t.Status,
		"current_period_end": nil,
		"has_customer":       false,
	}
	if sub, subErr := s.store.GetSubscriptionByTenant(r.Context(), t.ID); subErr == nil {
		subPayload["status"] = sub.Status
		subPayload["current_period_end"] = sub.CurrentPeriodEnd
		subPayload["has_customer"] = strings.TrimSpace(sub.StripeCustomerID) != ""
	}

	usedBytes := t.StorageBytes
	if usedBytes == 0 && s.tenants != nil {
		if rootDir, _, _, _, dErr := s.tenants.tenantDirs(t.ID); dErr == nil {
			if sz, bErr := TenantStorageBytes(rootDir); bErr == nil {
				usedBytes = sz
			}
		}
	}
	maxBytes := s.maxTenantBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxTenantBytes
	}

	billingStub := s.billing != nil && s.billing.StubEnabled()
	activeStubs := s.effectiveActiveStubs(billingStub)

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"user":                    u,
		"tenant":                  t,
		"passkeys_count":          len(creds),
		"passkey_can_register":    passkeyCanRegister,
		"passkey_prompt_eligible": passkeyPromptEligible,
		"mcp_url":                 mcpURL,
		"is_read_only":            readOnly,
		"subscription":            subPayload,
		"storage": map[string]int64{
			"used_bytes": usedBytes,
			"max_bytes":  maxBytes,
		},
		"billing_stub": billingStub,
		"stub_mode":    len(activeStubs) > 0,
		"active_stubs": activeStubs,
	})
}

func (s *CloudServer) authenticateUserAndTenant(r *http.Request) (User, Tenant, bool, error) {
	u, t, readOnly, _, err := s.authenticateUserAndTenantSession(r)
	return u, t, readOnly, err
}

// authenticateUserAndTenantSession additionally returns the cookie WebSession
// (nil for OAuth Bearer auth) so callers can apply session-age rules.
func (s *CloudServer) authenticateUserAndTenantSession(r *http.Request) (User, Tenant, bool, *WebSession, error) {
	if s.sessions != nil {
		if u, t, sess, err := s.sessions.AuthenticateRequest(r); err == nil {
			sessCopy := sess
			return u, t, t.IsReadOnly(), &sessCopy, nil
		}
	}
	if strings.HasPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ") {
		p, err := s.oauth.Authenticate(r)
		if err != nil {
			return User{}, Tenant{}, true, nil, err
		}
		u, err := s.store.GetUserByID(r.Context(), p.UserID)
		if err != nil {
			return User{}, Tenant{}, true, nil, err
		}
		t, err := s.store.GetTenantByID(r.Context(), p.TenantID)
		if err != nil {
			return User{}, Tenant{}, true, nil, err
		}
		return u, t, p.ReadOnly || t.IsReadOnly(), nil, nil
	}
	return User{}, Tenant{}, true, nil, ErrUnauthorized
}

func (s *CloudServer) effectiveActiveStubs(billingStub bool) []string {
	seen := make(map[string]bool, len(s.activeStubs)+2)
	out := make([]string, 0, len(s.activeStubs)+2)
	add := func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, name := range s.activeStubs {
		add(name)
	}
	if billingStub {
		add("MEMTWIG_CLOUD_BILLING_STUB")
	}
	if s.tenants != nil && strings.EqualFold(s.tenants.EmbeddingsConfig().Provider, "stub") {
		add("MEMTWIG_CLOUD_EMBED_PROVIDER=stub")
	}
	return out
}

type cloudNoteSummary struct {
	Path        string `json:"path"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	Updated     string `json:"updated"`
	Folder      string `json:"folder"`
	SizeBytes   int64  `json:"size_bytes"`
	Excerpt     string `json:"excerpt"`
	InAIContext bool   `json:"in_ai_context"`
}

type cloudNoteDetail struct {
	Path        string `json:"path"`
	Title       string `json:"title"`
	Content     string `json:"content"`
	Status      string `json:"status"`
	Updated     string `json:"updated"`
	SizeBytes   int64  `json:"size_bytes"`
	InAIContext bool   `json:"in_ai_context"`
}

// handleNotes serves GET /api/v1/notes for the authenticated tenant.
func (s *CloudServer) handleNotes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, readOnly, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	notesOut := make([]cloudNoteSummary, 0)
	foldersOut := make([]string, 0)
	err = s.tenants.WithTenantRead(r.Context(), t.ID, TenantOptions{ReadOnly: readOnly}, func(tc *TenantContext) error {
		notes, wErr := walkPanelNotes(tc.VaultDir)
		if wErr != nil {
			return wErr
		}
		if dirs, dErr := listVaultFolders(tc.VaultDir); dErr == nil {
			foldersOut = dirs
		}
		for _, n := range notes {
			notesOut = append(notesOut, cloudNoteSummary{
				Path:        n.RelPath,
				Title:       n.Title,
				Status:      n.Status,
				Updated:     n.Updated,
				Folder:      noteFolder(n.RelPath),
				SizeBytes:   n.SizeBytes,
				Excerpt:     noteExcerpt(n.Body, 160),
				InAIContext: !isPrivatePath(n.RelPath),
			})
		}
		return nil
	})
	if err != nil {
		log.Printf("[cloud-panel] notes list tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	sort.Slice(notesOut, func(i, j int) bool {
		return notesOut[i].Path < notesOut[j].Path
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"notes": notesOut, "folders": foldersOut})
}

// handleNote dispatches GET, PUT, and DELETE /api/v1/note.
func (s *CloudServer) handleNote(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleNoteGet(w, r)
	case http.MethodPut:
		s.handleNotePut(w, r)
	case http.MethodDelete:
		s.handleNoteDelete(w, r)
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}

func (s *CloudServer) handleNoteGet(w http.ResponseWriter, r *http.Request) {
	t, readOnly, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	rawPath := r.URL.Query().Get("path")

	var detail cloudNoteDetail
	var invalidPath, notFound bool
	err = s.tenants.WithTenantRead(r.Context(), t.ID, TenantOptions{ReadOnly: readOnly}, func(tc *TenantContext) error {
		rel, _, pErr := validateCloudNotePath(tc.VaultDir, rawPath)
		if pErr != nil {
			invalidPath = true
			return nil
		}
		n, rErr := vault.ParseNote(DefaultVaultName, tc.VaultDir, rel)
		if errors.Is(rErr, os.ErrNotExist) {
			notFound = true
			return nil
		}
		if rErr != nil {
			return rErr
		}
		detail = cloudNoteDetail{
			Path:        n.RelPath,
			Title:       n.Title,
			Content:     n.Raw,
			Status:      n.Status,
			Updated:     n.Updated,
			SizeBytes:   n.SizeBytes,
			InAIContext: !isPrivatePath(n.RelPath),
		}
		return nil
	})
	if err != nil {
		log.Printf("[cloud-panel] note get tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	if invalidPath {
		writeJSONError(w, http.StatusBadRequest, "invalid_path")
		return
	}
	if notFound {
		writeJSONError(w, http.StatusNotFound, "not_found")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, detail)
}

func (s *CloudServer) handleNotePut(w http.ResponseWriter, r *http.Request) {
	t, readOnly, isCookieAuth, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if isCookieAuth && s.sessions != nil && !s.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
	if readOnly {
		writeJSONError(w, http.StatusForbidden, "write_permission_required")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxPanelNoteBodyBytes)
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json")
		return
	}

	var detail cloudNoteDetail
	var invalidPath, quotaExceeded bool
	var usedBytes int64

	err = s.tenants.WithTenant(r.Context(), t.ID, TenantOptions{ReadOnly: false}, func(tc *TenantContext) error {
		rel, abs, pErr := validateCloudNotePath(tc.VaultDir, req.Path)
		if pErr != nil {
			invalidPath = true
			return nil
		}

		if s.maxTenantBytes > 0 {
			curBytes, bErr := TenantStorageBytes(tc.RootDir)
			if bErr != nil {
				return fmt.Errorf("measure tenant storage: %w", bErr)
			}
			incoming := int64(len(req.Content))
			if curBytes+incoming > s.maxTenantBytes {
				if ran, gcErr := compactTenantGit(r.Context(), tc.GitDir, tc.VaultDir); gcErr != nil {
					log.Printf("[cloud-panel] tenant=%s git gc: %v", t.ID, gcErr)
				} else if ran {
					if curBytes, bErr = TenantStorageBytes(tc.RootDir); bErr != nil {
						return fmt.Errorf("measure tenant storage: %w", bErr)
					}
				}
			}
			if curBytes+incoming > s.maxTenantBytes {
				quotaExceeded = true
				return nil
			}
		}

		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(abs, []byte(req.Content), 0o600); err != nil {
			return err
		}
		if _, err := tc.Store.EnsureFresh(r.Context(), tc.Cfg); err != nil {
			log.Printf("[cloud-panel] EnsureFresh after write tenant=%s: %v", t.ID, err)
		}
		if _, err := gitCommitAll(r.Context(), tc.GitDir, tc.VaultDir, "user: panel write "+rel); err != nil {
			log.Printf("[cloud-panel] git commit after write tenant=%s: %v", t.ID, err)
		}
		if sz, bErr := TenantStorageBytes(tc.RootDir); bErr == nil {
			usedBytes = sz
		}
		n, rErr := vault.ParseNote(DefaultVaultName, tc.VaultDir, rel)
		if rErr != nil {
			return rErr
		}
		detail = cloudNoteDetail{
			Path:        n.RelPath,
			Title:       n.Title,
			Content:     n.Raw,
			Status:      n.Status,
			Updated:     n.Updated,
			SizeBytes:   n.SizeBytes,
			InAIContext: !isPrivatePath(n.RelPath),
		}
		return nil
	})
	if err != nil {
		log.Printf("[cloud-panel] note put tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	if invalidPath {
		writeJSONError(w, http.StatusBadRequest, "invalid_path")
		return
	}
	if quotaExceeded {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "quota_exceeded")
		return
	}

	if usedBytes > 0 {
		_ = s.store.UpdateTenantStorageBytes(r.Context(), t.ID, usedBytes, s.now().UTC())
	}
	if s.workers != nil {
		s.workers.OnTenantMutated(r.Context(), t.ID)
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *CloudServer) handleNoteDelete(w http.ResponseWriter, r *http.Request) {
	t, readOnly, isCookieAuth, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if isCookieAuth && s.sessions != nil && !s.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
	if readOnly {
		writeJSONError(w, http.StatusForbidden, "write_permission_required")
		return
	}

	rawPath := r.URL.Query().Get("path")
	var deletedPath string
	var invalidPath, notFound bool
	var usedBytes int64

	err = s.tenants.WithTenant(r.Context(), t.ID, TenantOptions{ReadOnly: false}, func(tc *TenantContext) error {
		rel, abs, pErr := validateCloudNotePath(tc.VaultDir, rawPath)
		if pErr != nil {
			invalidPath = true
			return nil
		}
		if _, sErr := os.Stat(abs); errors.Is(sErr, os.ErrNotExist) {
			notFound = true
			return nil
		} else if sErr != nil {
			return sErr
		}
		if err := os.Remove(abs); err != nil {
			return err
		}
		if _, err := tc.Store.EnsureFresh(r.Context(), tc.Cfg); err != nil {
			log.Printf("[cloud-panel] EnsureFresh after delete tenant=%s: %v", t.ID, err)
		}
		if _, err := gitCommitAll(r.Context(), tc.GitDir, tc.VaultDir, "user: panel delete "+rel); err != nil {
			log.Printf("[cloud-panel] git commit after delete tenant=%s: %v", t.ID, err)
		}
		if sz, bErr := TenantStorageBytes(tc.RootDir); bErr == nil {
			usedBytes = sz
		}
		deletedPath = rel
		return nil
	})
	if err != nil {
		log.Printf("[cloud-panel] note delete tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	if invalidPath {
		writeJSONError(w, http.StatusBadRequest, "invalid_path")
		return
	}
	if notFound {
		writeJSONError(w, http.StatusNotFound, "not_found")
		return
	}

	_ = s.store.UpdateTenantStorageBytes(r.Context(), t.ID, usedBytes, s.now().UTC())
	if s.workers != nil {
		s.workers.OnTenantMutated(r.Context(), t.ID)
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "deleted",
		"path":   deletedPath,
	})
}

// handleSearch serves GET /api/v1/search?q=...&n=20 for the authenticated tenant.
// Query embedding runs BEFORE acquiring the tenant lock (Vera V3 pattern) with a short timeout.
func (s *CloudServer) handleSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, readOnly, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSONError(w, http.StatusBadRequest, "query_required")
		return
	}
	limit := defaultPanelSearchN
	if raw := strings.TrimSpace(r.URL.Query().Get("n")); raw != "" {
		if n, convErr := strconv.Atoi(raw); convErr == nil && n > 0 {
			if n > maxPanelSearchN {
				n = maxPanelSearchN
			}
			limit = n
		}
	}

	// Embed the search query BEFORE taking the tenant lock (Vera V3).
	queryEmb := s.tenants.EmbeddingsConfig()
	var queryVec []float32
	var queryEmbedFailed bool
	if queryEmb.Provider != "" && queryEmb.Provider != "none" {
		queryVec, queryEmbedFailed = embedPanelQuery(r.Context(), t.ID, queryEmb, q)
	}

	var results []search.Result
	var warn string
	err = s.tenants.WithTenantRead(r.Context(), t.ID, TenantOptions{ReadOnly: readOnly}, func(tc *TenantContext) error {
		if !tc.IndexFresh {
			_, _ = tc.Store.EnsureFresh(r.Context(), tc.Cfg)
		}

		searchCfg := tc.Cfg
		if queryEmb.Provider != "" && queryEmb.Provider != "none" {
			cp := *tc.Cfg
			threshold := cp.Embeddings.CosineThreshold
			cp.Embeddings = queryEmb
			if cp.Embeddings.CosineThreshold == 0 {
				cp.Embeddings.CosineThreshold = threshold
			}
			if cp.Embeddings.CosineThreshold == 0 {
				cp.Embeddings.CosineThreshold = config.Default().Embeddings.CosineThreshold
			}
			searchCfg = &cp
		}

		active := []scope.ActiveVault{{
			Name:       DefaultVaultName,
			Config:     tc.Cfg.Vaults[DefaultVaultName],
			FullAccess: true,
		}}
		var qErr error
		results, warn, qErr = search.Query(r.Context(), tc.Store, searchCfg, active, q, search.Options{
			TopK:        limit,
			QueryVector: queryVec,
			NoVectors:   queryEmbedFailed || (queryEmb.Provider != "" && queryEmb.Provider != "none" && len(queryVec) == 0),
		})
		if qErr == nil {
			// The shared index deliberately excludes top-level private/ notes
			// (hidden from AI/MCP), but the owner's own Studio search must still
			// find them: supplement with a direct filesystem scan of private notes.
			results = appendPrivatePanelSearchResults(tc.VaultDir, q, results, limit)
		}
		return qErr
	})
	if err != nil {
		log.Printf("[cloud-panel] search tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "search_failed")
		return
	}

	if results == nil {
		results = []search.Result{}
	}
	resp := map[string]any{
		"query":   q,
		"results": results,
	}
	if warn != "" || queryEmbedFailed {
		// Never expose raw provider errors (endpoint URL, account id) to the client.
		resp["warning"] = "semantic search unavailable, falling back to keyword search"
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

func embedPanelQuery(ctx context.Context, tenantID string, cfg config.EmbeddingsConfig, query string) ([]float32, bool) {
	ctx, cancel := context.WithTimeout(ctx, queryEmbedHardTimeout)
	defer cancel()
	vecs, err := embed.New(cfg).Embed(ctx, []string{query})
	if err != nil || len(vecs) != 1 || len(vecs[0]) == 0 {
		log.Printf("[cloud-panel] tenant=%s query embedding failed: %v", tenantID, err)
		return nil, true
	}
	return vecs[0], false
}

type cloudGraphNode struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"` // note
	Label       string `json:"label"`
	Path        string `json:"path"`
	Folder      string `json:"folder"`
	Status      string `json:"status,omitempty"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	InAIContext bool   `json:"in_ai_context"`
}

type cloudGraphEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Kind   string `json:"kind"` // link | decision
}

// handleGraph serves GET /api/v1/graph for the authenticated tenant's single vault.
func (s *CloudServer) handleGraph(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, readOnly, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	nodes := make([]cloudGraphNode, 0)
	edges := make([]cloudGraphEdge, 0)
	edgeSeen := map[string]bool{}
	addEdge := func(src, dst, kind string) {
		if src == dst || src == "" || dst == "" {
			return
		}
		k := src + "->" + dst
		if edgeSeen[k] {
			return
		}
		edgeSeen[k] = true
		edges = append(edges, cloudGraphEdge{Source: src, Target: dst, Kind: kind})
	}

	err = s.tenants.WithTenantRead(r.Context(), t.ID, TenantOptions{ReadOnly: readOnly}, func(tc *TenantContext) error {
		notes, wErr := walkPanelNotes(tc.VaultDir)
		if wErr != nil {
			return wErr
		}
		byPath := make(map[string]string, len(notes))
		byBase := make(map[string]string, len(notes))
		for _, n := range notes {
			nid := "note:" + n.RelPath
			byPath[n.RelPath] = nid
			base := strings.TrimSuffix(filepath.Base(n.RelPath), ".md")
			byBase[strings.ToLower(base)] = nid

			label := n.Title
			if label == "" {
				label = n.RelPath
			}
			folder := noteFolder(n.RelPath)
			if folder == "" {
				folder = "root"
			}
			nodes = append(nodes, cloudGraphNode{
				ID:          nid,
				Kind:        "note",
				Label:       label,
				Path:        n.RelPath,
				Folder:      folder,
				Status:      n.Status,
				SizeBytes:   n.SizeBytes,
				InAIContext: !isPrivatePath(n.RelPath),
			})
		}

		for _, n := range notes {
			srcID := byPath[n.RelPath]
			noteDir := filepath.Dir(n.RelPath)
			resolveRef := func(ref string) string {
				ref = strings.TrimSpace(strings.TrimPrefix(filepath.ToSlash(ref), "/"))
				if idx := strings.IndexByte(ref, '|'); idx >= 0 {
					ref = strings.TrimSpace(ref[:idx])
				}
				if idx := strings.IndexByte(ref, '#'); idx >= 0 {
					ref = strings.TrimSpace(ref[:idx])
				}
				if ref == "" {
					return ""
				}
				if id, ok := byPath[ref]; ok {
					return id
				}
				if !strings.HasSuffix(strings.ToLower(ref), ".md") {
					if id, ok := byPath[ref+".md"]; ok {
						return id
					}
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

			for _, m := range rePanelDecArrow.FindAllStringSubmatch(n.Raw, -1) {
				if dst := resolveRef(m[1]); dst != "" {
					addEdge(srcID, dst, "decision")
				}
			}
			for _, m := range rePanelMDLink.FindAllStringSubmatch(n.Raw, -1) {
				if dst := resolveRef(m[1]); dst != "" {
					addEdge(srcID, dst, "link")
				}
			}
			for _, m := range rePanelWikiLink.FindAllStringSubmatch(n.Raw, -1) {
				if dst := resolveRef(m[1]); dst != "" {
					addEdge(srcID, dst, "link")
				}
			}
			for _, m := range rePanelPathRef.FindAllStringSubmatch(n.Raw, -1) {
				if dst := resolveRef(m[1]); dst != "" {
					addEdge(srcID, dst, "link")
				}
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("[cloud-panel] graph tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Path < nodes[j].Path })
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes, "edges": edges})
}

// handleCuratorRun serves POST /api/v1/curator/run to enqueue an immediate curator job
// for the authenticated tenant. Rate-limited to 1/min per tenant.
func (s *CloudServer) handleCuratorRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, readOnly, isCookieAuth, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if isCookieAuth && s.sessions != nil && !s.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
	if readOnly {
		writeJSONError(w, http.StatusForbidden, "write_permission_required")
		return
	}
	if s.workers == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "curator_unavailable")
		return
	}
	if !s.rl.Allow("curator:run:"+t.ID, 1, time.Minute) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited")
		return
	}

	// Mark dirty BEFORE enqueueing: a manual run on a clean tenant must still
	// execute runCurateJob and record a visible CuratorRun (never a silent no-op).
	if err := s.store.MarkTenantDirty(r.Context(), t.ID, s.now().UTC()); err != nil {
		log.Printf("[cloud-panel] curator run mark dirty tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	enqueued, err := s.workers.EnqueueCurateJob(r.Context(), t.ID)
	if err != nil {
		log.Printf("[cloud-panel] curator run enqueue tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	if enqueued {
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "already_queued"})
}

// walkPanelNotes lists the vault notes the owner's Studio may see: like
// vault.WalkNotes, but top-level private/ notes are included (the Studio is
// the user's own surface; private notes are hidden from AI/MCP/curator, not
// from their owner). Nested private/archive dirs keep the WalkNotes behavior.
func walkPanelNotes(vaultDir string) ([]vault.Note, error) {
	var notes []vault.Note
	err := filepath.WalkDir(vaultDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			switch name {
			case ".git", ".curator", "archive", "archivio", "bin", "node_modules":
				return filepath.SkipDir
			case "private":
				if rel, rErr := filepath.Rel(vaultDir, p); rErr != nil || strings.Contains(filepath.ToSlash(rel), "/") {
					return filepath.SkipDir // nested private dirs stay hidden, as before
				}
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(name), ".md") {
			return nil
		}
		rel, rErr := filepath.Rel(vaultDir, p)
		if rErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == "index.md" || rel == "README.md" {
			return nil
		}
		note, pErr := vault.ParseNote(DefaultVaultName, vaultDir, rel)
		if pErr != nil {
			return nil
		}
		notes = append(notes, note)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(notes, func(i, j int) bool { return notes[i].RelPath < notes[j].RelPath })
	return notes, nil
}

// appendPrivatePanelSearchResults supplements index hits with matches from
// private notes, which the shared index intentionally never contains. Case-
// variant private notes may already be indexed, so paths are de-duplicated.
func appendPrivatePanelSearchResults(vaultDir, query string, results []search.Result, limit int) []search.Result {
	terms := panelQueryTerms(query)
	if len(terms) == 0 {
		return results
	}
	seen := make(map[string]bool, len(results))
	for _, r := range results {
		seen[filepath.ToSlash(r.Path)] = true
	}
	notes, err := walkPanelNotes(vaultDir)
	if err != nil {
		return results
	}
	for _, n := range notes {
		if !isPrivatePath(n.RelPath) || seen[n.RelPath] {
			continue
		}
		body := n.Body
		if strings.TrimSpace(body) == "" {
			body = n.Raw
		}
		haystack := strings.ToLower(n.RelPath + "\n" + n.Title + "\n" + body)
		matched := false
		for _, term := range terms {
			if strings.Contains(haystack, term) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		results = append(results, search.Result{
			Vault:     DefaultVaultName,
			Path:      n.RelPath,
			Title:     n.Title,
			Snippet:   noteExcerpt(body, 200),
			Status:    n.Status,
			UpdatedAt: n.Updated,
		})
		seen[n.RelPath] = true
	}
	if limit > 0 && len(results) > limit {
		results = results[:limit]
	}
	return results
}

func panelQueryTerms(query string) []string {
	var terms []string
	for _, f := range strings.Fields(strings.ToLower(query)) {
		t := strings.Trim(f, "\"'`()[]{}<>.,;:!?*")
		if len([]rune(t)) >= 3 {
			terms = append(terms, t)
		}
	}
	return terms
}

// validateCloudNotePath enforces strict path validation for tenant vault notes:
// - no null bytes, no backslashes, no traversal (".."), no absolute escape
// - no dot-prefixed segments (.git, .curator, .env, etc.)
// - no SQLite index files (index.db*)
// - must end with .md (case-insensitive)
// - must stay inside vaultDir even across symlinks.
func validateCloudNotePath(vaultDir, rawPath string) (rel string, abs string, err error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) || strings.ContainsRune(trimmed, '\\') {
		return "", "", errors.New("invalid path")
	}
	trimmed = strings.TrimPrefix(trimmed, "/")
	if trimmed == "" {
		return "", "", errors.New("empty path")
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", "", errors.New("invalid path segment")
		}
		low := strings.ToLower(seg)
		if low == "index.db" || low == "index.db-wal" || low == "index.db-shm" {
			return "", "", errors.New("reserved filename")
		}
	}
	clean := filepath.ToSlash(filepath.Clean(trimmed))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || !strings.HasSuffix(strings.ToLower(clean), ".md") {
		return "", "", errors.New("path must be a relative .md file")
	}
	joined, err := vault.SafeJoin(vaultDir, clean)
	if err != nil {
		return "", "", err
	}
	// Symlink escape guard: resolve real vaultDir and the deepest existing ancestor of joined.
	realVault, err := filepath.EvalSymlinks(vaultDir)
	if err != nil {
		realVault, err = filepath.Abs(vaultDir)
		if err != nil {
			return "", "", err
		}
	}
	check := joined
	for {
		if resolved, sErr := filepath.EvalSymlinks(check); sErr == nil {
			if resolved != realVault && !strings.HasPrefix(resolved, realVault+string(os.PathSeparator)) {
				return "", "", errors.New("symlink escape rejected")
			}
			break
		}
		parent := filepath.Dir(check)
		if parent == check {
			break
		}
		check = parent
	}
	return clean, joined, nil
}

func noteFolder(relPath string) string {
	dir := filepath.ToSlash(filepath.Dir(relPath))
	if dir == "." || dir == "/" {
		return ""
	}
	return dir
}

func noteExcerpt(body string, maxRunes int) string {
	for _, rawLine := range strings.Split(body, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || line == "---" {
			continue
		}
		low := strings.ToLower(line)
		if strings.HasPrefix(low, "aggiornato:") || strings.HasPrefix(low, "updated:") ||
			strings.HasPrefix(low, "stato:") || strings.HasPrefix(low, "status:") ||
			strings.HasPrefix(low, "valido dal:") || strings.HasPrefix(low, "valid_from:") {
			continue
		}
		r := []rune(line)
		if len(r) > maxRunes {
			return string(r[:maxRunes]) + "..."
		}
		return line
	}
	return ""
}
