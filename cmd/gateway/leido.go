package main

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"sync"
	"time"
)

// leido guarda en memoria un fichero JSON (cuentas, tokens) que hace falta en
// cada petición. Cada vez se mira si ha cambiado (fecha y tamaño), que cuesta
// microsegundos: así lo que hace la pasarela o «gateway token revoke» vale
// desde la petición siguiente.
//
// Lo que devuelve get lo comparten todas las peticiones: no se modifica. Los
// cambios se hacen sobre una copia recién leída del disco (load).
type leido[T any] struct {
	mu   sync.Mutex
	m    map[string]T
	mod  time.Time
	size int64
}

// recienEscrito es el margen en el que no se guarda lo leído: dos cambios
// seguidos pueden dejar la misma fecha y el mismo tamaño, y se quedaría el
// primero.
const recienEscrito = 2 * time.Second

func (l *leido[T]) get(path string) (map[string]T, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, err := os.Stat(path)
	if err == nil && l.m != nil && st.ModTime().Equal(l.mod) && st.Size() == l.size {
		return l.m, nil
	}
	l.m = nil
	m, st, err := leerJSON[T](path)
	if err != nil {
		return nil, err
	}
	if st != nil && time.Since(st.ModTime()) > recienEscrito {
		l.m, l.mod, l.size = m, st.ModTime(), st.Size()
	}
	return m, nil
}

// guardar sustituye el fichero entero. Lo siguiente que se lea será lo nuevo.
func (l *leido[T]) guardar(path string, m map[string]T) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.m = nil
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// leerJSON lee el fichero entero; si no existe, está vacío (st nil). La fecha y
// el tamaño son los de lo que se ha leído, aunque lo sustituyan entretanto.
func leerJSON[T any](path string) (m map[string]T, st fs.FileInfo, err error) {
	m = map[string]T{}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	if st, err = f.Stat(); err != nil {
		return nil, nil, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, err
	}
	return m, st, json.Unmarshal(b, &m)
}
