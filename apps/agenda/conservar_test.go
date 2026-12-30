package agenda

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-ical"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/net/html"
)

// Guardar desde la web o con Talia cambia lo que se ha tocado y nada más. Cada
// caso hace el camino entero: el móvil deja el evento por CalDAV, se abre el
// formulario, se manda como lo manda un navegador y se vuelve a leer por CalDAV.

// phoneAndWeb es la app entera con la identidad de ana.
type phoneAndWeb struct {
	t   *testing.T
	svc *service
	mux *http.ServeMux
}

func newPhoneAndWeb(t *testing.T, now string) *phoneAndWeb {
	svc := newTestService(t)
	svc.store.ensureUser(context.Background(), "ana")
	svc.now = func() time.Time { return at(now) }
	dav := newDAV(svc.store, svc.log)
	dav.now = svc.now
	return &phoneAndWeb{t: t, svc: svc, mux: webMux(t, svc, dav)}
}

func (p *phoneAndWeb) do(method, path, ctype, body string) string {
	p.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-Auth-User", "ana")
	r.Header.Set("X-Auth-Role", "usuario")
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, r)
	if rec.Code >= 400 {
		p.t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
	}
	if method == "POST" && rec.Code != http.StatusSeeOther {
		p.t.Fatalf("%s no ha guardado: %d", path, rec.Code)
	}
	return rec.Body.String()
}

func (p *phoneAndWeb) putEvent(lines ...string) int64 {
	p.t.Helper()
	p.do("PUT", "/dav/ana/calendarios/personal/m.ics", "text/calendar", ics(lines...))
	c, err := p.svc.store.collection(context.Background(), "ana", "cal", "personal")
	if err != nil {
		p.t.Fatal(err)
	}
	o, err := p.svc.store.objectByName(context.Background(), c.ID, "m.ics")
	if err != nil {
		p.t.Fatal(err)
	}
	return o.ID
}

func (p *phoneAndWeb) getEvent() string {
	p.t.Helper()
	return p.do("GET", "/dav/ana/calendarios/personal/m.ics", "", "")
}

// save abre la página, cambia unos campos del formulario que manda a action y
// lo envía como un navegador: los campos de una línea sin saltos y los
// textarea con \r\n.
func (p *phoneAndWeb) save(page, action string, changes map[string]string) {
	p.t.Helper()
	doc, err := html.Parse(strings.NewReader(p.do("GET", page, "", "")))
	if err != nil {
		p.t.Fatal(err)
	}
	attr := func(n *html.Node, k string) (string, bool) {
		for _, a := range n.Attr {
			if a.Key == k {
				return a.Val, true
			}
		}
		return "", false
	}
	inner := func(n *html.Node) string {
		if n.FirstChild == nil {
			return ""
		}
		return n.FirstChild.Data
	}
	form := url.Values{}
	found := false
	var walk func(n *html.Node, in bool, sel string)
	walk = func(n *html.Node, in bool, sel string) {
		if n.Type == html.ElementNode {
			if n.Data == "form" {
				a, _ := attr(n, "action")
				in = a == action
				found = found || in
			}
			name, _ := attr(n, "name")
			val, _ := attr(n, "value")
			switch {
			case !in:
			case n.Data == "input":
				typ, _ := attr(n, "type")
				if _, on := attr(n, "checked"); typ != "checkbox" || on {
					form.Set(name, strings.NewReplacer("\r", "", "\n", "").Replace(val))
				}
			case n.Data == "textarea":
				form.Set(name, strings.ReplaceAll(inner(n), "\n", "\r\n"))
			case n.Data == "select":
				sel = name
			case n.Data == "option":
				if _, on := attr(n, "selected"); on || !form.Has(sel) {
					form.Set(sel, val)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, in, sel)
		}
	}
	walk(doc, false, "")
	if !found {
		p.t.Fatalf("%s no tiene el formulario %s", page, action)
	}
	for k, v := range changes {
		if v == "-" {
			form.Del(k)
		} else {
			form.Set(k, v)
		}
	}
	p.do("POST", action, "application/x-www-form-urlencoded", form.Encode())
}

// tools es Talia llamando a las tools de ana: lo que contesta, y si es un error.
func tools(t *testing.T, svc *service) func(name string, args map[string]any) (string, bool) {
	sess := toolSession(t, svc, "ana")
	return func(name string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := sess.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		b, _ := json.Marshal(res)
		return string(b), res.IsError
	}
}

func (p *phoneAndWeb) saveEvent(id int64, changes map[string]string) {
	p.t.Helper()
	path := "/evento/" + itoa(int(id))
	p.save(path, path, changes)
}

// sortParams ordena los parámetros de una línea: go-vcard los escribe en un
// orden distinto cada vez.
func sortParams(l string) string {
	quoted, start := false, 0
	var parts []string
	for i, r := range l {
		switch {
		case r == '"':
			quoted = !quoted
		case !quoted && (r == ';' || r == ':'):
			parts = append(parts, l[start:i])
			start = i + 1
			if r == ':' {
				slices.Sort(parts[1:])
				return strings.Join(parts, ";") + l[i:]
			}
		}
	}
	return l
}

// diff son las líneas que sobran y que faltan en got, sin las que cambian en
// cada guardado.
func diff(want, got string) (missing, extra []string) {
	lines := func(s string) []string {
		return slices.DeleteFunc(strings.Split(strings.TrimSpace(s), "\r\n"), func(l string) bool {
			return strings.HasPrefix(l, "DTSTAMP") || strings.HasPrefix(l, "LAST-MODIFIED") || strings.HasPrefix(l, "SEQUENCE") || strings.HasPrefix(l, "REV")
		})
	}
	a, b := lines(want), lines(got)
	for _, l := range [][]string{a, b} {
		for i := range l {
			l[i] = sortParams(l[i])
		}
	}
	for _, l := range a {
		if i := slices.Index(b, l); i >= 0 {
			b = slices.Delete(b, i, i+1)
		} else {
			missing = append(missing, l)
		}
	}
	return missing, b
}

func (p *phoneAndWeb) wantDiff(before, after string, missing, extra []string) {
	p.t.Helper()
	m, e := diff(before, after)
	slices.Sort(m)
	slices.Sort(e)
	slices.Sort(missing)
	slices.Sort(extra)
	if strings.Join(m, "|") != strings.Join(missing, "|") || strings.Join(e, "|") != strings.Join(extra, "|") {
		p.t.Errorf("cambia lo que no debe\n falta: %q\nquería: %q\n sobra: %q\nquería: %q", m, missing, e, extra)
	}
}

// fires son las horas a las que avisa lo guardado entre dos momentos.
func (p *phoneAndWeb) fires(from, to string) []string {
	p.t.Helper()
	var out []string
	cal := mustCal(p.t, p.getEvent())
	for n := nextAlarm(cal, at(from)); !n.IsZero() && n.Before(at(to)); n = nextAlarm(cal, n) {
		out = append(out, n.In(madrid).Format("01-02 15:04"))
	}
	return out
}

// Un evento con de todo: asistentes, una regla a medida con días saltados y una
// vez cambiada, avisos de cada clase y propiedades que la app no conoce.
var fullEvent = []string{
	"BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SEQUENCE:3", "SUMMARY;LANGUAGE=es:Clase de piano",
	"DTSTART;TZID=America/New_York:20261102T090030", "DURATION:PT45M",
	"RRULE:FREQ=WEEKLY;BYDAY=MO", "EXDATE;TZID=America/New_York:20261109T090030", "RDATE;TZID=America/New_York:20261111T090030",
	"DESCRIPTION:Llevar partituras\\nAula 3", "LOCATION:Escuela\\, planta 2",
	"ORGANIZER;CN=Luis:mailto:luis@example.com", "ATTENDEE;CN=Ana;PARTSTAT=ACCEPTED:mailto:ana@example.com",
	"ATTENDEE;CN=\"Gil; Eva\";PARTSTAT=TENTATIVE:mailto:eva@example.com", "CATEGORIES:Música,Ocio", "CLASS:PRIVATE", "TRANSP:TRANSPARENT",
	"X-MOVIL-COLOR;X-TIPO=tema:azul", "URL:https://example.com/piano",
	"BEGIN:VALARM", "ACTION:AUDIO", "TRIGGER:-PT1H", "X-MOVIL-SONIDO:campana", "END:VALARM",
	"BEGIN:VALARM", "ACTION:DISPLAY", "DESCRIPTION:Clase de piano", "TRIGGER;RELATED=END:-PT5M", "END:VALARM",
	"BEGIN:VALARM", "ACTION:DISPLAY", "DESCRIPTION:Clase de piano", "TRIGGER;VALUE=DATE-TIME:20261030T080000Z", "END:VALARM",
	"BEGIN:VALARM", "ACTION:EMAIL", "SUMMARY:Mañana hay clase", "DESCRIPTION:x", "ATTENDEE:mailto:ana@example.com", "TRIGGER:-P1D", "END:VALARM",
	"END:VEVENT",
	"BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:Clase de piano (aula 5)",
	"RECURRENCE-ID;TZID=America/New_York:20261116T090030", "DTSTART;TZID=America/New_York:20261116T110000", "DURATION:PT45M", "END:VEVENT",
}

func TestWebSavePreservesEverything(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-10-20 08:00")
	id := p.putEvent(fullEvent...)
	before := p.getEvent()

	// Guardar sin tocar nada no cambia ni una letra.
	p.saveEvent(id, nil)
	if after := p.getEvent(); after != before {
		m, e := diff(before, after)
		t.Fatalf("guardar sin cambios cambia el evento: falta %q, sobra %q", m, e)
	}
	// Solo el título (y el aviso que lo llevaba copiado).
	p.saveEvent(id, map[string]string{"titulo": "Piano"})
	after := p.getEvent()
	p.wantDiff(before, after,
		[]string{"SUMMARY;LANGUAGE=es:Clase de piano", "DESCRIPTION:Clase de piano", "DESCRIPTION:Clase de piano"},
		[]string{"SUMMARY:Piano", "DESCRIPTION:Piano", "DESCRIPTION:Piano"})
	// Las notas de varias líneas, tal como las manda el navegador.
	before = after
	p.saveEvent(id, map[string]string{"notas": "Partituras\r\nAula 4", "lugar": ""})
	after = p.getEvent()
	p.wantDiff(before, after, []string{"DESCRIPTION:Llevar partituras\\nAula 3", "LOCATION:Escuela\\, planta 2"},
		[]string{"DESCRIPTION:Partituras\\nAula 4"})
	// El formulario enseña el primer aviso (1 hora): se cambia ese, con su sonido.
	before = after
	p.saveEvent(id, map[string]string{"aviso": "30"})
	after = p.getEvent()
	p.wantDiff(before, after, []string{"TRIGGER:-PT1H"}, []string{"TRIGGER:-PT1800S"})
	// Y «Sin aviso» quita ese; los otros tres siguen.
	p.saveEvent(id, map[string]string{"aviso": "30"})
	p.wantDiff(after, p.getEvent(), nil, nil)
	before = after
	p.saveEvent(id, map[string]string{"aviso": "1440"}) // ya tiene uno de un día: no se repite
	p.wantDiff(before, p.getEvent(), []string{"BEGIN:VALARM", "ACTION:AUDIO", "TRIGGER:-PT1800S", "X-MOVIL-SONIDO:campana", "END:VALARM"}, nil)
	// Lo que no se puede cambiar desde aquí se avisa en la página.
	page := p.do("GET", "/evento/"+itoa(int(id)), "", "")
	for _, want := range []string{"5 minutos antes del final", "el 30/10/2026 a las 09:00", "Quitar todos los avisos"} {
		if !strings.Contains(page, want) {
			t.Errorf("el formulario no dice %q", want)
		}
	}
	p.saveEvent(id, map[string]string{"aviso": "ninguno"})
	if s := p.getEvent(); strings.Contains(s, "VALARM") || !strings.Contains(s, "ATTENDEE;CN=\"Gil; Eva\"") {
		t.Errorf("«Quitar todos los avisos»:\n%s", s)
	}
}

// Un vencimiento de Papeles solo se cambia en Papeles. En el calendario del móvil se le puede
// poner algo de uno (un aviso, un lugar), y se conserva cuando Papeles lo rehace.
func TestDeadlineIsPapeles(t *testing.T) {
	p := newPhoneAndWeb(t, "2027-01-01 12:00")
	ctx := context.Background()
	list := []deadline{{ID: 7, Title: "Caduca: DNI", Date: "2027-03-28", Alarms: []int{60, 7}}} // un día de 23 horas
	if _, _, err := p.svc.syncDeadlines(ctx, "ana", list); err != nil {
		t.Fatal(err)
	}
	l, _ := p.svc.agenda(ctx, "ana", at("2027-03-28 00:00"), at("2027-03-29 00:00"))
	id, page := l[0].ID, "/evento/"+itoa(int(l[0].ID))
	const file = "/dav/ana/calendarios/vencimientos/papeles-7.ics"
	send := func(method, path, ctype, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-Auth-User", "ana")
		r.Header.Set("X-Auth-Role", "usuario")
		r.Header.Set("Content-Type", ctype)
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, r)
		return rec
	}
	stored := func() string { t.Helper(); return p.do("GET", file, "", "") }
	first := stored()

	// En la web se ve, y lleva a Papeles. Ni con el formulario de antes se cambia o se borra.
	if got := p.do("GET", page, "", ""); !strings.Contains(got, `href="/papeles/doc/7"`) || !strings.Contains(got, "28 de marzo de 2027") ||
		!strings.Contains(got, "el 21/03/2027 a las 09:00") || strings.Contains(got, `action="`+page) || strings.Contains(got, `name="titulo"`) {
		t.Errorf("la ficha:\n%s", got)
	}
	for path, form := range map[string]string{page: "titulo=Otro&fecha=2028-03-28&fecha_fin=2028-03-28&todo_el_dia=1", page + "/borrar": "confirmar=1"} {
		if rec := send("POST", path, "application/x-www-form-urlencoded", form); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Se cambia en Papeles.") {
			t.Errorf("%s: %d\n%s", path, rec.Code, rec.Body)
		}
	}
	// Talia, tampoco.
	call := tools(t, p.svc)
	for name, args := range map[string]map[string]any{"agenda_modificar": {"id": id, "inicio": "2028-03-28"}, "agenda_borrar": {"id": id}, "tareas_completar": {"id": id}} {
		if text, isErr := call(name, args); !isErr || !strings.Contains(text, "Se cambia en Papeles.") {
			t.Errorf("%s: %s", name, text)
		}
	}
	if text, isErr := call("agenda_ver", map[string]any{"desde": "2027-03-28"}); isErr || !strings.Contains(text, `"origen":"papeles"`) {
		t.Errorf("no dice de dónde es: %s", text)
	}
	// Ni el móvil: un 412, que le hace volver a leerlo.
	for what, body := range map[string]string{
		"el título": strings.Replace(first, "SUMMARY:Caduca: DNI", "SUMMARY:Otro", 1),
		"la fecha":  strings.NewReplacer("DATE:20270328", "DATE:20280328", "DATE:20270329", "DATE:20280329").Replace(first),
		"el fin":    strings.Replace(first, "DATE:20270329", "DATE:20270330", 1),
		"las notas": strings.Replace(first, "DESCRIPTION:Vencimiento de Papeles.", "DESCRIPTION:Mío.", 1),
		"repetirlo": strings.Replace(first, "END:VEVENT", "RRULE:FREQ=YEARLY\r\nEND:VEVENT", 1),
	} {
		if body == first {
			t.Fatalf("%s: igual", what)
		}
		if rec := send("PUT", file, "text/calendar", body); rec.Code != http.StatusPreconditionFailed {
			t.Errorf("%s: %d %s", what, rec.Code, rec.Body)
		}
	}
	if rec := send("DELETE", file, "", ""); rec.Code != http.StatusPreconditionFailed {
		t.Errorf("borrarlo: %d", rec.Code)
	}
	if stored() != first {
		t.Error("ha cambiado")
	}

	// Lo suyo, sí. Como lo manda otro calendario: con DURATION en vez de DTEND.
	mine := strings.Replace(first, "END:VEVENT", "LOCATION:Comisaría\r\nBEGIN:VALARM\r\nACTION:DISPLAY\r\nDESCRIPTION:x\r\nTRIGGER:-P1D\r\nEND:VALARM\r\nEND:VEVENT", 1)
	mine = strings.Replace(mine, "DTEND;VALUE=DATE:20270329", "DURATION:P1D", 1)
	if rec := send("PUT", file, "text/calendar", mine); rec.Code >= 300 {
		t.Fatalf("un aviso más: %d %s", rec.Code, rec.Body)
	}
	if got := p.do("GET", page, "", ""); !strings.Contains(got, "1 día antes") || !strings.Contains(got, "Comisaría") {
		t.Errorf("no se ve lo suyo:\n%s", got)
	}
	// Suena a su hora por el camino de siempre.
	p.svc.now = func() time.Time { return at("2027-01-27 09:00") }
	p.svc.fireAlarms(ctx)
	if got, _ := p.svc.store.takeNotices(ctx, "ana", p.svc.now()); len(got) != 1 || !strings.Contains(got[0].Text, "Caduca: DNI") {
		t.Fatalf("no avisa: %+v", got)
	}
	// Si Papeles lo rehace (renovado), se conserva lo que puso la persona.
	list[0].Date = "2037-03-15"
	if n, _, err := p.svc.syncDeadlines(ctx, "ana", list); err != nil || n != 1 {
		t.Fatalf("renovado: %d %v", n, err)
	}
	e, _ := p.svc.entry(ctx, "ana", id)
	if e.Location != "Comisaría" || len(e.Alarms) != 1 || e.Alarms[0] != 1440 || strings.Join(e.Others, "; ") != "el 08/03/2037 a las 09:00; el 14/01/2037 a las 09:00" {
		t.Fatalf("renovado: %+v", e)
	}
	// Y lo que quita Papeles se quita.
	if _, n, err := p.svc.syncDeadlines(ctx, "ana", nil); err != nil || n != 1 {
		t.Fatalf("quitado: %d %v", n, err)
	}
	if rec := send("DELETE", file, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("borrar lo que no está: %d", rec.Code)
	}
}

// Un vencimiento cambiado desde el móvil cuando aún se dejaba ya no se puede corregir en la agenda:
// lo rehace la siguiente lista de Papeles, aunque allí no haya cambiado nada.
func TestDeadlineRepaired(t *testing.T) {
	p := newPhoneAndWeb(t, "2027-01-01 12:00")
	ctx := context.Background()
	list := []deadline{{ID: 7, Title: `Caduca: DNI, el de "Ana"; \ 1`, Date: "2027-03-28", Alarms: []int{60, 7}}}
	sync := func() int {
		t.Helper()
		n, removed, err := p.svc.syncDeadlines(ctx, "ana", list)
		if err != nil || removed != 0 {
			t.Fatal(n, removed, err)
		}
		return n
	}
	sync()
	c, err := p.svc.store.collection(ctx, "ana", "cal", deadlinesSlug)
	if err != nil {
		t.Fatal(err)
	}
	stored := func() object {
		t.Helper()
		o, err := p.svc.store.objectByName(ctx, c.ID, "papeles-7.ics")
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	put := func(data string) {
		t.Helper()
		if _, err := p.svc.store.putObject(ctx, c.ID, "papeles-7.ics", mustCal(t, data), "", false, p.svc.now()); err != nil {
			t.Fatal(err)
		}
	}
	first := stored()
	own := "LOCATION:Comisaría\r\nCOLOR:red\r\nBEGIN:VALARM\r\nACTION:DISPLAY\r\nDESCRIPTION:x\r\nTRIGGER:-P1D\r\nEND:VALARM\r\nEND:VEVENT"
	mine := strings.Replace(first.Data, "END:VEVENT", own, 1)
	put(mine)
	if n := sync(); n != 0 || stored().Data != mustEncode(t, mine) {
		t.Fatalf("rehace uno que solo tiene cosas de la persona: %d\n%s", n, stored().Data)
	}
	want, _ := p.svc.entry(ctx, "ana", first.ID)
	for what, r := range map[string]*strings.Replacer{
		"el título":  strings.NewReplacer("SUMMARY:Caduca: DNI", "SUMMARY:Otro"),
		"la fecha":   strings.NewReplacer("DATE:20270328", "DATE:20280328", "DATE:20270329", "DATE:20280329"),
		"el fin":     strings.NewReplacer("DATE:20270329", "DATE:20270330"),
		"con hora":   strings.NewReplacer(";VALUE=DATE:20270328", ":20270328T100000Z", ";VALUE=DATE:20270329", ":20270328T110000Z"),
		"las notas":  strings.NewReplacer("DESCRIPTION:Vencimiento de Papeles.", "DESCRIPTION:Mío."),
		"se repite":  strings.NewReplacer("LOCATION:", "RRULE:FREQ=YEARLY\r\nLOCATION:"),
		"sin título": strings.NewReplacer("SUMMARY:", "X-OTRO:"),
	} {
		bad := r.Replace(mine)
		if bad == mine {
			t.Fatalf("%s: igual", what)
		}
		put(bad)
		if n := sync(); n != 1 {
			t.Errorf("%s: no lo corrige (%d)", what, n)
			continue
		}
		got, _ := p.svc.entry(ctx, "ana", first.ID)
		if got.Rev <= want.Rev { // quien lo tuviera a la vista se entera
			t.Errorf("%s: revisión %d", what, got.Rev)
		}
		got.Rev = want.Rev
		if !reflect.DeepEqual(got, want) || !strings.Contains(stored().Data, "COLOR:red") {
			t.Errorf("%s:\n%+v\nse esperaba\n%+v\n%s", what, got, want, stored().Data)
		}
		if n := sync(); n != 0 {
			t.Errorf("%s: lo rehace otra vez", what)
		}
	}

	// Si el móvil lo cambia mientras tanto, no se pisa: Papeles lo vuelve a intentar.
	put(strings.Replace(mine, "DATE:20270329", "DATE:20270330", 1))
	theirs := strings.Replace(mine, "Comisaría", "Otra", 1)
	d := list[0]
	if err := d.check(); err != nil {
		t.Fatal(err)
	}
	_, _, err = p.svc.syncExternal(ctx, c.ID, deadlinesPrefix, deadlinesMark, map[string]extEvent{"papeles-7.ics": {mark: d.mark(), same: sameDeadline,
		build: func(now time.Time) (*ical.Calendar, error) { put(theirs); return deadlineEvent(d, now) }}})
	if !errors.Is(err, errConflict) || !strings.Contains(stored().Data, "LOCATION:Otra") {
		t.Errorf("pisa lo del móvil: %v\n%s", err, stored().Data)
	}
}

// mustEncode es data tal como la guarda la agenda.
func mustEncode(t *testing.T, data string) string {
	t.Helper()
	s, err := encodeCal(mustCal(t, data))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// El fin del último día de 9999 cae en el año 10000, que en iCalendar no cabe: la consulta por
// fechas del móvil fallaba entera.
func TestYearsOutOfRange(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-11-01 12:00")
	ctx := context.Background()
	p.putEvent("BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:Dentista", "DTSTART:20261105T090000Z", "DTEND:20261105T100000Z", "END:VEVENT")
	for name, lines := range map[string][]string{ // lo que ya hubiera guardado
		"a.ics": {"BEGIN:VEVENT", "UID:a", "DTSTAMP:20261101T000000Z", "SUMMARY:Lejano", "DTSTART;VALUE=DATE:99991231", "DTEND;VALUE=DATE:100000101", "END:VEVENT"},
		"t.ics": {"BEGIN:VTODO", "UID:t", "DTSTAMP:20261101T000000Z", "SUMMARY:Tarea", "DTSTART;VALUE=DATE:100000101", "RRULE:FREQ=YEARLY", "END:VTODO"},
	} {
		p.do("PUT", "/dav/ana/calendarios/personal/"+name, "text/calendar", ics(lines...))
	}
	for comp, want := range map[string]string{"VEVENT": "Dentista", "VTODO": ""} {
		body := p.do("REPORT", "/dav/ana/calendarios/personal/", "application/xml", `<?xml version="1.0"?><c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
			<d:prop><d:getetag/><c:calendar-data/></d:prop><c:filter><c:comp-filter name="VCALENDAR"><c:comp-filter name="`+comp+`">
			<c:time-range start="20261101T000000Z" end="20261201T000000Z"/></c:comp-filter></c:comp-filter></c:filter></c:calendar-query>`)
		if !strings.Contains(body, "multistatus") || !strings.Contains(body, want) || strings.Contains(body, "Lejano") {
			t.Errorf("%s: %s", comp, body)
		}
	}

	call := tools(t, p.svc)
	if text, isErr := call("agenda_buscar", map[string]any{"texto": "Lejano"}); isErr || !strings.Contains(text, "9999-12-31") {
		t.Errorf("no se puede buscar: %s", text)
	}
	const bad = "El año tiene que estar entre 1970 y 2100."
	for i, x := range []struct {
		tool string
		args map[string]any
	}{
		{"agenda_crear_evento", map[string]any{"titulo": "x", "inicio": "9999-12-31"}},
		{"agenda_crear_evento", map[string]any{"titulo": "x", "inicio": "2026-11-05", "fin": "9999-12-31"}},
		{"agenda_crear_evento", map[string]any{"titulo": "x", "inicio": "0001-01-01 10:00"}},
		{"tareas_crear", map[string]any{"titulo": "x", "vence": "9999-12-31"}},
		{"rutinas_crear", map[string]any{"titulo": "x", "dias": []string{"lunes"}, "inicio": "10:00", "fin": "11:00", "desde": "9999-12-01"}},
		{"rutinas_crear", map[string]any{"titulo": "x", "dias": []string{"lunes"}, "inicio": "10:00", "fin": "11:00", "hasta": "9999-12-31"}},
	} {
		if text, isErr := call(x.tool, x.args); !isErr || !strings.Contains(text, bad) {
			t.Errorf("%d %s: %s", i, x.tool, text)
		}
	}
	form := func(path, body string) (int, string) {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("X-Auth-User", "ana")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, r)
		return rec.Code, rec.Body.String()
	}
	for _, body := range []string{"titulo=x&todo_el_dia=1&fecha=9999-12-31&fecha_fin=9999-12-31", "titulo=x&todo_el_dia=1&fecha=2026-11-05&fecha_fin=2101-01-01",
		"tipo=tarea&titulo=x&fecha=1969-12-31"} {
		if code, page := form("/evento", body); code != http.StatusOK || !strings.Contains(page, bad) || !strings.Contains(page, `aria-invalid="true"`) {
			t.Errorf("%s: %d", body, code)
		}
	}
	// El último día que vale, y arreglar el que ya estaba.
	if code, _ := form("/evento", "titulo=Ultimo&todo_el_dia=1&fecha=2100-12-31&fecha_fin=2100-12-31"); code != http.StatusSeeOther {
		t.Errorf("31-12-2100: %d", code)
	}
	l, err := p.svc.searchEntries(ctx, "ana", "Lejano")
	if err != nil || len(l) != 1 {
		t.Fatal(l, err)
	}
	p.saveEvent(l[0].ID, map[string]string{"titulo": "Lejano de verdad"})
	p.saveEvent(l[0].ID, map[string]string{"fecha": "2027-01-01", "fecha_fin": "2027-01-01"})
	if e, _ := p.svc.entry(ctx, "ana", l[0].ID); e.Title != "Lejano de verdad" || e.When != "vie 1 ene, todo el día" {
		t.Errorf("no se arregla: %+v", e)
	}
}

// Al cambiar la hora: los avisos relativos no se tocan, los fijos se mueven lo
// mismo, y las excepciones de la serie siguen siendo de las mismas veces.
func TestMovingKeepsAlarmsAndExceptions(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-10-20 08:00")
	id := p.putEvent(
		"BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:Reunión",
		"DTSTART;TZID=Europe/Madrid:20261102T090000", "DTEND;TZID=Europe/Madrid:20261102T100000",
		"RRULE:FREQ=WEEKLY;UNTIL=20261130T080000Z", "EXDATE;TZID=Europe/Madrid:20261109T090000",
		"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER:-PT15M", "END:VALARM",
		"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER;VALUE=DATE-TIME:20261031T170000Z", "END:VALARM", "END:VEVENT",
		"BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:Reunión (movida)", "RECURRENCE-ID;TZID=Europe/Madrid:20261116T090000",
		"DTSTART;TZID=Europe/Madrid:20261117T120000", "DTEND;TZID=Europe/Madrid:20261117T130000", "END:VEVENT",
		"BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:Reunión (con café)", "RECURRENCE-ID;TZID=Europe/Madrid:20261123T090000",
		"DTSTART;TZID=Europe/Madrid:20261123T090000", "DTEND;TZID=Europe/Madrid:20261123T100000", "END:VEVENT")
	occ := func() string {
		var out []string
		for _, o := range occurrences(mustCal(t, p.getEvent()), at("2026-10-01 00:00"), at("2027-02-01 00:00")) {
			out = append(out, o.Start.In(madrid).Format("02 15:04")+o.End.In(madrid).Format("-15:04 ")+text(o.Comp, "SUMMARY"))
		}
		return strings.Join(out, "|")
	}
	check := func(what, want string, alarms ...string) {
		t.Helper()
		if got := occ(); got != want {
			t.Errorf("%s:\n   %s\nno %s", what, got, want)
		}
		if got := p.fires("2026-10-20 08:00", "2027-01-01 00:00"); !slices.Equal(got, alarms) {
			t.Errorf("%s: avisa %q, no %q", what, got, alarms)
		}
	}
	check("al llegar del móvil", "02 09:00-10:00 Reunión|17 12:00-13:00 Reunión (movida)|23 09:00-10:00 Reunión (con café)|30 09:00-10:00 Reunión",
		"10-31 18:00", "11-02 08:45", "11-17 11:45", "11-23 08:45", "11-30 08:45")

	p.saveEvent(id, map[string]string{"hora": "10:30", "hora_fin": "11:30"})
	check("a las 10:30", "02 10:30-11:30 Reunión|17 12:00-13:00 Reunión (movida)|23 10:30-11:30 Reunión (con café)|30 10:30-11:30 Reunión",
		"10-31 19:30", "11-02 10:15", "11-17 11:45", "11-23 10:15", "11-30 10:15")

	// Del lunes al martes: las excepciones van con la serie.
	p.saveEvent(id, map[string]string{"fecha": "2026-11-03", "fecha_fin": "2026-11-03"})
	check("los martes", "03 10:30-11:30 Reunión|17 12:00-13:00 Reunión (movida)|24 10:30-11:30 Reunión (con café)|01 10:30-11:30 Reunión",
		"11-01 19:30", "11-03 10:15", "11-17 11:45", "11-24 10:15", "12-01 10:15")

	// Empezar la semana siguiente no mueve los días de las excepciones; el día
	// elegido para empezar deja de estar saltado.
	p.saveEvent(id, map[string]string{"fecha": "2026-11-10", "fecha_fin": "2026-11-10"})
	check("empieza más tarde", "10 10:30-11:30 Reunión|17 12:00-13:00 Reunión (movida)|24 10:30-11:30 Reunión (con café)|01 10:30-11:30 Reunión",
		"11-08 19:30", "11-10 10:15", "11-17 11:45", "11-24 10:15", "12-01 10:15")

	if _, err := p.svc.skip(context.Background(), "ana", id, at("2026-11-10 00:00")); err != nil {
		t.Fatal(err)
	}

	// Solo el final: nada más se mueve.
	before := p.getEvent()
	p.saveEvent(id, map[string]string{"hora_fin": "12:00"})
	p.wantDiff(before, p.getEvent(), []string{"DTEND;TZID=Europe/Madrid:20261110T113000"}, []string{"DTEND;TZID=Europe/Madrid:20261110T120000"})

	// A día completo: las excepciones pasan a ser días.
	p.saveEvent(id, map[string]string{"todo_el_dia": "1"})
	s := p.getEvent()
	for _, want := range []string{"DTSTART;VALUE=DATE:20261110", "DTEND;VALUE=DATE:20261111", "EXDATE;VALUE=DATE:20261110", "RECURRENCE-ID;VALUE=DATE:20261117", "RECURRENCE-ID;VALUE=DATE:20261124", "UNTIL=20261201"} {
		if !strings.Contains(s, want) {
			t.Errorf("a día completo falta %q:\n%s", want, s)
		}
	}
}

// Retrasar dos semanas el comienzo de una serie no salta días que no lo estaban.
func TestLaterStartDoesNotSkipOtherDays(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-10-20 08:00")
	days := func(rule, exdate, date string) string {
		t.Helper()
		id := p.putEvent("BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:A", "DTSTART;TZID=Europe/Madrid:20261102T090000",
			"RRULE:"+rule, "EXDATE;TZID=Europe/Madrid:"+exdate, "END:VEVENT")
		p.saveEvent(id, map[string]string{"fecha": date, "fecha_fin": date})
		var out []string
		for _, o := range occurrences(mustCal(t, p.getEvent()), at("2026-11-01 00:00"), at("2027-12-01 00:00")) {
			out = append(out, o.Start.Format("01-02"))
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct{ rule, ex, date, want string }{
		{"FREQ=WEEKLY;COUNT=3", "20261109T090000", "2026-11-16", "11-16 11-23 11-30"},
		{"FREQ=WEEKLY;COUNT=4", "20261123T090000", "2026-11-10", "11-10 11-17 12-01"}, // lunes → martes, una semana después
		{"FREQ=MONTHLY;COUNT=3", "20261202T090000", "2026-11-20", "11-20 01-20"},
		{"FREQ=WEEKLY;BYDAY=MO,WE;COUNT=4", "20261109T090000", "2026-11-04", "11-04 11-11 11-16"},
	} {
		if got := days(c.rule, c.ex, c.date); got != c.want {
			t.Errorf("%s sin %s, desde %s: %s, no %s", c.rule, c.ex, c.date, got, c.want)
		}
	}
}

// Un evento creado de viaje, o en UTC, no cambia de zona por retocarlo; y al
// cambiar la hora se queda en la suya.
func TestMovingKeepsTimezone(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-10-20 08:00")
	id := p.putEvent(fullEvent...)
	before := p.getEvent()
	p.saveEvent(id, map[string]string{"hora": "16:00", "hora_fin": "16:45"}) // las 10:00 en Nueva York
	p.wantDiff(before, p.getEvent(), []string{
		"DTSTART;TZID=America/New_York:20261102T090030", "EXDATE;TZID=America/New_York:20261109T090030", "RDATE;TZID=America/New_York:20261111T090030",
		"RECURRENCE-ID;TZID=America/New_York:20261116T090030", "TRIGGER;VALUE=DATE-TIME:20261030T080000Z",
	}, []string{
		"DTSTART;TZID=America/New_York:20261102T100000", "EXDATE;TZID=America/New_York:20261109T100000", "RDATE;TZID=America/New_York:20261111T100000",
		"RECURRENCE-ID;TZID=America/New_York:20261116T100000", "TRIGGER;VALUE=DATE-TIME:20261030T085930Z",
	})
	// Uno en UTC al que se le cambia la hora pasa a la de Madrid, con su definición.
	p = newPhoneAndWeb(t, "2026-10-20 08:00")
	id = p.putEvent("BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:A", "DTSTART:20261102T090000Z", "END:VEVENT")
	p.saveEvent(id, map[string]string{"titulo": "B"})
	if s := p.getEvent(); !strings.Contains(s, "DTSTART:20261102T090000Z") || strings.Contains(s, "DTEND") {
		t.Errorf("retocar el título cambia la hora:\n%s", s)
	}
	p.saveEvent(id, map[string]string{"hora": "11:00", "hora_fin": "12:00"})
	if s := p.getEvent(); !strings.Contains(s, "DTSTART;TZID=Europe/Madrid:20261102T110000") || !strings.Contains(s, "BEGIN:VTIMEZONE") {
		t.Errorf("cambiar la hora:\n%s", s)
	}
}

func TestTasksKeepWhatTheFormDoesNotShow(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-10-20 08:00")
	id := p.putEvent("BEGIN:VTIMEZONE", "TZID:Europe/Madrid", "BEGIN:STANDARD", "DTSTART:19701025T030000", "TZOFFSETFROM:+0200", "TZOFFSETTO:+0100", "END:STANDARD", "END:VTIMEZONE",
		"BEGIN:VTODO", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:Pagar", "STATUS:NEEDS-ACTION", "PRIORITY:1", "PERCENT-COMPLETE:40",
		"DTSTART;TZID=Europe/Madrid:20261101T090000", "DUE;TZID=Europe/Madrid:20261105T180000", "RELATED-TO:otra", "X-APPLE-SORT-ORDER:7",
		"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER;RELATED=END:PT0S", "X-WR-ALARMUID:abc", "END:VALARM",
		"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER;RELATED=END:-PT2H", "END:VALARM",
		"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER;VALUE=DATE-TIME:20261104T080000Z", "END:VALARM", "END:VTODO")
	before := p.getEvent()
	p.saveEvent(id, map[string]string{"titulo": "Pagar el seguro"})
	after := p.getEvent()
	p.wantDiff(before, after, []string{"SUMMARY:Pagar"}, []string{"SUMMARY:Pagar el seguro"})
	p.saveEvent(id, map[string]string{"fecha": "2026-11-07"})
	p.wantDiff(after, p.getEvent(), []string{"DUE;TZID=Europe/Madrid:20261105T180000", "TRIGGER;VALUE=DATE-TIME:20261104T080000Z"},
		[]string{"DUE;TZID=Europe/Madrid:20261107T180000", "TRIGGER;VALUE=DATE-TIME:20261106T080000Z"})
	if got := p.fires("2026-10-20 08:00", "2027-01-01 00:00"); strings.Join(got, "|") != "11-06 09:00|11-07 16:00|11-07 18:00" {
		t.Errorf("avisa %q", got)
	}
	// Antes de su comienzo: el comienzo la acompaña, o el móvil la rechazaría.
	p.saveEvent(id, map[string]string{"fecha": "2026-10-30"})
	if s := p.getEvent(); !strings.Contains(s, "DTSTART;TZID=Europe/Madrid:20261024T090000") {
		t.Errorf("comienzo tras el vencimiento:\n%s", s)
	}
	// Hecha y reabierta, conserva los avisos.
	before = p.getEvent()
	p.do("POST", "/tareas/"+itoa(int(id))+"/hecha", "application/x-www-form-urlencoded", "hecha=1")
	if got := p.fires("2026-10-20 08:00", "2027-01-01 00:00"); len(got) != 0 {
		t.Errorf("avisa de una tarea hecha: %q", got)
	}
	p.do("POST", "/tareas/"+itoa(int(id))+"/hecha", "application/x-www-form-urlencoded", "hecha=0")
	p.wantDiff(before, p.getEvent(), []string{"PERCENT-COMPLETE:40"}, nil)
}

func TestMCPChangesOnlyWhatItSays(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-10-20 08:00")
	ctx := context.Background()
	id := p.putEvent(fullEvent...)
	sess := toolSession(t, p.svc, "ana")
	call := func(name string, args map[string]any) string {
		t.Helper()
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %+v", name, err, res)
		}
		b, _ := json.Marshal(res.StructuredContent)
		return string(b)
	}
	before := p.getEvent()
	call("agenda_modificar", map[string]any{"id": id, "lugar": "Casa"})
	after := p.getEvent()
	p.wantDiff(before, after, []string{"LOCATION:Escuela\\, planta 2"}, []string{"LOCATION:Casa"})
	// aviso_min cambia los de «N minutos antes» y enseña los que no toca.
	out := call("agenda_modificar", map[string]any{"id": id, "aviso_min": 0})
	if !strings.Contains(out, "otros_avisos") || strings.Contains(out, "avisos_min") {
		t.Errorf("aviso_min 0: %s", out)
	}
	if s := p.getEvent(); strings.Count(s, "BEGIN:VALARM") != 2 || !strings.Contains(s, "20261030T080000Z") {
		t.Errorf("aviso_min 0 se lleva los demás avisos:\n%s", s)
	}
	// Mover sin decir el fin conserva la duración, también si son días.
	p.putEvent("BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:Viaje", "DTSTART;VALUE=DATE:20270327", "DTEND;VALUE=DATE:20270329", "END:VEVENT")
	call("agenda_modificar", map[string]any{"id": id, "inicio": "2027-05-01"})
	if s := p.getEvent(); !strings.Contains(s, "DTEND;VALUE=DATE:20270503") {
		t.Errorf("mover un viaje de dos días con el cambio de hora:\n%s", s)
	}
}

func TestSkipAndRoutinesKeepAlarms(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-10-20 08:00")
	ctx := context.Background()
	id := p.putEvent(fullEvent...)
	before := p.getEvent()
	if _, err := p.svc.skip(ctx, "ana", id, at("2026-11-23 00:00")); err != nil {
		t.Fatal(err)
	}
	after := p.getEvent()
	p.wantDiff(before, after, nil, []string{"EXDATE;TZID=America/New_York:20261123T090030"})
	// Saltar una vez que estaba cambiada de hora: se quita la vez y su cambio.
	if _, err := p.svc.skip(ctx, "ana", id, at("2026-11-16 00:00")); err != nil {
		t.Fatal(err)
	}
	if l, _ := p.svc.agenda(ctx, "ana", at("2026-11-16 00:00"), at("2026-11-17 00:00")); len(l) != 0 {
		t.Errorf("la vez saltada sigue: %+v", l)
	}

	// Una rutina de Entreno con aviso y lugar puestos a mano: al cambiar la
	// hora en Entreno se conservan.
	gym := gymRoutine{ID: 5, Name: "Pierna", Days: []int{1}, Start: "18:00", Minutes: 60}
	if _, _, err := p.svc.syncGym(ctx, "ana", []gymRoutine{gym}); err != nil {
		t.Fatal(err)
	}
	l, _ := p.svc.routines(ctx, "ana")
	p.saveEvent(l[0].ID, map[string]string{"aviso": "30", "lugar": "Polideportivo"})
	gym.Start = "19:00"
	if n, _, err := p.svc.syncGym(ctx, "ana", []gymRoutine{gym}); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	l, _ = p.svc.routines(ctx, "ana")
	if e := l[0]; e.Start.Format("15:04") != "19:00" || e.Location != "Polideportivo" || len(e.Alarms) != 1 || e.Alarms[0] != 30 {
		t.Errorf("rutina cambiada en Entreno: %+v", e)
	}
}

func TestContactKeepsWhatTheFormDoesNotShow(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-10-20 08:00")
	ctx := context.Background()
	const file = "/dav/ana/contactos/contactos/c.vcf"
	card := strings.Join([]string{"BEGIN:VCARD", "VERSION:3.0", "UID:c", "FN:Dra. María del Mar Gil", "N:Gil;María;del Mar;Dra.;",
		"ORG:Clínica Sol;Urgencias", "TITLE:Médica", "NOTE:Primera", "NOTE:Segunda", "BDAY;VALUE=date:19900517",
		"item1.TEL;TYPE=cell:+34 600 111 222", "item1.X-ABLABEL:Guardias", "TEL;TYPE=work:tel:+34911234567", "EMAIL;TYPE=home:mar@example.com",
		"ADR;TYPE=home:;;Calle Mayor 3;Madrid;;28013;", "ADR;TYPE=work;LABEL=\"Gran Vía 1; planta 2: B\":;;Gran Vía 1;Madrid;;28013;",
		"PHOTO;ENCODING=b;TYPE=JPEG:AAAA", "X-MOVIL:1", "END:VCARD"}, "\r\n") + "\r\n"
	books, _ := p.svc.store.collections(ctx, "ana", "card")
	path := strings.Replace(file, "/contactos/contactos/", "/contactos/"+books[0].Slug+"/", 1)
	p.do("PUT", path, "text/vcard", card)
	get := func() string { return p.do("GET", path, "", "") }
	before := get()
	if !strings.Contains(before, `LABEL="Gran Vía 1; planta 2: B"`) {
		t.Fatalf("la dirección con etiqueta no llega entera:\n%s", before)
	}
	c, err := p.svc.store.cardByName(ctx, books[0].ID, "c.vcf")
	if err != nil {
		t.Fatal(err)
	}
	page := "/contactos/" + itoa(int(c.ID))

	p.save(page, page, nil)
	p.wantDiff(before, get(), nil, nil)
	p.save(page, page, map[string]string{"cargo": "Directora", "notas": "Uno\r\nDos"})
	after := get()
	p.wantDiff(before, after, []string{"TITLE:Médica", "NOTE:Primera"}, []string{"TITLE:Directora", "NOTE:Uno\\nDos"})

	// Corregir un teléfono conserva su tipo y su etiqueta; añadir uno, los demás.
	before = after
	p.save(page, page, map[string]string{"telefonos": "+34 600 111 333\r\n+34911234567"})
	after = get()
	p.wantDiff(before, after, []string{"item1.TEL;TYPE=cell:+34 600 111 222"}, []string{"item1.TEL;TYPE=cell:+34 600 111 333"})
	before = after
	p.save(page, page, map[string]string{"telefonos": "+34911234567\r\n+34 600 111 333\r\n912", "direcciones": "Calle Mayor 3, 28013 Madrid"})
	after = get()
	m, e := diff(before, after)
	if len(m) != 1 || !strings.Contains(m[0], "Gran Vía 1;Madrid") || strings.Join(e, "|") != "TEL:912" {
		t.Errorf("añadir un teléfono y quitar una dirección: falta %q, sobra %q", m, e)
	}

	// Con Talia, igual: cambiar el correo no toca lo demás.
	before = after
	if _, err := p.svc.saveContact(ctx, "ana", c.ID, contactInput{Emails: []string{"mar@example.org"}}); err != nil {
		t.Fatal(err)
	}
	p.wantDiff(before, get(), []string{"EMAIL;TYPE=home:mar@example.com"}, []string{"EMAIL;TYPE=home:mar@example.org"})
	if _, err := p.svc.saveContact(ctx, "ana", c.ID, contactInput{Emails: []string{}}); err != nil || strings.Contains(get(), "EMAIL") {
		t.Errorf("vaciar los correos: %v", err)
	}
}

// Los textos que un calendario manda sin escapar se ven enteros.
func TestUnescapedText(t *testing.T) {
	cal := mustCal(t, ics("BEGIN:VEVENT", "UID:x", "DTSTAMP:20261101T000000Z", `SUMMARY:Cena, Ana y Luis`, `DESCRIPTION:C:\dir`, "DTSTART:20261105T090000Z", "END:VEVENT"))
	m, _ := master(cal)
	if text(m, "SUMMARY") != "Cena, Ana y Luis" || text(m, "DESCRIPTION") != `C:\dir` {
		t.Fatalf("%q %q", text(m, "SUMMARY"), text(m, "DESCRIPTION"))
	}
}

// Al crear, quien cambia solo el comienzo no tiene que acordarse del fin: antes
// salía «el evento acaba antes de empezar».
func TestNewEventEndFollowsStart(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-12-24 09:00")
	for i, c := range []struct {
		changes map[string]string
		from    string
		to      string
	}{
		{map[string]string{"fecha": "2026-12-24", "hora": "18:00"}, "2026-12-24 18:00", "2026-12-24 19:00"},
		{map[string]string{"fecha": "2027-01-10"}, "2027-01-10 10:00", "2027-01-10 11:00"},
		{map[string]string{"fecha": "2027-01-10", "hora": "23:30"}, "2027-01-10 23:30", "2027-01-11 00:30"},
		{map[string]string{"fecha": "2027-01-10", "todo_el_dia": "1"}, "2027-01-10 00:00", "2027-01-11 00:00"},
		// Un fin puesto a mano se respeta.
		{map[string]string{"fecha": "2027-01-10", "fecha_fin": "2027-01-12", "hora_fin": "20:00"}, "2027-01-10 10:00", "2027-01-12 20:00"},
	} {
		title := "Prueba " + itoa(i)
		c.changes["titulo"] = title
		p.save("/evento/nuevo?fecha=2026-12-24", "/evento", c.changes)
		found := false
		list, err := p.svc.agenda(context.Background(), "ana", at("2026-12-20 00:00"), at("2027-02-01 00:00"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range list {
			if e.Title == title {
				found = true
				if f, u := e.Start.In(madrid).Format("2006-01-02 15:04"), e.End.In(madrid).Format("2006-01-02 15:04"); f != c.from || u != c.to {
					t.Errorf("%v: %s a %s, quiero %s a %s", c.changes, f, u, c.from, c.to)
				}
			}
		}
		if !found {
			t.Errorf("%v: no se ha creado", c.changes)
		}
	}
}

// Borrar lo de otra persona, o lo que ya no está, no dice «borrado».
func TestDeleteMissingEntry(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-12-24 09:00")
	id := p.putEvent("BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:De ana", "DTSTART:20261225T100000Z", "DTEND:20261225T110000Z", "END:VEVENT")
	r := httptest.NewRequest("POST", "/evento/"+itoa(int(id))+"/borrar", nil)
	r.Header.Set("X-Auth-User", "eva")
	r.Header.Set("X-Auth-Role", "usuario")
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("eva borra lo de ana: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if !strings.Contains(p.getEvent(), "De ana") {
		t.Fatal("el evento ya no está")
	}
}
