// Package statefile guarda un fichero entero o nada: el estado de un servicio, una
// foto cifrada, una imagen descargada. Con os.WriteFile, un apagón o un disco lleno a
// media escritura dejan un trozo en el sitio del bueno.
//
// Es para lo que cabe en memoria. Una clave nueva se crea con seal.CreateKey, que
// además no pisa la que haya.
package statefile

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// fsync es (*os.File).Sync; los tests ponen el suyo.
var fsync = (*os.File).Sync

// Write pone b en path, con permisos 0600 (los del fichero que hubiera no cuentan), y
// crea su carpeta si falta. Escribe uno al lado, espera a que esté de verdad en el
// disco y le cambia el nombre: sin esa espera, tras un apagón el cambio de nombre
// puede estar y el contenido no.
//
// El de al lado se llama distinto cada vez, así que dos escrituras a la vez no se
// mezclan: queda una de las dos.
func Write(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp") // 0600
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = fsync(f)
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
		return err
	}
	// También la carpeta, que es donde está el nombre: sin ella, tras un apagón podría
	// volver el fichero de antes. El cambio ya está hecho: si esto falla (Windows no lo
	// admite), no es un error.
	if d, err := os.Open(dir); err == nil {
		fsync(d)
		d.Close()
	}
	return nil
}

// Los nombres que pone Write.
var temporary = regexp.MustCompile(`\.\d+\.tmp$`)

// Clean borra lo que dejó a medias en esas carpetas un Write que no acabó (mataron el
// proceso, se fue la luz): es una copia del fichero y nadie más la borraría. Los de
// hace menos de diez minutos no se tocan: puede ser otro proceso, que está
// escribiendo.
func Clean(now time.Time, dirs ...string) {
	for _, dir := range dirs {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if !e.Type().IsRegular() || !temporary.MatchString(e.Name()) {
				continue
			}
			if i, err := e.Info(); err == nil && now.Sub(i.ModTime()) > 10*time.Minute {
				os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
}
