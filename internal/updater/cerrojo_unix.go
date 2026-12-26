//go:build unix

package updater

import (
	"errors"
	"os"
	"syscall"
)

// cierra toma el cerrojo de path sin esperar; ok es falso si lo tiene otro
// proceso. El núcleo lo suelta cuando el proceso termina, aunque lo maten: no
// puede quedarse echado.
func cierra(path string) (suelta func(), ok bool, err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() { f.Close() }, true, nil
}

// discoLibre son los bytes que quedan para nosotros donde está path.
func discoLibre(path string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// sincroniza espera a que todo lo escrito esté en el disco, también lo de otros procesos.
func sincroniza() { syscall.Sync() }
