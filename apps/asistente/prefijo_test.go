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

// El proveedor reutiliza (y cobra menos) el comienzo que se repite: la fecha va
// al final y nada de lo anterior cambia con ella. Lo de no borrar sigue siendo
// la última norma.
func TestPromptStablePrefix(t *testing.T) {
	for _, c := range []config{{AppsUser: "ana", Apps: []string{"agenda", "libros"}}, {AllowDelete: true}} {
		one := systemPrompt(c, time.Date(2026, 11, 3, 9, 14, 0, 0, madrid))
		two := systemPrompt(c, time.Date(2027, 2, 28, 23, 59, 0, 0, madrid))
		p1, end1, ok1 := strings.Cut(one, "\n\nAhora es ")
		p2, end2, ok2 := strings.Cut(two, "\n\nAhora es ")
		if !ok1 || !ok2 || p1 != p2 || len(p1) < 10000 {
			t.Fatalf("lo de antes de la fecha cambia o falta: %d y %d bytes", len(p1), len(p2))
		}
		if want := "martes 3 de noviembre de 2026, 09:14 (hora de España).\nPróximos días: hoy martes 2026-11-03, miércoles 2026-11-04, "; !strings.HasPrefix(end1, want) || !strings.HasSuffix(end1, "martes 2026-11-10.") {
			t.Fatalf("fecha: %q", end1)
		}
		if end1 == end2 {
			t.Fatal("la fecha no cambia")
		}
		rules := strings.Split(p1, "\n- ")
		if last := rules[len(rules)-1]; strings.HasPrefix(last, "Ahora mismo no puedes borrar nada") == c.AllowDelete {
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
	full := toolNames(a)
	for _, text := range []string{"hola", "¿Qué libro estoy leyendo?", "¿cuánto cuesta la luz de casa?", "actualiza mi currículum"} {
		got := toolNames(pickTools(a, text, nil))
		at := -1
		for _, n := range got {
			i := slices.Index(full, n)
			if i <= at {
				t.Fatalf("%q: %s cambia de sitio", text, n)
			}
			at = i
		}
	}
}

// Sin pistas caben todas las apps menos Dossier; ninguna de las que se usan se
// queda fuera por ir la última.
func TestAllAppsFitWithoutDossier(t *testing.T) {
	if appOrder[len(appOrder)-1] != "dossier" {
		t.Fatalf("Dossier debe ir la última: %v", appOrder)
	}
	for app := range appWords {
		if !slices.Contains(appOrder, app) {
			t.Errorf("%s no está en appOrder", app)
		}
	}
	var all []tool
	all = append(all, fakeTools("", "notas", 11)...)
	n := 0
	for app, count := range map[string]int{"noticias": 7, "libros": 9, "entreno": 19, "agenda": 22, "cartera": 8, "papeles": 4, "compra": 4,
		"casa": 6, "habitos": 6, "series": 9, "coche": 6, "leer": 5, "gastos": 5, "dossier": 46} {
		all = append(all, fakeTools(app, app, count)...)
		n++
	}
	if c := count(pickTools(sortTools(all), "hola", nil)); len(c) != n || c["dossier"] != 0 {
		t.Fatalf("%v", c)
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
	a.store.addUsage(ctx, 10, 5)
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
