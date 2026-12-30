package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"homeserver/internal/gateway/hub"
)

const agendaDeMuestra = `{"day":"2026-03-10","days":[
 {"day":"2026-03-10","entries":[
  {"title":"Trabajo","day":"2026-03-10","start":"08:00","end":"15:00","routine":true,"path":"/agenda/evento/1"},
  {"title":"Dentista","day":"2026-03-10","start":"17:00","end":"18:00","path":"/agenda/evento/2"},
  {"title":"Vacaciones","day":"2026-03-09","last_day":"2026-03-12","path":"/agenda/evento/3"}]},
 {"day":"2026-03-11","entries":[{"title":"Taller","day":"2026-03-11","start":"13:15","path":"/agenda/evento/4"}]}],
 "tasks":[{"title":"Renovar el carné","day":"2026-03-01","path":"/agenda/tareas"},{"title":"Sin fecha","path":"/agenda/tareas"},
  {"title":"Hecha","day":"2026-03-01","done":true}]}`

func hoyA(t *testing.T, hora string) time.Time {
	t.Helper()
	d, err := time.ParseInLocation("2006-01-02 15:04", "2026-03-10 "+hora, madrid) // martes
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func dichas(list []lineaHoy) (out []string) {
	for _, l := range list {
		s := l.Cuando + "|" + l.Texto + "|" + l.Href
		if l.Mal {
			s += "|mal"
		}
		out = append(out, s)
	}
	return out
}

func TestLineasDeHoy(t *testing.T) {
	vencida := "vencida|Renovar el carné|/agenda/tareas|mal"
	for _, c := range []struct {
		que, hora, cuerpo string
		lee               func([]byte, time.Time) ([]lineaHoy, error)
		quiere            []string
	}{
		{"lo siguiente", "9:00", agendaDeMuestra, hoyAgenda, []string{"17:00|Dentista|/agenda/evento/2", vencida}},
		{"lo de ahora", "17:30", agendaDeMuestra, hoyAgenda, []string{"ahora|Dentista|/agenda/evento/2", vencida}},
		{"lo de todo el día", "19:00", agendaDeMuestra, hoyAgenda, []string{"hoy|Vacaciones|/agenda/evento/3", vencida}},
		{"lo de mañana", "19:00", strings.Replace(agendaDeMuestra, `"last_day":"2026-03-12"`, `"start":"10:00","end":"11:00"`, 1), hoyAgenda, []string{"mañana|Taller, a las 13:15|/agenda/evento/4", vencida}},
		{"sin los documentos", "9:00", strings.Replace(agendaDeMuestra, `"start":"17:00","end":"18:00",`, `"notes":"Vencimiento de Papeles. Los datos y los avisos se cambian allí.",`, 1), hoyAgenda, []string{"hoy|Vacaciones|/agenda/evento/3", vencida}},
		{"sin los documentos, por su marca", "9:00", strings.Replace(agendaDeMuestra, `"start":"17:00","end":"18:00",`, `"notes":"Mía","source":"papeles",`, 1), hoyAgenda, []string{"hoy|Vacaciones|/agenda/evento/3", vencida}},
		{"tareas de hoy", "9:00", `{"tasks":[{"title":"a","day":"2026-03-10","time":"08:30"},{"title":"b","day":"2026-03-09"},{"title":"c","day":"2026-03-10","time":"09:30","path":"https://otra.example/x"}]}`, hoyAgenda,
			[]string{"9:30|c|/agenda/", "|2 tareas vencidas|/agenda/|mal"}},
		{"nada", "9:00", `{"day":"2026-03-10","days":[],"tasks":[]}`, hoyAgenda, nil},

		{"rutina", "9:00", `{"day":"2026-03-10","week":[{"day":"2026-03-10","routine_id":"r2"}],"routines":[{"id":"r1","name":"Pierna"},{"id":"r2","name":"Torso"}]}`, hoyEntreno, []string{"hoy|Toca Torso|/entreno/gimnasio"}},
		{"a medias", "9:00", `{"day":"2026-03-10","session":{"day":"2026-03-10"}}`, hoyEntreno, []string{"ahora|Entreno a medias|/entreno/gimnasio"}},
		{"ya entrenado", "9:00", `{"day":"2026-03-10","week":[{"routine_id":"r1"}],"routines":[{"id":"r1","name":"Pierna"}],"session":{"finished_at":"2026-03-10T08:00:00Z"}}`, hoyEntreno, nil},
		{"descanso", "9:00", `{"day":"2026-03-10","week":[{"day":"2026-03-10"}],"routines":[{"id":"r1","name":"Pierna"}]}`, hoyEntreno, nil},

		{"hábitos", "9:00", `{"today":"2026-03-10","habits":[
			{"name":"Leer","kind":"yes_no","freq":"daily","marks":[{"day":"2026-03-10","amount":1}]},
			{"name":"Agua","kind":"amount","target":8,"freq":"daily","marks":[{"day":"2026-03-10","amount":3}]},
			{"name":"Lunes","kind":"yes_no","freq":"weekdays","weekdays":[1]},
			{"name":"Correr","kind":"yes_no","freq":"weekly","times":3,"week_done":0},
			{"name":"Diario","kind":"yes_no","freq":"weekly","times":7,"week_done":1},
			{"name":"Viejo","archived":true,"freq":"daily"}]}`, hoyHabito, []string{"1 de 3|Faltan Agua y Diario|/habitos/"}},
		{"todos hechos", "9:00", `{"today":"2026-03-10","habits":[{"name":"Leer","kind":"yes_no","freq":"daily","marks":[{"day":"2026-03-10","amount":1}]}]}`, hoyHabito, nil},

		{"libro", "9:00", `{"reading":[{"title":"La isla","progress":{"fraction":0.42},"path":"/libros/#/libros/1"}]}`, hoyLibros, []string{"42 %|La isla|/libros/#/libros/1"}},
		{"acabado", "9:00", `{"reading":[{"title":"La isla","progress":{"fraction":1}}]}`, hoyLibros, nil},
		{"sin empezar", "9:00", `{"reading":[{"title":"La isla"}]}`, hoyLibros, nil},
	} {
		got, err := c.lee([]byte(c.cuerpo), hoyA(t, c.hora))
		if err != nil || !slices.Equal(dichas(got), c.quiere) {
			t.Errorf("%s: %q %v", c.que, dichas(got), err)
		}
	}
	// De otra versión: o no se entiende o no dice nada, pero no se inventa ni se cae.
	for _, a := range appsHoy {
		for _, b := range []string{`{}`, `{"days":{},"week":7,"habits":"x","reading":{}}`, `{"days":null,"habits":[null],"reading":[null],"tasks":[null],"week":[null],"routines":[null]}`,
			// Con otros nombres: el título ya no está donde estaba.
			`{"day":"2026-03-10","today":"2026-03-10","days":[{"day":"2026-03-10","entries":[{"name":"x","day":"2026-03-10","start":"17:00"}]}],"tasks":[{"day":"2026-03-01"}],"habits":[{"title":"x"}],"reading":[{"name":"x","progress":{"fraction":0.5}}],"week":[{"routine_id":"r"}],"routines":[{"id":"r"}]}`} {
			if got, _ := a.lee([]byte(b), hoyA(t, "9:00")); len(got) != 0 {
				t.Errorf("%s con %s: %q", a.app, b, dichas(got))
			}
		}
	}
}

// Con lo que contestan las apps de verdad (api/fixtures): si una cambia de forma, su línea se iría
// sin que nadie lo notara.
func TestHoyConLasApps(t *testing.T) {
	for fichero, c := range map[string]struct {
		app, ahora string
		quiere     []string
	}{
		"agenda/today.get":         {"agenda", "2026-11-02 09:00", []string{"10:00|Llamar al taller|/agenda/evento/2", "vencida|Pagar el seguro|/agenda/evento/3|mal"}},
		"agenda/today.get-vacio":   {"agenda", "2026-11-02 09:00", nil},
		"entreno/today.get":        {"entreno", "2026-11-03 09:00", []string{"ahora|Entreno a medias|/entreno/gimnasio"}},
		"entreno/today.get-vacio":  {"entreno", "2026-11-03 09:00", nil},
		"habitos/today.get":        {"habitos", "2026-11-12 09:00", []string{"0 de 3|Faltan Beber agua, Meditar y 1 más|/habitos/"}},
		"habitos/today.get-vacia":  {"habitos", "2026-11-12 09:00", nil},
		"libros/library.get":       {"libros", "2026-11-12 09:00", []string{"42 %|El molino de las nubes|/libros/#/libros/1"}},
		"libros/library.get-vacia": {"libros", "2026-11-12 09:00", nil},
	} {
		b, err := os.ReadFile("../../api/fixtures/" + fichero + ".json")
		if err != nil {
			t.Fatal(err)
		}
		ahora, _ := time.ParseInLocation("2006-01-02 15:04", c.ahora, madrid)
		for _, a := range appsHoy {
			if a.app != c.app {
				continue
			}
			if got, err := a.lee(b, ahora); err != nil || !slices.Equal(dichas(got), c.quiere) {
				t.Errorf("%s: %q %v", fichero, dichas(got), err)
			}
		}
	}
}

func TestSaludo(t *testing.T) {
	for h, quiere := range map[string]string{"05:59": "Buenas noches", "06:00": "Buenos días", "14:00": "Buenas tardes", "21:00": "Buenas noches"} {
		if got := saludoDe(hoyA(t, h)); got != quiere {
			t.Errorf("%s: %s", h, got)
		}
	}
}

// ponHoy pone una app de las de «Hoy» que contesta eso.
func ponHoy(t *testing.T, g *gateway, app string, f http.HandlerFunc) {
	t.Helper()
	g.apps[app] = appSpec{Name: app, Port: portOf(t, atiende(t, f))}
}

func visitaHoy(cuenta, user string, apps ...string) visita {
	return visita{quien: quien{Cuenta: cuenta, User: user, Name: user, Role: "user", Via: "web"}, usuario: appUser{Apps: apps}}
}

func textos(list []hub.LineaHoy) (out []string) {
	for _, l := range list {
		out = append(out, l.Texto)
	}
	return out
}

func TestFranjaHoy(t *testing.T) {
	g := newHarness(t).g
	now := time.Date(2026, 3, 10, 9, 0, 0, 0, madrid)
	g.now = func() time.Time { return now }
	r := httptest.NewRequest("GET", "/", nil)
	var pedidas atomic.Int32
	suelta := make(chan struct{})
	var una atomic.Bool
	cierra := func() {
		if una.CompareAndSwap(false, true) {
			close(suelta)
		}
	}
	t.Cleanup(cierra)
	// Contesta con el nombre de quien pregunta, para ver que nadie recibe lo de otro.
	ponHoy(t, g, "libros", func(w http.ResponseWriter, r *http.Request) {
		pedidas.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/library.get" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		io.WriteString(w, `{"reading":[{"title":"El de `+r.Header.Get("X-Auth-User")+`","progress":{"fraction":0.5}}]}`)
	})
	ponHoy(t, g, "habitos", func(w http.ResponseWriter, r *http.Request) { // colgada
		select {
		case <-suelta:
		case <-r.Context().Done():
		}
		io.WriteString(w, `{"today":"2026-03-10","habits":[{"name":"Tarde","freq":"daily"}]}`)
	})
	ponHoy(t, g, "entreno", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusForbidden) })
	g.apps["agenda"] = appSpec{Name: "agenda", Port: 1} // parada

	luis, ana := visitaHoy("c-luis", "luis", "libros", "habitos", "entreno", "agenda"), visitaHoy("c-ana", "ana", "libros")
	t0 := time.Now()
	if got := textos(g.franjaHoy(r, luis)); !slices.Equal(got, []string{"El de luis"}) {
		t.Fatalf("%q", got)
	}
	if d := time.Since(t0); d > topeHoy+400*time.Millisecond {
		t.Fatalf("ha esperado %v", d)
	}
	t0 = time.Now()
	if g.franjaHoy(r, luis); time.Since(t0) > topeHoy/2 {
		t.Fatalf("la segunda visita también espera: %v", time.Since(t0))
	}
	if got := textos(g.franjaHoy(r, ana)); !slices.Equal(got, []string{"El de ana"}) {
		t.Fatalf("%q", got)
	}
	// Mismo nombre y otra cuenta: la de antes se borró.
	if got := g.franjaHoy(r, visitaHoy("c-otra", "luis", "libros")); len(got) != 1 || pedidas.Load() != 3 {
		t.Fatalf("%v %d", got, pedidas.Load())
	}
	// Durante un minuto no se vuelve a preguntar; sin permiso, ni lo guardado.
	g.franjaHoy(r, ana)
	if pedidas.Load() != 3 {
		t.Fatalf("%d peticiones", pedidas.Load())
	}
	if got := g.franjaHoy(r, visitaHoy("c-ana", "ana")); got != nil {
		t.Fatalf("sin permiso: %v", got)
	}
	// Lo que llegó tarde sale a la siguiente.
	cierra()
	for i := 0; ; i++ {
		if got := textos(g.franjaHoy(r, luis)); slices.Equal(got, []string{"Falta Tarde", "El de luis"}) {
			break
		} else if i > 100 {
			t.Fatalf("%q", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
	antes := pedidas.Load()
	g.hoy.olvida("ana", "libros") // ha cambiado algo: solo lo suyo
	g.franjaHoy(r, luis)
	if g.franjaHoy(r, ana); pedidas.Load() != antes+1 {
		t.Fatalf("%d peticiones de más", pedidas.Load()-antes)
	}
	now = now.Add(vidaHoy)
	if g.franjaHoy(r, ana); pedidas.Load() != antes+2 {
		t.Fatal("pasado el minuto, no pregunta")
	}
	if len(g.hoy.m) != 1 {
		t.Fatalf("guarda %d de antes", len(g.hoy.m))
	}
}

// Las cuentas a la vez, con -race.
func TestHoyALaVez(t *testing.T) {
	g := newHarness(t).g
	ponHoy(t, g, "libros", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"reading":[{"title":"El de `+r.Header.Get("X-Auth-User")+`","progress":{"fraction":0.5}}]}`)
	})
	acaba := make(chan struct{})
	for i := range 40 {
		go func() {
			defer func() { acaba <- struct{}{} }()
			u := []string{"luis", "ana"}[i%2]
			if got := textos(g.franjaHoy(httptest.NewRequest("GET", "/", nil), visitaHoy("c-"+u, u, "libros"))); len(got) > 0 && got[0] != "El de "+u {
				t.Errorf("a %s le sale %q", u, got)
			}
			g.hoy.olvida(u, "libros")
		}()
	}
	for range 40 {
		<-acaba
	}
}

// La caja de Talia, solo a la cuenta del chat, y con un id nuevo en cada página.
func TestInicioConTalia(t *testing.T) {
	c := movilDeLuis(t)
	c.g.apps[assistantApp] = appSpec{Name: assistantApp, Port: 1}
	c.g.users.update("luis", func(u *appUser) error { u.Apps = append(u.Apps, assistantApp); return nil })
	if strings.Contains(c.luis.get("/").texto, `name="id_cliente"`) {
		t.Fatal("la enseña a quien no tiene el chat")
	}
	c.asistenteDe("luis")
	id := func() string {
		_, resto, _ := strings.Cut(c.luis.get("/").texto, `name="id_cliente" value="`)
		id, _, _ := strings.Cut(resto, `"`)
		return id
	}
	if a, b := id(), id(); len(a) < 8 || len(a) > 64 || a == b {
		t.Fatalf("%q %q", a, b)
	}
}

// «Hecho» y «Posponer» en la bandeja de la web: lo mismo que desde el móvil.
func TestBotonesDeLaBandeja(t *testing.T) {
	c, id := conAviso(t, "Recordatorio: Tarea")
	n := c.luis
	pagina := n.get("/avisos/").texto
	for _, s := range []string{`action="/avisos/hecho"`, `action="/avisos/posponer"`, `id="a-` + id + `"`} {
		if !strings.Contains(pagina, s) {
			t.Errorf("falta %s", s)
		}
	}
	tok := n.token()
	for _, ruta := range []string{"hecho", "posponer"} {
		if r := n.post("/avisos/"+ruta, url.Values{"id": {id}, "cuando": {"1h"}}); r.StatusCode != http.StatusForbidden {
			t.Errorf("%s sin token: %d", ruta, r.StatusCode)
		}
	}
	ana := c.persona()
	c.entra(ana, "ana", "clave-de-ana-2c", c.secret)
	tAna := ana.token()
	for _, ruta := range []string{"hecho", "posponer"} {
		if r := ana.post("/avisos/"+ruta, url.Values{"csrf": {tAna}, "id": {id}, "cuando": {"1h"}}); r.StatusCode != http.StatusNotFound {
			t.Errorf("Ana, %s: %d", ruta, r.StatusCode)
		}
	}
	if a := c.deLuis()[0]; len(c.hechos) != 0 || a.Leido || !a.Vuelve.IsZero() {
		t.Fatalf("ha cambiado: %+v %q", a, c.hechos)
	}

	if r := n.post("/avisos/posponer", url.Values{"csrf": {tok}, "id": {id}, "cuando": {"nunca"}}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("sin hora: %d", r.StatusCode)
	}
	now := c.reloj.now().In(madrid)
	for cuando, hasta := range map[string]time.Time{"15min": now.Add(15 * time.Minute), "1h": now.Add(time.Hour), "manana": time.Date(now.Year(), now.Month(), now.Day()+1, 9, 0, 0, 0, madrid)} {
		n.quiere(n.post("/avisos/posponer", url.Values{"csrf": {tok}, "id": {id}, "cuando": {cuando}}), http.StatusSeeOther, "/avisos/#a-"+id)
		if a := c.deLuis()[0]; !a.Leido || a.Vuelve.Sub(hasta).Abs() > time.Second {
			t.Errorf("%s: %v, y no %v", cuando, a.Vuelve, hasta)
		}
	}

	c.mu.Lock()
	c.estadoHecho = http.StatusServiceUnavailable
	c.mu.Unlock()
	if r := n.post("/avisos/hecho", url.Values{"csrf": {tok}, "id": {id}}); r.StatusCode != http.StatusServiceUnavailable || c.deLuis()[0].Hecho {
		t.Fatalf("app caída: %d", r.StatusCode)
	}
	c.mu.Lock()
	c.estadoHecho, c.hechos = http.StatusOK, nil
	c.mu.Unlock()
	for range 2 {
		n.quiere(n.post("/avisos/hecho", url.Values{"csrf": {tok}, "id": {id}}), http.StatusSeeOther, "/avisos/#a-"+id)
	}
	if a := c.deLuis()[0]; !a.Hecho || !slices.Equal(c.hechos, []string{`luis {"ref":"t7"}`}) {
		t.Fatalf("%+v %q", a, c.hechos)
	}
	if strings.Contains(n.get("/avisos/").texto, `action="/avisos/hecho"`) {
		t.Error("hecho, y sigue el botón")
	}
	if r := n.post("/avisos/posponer", url.Values{"csrf": {tok}, "id": {id}, "cuando": {"1h"}}); r.StatusCode != http.StatusConflict {
		t.Errorf("posponer lo hecho: %d", r.StatusCode)
	}
}
