package httpx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"homeserver/platform/app"
	"homeserver/platform/ui"
)

// client pide páginas como el navegador de una persona, detrás de la pasarela.
type client struct {
	t *testing.T
	h http.Handler
}

func (c client) do(method, path, form string, headers ...string) *httptest.ResponseRecorder {
	c.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(form))
	r.Header.Set("X-Auth-User", "marta")
	r.Header.Set("X-Auth-Name", "Marta <i>")
	r.Header.Set("X-Forwarded-Prefix", "/notas")
	r.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Del(headers[i])
		if headers[i+1] != "" {
			r.Header.Set(headers[i], headers[i+1])
		}
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, r)
	return rec
}

func (c client) want(rec *httptest.ResponseRecorder, status int, texts ...string) {
	c.t.Helper()
	if rec.Code != status {
		c.t.Errorf("%d, quiero %d", rec.Code, status)
	}
	for _, s := range texts {
		if !strings.Contains(rec.Body.String(), s) {
			c.t.Errorf("falta %q", s)
		}
	}
}

func newClient(t *testing.T) (client, *testWeb, *bytes.Buffer) {
	log := &bytes.Buffer{}
	w, h := newTestWeb(t, testApp(), log)
	return client{t, h}, w, log
}

func TestPagina(t *testing.T) {
	c, _, _ := newClient(t)
	rec := c.do("GET", "/nota/3?ok=guardado", "")
	c.want(rec, 200, `<title>Editar · Notas</title>`, `href="/notas/vacia"`, `<p class="toast" role="status">Guardado.</p>`,
		`action="/notas/_logout"`, `Marta &lt;i&gt;`, `Regar las plantas &lt;b&gt;de marta&lt;/b&gt;`, `Borrar…`)
	if n := strings.Count(rec.Body.String(), `aria-current="page"`); n != 1 {
		t.Errorf("%d pestañas marcadas", n)
	}
	h := rec.Header()
	for k, want := range map[string]string{
		"Content-Type":            "text/html; charset=utf-8",
		"Cache-Control":           "no-store",
		"Referrer-Policy":         "same-origin",
		"Content-Security-Policy": "default-src 'none'; style-src 'self'; img-src 'self'; manifest-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'",
	} {
		if h.Get(k) != want {
			t.Errorf("%s: %q", k, h.Get(k))
		}
	}
	// Un aviso que la app no conoce no se enseña: el texto no sale de la dirección.
	if rec := c.do("GET", "/nota/3?ok=Llama+al+900", ""); strings.Contains(rec.Body.String(), "toast") || strings.Contains(rec.Body.String(), "900") {
		t.Error("el aviso sale de la dirección")
	}
	c.want(c.do("GET", "/?mal=1", ""), 422, `role="alert">El importe no es un número.`)
	c.want(c.do("GET", "/nota/3?borrar=1", ""), 200, `name="confirmar" value="1"`, `action="/notas/nota/3/borrar"`)
}

// TestCSP: ninguna página lleva nada que su política no deje, y el script solo donde se pide.
func TestCSP(t *testing.T) {
	a := testApp()
	inline := regexp.MustCompile(`(?i)<style|\sstyle=|\son[a-z]+=|javascript:|<script(?:[^>]*src=)?[^>]*>[^<]`)
	external := regexp.MustCompile(`(?:src|href|action)="(?:https?:)?//`)
	for _, js := range []bool{false, true} {
		a.JS = js
		_, h := newTestWeb(t, a, &bytes.Buffer{})
		c := client{t, h}
		for _, path := range []string{"/", "/nota/3?borrar=1", "/vacia", "/no-hay"} {
			rec := c.do("GET", path, "")
			if m := inline.FindString(rec.Body.String()); m != "" {
				t.Errorf("%s: %q en la página", path, m)
			}
			if m := external.FindString(rec.Body.String()); m != "" {
				t.Errorf("%s: pide algo de fuera: %q", path, m)
			}
			csp := rec.Header().Get("Content-Security-Policy")
			if strings.Contains(csp, "script-src 'self'") != js || strings.Contains(rec.Body.String(), "<script") != js || strings.Contains(csp, "connect-src") {
				t.Errorf("%s con JS=%v: %s", path, js, csp)
			}
		}
	}
	if got := csp(true, true); !strings.HasSuffix(got, "; script-src 'self'; connect-src 'self'") {
		t.Error(got)
	}
}

func TestSinIdentidad(t *testing.T) {
	c, w, _ := newClient(t)
	c.want(c.do("GET", "/", "", "X-Auth-User", ""), 401, "Hay que entrar")
	c.want(c.do("POST", "/nota/3", "texto=x", "X-Auth-User", ""), 401)
	c.want(c.do("GET", "/antigua/grande", "", "X-Auth-User", ""), 401)
	if rec := c.do("GET", "/", "", "X-Auth-User", ""); strings.Contains(rec.Body.String(), "Marta") {
		t.Error("menú de cuenta sin cuenta")
	}
	if w.saved != "" {
		t.Error("ha guardado algo sin saber de quién")
	}
}

func TestFormulario(t *testing.T) {
	c, w, _ := newClient(t)
	rec := c.do("POST", "/nota/3", "texto=pan")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/?mes=2026-11&ok=guardado#hoy" || w.saved != "pan" {
		t.Errorf("%d %q %q", rec.Code, rec.Header().Get("Location"), w.saved)
	}
	w.saved = ""
	c.want(c.do("POST", "/nota/3", "texto="+strings.Repeat("a", maxForm)), 413, "Es demasiado grande")
	c.want(c.do("POST", "/nota/3", "texto=%zz"), 400, "No se ha entendido")
	c.want(c.do("GET", "/nota/3/borrar", ""), 405, "Aquí no hay nada")
	for _, id := range []string{"0", "-3", "x", "3x", "99999999999999999999"} {
		c.want(c.do("POST", "/nota/"+id, "texto=a"), 404)
	}
	if w.saved != "" {
		t.Errorf("ha guardado %q", w.saved)
	}
}

// TestForm: la que usan las apps que no usan Handler responde lo mismo.
func TestForm(t *testing.T) {
	c, w, _ := newClient(t)
	w.site.HandleFunc("POST /suelto", func(rw http.ResponseWriter, r *http.Request) {
		if Form(rw, r, 100) {
			rw.Write([]byte("leído " + r.PostForm.Get("a")))
		}
	})
	c.want(c.do("POST", "/suelto", "a=b"), 200, "leído b")
	c.want(c.do("POST", "/suelto", "a="+strings.Repeat("a", 100)), 413, `<header class="bar">`, "Es demasiado grande", "pasa del tamaño que se admite")
	c.want(c.do("POST", "/suelto", "a=%zz"), 400, `<header class="bar">`, "No se ha entendido")
}

func TestBorrar(t *testing.T) {
	c, w, _ := newClient(t)
	rec := c.do("POST", "/nota/3/borrar", "")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/nota/3?borrar=1#borrar" || w.saved != "" {
		t.Errorf("sin confirmar: %d %q %q", rec.Code, rec.Header().Get("Location"), w.saved)
	}
	// En la dirección no vale: tiene que venir en el formulario.
	if c.do("POST", "/nota/3/borrar?confirmar=1", ""); w.saved != "" {
		t.Error("borra con ?confirmar=1")
	}
	rec = c.do("POST", "/nota/3/borrar", "confirmar=1")
	if rec.Header().Get("Location") != "/?ok=borrado" || w.saved != "borrada 3" {
		t.Errorf("confirmado: %q %q", rec.Header().Get("Location"), w.saved)
	}
}

func TestBack(t *testing.T) {
	for to, want := range map[string]string{
		"/":                     "/?ok=si",
		"/a?mes=2026-11&cat=3":  "/a?mes=2026-11&cat=3&ok=si",
		"/a#b":                  "/a?ok=si#b",
		"/con%20espacio":        "/con%20espacio?ok=si",
		"":                      "/?ok=si",
		"a":                     "/?ok=si",
		"//otra.example/a":      "/?ok=si",
		"https://otra.example/": "/?ok=si",
		"javascript:alert(1)":   "/?ok=si",
		`/\otra.example`:        "/?ok=si",
		"/%2Fotra.example":      "/?ok=si",
		"/%5Cotra.example":      "/?ok=si",
		"/../_cuenta":           "/?ok=si",
		"/a/%2e%2e/_cuenta":     "/?ok=si",
		"/a\nSet-Cookie: x":     "/?ok=si",
	} {
		rec := httptest.NewRecorder()
		Back(rec, httptest.NewRequest("POST", "/x/y", nil), to, "si")
		if got := rec.Header().Get("Location"); got != want || rec.Code != http.StatusSeeOther {
			t.Errorf("Back(%q) lleva a %q (%d); quiero %q", to, got, rec.Code, want)
		}
	}
	rec := httptest.NewRecorder()
	if Back(rec, httptest.NewRequest("POST", "/x", nil), "/a?b=1", ""); rec.Header().Get("Location") != "/a?b=1" {
		t.Errorf("sin aviso: %q", rec.Header().Get("Location"))
	}
}

func TestBase(t *testing.T) {
	for in, want := range map[string]string{"/notas": "/notas", "/notas/": "/notas", "": "", "notas": "", "//otra.example": "", "/a//b": "", `/"><b>`: "", "/a.b": ""} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("X-Forwarded-Prefix", in)
		if got := Base(r); got != want {
			t.Errorf("Base(%q) = %q, quiero %q", in, got, want)
		}
	}
}

func TestErrores(t *testing.T) {
	c, _, log := newClient(t)
	const shell = `<header class="bar">`
	c.want(c.do("GET", "/no-hay/secreto-de-la-url", ""), 404, shell, "Aquí no hay nada", `href="/notas/"`)
	c.want(c.do("GET", "/nota/500", ""), 404, shell)
	c.want(c.do("GET", "/nota/x", ""), 404, shell)
	if rec := c.do("GET", "/no-hay/secreto-de-la-url", ""); strings.Contains(rec.Body.String(), "secreto") {
		t.Error("la página repite la dirección")
	}
	if log.Len() != 0 {
		t.Errorf("un 404 no se registra: %s", log)
	}

	rec := c.do("GET", "/falla", "")
	c.want(rec, 500, shell, "Algo ha fallado", "Probar otra vez")
	if strings.Contains(rec.Body.String(), "secreto") || strings.Contains(rec.Body.String(), "strconv") {
		t.Error("la página enseña la causa")
	}
	if s := log.String(); !strings.Contains(s, `ruta="GET /falla"`) || !strings.Contains(s, "leer la nota") || !strings.Contains(s, "strconv.Atoi: invalid syntax") || strings.Contains(s, "secreto") {
		t.Errorf("log: %s", s)
	}

	// Una plantilla que falla no deja media página.
	rec = c.do("GET", "/rota", "")
	c.want(rec, 500, "Algo ha fallado")
	if strings.Contains(rec.Body.String(), "a medias") || strings.Count(rec.Body.String(), "<!doctype") != 1 {
		t.Error("sale la página a medias")
	}
	for _, r := range []*httptest.ResponseRecorder{rec, c.do("GET", "/no-hay", "")} {
		if h := r.Header(); h.Get("Cache-Control") != "no-store" || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") || h.Get("Content-Length") != strconv.Itoa(r.Body.Len()) {
			t.Errorf("cabeceras de la página de error: %v", h)
		}
	}
}

// TestErroresEnTexto: los http.Error de una app que no usa Handler salen en la carcasa,
// con sus palabras si son para la persona.
func TestErroresEnTexto(t *testing.T) {
	c, _, _ := newClient(t)
	c.want(c.do("GET", "/antigua/grande", ""), 413, "Es demasiado grande", "La foto pesa demasiado.")
	c.want(c.do("GET", "/antigua/nada", ""), 404, "Puede que se haya borrado")
	rec := c.do("GET", "/antigua/interno", "")
	c.want(rec, 500, "Algo ha fallado")
	if strings.Contains(rec.Body.String(), "10.0.0.1") {
		t.Error("enseña la causa")
	}
	rec = c.do("POST", "/", "")
	c.want(rec, 405, `<header class="bar">`)
	if rec.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("Allow: %q", rec.Header().Get("Allow"))
	}

	// Lo que no es una página se queda como estaba.
	if rec := c.do("GET", "/antigua/json", ""); rec.Code != 400 || rec.Body.String() != `{"error":"fecha"}` {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	for _, headers := range [][]string{{"Accept", "*/*"}, {"Accept", ""}, {"Sec-Fetch-Mode", "cors"}} {
		rec := c.do("GET", "/antigua/grande", "", headers...)
		if rec.Code != 413 || rec.Body.String() != "La foto pesa demasiado.\n" {
			t.Errorf("%v: %d %q", headers, rec.Code, rec.Body)
		}
		rec = c.do("GET", "/falla", "", headers...)
		if rec.Code != 500 || strings.Contains(rec.Body.String(), "<") {
			t.Errorf("%v: %d %q", headers, rec.Code, rec.Body)
		}
	}
	c.want(c.do("GET", "/antigua/grande", "", "Sec-Fetch-Mode", "navigate"), 413, "<!doctype html>")
}

// TestYaRespondido: un error después de empezar a responder no añade otra página.
func TestYaRespondido(t *testing.T) {
	c, w, log := newClient(t)
	w.site.Get("/a-medias", func(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
		rw.Write([]byte("una exportación"))
		return errors.New("se ha cortado")
	})
	if rec := c.do("GET", "/a-medias", ""); rec.Code != 200 || rec.Body.String() != "una exportación" || !strings.Contains(log.String(), "se ha cortado") {
		t.Errorf("%d %q; log: %s", rec.Code, rec.Body, log)
	}
}

// TestSeHaIdo: quien cierra la página no es un error del servidor.
func TestSeHaIdo(t *testing.T) {
	_, w, log := newClient(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := httptest.NewRequest("GET", "/", nil)
	w.site.Fail(httptest.NewRecorder(), r.WithContext(ctx), "leer", fmt.Errorf("consulta: %w", ctx.Err()))
	if log.Len() != 0 {
		t.Errorf("log: %s", log)
	}
	w.site.Fail(httptest.NewRecorder(), r, "leer", context.Canceled) // otra cosa se ha cancelado sola
	if !strings.Contains(log.String(), "op=leer") {
		t.Errorf("log: %s", log)
	}
}

// TestRutasComunes: lo que New pone por su cuenta, donde la pasarela lo espera.
func TestRutasComunes(t *testing.T) {
	c, _, _ := newClient(t)
	css := regexp.MustCompile(`href="/notas(/static/[0-9a-f]{12}/app\.css)"`).FindStringSubmatch(c.do("GET", "/", "").Body.String())
	if css == nil {
		t.Fatal("la página no enlaza su hoja con el hash")
	}
	if rec := c.do("GET", css[1], "", "X-Auth-User", ""); rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("%s: %d %v", css[1], rec.Code, rec.Header())
	}
	c.want(c.do("GET", "/manifest.webmanifest", "", "X-Auth-User", ""), 200, `"start_url": "/notas/"`)
	c.want(c.do("GET", "/static/icon.svg", "", "X-Auth-User", ""), 200)
	if rec := c.do("HEAD", css[1], ""); rec.Code != 200 || rec.Body.Len() != 0 {
		t.Errorf("HEAD: %d y %d bytes", rec.Code, rec.Body.Len())
	}
}

// TestPanico: lo que responde platform/app a un pánico también lleva la carcasa.
func TestPanico(t *testing.T) {
	env := &app.Env{Mux: http.NewServeMux()}
	if _, err := New(env, testApp()); err != nil {
		t.Fatal(err)
	}
	c := client{t, env.ErrorPage}
	c.want(c.do("GET", "/nota/1", ""), 500, "Algo ha fallado", `class="tabs"`)
}

func TestNewSinCarcasa(t *testing.T) {
	if _, err := New(&app.Env{Mux: http.NewServeMux()}, ui.App{Title: "x"}); err == nil {
		t.Error("una app mal descrita no debe arrancar")
	}
}
