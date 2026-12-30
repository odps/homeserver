package habitos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	"homeserver/platform/fmtes"
	"homeserver/platform/seal"
)

type obj = map[string]any

const noID = "019b0000-0000-7000-8000-00000000abcd"

// op llama a una operación y exige ese estado. out puede ser nil.
func (e *testApp) op(user, op string, in any, want int, out any, header ...string) string {
	e.t.Helper()
	code, _, body := apptest.API(e.t, e.url, user, op, in, header...)
	if code != want {
		e.t.Fatalf("%s: %d, y no %d: %s", op, code, want, body)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(body), out); err != nil {
			e.t.Fatal(err)
		}
	}
	return body
}

func (e *testApp) screen(user string) (out todayDTO) {
	e.t.Helper()
	e.op(user, "today.get", obj{}, 200, &out)
	return out
}

func (e *testApp) create(user string, in obj) habitDTO {
	e.t.Helper()
	var out habitOneOut
	e.op(user, "habit.create", in, 200, &out)
	return out.Habit
}

func (e *testApp) mark(user, id, day string, amount float64, at time.Time) *habitDTO {
	e.t.Helper()
	var out markSetOut
	e.op(user, "mark.set", obj{"habit_id": id, "day": day, "amount": amount, "at": at}, 200, &out)
	return out.Habit
}

func (e *testApp) entry(user string, in obj) *entryDTO {
	e.t.Helper()
	var out entrySetOut
	e.op(user, "entry.set", in, 200, &out)
	return out.Entry
}

var (
	meditate = obj{"name": "Meditar", "emoji": "🧘", "kind": "yes_no", "freq": "daily"}
	water    = obj{"name": "Beber agua", "emoji": "💧", "kind": "amount", "target": 8, "unit": "vasos", "freq": "daily", "remind": "18:00"}
)

func iso(daysAgo int) string { return fmtes.ISODay(ago(daysAgo)) }

func TestOpsHabits(t *testing.T) {
	e := newTestApp(t)
	e.op("", "habit.create", water, 401, nil)
	h := e.create("ana", water)
	want := habitDTO{ID: h.ID, Rev: h.Rev, Start: iso(0), Step: 1, WeekTotal: 7, Marks: []markDTO{},
		habitFields: habitFields{Name: "Beber agua", Emoji: "💧", Kind: "amount", Target: 8, Unit: "vasos", Freq: "daily", Remind: "18:00"}}
	if len(h.ID) != 36 || h.Rev == 0 || !reflect.DeepEqual(h, want) {
		t.Fatalf("crear: %+v", h)
	}
	if s := e.screen("ana"); s.Today != "2026-11-12" || s.From != "2026-10-30" || len(s.Habits) != 1 || !reflect.DeepEqual(s.Habits[0], h) {
		t.Fatalf("la pantalla: %+v", s)
	}
	e.op("ana", "habit.create", obj{"name": "beber  AGUA", "kind": "yes_no", "freq": "daily"}, 400, nil)

	// Va entero: sin emoji ni recordatorio, se le quitan. El domingo es el 7.
	var out habitOneOut
	edit := obj{"id": h.ID, "if_rev": h.Rev, "name": "Correr", "kind": "yes_no", "freq": "weekdays", "weekdays": []int{7, 1, 3}}
	e.op("ana", "habit.update", edit, 200, &out)
	if u := out.Habit; u.Name != "Correr" || u.Emoji != "" || u.Remind != "" || u.Target != 0 || u.Step != 0 || !slices.Equal(u.Weekdays, []int{1, 3, 7}) || u.Rev <= h.Rev || u.WeekTotal != 3 {
		t.Fatalf("cambiar: %+v", u)
	}
	if now, _ := e.svc.store.habits(t.Context(), "ana"); !slices.Equal(now[0].Freq.Days, []int{0, 1, 3}) {
		t.Fatalf("guardado: %+v", now[0])
	}
	if body := e.op("ana", "habit.update", edit, 409, nil); !strings.Contains(body, `"name":"Correr"`) {
		t.Errorf("el conflicto no dice cómo está: %s", body)
	}
	// Que salga su recordatorio no es un cambio: quien lo estaba editando no pierde lo suyo.
	id := out.Habit.ID
	list, _ := e.svc.store.habits(t.Context(), "ana")
	if ok, err := e.svc.store.claimReminder(t.Context(), "ana", list[0].ID, ago(0)); !ok || err != nil {
		t.Fatal(ok, err)
	}
	rev := out.Habit.Rev
	out = habitOneOut{}
	e.op("ana", "habit.update", obj{"id": id, "if_rev": rev, "name": "Correr", "kind": "yes_no", "freq": "weekly", "times": 3}, 200, &out)
	if u := out.Habit; u.Freq != "weekly" || u.Times != 3 || u.WeekTotal != 3 || u.Weekdays != nil {
		t.Fatalf("semanal: %+v", u)
	}

	for _, bad := range []obj{{"name": " "}, {"name": "¿?"}, {"kind": ""}, {"kind": "cantidad"}, {"kind": "amount"}, {"freq": "diaria"}, {"freq": "weekdays"},
		{"freq": "weekdays", "weekdays": []int{0, 8, -1}}, {"freq": "weekly"}, {"freq": "weekly", "times": 8}, {"emoji": "abc"}, {"remind": "25:00"}} {
		in := obj{"id": id, "name": "Leer", "kind": "yes_no", "freq": "daily"}
		for k, v := range bad {
			in[k] = v
		}
		e.op("ana", "habit.update", in, 400, nil)
		delete(in, "id")
		e.op("ana", "habit.create", in, 400, nil)
	}
	e.op("ana", "habit.update", obj{"id": noID, "name": "Leer", "kind": "yes_no", "freq": "daily"}, 404, nil)

	// Lo archivado en la web deja de salir.
	if err := e.svc.setArchived(t.Context(), "ana", list[0].ID, true); err != nil {
		t.Fatal(err)
	}
	if s := e.screen("ana"); len(s.Habits) != 0 {
		t.Fatalf("archivado: %+v", s.Habits)
	}
}

// Al crear o cambiar uno, los recordatorios se miran otra vez cuando ya está guardado.
func TestOpsWakeReminders(t *testing.T) {
	e := newTestApp(t)
	e.svc.tasks.Pass(t.Context())
	h := e.create("ana", water)
	if next := e.svc.tasks.Next(); next.After(e.c.Now()) {
		t.Fatalf("al crear no se adelantan: %v", next)
	}
	e.svc.tasks.Pass(t.Context())
	if next := e.svc.tasks.Next(); !next.Equal(at(18, 0)) {
		t.Fatalf("el siguiente: %v", next)
	}
	e.op("ana", "habit.update", obj{"id": h.ID, "name": "Agua", "kind": "yes_no", "freq": "daily", "remind": "13:00"}, 200, nil)
	if next := e.svc.tasks.Next(); next.After(e.c.Now()) {
		t.Fatalf("al cambiar no se adelantan: %v", next)
	}
}

func TestOpsMark(t *testing.T) {
	e := newTestApp(t)
	now := e.c.Now()
	h := e.create("ana", water)
	w := e.mark("ana", h.ID, iso(0), 3, now.Add(-2*time.Hour))
	if w == nil || !slices.Equal(w.Marks, []markDTO{{iso(0), 3}}) || w.Streak != 0 || w.Rev != h.Rev {
		t.Fatalf("tres vasos: %+v", w)
	}
	// Es el estado final: repetirlo no suma. Y lo que se pulsó antes no pisa lo de después,
	// aunque llegue más tarde.
	e.mark("ana", h.ID, iso(0), 8, now.Add(-time.Hour))
	e.mark("ana", h.ID, iso(0), 8, now.Add(-time.Hour))
	if w = e.mark("ana", h.ID, iso(0), 4, now.Add(-90*time.Minute)); !slices.Equal(w.Marks, []markDTO{{iso(0), 8}}) || w.Streak != 1 || w.WeekDone != 1 {
		t.Fatalf("lo tardío: %+v", w)
	}
	// Con la web en medio, lo mismo: lo suyo es de ahora.
	list, _ := e.svc.store.habits(t.Context(), "ana")
	e.post("/marcar", "ana", url.Values{"habito": {idStr(list[0].ID)}, "dia": {iso(0)}, "accion": {"sumar"}, "cantidad": {"1"}})
	if w = e.mark("ana", h.ID, iso(0), 2, now.Add(-time.Minute)); w.Marks[0].Amount != 9 {
		t.Fatalf("tras la web: %+v", w)
	}
	// Días pasados: el hábito cuenta desde el primero apuntado, y 0 la quita.
	e.mark("ana", h.ID, iso(1), 8, now)
	if w = e.mark("ana", h.ID, iso(2), 8.5, now); w.Streak != 3 || w.Best != 3 || w.Start != iso(2) || len(w.Marks) != 3 || w.Marks[0] != (markDTO{iso(2), 8.5}) {
		t.Fatalf("días pasados: %+v", w)
	}
	if w = e.mark("ana", h.ID, iso(1), 0, now); w.Streak != 1 || len(w.Marks) != 2 {
		t.Fatalf("quitar: %+v", w)
	}
	// Lo que se sale de la pantalla cuenta, pero no va.
	if w = e.mark("ana", h.ID, iso(14), 8, now); w.Start != iso(14) || len(w.Marks) != 2 {
		t.Fatalf("hace 14 días: %+v", w)
	}
	if w = e.mark("ana", h.ID, iso(13), 8, now); w.Streak != 1 || w.Best != 2 || len(w.Marks) != 3 {
		t.Fatalf("hace 13 días: %+v", w)
	}

	// En los de sí o no, cualquier cantidad es 1.
	yes := e.create("ana", meditate)
	if w = e.mark("ana", yes.ID, iso(0), 5, now); w.Marks[0].Amount != 1 || w.Streak != 1 {
		t.Fatalf("sí o no: %+v", w)
	}
	// Un reloj que va mal se acerca al límite: ni se rechaza ni manda para siempre.
	if w = e.mark("ana", yes.ID, "2031-01-01", 0, now.Add(99999*time.Hour)); len(w.Marks) != 0 {
		t.Fatalf("un día futuro es hoy: %+v", w)
	}
	e.mark("ana", yes.ID, iso(0), 1, now.Add(99999*time.Hour))
	e.c.Add(time.Minute)
	if w = e.mark("ana", yes.ID, iso(0), 0, e.c.Now()); len(w.Marks) != 0 {
		t.Fatalf("una hora futura es ahora: %+v", w)
	}
	e.mark("ana", yes.ID, iso(0), 1, time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC))
	if last, _ := e.svc.store.markedAt(t.Context(), "ana", list[0].ID+1, ago(0)); !last.Equal(at(0, 0)) {
		t.Fatalf("una hora de antes del día es su principio: %v", last)
	}
	// Sin hora, ahora.
	var out markSetOut
	if e.op("ana", "mark.set", obj{"habit_id": yes.ID, "day": iso(0), "amount": 0}, 200, &out); len(out.Habit.Marks) != 0 {
		t.Fatalf("sin hora: %+v", out.Habit)
	}

	for _, bad := range []obj{{"day": ""}, {"day": "ayer"}, {"day": "2026-13-01"}, {"day": "1970-01-01"}, {"amount": -1}, {"amount": 1e9}, {"at": "ayer"}} {
		in := obj{"habit_id": h.ID, "day": iso(0), "amount": 1}
		for k, v := range bad {
			in[k] = v
		}
		e.op("ana", "mark.set", in, 400, nil)
	}
	// Lo que ya no está no es un error.
	e.svc.store.deleteHabit(t.Context(), "ana", list[0].ID)
	for _, id := range []string{h.ID, noID, "", "x", "\x00", strings.ToUpper(yes.ID)} {
		if body := e.op("ana", "mark.set", obj{"habit_id": id, "day": iso(0), "amount": 1}, 200, nil); body != "{}" {
			t.Errorf("con el id %q: %s", id, body)
		}
	}
}

func TestOpsEntry(t *testing.T) {
	e := newTestApp(t)
	d := e.entry("ana", obj{"day": iso(1), "mood": 4, "energy": 3, "sleep_hours": 0, "note": " Paseo\r\npor el río ", "tags": []string{"#campo", "campo", "familia"}})
	if want := (entryDTO{iso(1), 4, 3, new(0.0), "Paseo\npor el río", []string{"campo", "familia"}}); d == nil || !reflect.DeepEqual(*d, want) {
		t.Fatalf("escribir: %+v", d)
	}
	if s := e.screen("ana"); len(s.Entries) != 1 || !reflect.DeepEqual(s.Entries[0], *d) {
		t.Fatalf("la pantalla: %+v", s.Entries)
	}
	// Lo que no se manda se queda, y cada cosa se puede quitar.
	if d = e.entry("ana", obj{"day": iso(1), "mood": 2}); d.Mood != 2 || d.Energy != 3 || d.SleepHours == nil || d.Note == "" || len(d.Tags) != 2 {
		t.Fatalf("solo el ánimo: %+v", d)
	}
	if d = e.entry("ana", obj{"day": iso(1), "energy": 0, "sleep_hours": -1, "tags": []string{}}); d.Mood != 2 || d.Energy != 0 || d.SleepHours != nil || d.Note == "" || d.Tags != nil {
		t.Fatalf("quitar: %+v", d)
	}

	// La nota: sobre la que se vio, la cambia; si ya es otra, van las dos. Repetirlo no la dobla.
	note := func(was, text, want string) {
		t.Helper()
		for range 2 {
			got := ""
			if d := e.entry("ana", obj{"day": iso(0), "note": text, "note_was": was}); d != nil {
				got = d.Note
			}
			if got != want {
				t.Fatalf("%q sobre %q: queda %q, y no %q", text, was, got, want)
			}
		}
	}
	note("", "Buen día", "Buen día")
	note("Buen día", "Buen día de campo", "Buen día de campo")
	note("", "campo", "Buen día de campo\n\ncampo")
	note("otra", "", "Buen día de campo\n\ncampo")
	note("Buen día de campo\n\ncampo", "", "")
	// Lo pegado de otro sitio puede traer \r\n, y se guarda sin ellos: sigue siendo la misma nota.
	note("", "Uno\r\ndos", "Uno\ndos")
	note("Uno\r\ndos", "Uno\r\ndos y tres", "Uno\ndos y tres")
	note("Uno\ndos y tres", "", "")
	if s := e.screen("ana"); len(s.Entries) != 1 {
		t.Fatalf("un día vacío no va: %+v", s.Entries)
	}

	for _, bad := range []obj{{"day": "ayer"}, {"day": ""}, {"mood": 6}, {"mood": -1}, {"energy": 6}, {"sleep_hours": 25}, {"sleep_hours": -2},
		{"note": strings.Repeat("a", maxNote+1)}, {"tags": strings.Split("abcdefghijk", "")}} {
		in := obj{"day": iso(1)}
		for k, v := range bad {
			in[k] = v
		}
		e.op("ana", "entry.set", in, 400, nil)
	}
	// Un día futuro es hoy; lo de hace mucho se guarda, pero no va en la pantalla.
	if d = e.entry("ana", obj{"day": "2031-01-01", "mood": 5}); d.Day != iso(0) {
		t.Fatalf("un día futuro: %+v", d)
	}
	e.entry("ana", obj{"day": iso(14), "mood": 1})
	e.entry("ana", obj{"day": iso(13), "mood": 1})
	if s := e.screen("ana"); len(s.Entries) != 3 || s.Entries[0].Day != iso(13) || s.Entries[2].Day != iso(0) {
		t.Fatalf("los días de la pantalla: %+v", s.Entries)
	}
}

// Repetir una petición con su clave, porque se perdió la respuesta, no la hace otra vez.
func TestOpsRepeat(t *testing.T) {
	e := newTestApp(t)
	key := []string{"Idempotency-Key", "prueba-0123456789"}
	first := e.op("ana", "habit.create", water, 200, nil, key...)
	if again := e.op("ana", "habit.create", water, 200, nil, key...); again != first {
		t.Fatalf("repetida: %s y %s", first, again)
	}
	e.op("ana", "habit.create", meditate, 422, nil, key...)
	if s := e.screen("ana"); len(s.Habits) != 1 {
		t.Fatalf("hay %d", len(s.Habits))
	}
	e.op("luis", "habit.create", meditate, 200, nil, key...)
	// Una marca vieja que se repite contesta lo de entonces, y no deshace lo de después.
	id, key := e.screen("ana").Habits[0].ID, []string{"Idempotency-Key", "prueba-9876543210"}
	three := obj{"habit_id": id, "day": iso(0), "amount": 3}
	first = e.op("ana", "mark.set", three, 200, nil, key...)
	e.mark("ana", id, iso(0), 5, e.c.Now())
	if again := e.op("ana", "mark.set", three, 200, nil, key...); again != first {
		t.Fatalf("repetida: %s y %s", first, again)
	}
	if got := e.screen("ana").Habits[0].Marks[0].Amount; got != 5 {
		t.Fatalf("queda en %v", got)
	}
	entry := []string{"Idempotency-Key", "prueba-diario-12345"}
	first = e.op("ana", "entry.set", obj{"day": iso(0), "note": "Uno"}, 200, nil, entry...)
	e.entry("ana", obj{"day": iso(0), "note": "Dos", "note_was": "Uno"})
	if again := e.op("ana", "entry.set", obj{"day": iso(0), "note": "Uno"}, 200, nil, entry...); again != first || e.screen("ana").Entries[0].Note != "Dos" {
		t.Fatalf("el diario se repite: %s", again)
	}
}

// Lo de otra persona no se ve ni se toca, por ningún lado.
func TestOpsForeign(t *testing.T) {
	e := newTestApp(t)
	id := e.create("ana", water).ID
	e.mark("ana", id, iso(0), 3, e.c.Now())
	e.entry("ana", obj{"day": iso(0), "mood": 4, "note": "Paseo"})
	before := e.op("ana", "today.get", obj{}, 200, nil)
	edit := func(id string) string {
		body := e.op("luis", "habit.update", obj{"id": id, "name": "x", "kind": "yes_no", "freq": "daily"}, 404, nil)
		return body[:strings.Index(body, "request_id")]
	}
	if edit(id) != edit(noID) {
		t.Error("lo ajeno no se dice igual que lo que no existe")
	}
	if body := e.op("luis", "mark.set", obj{"habit_id": id, "day": iso(0), "amount": 8}, 200, nil); body != "{}" {
		t.Errorf("luis marca lo de ana: %s", body)
	}
	e.entry("luis", obj{"day": iso(0), "mood": 1})
	if after := e.op("ana", "today.get", obj{}, 200, nil); after != before {
		t.Errorf("luis ha tocado lo de ana: %s", after)
	}
	if s := e.screen("luis"); len(s.Habits) != 0 || len(s.Entries) != 1 || s.Entries[0].Note != "" || s.Entries[0].Mood != 1 {
		t.Errorf("luis ve lo de ana: %+v", s)
	}
}

// El ETag cambia con todo lo que sale en la pantalla, lo escriba quien lo escriba, y con el día.
func TestOpsETag(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	ask := func(tag string) (int, string) {
		code, h, _ := apptest.API(t, e.url, "ana", "today.get", obj{}, "If-None-Match", tag)
		return code, h.Get("ETag")
	}
	_, tag := ask("")
	id := e.create("ana", water).ID
	list, _ := e.svc.store.habits(ctx, "ana")
	sess := apptest.Session(t, e.env.MCP, "ana")
	for i, change := range []func(){
		func() {},
		func() { e.mark("ana", id, iso(0), 3, e.c.Now()) },
		func() { e.mark("ana", id, iso(0), 0, e.c.Now()) },
		func() { e.svc.setAmount(ctx, "ana", list[0], ago(1), 2, "web") },
		func() { apptest.Call(t, sess, "habitos_marcar", obj{"nombre": "agua", "cantidad": 2}, nil) },
		func() { apptest.Call(t, sess, "diario_apuntar", obj{"nota": "algo"}, nil) },
		func() { e.svc.store.deleteEntry(ctx, "ana", ago(0)) },
		func() { e.svc.setArchived(ctx, "ana", list[0].ID, true) },
		func() { e.c.Add(24 * time.Hour) },
	} {
		change()
		code, now := ask(tag)
		if code != 200 || now == tag {
			t.Fatalf("cambio %d: %d con el mismo ETag", i, code)
		}
		if code, _ = ask(now); code != 304 {
			t.Fatalf("cambio %d, sin cambiar nada más: %d", i, code)
		}
		tag = now
	}
}

// Todo lo que escribe toma antes que nada el cerrojo del motor: el de los disparadores, que
// llega con la fila ya cogida, puede acabar en dos que se esperan una a la otra.
func TestOneLock(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	h, err := e.svc.createHabit(ctx, "ana", habitInput{Name: "Leer"})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		name  string
		write func() error
	}{
		{"crear", func() error { _, err := e.svc.createHabit(ctx, "ana", habitInput{Name: "Correr"}); return err }},
		{"cambiar", func() error { _, err := e.svc.editHabit(ctx, "ana", h.ID, habitInput{Name: "Leer más"}); return err }},
		{"archivar", func() error { return e.svc.setArchived(ctx, "ana", h.ID, false) }},
		{"marcar", func() error { return e.svc.setAmount(ctx, "ana", h, ago(0), 1, "web") }},
		{"diario", func() error { return e.svc.saveEntry(ctx, "ana", ago(0), entryData{Mood: 3}) }},
		{"borrar el día", func() error { return e.svc.store.deleteEntry(ctx, "ana", ago(0)) }},
		{"operación", func() error {
			if code, _, body := apptest.API(t, e.url, "ana", "entry.set", obj{"day": iso(0), "mood": 2}); code != 200 {
				return errors.New(body)
			}
			return nil
		}},
		{"borrar", func() error { return e.svc.store.deleteHabit(ctx, "ana", h.ID) }},
	} {
		t.Run(x.name, func(t *testing.T) {
			done := make(chan error, 1)
			var waiting, rows int
			err := e.svc.reg.Write(ctx, "ana", func(_ context.Context, tx pgx.Tx) error {
				go func() { done <- x.write() }()
				for waiting == 0 { // con el plazo del test
					if err := tx.QueryRow(ctx, `SELECT count(DISTINCT w.pid), count(r.relation) FROM pg_locks h
						JOIN pg_locks w ON w.locktype = 'advisory' AND NOT w.granted AND (w.classid, w.objid, w.objsubid) = (h.classid, h.objid, h.objsubid)
						LEFT JOIN pg_locks r ON r.pid = w.pid AND r.mode = 'RowExclusiveLock'
							AND r.relation IN ('habits'::regclass, 'checkins'::regclass, 'journal'::regclass)
						WHERE h.locktype = 'advisory' AND h.granted AND h.pid = pg_backend_pid()`).Scan(&waiting, &rows); err != nil {
						return err
					}
					select {
					case err := <-done:
						return fmt.Errorf("ha escrito sin esperar: %v", err)
					default:
					}
				}
				return nil
			})
			if err != nil || rows != 0 {
				t.Fatalf("filas cogidas antes del cerrojo: %d, %v", rows, err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Talia añade a lo que ya hay: lo que se escriba en el móvil mientras tanto no se pierde.
func TestEntryFromBoth(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	sess := apptest.Session(t, e.env.MCP, "ana")
	done := make(chan string, 1)
	err := e.svc.reg.Write(ctx, "ana", func(_ context.Context, tx pgx.Tx) error {
		go func() { done <- apptest.Call(t, sess, "diario_apuntar", obj{"nota": "Lo de Talia", "energia": 2}, nil) }()
		for waiting := false; !waiting; { // con el plazo del test
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks h
				JOIN pg_locks w ON w.locktype = 'advisory' AND NOT w.granted AND (w.classid, w.objid, w.objsubid) = (h.classid, h.objid, h.objsubid)
				WHERE h.locktype = 'advisory' AND h.granted AND h.pid = pg_backend_pid())`).Scan(&waiting); err != nil {
				return err
			}
		}
		return store{db: tx, box: e.env.Box}.saveEntry(ctx, "ana", ago(0), entryData{Mood: 4, Note: "Lo del móvil"}, e.c.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if d := e.screen("ana").Entries[0]; d.Mood != 4 || d.Energy != 2 || d.Note != "Lo del móvil\nLo de Talia" {
		t.Fatalf("queda %+v", d)
	}
}

func TestOpsPrivacy(t *testing.T) {
	e := newTestApp(t)
	id := e.create("ana", water).ID
	e.mark("ana", id, iso(0), 8, e.c.Now())
	e.entry("ana", obj{"day": iso(0), "mood": 4, "note": "Paseo secreto", "tags": []string{"familia"}})
	e.op("ana", "entry.set", obj{"day": iso(0), "note": "Paseo secreto " + strings.Repeat("a", maxNote)}, 400, nil)
	words := []string{"Beber", "agua", "vasos", "18:00", "Paseo", "secreto", "familia", "amount", "mood"}
	for _, table := range []string{"habits", "checkins", "journal", "changes", "idempotency"} {
		apptest.NoPlain(t, e.env.DB, table, words...)
	}
	for _, w := range words {
		if strings.Contains(e.logs.String(), w) {
			t.Errorf("en el log sale %q", w)
		}
	}
	// El motor tira lo caducado, con su tarea.
	e.c.Add(40 * 24 * time.Hour)
	e.svc.tasks.Pass(t.Context())
	var n int
	if err := e.env.DB.QueryRow(t.Context(), `SELECT count(*) FROM idempotency`).Scan(&n); err != nil || n != 0 {
		t.Errorf("quedan %d respuestas guardadas: %v", n, err)
	}
}

// Una base de la versión anterior, con datos, pasa a la 003 y no cambia nada de lo que había; y
// el SQL de aquella versión sigue valiendo, que el updater puede volver a ella.
func TestMigrateOperations(t *testing.T) {
	ctx := t.Context()
	name, pool := dbtest.Schema(t)
	old := fstest.MapFS{}
	for _, f := range []string{"migrations/001_habitos.sql", "migrations/002_avisos_hechos.sql"} {
		b, err := migrations.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		old[f] = &fstest.MapFile{Data: b}
	}
	if err := db.Migrate(ctx, pool, name, old, "migrations"); err != nil {
		t.Fatal(err)
	}
	box, err := seal.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	st := store{db: pool, box: box}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	sealed := func(what string, v any) []byte { b, _ := box.SealJSON(what, v); return b }
	// Lo que escribe la versión anterior, tal como lo escribe.
	insert := func(owner, name string) (id int64) {
		t.Helper()
		d := habitData{Name: name, Kind: kindYesNo, Freq: freq{Kind: freqDaily}}
		if err := pool.QueryRow(ctx, `INSERT INTO habits (owner, name_token, created_at, sealed) VALUES ($1, $2, $3, $4) RETURNING id`,
			owner, st.nameToken(name), testNow(), sealed(sealHabit, d)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mark := func(id int64, day string) {
		t.Helper()
		exec(`INSERT INTO checkins (habit_id, owner, day, updated_at, sealed) VALUES ($1, $2, $3, now(), $4)
			ON CONFLICT (habit_id, day) DO UPDATE SET updated_at = excluded.updated_at, sealed = excluded.sealed`, id, "ana", day, sealed(sealCheckin, checkinData{Amount: 1}))
	}
	write := func(day string, mood int) {
		t.Helper()
		exec(`INSERT INTO journal (owner, day, updated_at, sealed) VALUES ($1, $2, $3, $4)
			ON CONFLICT (owner, day) DO UPDATE SET updated_at = excluded.updated_at, sealed = excluded.sealed`, "ana", day, testNow(), sealed(sealEntry, entryData{Mood: mood}))
	}
	med := insert("ana", "Meditar")
	insert("luis", "Correr")
	mark(med, iso(1))
	write(iso(1), 4)
	texts := func(sql string) []string {
		t.Helper()
		rows, _ := pool.Query(ctx, sql)
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	dump := func() []string {
		return texts(`SELECT concat_ws('|', id, owner, name_token, archived, created_at, reminded_on, encode(sealed, 'hex')) FROM habits
			UNION ALL SELECT concat_ws('|', habit_id, owner, day, updated_at, encode(sealed, 'hex')) FROM checkins
			UNION ALL SELECT concat_ws('|', owner, day, updated_at, encode(sealed, 'hex')) FROM journal ORDER BY 1`)
	}
	before := dump()
	if err := db.Migrate(ctx, pool, name, migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	if after := dump(); len(after) != 4 || !slices.Equal(after, before) {
		t.Fatalf("la migración ha cambiado lo que había:\n%q\n%q", before, after)
	}
	// check: cada fila tiene su línea en changes, con su rev; y las borradas, su lápida.
	check := func(when, dead string) {
		t.Helper()
		if bad := texts(`SELECT concat_ws(' ', x.entity, x.uid, x.rev) FROM (SELECT 'habit' entity, owner, uid, rev FROM habits
			UNION ALL SELECT 'mark', owner, uid, rev FROM checkins UNION ALL SELECT 'entry', owner, uid, rev FROM journal) x
			LEFT JOIN changes c ON (c.owner, c.entity, c.entity_id, c.seq) = (x.owner, x.entity, x.uid, x.rev) AND NOT c.deleted
			WHERE c.seq IS NULL OR x.rev = 0`); len(bad) != 0 {
			t.Fatalf("%s: sin su línea: %q", when, bad)
		}
		if got := strings.Join(texts(`SELECT entity FROM changes WHERE deleted ORDER BY seq`), " "); got != dead {
			t.Fatalf("%s: lápidas de %q, y no de %q", when, got, dead)
		}
	}
	check("al migrar", "")
	seq := func() string {
		return texts(`SELECT coalesce(max(seq), 0)::text FROM changes`)[0]
	}
	run := insert("ana", "Correr")
	mark(run, iso(0))
	mark(run, iso(0))
	write(iso(1), 2)
	exec(`UPDATE habits SET archived = $3 WHERE owner = $1 AND id = $2`, "ana", run, true)
	check("con lo de antes", "")
	last := seq()
	exec(`UPDATE habits SET reminded_on = $3 WHERE owner = $1 AND id = $2`, "ana", run, iso(0))
	if seq() != last {
		t.Error("haber avisado cuenta como un cambio")
	}
	exec(`DELETE FROM journal WHERE owner = $1 AND day = $2`, "ana", iso(1))
	exec(`DELETE FROM habits WHERE owner = $1 AND id = $2`, "ana", run)
	check("tras borrar", "entry habit mark")
	list, err := st.habits(ctx, "ana")
	if err != nil || len(list) != 1 || list[0].Name != "Meditar" || len(list[0].UID) != 36 {
		t.Fatalf("%+v %v", list, err)
	}
}

var uuids = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f-]{21}`)

// Los ejemplos que leen también los tests de la app de Android: hábitos y notas inventados.
func TestFixtures(t *testing.T) {
	e := newTestApp(t)
	// Los ids salen al azar: en los ejemplos, por el orden en que aparecen, y siempre el mismo.
	var seen []string
	fix := func(name, body string) {
		t.Helper()
		body = uuids.ReplaceAllStringFunc(body, func(id string) string {
			if !slices.Contains(seen, id) {
				seen = append(seen, id)
			}
			return fmt.Sprintf("019b5a60-0000-7000-8000-%012d", slices.Index(seen, id)+1)
		})
		apptest.Fixture(t, "habitos", name, []byte(body))
	}
	fix("today.get-vacia", e.op("ana", "today.get", obj{}, 200, nil))

	e.c.Set(testNow().Add(-20 * 24 * time.Hour))
	fix("habit.create", e.op("ana", "habit.create", water, 200, nil))
	med := e.create("ana", meditate).ID
	run := e.create("ana", obj{"name": "Correr", "emoji": "🏃", "kind": "yes_no", "freq": "weekly", "times": 3}).ID
	e.create("ana", obj{"name": "Repasar inglés", "kind": "yes_no", "freq": "weekdays", "weekdays": []int{1, 3, 5}})
	long := e.create("ana", obj{"name": "Leer un libro que no sea del trabajo antes de dormir, sin mir", "kind": "amount", "target": 22.5, "unit": "páginas del capítulo", "freq": "daily"}).ID
	e.c.Set(testNow())
	h := e.screen("ana").Habits[0]
	for n := range 13 {
		day, tap := iso(n+1), testNow()
		e.mark("ana", med, day, 1, tap)
		if n%2 == 0 {
			e.mark("ana", run, day, 1, tap)
		}
		e.mark("ana", h.ID, day, float64(5+n%4), tap)
	}
	e.mark("ana", long, iso(1), 7.5, testNow())
	fix("mark.set", e.op("ana", "mark.set", obj{"habit_id": h.ID, "day": iso(0), "amount": 3, "at": testNow()}, 200, nil))
	fix("mark.set-borrado", e.op("ana", "mark.set", obj{"habit_id": noID, "day": iso(0), "amount": 1, "at": testNow()}, 200, nil))
	fix("habit.update", e.op("ana", "habit.update", obj{"id": h.ID, "if_rev": h.Rev, "name": "Beber agua", "emoji": "💧", "kind": "amount", "target": 6, "unit": "vasos", "freq": "daily"}, 200, nil))
	code, _, body := apptest.API(t, e.url, "ana", "habit.update", obj{"id": h.ID, "if_rev": h.Rev, "name": "Agua", "kind": "yes_no", "freq": "daily"})
	if code != 409 {
		t.Fatalf("%d %s", code, body)
	}
	fix("habit.update-conflicto", regexp.MustCompile(`"request_id":"[^"]*"`).ReplaceAllString(body, `"request_id":"ejemplo-1234"`))
	e.entry("ana", obj{"day": iso(2), "mood": 2})
	e.entry("ana", obj{"day": iso(1), "energy": 5, "sleep_hours": 7.5, "note": "Comida en el campo.\n\nPor la tarde llovió, y aun así salimos a andar.\n" + strings.Repeat("Una línea larga para ver cómo se corta en la pantalla. ", 6), "tags": []string{"campo", "familia"}})
	fix("entry.set", e.op("ana", "entry.set", obj{"day": iso(0), "mood": 4, "energy": 3, "sleep_hours": 6, "note": "Mañana tranquila", "tags": []string{"casa"}}, 200, nil))
	fix("entry.set-vacio", e.op("ana", "entry.set", obj{"day": iso(3), "mood": 0}, 200, nil))
	fix("today.get", e.op("ana", "today.get", obj{}, 200, nil))
}
