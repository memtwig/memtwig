package cloud

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/memtwig/memtwig/internal/lint"
)

const (
	DefaultMaxImportBytes = 25 * 1024 * 1024 // 25 MiB upload cap

	maxImportMDEntryBytes      = 256 * 1024       // 256 KiB per .md entry
	maxImportConvEntryBytes    = 10 * 1024 * 1024 // 10 MiB for conversations.json inside ZIP
	maxImportTotalDecompressed = 50 * 1024 * 1024 // 50 MiB cumulative decompressed cap
	maxImportCompressionRatio  = 100              // 100:1 max ratio
	maxImportZIPFiles          = 1500
	maxImportFolderDepth       = 8

	maxImportNoteBytes     = 16 * 1024 // 16 KiB single markdown note cap
	maxImportConvNoteBytes = 6 * 1024  // 6 KiB per ChatGPT/Claude conversation
	maxImportWarnings      = 50

	importRateLimit  = 5
	importRateWindow = time.Hour
	importDirName    = ".imports"
)

const (
	ImportSourceObsidianZIP = "obsidian_zip"
	ImportSourceMarkdownZIP = "markdown_zip"
	ImportSourceChatGPTJSON = "chatgpt_json"
	ImportSourceClaudeJSON  = "claude_json"
	ImportSourceChatGPTZIP  = "chatgpt_zip"
	ImportSourceClaudeZIP   = "claude_zip"
)

var (
	errUnsupportedImportFormat = errors.New("unsupported import format")
	errImportTooLarge          = errors.New("import upload exceeds maximum size")
	errImportQuotaExceeded     = errors.New("import exceeds remaining tenant storage quota")

	reTrustHeader = regexp.MustCompile(`(?im)^\s*trust\s*:`)
)

type importJobPayload struct {
	ImportID   string `json:"import_id"`
	Target     string `json:"target"` // "imported" (default) or "root"
	SourceKind string `json:"source_kind"`
}

type preparedImportNote struct {
	RelPath  string
	Content  string
	Modified time.Time // source mtime when known (Obsidian hub/recency ranking)
}

type importParseResult struct {
	FilesTotal   int
	Notes        []preparedImportNote
	NotesSkipped int
	Warnings     []string
	// Provider and Convs carry redacted conversation turns for the distillation pipeline
	// (ChatGPT/Claude sources only).
	Provider string
	Convs    []*distillConv
}

func (r *importParseResult) addWarning(msg string) {
	if len(r.Warnings) < maxImportWarnings {
		r.Warnings = append(r.Warnings, msg)
	}
}

// handleImports dispatches GET /api/v1/imports and POST /api/v1/imports.
func (s *CloudServer) handleImports(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleListImports(w, r)
	case http.MethodPost:
		s.handleCreateImport(w, r)
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}

func (s *CloudServer) handleListImports(w http.ResponseWriter, r *http.Request) {
	t, _, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	jobs, err := s.store.ListImportJobs(r.Context(), t.ID, 10)
	if err != nil {
		log.Printf("[cloud-import] list tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	if jobs == nil {
		jobs = []ImportJob{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"imports": jobs})
}

// handleImportByID serves GET /api/v1/imports/{id}.
func (s *CloudServer) handleImportByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, _, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/imports/")
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "/") {
		writeJSONError(w, http.StatusBadRequest, "invalid_import_id")
		return
	}
	ij, err := s.store.GetImportJob(r.Context(), t.ID, id)
	if errors.Is(err, ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "not_found")
		return
	}
	if err != nil {
		log.Printf("[cloud-import] get tenant=%s id=%s: %v", t.ID, id, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ij)
}

func (s *CloudServer) handleCreateImport(w http.ResponseWriter, r *http.Request) {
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
		writeJSONError(w, http.StatusServiceUnavailable, "import_unavailable")
		return
	}
	if !s.rl.Allow("import:"+t.ID, importRateLimit, importRateWindow) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited")
		return
	}

	// Extend read deadline for large uploads since httpSrv.ReadTimeout is 30s.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))

	maxImport := s.maxImportBytes
	if maxImport <= 0 {
		maxImport = DefaultMaxImportBytes
	}
	maxTenant := s.maxTenantBytes
	if maxTenant <= 0 {
		maxTenant = DefaultMaxTenantBytes
	}

	rootDir, _, _, _, err := s.tenants.tenantDirs(t.ID)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_tenant")
		return
	}
	curBytes := t.StorageBytes
	if sz, szErr := TenantStorageBytes(rootDir); szErr == nil && sz > curBytes {
		curBytes = sz
	}
	remainingQuota := maxTenant - curBytes
	if remainingQuota <= 0 {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "quota_exceeded")
		return
	}

	target := strings.TrimSpace(r.URL.Query().Get("target"))
	if target != "" && target != "imported" && target != "root" {
		writeJSONError(w, http.StatusBadRequest, "invalid_target")
		return
	}

	importID := randomID("imp")
	importsDir := filepath.Join(rootDir, importDirName)
	if err := os.MkdirAll(importsDir, 0o700); err != nil {
		log.Printf("[cloud-import] mkdir staging tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "storage_error")
		return
	}
	tmpPath := filepath.Join(importsDir, importID+".tmp")
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	filename, formTarget, written, err := streamImportUpload(r, tmpPath, maxImport, remainingQuota)
	if err != nil {
		switch {
		case errors.Is(err, errImportTooLarge):
			writeJSONError(w, http.StatusRequestEntityTooLarge, "upload_too_large")
		case errors.Is(err, errImportQuotaExceeded):
			writeJSONError(w, http.StatusRequestEntityTooLarge, "quota_exceeded")
		default:
			writeJSONError(w, http.StatusBadRequest, "invalid_upload")
		}
		return
	}
	if written == 0 {
		writeJSONError(w, http.StatusBadRequest, "empty_upload")
		return
	}
	if formTarget != "" {
		if formTarget != "imported" && formTarget != "root" {
			writeJSONError(w, http.StatusBadRequest, "invalid_target")
			return
		}
		target = formTarget
	}
	if target == "" {
		target = "imported"
	}

	sourceKind, err := detectImportFormat(tmpPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "unsupported_format")
		return
	}

	now := s.now().UTC()
	jobID := randomID("job")
	payloadBytes, err := json.Marshal(importJobPayload{
		ImportID:   importID,
		Target:     target,
		SourceKind: sourceKind,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "encode_error")
		return
	}

	ij := ImportJob{
		ID:         importID,
		TenantID:   t.ID,
		SourceKind: sourceKind,
		Filename:   sanitizeDisplayFilename(filename),
		Status:     "queued",
		Warnings:   []string{},
		CreatedAt:  now,
	}
	if err := s.store.CreateImportJob(r.Context(), ij); err != nil {
		log.Printf("[cloud-import] create import job tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	if _, err := s.store.EnqueueJob(r.Context(), Job{
		ID:          jobID,
		TenantID:    t.ID,
		Kind:        "import",
		Payload:     payloadBytes,
		Status:      "queued",
		MaxAttempts: 1,
		RunAfter:    now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		fin := s.now().UTC()
		ij.Status = "failed"
		ij.ErrorMessage = "failed to enqueue import job"
		ij.FinishedAt = &fin
		_ = s.store.UpdateImportJobProgress(r.Context(), ij)
		log.Printf("[cloud-import] enqueue job tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	cleanupTmp = false
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusAccepted, map[string]string{
		"import_id":   importID,
		"status":      "queued",
		"source_kind": sourceKind,
	})
}

func streamImportUpload(r *http.Request, dstPath string, maxImport, remainingQuota int64) (filename, formTarget string, written int64, err error) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))

	if strings.EqualFold(mediaType, "multipart/form-data") {
		mr, err := r.MultipartReader()
		if err != nil {
			return "", "", 0, fmt.Errorf("multipart reader: %w", err)
		}
		var gotFile bool
		for {
			part, pErr := mr.NextPart()
			if errors.Is(pErr, io.EOF) {
				break
			}
			if pErr != nil {
				return "", "", 0, pErr
			}
			switch part.FormName() {
			case "target":
				raw, _ := io.ReadAll(io.LimitReader(part, 64))
				_ = part.Close()
				formTarget = strings.TrimSpace(string(raw))
			case "file":
				if gotFile {
					_ = part.Close()
					continue
				}
				filename = part.FileName()
				written, err = copyBoundedToFile(part, dstPath, maxImport, remainingQuota)
				_ = part.Close()
				if err != nil {
					return "", "", 0, err
				}
				gotFile = true
			default:
				_ = part.Close()
			}
		}
		if !gotFile {
			return "", "", 0, errors.New("missing file part")
		}
		return filename, formTarget, written, nil
	}

	// Raw application/zip or application/json body.
	if mediaType != "" &&
		!strings.EqualFold(mediaType, "application/zip") &&
		!strings.EqualFold(mediaType, "application/x-zip-compressed") &&
		!strings.EqualFold(mediaType, "application/json") &&
		!strings.EqualFold(mediaType, "application/octet-stream") {
		return "", "", 0, fmt.Errorf("unsupported content-type %q", mediaType)
	}
	filename = strings.TrimSpace(r.Header.Get("X-Filename"))
	if filename == "" {
		filename = strings.TrimSpace(r.URL.Query().Get("filename"))
	}
	written, err = copyBoundedToFile(r.Body, dstPath, maxImport, remainingQuota)
	return filename, "", written, err
}

func copyBoundedToFile(src io.Reader, dstPath string, maxImport, remainingQuota int64) (int64, error) {
	limit := maxImport
	exceedErr := errImportTooLarge
	if remainingQuota > 0 && remainingQuota < limit {
		limit = remainingQuota
		exceedErr = errImportQuotaExceeded
	}
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(f, io.LimitReader(src, limit+1))
	closeErr := f.Close()
	if copyErr != nil {
		return 0, copyErr
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if n > limit {
		return n, exceedErr
	}
	return n, nil
}

func sanitizeDisplayFilename(name string) string {
	name = strings.TrimSpace(filepath.Base(strings.ReplaceAll(name, "\\", "/")))
	if name == "." || name == "/" || name == ".." {
		return ""
	}
	if len(name) > 120 {
		name = name[:120]
	}
	return name
}

// detectImportFormat sniffs the staged file to determine whether it is an Obsidian ZIP,
// Markdown ZIP, ChatGPT/Claude JSON, or a ZIP wrapping conversations.json.
func detectImportFormat(tmpPath string) (string, error) {
	f, err := os.Open(tmpPath)
	if err != nil {
		return "", err
	}
	var magic [4]byte
	n, _ := io.ReadFull(f, magic[:])
	_ = f.Close()

	isZIP := n >= 4 && magic[0] == 'P' && magic[1] == 'K' &&
		((magic[2] == 0x03 && magic[3] == 0x04) || (magic[2] == 0x05 && magic[3] == 0x06))

	if isZIP {
		zr, err := zip.OpenReader(tmpPath)
		if err != nil {
			return "", fmt.Errorf("%w: invalid zip", errUnsupportedImportFormat)
		}
		defer zr.Close()

		var hasObsidian bool
		var convEntry *zip.File
		for _, zf := range zr.File {
			norm := strings.TrimPrefix(zf.Name, "./")
			if strings.HasPrefix(norm, ".obsidian/") || strings.Contains(norm, "/.obsidian/") {
				hasObsidian = true
			}
			if convEntry == nil && isConversationsJSONEntry(norm) && !zf.FileInfo().IsDir() && zf.Mode()&os.ModeSymlink == 0 {
				convEntry = zf
			}
		}
		if convEntry != nil {
			rc, err := convEntry.Open()
			if err == nil {
				kind, sniffErr := sniffConversationJSON(io.LimitReader(rc, 4*1024*1024))
				_ = rc.Close()
				if sniffErr == nil {
					if kind == ImportSourceChatGPTJSON {
						return ImportSourceChatGPTZIP, nil
					}
					if kind == ImportSourceClaudeJSON {
						return ImportSourceClaudeZIP, nil
					}
				}
			}
		}
		if hasObsidian {
			return ImportSourceObsidianZIP, nil
		}
		return ImportSourceMarkdownZIP, nil
	}

	jf, err := os.Open(tmpPath)
	if err != nil {
		return "", err
	}
	defer jf.Close()
	return sniffConversationJSON(io.LimitReader(jf, 4*1024*1024))
}

func isConversationsJSONEntry(name string) bool {
	if strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
		return false
	}
	segs := strings.Split(strings.Trim(name, "/"), "/")
	if len(segs) == 0 || len(segs) > 2 {
		return false
	}
	for _, seg := range segs {
		if seg == "" || strings.HasPrefix(seg, ".") || seg == "__MACOSX" {
			return false
		}
	}
	return strings.EqualFold(segs[len(segs)-1], "conversations.json")
}

func sniffConversationJSON(r io.Reader) (string, error) {
	br := bufio.NewReader(r)
	// Strip optional UTF-8 BOM.
	if bom, err := br.Peek(3); err == nil && len(bom) == 3 && bom[0] == 0xEF && bom[1] == 0xBB && bom[2] == 0xBF {
		_, _ = br.Discard(3)
	}
	dec := json.NewDecoder(br)
	tok, err := dec.Token()
	if err != nil {
		return "", errUnsupportedImportFormat
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '[' {
		return "", errUnsupportedImportFormat
	}
	if !dec.More() {
		return "", errUnsupportedImportFormat
	}
	var first map[string]json.RawMessage
	if err := dec.Decode(&first); err != nil {
		return "", errUnsupportedImportFormat
	}
	if _, ok := first["mapping"]; ok {
		return ImportSourceChatGPTJSON, nil
	}
	if _, ok := first["chat_messages"]; ok {
		return ImportSourceClaudeJSON, nil
	}
	return "", errUnsupportedImportFormat
}

// runImportJob executes an async cold-start import job for a tenant.
func (p *WorkerPool) runImportJob(ctx context.Context, job Job) error {
	var payload importJobPayload
	if err := json.Unmarshal(job.Payload, &payload); err != nil || payload.ImportID == "" {
		return fmt.Errorf("invalid import job payload: %w", err)
	}
	if payload.Target == "" {
		payload.Target = "imported"
	}

	ij, err := p.store.GetImportJob(ctx, job.TenantID, payload.ImportID)
	if err != nil {
		return fmt.Errorf("load import job %s: %w", payload.ImportID, err)
	}

	rootDir, vaultDir, _, _, err := p.tenants.tenantDirs(job.TenantID)
	if err != nil {
		return err
	}
	tmpPath := filepath.Join(rootDir, importDirName, ij.ID+".tmp")
	defer func() { _ = os.Remove(tmpPath) }()

	finCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobCleanupTimeout)
	defer cancel()

	markFailed := func(runErr error) error {
		fin := p.now().UTC()
		ij.Status = "failed"
		ij.ErrorMessage = runErr.Error()
		ij.FinishedAt = &fin
		_ = p.store.UpdateImportJobProgress(finCtx, ij)
		return runErr
	}

	ij.Status = "running"
	if err := p.store.UpdateImportJobProgress(ctx, ij); err != nil {
		return err
	}

	// Ensure tenant vault directory exists before path validation on cold-start tenants.
	if err := p.tenants.EnsureTenant(ctx, job.TenantID); err != nil {
		return markFailed(fmt.Errorf("ensure tenant vault: %w", err))
	}

	now := p.now().UTC()
	var parsed importParseResult
	switch ij.SourceKind {
	case ImportSourceObsidianZIP, ImportSourceMarkdownZIP:
		parsed, err = parseMarkdownZIP(tmpPath, vaultDir, ij.SourceKind, payload.Target, now)
	case ImportSourceChatGPTJSON:
		parsed, err = parseConversationJSONFile(tmpPath, vaultDir, "chatgpt", payload.Target, now)
	case ImportSourceClaudeJSON:
		parsed, err = parseConversationJSONFile(tmpPath, vaultDir, "claude", payload.Target, now)
	case ImportSourceChatGPTZIP:
		parsed, err = parseConversationZIP(tmpPath, vaultDir, "chatgpt", payload.Target, now)
	case ImportSourceClaudeZIP:
		parsed, err = parseConversationZIP(tmpPath, vaultDir, "claude", payload.Target, now)
	default:
		err = fmt.Errorf("unsupported import source_kind %q", ij.SourceKind)
	}
	if err != nil {
		return markFailed(err)
	}

	var totalBytes int64
	for _, n := range parsed.Notes {
		totalBytes += int64(len(n.Content))
	}

	maxTenant := p.maxTenantBytes
	if maxTenant <= 0 {
		maxTenant = DefaultMaxTenantBytes
	}

	var tmpSize int64
	if st, sErr := os.Stat(tmpPath); sErr == nil {
		tmpSize = st.Size()
	}

	var importedCount int
	var bytesWritten int64
	var finalStorageBytes int64

	writeErr := p.tenants.WithTenant(ctx, job.TenantID, TenantOptions{}, func(tc *TenantContext) error {
		curBytes, _ := TenantStorageBytes(tc.RootDir)
		effectiveCur := curBytes - tmpSize
		if effectiveCur < 0 {
			effectiveCur = 0
		}
		if effectiveCur+totalBytes > maxTenant {
			return errImportQuotaExceeded
		}

		for _, note := range parsed.Notes {
			_, absPath, vErr := validateCloudNotePath(tc.VaultDir, note.RelPath)
			if vErr != nil {
				parsed.NotesSkipped++
				parsed.addWarning(fmt.Sprintf("skipped invalid path %q", note.RelPath))
				continue
			}
			if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
				return fmt.Errorf("mkdir for %s: %w", note.RelPath, err)
			}
			if err := os.WriteFile(absPath, []byte(note.Content), 0o644); err != nil {
				return fmt.Errorf("write %s: %w", note.RelPath, err)
			}
			importedCount++
			bytesWritten += int64(len(note.Content))
		}

		if _, err := tc.Store.EnsureFresh(ctx, tc.Cfg); err != nil {
			return fmt.Errorf("refresh index after import: %w", err)
		}

		commitMsg := fmt.Sprintf("import: %s (%d notes)", ij.SourceKind, importedCount)
		if _, err := gitCommitAll(ctx, tc.GitDir, tc.VaultDir, commitMsg); err != nil {
			return fmt.Errorf("git commit import: %w", err)
		}

		// Remove staging file before measuring tenant storage bytes.
		_ = os.Remove(tmpPath)
		if sz, szErr := TenantStorageBytes(tc.RootDir); szErr == nil {
			finalStorageBytes = sz
		}
		return nil
	})
	if writeErr != nil {
		return markFailed(writeErr)
	}

	if finalStorageBytes > 0 {
		_ = p.store.UpdateTenantStorageBytes(finCtx, job.TenantID, finalStorageBytes, p.now().UTC())
	}
	ij.FilesTotal = parsed.FilesTotal
	ij.NotesImported = importedCount
	ij.NotesSkipped = parsed.NotesSkipped
	ij.BytesWritten = bytesWritten
	ij.Warnings = nonNilStrings(parsed.Warnings)

	// Stages 1-3: distill quarantined transcripts (or bootstrap the profile from a Markdown
	// vault). Failures here never fail the import: raw notes are already committed.
	warn := parsed.addWarning
	switch {
	case len(parsed.Convs) > 0:
		outcome, dErr := p.runConversationDistill(ctx, job.TenantID, parsed.Provider, parsed.Convs, warn, func(o distillOutcome) {
			ij.Status = ImportStatusReadyPreview
			ij.Warnings = nonNilStrings(parsed.Warnings)
			if o.StorageBytes > 0 {
				_ = p.store.UpdateTenantStorageBytes(finCtx, job.TenantID, o.StorageBytes, p.now().UTC())
			}
			if uErr := p.store.UpdateImportJobProgress(finCtx, ij); uErr != nil {
				log.Printf("[cloud-import] ready_preview tenant=%s id=%s: %v", job.TenantID, ij.ID, uErr)
			}
			if len(o.PreviewNotes) > 0 {
				p.OnTenantMutated(finCtx, job.TenantID)
			}
		})
		if dErr != nil {
			log.Printf("[cloud-import] distill tenant=%s id=%s: %v", job.TenantID, ij.ID, dErr)
			parsed.addWarning("distillation stopped early: " + dErr.Error())
		}
		if n := len(outcome.PreviewNotes) + len(outcome.FullNotes); n > 0 {
			parsed.addWarning(fmt.Sprintf("distilled %d note(s) into persona/ and projects/", n))
		}
		if outcome.StorageBytes > 0 {
			_ = p.store.UpdateTenantStorageBytes(finCtx, job.TenantID, outcome.StorageBytes, p.now().UTC())
		}
	case ij.SourceKind == ImportSourceObsidianZIP || ij.SourceKind == ImportSourceMarkdownZIP:
		written, storage, bErr := p.runMarkdownProfileBootstrap(ctx, job.TenantID, ij.SourceKind, parsed.Notes, warn)
		if bErr != nil {
			log.Printf("[cloud-import] profile bootstrap tenant=%s id=%s: %v", job.TenantID, ij.ID, bErr)
			parsed.addWarning("profile bootstrap skipped: " + bErr.Error())
		}
		if len(written) > 0 {
			parsed.addWarning("bootstrapped persona/profile.md from your top notes")
		}
		if storage > 0 {
			_ = p.store.UpdateTenantStorageBytes(finCtx, job.TenantID, storage, p.now().UTC())
		}
	}

	fin := p.now().UTC()
	ij.Status = "completed"
	ij.NotesImported = importedCount
	ij.Warnings = nonNilStrings(parsed.Warnings)
	ij.ErrorMessage = ""
	ij.FinishedAt = &fin
	if err := p.store.UpdateImportJobProgress(finCtx, ij); err != nil {
		return err
	}

	if importedCount > 0 {
		p.OnTenantMutated(finCtx, job.TenantID)
	}
	return nil
}

// parseMarkdownZIP parses an Obsidian or Markdown ZIP archive with strict zip-bomb,
// symlink, and path traversal defenses.
func parseMarkdownZIP(tmpPath, vaultDir, sourceKind, target string, now time.Time) (importParseResult, error) {
	var res importParseResult
	zr, err := zip.OpenReader(tmpPath)
	if err != nil {
		return res, fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()

	if len(zr.File) > maxImportZIPFiles {
		return res, fmt.Errorf("zip contains too many entries (%d > %d)", len(zr.File), maxImportZIPFiles)
	}

	prefix := "imported/markdown"
	if sourceKind == ImportSourceObsidianZIP {
		prefix = "imported/obsidian"
	}
	if target == "root" {
		prefix = ""
	}

	dateStr := now.UTC().Format("2006-01-02")
	seenPaths := make(map[string]int)
	var totalDecompressed int64

	for _, zf := range zr.File {
		// Security checks run on EVERY entry before any ignore/skip logic.
		if zf.Mode()&os.ModeSymlink != 0 {
			return res, fmt.Errorf("zip contains forbidden symlink entry: %q", zf.Name)
		}
		if err := validateRawZIPEntryName(zf.Name); err != nil {
			return res, err
		}
		if zf.FileInfo().IsDir() || strings.HasSuffix(zf.Name, "/") {
			continue
		}

		res.FilesTotal++

		// Declared zip-bomb pre-check.
		if err := checkZipBombHeader(zf); err != nil {
			return res, err
		}

		cleanName := strings.Trim(zf.Name, "/")
		segs := strings.Split(cleanName, "/")

		// Ignore .obsidian/, .trash/, __MACOSX/, and hidden dot-prefixed segments.
		if isIgnoredZIPPath(segs) {
			res.NotesSkipped++
			res.addWarning(fmt.Sprintf("ignored hidden/system entry: %s", cleanName))
			continue
		}

		// Ignore non-.md files (binaries, images, etc.).
		if !strings.EqualFold(filepath.Ext(segs[len(segs)-1]), ".md") {
			res.NotesSkipped++
			res.addWarning(fmt.Sprintf("ignored non-markdown file: %s", cleanName))
			continue
		}

		// Enforce folder depth limit.
		if len(segs)-1 > maxImportFolderDepth {
			res.NotesSkipped++
			res.addWarning(fmt.Sprintf("skipped deeply nested file (>%d folders): %s", maxImportFolderDepth, cleanName))
			continue
		}

		// Decompress with strict per-entry and cumulative limits.
		data, nRead, err := readZIPEntryBounded(zf, maxImportMDEntryBytes, &totalDecompressed)
		if err != nil {
			return res, err
		}

		relPath, err := buildSanitizedNotePath(prefix, segs, seenPaths)
		if err != nil {
			res.NotesSkipped++
			res.addWarning(fmt.Sprintf("skipped invalid path %s: %v", cleanName, err))
			continue
		}
		if _, _, err := validateCloudNotePath(vaultDir, relPath); err != nil {
			res.NotesSkipped++
			res.addWarning(fmt.Sprintf("skipped rejected path %s", cleanName))
			continue
		}

		cleaned, redactions := redactImportSecrets(string(data))
		if redactions > 0 {
			res.addWarning(fmt.Sprintf("redacted %d potential secret(s) in %s", redactions, relPath))
		}
		content := normalizeImportMarkdown(cleaned, dateStr)
		if nRead > maxImportMDEntryBytes || len(content) > maxImportNoteBytes {
			content = truncateUTF8Clean(content, maxImportNoteBytes) + "\n\n_(truncated)_"
			res.addWarning(fmt.Sprintf("truncated %s to %d KB", relPath, maxImportNoteBytes/1024))
		}

		res.Notes = append(res.Notes, preparedImportNote{
			RelPath:  relPath,
			Content:  content,
			Modified: zf.Modified.UTC(),
		})
	}

	return res, nil
}

func validateRawZIPEntryName(name string) error {
	if name == "" || strings.ContainsRune(name, 0) {
		return errors.New("zip contains empty or null entry name")
	}
	if strings.ContainsRune(name, '\\') {
		return fmt.Errorf("zip contains forbidden backslash path: %q", name)
	}
	if strings.HasPrefix(name, "/") {
		return fmt.Errorf("zip contains forbidden absolute path: %q", name)
	}
	if len(name) >= 2 && name[1] == ':' {
		return fmt.Errorf("zip contains forbidden drive path: %q", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." {
			return fmt.Errorf("zip contains forbidden path traversal: %q", name)
		}
	}
	return nil
}

func checkZipBombHeader(zf *zip.File) error {
	if zf.UncompressedSize64 > maxImportTotalDecompressed {
		return fmt.Errorf("zip entry %q exceeds decompressed size cap", zf.Name)
	}
	if zf.CompressedSize64 == 0 && zf.UncompressedSize64 > 0 {
		return fmt.Errorf("zip entry %q has invalid zero compressed size", zf.Name)
	}
	if zf.CompressedSize64 > 0 && zf.UncompressedSize64 > 4096 &&
		zf.UncompressedSize64 > zf.CompressedSize64*maxImportCompressionRatio {
		return fmt.Errorf("zip entry %q exceeds maximum compression ratio (%d:1)", zf.Name, maxImportCompressionRatio)
	}
	return nil
}

func readZIPEntryBounded(zf *zip.File, entryCap int64, totalDecompressed *int64) ([]byte, int64, error) {
	rc, err := zf.Open()
	if err != nil {
		return nil, 0, fmt.Errorf("open zip entry %q: %w", zf.Name, err)
	}
	defer rc.Close()

	data, err := io.ReadAll(io.LimitReader(rc, entryCap+1))
	if err != nil {
		return nil, 0, fmt.Errorf("read zip entry %q: %w", zf.Name, err)
	}
	n := int64(len(data))
	*totalDecompressed += n
	if *totalDecompressed > maxImportTotalDecompressed {
		return nil, n, fmt.Errorf("zip exceeds cumulative decompressed cap (%d MiB)", maxImportTotalDecompressed/(1024*1024))
	}
	if zf.CompressedSize64 == 0 && n > 0 {
		return nil, n, fmt.Errorf("zip entry %q has invalid compression ratio", zf.Name)
	}
	if zf.CompressedSize64 > 0 && n > 4096 && uint64(n) > zf.CompressedSize64*maxImportCompressionRatio {
		return nil, n, fmt.Errorf("zip entry %q exceeds maximum compression ratio (%d:1)", zf.Name, maxImportCompressionRatio)
	}
	if n > entryCap {
		data = data[:entryCap]
	}
	return data, n, nil
}

func isIgnoredZIPPath(segs []string) bool {
	if len(segs) == 0 {
		return true
	}
	if segs[0] == "__MACOSX" {
		return true
	}
	for _, seg := range segs {
		if seg == "" || strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func buildSanitizedNotePath(prefix string, segs []string, seen map[string]int) (string, error) {
	cleanSegs := make([]string, 0, len(segs)+2)
	if prefix != "" {
		cleanSegs = append(cleanSegs, strings.Split(prefix, "/")...)
	}
	for i := 0; i < len(segs)-1; i++ {
		s := sanitizeSlug(segs[i], "folder")
		cleanSegs = append(cleanSegs, s)
	}
	stem := strings.TrimSuffix(segs[len(segs)-1], filepath.Ext(segs[len(segs)-1]))
	fileSlug := sanitizeSlug(stem, "note")

	baseDir := strings.Join(cleanSegs, "/")
	candidate := fileSlug + ".md"
	if baseDir != "" {
		candidate = baseDir + "/" + candidate
	}
	if count := seen[candidate]; count > 0 {
		for {
			count++
			alt := fmt.Sprintf("%s-%d.md", fileSlug, count)
			if baseDir != "" {
				alt = baseDir + "/" + alt
			}
			if seen[alt] == 0 {
				seen[candidate] = count
				seen[alt] = 1
				return alt, nil
			}
		}
	}
	seen[candidate] = 1
	return candidate, nil
}

func sanitizeSlug(raw, fallback string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_':
			b.WriteRune(r)
			prevDash = false
		case r == '-' || unicode.IsSpace(r) || r == '.' || r == '/':
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 80 {
			break
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return fallback
	}
	return out
}

func normalizeImportMarkdown(raw, dateStr string) string {
	s := strings.TrimPrefix(raw, "\xef\xbb\xbf")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSpace(s)
	if hasNoteHeaderOrFrontmatter(s) {
		return ensureImportedTrust(s) + "\n"
	}
	return fmt.Sprintf("---\nstatus: active\nupdated: %s\ntrust: imported\n---\n\n%s\n", dateStr, s)
}

// ensureImportedTrust adds trust: imported to an imported note's frontmatter (or its
// lightweight top-of-file headers) unless the note already declares a trust level.
func ensureImportedTrust(s string) string {
	if strings.HasPrefix(s, "---\n") {
		if end := strings.Index(s[4:], "\n---"); end >= 0 {
			if reTrustHeader.MatchString(s[4 : 4+end]) {
				return s
			}
			return "---\ntrust: imported\n" + s[4:]
		}
	}
	lines := strings.SplitN(s, "\n", 13)
	head := lines
	if len(head) > 12 {
		head = head[:12]
	}
	insertAt := -1
	for i, line := range head {
		low := strings.ToLower(strings.TrimSpace(line))
		if strings.HasPrefix(low, "trust:") {
			return s
		}
		if strings.HasPrefix(low, "status:") || strings.HasPrefix(low, "stato:") ||
			strings.HasPrefix(low, "updated:") || strings.HasPrefix(low, "aggiornato:") {
			insertAt = i
		}
	}
	if insertAt < 0 {
		return "trust: imported\n" + s
	}
	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:insertAt+1]...)
	out = append(out, "trust: imported")
	out = append(out, lines[insertAt+1:]...)
	return strings.Join(out, "\n")
}

func hasNoteHeaderOrFrontmatter(s string) bool {
	if strings.HasPrefix(s, "---\n") {
		return true
	}
	lines := strings.SplitN(s, "\n", 10)
	for _, line := range lines {
		low := strings.ToLower(strings.TrimSpace(line))
		if strings.HasPrefix(low, "status:") || strings.HasPrefix(low, "stato:") ||
			strings.HasPrefix(low, "updated:") || strings.HasPrefix(low, "aggiornato:") {
			return true
		}
	}
	return false
}

func truncateUTF8Clean(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	// Walk back to a valid UTF-8 boundary.
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	// Prefer a newline boundary in the last 20% so we don't slice mid-line.
	if nl := strings.LastIndexByte(s[:cut], '\n'); nl > cut*4/5 {
		cut = nl
	}
	return strings.TrimRight(s[:cut], " \t\n")
}

// redactImportSecrets strips <private>...</private> blocks and replaces every secret
// matched by the shared lint scanner (all patterns) with [REDACTED_SECRET].
func redactImportSecrets(s string) (string, int) {
	return lint.RedactSecrets(lint.StripPrivateBlocks(s))
}

// --- ChatGPT & Claude conversations.json streaming parsers ---

func parseConversationZIP(tmpPath, vaultDir, provider, target string, now time.Time) (importParseResult, error) {
	var res importParseResult
	zr, err := zip.OpenReader(tmpPath)
	if err != nil {
		return res, fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()

	if len(zr.File) > maxImportZIPFiles {
		return res, fmt.Errorf("zip contains too many entries (%d > %d)", len(zr.File), maxImportZIPFiles)
	}

	var convFile *zip.File
	for _, zf := range zr.File {
		if zf.Mode()&os.ModeSymlink != 0 {
			return res, fmt.Errorf("zip contains forbidden symlink entry: %q", zf.Name)
		}
		if err := validateRawZIPEntryName(zf.Name); err != nil {
			return res, err
		}
		if zf.FileInfo().IsDir() || strings.HasSuffix(zf.Name, "/") {
			continue
		}
		if convFile == nil && isConversationsJSONEntry(strings.TrimPrefix(zf.Name, "./")) {
			convFile = zf
		}
	}
	if convFile == nil {
		return res, errors.New("conversations.json not found in zip")
	}
	if err := checkZipBombHeader(convFile); err != nil {
		return res, err
	}

	rc, err := convFile.Open()
	if err != nil {
		return res, fmt.Errorf("open conversations.json in zip: %w", err)
	}
	defer rc.Close()

	var totalRead int64
	bounded := &zipBombGuardReader{
		r:              io.LimitReader(rc, maxImportConvEntryBytes+1),
		maxBytes:       maxImportConvEntryBytes,
		compressedSize: convFile.CompressedSize64,
		totalRead:      &totalRead,
	}
	return parseConversationJSONStream(bounded, vaultDir, provider, target, now)
}

type zipBombGuardReader struct {
	r              io.Reader
	maxBytes       int64
	compressedSize uint64
	totalRead      *int64
}

func (g *zipBombGuardReader) Read(p []byte) (int, error) {
	n, err := g.r.Read(p)
	*g.totalRead += int64(n)
	if *g.totalRead > g.maxBytes {
		return n, fmt.Errorf("conversations.json exceeds %d MiB cap", g.maxBytes/(1024*1024))
	}
	if g.compressedSize == 0 && *g.totalRead > 0 {
		return n, errors.New("zip entry has invalid compression ratio")
	}
	if g.compressedSize > 0 && *g.totalRead > 4096 && uint64(*g.totalRead) > g.compressedSize*maxImportCompressionRatio {
		return n, fmt.Errorf("zip entry exceeds maximum compression ratio (%d:1)", maxImportCompressionRatio)
	}
	return n, err
}

func parseConversationJSONFile(tmpPath, vaultDir, provider, target string, now time.Time) (importParseResult, error) {
	f, err := os.Open(tmpPath)
	if err != nil {
		return importParseResult{}, err
	}
	defer f.Close()
	return parseConversationJSONStream(f, vaultDir, provider, target, now)
}

type chatgptConversation struct {
	Title       string                 `json:"title"`
	CreateTime  float64                `json:"create_time"`
	UpdateTime  float64                `json:"update_time"`
	CurrentNode string                 `json:"current_node"`
	Mapping     map[string]chatgptNode `json:"mapping"`
}

type chatgptNode struct {
	ID      string          `json:"id"`
	Parent  string          `json:"parent"`
	Message *chatgptMessage `json:"message"`
}

type chatgptMessage struct {
	Author struct {
		Role string `json:"role"`
	} `json:"author"`
	Content struct {
		ContentType string            `json:"content_type"`
		Parts       []json.RawMessage `json:"parts"`
	} `json:"content"`
}

type claudeConversation struct {
	Name         string          `json:"name"`
	CreatedAt    string          `json:"created_at"`
	UpdatedAt    string          `json:"updated_at"`
	ChatMessages []claudeMessage `json:"chat_messages"`
}

type claudeMessage struct {
	Sender  string               `json:"sender"`
	Text    string               `json:"text"`
	Content []claudeContentBlock `json:"content"`
}

type claudeContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type convTurn struct {
	Role string
	Text string
}

func parseConversationJSONStream(r io.Reader, vaultDir, provider, target string, now time.Time) (importParseResult, error) {
	var res importParseResult
	br := bufio.NewReader(r)
	if bom, err := br.Peek(3); err == nil && len(bom) == 3 && bom[0] == 0xEF && bom[1] == 0xBB && bom[2] == 0xBF {
		_, _ = br.Discard(3)
	}

	dec := json.NewDecoder(br)
	tok, err := dec.Token()
	if err != nil {
		return res, fmt.Errorf("invalid conversations json: %w", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '[' {
		return res, errors.New("conversations json must be a top-level array")
	}

	// Raw chat transcripts are always quarantined under imported/raw/<provider>/YYYY-MM/
	// (even with target=root): they are untrusted and must never land among live notes.
	_ = target
	prefix := "imported/raw/" + provider
	seenPaths := make(map[string]int)
	res.Provider = provider

	for dec.More() {
		if res.FilesTotal >= maxImportZIPFiles {
			res.addWarning(fmt.Sprintf("stopped at %d conversations cap", maxImportZIPFiles))
			break
		}
		res.FilesTotal++

		var title string
		var ts time.Time
		var turns []convTurn

		switch provider {
		case "chatgpt":
			var c chatgptConversation
			if err := dec.Decode(&c); err != nil {
				return res, fmt.Errorf("decode chatgpt conversation #%d: %w", res.FilesTotal, err)
			}
			title = strings.TrimSpace(c.Title)
			ts = chatgptTimestamp(c.UpdateTime, c.CreateTime, now)
			turns = extractChatGPTTurns(c)
		case "claude":
			var c claudeConversation
			if err := dec.Decode(&c); err != nil {
				return res, fmt.Errorf("decode claude conversation #%d: %w", res.FilesTotal, err)
			}
			title = strings.TrimSpace(c.Name)
			ts = claudeTimestamp(c.UpdatedAt, c.CreatedAt, now)
			turns = extractClaudeTurns(c)
		default:
			return res, fmt.Errorf("unknown conversation provider %q", provider)
		}

		if isTrivialConversation(turns) {
			res.NotesSkipped++
			continue
		}
		if title == "" {
			title = fmt.Sprintf("%s conversation %d", provider, res.FilesTotal)
		}

		title, _ = redactImportSecrets(title)
		title = strings.TrimSpace(title)
		if title == "" {
			title = fmt.Sprintf("%s conversation %d", provider, res.FilesTotal)
		}

		ym := ts.UTC().Format("2006-01")
		dateStr := ts.UTC().Format("2006-01-02")
		relPath, err := buildSanitizedNotePath(prefix+"/"+ym, []string{title + ".md"}, seenPaths)
		if err != nil {
			res.NotesSkipped++
			continue
		}
		if _, _, err := validateCloudNotePath(vaultDir, relPath); err != nil {
			res.NotesSkipped++
			continue
		}

		// Sanitize every turn before it reaches the vault or the distillation LLM: untrusted
		// transcripts never bypass secret redaction or <private> stripping.
		turnRedactions := 0
		for i := range turns {
			var n int
			turns[i].Text, n = redactImportSecrets(turns[i].Text)
			turns[i].Text = strings.TrimSpace(turns[i].Text)
			turnRedactions += n
		}
		md, windowed := formatConversationMarkdown(title, provider, dateStr, turns)
		redacted, redactions := redactImportSecrets(md)
		if redactions+turnRedactions > 0 {
			res.addWarning(fmt.Sprintf("redacted %d potential secret(s) in %s", redactions+turnRedactions, relPath))
		}
		if windowed {
			res.addWarning(fmt.Sprintf("windowed %s to head+tail (%d KB)", relPath, maxImportConvNoteBytes/1024))
		}

		res.Notes = append(res.Notes, preparedImportNote{
			RelPath:  relPath,
			Content:  redacted,
			Modified: ts.UTC(),
		})
		res.Convs = append(res.Convs, &distillConv{
			Provider: provider,
			Title:    title,
			Updated:  ts.UTC(),
			RawPath:  relPath,
			Turns:    turns,
		})
	}

	return res, nil
}

func chatgptTimestamp(updateTime, createTime float64, fallback time.Time) time.Time {
	t := updateTime
	if t <= 0 {
		t = createTime
	}
	if t > 0 {
		return time.Unix(int64(t), 0).UTC()
	}
	return fallback.UTC()
}

func claudeTimestamp(updatedAt, createdAt string, fallback time.Time) time.Time {
	for _, raw := range []string{updatedAt, createdAt} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if ts, err := time.Parse(time.RFC3339, raw); err == nil {
			return ts.UTC()
		}
		if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return ts.UTC()
		}
	}
	return fallback.UTC()
}

func extractChatGPTTurns(c chatgptConversation) []convTurn {
	if len(c.Mapping) == 0 {
		return nil
	}
	cur := c.CurrentNode
	if cur == "" {
		// Fallback: find a leaf node if current_node is missing.
		hasChild := make(map[string]bool, len(c.Mapping))
		for _, node := range c.Mapping {
			if node.Parent != "" {
				hasChild[node.Parent] = true
			}
		}
		for id := range c.Mapping {
			if !hasChild[id] {
				cur = id
				break
			}
		}
	}

	var reversed []convTurn
	visited := make(map[string]bool, len(c.Mapping))
	for cur != "" && !visited[cur] {
		visited[cur] = true
		node, ok := c.Mapping[cur]
		if !ok {
			break
		}
		if node.Message != nil {
			role := strings.ToLower(strings.TrimSpace(node.Message.Author.Role))
			if role == "user" || role == "assistant" {
				text := extractChatGPTParts(node.Message.Content.Parts)
				if text != "" {
					label := "User"
					if role == "assistant" {
						label = "Assistant"
					}
					reversed = append(reversed, convTurn{Role: label, Text: text})
				}
			}
		}
		cur = node.Parent
	}

	// Reverse to chronological order.
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	return reversed
}

func extractChatGPTParts(parts []json.RawMessage) string {
	var chunks []string
	for _, raw := range parts {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				chunks = append(chunks, trimmed)
			}
			continue
		}
		var obj struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &obj); err == nil {
			if trimmed := strings.TrimSpace(obj.Text); trimmed != "" {
				chunks = append(chunks, trimmed)
			}
		}
	}
	return strings.Join(chunks, "\n")
}

func extractClaudeTurns(c claudeConversation) []convTurn {
	var turns []convTurn
	for _, m := range c.ChatMessages {
		sender := strings.ToLower(strings.TrimSpace(m.Sender))
		var label string
		switch sender {
		case "human", "user":
			label = "User"
		case "assistant":
			label = "Assistant"
		default:
			continue
		}
		text := strings.TrimSpace(m.Text)
		if text == "" && len(m.Content) > 0 {
			var blocks []string
			for _, b := range m.Content {
				if (b.Type == "" || b.Type == "text") && strings.TrimSpace(b.Text) != "" {
					blocks = append(blocks, strings.TrimSpace(b.Text))
				}
			}
			text = strings.Join(blocks, "\n")
		}
		if text != "" {
			turns = append(turns, convTurn{Role: label, Text: text})
		}
	}
	return turns
}

func isTrivialConversation(turns []convTurn) bool {
	if len(turns) < 2 {
		return true
	}
	totalChars := 0
	for _, t := range turns {
		totalChars += len(strings.TrimSpace(t.Text))
	}
	return totalChars < 40
}

// formatConversationMarkdown renders a quarantined raw transcript. Long threads keep a
// user-turn-weighted head + tail + every short user turn (smartWindowTurns) instead of a blind
// prefix cut, so final decisions survive. Returns (markdown, windowed).
func formatConversationMarkdown(title, provider, dateStr string, turns []convTurn) (string, bool) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "---\nstatus: archived\nupdated: %s\nsource: %s\ntrust: imported\n---\n\n# %s\n\n", dateStr, provider, title)
	body, windowed := smartWindowTurns(turns, maxImportConvNoteBytes-buf.Len())
	buf.WriteString(body)
	return strings.TrimRight(buf.String(), "\n") + "\n", windowed
}

// CleanupStaleImports removes staging files under <dataRoot>/*/.imports/*.tmp older than maxAge.
func (m *TenantManager) CleanupStaleImports(maxAge time.Duration) (int, error) {
	if maxAge <= 0 {
		maxAge = 24 * time.Hour
	}
	entries, err := os.ReadDir(m.dataRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := m.now().Add(-maxAge)
	removed := 0
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		impDir := filepath.Join(m.dataRoot, ent.Name(), importDirName)
		files, err := os.ReadDir(impDir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".tmp") {
				continue
			}
			info, err := f.Info()
			if err != nil {
				continue
			}
			if info.ModTime().Before(cutoff) {
				if rmErr := os.Remove(filepath.Join(impDir, f.Name())); rmErr == nil {
					removed++
				}
			}
		}
	}
	return removed, nil
}
