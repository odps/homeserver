package gateway

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"sync"
	"time"

	"homeserver/platform/statefile"
)

// mapaSellado es un fichero de estado cifrado con una entrada por cuenta, que comparten la
// pasarela y la consola: las llaves de acceso y los móviles con la app.
type mapaSellado[T any] struct {
	f    ficheroSellado
	roto error      // lo que da cuando el fichero no se entiende
	mu   sync.Mutex // cambios

	leidoMu sync.Mutex
	m       map[string]T // compartido: no se modifica
	mod     time.Time
	size    int64
}

// leeDisco lee el fichero entero, sin apartarlo si está mal. st nil: no está.
func (s *mapaSellado[T]) leeDisco() (m map[string]T, st fs.FileInfo, err error) {
	f, err := os.Open(s.f.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]T{}, nil, nil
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
	if ok, err := s.f.descifra(b, &m); err != nil {
		return nil, nil, err
	} else if !ok || m == nil {
		return nil, nil, s.roto
	}
	return m, st, nil
}

// lee da lo que hay ahora, también lo que acabe de hacer la consola. hay dice si está el
// fichero: sin él no se sabe qué había.
func (s *mapaSellado[T]) lee() (m map[string]T, hay bool, err error) {
	s.leidoMu.Lock()
	defer s.leidoMu.Unlock()
	st, err := os.Stat(s.f.path)
	if err == nil && s.m != nil && st.ModTime().Equal(s.mod) && st.Size() == s.size {
		return s.m, true, nil
	}
	s.m = nil
	m, st, err = s.leeDisco()
	if err != nil {
		return nil, false, err
	}
	if st != nil && time.Since(st.ModTime()) > recienEscrito { // leido.go
		s.m, s.mod, s.size = m, st.ModTime(), st.Size()
	}
	return m, st != nil, nil
}

// cambiaCon relee el fichero con el candado que comparte con la consola, le pasa f y lo
// guarda. Si ha ido bien, llama a hecho antes de dejar pasar otro cambio.
func (s *mapaSellado[T]) cambiaCon(f func(map[string]T) error, hecho func(map[string]T)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	soltar, err := statefile.Lock(candado(s.f.path))
	if err != nil {
		return err
	}
	defer soltar()
	m, _, err := s.leeDisco()
	if err != nil {
		return err
	}
	if err := f(m); err != nil {
		return err
	}
	s.leidoMu.Lock()
	s.m = nil
	err = s.f.guarda(m)
	s.leidoMu.Unlock()
	if err == nil {
		hecho(m)
	}
	return err
}

// aparta quita de en medio un fichero que no se entiende. Lo vuelve a mirar con el candado
// puesto: puede que ya lo haya arreglado otro.
func (s *mapaSellado[T]) aparta() (apartado bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	soltar, err := statefile.Lock(candado(s.f.path))
	if err != nil {
		return false, err
	}
	defer soltar()
	if _, _, err := s.leeDisco(); !errors.Is(err, s.roto) {
		return false, err
	}
	s.leidoMu.Lock()
	defer s.leidoMu.Unlock()
	s.m = nil
	_, err = statefile.Aside(s.f.path)
	return err == nil, err
}
