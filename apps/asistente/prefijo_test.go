package asistente

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// oneConn es el mismo pool con una sola conexión: quien pida otra mientras
// recorre unas filas o dentro de una transacción se queda esperando para
// siempre, y el test lo enseña. En producción hay dos.
func oneConn(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config()
	cfg.MinConns, cfg.MinIdleConns, cfg.MaxConns = 0, 0, 1
	one, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(one.Close)
	return one
}

// systemPrompt son todas las instrucciones juntas, con todas las apps abiertas.
func systemPrompt(c config, now time.Time) string {
	return normas(c) + "\n" + guias(slices.Clone(appOrder)) + "\n" + presenteTiempo("", now, now)
}

// El proveedor reutiliza (y cobra menos) el comienzo que se repite: con otra hora, otro
// mensaje, otros recuerdos y otros resultados, las normas, las guías y el hilo son los mismos
// bytes, y el turno siguiente empieza por ellos. Lo de no borrar sigue siendo la última norma.
func TestPromptStablePrefix(t *testing.T) {
	at := time.Date(2026, 11, 3, 9, 14, 0, 0, madrid)
	hilo := []mensaje{{ID: 1, Turno: 1, Orden: 1, Role: "user", Texto: "qué tengo hoy en la agenda", Dicho: at}, {ID: 2, Turno: 1, Orden: 1, Role: "assistant", Texto: "Nada.", Dicho: at}}
	tools := append(fakeTools("", "notas", 5), append(fakeTools("agenda", "agenda", 30), fakeTools("libros", "libros", 40)...)...)
	for _, c := range []config{{AppsUser: "ana", Apps: []string{"agenda", "libros"}}, {AllowDelete: true}} {
		mount := func(text, memory string, now time.Time, rs []resultado) prompt {
			return montaPrompt(paraMontar{c: c, t: turno{ID: 9, entrada: entrada{Texto: text, Dicho: now}, Oculto: text, Intento: 1}, ahora: now, hilo: hilo, memoria: memory, result: rs}, newSeleccion(tools))
		}
		one := mount("¿y mañana?", "", at.Add(time.Minute), nil)
		two := mount("vale", "Recuerdas: x", at.Add(time.Hour), []resultado{{ID: 3, Turno: 1, Tool: "agenda_ver", Estado: resHecha, resultadoCifrado: resultadoCifrado{Resultado: `{"eventos":[1]}`}}})
		if a, b := toJSON(one.msgs[:4]), toJSON(two.msgs[:4]); a != b || len(a) < 6000 {
			i := 0
			for i < min(len(a), len(b)) && a[i] == b[i] {
				i++
			}
			t.Fatalf("el comienzo cambia:\n%.300s\n%.300s", a[i:], b[i:])
		}
		if a, b := toolNames(one.sel.lista()), toolNames(two.sel.lista()); !slices.Equal(a, b) {
			t.Fatalf("las herramientas cambian: %d y %d", len(a), len(b))
		}
		last := one.msgs[len(one.msgs)-2:]
		if p, _ := last[0].Content.(string); last[0].Role != "system" || !strings.HasPrefix(p, "PRESENTE") || !strings.Contains(p, "martes 2026-11-03") || last[1].Role != "user" {
			t.Fatalf("el presente no va al final: %+v", last)
		}
		rules := strings.Split(strings.TrimSpace(normas(c)), "\n- ")
		if last := rules[len(rules)-1]; strings.Contains(last, "Ahora mismo no puedes borrar nada") == c.AllowDelete {
			t.Fatalf("última norma con borrar=%v: %.60q", c.AllowDelete, last)
		}
	}
}

func toolNames(tools []tool) []string {
	var out []string
	for _, t := range tools {
		out = append(out, t.def.Function.Name)
	}
	return out
}

// Las herramientas salen siempre en el mismo orden, contesten las apps en el
// que contesten y se hable de lo que se hable.
func TestToolOrderFixed(t *testing.T) {
	apps := map[string]int{"dossier": 49, "agenda": 27, "entreno": 22, "libros": 9, "noticias": 9, "cartera": 9, "casa": 6, "nueva": 3, "otra": 3}
	build := func(order []string) []tool {
		var l []tool
		for _, app := range order {
			l = append(l, fakeTools(app, app, apps[app])...)
		}
		l = append(l, fakeTools("", "notas", 12)...)
		return sortTools(l)
	}
	a := build([]string{"dossier", "agenda", "nueva", "entreno", "libros", "otra", "noticias", "cartera", "casa"})
	b := build([]string{"casa", "otra", "noticias", "cartera", "libros", "entreno", "nueva", "agenda", "dossier"})
	if !reflect.DeepEqual(toolNames(a), toolNames(b)) {
		t.Fatalf("orden distinto:\n%v\n%v", toolNames(a), toolNames(b))
	}
	var order []string
	for _, x := range a {
		if len(order) == 0 || order[len(order)-1] != x.app {
			order = append(order, x.app)
		}
	}
	if want := []string{"", "noticias", "libros", "entreno", "agenda", "cartera", "casa", "dossier", "nueva", "otra"}; !slices.Equal(order, want) {
		t.Fatalf("apps en orden %q", order)
	}
	if len(a) <= maxTools {
		t.Fatalf("el caso debe pasar del máximo: %d", len(a))
	}
	// Lo que se abre va detrás: lo que ya había no se mueve.
	sel := newSeleccion(a)
	sel.abrePorTexto("¿Qué libro estoy leyendo?")
	before := toolNames(sel.lista())
	sel.abrePorTexto("¿cuánto cuesta la luz de casa?")
	if after := toolNames(sel.lista()); len(after) != len(before)+6 || !slices.Equal(after[:len(before)], before) {
		t.Fatalf("cambian de sitio:\n%v\n%v", before, after)
	}
}

// Cada grupo tiene su orden, sus palabras y su línea en el catálogo.
func TestGroupsComplete(t *testing.T) {
	for _, g := range appOrder {
		if len(appWords[g]) == 0 || queHace[g] == "" || guiaApp[g] == "" && g != "dossier" {
			t.Errorf("a %s le falta algo", g)
		}
	}
	for g := range appWords {
		if !slices.Contains(appOrder, g) {
			t.Errorf("%s no está en appOrder", g)
		}
	}
}

// Un aviso de algo sin configurar (aquí, la clave de Brave) no hace preguntar
// otra vez al bot, al modelo y a todas las apps cada minuto. Algo que no
// contesta, sí: cada vez más espaciado, hasta que se arregla.
func TestRefreshOnlyWhenNeeded(t *testing.T) {
	a, _, c := newTestAgent(t)
	ctx := context.Background()
	var asked atomic.Int32
	var broken atomic.Bool
	target, _ := url.Parse(a.apps.gateway)
	proxy := httputil.NewSingleHostReverseProxy(target)
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"tools/list"`) {
			asked.Add(1)
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		r.URL.Path = strings.Replace(r.URL.Path, "/casa/", "/libros/", 1)
		proxy.ServeHTTP(w, r)
	}))
	defer gw.Close()
	a.apps.gateway = gw.URL
	c.Apps = []string{"libros"}
	a.config.Store(&c)

	// tick es una vuelta del estado cuando ha pasado since desde la anterior;
	// devuelve lo que falta para la próxima comprobación (con su margen).
	tick := func(since time.Duration) time.Duration {
		a.mu.Lock()
		a.refreshAt = a.refreshAt.Add(-since)
		a.mu.Unlock()
		a.refresh(ctx, false)
		a.mu.Lock()
		defer a.mu.Unlock()
		return (time.Until(a.refreshAt) + 5*time.Second).Round(10 * time.Second)
	}
	a.refresh(ctx, true)
	if len(a.problems) == 0 || a.fails != 0 {
		t.Fatalf("debe avisar de lo que falta sin contarlo como fallo: %v %d", a.problems, a.fails)
	}
	for i := 0; i < 9; i++ {
		tick(time.Minute)
	}
	if n := asked.Load(); n != 1 {
		t.Fatalf("en 9 minutos ha preguntado %d veces", n)
	}
	if tick(time.Minute); asked.Load() != 2 {
		t.Fatalf("a los 10 minutos: %d", asked.Load())
	}
	// Un fallo: al minuto, 2, 4 y 8, y luego cada 10.
	broken.Store(true)
	var waits []time.Duration
	wait := 10 * time.Minute
	for i := 0; i < 6; i++ {
		wait = tick(wait)
		waits = append(waits, wait)
	}
	if want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute, 10 * time.Minute}; !slices.Equal(waits, want) {
		t.Fatalf("esperas: %v", waits)
	}
	// Al cambiar las claves se empieza de nuevo.
	a.refresh(ctx, true)
	if a.fails != 1 {
		t.Fatalf("fallos tras cambiar las claves: %d", a.fails)
	}
	broken.Store(false)
	if wait := tick(time.Minute); wait != 10*time.Minute || a.fails != 0 || !slices.Contains(toolNames(a.tools), "libros_leyendo") {
		t.Fatalf("arreglado: %v %d %v", wait, a.fails, toolNames(a.tools))
	}
	// Las herramientas quedan ordenadas, no como vengan en la configuración.
	c.Apps = []string{"casa", "libros"}
	a.config.Store(&c)
	a.refresh(ctx, true)
	var apps []string
	for _, x := range a.tools {
		if len(apps) == 0 || apps[len(apps)-1] != x.app {
			apps = append(apps, x.app)
		}
	}
	if !slices.Equal(apps, []string{"", "libros", "casa"}) {
		t.Fatalf("orden de las apps: %q", apps)
	}
}

// El estado para el panel se escribe si cambia algo o cada pocos minutos.
func TestStatusOnlyWhenChanged(t *testing.T) {
	a, _, _ := newTestAgent(t)
	ctx := context.Background()
	read := func() (at time.Time, today int) {
		t.Helper()
		b, err := os.ReadFile(a.statusPath)
		if err != nil {
			t.Fatal(err)
		}
		var s struct {
			At    time.Time `json:"updated_at"`
			Today int       `json:"today"`
		}
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
		return s.At, s.Today
	}
	a.writeStatus(ctx, false)
	first, _ := read()
	time.Sleep(20 * time.Millisecond)
	a.writeStatus(ctx, false)
	if again, _ := read(); !again.Equal(first) {
		t.Fatal("escribe sin cambios")
	}
	a.store.apuntaUso(ctx, llmUsage{PromptTokens: 10, CompletionTokens: 5}, 0)
	a.writeStatus(ctx, false)
	changed, today := read()
	if !changed.After(first) || today != 1 {
		t.Fatalf("no publica el cambio: %v %d", changed, today)
	}
	time.Sleep(20 * time.Millisecond)
	a.writeStatus(ctx, true) // al cambiar las claves, aunque se vea igual
	forced, _ := read()
	if !forced.After(changed) {
		t.Fatal("no escribe al cambiar las claves")
	}
	// El panel lo da por parado a los cinco minutos.
	a.mu.Lock()
	a.statusAt = a.statusAt.Add(-statusEvery)
	a.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	a.writeStatus(ctx, false)
	if beat, _ := read(); !beat.After(forced) || statusEvery+time.Minute > 5*time.Minute {
		t.Fatal("sin señales de vida para el panel")
	}
}
