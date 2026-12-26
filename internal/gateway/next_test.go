package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"/hola/":                     "/hola/",
		"/hola/libro?id=3&t=a%20b#x": "/hola/libro?id=3&t=a%20b#x",
		"/hola/café":                 "/hola/café",
		"/?ok=1":                     "/?ok=1",
		"/hola?u=https://a.com//b":   "/hola?u=https://a.com//b",
		"":                           "/",
		"hola":                       "/",
		"https://evil.com":           "/",
		"javascript:alert(1)":        "/",
		"//evil.com":                 "/",
		"///evil.com":                "/",
		`/\evil.com`:                 "/",
		`\\evil.com`:                 "/",
		`/hola\..\x`:                 "/",
		"/\t/evil.com":               "/",
		"/\n/evil.com":               "/",
		"/\r/evil.com":               "/",
		"/\t\\evil.com":              "/",
		"\t//evil.com":               "/",
		" //evil.com":                "/",
		"/\x00/evil.com":             "/",
		"/\x1f/evil.com":             "/",
		"/\x7f/evil.com":             "/",
		"/\u0085/evil.com":           "/",
		"/hola/\nSet-Cookie: a=b":    "/",
		"/hola/../otra/":             "/",
		"/hola/%2e%2E/otra/":         "/",
		"/.//evil.com":               "/",
		"/hola/%zz":                  "/",
	} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, quiero %q", in, got, want)
		}
	}
}

// nextFor en los dos modos: bajo /<app>/ solo rutas de esa app; en el puerto
// propio, cualquiera local menos las de la pasarela.
func TestNextFor(t *testing.T) {
	normal := httptest.NewRequest("GET", "/hola/_login", nil)
	propio := normal.WithContext(context.WithValue(normal.Context(), siteKey{}, "dossier"))
	for _, c := range []struct{ next, normal, propio string }{
		{"/hola/x?a=1", "/hola/x?a=1", "/hola/x?a=1"},
		{"/hola", "/hola", "/hola"},
		{"/otra/", "/hola/", "/otra/"},
		{"/holamundo", "/hola/", "/holamundo"},
		{"/hola/_login", "/hola/", "/hola/_login"},
		{"/hola/%5flogout", "/hola/", "/hola/%5flogout"},
		{"/hola/../otra", "/hola/", "/"},
		{"/_hs", "/hola/", "/"},
		{"/_hs/_login", "/hola/", "/"},
		{"/%5fhs/_login", "/hola/", "/"},
		{"/x/../_hs/_login", "/hola/", "/"},
		{"/_hsotra", "/hola/", "/_hsotra"},
		{"/\t/evil.com", "/hola/", "/"},
		{"/\n/evil.com", "/hola/", "/"},
		{`/\evil.com`, "/hola/", "/"},
		{"//evil.com/hola/", "/hola/", "/"},
		{"", "/hola/", "/"},
	} {
		if got := nextFor(normal, "hola", c.next); got != c.normal {
			t.Errorf("nextFor(%q) bajo /hola/ = %q, quiero %q", c.next, got, c.normal)
		}
		if got := nextFor(propio, "hola", c.next); got != c.propio {
			t.Errorf("nextFor(%q) en su puerto = %q, quiero %q", c.next, got, c.propio)
		}
	}
}

// El login con un next malo no lleva fuera, en ninguno de los tres.
func TestLoginNoRedirigeFuera(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	pass, err := h.g.users.create("ana", "Ana", []string{"hola"}, "usuario")
	if err != nil {
		t.Fatal(err)
	}
	h.g.apps["hola"] = appSpec{Name: "hola", Port: h.g.apps["hola"].Port, Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443}}
	site := httptest.NewServer(h.g.siteHandler("hola"))
	defer site.Close()
	const malo = "/\t/evil.com"
	resp, err := c.PostForm(h.gw.URL+"/login", url.Values{"password": {"correcta-y-larga"}, "code": {h.code()}, "next": {malo}})
	if err != nil || resp.Header.Get("Location") != "/" {
		t.Errorf("panel: %v %q", err, resp.Header.Get("Location"))
	}
	resp, err = c.PostForm(site.URL+"/_hs/_login", url.Values{"username": {"ana"}, "password": {pass}, "next": {malo}})
	if err != nil || resp.Header.Get("Location") != "/" {
		t.Errorf("puerto propio: %v %q", err, resp.Header.Get("Location"))
	}
}

// comoNavegador resuelve una dirección como la norma WHATWG: sin espacios ni
// controles en los extremos, sin tabuladores ni saltos de línea, y con «\»
// como «/». Devuelve si se queda en el mismo sitio.
func comoNavegador(loc string) (mismo bool) {
	loc = strings.TrimFunc(loc, func(c rune) bool { return c <= ' ' })
	loc = strings.NewReplacer("\t", "", "\n", "", "\r", "", `\`, "/").Replace(loc)
	return strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//")
}

// go test ./internal/gateway -run '^$' -fuzz FuzzNext
func FuzzNext(f *testing.F) {
	for _, s := range []string{"/hola/", "//a.com", "/\t/a.com", `/\a.com`, "/\r\n/a.com", "https://a.com", "/_hs/_login", "/%5fhs", "/hola/../a", "/hola/%2e%2e/a",
		"/.//a.com", "/hola/_login", "/?a=//b", "/#//b", "/\x00/a", "/a:b@c/", "/%zz", "/ñ"} {
		f.Add(s)
	}
	normal := httptest.NewRequest("GET", "/hola/_login", nil)
	propio := normal.WithContext(context.WithValue(normal.Context(), siteKey{}, "dossier"))
	f.Fuzz(func(t *testing.T, in string) {
		// loc es lo que acaba saliendo en Location tras http.Redirect.
		loc := func(next string) string {
			w := httptest.NewRecorder()
			http.Redirect(w, normal, next, http.StatusSeeOther)
			return w.Header().Get("Location")
		}
		ruta := func(s string) string {
			u, err := url.Parse(s)
			if err != nil {
				t.Fatalf("%q → %q: no se puede leer: %v", in, s, err)
			}
			return u.Path
		}
		for _, next := range []string{safeNext(in), nextFor(normal, "hola", in), nextFor(propio, "hola", in)} {
			if !comoNavegador(next) || !comoNavegador(loc(next)) {
				t.Fatalf("%q sale fuera: next %q, Location %q", in, next, loc(next))
			}
		}
		if p := ruta(loc(nextFor(normal, "hola", in))); p != "/hola" && !strings.HasPrefix(p, "/hola/") {
			t.Fatalf("%q sale de la app: %q", in, p)
		}
		if p := ruta(loc(nextFor(propio, "hola", in))); p == siteBase || strings.HasPrefix(p, siteBase+"/") {
			t.Fatalf("%q entra en la pasarela: %q", in, p)
		}
	})
}
