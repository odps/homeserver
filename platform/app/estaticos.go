package app

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
)

// StaticFiles sirve los ficheros embebidos de una app con un ETag de su
// contenido: el navegador pregunta siempre (no-cache), así que una versión
// nueva se ve al momento, y si no han cambiado se le contesta 304 en vez del
// fichero entero. Los embebidos no llevan fecha: sin el ETag se bajarían en
// cada página.
func StaticFiles(files fs.FS) http.Handler {
	etags := map[string]string{}
	err := fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(files, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		etags[path] = `"` + hex.EncodeToString(sum[:16]) + `"`
		return nil
	})
	if err != nil {
		panic("ficheros embebidos: " + err.Error())
	}
	serve := http.FileServerFS(files)
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Cache-Control", "no-cache")
		if tag, ok := etags[r.URL.Path]; ok {
			rw.Header().Set("ETag", tag) // FileServer lo compara con If-None-Match
		}
		serve.ServeHTTP(rw, r)
	})
}
