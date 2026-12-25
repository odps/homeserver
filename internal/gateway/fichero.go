package gateway

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// sincronizar es (*os.File).Sync; los tests ponen el suyo.
var sincronizar = (*os.File).Sync

// guardarFichero sustituye un fichero de estado (cuentas, tokens, sesiones,
// ajustes, claves) entero o nada: escribe uno al lado, espera a que esté de
// verdad en el disco y lo pone en su sitio. Sin esa espera, un apagón después del
// cambio de nombre puede dejarlo vacío, y con las cuentas o las sesiones vacías o
// a medias no entra nadie.
//
// El temporal lleva un nombre distinto cada vez: la consola («gateway token
// revoke») y la pasarela pueden escribir el mismo fichero a la vez. CreateTemp lo
// crea con permisos 0600.
func guardarFichero(path string, b []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = sincronizar(f)
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
		return err
	}
	// También el directorio, donde está el cambio de nombre: sin él, tras un
	// apagón podría volver el fichero de antes (un token ya revocado). El cambio
	// ya está hecho: si aquí falla (Windows no lo admite), no es un error.
	if d, err := os.Open(dir); err == nil {
		sincronizar(d)
		d.Close()
	}
	return nil
}

// reTemporal son los nombres que pone guardarFichero.
var reTemporal = regexp.MustCompile(`\.\d+\.tmp$`)

// limpiarTemporales borra lo que dejó a medias un guardarFichero si mataron el
// proceso o se fue la luz: es una copia entera del fichero (cuentas, claves), y
// seguiría ahí después de cambiarlas. Los recientes no se tocan: pueden ser de la
// consola, que está escribiendo.
func limpiarTemporales(now time.Time, dirs ...string) {
	for _, d := range dirs {
		entries, _ := os.ReadDir(d)
		for _, e := range entries {
			if !e.Type().IsRegular() || !reTemporal.MatchString(e.Name()) {
				continue
			}
			if i, err := e.Info(); err == nil && now.Sub(i.ModTime()) > 10*time.Minute {
				os.Remove(filepath.Join(d, e.Name()))
			}
		}
	}
}
