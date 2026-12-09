package cloud

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Folders are first-class in the panel, like in Obsidian: they show up even when empty,
// can be created, renamed/moved and deleted. An empty folder is kept in git with a
// `.gitkeep` file, which the note walker ignores (hidden file).

const folderKeepFile = ".gitkeep"

// validateCloudDirPath validates a vault-relative folder path ("a/b", no trailing slash).
func validateCloudDirPath(vaultDir, rawPath string) (rel string, abs string, err error) {
	trimmed := strings.Trim(strings.TrimSpace(rawPath), "/")
	if trimmed == "" {
		return "", "", errors.New("empty path")
	}
	// Reuse the note validator (segments, reserved names, symlink escape) on a probe file inside.
	probe, probeAbs, err := validateCloudNotePath(vaultDir, trimmed+"/probe.md")
	if err != nil {
		return "", "", err
	}
	return path.Dir(probe), filepath.Dir(probeAbs), nil
}

// listVaultFolders returns every non-hidden folder below the vault root, sorted.
func listVaultFolders(vaultDir string) ([]string, error) {
	out := make([]string, 0)
	err := filepath.WalkDir(vaultDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() || p == vaultDir {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		rel, rErr := filepath.Rel(vaultDir, p)
		if rErr == nil {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// mutateVault runs fn as an authenticated, origin-checked write on the tenant vault, then
// refreshes the index, commits, updates storage usage and answers with fn's result.
// fn returns a *moveError for client errors.
func (s *CloudServer) mutateVault(w http.ResponseWriter, r *http.Request, fn func(tc *TenantContext) (any, string, error)) {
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
	var result any
	var apiErr *moveError
	var usedBytes int64
	err = s.tenants.WithTenant(r.Context(), t.ID, TenantOptions{ReadOnly: false}, func(tc *TenantContext) error {
		res, msg, fErr := fn(tc)
		if errors.As(fErr, &apiErr) {
			return nil
		}
		if fErr != nil {
			return fErr
		}
		result = res
		if _, err := tc.Store.EnsureFresh(r.Context(), tc.Cfg); err != nil {
			log.Printf("[cloud-panel] EnsureFresh after %s tenant=%s: %v", msg, t.ID, err)
		}
		if _, err := gitCommitAll(r.Context(), tc.GitDir, tc.VaultDir, "user: panel "+msg); err != nil {
			log.Printf("[cloud-panel] git commit after %s tenant=%s: %v", msg, t.ID, err)
		}
		if sz, bErr := TenantStorageBytes(tc.RootDir); bErr == nil {
			usedBytes = sz
		}
		return nil
	})
	if err != nil {
		log.Printf("[cloud-panel] vault mutation tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	if apiErr != nil {
		writeJSONError(w, apiErr.status, apiErr.code)
		return
	}
	if usedBytes > 0 {
		_ = s.store.UpdateTenantStorageBytes(r.Context(), t.ID, usedBytes, s.now().UTC())
	}
	if s.workers != nil {
		s.workers.OnTenantMutated(r.Context(), t.ID)
	}
	writeJSON(w, http.StatusOK, result)
}

// handleFolder serves POST /api/v1/folder {"path":"a/b"} (create) and DELETE /api/v1/folder?path=a/b
// (delete the folder with everything inside; the parent note `a/b.md`, if any, is left alone).
func (s *CloudServer) handleFolder(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
		var req struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_json")
			return
		}
		s.mutateVault(w, r, func(tc *TenantContext) (any, string, error) {
			rel, abs, err := validateCloudDirPath(tc.VaultDir, req.Path)
			if err != nil {
				return nil, "", &moveError{http.StatusBadRequest, "invalid_path"}
			}
			if _, err := os.Stat(abs); err == nil {
				return nil, "", &moveError{http.StatusConflict, "already_exists"}
			}
			if err := os.MkdirAll(abs, 0o755); err != nil {
				return nil, "", err
			}
			if err := os.WriteFile(filepath.Join(abs, folderKeepFile), nil, 0o600); err != nil {
				return nil, "", err
			}
			return map[string]string{"status": "created", "path": rel}, "mkdir " + rel, nil
		})
	case http.MethodDelete:
		raw := r.URL.Query().Get("path")
		s.mutateVault(w, r, func(tc *TenantContext) (any, string, error) {
			rel, abs, err := validateCloudDirPath(tc.VaultDir, raw)
			if err != nil {
				return nil, "", &moveError{http.StatusBadRequest, "invalid_path"}
			}
			st, err := os.Stat(abs)
			if errors.Is(err, os.ErrNotExist) || (err == nil && !st.IsDir()) {
				return nil, "", &moveError{http.StatusNotFound, "not_found"}
			} else if err != nil {
				return nil, "", err
			}
			deleted := 0
			_ = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
					deleted++
				}
				return nil
			})
			if err := os.RemoveAll(abs); err != nil {
				return nil, "", err
			}
			return map[string]any{"status": "deleted", "path": rel, "notes": deleted}, "rmdir " + rel, nil
		})
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}

// moveFolder renames folder `from` to `to` (both vault-relative, no .md) with all its notes,
// and rewrites links like moveNote. The note `from.md`, if any, is not moved.
func moveFolder(vaultDir, rawFrom, rawTo string) (noteMoveResult, error) {
	from, fromAbs, err := validateCloudDirPath(vaultDir, rawFrom)
	if err != nil {
		return noteMoveResult{}, &moveError{http.StatusBadRequest, "invalid_path"}
	}
	to, toAbs, err := validateCloudDirPath(vaultDir, rawTo)
	if err != nil {
		return noteMoveResult{}, &moveError{http.StatusBadRequest, "invalid_path"}
	}
	if from == to {
		return noteMoveResult{From: from, Path: to, Moved: map[string]string{}}, nil
	}
	if strings.HasPrefix(to+"/", from+"/") {
		return noteMoveResult{}, &moveError{http.StatusBadRequest, "invalid_target"}
	}
	if st, err := os.Stat(fromAbs); errors.Is(err, os.ErrNotExist) || (err == nil && !st.IsDir()) {
		return noteMoveResult{}, &moveError{http.StatusNotFound, "not_found"}
	} else if err != nil {
		return noteMoveResult{}, err
	}
	if _, err := os.Stat(toAbs); err == nil {
		return noteMoveResult{}, &moveError{http.StatusConflict, "already_exists"}
	}

	moved := map[string]string{}
	_ = filepath.WalkDir(fromAbs, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		if rel, rErr := filepath.Rel(vaultDir, p); rErr == nil {
			rel = filepath.ToSlash(rel)
			moved[rel] = to + strings.TrimPrefix(rel, from)
		}
		return nil
	})
	if err := os.MkdirAll(filepath.Dir(toAbs), 0o755); err != nil {
		return noteMoveResult{}, err
	}
	if err := os.Rename(fromAbs, toAbs); err != nil {
		return noteMoveResult{}, err
	}
	updated, err := rewriteLinksAfterMove(vaultDir, moved)
	if err != nil {
		return noteMoveResult{}, err
	}
	return noteMoveResult{From: from, Path: to, Moved: moved, LinksUpdated: updated}, nil
}
