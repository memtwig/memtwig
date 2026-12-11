//go:build windows

package episodic

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// acquireLock is the Windows fallback: an O_CREATE|O_EXCL spin lock with a
// 5s timeout (syscall.Flock is unavailable on Windows). Exclusion is still
// enforced by the atomic create; the file is removed on release.
func acquireLock(vaultRoot string) (release func(), err error) {
	dir := EpisodesDir(vaultRoot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(dir, ".lock")
	deadline := time.Now().Add(5 * time.Second)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			return func() {
				_ = f.Close()
				_ = os.Remove(lockPath)
			}, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("episodic: timed out waiting for lock %s", lockPath)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
