package main

import (
	"errors"
	"os"
	"path/filepath"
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
