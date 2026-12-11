//go:build !windows

package episodic

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// acquireLock takes a kernel-level exclusive flock on <vault>/.episodes/.lock,
// retrying for up to 5s. The lock file is created once and never removed:
// unlinking it while held would let a second writer lock a fresh inode and
// corrupt the read-modify-write cycle that assigns the next episode index.
func acquireLock(vaultRoot string) (release func(), err error) {
	dir := EpisodesDir(vaultRoot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(dir, ".lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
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
			return nil, fmt.Errorf("episodic: timed out waiting for lock %s", lockPath)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
