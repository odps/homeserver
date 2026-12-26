package ui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// Los ficheros estáticos van en /static/<hash>/<nombre>. Con el hash de su contenido en
// la dirección, el navegador los guarda para siempre y no vuelve a preguntar.
//
// Una página que se quedó abierta con la versión anterior pide el hash viejo: se le da
// el fichero de ahora, sin que lo guarde con esa dirección. Lo mismo a quien lo pide sin
// hash: las páginas de antes de esto, y el icono, que tiene que tener una dirección fija
// y pública (static/icon.svg, publicAsset en internal/gateway).

const hashLen = 12

type asset struct {
	name, mime, hash string
	body             []byte
	gzip             func() []byte // nil si comprimido no ocupa menos
}

// loadAssets junta los de la app y los comunes. app.css es una sola hoja: los tokens, el
// acento, la carcasa, las piezas y, al final, lo propio de la app.
func (k *Kit) loadAssets(accent string) error {
	k.assets = map[string]*asset{}
	var css []byte
	err := fs.WalkDir(k.Web, "web/static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(k.Web, p)
		if err != nil {
			return err
		}
		if name := strings.TrimPrefix(p, "web/static/"); name == "app.css" {
			css = b
		} else {
			k.add(name, b)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("ui: los ficheros de web/static: %w", err)
	}
	if k.assets["icon.svg"] == nil {
		return errors.New("ui: falta web/static/icon.svg")
	}
	_, k.TouchIcon = k.assets["icon-maskable.png"]

	common := func(name string) []byte {
		b, _ := files.ReadFile(name) // embebido: no falla
		return b
	}
	sheet := [][]byte{common("tokens.css"), []byte(accent), common("shell.css")}
	if !k.ShellOnly {
		sheet = append(sheet, common("base.css"))
	}
	k.add("app.css", bytes.Join(append(sheet, css), []byte("\n")))
	if k.JS {
		k.add("hs.js", common("hs.js"))
	}
	return nil
}

func (k *Kit) add(name string, body []byte) {
	sum := sha256.Sum256(body)
	a := &asset{name: name, mime: mimeOf(name), hash: hex.EncodeToString(sum[:])[:hashLen], body: body}
	// La primera vez que se pide: al arrancar no hay prisa por comprimir nada.
	a.gzip = sync.OnceValue(func() []byte {
		if strings.HasPrefix(a.mime, "image/") && a.mime != "image/svg+xml" || strings.HasPrefix(a.mime, "font/") {
			return nil
		}
		var b bytes.Buffer
		z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
		z.Write(a.body)
		z.Close()
		if b.Len() >= len(a.body) {
			return nil
		}
		return bytes.Clone(b.Bytes())
	})
	k.assets[name] = a
}

// path es la dirección de un estático dentro de la app. Si no existe, la que tendría:
// la página se ve igual, y el 404 dice cuál falta.
func (k *Kit) path(name string) string {
	if a := k.assets[name]; a != nil {
		return "/static/" + a.hash + "/" + name
	}
	return "/static/" + name
}

// Has dice si path («/static/<hash>/app.css») es de este aspecto. Es para quien sirve los
// de varios en la misma dirección, como la pasarela.
func (k *Kit) Has(path string) bool {
	hash, name, ok := strings.Cut(strings.TrimPrefix(path, "/static/"), "/")
	a := k.assets[name]
	return ok && a != nil && a.hash == hash
}

// mimeOf no usa el paquete mime, que lee el registro de Windows o /etc: cada máquina
// diría lo suyo.
func mimeOf(name string) string {
	switch path.Ext(name) {
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".woff2":
		return "font/woff2"
	case ".json":
		return "application/json"
	}
	return "application/octet-stream"
}

// ServeStatic atiende GET /static/….
func (k *Kit) ServeStatic(rw http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/static/")
	hash, rest, ok := strings.Cut(name, "/")
	if ok && isHash(hash) {
		name = rest
	} else {
		hash = ""
	}
	k.serve(rw, r, name, hash)
}

// ServeIcon atiende GET /assets/…: los iconos en PNG, en la dirección que la pasarela
// deja pedir sin haber entrado (publicAsset). El navegador los baja sin cookies.
func (k *Kit) ServeIcon(rw http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/assets/")
	if name != "icon.svg" && !strings.HasPrefix(name, "icon-") {
		name = ""
	}
	k.serve(rw, r, name, "")
}

func isHash(s string) bool {
	return len(s) == hashLen && strings.Trim(s, "0123456789abcdef") == ""
}

func (k *Kit) serve(rw http.ResponseWriter, r *http.Request, name, hash string) {
	a := k.assets[name]
	if a == nil {
		http.Error(rw, "no existe", http.StatusNotFound)
		return
	}
	h := rw.Header()
	switch {
	case hash == a.hash:
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	case hash == "" && strings.HasPrefix(name, "icon"):
		// El inicio enseña el de cada app: sin esto preguntaría por todos cada vez.
		h.Set("Cache-Control", "public, max-age=86400")
	default:
		h.Set("Cache-Control", "no-cache")
	}
	// Débil: vale igual para el comprimido.
	etag := `W/"` + a.hash + `"`
	h.Set("ETag", etag)
	h.Set("Vary", "Accept-Encoding")
	if strings.Contains(r.Header.Get("If-None-Match"), `"`+a.hash+`"`) {
		rw.WriteHeader(http.StatusNotModified)
		return
	}
	body := a.body
	if acceptsGzip(r.Header) {
		if z := a.gzip(); z != nil {
			body = z
			h.Set("Content-Encoding", "gzip")
		}
	}
	h.Set("Content-Type", a.mime)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method != http.MethodHead {
		rw.Write(body)
	}
}

// acceptsGzip lee Accept-Encoding; «gzip;q=0» es que no.
func acceptsGzip(h http.Header) bool {
	for v := range strings.SplitSeq(strings.Join(h.Values("Accept-Encoding"), ","), ",") {
		name, params, _ := strings.Cut(v, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		q, isQ := strings.CutPrefix(strings.ReplaceAll(strings.ToLower(params), " ", ""), "q=")
		n, err := strconv.ParseFloat(q, 64)
		return !isQ || err == nil && n > 0
	}
	return false
}

// icons son los PNG del manifiesto: los hace platform/ui/iconos a partir del SVG (go run ./platform/ui/iconos apps/<app>).
var icons = []struct{ file, size, purpose string }{
	{"icon-192.png", "192x192", "any"},
	{"icon-512.png", "512x512", "any"},
	{"icon-maskable.png", "512x512", "maskable"},
}

// ServeManifest atiende GET /manifest.webmanifest: con él, el navegador puede instalar
// la app con su nombre y su icono. Se pide sin cookies y no dice nada de nadie.
func (k *Kit) ServeManifest(rw http.ResponseWriter, base string) {
	type icon struct {
		Src     string `json:"src"`
		Sizes   string `json:"sizes"`
		Type    string `json:"type"`
		Purpose string `json:"purpose"`
	}
	list := []icon{{base + "/static/icon.svg", "any", "image/svg+xml", "any"}}
	for _, i := range icons {
		if k.assets[i.file] != nil {
			list = append(list, icon{base + "/assets/" + i.file, i.size, "image/png", i.purpose})
		}
	}
	// id: con las rutas de la pasarela, «./» sería la raíz y todas las apps la misma.
	b, err := json.MarshalIndent(map[string]any{
		"id": base + "/", "start_url": base + "/", "scope": base + "/",
		"name": k.Title, "short_name": k.Title, "lang": "es", "display": "standalone",
		"background_color": k.Theme.Light, "theme_color": k.Theme.Light, "icons": list,
	}, "", "  ")
	if err != nil {
		http.Error(rw, "error", http.StatusInternalServerError)
		return
	}
	rw.Header().Set("Content-Type", "application/manifest+json")
	rw.Header().Set("Cache-Control", "public, max-age=86400")
	rw.Write(b)
}
