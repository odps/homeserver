package libros

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"
)

// web contiene la interfaz (PWA) y foliate-js en web/vendor/foliate (MIT).
//
//go:embed web
var webFS embed.FS

// csp permite lo que necesita foliate-js: el libro se pinta en iframes con
// URL blob: que heredan esta política, los estilos del propio libro van en
// línea, y pdf.js usa un worker y WebAssembly. Los scripts de los libros no
// se ejecutan (no hay 'unsafe-inline' en script-src).
const csp = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline' blob:; " +
	"img-src 'self' blob: data:; font-src 'self' blob: data:; media-src 'self' blob:; frame-src 'self' blob:; " +
	"worker-src 'self' blob:; connect-src 'self' blob: data:; manifest-src 'self'; object-src 'none'; " +
	"base-uri 'self'; form-action 'self'; frame-ancestors 'self'"

// webContent son las huellas de los ficheros de la interfaz y el service worker
// que se sirve, que las lleva dentro.
type webContent struct {
	hashes    map[string]string // ruta («./» es index.html) → huella
	sw        []byte
	swVersion string
}

func contentHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// hashWeb calcula la huella de cada fichero. El navegador solo instala un
// service worker nuevo si cambian sus bytes: con las huellas dentro cambian
// cuando cambia cualquier fichero, y solo entonces. Un despliegue que no toca
// la interfaz no hace que los dispositivos vuelvan a descargar nada.
func hashWeb(static fs.FS) (webContent, error) {
	c := webContent{hashes: map[string]string{}}
	err := fs.WalkDir(static, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == "sw.js" {
			return err
		}
		b, err := fs.ReadFile(static, p)
		if p == "index.html" {
			p = "./"
		}
		c.hashes[p] = contentHash(b)
		return err
	})
	if err != nil {
		return c, err
	}
	src, err := fs.ReadFile(static, "sw.js")
	if err != nil {
		return c, err
	}
	list, err := json.Marshal(c.hashes) // las claves salen ordenadas
	if err != nil {
		return c, err
	}
	sw := strings.Replace(string(src), "'__FILES__'", string(list), 1)
	c.swVersion = contentHash([]byte(sw))
	c.sw = []byte(strings.Replace(sw, "__VERSION__", c.swVersion, 1))
	return c, nil
}

func serveWeb(mux *http.ServeMux) {
	static, _ := fs.Sub(webFS, "web")
	serveStatic(mux, static)
}

func serveStatic(mux *http.ServeMux, static fs.FS) {
	files := http.FileServerFS(static)
	// Se calcula la primera vez que alguien abre la web, no en cada arranque:
	// son 6 MB que habría que leer del binario. Los ficheros van dentro de él,
	// así que no puede fallar.
	content := sync.OnceValue(func() webContent {
		c, err := hashWeb(static)
		if err != nil {
			panic(err)
		}
		return c
	})
	serve := func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		// Se pregunta siempre, para no esconder una versión nueva, pero si el
		// fichero no ha cambiado se contesta 304 y no viaja.
		h.Set("Cache-Control", "no-cache")
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "./"
		}
		if sum := content().hashes[name]; sum != "" {
			h.Set("ETag", `"`+sum+`"`)
		}
		files.ServeHTTP(w, r)
	}
	// Rutas concretas: un «GET /» genérico chocaría con /mcp de la plataforma.
	for _, p := range []string{"GET /{$}", "GET /manifest.webmanifest", "GET /assets/", "GET /vendor/"} {
		mux.HandleFunc(p, serve)
	}
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) {
		c := content()
		h := w.Header()
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		h.Set("Content-Security-Policy", csp)
		h.Set("Cache-Control", "no-cache")
		h.Set("ETag", `"`+c.swVersion+`"`)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(c.sw))
	})
}
