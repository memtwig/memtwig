//go:build !windows

package proposal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// acquireLock takes an exclusive per-vault flock in os.TempDir() (keyed by the
// canonical vault path) so concurrent proposal mutations serialize without
// creating untracked lock files inside git-backed vaults.
func acquireLock(vaultRoot string) (func(), error) {
	key := vaultRoot
	if abs, err := filepath.Abs(vaultRoot); err == nil {
		key = abs
	}
	if real, err := filepath.EvalSymlinks(key); err == nil {
		key = real
	}
	sum := sha256.Sum256([]byte(key))
	lockPath := filepath.Join(os.TempDir(), "memtwig-proposal-"+hex.EncodeToString(sum[:8])+".lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("proposal: timed out waiting for lock %s", lockPath)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
