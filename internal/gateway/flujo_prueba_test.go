package gateway

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// abreFlujo pide el flujo de prueba con las cookies de c; id es Last-Event-ID.
func (h *harness) abreFlujo(t *testing.T, c *http.Client, query, id string) *http.Response {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", h.gw.URL+rutaFlujo+query, nil)
	req.Header.Set("Accept", "text/event-stream")
	if id != "" {
		req.Header.Set("Last-Event-ID", id)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// primerEvento espera la primera línea «id:»: el flujo ya está abierto.
func primerEvento(t *testing.T, resp *http.Response) string {
	t.Helper()
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if id, ok := strings.CutPrefix(sc.Text(), "id: "); ok {
			return id
		}
	}
	t.Fatalf("flujo sin eventos: %d %v", resp.StatusCode, sc.Err())
	return ""
}

func TestFlujoDePrueba(t *testing.T) {
	h := newHarness(t)
	// Dura más que el tope de respuesta y que el plazo de cada escritura.
	h.g.plazos = &plazos{cuerpo: 100 * time.Millisecond, respuesta: 200 * time.Millisecond, escritura: 200 * time.Millisecond, latido: 100 * time.Millisecond, flujo: 600 * time.Millisecond}
	c := h.client()

	// Solo para quien abre Administración: ni sin sesión, ni con otra cuenta, ni con token.
	if resp := h.abreFlujo(t, c, "", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sin sesión: %d", resp.StatusCode)
	}
	h.appLogin(t, c, "maria", []string{"hola"}, "usuario")
	if resp := h.abreFlujo(t, c, "", ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("con una cuenta que no abre Administración: %d", resp.StatusCode)
	}
	h.login(t, c)

	resp := h.abreFlujo(t, c, "", "")
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("flujo: %d %v", resp.StatusCode, resp.Header)
	}
	got := body(t, resp)
	if strings.Count(got, "id: ") != 6 || !strings.Contains(got, "id: 1\ndata: 1/6\n\n") || !strings.HasSuffix(got, "id: 6\ndata: 6/6\n\nevent: fin\ndata: fin\n\n") {
		t.Fatalf("eventos: %q", got)
	}
	// Al reconectar sigue por donde iba, y al acabar no se reconecta más.
	got = body(t, h.abreFlujo(t, c, "", "4"))
	if strings.Count(got, "id: ") != 2 || !strings.Contains(got, "id: 5\n") {
		t.Fatalf("con Last-Event-ID: %q", got)
	}
	if resp := h.abreFlujo(t, c, "", "6"); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("terminado: %d", resp.StatusCode)
	}

	resp, _ = c.Get(h.gw.URL + rutaPaginaFlujo)
	if page := body(t, resp); resp.StatusCode != 200 || !strings.Contains(page, `data-ruta="/_hs/flujo-prueba"`) || !strings.Contains(page, "/static/flujo-prueba.js") || !strings.Contains(page, urlEstatico("/static", "app.css")) {
		t.Fatalf("página: %d %q", resp.StatusCode, page)
	}
	if resp, _ := h.client().Get(h.gw.URL + rutaPaginaFlujo); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("página sin sesión: %d", resp.StatusCode)
	}
}

func TestFlujoDePruebaMaximo(t *testing.T) {
	h := newHarness(t)
	h.g.plazos = &plazos{cuerpo: time.Minute, respuesta: time.Minute, escritura: time.Minute, latido: time.Minute, flujo: time.Hour}
	c := h.client()
	h.login(t, c)
	uno := h.abreFlujo(t, c, "?prueba=a", "")
	primerEvento(t, uno)
	primerEvento(t, h.abreFlujo(t, c, "", ""))
	if resp := h.abreFlujo(t, c, "", ""); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("tercero: %d", resp.StatusCode)
	}
	// La misma prueba que reconecta sustituye a su conexión vieja.
	if id := primerEvento(t, h.abreFlujo(t, c, "?prueba=a", "7")); id != "8" {
		t.Fatalf("reconexión: sigue por %s", id)
	}
	if _, err := io.ReadAll(uno.Body); err != nil {
		t.Fatalf("la conexión vieja no acabó bien: %v", err)
	}
	if resp := h.abreFlujo(t, c, "", ""); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("tercero tras reconectar: %d", resp.StatusCode)
	}
}

// Los flujos de prueba no gastan huecos: con dos abiertos caben 128 peticiones
// a la vez, y con esas 128 en curso se puede abrir uno.
func TestFlujoDePruebaFueraDelCupo(t *testing.T) {
	h := newHarness(t)
	h.g.plazos = &plazos{cuerpo: time.Minute, respuesta: time.Minute, escritura: time.Minute, latido: time.Minute, flujo: time.Hour}
	dentro := make(chan bool, 256) // true: llegó a la app; false: rechazada
	soltar := make(chan struct{})
	suelta := sync.OnceFunc(func() { close(soltar) })
	defer suelta()
	lenta := atiende(t, func(w http.ResponseWriter, r *http.Request) {
		dentro <- true
		<-soltar
	})
	h.g.apps["hola"] = appSpec{Name: "hola", Port: portOf(t, lenta)}
	tok, _ := h.g.tokens.create("agente", "", []string{"hola"}, 0)
	c := h.client()
	h.login(t, c)
	primerEvento(t, h.abreFlujo(t, c, "", ""))

	var fuera sync.WaitGroup
	for range 128 {
		fuera.Go(func() {
			req, _ := http.NewRequest("GET", h.gw.URL+"/hola/", nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
				dentro <- false
			} else {
				resp.Body.Close()
			}
		})
	}
	for range 128 {
		if !<-dentro {
			t.Error("una petición normal sin hueco: el flujo lo gasta")
		}
	}
	if resp, _ := http.Get(h.gw.URL + "/healthz"); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("el cupo no está lleno: %d", resp.StatusCode)
	}
	primerEvento(t, h.abreFlujo(t, c, "", ""))
	suelta()
	fuera.Wait()
}
