package agenda

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/emersion/go-ical"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	sealpkg "homeserver/platform/seal"
)

type obj = map[string]any

// phone es la app del móvil por un lado y DAVx5 por otro, contra el mismo servidor.
type phone struct {
	*testing.T
	env  *app.Env
	pool *pgxpool.Pool
	logs *apptest.Log
	svc  *service
	c    *apptest.Clock
	url  string
}

func newPhone(t *testing.T, now string) *phone {
	env, logs := apptest.NewEnv(t, Spec())
	p := &phone{T: t, env: env, pool: env.DB, logs: logs, c: apptest.NewClock(at(now))}
	env.DB = oneConn(t, env.DB) // una operación que pida otra conexión se queda colgada, y el test falla
	p.svc = &service{store: store{env.DB, env.Box}, log: env.Log, now: p.c.Now}
	for _, u := range []string{"ana", "luis"} {
		if err := p.svc.store.ensureUser(t.Context(), u); err != nil {
			t.Fatal(err)
		}
	}
	newOps(env, p.svc).Mount()
	dav := newDAV(p.svc.store, env.Log)
	dav.now = p.c.Now
	if _, err := newWeb(env, p.svc, dav); err != nil {
		t.Fatal(err)
	}
	p.url = apptest.Serve(t, env)
	return p
}

func (p *phone) call(user, op string, in any, want int, header ...string) string {
	p.Helper()
	code, _, body := apptest.API(p, p.url, user, op, in, header...)
	if code != want {
		p.Fatalf("%s: %d, y no %d: %s", op, code, want, body)
	}
	return body
}

// do es call, con la respuesta leída en out.
func (p *phone) do(op string, in, out any) {
	p.Helper()
	if err := json.Unmarshal([]byte(p.call("ana", op, in, 200)), out); err != nil {
		p.Fatal(err)
	}
}

func (p *phone) today() (out todayOut) { p.Helper(); p.do("today.get", obj{}, &out); return out }

// task crea o cambia una tarea y la devuelve.
func (p *phone) task(op string, in obj) taskDTO {
	p.Helper()
	var out taskOut
	p.do(op, in, &out)
	return out.Task
}

func (p *phone) dav(method, name, ifMatch, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/dav/ana/calendarios/personal/"+name, strings.NewReader(body))
	r.Header.Set("X-Auth-User", "ana")
	if body != "" {
		r.Header.Set("Content-Type", "text/calendar")
	}
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	rec := httptest.NewRecorder()
	p.env.Mux.ServeHTTP(rec, r)
	return rec
}

func (p *phone) put(name string, lines ...string) {
	p.Helper()
	if rec := p.dav("PUT", name, "", ics(lines...)); rec.Code >= 300 {
		p.Fatalf("PUT %s: %d %s", name, rec.Code, rec.Body)
	}
}

// file es una tarea como la ve DAVx5: su fichero, su etag y su texto.
func (p *phone) file(id string) (name, etag, text string) {
	p.Helper()
	if err := p.pool.QueryRow(p.Context(), `SELECT name FROM objects WHERE api_id = $1`, id).Scan(&name); err != nil {
		p.Fatal(err)
	}
	rec := p.dav("GET", name, "", "")
	if rec.Code != 200 {
		p.Fatalf("GET %s: %d", name, rec.Code)
	}
	return name, rec.Header().Get("ETag"), strings.ReplaceAll(rec.Body.String(), "\r\n", "\n")
}

func todo(uid, title string, lines ...string) []string {
	l := append([]string{"BEGIN:VTODO", "UID:" + uid, "DTSTAMP:20261101T000000Z", "SUMMARY:" + title}, lines...)
	return append(l, "END:VTODO")
}

func vevent(uid, title string, lines ...string) []string {
	l := append([]string{"BEGIN:VEVENT", "UID:" + uid, "DTSTAMP:20261101T000000Z", "SUMMARY:" + title}, lines...)
	return append(l, "END:VEVENT")
}

var reUUID = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[0-9a-f]{4}-[0-9a-f]{12}`)

// Los ejemplos que leen también los tests de la app de Android.
func TestFixtures(t *testing.T) {
	p := newPhone(t, "2026-11-02 08:30")
	ids := map[string]string{} // los ids salen al azar: aquí, por orden de aparición
	fixture := func(name, body string) {
		t.Helper()
		body = reUUID.ReplaceAllStringFunc(body, func(id string) string {
			if ids[id] == "" {
				ids[id] = fmt.Sprintf("019b5a60-0000-7000-8000-%012d", len(ids)+1)
			}
			return ids[id]
		})
		apptest.Fixture(t, "agenda", name, []byte(body))
	}
	fixture("today.get-vacio", p.call("ana", "today.get", obj{}, 200))

	call := p.call("ana", "event.create", obj{"title": "Dentista", "day": "2026-11-02", "start": "17:00", "end": "17:45", "place": "Calle de Ejemplo 3, Madrid"}, 200)
	fixture("event.create", call)
	dentista := reUUID.FindString(call)
	call = p.call("ana", "task.create", obj{"title": "Llamar al taller", "day": "2026-11-02", "time": "10:00", "notes": "Preguntar por las ruedas"}, 200)
	fixture("task.create", call)
	taller := reUUID.FindString(call)
	p.task("task.create", obj{"title": "Pagar el seguro", "day": "2026-10-30"})
	p.task("task.create", obj{"title": "Un título larguísimo, de los que se dictan andando por la calle y no caben en una línea de un móvil pequeño ni en dos, pero que hay que leer entero para enterarse"})
	p.put("viaje.ics", vevent("viaje", "Viaje a Lisboa", "DTSTART;VALUE=DATE:20261104", "DTEND;VALUE=DATE:20261107",
		"DESCRIPTION:"+strings.Repeat("Un hotel cerca del centro. ", 50))...)
	p.put("cena.ics", vevent("cena", "Cena", "DTSTART;TZID=Europe/Madrid:20261103T220000", "DTEND;TZID=Europe/Madrid:20261104T010000")...)
	p.put("basura.ics", todo("basura", "Sacar la basura", "DUE;TZID=Europe/Madrid:20261103T210000", "RRULE:FREQ=WEEKLY;BYDAY=TU")...)
	if _, err := p.svc.createRoutine(t.Context(), "ana", routineInput{Title: "Trabajo", Days: []string{"laborables"}, Start: "08:00", End: "15:00"}); err != nil {
		t.Fatal(err)
	}
	// Dos noches seguidas: el domingo salen la que acaba y la que empieza, con el mismo id y la misma hora.
	if _, err := p.svc.createRoutine(t.Context(), "ana", routineInput{Title: "Turno de noche", Days: []string{"sábado", "domingo"}, Start: "22:00", End: "06:00"}); err != nil {
		t.Fatal(err)
	}
	for name, born := range map[string]string{"Lucía Ejemplo": "1990-11-05", "Marcos": "--11-05"} {
		if _, err := p.svc.saveContact(t.Context(), "ana", 0, contactInput{Name: &name, Birthday: &born}); err != nil {
			t.Fatal(err)
		}
	}
	p.ship("ana", shipmentInfo{Carrier: "Correos", Number: "PQ4C9H0712345670128001K", Merchant: "Zapatería de Ejemplo", Status: stOut, Expected: at("2026-11-02 00:00"),
		Link: "https://www.correos.es/localizador?n=1", Text: "Asunto secreto"})
	p.ship("ana", shipmentInfo{Order: "PEDIDO-77", Merchant: "Tienda de Ejemplo", Status: stOrdered})
	p.ship("ana", shipmentInfo{Order: "PEDIDO-78", Merchant: "Ya llegó", Status: stDelivered})

	today := p.call("ana", "today.get", obj{}, 200)
	fixture("today.get", today)
	for _, secret := range []string{"PQ4C9H0712345670128001K", "PEDIDO", "secreto", "Ya llegó"} {
		if strings.Contains(today, secret) {
			t.Errorf("sale «%s»", secret)
		}
	}
	body := p.call("ana", "month.get", obj{"month": "2026-11"}, 200)
	fixture("month.get", body)
	var month monthOut
	if err := json.Unmarshal([]byte(body), &month); err != nil {
		t.Fatal(err)
	}
	for _, d := range month.Days { // la clave de una fila, como la da el contrato
		keys, short := map[string]bool{}, map[string]bool{}
		for _, e := range d.Entries {
			keys[e.ID+e.Day+e.Start], short[e.ID+e.Start] = true, true
		}
		if len(keys) != len(d.Entries) || d.Day == "2026-11-08" && len(short) == len(keys) {
			t.Errorf("%s: %d filas, %d claves", d.Day, len(d.Entries), len(keys))
		}
	}

	fixture("task.update", p.call("ana", "task.update", obj{"id": taller, "title": "Llamar al otro taller", "day": "2026-11-03"}, 200))
	fixture("task.move", p.call("ana", "task.move", obj{"id": taller, "day": "2026-11-04", "time": "09:30"}, 200))
	conflict := func(name, op string, in obj) {
		t.Helper()
		fixture(name, regexp.MustCompile(`"request_id":"[^"]*"`).ReplaceAllString(p.call("ana", op, in, 409), `"request_id":"ejemplo"`))
	}
	conflict("task.update-conflicto", "task.update", obj{"id": taller, "if_rev": 1, "title": "Otra cosa"})
	fixture("task.done", p.call("ana", "task.done", obj{"id": taller, "done": true}, 200))
	fixture("task.delete", p.call("ana", "task.delete", obj{"id": taller}, 200))
	fixture("task.done-ya-no-esta", p.call("ana", "task.done", obj{"id": taller, "done": true}, 200))

	fixture("event.update", p.call("ana", "event.update", obj{"id": dentista, "title": "Dentista", "day": "2026-11-05", "start": "09:00", "end": "09:30", "notes": "Llevar la radiografía"}, 200))
	conflict("event.update-conflicto", "event.update", obj{"id": dentista, "if_rev": 1, "title": "Otra cosa", "day": "2026-11-05"})
	fixture("event.delete", p.call("ana", "event.delete", obj{"id": dentista}, 200))

	// Lo de Papeles va marcado y sin rev, y no se toca desde aquí.
	if _, _, err := p.svc.syncDeadlines(t.Context(), "ana", []deadline{{ID: 3, Title: "Caduca: ITV", Date: "2027-02-10", Alarms: []int{30}}}); err != nil {
		t.Fatal(err)
	}
	fixture("month.get-papeles", p.call("ana", "month.get", obj{"month": "2027-02"}, 200))
	itv := p.monthEntry("2027-02", "Caduca: ITV")
	if itv.Source != "papeles" || itv.Rev != 0 {
		t.Errorf("%+v", itv)
	}
	refused := func(op string, in obj) string {
		t.Helper()
		return regexp.MustCompile(`"request_id":"[^"]*"`).ReplaceAllString(p.call("ana", op, in, 400), `"request_id":"ejemplo"`)
	}
	fixture("event.update-papeles", refused("event.update", obj{"id": itv.ID, "title": "Caduca: ITV", "day": "2028-02-10"}))
	if body := refused("event.delete", obj{"id": itv.ID, "if_rev": 1}); !strings.Contains(body, "Se cambia en Papeles.") {
		t.Error(body)
	}
	if again := p.monthEntry("2027-02", "Caduca: ITV"); again != itv {
		t.Errorf("%+v", again)
	}
}

func (p *phone) monthEntry(month, title string) entryDTO {
	p.Helper()
	var out monthOut
	p.do("month.get", obj{"month": month}, &out)
	for _, d := range out.Days {
		for _, e := range d.Entries {
			if e.Title == title {
				return e
			}
		}
	}
	p.Fatalf("%s: no está %q", month, title)
	return entryDTO{}
}

func (p *phone) ship(owner string, d shipmentInfo) {
	p.Helper()
	var acct int64
	err := p.pool.QueryRow(p.Context(), `INSERT INTO mail_accounts (owner, kind, address, host, port, username, secret) VALUES ($1, 'imap', $1, 'h', 993, 'x', 'x')
		ON CONFLICT (owner, address) DO UPDATE SET kind = 'imap' RETURNING id`, owner).Scan(&acct)
	if err == nil {
		err = saveShipment(p.Context(), p.pool, p.env.Box, owner, acct, 1, p.c.Now(), d)
	}
	if err != nil {
		p.Fatal(err)
	}
}

// Lo que se escribe por la API lo ve DAVx5, y al revés, con sus etag.
func TestTasksBothWays(t *testing.T) {
	p := newPhone(t, "2026-11-02 08:30")
	one := p.task("task.create", obj{"title": "Llamar al taller", "day": "2026-11-02", "time": "10:00", "notes": "Las ruedas"})
	name, etag, text := p.file(one.ID)
	for _, want := range []string{"SUMMARY:Llamar al taller\n", "DESCRIPTION:Las ruedas\n", "DUE;TZID=Europe/Madrid:20261102T100000\n", "TRIGGER;RELATED=END:", "STATUS:NEEDS-ACTION\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("falta %q:\n%s", want, text)
		}
	}

	// DAVx5 le pone un aviso suyo y otro título, con la etag que ha visto.
	ours := strings.ReplaceAll(strings.Replace(strings.Replace(text, "SUMMARY:Llamar al taller", "SUMMARY:Llamar al taller nuevo", 1),
		"END:VTODO", "LOCATION:Calle de Ejemplo 3\nX-COLOR:rojo\nEND:VTODO", 1), "\n", "\r\n")
	if rec := p.dav("PUT", name, etag, ours); rec.Code >= 300 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
	seen := p.today().Tasks
	if len(seen) != 1 || seen[0].ID != one.ID || seen[0].Title != "Llamar al taller nuevo" || seen[0].Rev <= one.Rev {
		t.Fatalf("la app no ve lo del móvil: %+v", seen)
	}
	if body := p.call("ana", "task.update", obj{"id": one.ID, "if_rev": one.Rev, "title": "Mío"}, 409); !strings.Contains(body, "Llamar al taller nuevo") {
		t.Errorf("el conflicto no dice cómo está: %s", body)
	}

	// Cambiarla aquí solo toca lo cambiado: lo del móvil sigue, y su etag vieja ya no vale.
	_, etag, _ = p.file(one.ID)
	got := p.task("task.update", obj{"id": one.ID, "if_rev": seen[0].Rev, "title": "Llamar al taller nuevo", "day": "2026-11-03", "time": "10:00"})
	if got.Day != "2026-11-03" || got.Notes != "Las ruedas" || got.Place != "Calle de Ejemplo 3" {
		t.Fatalf("cambiada: %+v", got)
	}
	_, _, text = p.file(one.ID)
	if !strings.Contains(text, "X-COLOR:rojo") || strings.Count(text, "BEGIN:VALARM") != 1 {
		t.Errorf("se pierde lo del móvil:\n%s", text)
	}
	if rec := p.dav("PUT", name, etag, ours); rec.Code != http.StatusPreconditionFailed {
		t.Errorf("DAVx5 pisa lo de la app con una etag vieja: %d", rec.Code)
	}

	// Guardarla sin cambiar nada, o moverla a donde está, no es un cambio.
	_, etag, _ = p.file(one.ID)
	p.task("task.update", obj{"id": one.ID, "title": got.Title, "day": got.Day, "time": got.Time})
	p.task("task.move", obj{"id": one.ID, "day": got.Day, "time": got.Time})
	if _, now, _ := p.file(one.ID); now != etag {
		t.Error("cambia la etag sin cambiar nada")
	}
	p.svc.fireAlarms(t.Context()) // y tampoco que salte su aviso
	p.c.Set(at("2026-11-03 10:00"))
	p.svc.fireAlarms(t.Context())
	if now := p.today().Tasks[0]; now.Rev != got.Rev {
		t.Errorf("el aviso le cambia el rev: %d y %d", got.Rev, now.Rev)
	}

	p.do("task.delete", obj{"id": one.ID}, &obj{})
	if rec := p.dav("GET", name, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("DAVx5 sigue viéndola: %d", rec.Code)
	}
}

func TestTaskWrites(t *testing.T) {
	p := newPhone(t, "2026-11-02 08:30")
	bare := p.task("task.create", obj{"title": "Comprar pilas"})
	if bare.Day != "" || bare.Time != "" || bare.Rev == 0 || bare.Done {
		t.Fatalf("sin fecha: %+v", bare)
	}
	alarms := func() int { _, _, text := p.file(bare.ID); return strings.Count(text, "BEGIN:VALARM") }
	if alarms() != 0 {
		t.Error("avisa sin tener hora")
	}
	if m := p.task("task.move", obj{"id": bare.ID, "day": "2026-11-05", "time": "09:00"}); m.Day != "2026-11-05" || m.Time != "09:00" || alarms() != 1 {
		t.Errorf("con hora y su aviso: %+v, %d avisos", m, alarms())
	}
	if m := p.task("task.move", obj{"id": bare.ID, "day": "2026-11-06"}); m.Day != "2026-11-06" || m.Time != "" || alarms() != 0 {
		t.Errorf("sin hora, y sin el aviso que sonaría a medianoche: %+v, %d avisos", m, alarms())
	}
	if p.task("task.move", obj{"id": bare.ID, "day": "2026-11-06", "time": "09:00"}); alarms() != 1 {
		t.Error("vuelve a tener hora, y no avisa")
	}
	if m := p.task("task.update", obj{"id": bare.ID, "title": "Pilas", "notes": "AAA"}); m.Day != "" || m.Notes != "AAA" || m.Title != "Pilas" || alarms() != 0 {
		t.Errorf("entera, sin fecha: %+v, %d avisos", m, alarms())
	}
	_, etag, _ := p.file(bare.ID)
	p.task("task.update", obj{"id": bare.ID, "title": "Pilas ", "notes": "AAA\r\n"})
	if _, now, _ := p.file(bare.ID); now != etag {
		t.Error("un espacio al final es un cambio")
	}
	if m := p.task("task.update", obj{"id": bare.ID, "title": "Pilas", "notes": ""}); m.Notes != "" {
		t.Errorf("las notas vacías no las borran: %+v", m)
	}

	// La que vino de DAVx5 con comienzo se queda sin fecha del todo. Un aviso puesto aparte sigue.
	p.put("obra.ics", todo("obra", "Obra", "DTSTART;TZID=Europe/Madrid:20261103T090000", "DUE;TZID=Europe/Madrid:20261105T100000",
		"BEGIN:VALARM", "ACTION:DISPLAY", "DESCRIPTION:Obra", "TRIGGER;RELATED=END:-PT30M", "END:VALARM")...)
	obra := p.today().Tasks[0]
	if m := p.task("task.move", obj{"id": obra.ID, "day": "2026-11-06"}); m.Day != "2026-11-06" {
		t.Errorf("movida: %+v", m)
	}
	if m := p.task("task.update", obj{"id": obra.ID, "title": "Obra"}); m.Day != "" {
		t.Errorf("sigue con la fecha del comienzo: %+v", m)
	}
	if _, _, text := p.file(obra.ID); strings.Contains(text, "DTSTART;") || !strings.Contains(text, "TRIGGER;RELATED=END:-PT30M") {
		t.Errorf("la obra:\n%s", text)
	}
	p.do("task.delete", obj{"id": obra.ID}, &obj{})

	// Las notas cortadas que vuelven igual no se llevan el resto.
	long := strings.Repeat("ñandú ", 400)
	cut := p.task("task.update", obj{"id": bare.ID, "title": "Pilas", "notes": long})
	if !cut.NotesCut || len([]rune(cut.Notes)) > maxNotes+1 {
		t.Fatalf("sin cortar: %d", len([]rune(cut.Notes)))
	}
	p.task("task.update", obj{"id": bare.ID, "title": "Pilas gordas", "notes": cut.Notes})
	if e, _ := p.svc.searchEntries(t.Context(), "ana", "gordas"); len(e) != 1 || e[0].Notes != strings.TrimSpace(long) {
		t.Error("se ha perdido el final de las notas")
	}

	// Hecha: con su hora, repetible, y se reabre.
	completed := func() string {
		_, _, text := p.file(bare.ID)
		return regexp.MustCompile(`COMPLETED:(\S+)`).FindString(strings.ReplaceAll(text, "STATUS:COMPLETED", ""))
	}
	done := func(in obj) *taskDTO {
		t.Helper()
		var out taskDoneOut
		in["id"] = bare.ID
		p.do("task.done", in, &out)
		return out.Task
	}
	for when, want := range map[string]string{
		"2026-11-01T20:15:00+01:00": "20261101T191500Z", // sin red desde ayer
		"2027-01-01T00:00:00Z":      "20261102T073000Z", // un reloj adelantado
		"1999-01-01T00:00:00Z":      "20261003T073000Z",
	} {
		if d := done(obj{"done": true, "at": when}); d == nil || !d.Done || completed() != "COMPLETED:"+want {
			t.Errorf("%s: %+v, %s y no %s", when, d, completed(), want)
		}
		_, etag, _ := p.file(bare.ID)
		if done(obj{"done": true}); len(p.today().Tasks) != 0 {
			t.Error("hecha y sigue pendiente")
		}
		if _, now, _ := p.file(bare.ID); now != etag {
			t.Error("repetirlo la cambia")
		}
		if d := done(obj{"done": false}); d.Done || completed() != "" || len(p.today().Tasks) != 1 {
			t.Errorf("reabrir: %+v", d)
		}
	}

	for in, field := range map[string]string{
		`{"title":" "}`: "title", `{"title":"x","time":"10:00"}`: "day", `{"title":"x","day":"3/11/2026"}`: "day", `{"title":"x","day":"2026-11-03","time":"25:00"}`: "time",
	} {
		if body := p.call("ana", "task.create", json.RawMessage(in), 400); !strings.Contains(body, `"field":"`+field+`"`) {
			t.Errorf("%s: %s", in, body)
		}
	}
	p.call("ana", "month.get", obj{"month": "9999-01"}, 400)
	p.call("ana", "event.create", obj{"title": "x", "day": "2026-11-03", "end": "10:00"}, 400)
}

// Un evento se cambia como en la web: solo lo tocado, y lo del móvil sigue.
func TestEventWrites(t *testing.T) {
	p := newPhone(t, "2026-11-02 08:30")
	event := func(op string, in obj) entryDTO {
		t.Helper()
		var out eventOut
		p.do(op, in, &out)
		return out.Event
	}
	alarms := func(id string) int { _, _, text := p.file(id); return strings.Count(text, "BEGIN:VALARM") }
	p.put("cita.ics", vevent("cita", "Cita", "DTSTART;TZID=America/New_York:20261103T040000", "DTEND;TZID=America/New_York:20261103T050000",
		`LOCATION:Calle de Ejemplo 3\nMadrid`, "DESCRIPTION:"+strings.Repeat("Traer papeles. ", 100), "X-COLOR:rojo", "ATTENDEE:mailto:x@example.com")...)
	cita := p.today().Days[1].Entries[0]
	same := obj{"id": cita.ID, "if_rev": cita.Rev, "title": "Cita ", "day": "2026-11-03", "start": "10:00", "end": "11:00", "place": "Calle de Ejemplo 3 Madrid", "notes": cita.Notes}
	_, etag, _ := p.file(cita.ID)
	if got := event("event.update", same); got.Rev != cita.Rev {
		t.Errorf("guardarlo igual lo cambia: %+v", got)
	}
	if _, now, _ := p.file(cita.ID); now != etag {
		t.Error("cambia la etag sin cambiar nada")
	}
	same["title"], same["start"], same["end"] = "Cita con Eva", "12:00", "13:30"
	got := event("event.update", same)
	if got.Title != "Cita con Eva" || got.Start != "12:00" || got.End != "13:30" || got.Rev <= cita.Rev || !got.NotesCut {
		t.Errorf("cambiado: %+v", got)
	}
	_, _, text := p.file(cita.ID)
	for _, want := range []string{"X-COLOR:rojo", "ATTENDEE:", "DTSTART;TZID=America/New_York:20261103T060000", `LOCATION:Calle de Ejemplo 3\nMadrid`} {
		if !strings.Contains(text, want) {
			t.Errorf("falta %q:\n%s", want, text)
		}
	}
	if e, _ := p.svc.searchEntries(t.Context(), "ana", "Eva"); len(e) != 1 || len(e[0].Notes) < 1400 {
		t.Error("se ha perdido el final de las notas")
	}
	// Con lo que se veía antes, no; ni para cambiarlo ni para borrarlo.
	if body := p.call("ana", "event.update", obj{"id": cita.ID, "if_rev": cita.Rev, "title": "Mía", "day": "2026-11-03"}, 409); !strings.Contains(body, "Cita con Eva") {
		t.Errorf("el conflicto no dice cómo está: %s", body)
	}
	p.call("ana", "event.delete", obj{"id": cita.ID, "if_rev": cita.Rev}, 409)

	// Lo que se lee vale para escribirlo: cada forma de durar, tal cual y movida un día.
	for _, x := range [][4]string{
		{"2026-11-10", "", "", ""}, {"2026-11-10", "2026-11-12", "", ""}, {"2026-11-10", "", "10:00", "11:00"}, {"2026-11-10", "", "22:00", "00:00"},
		{"2026-11-10", "2026-11-11", "22:00", "06:00"}, {"2026-11-10", "2026-11-12", "10:00", "00:00"}, {"2026-11-10", "2026-11-12", "10:00", "09:00"},
		{"2026-10-24", "2026-10-26", "", ""}, {"2026-10-24", "2026-10-25", "22:00", "06:00"},
	} {
		in := obj{"title": "x", "day": x[0]}
		for i, k := range []string{"last_day", "start", "end"} {
			if x[i+1] != "" {
				in[k] = x[i+1]
			}
		}
		one := event("event.create", in)
		if one.Day != x[0] || one.LastDay != x[1] || one.Start != x[2] || one.End != x[3] {
			t.Errorf("%v: %+v", x, one)
		}
		in["id"] = one.ID
		if again := event("event.update", in); again != one {
			t.Errorf("%v: igual lo cambia: %+v", x, again)
		}
		in["day"] = "2026-10-20"
		if x[1] == "" {
			in["last_day"] = ""
		}
		if moved := event("event.update", in); moved.Day != "2026-10-20" || moved.LastDay != x[1] || moved.Start != x[2] || moved.End != x[3] {
			t.Errorf("%v, movido: %+v", x, moved)
		}
		p.do("event.delete", obj{"id": one.ID}, &obj{})
		p.do("event.delete", obj{"id": one.ID}, &obj{}) // ya no está, y no es un error
	}

	// El aviso de los ajustes va con la hora; uno suyo, no se toca.
	free := event("event.create", obj{"title": "Libre", "day": "2026-11-20"})
	if alarms(free.ID) != 0 {
		t.Error("el de todo el día avisa")
	}
	timed := obj{"id": free.ID, "title": "Libre", "day": "2026-11-20", "start": "10:00", "end": "11:00"}
	if event("event.update", timed); alarms(free.ID) != 1 {
		t.Error("con hora, no avisa")
	}
	if event("event.update", obj{"id": free.ID, "title": "Libre", "day": "2026-11-20"}); alarms(free.ID) != 0 {
		t.Error("sin hora, sigue el aviso")
	}
	if e := event("event.update", obj{"id": free.ID, "title": "Libre", "day": "2026-11-20", "start": "10:00"}); e.End != "" || e.LastDay != "" {
		t.Errorf("sin fin: %+v", e)
	}
	if e := event("event.update", obj{"id": free.ID, "title": "Libre", "day": "2026-11-20", "notes": "Algo"}); e.Notes != "Algo" || event("event.update", obj{"id": free.ID, "title": "Libre", "day": "2026-11-20", "notes": ""}).Notes != "" {
		t.Errorf("las notas: %+v", e)
	}
	for in, field := range map[string]string{
		`"title":"x","day":"9999-12-31"`: "day", `"title":"x","day":"1969-12-31"`: "day", `"title":"x","day":"2026-11-20","last_day":"9999-12-31"`: "last_day",
		`"title":" ","day":"2026-11-20"`: "title", `"title":"x"`: "day", `"title":"x","day":"2026-11-20","end":"10:00"`: "start",
		`"title":"x","day":"2026-11-20","last_day":"2026-11-19"`: "last_day", `"title":"x","day":"2026-11-20","last_day":"20/11"`: "last_day",
		`"title":"x","day":"2026-11-20","last_day":"2026-11-21","start":"10:00"`:              "end",
		`"title":"x","day":"2026-11-20","last_day":"2026-11-20","start":"10:00","end":"9:00"`: "end",
	} {
		if body := p.call("ana", "event.update", json.RawMessage(`{"id":"`+free.ID+`",`+in+`}`), 400); !strings.Contains(body, `"field":"`+field+`"`) {
			t.Errorf("%s: %s", in, body)
		}
	}

	// A uno del móvil con un año imposible se le puede cambiar lo demás, y arreglar la fecha.
	p.put("lejos.ics", vevent("lejos", "Lejos", "DTSTART;VALUE=DATE:22000101", "DTEND;VALUE=DATE:22000102")...)
	found, err := p.svc.searchEntries(t.Context(), "ana", "Lejos")
	if err != nil || len(found) != 1 {
		t.Fatal(found, err)
	}
	far := event("event.update", obj{"id": found[0].APIID, "title": "Muy lejos", "day": "2200-01-01"})
	if far.Title != "Muy lejos" || far.Day != "2200-01-01" {
		t.Errorf("%+v", far)
	}
	if far = event("event.update", obj{"id": far.ID, "title": "Muy lejos", "day": "2100-12-31"}); far.Day != "2100-12-31" || far.LastDay != "" {
		t.Errorf("%+v", far)
	}

	// Varios días sueltos de la serie de otro van en un solo objeto: a la web.
	p.put("suelta.ics", append(vevent("suelta", "Reunión", "RECURRENCE-ID:20261112T090000Z", "DTSTART:20261112T090000Z", "DTEND:20261112T100000Z"),
		vevent("suelta", "Reunión", "RECURRENCE-ID:20261113T090000Z", "DTSTART:20261113T090000Z", "DTEND:20261113T100000Z")...)...)
	loose := p.today().Days[10].Entries[0]
	if body := p.call("ana", "event.delete", obj{"id": loose.ID}, 400); !strings.Contains(body, "se repite") {
		t.Errorf("%+v: %s", loose, body)
	}
}

// La misma petición dos veces es una sola cosa.
func TestRepeatOnce(t *testing.T) {
	p := newPhone(t, "2026-11-02 08:30")
	for op, in := range map[string]obj{"task.create": {"title": "Una vez"}, "event.create": {"title": "Una vez", "day": "2026-11-03"}} {
		key := "prueba-0123456789-" + strings.ReplaceAll(op, ".", "-")
		first := p.call("ana", op, in, 200, "Idempotency-Key", key)
		if again := p.call("ana", op, in, 200, "Idempotency-Key", key); again != first {
			t.Errorf("%s: %s y %s", op, first, again)
		}
	}
	var n int
	if p.pool.QueryRow(t.Context(), `SELECT count(*) FROM objects`).Scan(&n); n != 2 {
		t.Errorf("hay %d", n)
	}
	p.do("task.create", obj{"title": "Reservar en Casa Pepe", "notes": "con Lucía"}, &obj{})
	for _, table := range []string{"objects", "changes", "idempotency"} {
		apptest.NoPlain(t, p.pool, table, "Pepe", "Lucía", "Una vez")
	}
	if s := p.logs.String(); strings.Contains(s, "Pepe") || strings.Contains(s, "Una vez") {
		t.Errorf("en el registro: %s", s)
	}
}

func TestOnlyYours(t *testing.T) {
	p := newPhone(t, "2026-11-02 08:30")
	mine := p.task("task.create", obj{"title": "Cosa de Ana", "day": "2026-11-02"})
	event := reUUID.FindString(p.call("ana", "event.create", obj{"title": "Cita de Ana", "day": "2026-11-02"}, 200))
	name, born := "Lucía", "1990-11-05"
	p.svc.saveContact(t.Context(), "ana", 0, contactInput{Name: &name, Birthday: &born})
	p.ship("ana", shipmentInfo{Order: "PEDIDO-77", Merchant: "Tienda", Status: stOrdered})
	before := p.call("ana", "today.get", obj{}, 200)

	for _, op := range []string{"today.get", "month.get"} {
		in := obj{}
		if op == "month.get" {
			in["month"] = "2026-11"
		}
		if body := p.call("luis", op, in, 200); strings.Contains(body, "Ana") || strings.Contains(body, "Lucía") || strings.Contains(body, "Tienda") {
			t.Errorf("%s: %s", op, body)
		}
		p.call("", op, in, 401)
	}
	// Lo de otra persona, como lo que no existe. Un evento no es una tarea, ni para su dueña.
	const invented = "019b0000-0000-7000-8000-00000000abcd"
	for _, x := range []struct{ who, id string }{{"luis", mine.ID}, {"luis", invented}, {"ana", invented}, {"ana", event}} {
		p.call(x.who, "task.update", obj{"id": x.id, "title": "Robada"}, 404)
		p.call(x.who, "task.move", obj{"id": x.id, "day": "2026-12-01"}, 404)
		if done, gone := p.call(x.who, "task.done", obj{"id": x.id, "done": true}, 200), p.call(x.who, "task.delete", obj{"id": x.id}, 200); done != "{}" || gone != "{}" {
			t.Errorf("%s %s: %s %s", x.who, x.id, done, gone)
		}
	}
	// Ni una tarea es un evento.
	for _, x := range []struct{ who, id string }{{"luis", event}, {"ana", invented}, {"ana", mine.ID}} {
		p.call(x.who, "event.update", obj{"id": x.id, "title": "Robado", "day": "2026-12-01"}, 404)
		p.call(x.who, "event.delete", obj{"id": x.id}, 200)
	}
	if after := p.call("ana", "today.get", obj{}, 200); after != before {
		t.Errorf("ha cambiado lo de Ana:\n%s\n%s", before, after)
	}
}

// Lo que se repite se ve, vez a vez, y no se cambia desde aquí.
func TestSeries(t *testing.T) {
	p := newPhone(t, "2026-11-02 08:30")
	p.put("basura.ics", todo("basura", "Sacar la basura", "DUE;VALUE=DATE:20261103", "RRULE:FREQ=WEEKLY")...)
	p.put("clase.ics", append(vevent("clase", "Clase", "DTSTART;TZID=Europe/Madrid:20261102T180000", "DTEND;TZID=Europe/Madrid:20261102T190000",
		"RRULE:FREQ=WEEKLY", "EXDATE;TZID=Europe/Madrid:20261109T180000"),
		vevent("clase", "Clase movida", "RECURRENCE-ID;TZID=Europe/Madrid:20261116T180000", "DTSTART;TZID=Europe/Madrid:20261117T200000", "DTEND;TZID=Europe/Madrid:20261117T210000")...)...)
	var month monthOut
	p.do("month.get", obj{"month": "2026-11"}, &month)
	var got []string
	for _, d := range month.Days {
		for _, e := range d.Entries {
			got = append(got, d.Day[8:]+" "+e.Title+" "+e.Start)
			if e.Repeats != "cada semana" || d.Day != e.Day || e.Rev != 0 {
				t.Errorf("%+v", e)
			}
		}
	}
	if want := "02 Clase 18:00|03 Sacar la basura |10 Sacar la basura |17 Sacar la basura |17 Clase movida 20:00|23 Clase 18:00|24 Sacar la basura |30 Clase 18:00"; strings.Join(got, "|") != want {
		t.Errorf("%s\n%s", strings.Join(got, "|"), want)
	}
	if len(month.Days) != 30 || len(p.today().Tasks) != 0 {
		t.Errorf("%d días; la serie sale como tarea suelta", len(month.Days))
	}
	id := month.Days[2].Entries[0].ID
	_, etag, _ := p.file(id)
	for op, in := range map[string]obj{"task.done": {"done": true}, "task.delete": {}, "task.move": {"day": "2026-11-20"}, "task.update": {"title": "x"}} {
		in["id"] = id
		if body := p.call("ana", op, in, 400); !strings.Contains(body, "se repite") {
			t.Errorf("%s: %s", op, body)
		}
	}
	if _, now, _ := p.file(id); now != etag {
		t.Error("ha cambiado la serie")
	}
	for op, in := range map[string]obj{"event.delete": {}, "event.update": {"title": "x", "day": "2026-11-20"}} {
		in["id"] = month.Days[1].Entries[0].ID
		if body := p.call("ana", op, in, 400); !strings.Contains(body, "se repite") {
			t.Errorf("%s: %s", op, body)
		}
	}
}

func TestDays(t *testing.T) {
	p := newPhone(t, "2026-03-28 23:30")
	p.put("todos.ics", vevent("todos", "Cada día", "DTSTART;VALUE=DATE:20260301", "DTEND;VALUE=DATE:20260302", "RRULE:FREQ=DAILY")...)
	p.do("event.create", obj{"title": "Turno", "day": "2026-03-28", "start": "22:00", "end": "06:00"}, &obj{})
	p.do("event.create", obj{"title": "Cine", "day": "2026-03-29", "start": "22:00", "end": "00:00"}, &obj{})
	var one eventOut
	p.do("event.create", obj{"title": "Sin fin", "day": "2026-03-31", "start": "9:00"}, &one)
	if one.Event.End != "10:00" || one.Event.Start != "09:00" {
		t.Errorf("una hora: %+v", one.Event)
	}
	if _, _, text := p.file(one.Event.ID); !strings.Contains(text, "TRIGGER:-PT900S") {
		t.Errorf("sin el aviso de los ajustes:\n%s", text)
	}
	today := p.today()
	if today.Day != "2026-03-28" || len(today.Days) != aheadDays {
		t.Fatalf("%s, %d días", today.Day, len(today.Days))
	}
	want := [][]string{{"Cada día 2026-03-28 ", "Turno 2026-03-28 2026-03-29"}, {"Turno 2026-03-28 2026-03-29", "Cada día 2026-03-29 ", "Cine 2026-03-29 "}, {"Cada día 2026-03-30 "}}
	for i, w := range want { // el 29 tiene 23 horas
		var got []string
		for _, e := range today.Days[i].Entries {
			got = append(got, e.Title+" "+e.Day+" "+e.LastDay)
		}
		if fmt.Sprint(got) != fmt.Sprint(w) {
			t.Errorf("día %d: %q, y no %q", i, got, w)
		}
	}

	// Con If-None-Match, 304 hasta que cambie algo, también un cumpleaños.
	_, h, _ := apptest.API(t, p.url, "ana", "today.get", obj{})
	p.call("ana", "today.get", obj{}, 304, "If-None-Match", h.Get("ETag"))
	name, born := "Eva", "2000-03-30"
	p.svc.saveContact(t.Context(), "ana", 0, contactInput{Name: &name, Birthday: &born})
	if b := p.today().Days[2].Birthdays; len(b) != 1 || b[0].Name != "Eva" || *b[0].Age != 26 {
		t.Errorf("cumpleaños: %+v", b)
	}
	p.call("ana", "today.get", obj{}, 200, "If-None-Match", h.Get("ETag"))
}

func TestManyTasks(t *testing.T) {
	p := newPhone(t, "2026-11-02 08:30")
	for i := range maxTasks + 2 {
		title := fmt.Sprint("Tarea ", i)
		if _, err := p.svc.create(t.Context(), "ana", "", ical.CompToDo, eventInput{Title: &title}); err != nil {
			t.Fatal(err)
		}
	}
	if d := p.today(); len(d.Tasks) != maxTasks || d.MoreTasks != 2 {
		t.Errorf("%d y %d más", len(d.Tasks), d.MoreTasks)
	}
}

// Una operación toma el cerrojo de la persona y luego la fila. El móvil que sincroniza, en el
// mismo orden: si no, se esperarían el uno al otro y PostgreSQL cortaría a uno de los dos.
func TestDAVTakesTheLockFirst(t *testing.T) {
	for _, method := range []string{"PUT", "DELETE"} {
		p := newPhone(t, "2026-11-02 08:30")
		one := p.task("task.create", obj{"title": "Una"})
		name, etag, text := p.file(one.ID)
		answer := make(chan int, 1)
		err := pgx.BeginFunc(t.Context(), p.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), `SELECT pg_advisory_xact_lock(hashtextextended(current_schema() || '|ana', 0))`); err != nil {
				return err
			}
			go func() {
				body := strings.ReplaceAll(text, "\n", "\r\n")
				if method == "DELETE" {
					body = ""
				}
				answer <- p.dav(method, name, etag, body).Code
			}()
			for waiting := false; !waiting; time.Sleep(10 * time.Millisecond) {
				if err := p.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
					AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`).Scan(&waiting); err != nil {
					return err
				}
			}
			_, err := tx.Exec(t.Context(), `UPDATE objects SET etag = 'otra' WHERE api_id = $1`, one.ID)
			return err
		})
		if err != nil {
			t.Errorf("%s: la operación no acaba: %v", method, err)
		}
		if code := <-answer; code != http.StatusPreconditionFailed {
			t.Errorf("%s: %d", method, code)
		}
	}
}

// Lo que hay al actualizar sale por la API sin que cambie su etag, y la versión anterior sigue
// pudiendo escribir encima.
func TestOpsMigration(t *testing.T) {
	ctx := context.Background()
	schema, pool := dbtest.Schema(t)
	box, _ := sealpkg.Load("")
	old := fstest.MapFS{}
	all, _ := fs.Glob(migrations, "migrations/*.sql")
	for _, p := range all {
		if path.Base(p) < "006" {
			b, _ := fs.ReadFile(migrations, p)
			old[p] = &fstest.MapFile{Data: b}
		}
	}
	if err := db.MigrateSteps(ctx, pool, schema, old, "migrations", steps(box)); err != nil {
		t.Fatal(err)
	}
	if err := (store{pool, box}).ensureUser(ctx, "ana"); err != nil {
		t.Fatal(err)
	}
	// Como putObject en la versión anterior: sin las columnas nuevas.
	write := func(name, title string) {
		t.Helper()
		text := ics(todo(name, title)...)
		if _, err := pool.Exec(ctx, `INSERT INTO objects (collection_id, name, uid, comp, sealed, etag, starts_at, ends_at, all_day, recurring, done, next_alarm_at, tokens, updated_at)
			SELECT id, $1, $1, 'VTODO', $2, $3, NULL, NULL, false, false, false, NULL, '{}', now() FROM collections WHERE owner = 'ana' AND kind = 'cal'
			ON CONFLICT (collection_id, name) DO UPDATE SET uid = $1, comp = 'VTODO', sealed = $2, etag = $3, tokens = '{}', updated_at = now()`,
			name, box.SealString(sealObject, text), etagOf(text)); err != nil {
			t.Fatal(err)
		}
	}
	type row struct {
		ID, ETag string
		Rev      int64
		Sealed   []byte
	}
	read := func(cols, name string) (r row) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT `+cols+` FROM objects WHERE name = $1`, name).Scan(&r.ID, &r.Rev, &r.ETag, &r.Sealed); err != nil {
			t.Fatal(err)
		}
		return r
	}
	lines := func(where string) (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM changes c LEFT JOIN objects o ON o.api_id = c.entity_id AND o.rev = c.seq WHERE c.owner = 'ana' AND `+where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	write("una", "Una de antes")
	write("dos", "Otra de antes")
	before := read("'', 0::bigint, etag, sealed", "una")
	if err := db.MigrateSteps(ctx, pool, schema, migrations, "migrations", steps(box)); err != nil {
		t.Fatal(err)
	}
	const now = "api_id::text, rev, etag, sealed"
	after := read(now, "una")
	if after.ETag != before.ETag || string(after.Sealed) != string(before.Sealed) || after.Rev == 0 || lines("NOT c.deleted AND o.id IS NOT NULL") != 2 {
		t.Fatalf("tras actualizar: %+v, %d líneas", after, lines("true"))
	}
	write("una", "Una cambiada")
	write("tres", "Una nueva")
	if r := read(now, "una"); r.ID != after.ID || r.Rev <= after.Rev || lines("NOT c.deleted AND o.id IS NOT NULL") != 3 {
		t.Errorf("la versión anterior la cambia: %+v, %d líneas", r, lines("true"))
	}
	if _, err := pool.Exec(ctx, `DELETE FROM objects WHERE name = 'dos'`); err != nil {
		t.Fatal(err)
	}
	if lines("c.deleted") != 1 || lines("true") != 3 {
		t.Errorf("borrada: %d de %d", lines("c.deleted"), lines("true"))
	}
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE username = 'ana'`); err != nil || lines("true") != 0 {
		t.Errorf("al irse la persona quedan %d líneas (%v)", lines("true"), err)
	}
}
