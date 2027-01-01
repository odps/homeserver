package agenda

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"homeserver/platform/httpx"
)

// habitsServer contesta como Hábitos: lo mismo que comprueba su test (testdata/dia.json).
func habitsServer(t *testing.T) *httptest.Server {
	t.Helper()
	day, err := os.ReadFile("../habitos/testdata/dia.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		if r.Method != "POST" || r.URL.Path != "/interno/dia" || r.URL.RawQuery != "" || in["usuario"] != "ana" {
			http.Error(rw, "no", http.StatusBadRequest)
			return
		}
		rw.Write(day)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// La portada, viendo hoy, enseña los hábitos de hoy a quien tiene Hábitos.
func TestHabitsOnHome(t *testing.T) {
	svc := newTestService(t)
	logs := logTo(svc)
	svc.habits = habitsToday(habitsServer(t).URL, unsigned)
	get := func(user, path, juntas string) string {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("X-Auth-User", user)
		r.Header.Set("X-Forwarded-Prefix", "/agenda")
		r.Header.Set(httpx.JuntasHeader, juntas)
		rec := httptest.NewRecorder()
		webMux(t, svc, newDAV(svc.store, svc.log)).ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	page := get("ana", "/", "habitos")
	for _, want := range []string{`<a href="/habitos/">Hábitos · 1 de 3</a>`, `id="h1"`, "Beber agua", "3 de 8 vasos · aviso a las 10:00", "1 de 3 esta semana",
		`action="/habitos/marcar"`, `name="desde" value="agenda"`, `name="dia" value="2026-11-12"`, `name="accion" value="sumar"`, `name="accion" value="deshacer"`,
		"Sin eventos ni tareas para hoy.", `href="/habitos/habito/nuevo?desde=agenda">Hábito</a>`} {
		if !strings.Contains(page, want) {
			t.Errorf("falta %s", want)
		}
	}
	if page := get("ana", "/", ""); strings.Contains(page, "/habitos/") || strings.Contains(page, "Beber agua") {
		t.Error("salen sin tener Hábitos")
	}
	next := svc.now().AddDate(0, 0, 14).In(madrid).Format(time.DateOnly)
	if page := get("ana", "/?desde="+next, "habitos"); strings.Contains(page, "Beber agua") {
		t.Error("salen otro día")
	}
	if page := get("luis", "/", "habitos"); strings.Contains(page, "Beber agua") || !strings.Contains(page, "Tus hábitos no han cargado") {
		t.Error("a luis: los de ana, o no dice que no han cargado")
	}

	// Sin ninguno hoy, nada; sin ninguno creado, cómo crear el primero.
	svc.habits = func(context.Context, string) (habitsDay, error) { return habitsDay{Any: true}, nil }
	if page := get("ana", "/", "habitos"); strings.Contains(page, "Hábitos ·") || strings.Contains(page, "primer hábito") || !strings.Contains(page, "Nada apuntado para hoy.") {
		t.Error("hoy no toca ninguno, y sale algo")
	}
	svc.habits = func(context.Context, string) (habitsDay, error) { return habitsDay{}, nil }
	if page := get("ana", "/", "habitos"); !strings.Contains(page, "Crea tu primer hábito") {
		t.Error("sin ninguno, no dice cómo crearlo")
	}

	// Ni un error ni un pánico dejan sin portada, y al log no va nada de la persona.
	svc.habits = func(context.Context, string) (habitsDay, error) { return habitsDay{}, errors.New("Beber agua") }
	get("ana", "/", "habitos")
	svc.habits = func(context.Context, string) (habitsDay, error) { panic("roto") }
	if page := get("ana", "/", "habitos"); !strings.Contains(page, "Tus hábitos no han cargado") {
		t.Error("no dice que no han cargado")
	}
	if log := logs.String(); strings.Contains(log, "agua") || strings.Contains(log, "ana") || !strings.Contains(log, "hábitos de hoy") {
		t.Errorf("log: %s", log)
	}
}

// Si Hábitos no contesta, la portada sale a tiempo.
func TestHomeDoesNotWait(t *testing.T) {
	svc := newTestService(t)
	stuck := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(20 * time.Second):
		}
	}))
	defer stuck.Close()
	defer stuck.CloseClientConnections()
	svc.habits = habitsToday(stuck.URL, unsigned)
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Auth-User", "ana")
	r.Header.Set(httpx.JuntasHeader, "habitos")
	rec, start := httptest.NewRecorder(), time.Now()
	webMux(t, svc, newDAV(svc.store, svc.log)).ServeHTTP(rec, r)
	if took := time.Since(start); took > habitsWait+4*time.Second || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Tus hábitos no han cargado") {
		t.Errorf("tarda %s: %d", took, rec.Code)
	}
}

// Al añadir se elige qué, sin perder el día que se ha pedido; y donde algo se repite se dice
// cuándo es mejor un hábito, si la cuenta los tiene.
func TestChooseWhatToAdd(t *testing.T) {
	w, _ := samplePages(t)
	page := func(d pageData, tmpl string) string { return samplePage{tmpl: tmpl, data: d}.get(w).Body.String() }
	event := page(pageData{Form: formView{Kind: "evento", Date: "2027-01-13", Asked: "2027-01-13"}}, "evento.html")
	for _, want := range []string{`tipo=evento&amp;fecha=2027-01-13" aria-current="true">Evento`, `tipo=tarea&amp;fecha=2027-01-13">Tarea`, `href="/habitos/habito/nuevo?desde=agenda">Hábito`} {
		if !strings.Contains(event, want) {
			t.Errorf("al evento le falta %s", want)
		}
	}
	if old := page(pageData{Form: formView{ID: 3, Kind: "evento"}}, "evento.html"); strings.Contains(old, "Qué añades") {
		t.Error("al cambiar uno, pregunta qué se añade")
	}
	for name, p := range map[string]string{"tarea": page(pageData{Form: formView{Kind: "tarea"}}, "evento.html"), "rutinas": page(pageData{}, "rutinas.html")} {
		if !strings.Contains(p, `<a href="/habitos/habito/nuevo?desde=agenda">hábito</a>`) {
			t.Errorf("%s: no dice cuándo es mejor un hábito", name)
		}
	}
	svc := newTestService(t)
	for _, path := range []string{"/evento/nuevo?tipo=tarea", "/rutinas"} {
		if p := ask(t, svc, "ana", "GET", path, url.Values{}).Body.String(); strings.Contains(p, "/habitos/") {
			t.Errorf("%s: ofrece un hábito a quien no los tiene", path)
		}
	}
}

// El cuadro que se marca es el mismo en las dos apps.
func TestSameBox(t *testing.T) {
	theirs := ficheroWeb(t, "habitos", "static/app.css")
	n := 0
	for l := range strings.Lines(ficheroWeb(t, "agenda", "static/app.css")) {
		if strings.HasPrefix(l, ".cuadro") {
			if n++; !strings.Contains(theirs, l) {
				t.Errorf("en Hábitos no es así: %s", l)
			}
		}
	}
	if n == 0 {
		t.Error("no hay cuadro")
	}
}
