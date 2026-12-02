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
)

var ErrNoCuratorCommit = errors.New("no curator commit found to revert")

// ExportZIP streams all Markdown files from the tenant's vault into w as a ZIP archive.
// Internal directories such as .git are excluded.
func (m *TenantManager) ExportZIP(ctx context.Context, tenantID string, w io.Writer) error {
	return m.WithTenant(ctx, tenantID, TenantOptions{ReadOnly: true}, func(tc *TenantContext) error {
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
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.EqualFold(filepath.Ext(d.Name()), ".md") {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			hdr, err := zip.FileInfoHeader(info)
			if err != nil {
				return err
			}
			hdr.Name = filepath.ToSlash(rel)
			hdr.Method = zip.Deflate

			entryWriter, err := zw.CreateHeader(hdr)
			if err != nil {
				return err
			}
			f, err := os.Open(path)
			if err != nil {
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
// in the tenant's local git repository and refreshes the tenant's SQLite index.
// Returns the SHA of the revert commit.
func (m *TenantManager) RevertLastCuratorCommit(ctx context.Context, tenantID string) (string, error) {
	var revertSHA string
	err := m.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		targetSHA, err := runGit(ctx, tc.VaultDir, "log", "-n", "1", "--grep=^curator:", "--format=%H")
		if err != nil {
			if strings.Contains(err.Error(), "does not have any commits yet") {
				return ErrNoCuratorCommit
			}
			return err
		}
		targetSHA = strings.TrimSpace(targetSHA)
		if targetSHA == "" {
			return ErrNoCuratorCommit
		}
		if _, err := runGit(ctx, tc.VaultDir, "revert", "--no-edit", "--no-gpg-sign", targetSHA); err != nil {
			_, _ = runGit(ctx, tc.VaultDir, "revert", "--abort")
			return fmt.Errorf("revert curator commit %s: %w", targetSHA, err)
		}
		sha, err := runGit(ctx, tc.VaultDir, "rev-parse", "HEAD")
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
