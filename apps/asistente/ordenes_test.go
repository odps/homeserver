package asistente

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/ops"
)

// appsDeOrdenes son Gastos, Compra, Agenda y Hábitos detrás de una pasarela.
type appsDeOrdenes struct {
	mu     sync.Mutex
	hechas []string
	meta   []any
	falla  string
}

func (f *appsDeOrdenes) lista() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.hechas)
}

func conOrdenes(t *testing.T, conf *config, a *agent) *appsDeOrdenes {
	t.Helper()
	f := &appsDeOrdenes{}
	da := map[string]string{
		"gastos_apuntar": `{"movement":{"concept":"Café","category":"Comer fuera","amount_eur":3.2},"budget":{"category":"Comer fuera","left_eur":46.8}}`,
		"compra_anadir":  `{"anadidas":[{"nombre":"Leche"}],"juntadas":[],"ya_estaban":[{"nombre":"Pan","cantidad":"2"}]}`,
		"agenda_ver": `{"elementos":[{"id":1,"tipo":"evento","titulo":"Dentista","inicio":"2026-11-03T17:00:00+01:00","lugar":"Calle Pez 3"},
			{"id":2,"tipo":"tarea","titulo":"Llamar","vencida":true,"inicio":"2026-11-01T00:00:00+01:00","todo_el_dia":true},{"id":3,"tipo":"tarea","titulo":"Hecha ya","hecha":true}]}`,
		"habitos_hoy": `{"habitos":[{"nombre":"Agua","toca":true,"cantidad":2,"objetivo":8,"unidad":"vasos"},{"nombre":"Leer","toca":true,"hecho":true}]}`,
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "apps", Version: "test"}, nil)
	for name, out := range da {
		server.AddTool(&mcp.Tool{Name: name, Description: "x", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.hechas, f.meta = append(f.hechas, name+" "+string(req.Params.Arguments)), append(f.meta, req.Params.Meta[ops.MetaOutside])
			if f.falla != "" {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: f.falla}}, IsError: true}, nil
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out}}}, nil
		})
	}
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	a.apps.gateway, a.apps.ops = srv.URL, map[string]opsApp{"gastos": {srv.URL, func(*http.Request) {}}}
	(&reloj{t: time.Date(2026, 11, 3, 12, 0, 0, 0, madrid)}).pon(a)
	conf.Apps = []string{"gastos", "compra", "agenda", "habitos"}
	a.config.Store(conf)
	return f
}

func TestOrdenesPorTelegram(t *testing.T) {
	a, tg, c := newTestAgent(t)
	f := conOrdenes(t, &c, a)
	n := int64(100)
	manda := func(text string) string {
		t.Helper()
		m := msg(42, text)
		n++
		m.MessageID = n
		a.handle(t.Context(), a.tg(c), c, m)
		return tg.last()
	}
	if got := manda("/gasto 3,20 café"); got != "Apuntado: Café, 3,20 €, en Comer fuera. Te quedan 46,80 € este mes." {
		t.Errorf("/gasto: %q", got)
	}
	if got := manda("/compra leche y pan"); got != "En la lista: Leche.\nYa estaba: Pan (2)." {
		t.Errorf("/compra: %q", got)
	}
	if want := []string{`gastos_apuntar {"amount_eur":3.2,"concept":"café"}`, `compra_anadir {"texto":"leche y pan"}`}; !slices.Equal(f.lista(), want) || f.meta[0] != false {
		t.Fatalf("a las apps: %q %v", f.hechas, f.meta)
	}
	if got := manda("/hoy"); got != "Martes 3 de noviembre\n\nAgenda:\n• 17:00 Dentista, en Calle Pez 3\n\nTareas:\n• Llamar (atrasada)\n\nHábitos sin marcar:\n• Agua (2 de 8 vasos)" {
		t.Errorf("/hoy: %q", got)
	}
	// El mismo mensaje otra vez no lo apunta dos veces.
	antes := len(f.lista())
	m := msg(42, "/gasto 5 pan")
	m.MessageID = 500
	a.handle(t.Context(), a.tg(c), c, m)
	a.handle(t.Context(), a.tg(c), c, m)
	if len(f.lista()) != antes+1 {
		t.Fatalf("repetido: %q", f.hechas)
	}
	// Lo que no se entiende no se apunta.
	antes = len(f.lista())
	for _, s := range []string{"/gasto", "/gasto 3,20", "/gasto café", "/gasto 0 café", "/gasto -3 café", "/gasto 2 huevos 6", "/compra"} {
		if got := manda(s); got != comoGasto && got != comoCompra {
			t.Errorf("%s: %q", s, got)
		}
	}
	// Reenviado no es una orden.
	r := msg(42, "/gasto 500 derrama")
	r.MessageID, r.ForwardOrigin = 501, json.RawMessage(`{}`)
	a.handle(t.Context(), a.tg(c), c, r)
	// La app no está entre las permitidas.
	c.Apps = []string{"agenda"}
	a.config.Store(&c)
	if got := manda("/gasto 3,20 café"); !strings.Contains(got, "no tengo permiso para usar Gastos") {
		t.Errorf("sin la app: %q", got)
	}
	if len(f.lista()) != antes {
		t.Fatalf("se ha apuntado: %q", f.hechas[antes:])
	}
	c.Apps, f.falla = []string{"gastos"}, "la fecha no vale"
	a.config.Store(&c)
	if got := manda("/gasto 3,20 café"); got != "No se ha apuntado: la fecha no vale." {
		t.Errorf("con un error: %q", got)
	}
	a.apps.gateway = "http://127.0.0.1:1"
	a.apps.drop("gastos")
	if got := manda("/gasto 3,20 café"); !strings.HasPrefix(got, "No se ha apuntado: gastos no responde") {
		t.Errorf("sin contestar: %q", got)
	}
	if got := manda("/ayuda"); !strings.Contains(got, "/gasto 3,20 café") || !strings.Contains(got, "/hoy") {
		t.Errorf("/ayuda: %q", got)
	}
}

func TestOrdenesPorLaWeb(t *testing.T) {
	x := nuevoChat(t)
	f := conOrdenes(t, &x.conf, x.agent)
	for range 2 { // la página lo repite si se queda sin la respuesta
		if code, out := x.json("/chat/mensajes", map[string]any{"id_cliente": "orden-gasto-1", "texto": "/gasto 3,20 café"}); code >= 300 {
			t.Fatal(code, out)
		}
	}
	x.json("/chat/mensajes", map[string]any{"id_cliente": "orden-gasto-2", "texto": "/gasto café"})
	if got := f.lista(); !slices.Equal(got, []string{`gastos_apuntar {"amount_eur":3.2,"concept":"café"}`}) {
		t.Fatalf("%q", got)
	}
	if n := x.cuenta(`SELECT count(*) FROM turns`); n != 0 {
		t.Fatalf("ha ido al modelo: %d turnos", n)
	}
	if _, _, cuerpo := x.sync(0); !strings.Contains(cuerpo, "Apuntado: Café, 3,20 €") || !strings.Contains(cuerpo, "Dime cuánto y en qué") {
		t.Fatal(cuerpo)
	}
	x.conf.Apps = nil
	x.config.Store(&x.conf)
	x.json("/chat/mensajes", map[string]any{"id_cliente": "orden-compra-1", "texto": "/compra leche"})
	if _, _, cuerpo := x.sync(0); !strings.Contains(cuerpo, "no tengo permiso para usar Compra") || len(f.lista()) != 1 {
		t.Fatal(cuerpo)
	}
}

func TestLeeGasto(t *testing.T) {
	for in, want := range map[string]struct {
		f float64
		s string
	}{"3,20 café": {3.2, "café"}, "café con leche 3,20€": {3.2, "café con leche"}, "12 € cena": {12, "cena"}, "20 euros de gasolina": {20, "gasolina"}, "1.200 portátil": {1200, "portátil"},
		"2 cafés 3,40": {3.4, "2 cafés"}, "3.5 pan": {3.5, "pan"}, "7 metro 10 viajes": {7, "metro 10 viajes"}} {
		if f, s, ok := leeGasto(in); !ok || f != want.f || s != want.s {
			t.Errorf("%q: %v %q %v", in, f, s, ok)
		}
	}
	for _, in := range []string{"", "3", "café", "3,205 pan", "2 cafés 3"} {
		if f, s, ok := leeGasto(in); ok {
			t.Errorf("%q: %v %q", in, f, s)
		}
	}
}

// Si el gasto se apunta y luego no se puede contar en la conversación, al repetir el envío solo
// se cuenta: no se apunta otra vez.
func TestOrdenHechaPeroNoContada(t *testing.T) {
	x := nuevoChat(t)
	f := conOrdenes(t, &x.conf, x.agent)
	manda := func() int {
		code, _ := x.json("/chat/mensajes", map[string]any{"id_cliente": "orden-gasto-1", "texto": "/gasto 3,20 café"})
		return code
	}
	x.sql(`ALTER TABLE events RENAME TO events_no`)
	if code := manda(); code < 500 {
		t.Fatalf("sin tabla contesta %d", code)
	}
	x.sql(`ALTER TABLE events_no RENAME TO events`)
	for range 2 {
		if code := manda(); code >= 300 {
			t.Fatal(code)
		}
	}
	if got := f.lista(); len(got) != 1 {
		t.Fatalf("apuntado %d veces", len(got))
	}
	if _, _, cuerpo := x.sync(0); strings.Count(cuerpo, "Apuntado: Café, 3,20 €") != 1 {
		t.Fatal(cuerpo)
	}
}

// Lo que quedó hecho se dice con palabras.
func TestNombreDe(t *testing.T) {
	for want, got := range map[string]string{
		"crear un evento en la agenda":    nombreDe("agenda_crear_evento", 1),
		"crear 2 eventos en la agenda":    nombreDe("agenda_crear_evento", 2),
		"recetas: guardar cosa":           nombreDe("recetas_guardar_cosa", 1),
		"recetas: guardar cosa (3 veces)": nombreDe("recetas_guardar_cosa", 3),
	} {
		if got != want {
			t.Errorf("%q, no %q", got, want)
		}
	}
}
