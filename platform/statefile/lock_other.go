//go:build !linux && !darwin

package statefile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// rename espera a quien esté leyendo path: Windows no deja sustituir un fichero abierto, y
// el cambio se perdería. En el móvil no pasa.
func rename(from, to string) error {
	for until := time.Now().Add(esperaLock); ; time.Sleep(time.Millisecond) {
		err := os.Rename(from, to)
		if !errors.Is(err, fs.ErrPermission) || time.Now().After(until) {
			return err
		}
		if i, e := os.Stat(to); e != nil || !i.Mode().IsRegular() { // no es por un lector
			return err
		}
	}
}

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
