package statefile

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// esperaLock es lo que espera Lock, como mucho. Es una variable para los tests.
var esperaLock = 5 * time.Second

const reintentoLock = 10 * time.Millisecond

// ErrLocked: otro proceso lleva demasiado con el candado.
var ErrLocked = errors.New("otro proceso está escribiendo: prueba otra vez dentro de un momento")

// Lock toma el candado path, que comparten todos los procesos que cambian los mismos
// ficheros (la pasarela y sus órdenes de consola): entre leer uno y sustituirlo por el
// cambiado, nadie más puede hacer lo mismo y perder lo del otro. Espera hasta 5 s.
//
// No se toma dos veces seguidas en la misma goroutine: se esperaría a sí misma. Y dentro,
// solo leer, cambiar y escribir: ni la red, ni una contraseña, ni preguntas.
//
// El candado es del proceso y el sistema lo suelta si muere. El fichero se queda, vacío:
// borrarlo dejaría a dos con un candado cada uno.
func Lock(path string) (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	for until := time.Now().Add(esperaLock); ; time.Sleep(reintentoLock) {
		release, err := tryLock(path)
		if err != nil || release != nil {
			return release, err
		}
		if time.Now().After(until) {
			return nil, ErrLocked
		}
	}
}

// Aside aparta un fichero que no se entiende, para poder empezar otro sin perderlo, y
// dice cómo se llama ahora: path.roto-<fecha y hora>.
func Aside(path string) (string, error) {
	aside := path + ".roto-" + time.Now().Format("20060102-150405")
	if _, err := os.Lstat(aside); err == nil {
		aside += time.Now().Format(".000000000")
	}
	if err := os.Rename(path, aside); err != nil {
		return "", err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		fsync(d)
		d.Close()
	}
	return aside, nil
}
