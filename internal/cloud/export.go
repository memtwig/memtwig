package cloud

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/memtwig/memtwig/internal/episodic"
)

var ErrNoCuratorCommit = errors.New("no curator commit found to revert")

// ErrRevertConflict means git could not apply the revert (conflict with later edits, or the
// commit was already reverted); the repo is left as before the attempt.
var ErrRevertConflict = errors.New("curator commit cannot be reverted cleanly")

// ExportZIP streams all regular Markdown files from the tenant's vault into w as a ZIP archive.
// Dot-prefixed directories/files and symlinks are strictly excluded (O_NOFOLLOW),
// except regular episodic logs .episodes/<valid-scope>.jsonl, which are part of
// the backup (the .lock file and any symlink are still skipped).
func (m *TenantManager) ExportZIP(ctx context.Context, tenantID string, w io.Writer) error {
	return m.WithTenantRead(ctx, tenantID, TenantOptions{ReadOnly: true}, func(tc *TenantContext) error {
		zw := zip.NewWriter(w)
		walkErr := filepath.WalkDir(tc.VaultDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rel, err := filepath.Rel(tc.VaultDir, path)
			if err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			// Reject symlinks and dot-prefixed entries, except the .episodes
			// directory itself (its valid-scope .jsonl logs are exported below).
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") {
				if d.IsDir() && rel == episodic.EpisodesDirName {
					return nil
				}
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			isEpisodeLog := false
			if filepath.ToSlash(filepath.Dir(rel)) == episodic.EpisodesDirName {
				name := d.Name()
				if !strings.HasSuffix(name, ".jsonl") || name == ".lock" {
					return nil
				}
				scopeName := strings.TrimSuffix(name, ".jsonl")
				norm, nErr := episodic.NormalizeScope(scopeName)
				if nErr != nil || norm != scopeName || scopeName == "" {
					return nil
				}
				isEpisodeLog = true
			}
			if !isEpisodeLog && !strings.EqualFold(filepath.Ext(d.Name()), ".md") {
				return nil
			}

			f, err := os.OpenFile(path, os.O_RDONLY|openNoFollow, 0)
			if err != nil {
				if errors.Is(err, syscall.ELOOP) {
					return nil
				}
				return err
			}
			info, err := f.Stat()
			if err != nil {
				_ = f.Close()
				return err
			}
			if !info.Mode().IsRegular() {
				_ = f.Close()
				return nil
			}

			hdr, err := zip.FileInfoHeader(info)
			if err != nil {
				_ = f.Close()
				return err
			}
			hdr.Name = filepath.ToSlash(rel)
			hdr.Method = zip.Deflate

			entryWriter, err := zw.CreateHeader(hdr)
			if err != nil {
				_ = f.Close()
				return err
			}
			_, copyErr := io.Copy(entryWriter, f)
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			return closeErr
		})
		if walkErr != nil {
			_ = zw.Close()
			return walkErr
		}
		return zw.Close()
	})
}

// RevertLastCuratorCommit reverts the most recent curator commit (prefixed with "curator:")
// in the tenant's isolated git repository and refreshes the tenant's SQLite index.
func (m *TenantManager) RevertLastCuratorCommit(ctx context.Context, tenantID string) (string, error) {
	return m.RevertCuratorCommit(ctx, tenantID, "")
}

// RevertCuratorCommit snapshots any pending user edits first (so user notes are never lost or
// block git revert), reverts the specified curator commit SHA (or latest ^curator: if empty),
// and refreshes the tenant's SQLite index.
func (m *TenantManager) RevertCuratorCommit(ctx context.Context, tenantID, targetSHA string) (string, error) {
	var revertSHA string
	err := m.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		// A crash mid-revert is rolled back when the tenant is opened (recoverInterruptedRevert),
		// before any write. State still here means an abort failed in this process and notes may
		// have been written since: forget the sequencer state, never reset the working tree.
		if _, err := os.Stat(filepath.Join(tc.GitDir, "REVERT_HEAD")); err == nil {
			_ = clearStaleGitLocks(tc.GitDir)
			_, _ = runGit(ctx, tc.GitDir, tc.VaultDir, "revert", "--quit")
		}
		// Commit pending user changes before reverting so user notes survive and git working tree is clean.
		if _, err := gitCommitAll(ctx, tc.GitDir, tc.VaultDir, "user: snapshot before revert"); err != nil {
			return fmt.Errorf("snapshot before revert: %w", err)
		}

		shaToRevert := strings.TrimSpace(targetSHA)
		if shaToRevert == "" {
			out, err := runGit(ctx, tc.GitDir, tc.VaultDir, "log", "-n", "1", "--grep=^curator:", "--format=%H")
			if err != nil {
				if strings.Contains(err.Error(), "does not have any commits yet") {
					return ErrNoCuratorCommit
				}
				return err
			}
			shaToRevert = strings.TrimSpace(out)
			if shaToRevert == "" {
				return ErrNoCuratorCommit
			}
		}

		if _, err := runGit(ctx, tc.GitDir, tc.VaultDir, "revert", "--no-edit", "--no-gpg-sign", shaToRevert); err != nil {
			if _, aErr := runGit(ctx, tc.GitDir, tc.VaultDir, "revert", "--abort"); aErr != nil {
				_, _ = runGit(ctx, tc.GitDir, tc.VaultDir, "revert", "--quit")
			}
			return fmt.Errorf("%w: %s: %v", ErrRevertConflict, shaToRevert, err)
		}
		sha, err := runGit(ctx, tc.GitDir, tc.VaultDir, "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		revertSHA = strings.TrimSpace(sha)
		if _, err := tc.Store.EnsureFresh(ctx, tc.Cfg); err != nil {
			return fmt.Errorf("refresh index after revert: %w", err)
		}
		return nil
	})
	return revertSHA, err
}
