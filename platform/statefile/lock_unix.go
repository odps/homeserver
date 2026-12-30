//go:build linux || darwin

package statefile

import (
	"errors"
	"os"
	"syscall"
)

// tryLock devuelve nil, nil si lo tiene otro.
func tryLock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	switch {
	case err == nil:
		return func() { f.Close() }, nil // al cerrarlo se suelta
	case errors.Is(err, syscall.EWOULDBLOCK), errors.Is(err, syscall.EINTR):
		f.Close()
		return nil, nil
	}
	f.Close()
	return nil, err
}

func rename(from, to string) error { return os.Rename(from, to) }
