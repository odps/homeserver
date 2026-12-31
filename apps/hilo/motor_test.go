package hilo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"homeserver/apps/hilo/telar"
)

var _ telar.Motor = (*motor)(nil)

func TestMotor(t *testing.T) {
	code, answer := http.StatusOK, ""
	var path, body string
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Firma") != r.URL.Path || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s: %v", r.Method, r.URL, r.Header)
		}
		var raw json.RawMessage
		json.NewDecoder(r.Body).Decode(&raw)
		path, body = r.URL.String(), string(raw)
		rw.WriteHeader(code)
		rw.Write([]byte(answer))
	}))
	defer srv.Close()
	m := newMotor(srv.URL+"/", func(r *http.Request) { r.Header.Set("X-Firma", r.URL.Path) })
	ctx := t.Context()
	m.pause = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }

	answer = `{"text":"{\"a\":1}","micros":1200,"in":10,"cached":0,"out":5,"model":"otro","finish":"stop"}`
	r, err := m.IA(ctx, telar.Peticion{Fase: "guion", Modelo: "gpt-5.4", Esfuerzo: "high", Salida: 100, Sistema: "s", Usuario: "u"})
	if err != nil || r.Texto != `{"a":1}` || r.Micros != 1200 {
		t.Errorf("IA: %+v %v", r, err)
	}
	if path != "/interno/ia" || body != `{"model":"gpt-5.4","effort":"high","max_output":100,"system":"s","user":"u"}` {
		t.Errorf("pide %s %s", path, body)
	}
	answer = `{"text":"{\"a\":","micros":900,"finish":"length"}`
	if r, err = m.IA(ctx, telar.Peticion{}); !errors.Is(err, telar.ErrIlegible) || passing(err) || r.Micros != 900 {
		t.Errorf("cortada: %+v %v", r, err)
	}
	// Lo que falla también se paga, y su motivo no se repite: puede citar lo que se lee.
	code, answer = http.StatusBadGateway, `{"error":"cita secreta","micros":300}`
	if r, err = m.IA(ctx, telar.Peticion{}); err == nil || r.Micros != 300 || strings.Contains(err.Error(), "secreta") {
		t.Errorf("con un fallo: %+v %v", r, err)
	}

	code = http.StatusUnprocessableEntity
	if _, err = m.IA(ctx, telar.Peticion{}); !errors.Is(err, telar.ErrFiltro) || passing(err) {
		t.Errorf("con el filtro: %v", err)
	}

	code, answer = http.StatusOK, `{"results":[{"title":"T","url":"https://ejemplo.com/","text":"X"}]}`
	list, err := m.Busca(ctx, strings.Repeat("ñ", 500))
	if err != nil || len(list) != 1 || list[0] != (telar.Resultado{Titulo: "T", URL: "https://ejemplo.com/", Texto: "X"}) || path != "/interno/buscar" {
		t.Errorf("Busca: %+v %v", list, err)
	}
	if strings.Count(body, "ñ") != maxQuery {
		t.Error("pasa una búsqueda más larga de lo que se admite")
	}
	if !strings.Contains(body, `"lang":"en"`) {
		t.Errorf("las búsquedas de telar van en inglés: %s", body)
	}
	code, answer = http.StatusServiceUnavailable, `{"error":"no hay clave"}`
	if _, err = m.Busca(ctx, "x"); !errors.Is(err, telar.ErrSinBuscador) {
		t.Errorf("sin clave: %v", err)
	}
	if _, _, err = m.Pagina(ctx, "https://ejemplo.com/"); err == nil || errors.Is(err, telar.ErrSinBuscador) {
		t.Errorf("Pagina con un 503: %v", err)
	}
	code, answer = http.StatusOK, `{"title":"T","text":"Hola"}`
	if title, text, err := m.Pagina(ctx, "https://ejemplo.com/"); err != nil || title != "T" || text != "Hola" || path != "/interno/pagina" {
		t.Errorf("Pagina: %q %q %v", title, text, err)
	}
	answer = `<html>`
	if _, _, err := m.Pagina(ctx, "https://ejemplo.com/"); err == nil {
		t.Error("da por buena una respuesta que no es JSON")
	}
	srv.Close()
	if _, err := m.IA(ctx, telar.Peticion{}); err == nil || strings.Contains(err.Error(), srv.URL) {
		t.Errorf("sin asistente: %v", err)
	}
}

// El buscador admite una por segundo: las de un contraste van seguidas, y si se le pide de más
// contesta que no.
func TestSearchPace(t *testing.T) {
	refuse, asked := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		if asked++; asked <= refuse {
			rw.WriteHeader(http.StatusTooManyRequests)
			return
		}
		rw.Write([]byte(`{"results":[]}`))
	}))
	defer srv.Close()
	m := newMotor(srv.URL, func(*http.Request) {})
	var waits []time.Duration
	m.pause = func(ctx context.Context, d time.Duration) error { waits = append(waits, d); return ctx.Err() }
	for range 3 {
		if _, err := m.Busca(t.Context(), "x"); err != nil {
			t.Fatal(err)
		}
	}
	for i, d := range waits[1:] {
		if d < searchGap/2 || d > searchGap {
			t.Errorf("espera %d: %v", i+1, d)
		}
	}
	asked, refuse = 0, 2
	if _, err := m.Busca(t.Context(), "x"); err != nil || asked != 3 {
		t.Errorf("no espera a que le dejen: %d veces, %v", asked, err)
	}
	asked, refuse = 0, 99
	if _, err := m.Busca(t.Context(), "x"); err == nil || asked != searchTries {
		t.Errorf("no se rinde: %d veces, %v", asked, err)
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Busca(gone, "x"); !errors.Is(err, context.Canceled) {
		t.Errorf("cortada: %v", err)
	}
}

// Una petición que se corta la cobra el proveedor. La que no llega a salir, no.
func TestLostRequestIsPaid(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var in json.RawMessage
		json.NewDecoder(r.Body).Decode(&in)
		cancel()
		<-r.Context().Done()
	}))
	m := newMotor(srv.URL, func(*http.Request) {})
	p := telar.Peticion{Usuario: strings.Repeat("ñ", 35_000), Salida: 100}
	if r, err := m.IA(ctx, p); !errors.Is(err, context.Canceled) || r.Micros < 21_500 || r.Micros > 25_000 {
		t.Errorf("cortada: %d, %v", r.Micros, err)
	}
	if r, err := m.IA(ctx, p); err == nil || r.Micros != 0 {
		t.Errorf("sin salir: %d, %v", r.Micros, err)
	}
	srv.Close()
	if r, err := m.IA(t.Context(), p); err == nil || r.Micros != 0 {
		t.Errorf("sin asistente: %d, %v", r.Micros, err)
	}
	if n := lostCost(telar.Peticion{Salida: 100}, time.Hour); n != 1290 {
		t.Errorf("no puede escribir más de lo que se le deja: %d", n)
	}
}
