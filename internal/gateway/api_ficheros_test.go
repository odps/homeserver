package gateway

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const unFichero = "/api/v1/gastos/file/book/019b5a60-7c1e-7d44-9f0a-3b1c5e7a9d21"

// Un fichero de la API: entra quien entra a las operaciones, por trozos, y se queda en el móvil.
func TestAPIFicheros(t *testing.T) {
	p := nuevaPuertaAPI(t)
	const libro = "0123456789"
	p.app.contesta(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/epub+zip")
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("ETag", `"abc"`)
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(libro))
	})
	pide := func(tok, method, ruta string, cab ...string) (*http.Response, string) {
		t.Helper()
		m := map[string]string{"Content-Type": "", "Authorization": ""}
		if tok != "" {
			m["Authorization"] = "Bearer " + tok
		}
		for i := 0; i < len(cab); i += 2 {
			m[cab[i]] = cab[i+1]
		}
		return p.pide(t, p.client(), method, ruta, nil, m)
	}

	resp, cuerpo := pide(p.deAna, "GET", unFichero+"?token=no")
	h := resp.Header
	if resp.StatusCode != 200 || cuerpo != libro || h.Get("Cache-Control") != "private, no-cache" || h.Get("ETag") != `"abc"` ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != "default-src 'none'; sandbox" || h.Get(cabeceraPedido) == "" {
		t.Fatalf("el fichero: %d %q %v", resp.StatusCode, cuerpo, h)
	}
	_, r, _ := p.app.ultima()
	if r.URL.RequestURI() != "/api/v1/file/book/019b5a60-7c1e-7d44-9f0a-3b1c5e7a9d21" && r.URL.RequestURI() != "/gastos/api/v1/file/book/019b5a60-7c1e-7d44-9f0a-3b1c5e7a9d21" {
		t.Errorf("a la app le llega %s", r.URL.RequestURI())
	}
	if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
		t.Error("a la app le llega con qué entra")
	}

	resp, cuerpo = pide(p.deAna, "GET", unFichero, "Range", "bytes=4-", "If-Range", `"abc"`)
	if resp.StatusCode != 206 || cuerpo != libro[4:] || resp.Header.Get("Content-Range") != "bytes 4-9/10" {
		t.Errorf("un trozo: %d %q %v", resp.StatusCode, cuerpo, resp.Header)
	}
	if resp, cuerpo = pide(p.deAna, "GET", unFichero, "Range", "bytes=4-", "If-Range", `"otro"`); resp.StatusCode != 200 || cuerpo != libro {
		t.Errorf("un trozo de otro fichero: %d %q", resp.StatusCode, cuerpo)
	}
	if resp, _ = pide(p.deAna, "GET", unFichero, "If-None-Match", `"abc"`); resp.StatusCode != 304 {
		t.Errorf("el mismo: %d", resp.StatusCode)
	}
	resp, cuerpo = pide(p.deAna, "GET", unFichero, "Range", "bytes=10-")
	if resp.StatusCode != 416 || !strings.Contains(cuerpo, `"code":"invalid_input"`) || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Content-Range") != "bytes */10" {
		t.Errorf("ya estaba entero: %d %q %v", resp.StatusCode, cuerpo, resp.Header)
	}

	// Quién se queda fuera, y lo que no es un fichero: a la app no le llega nada.
	antes, _, _ := p.app.ultima()
	for _, k := range []struct {
		tok, method, ruta string
		status            int
		code              string
	}{
		{"", "GET", unFichero, 401, "unauthenticated"},
		{p.deEva, "GET", unFichero, 401, "unauthenticated"}, // como en las operaciones
		{p.deAna, "GET", strings.Replace(unFichero, "gastos", "hola", 1), 404, "not_found"},
		{p.deAna, "GET", "/api/v1/gastos/file/book/12", 404, "not_found"},
		{p.deAna, "GET", unFichero + "/x", 404, "not_found"},
		{p.deAna, "POST", unFichero, 404, "not_found"},
	} {
		resp, cuerpo := pide(k.tok, k.method, k.ruta)
		esError(t, resp, cuerpo, k.status, k.code)
	}
	if ahora, _, _ := p.app.ultima(); ahora != antes {
		t.Errorf("a la app le llegan %d", ahora-antes)
	}
}

// Lo que va mal sale en JSON, sin lo que diga la app, y no se guarda en ningún sitio.
func TestAPIFicheroQueFalla(t *testing.T) {
	p := nuevaPuertaAPI(t)
	cab := map[string]string{"Authorization": "Bearer " + p.deAna}
	for _, k := range []struct {
		da, quiere int
		code       string
	}{{404, 404, "not_found"}, {500, 503, "unavailable"}, {302, 503, "unavailable"}} {
		p.app.contesta(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "private, max-age=9")
			w.Header().Set("Location", "/otra")
			w.WriteHeader(k.da)
			io.WriteString(w, "secreto de la app")
		})
		resp, cuerpo := p.pide(t, p.client(), "GET", unFichero, nil, cab)
		if strings.Contains(cuerpo, "secreto") {
			t.Errorf("%d: %s", k.da, cuerpo)
		}
		resp.Header.Del("Location") // en un 404 no lleva a ningún sitio
		esError(t, resp, cuerpo, k.quiere, k.code)
	}
	// Lo que no dice que se puede guardar, no se guarda.
	p.app.contesta(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=9")
		io.WriteString(w, "x")
	})
	if resp, _ := p.pide(t, p.client(), "GET", unFichero, nil, cab); resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("se guarda: %s", resp.Header.Get("Cache-Control"))
	}
}

// Las portadas de una estantería no gastan lo de las operaciones.
func TestAPIFicherosLimite(t *testing.T) {
	p := nuevaPuertaAPI(t)
	cab := map[string]string{"Authorization": "Bearer " + p.deAna}
	c := p.client()
	for range maxAPI {
		p.pide(t, c, "GET", unFichero, nil, cab)
	}
	resp, cuerpo := p.pide(t, c, "GET", unFichero, nil, cab)
	esError(t, resp, cuerpo, 429, "rate_limited")
	if resp.Header.Get("Retry-After") == "" {
		t.Error("no dice cuándo volver")
	}
	if resp, cuerpo = p.pide(t, c, "POST", crear, strings.NewReader("{}"), cab); resp.StatusCode != 200 {
		t.Errorf("una operación, después: %d %s", resp.StatusCode, cuerpo)
	}
}
