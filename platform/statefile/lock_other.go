//go:build !linux && !darwin

package statefile

import (
	"path/filepath"
	"sync"
)

// Donde no hay flock (los tests en Windows), el candado solo vale dentro del proceso.
var (
	locksMu sync.Mutex
	locks   = map[string]bool{}
)

func tryLock(path string) (func(), error) {
	path = filepath.Clean(path)
	locksMu.Lock()
	defer locksMu.Unlock()
	if locks[path] {
		return nil, nil
	}
	locks[path] = true
	return func() {
		locksMu.Lock()
		defer locksMu.Unlock()
		delete(locks, path)
	}, nil
}
