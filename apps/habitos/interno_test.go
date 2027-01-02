package habitos

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"homeserver/platform/apptest"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
)

// in es get, con la cuenta que tiene también la Agenda.
func (e *testApp) in(method, path, user string, form url.Values) (int, http.Header, string) {
	e.t.Helper()
	return apptest.Do(e.t, method, e.url+path, user, form, httpx.JuntasHeader, "agenda", "X-Forwarded-Prefix", "/habitos", "Accept", "text/html")
}

// Los hábitos de hoy que pide la Agenda. testdata/dia.json lo lee también su test: así los dos
// lados prueban lo mismo.
func TestInternalDay(t *testing.T) {
	e := newTestApp(t)
	ctx, today := t.Context(), fmtes.Day(testNow())
	call := func(user string, header ...string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]string{"usuario": user})
		req := httptest.NewRequest("POST", "/interno/dia", bytes.NewReader(b))
		req.RemoteAddr = "127.0.0.1:5000"
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		rec := httptest.NewRecorder()
		(&web{svc: e.svc}).internalDay(rec, req)
		return rec
	}
	if got := strings.TrimSpace(call("ana").Body.String()); got != `{"dia":"2026-11-12","hay":false,"habitos":[]}` {
		t.Errorf("sin ninguno: %s", got)
	}
	add := func(owner string, in habitInput) habit {
		h, err := e.svc.createHabit(ctx, owner, in)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	water := add("ana", habitInput{Name: "Beber agua", Emoji: "💧", Kind: kindAmount, Target: 8, Unit: "vasos", Remind: "10:00"})
	stretch := add("ana", habitInput{Name: "Estirar"})
	run := add("ana", habitInput{Name: "Correr", Emoji: "🏃", Freq: freq{Kind: freqWeekly, Times: 3}})
	add("ana", habitInput{Name: "Solo los lunes", Freq: freq{Kind: freqDays, Days: []int{1}}})
	old := add("ana", habitInput{Name: "Archivado"})
	e.svc.setArchived(ctx, "ana", old.ID, true)
	add("luis", habitInput{Name: "De luis"})
	e.svc.setAmount(ctx, "ana", water, today, 3, "web")
	e.svc.setAmount(ctx, "ana", stretch, today, 1, "web")
	e.svc.setAmount(ctx, "ana", run, ago(2), 1, "web")

	want, err := os.ReadFile("testdata/dia.json")
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	json.Indent(&got, bytes.TrimSpace(call("ana").Body.Bytes()), "", "  ")
	if strings.TrimSpace(got.String()) != strings.TrimSpace(strings.ReplaceAll(string(want), "\r\n", "\n")) {
		t.Errorf("no es testdata/dia.json:\n%s", got.String())
	}
	for what, c := range map[string]struct {
		rec  *httptest.ResponseRecorder
		code int
	}{
		"por la pasarela": {call("ana", "X-Forwarded-Prefix", "/habitos", "Accept", "text/html"), http.StatusForbidden},
		"sin persona":     {call(""), http.StatusBadRequest},
	} {
		if c.rec.Code != c.code || strings.Contains(c.rec.Body.String(), "agua") {
			t.Errorf("%s: %d %s", what, c.rec.Code, c.rec.Body)
		}
	}
}

// Lo que se hace desde la portada de la Agenda vuelve a ella, a su fila; quien no la tiene se
// queda aquí.
func TestBackToAgenda(t *testing.T) {
	e := newTestApp(t)
	today := fmtes.ISODay(fmtes.Day(testNow()))
	form := func(kv ...string) url.Values {
		v := url.Values{}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Add(kv[i], kv[i+1])
		}
		return v
	}
	if _, _, page := e.in("GET", "/habito/nuevo?desde=agenda", "ana", nil); !strings.Contains(page, `name="desde" value="agenda"`) ||
		!strings.Contains(page, `href="/agenda/">Cancelar`) || !strings.Contains(page, `href="/agenda/rutinas"`) {
		t.Error("el formulario no sabe que se viene de la Agenda")
	}
	if _, page := e.get("/habito/nuevo?desde=agenda", "luis"); strings.Contains(page, "/agenda/") || strings.Contains(page, `name="desde"`) {
		t.Error("manda a la Agenda a quien no la tiene")
	}
	if _, _, page := e.in("GET", "/habito/nuevo?desde=//example.com", "ana", nil); strings.Contains(page, "example.com") {
		t.Error("acepta una dirección")
	}
	_, _, page := e.in("POST", "/habito/nuevo", "ana", form("nombre", "", "tipo", "si_no", "frecuencia", "diaria", "desde", "agenda"))
	if !strings.Contains(page, "Ponle un nombre") || !strings.Contains(page, `name="desde" value="agenda"`) {
		t.Error("con un error, se pierde de dónde se venía")
	}

	for _, c := range []struct {
		what, user string
		juntas     bool
		path       string
		form       url.Values
		to, back   string
	}{
		{"crear uno de hoy", "ana", true, "/habito/nuevo", form("nombre", "Leer", "tipo", "si_no", "frecuencia", "diaria", "desde", "agenda"), "/?ok=creado#h1", "agenda"},
		{"crear uno que hoy no toca", "ana", true, "/habito/nuevo", form("nombre", "Nadar", "tipo", "si_no", "frecuencia", "dias", "dias", "1", "desde", "agenda"), "/habito/2?ok=creado", ""},
		{"crear sin venir de allí", "ana", true, "/habito/nuevo", form("nombre", "Andar", "tipo", "si_no", "frecuencia", "diaria"), "/habito/3?ok=creado", ""},
		{"marcar", "ana", true, "/marcar", form("habito", "1", "dia", today, "accion", "hecho", "desde", "agenda"), "/#h1", "agenda"},
		{"marcar lo de mañana", "ana", true, "/marcar", form("habito", "1", "dia", fmtes.ISODay(ago(-1)), "accion", "hecho", "desde", "agenda"), "/?dia=2026-11-13&mal=dia#h1", ""},
		{"marcar lo de ayer, en una página de ayer", "ana", true, "/marcar", form("habito", "1", "dia", fmtes.ISODay(ago(1)), "accion", "hecho", "desde", "agenda"), "/?dia=2026-11-11#h1", ""},
		{"marcar con una dirección", "ana", true, "/marcar", form("habito", "1", "dia", today, "accion", "hecho", "desde", "//example.com"), "/#h1", ""},
		{"marcar sin la Agenda", "ana", false, "/marcar", form("habito", "1", "dia", today, "accion", "hecho", "desde", "agenda"), "/#h1", ""},
	} {
		header := []string{}
		if c.juntas {
			header = []string{httpx.JuntasHeader, "agenda"}
		}
		code, h, body := apptest.Do(t, "POST", e.url+c.path, c.user, c.form, header...)
		if code != http.StatusSeeOther || h.Get("Location") != c.to || h.Get(httpx.VuelveHeader) != c.back {
			t.Errorf("%s: %d %q %q %.200s", c.what, code, h.Get("Location"), h.Get(httpx.VuelveHeader), body)
		}
	}
	if code, _, _ := e.in("POST", "/marcar", "luis", form("habito", "1", "dia", today, "accion", "deshacer", "desde", "agenda")); code != http.StatusNotFound {
		t.Errorf("luis marca lo de ana: %d", code)
	}
}

// Dentro de la Agenda, cada página lleva su barra y las secciones de Hábitos debajo; también la
// de un error.
func TestPagesInAgenda(t *testing.T) {
	e := newTestApp(t)
	e.post("/habito/nuevo", "ana", url.Values{"nombre": {"Leer"}, "tipo": {"si_no"}, "frecuencia": {"diaria"}})
	for path, title := range map[string]string{"/": "Hábitos", "/?dia=2026-11-09": "Lunes 9 de noviembre", "/habitos": "Hábitos", "/habito/1": "Leer",
		"/habito/nuevo": "Nuevo hábito", "/diario": "Diario", "/datos": "Datos", "/habito/99": ""} {
		code, _, page := e.in("GET", path, "ana", nil)
		if title == "" && code != http.StatusNotFound || title != "" && !strings.Contains(page, "<title>"+title+" · Agenda</title>") {
			t.Errorf("%s: %d, no se titula «%s · Agenda»", path, code, title)
		}
		for _, want := range []string{`<a class="brand" href="/agenda/"`, `href="/agenda/tareas"`, `<a href="/habitos/" aria-current="page"><svg`, `aria-label="Secciones de Hábitos"`, `href="/habitos/datos"`} {
			if !strings.Contains(page, want) {
				t.Errorf("%s: falta %s", path, want)
			}
		}
	}
}
