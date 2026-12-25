package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

// Ficheros propios de la pasarela (web/static). Las páginas los enlazan con el
// hash de su contenido (urlEstatico), así que el navegador los guarda para
// siempre y los pide otra vez solo cuando cambian de verdad.

type estatico struct {
	datos []byte
	tipo  string
	hash  string
}

// El tipo no se busca en el sistema: en Android no hay de dónde.
var tiposEstaticos = map[string]string{
	".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".svg": "image/svg+xml",
	".png": "image/png", ".webmanifest": "application/manifest+json",
}

var estaticos = sync.OnceValue(func() map[string]estatico {
	m := map[string]estatico{}
	files, err := fs.Glob(webFS, "web/static/*")
	if err != nil {
		panic(err)
	}
	for _, f := range files {
		b, err := webFS.ReadFile(f)
		if err != nil {
			panic(err)
		}
		sum := sha256.Sum256(b)
		m[path.Base(f)] = estatico{b, tiposEstaticos[path.Ext(f)], hex.EncodeToString(sum[:12])}
	}
	return m
})

// urlEstatico es la dirección de un fichero con su hash; un nombre que no
// existe es un fallo de la plantilla, y lo ven los tests.
func urlEstatico(base, name string) string {
	e, ok := estaticos()[name]
	if !ok {
		panic("no existe web/static/" + name)
	}
	return base + "/" + name + "?v=" + e.hash
}

func servirEstaticos(prefijo string) http.Handler {
	return comprimir(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e, ok := estaticos()[strings.TrimPrefix(r.URL.Path, prefijo)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", e.tipo)
		h.Set("ETag", `"`+e.hash+`"`)
		switch r.URL.Query().Get("v") {
		case e.hash:
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		case "":
			h.Set("Cache-Control", "public, max-age=3600") // iconos y manifiesto
		default:
			h.Set("Cache-Control", "no-cache") // de otra versión: que no se quede guardado con ese hash
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(e.datos))
	}))
}
