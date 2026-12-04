//go:build windows

package store

import "sync"

var winLockMu sync.Mutex

func withFileLock(_ string, fn func() error) error {
	winLockMu.Lock()
	defer winLockMu.Unlock()
	return fn()
}
