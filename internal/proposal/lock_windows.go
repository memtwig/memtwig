//go:build windows

package proposal

import "sync"

var winLock sync.Mutex

func acquireLock(_ string) (func(), error) {
	winLock.Lock()
	return winLock.Unlock, nil
}
