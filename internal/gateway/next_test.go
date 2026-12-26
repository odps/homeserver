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

// peticionDe es una petición a <base>/_login: en la raíz, dentro de una app o en el puerto
// propio de otra.
func peticionDe(base string) *http.Request {
	r := httptest.NewRequest("GET", base+"/_login", nil)
	switch base {
	case "":
	case siteBase:
		r.SetPathValue("app", "dossier")
		r = r.WithContext(context.WithValue(r.Context(), siteKey{}, "dossier"))
	default:
		r.SetPathValue("app", base[1:])
	}
	return r
}

func pasarelaConDossier() *gateway {
	return &gateway{apps: map[string]appSpec{"hola": {Name: "hola"}, "dossier": {Name: "dossier", Site: &siteSpec{PublicPort: 8443}}}}
}

// Adónde se vuelve, en cada base: bajo /<app>/, a rutas de esa app; en el puerto propio, a
// las suyas; en la raíz, a cualquiera del puerto normal. Nunca a las de entrar o salir, y
// a Mi cuenta sí: después de confirmar hay que poder volver.
func TestNextDe(t *testing.T) {
	g := pasarelaConDossier()
	for _, c := range []struct{ next, hola, propio, raiz string }{
		{"/hola/x?a=1", "/hola/x?a=1", "/hola/x?a=1", "/hola/x?a=1"},
		{"/hola", "/hola", "/hola", "/hola"},
		{"/otra/", "/hola/", "/otra/", "/otra/"},
		{"/holamundo", "/hola/", "/holamundo", "/holamundo"},
		{"/hola/_login", "/hola/", "/hola/_login", "/"},
		{"/hola/%5flogout", "/hola/", "/hola/%5flogout", "/"},
		{"/hola%2F_logout", "/hola/", "/hola%2F_logout", "/"},
		{"/hola/_codigo", "/hola/", "/hola/_codigo", "/"},
		{"/hola/_confirmar?next=/", "/hola/", "/hola/_confirmar?next=/", "/"},
		{"/hola/_otra", "/hola/", "/hola/_otra", "/hola/_otra"},
		{"/hola/_cuenta", "/hola/_cuenta", "/hola/_cuenta", "/hola/_cuenta"},
		{"/hola/_cuenta/clave", "/hola/_cuenta/clave", "/hola/_cuenta/clave", "/hola/_cuenta/clave"},
		{"/_cuenta/codigo", "/hola/", "/_cuenta/codigo", "/_cuenta/codigo"},
		{"/administracion/", "/hola/", "/administracion/", "/administracion/"},
		{"/_login", "/hola/", "/_login", "/"},
		{"/_logout", "/hola/", "/_logout", "/"},
		{"/login", "/hola/", "/login", "/"},
		{"/logout", "/hola/", "/logout", "/"},
		// A otro puerto no se puede saltar desde un formulario.
		{"/dossier/jobs", "/hola/", "/dossier/jobs", "/"},
		{"/hola/../otra", "/hola/", "/", "/"},
		{"/_hs", "/hola/", "/", "/_hs"},
		{"/_hs/_login", "/hola/", "/", "/"},
		{"/%5fhs/_login", "/hola/", "/", "/"},
		{"/_hs/_cuenta", "/hola/", "/_hs/_cuenta", "/_hs/_cuenta"},
		{"/_hs/_cuenta/clave", "/hola/", "/_hs/_cuenta/clave", "/_hs/_cuenta/clave"},
		{"/x/../_hs/_login", "/hola/", "/", "/"},
		{"/_hsotra", "/hola/", "/_hsotra", "/_hsotra"},
		{"/\t/evil.com", "/hola/", "/", "/"},
		{"/\n/evil.com", "/hola/", "/", "/"},
		{`/\evil.com`, "/hola/", "/", "/"},
		{"//evil.com/hola/", "/hola/", "/", "/"},
		{"", "/hola/", "/", "/"},
	} {
		for base, want := range map[string]string{"/hola": c.hola, siteBase: c.propio, "": c.raiz} {
			if got := g.nextDe(peticionDe(base), c.next); got != want {
				t.Errorf("nextDe(%q) en %q = %q, quiero %q", c.next, base, got, want)
			}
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
	if err != nil || resp.Header.Get("Location") != rutaAdministracion {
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
		"/.//a.com", "/hola/_login", "/_hs/_cuenta/x", "/?a=//b", "/#//b", "/\x00/a", "/a:b@c/", "/%zz", "/ñ"} {
		f.Add(s)
	}
	g, normal, propio, raiz := pasarelaConDossier(), peticionDe("/hola"), peticionDe(siteBase), peticionDe("")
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
		for _, next := range []string{safeNext(in), g.nextDe(normal, in), g.nextDe(propio, in), g.nextDe(raiz, in)} {
			if !comoNavegador(next) || !comoNavegador(loc(next)) {
				t.Fatalf("%q sale fuera: next %q, Location %q", in, next, loc(next))
			}
		}
		if p := ruta(loc(g.nextDe(normal, in))); p != "/hola" && !strings.HasPrefix(p, "/hola/") {
			t.Fatalf("%q sale de la app: %q", in, p)
		}
		if p := ruta(loc(g.nextDe(propio, in))); p == siteBase || strings.HasPrefix(p, siteBase+"/") && p != siteBase+"/_cuenta" && !strings.HasPrefix(p, siteBase+"/_cuenta/") {
			t.Fatalf("%q entra en la pasarela: %q", in, p)
		}
	})
}
