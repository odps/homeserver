package ui

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newKit(t *testing.T, a App) *Kit {
	t.Helper()
	k, err := New(a)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func fetch(h http.HandlerFunc, path string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h(rec, r)
	return rec
}

func TestEstaticos(t *testing.T) {
	k := newKit(t, with(testApp(), "web/static/foto.png", "no es un PNG, pero tampoco se mira"))
	css := string(k.assets["app.css"].body)
	now := k.path("app.css")
	old := "/static/0123456789ab/app.css"

	const forever = "public, max-age=31536000, immutable"
	for path, cache := range map[string]string{now: forever, old: "no-cache", "/static/app.css": "no-cache", "/static/icon.svg": "public, max-age=86400"} {
		rec := fetch(k.ServeStatic, path)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != cache {
			t.Errorf("%s: %d, Cache-Control %q; quiero %q", path, rec.Code, rec.Header().Get("Cache-Control"), cache)
		}
	}
	if rec := fetch(k.ServeStatic, old); rec.Body.String() != css || rec.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Error("el hash de una versión anterior da la hoja de ahora")
	}

	// Comprimido o no, según se pida.
	rec := fetch(k.ServeStatic, now, "Accept-Encoding", "br, gzip")
	if rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("Vary") != "Accept-Encoding" || rec.Body.Len() > len(css)/2 {
		t.Fatalf("sin comprimir: %v, %d bytes de %d", rec.Header(), rec.Body.Len(), len(css))
	}
	z, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(z); err != nil || string(b) != css {
		t.Error("lo comprimido no es la hoja")
	}
	for _, no := range []string{"", "br", "gzip;q=0", "gzip; q=0.0", "gzip;q=x", "xgzip"} {
		if rec := fetch(k.ServeStatic, now, "Accept-Encoding", no); rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != css {
			t.Errorf("con Accept-Encoding %q no se comprime", no)
		}
	}
	if rec := fetch(k.ServeStatic, "/static/foto.png", "Accept-Encoding", "gzip"); rec.Header().Get("Content-Encoding") != "" {
		t.Error("una imagen ya va comprimida")
	}

	// El ETag vale también con el prefijo débil y entre varios.
	tag := rec.Header().Get("ETag")
	if rec := fetch(k.ServeStatic, old, "If-None-Match", `"otro", `+tag); rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Errorf("con el ETag de ahora: %d y %d bytes", rec.Code, rec.Body.Len())
	}

	for _, path := range []string{"/static/", "/static/no.css", "/static/0123456789ab/", "/static/../ui.go", "/static/pagina.html"} {
		if rec := fetch(k.ServeStatic, path); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	for path, code := range map[string]int{"/assets/icon.svg": 200, "/assets/app.css": 404, "/assets/icon-192.png": 404} {
		if rec := fetch(k.ServeIcon, path); rec.Code != code {
			t.Errorf("%s: %d, quiero %d", path, rec.Code, code)
		}
	}
}

// TestHashCambia: otra hoja, otra dirección; si no, el navegador seguiría con la vieja.
func TestHashCambia(t *testing.T) {
	a, b := newKit(t, testApp()), newKit(t, with(testApp(), "web/static/app.css", ".otro{}"))
	if a.path("app.css") == b.path("app.css") {
		t.Error("la dirección no cambia con el contenido")
	}
	if a.path("icon.svg") != b.path("icon.svg") {
		t.Error("lo que no cambia sigue guardado")
	}
}

func TestManifiesto(t *testing.T) {
	type manifest struct {
		ID, Name, Scope string
		StartURL        string `json:"start_url"`
		Icons           []struct{ Src, Purpose string }
	}
	get := func(a App) (m manifest) {
		t.Helper()
		k := newKit(t, a)
		rec := httptest.NewRecorder()
		k.ServeManifest(rec, "/prueba")
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || rec.Header().Get("Content-Type") != "application/manifest+json" {
			t.Fatal(err, rec.Header())
		}
		return m
	}
	m := get(testApp())
	if m.ID != "/prueba/" || m.Scope != "/prueba/" || m.StartURL != "/prueba/" || m.Name != "Prueba" || len(m.Icons) != 1 || m.Icons[0].Src != "/prueba/static/icon.svg" {
		t.Errorf("%+v", m)
	}
	// Los PNG se anuncian solo si están.
	m = get(with(testApp(), "web/static/icon-maskable.png", "x"))
	if len(m.Icons) != 2 || m.Icons[1].Src != "/prueba/assets/icon-maskable.png" || m.Icons[1].Purpose != "maskable" {
		t.Errorf("%+v", m.Icons)
	}
}

// TestGuion: hs.js solo sale en las apps que lo piden.
func TestGuion(t *testing.T) {
	a := testApp()
	if _, ok := newKit(t, a).assets["hs.js"]; ok {
		t.Error("hs.js sin pedirlo")
	}
	a.JS = true
	if p := newKit(t, a).path("hs.js"); !strings.HasSuffix(p, "/hs.js") || strings.Count(p, "/") != 3 {
		t.Error(p)
	}
}

// TestHas: la pasarela sirve los de dos aspectos en la misma dirección, y con esto sabe
// de cuál es cada uno.
func TestHas(t *testing.T) {
	a, b := newKit(t, testApp()), newKit(t, with(testApp(), "web/static/app.css", ".otro{}"))
	if p := a.path("app.css"); !a.Has(p) || b.Has(p) {
		t.Errorf("%s es solo del primero", p)
	}
	for _, p := range []string{"/static/app.css", "/static/0123456789ab/app.css", "/static/", "", a.path("app.css") + "x"} {
		if a.Has(p) {
			t.Errorf("%q no es ninguno de los suyos", p)
		}
	}
}
