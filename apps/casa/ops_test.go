package casa

import (
	"context"
	"encoding/json"
	"io/fs"
	"path"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

// Sin apptest.Contract: necesita un task.create, y las tareas se crean en la web. Lo que mira
// (lo de otra persona, repetir, el ETag, changes, nada en claro) está aquí.

type obj = map[string]any

// api llama a una operación como el móvil. want es el estado que se espera.
func (e *testApp) api(user, op string, in, out any, want int, header ...string) string {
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

func (e *testApp) today(user string) (out todayOut) {
	e.t.Helper()
	e.api(user, "today.get", obj{}, &out, 200)
	return out
}

func (e *testApp) task(user string, in taskInput) task {
	e.t.Helper()
	t, err := e.svc.addTask(e.t.Context(), user, in)
	if err == nil {
		t, err = e.svc.store.task(e.t.Context(), user, t.ID)
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return t
}

func (e *testApp) prices(day string, ps ...float64) {
	e.t.Helper()
	var hs []hourPrice
	for i, p := range ps {
		hs = append(hs, hourPrice{T: midnight(day0(day)).Add(time.Duration(i) * time.Hour).UTC(), P: p})
	}
	if err := e.svc.store.savePrices(e.t.Context(), day0(day), e.c.Now(), hs); err != nil {
		e.t.Fatal(err)
	}
}

// Los precios que faltan no hacen esperar: sale lo que hay y se piden después.
func TestTodayDoesNotWait(t *testing.T) {
	e := newTestApp(t)
	e.f.mu.Lock() // Red Eléctrica no contesta
	start := time.Now()
	got := e.today("ana")
	waited := time.Since(start)
	e.f.mu.Unlock()
	if waited >= askWait {
		t.Errorf("ha esperado %v", waited)
	}
	if len(got.Days) != 0 || len(got.Tasks) != 0 || len(got.Meters) != 3 || got.Meters[0].Last != nil {
		t.Fatalf("sin nada: %+v", got)
	}
	for end := time.Now().Add(10 * time.Second); len(e.today("ana").Days) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("los precios no llegan")
		}
	}
	day := e.today("ana").Days[0]
	if n := e.f.count(); n != 1 {
		t.Errorf("%d peticiones a Red Eléctrica", n)
	}
	if day.Day != "2026-11-09" || len(day.Hours) != 24 || day.Hours[14] != (hourDTO{"2026-11-09T14:00:00+01:00", 0.087, "cheap"}) ||
		day.Best[0] != (blockDTO{"2026-11-09T13:00:00+01:00", "2026-11-09T16:00:00+01:00", 0.135}) {
		t.Errorf("hoy: %+v", day)
	}
}

// Un precio negativo que se queda en nada al redondear es un cero, y no un «-0».
func TestTodayNoMinusZero(t *testing.T) {
	e := newTestApp(t)
	e.prices("2026-11-09", append([]float64{-0.0004, -0.0004, -0.0004}, tomorrowPrices[3:]...)...)
	if body := e.api("ana", "today.get", obj{}, nil, 200); strings.Contains(body, `"eur_kwh":-0`) || strings.Count(body, `"eur_kwh":0,`) != 3 {
		t.Errorf("sale así: %s", body)
	}
}

// El primer tramo cuya primera hora no ha acabado es, a cualquier hora, el que enseña la web.
func TestBestFrom(t *testing.T) {
	flat := make([]float64, 24)
	for _, ps := range [][]float64{tomorrowPrices, flat, {0.3, 0.1, 0.1, 0.1, 0.3, 0.1, 0.1, 0.1, 0.05, 0.2}} {
		d := dayPrices{Day: day0("2026-11-10")}
		for i, p := range ps {
			d.Hours = append(d.Hours, hourPrice{T: midnight(d.Day).Add(time.Duration(i) * time.Hour), P: p})
		}
		list := bestFrom(d.Hours)
		for i := range ps {
			now := d.Hours[i].T.Add(59 * time.Minute)
			want, got := analyze(d, now).Rest3, block{}
			for _, b := range list {
				if b.Start.Add(time.Hour).After(now) {
					got = b
					break
				}
			}
			if got.Start != want.Start || got.N != want.N {
				t.Errorf("a las %s: %s, y la web dice %s", hhmm(now), got.label(), want.label())
			}
		}
	}
	if bestFrom(nil) != nil {
		t.Error("sin precios hay tramos")
	}
}

func TestTaskDone(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	x := e.task("ana", taskInput{Name: "Purgar los radiadores", Every: 3, Unit: unitMonths, Last: day0("2026-08-01"), Note: "con un cubo"})
	got := e.today("ana").Tasks
	if len(got) != 1 || got[0] != (taskDTO{x.UID, x.Rev, "Purgar los radiadores", 3, "months", "2026-08-01", "2026-11-01", 9, "con un cubo"}) {
		t.Fatalf("lista: %+v", got)
	}

	done := func(id, day string) *taskDTO {
		t.Helper()
		var out taskDoneOut
		e.api("ana", "task.done", obj{"id": id, "day": day}, &out, 200)
		return out.Task
	}
	// Hecha el 7 y mandada el 9: cuenta el 7.
	if d := done(x.UID, "2026-11-07"); d == nil || d.Last != "2026-11-07" || d.Due != "2027-02-07" || d.Rev <= x.Rev {
		t.Fatalf("hecha: %+v", d)
	}
	// Un día anterior llega tarde: al historial, y la próxima no se mueve.
	if d := done(x.UID, "2026-10-01"); d.Last != "2026-11-07" || d.Due != "2027-02-07" {
		t.Errorf("anterior: %+v", d)
	}
	// Un móvil con el reloj adelantado o atrasado.
	if d := done(x.UID, "2027-05-01"); d.Last != "2026-11-09" || d.Due != "2027-02-09" {
		t.Errorf("futura: %+v", d)
	}
	if d := done(x.UID, "1970-01-01"); d.Last != "2026-11-09" {
		t.Errorf("de otro siglo: %+v", d)
	}
	now, _ := e.svc.store.task(ctx, "ana", x.ID)
	if len(now.Done) != 5 {
		t.Errorf("historial: %v", now.Done)
	}
	if body := e.api("ana", "task.done", obj{"id": x.UID, "day": "ayer"}, nil, 400); !strings.Contains(body, `"field":"day"`) {
		t.Errorf("fecha rara: %s", body)
	}
	e.api("ana", "task.done", obj{"id": x.UID}, nil, 400) // sin fecha no se sabe cuál

	// La de otra persona y la que ya no está contestan lo mismo, y no se toca nada.
	before := now.Rev
	for _, id := range []string{x.UID, "019b0000-0000-7000-8000-00000000abcd"} {
		if body := e.api("luis", "task.done", obj{"id": id, "day": "2026-11-09"}, nil, 200); body != `{}` {
			t.Errorf("luis, %s: %s", id, body)
		}
	}
	if now, _ = e.svc.store.task(ctx, "ana", x.ID); now.Rev != before {
		t.Error("luis ha tocado lo de ana")
	}
	if l := e.today("luis"); len(l.Tasks) != 0 {
		t.Errorf("luis ve lo de ana: %+v", l)
	}
	if err := e.svc.deleteTask(ctx, "ana", x.ID); err != nil {
		t.Fatal(err)
	}
	if d := done(x.UID, "2026-11-09"); d != nil {
		t.Errorf("borrada: %+v", d)
	}
}

func TestReadingSet(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	set := func(user, meter, day string, v float64) meterDTO {
		t.Helper()
		var out readingSetOut
		e.api(user, "reading.set", obj{"meter": meter, "day": day, "value": v}, &out, 200)
		return out.Meter
	}
	if m := set("ana", "water", "2026-10-10", 300.5); m.Meter != "water" || m.Unit != "m³" || *m.Last != (lastDTO{"2026-10-10", 300.5}) || m.Used != nil {
		t.Fatalf("la primera: %+v", m)
	}
	if m := set("ana", "water", "2026-12-01", 309.5); *m.Last != (lastDTO{"2026-11-09", 309.5}) || *m.Used != (usedDTO{"2026-10-10", "2026-11-09", 9, 0.3}) {
		t.Fatalf("con fecha futura: %+v %+v", m.Last, m.Used)
	}
	// Una más antigua que llega tarde no pasa por la última.
	if m := set("ana", "water", "2026-10-20", 303); m.Last.Day != "2026-11-09" {
		t.Errorf("tarde: %+v", m.Last)
	}
	if m := set("ana", "electricity", "1970-01-01", 5); m.Last.Day != "2021-11-09" {
		t.Errorf("de otro siglo: %+v", m.Last)
	}
	// Corregir la de un día no borra la nota que se le puso en la web.
	if _, _, err := e.svc.addReading(ctx, "ana", readingInput{Meter: meterGas, Day: day0("2026-11-08"), Value: 98.7, Note: "la de la factura"}); err != nil {
		t.Fatal(err)
	}
	set("ana", "gas", "2026-11-08", 89.7)
	list, _ := e.svc.store.readings(ctx, "ana")
	var gas []reading
	for _, r := range list {
		if r.Meter == meterGas {
			gas = append(gas, r)
		}
	}
	if len(gas) != 1 || gas[0].Value != 89.7 || gas[0].Note != "la de la factura" {
		t.Errorf("corregida: %+v", gas)
	}
	// Con lo que se ha visto, una que no se conocía no se pisa.
	seen := func(want int, v float64, old ...float64) string {
		return e.api("ana", "reading.set", obj{"meter": "gas", "day": "2026-11-08", "value": v, "seen": append([]float64{}, old...)}, nil, want)
	}
	if body := seen(409, 90); !strings.Contains(body, `"current":{"day":"2026-11-08","value":89.7}`) {
		t.Errorf("no dice cuál hay: %s", body)
	}
	seen(409, 90, 98.7)
	seen(200, 89.7) // la misma
	seen(200, 90, 98.7, 89.7)
	if m := e.today("ana").Meters; len(m[1].Readings) != 3 || m[1].Readings[1] != (lastDTO{"2026-10-20", 303}) || m[2].Readings[0].Value != 90 {
		t.Errorf("las últimas: %+v", m)
	}
	for field, bad := range map[string]obj{
		`"field":"meter"`: {"meter": "luz", "day": "2026-11-09", "value": 1},
		`"field":"day"`:   {"meter": "gas", "day": "9/11", "value": 1},
		"número positivo": {"meter": "gas", "day": "2026-11-09", "value": -1},
	} {
		if body := e.api("ana", "reading.set", bad, nil, 400); !strings.Contains(body, field) {
			t.Errorf("%v: %s", bad, body)
		}
	}
	for _, m := range e.today("luis").Meters {
		if m.Last != nil {
			t.Errorf("luis ve lo de ana: %+v", m)
		}
	}
	// El gas, en la unidad que eligió cada uno, sin nada en changes que lo diga.
	if err := e.svc.store.saveSettings(ctx, "luis", settingsData{GasUnit: "kWh"}); err != nil {
		t.Fatal(err)
	}
	if u := e.today("luis").Meters[2].Unit; u != "kWh" {
		t.Errorf("unidad: %s", u)
	}
}

// Repetir con la misma clave contesta lo mismo sin hacerlo otra vez, y nada queda en claro.
func TestRepeatAndPrivacy(t *testing.T) {
	e := newTestApp(t)
	x := e.task("ana", taskInput{Name: "Purgar los radiadores", Every: 1, Unit: unitWeeks, Note: "con un cubo"})
	const key = "prueba-0123456789abcdef"
	done := obj{"id": x.UID, "day": "2026-11-09"}
	first := e.api("ana", "task.done", done, nil, 200, "Idempotency-Key", key)
	rev := e.today("ana").Tasks[0].Rev
	if again := e.api("ana", "task.done", done, nil, 200, "Idempotency-Key", key); again != first || e.today("ana").Tasks[0].Rev != rev {
		t.Errorf("se hace otra vez: %s", again)
	}
	e.api("ana", "task.done", obj{"id": x.UID, "day": "2026-11-08"}, nil, 422, "Idempotency-Key", key)
	e.api("ana", "reading.set", obj{"meter": "water", "day": "2026-11-09", "value": 4321.5}, nil, 200)
	for _, op := range []string{"today.get", "task.done", "reading.set"} {
		e.api("", op, obj{}, nil, 401)
	}
	for _, table := range []string{"tasks", "readings", "idempotency", "changes"} {
		apptest.NoPlain(t, e.env.DB, table, "radiadores", "cubo", "4321", "water", "agua", "2026-02-01")
	}
	for _, s := range []string{"radiadores", "4321", "ana"} {
		if strings.Contains(e.logs.String(), s) {
			t.Errorf("el registro lleva %q", s)
		}
	}
	// A los 30 días la respuesta guardada se tira.
	e.c.Add(31 * 24 * time.Hour)
	e.svc.clean(t.Context())
	var n int
	if e.env.DB.QueryRow(t.Context(), `SELECT count(*) FROM idempotency`).Scan(&n); n != 0 {
		t.Errorf("quedan %d respuestas", n)
	}
}

// changes cuenta lo que escriben la web, las tools y la tarea de los avisos.
func TestChanges(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	since := ""
	next := func() (op string, d taskDTO) {
		t.Helper()
		var out struct {
			Changes []struct {
				Op   string
				Data taskDTO
			}
			Next string
		}
		e.api("ana", "changes", obj{"since": since}, &out, 200)
		since = out.Next
		if len(out.Changes) != 1 {
			t.Fatalf("cambios: %+v", out.Changes)
		}
		return out.Changes[0].Op, out.Changes[0].Data
	}
	e.post("/mantenimiento/nueva", "ana", map[string][]string{"nombre": {"Regar"}, "cada": {"2"}, "unidad": {"dias"}, "proxima": {"2026-11-10"}})
	if _, d := next(); d.Name != "Regar" || d != e.today("ana").Tasks[0] {
		t.Errorf("desde la web: %+v", d)
	}
	e.c.Set(at("2026-11-10", 9, 5))
	if n, err := e.svc.checkTasks(ctx); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	next()
	apptest.Call(t, apptest.Session(t, e.env.MCP, "ana"), "casa_mantenimiento_hecho", obj{"tarea": "regar"}, nil)
	if _, d := next(); d.Last != "2026-11-10" {
		t.Errorf("desde la tool: %+v", d)
	}
	list, _ := e.svc.store.tasks(ctx, "ana")
	if code, _, _ := e.post("/tarea/"+idStr(list[0].ID)+"/borrar", "ana", map[string][]string{"confirmar": {"1"}}); code != 303 {
		t.Fatal(code)
	}
	if op, _ := next(); op != "delete" {
		t.Errorf("borrada: %s", op)
	}
}

// Los precios y las lecturas no salen en changes, y aun así el ETag cambia con ellos.
func TestTodayETag(t *testing.T) {
	e := newTestApp(t)
	e.svc.lastFetch = e.c.Now()
	tag := ""
	look := func(want int, when string) {
		t.Helper()
		code, h, body := apptest.API(t, e.url, "ana", "today.get", obj{}, "If-None-Match", tag)
		if code != want {
			t.Errorf("%s: %d, y no %d: %s", when, code, want, body)
		}
		tag = h.Get("ETag")
	}
	look(200, "la primera vez")
	look(304, "sin cambios")
	e.prices("2026-11-10", tomorrowPrices...)
	look(200, "con los precios de mañana")
	e.api("ana", "reading.set", obj{"meter": "gas", "day": "2026-11-09", "value": 1}, nil, 200)
	look(200, "con una lectura")
	e.api("luis", "reading.set", obj{"meter": "gas", "day": "2026-11-09", "value": 2}, nil, 200)
	look(304, "con lo de otra persona")
}

// Dos sitios dan por hecha la misma tarea a la vez: no se pierde ninguna de las veces.
func TestDoneTogether(t *testing.T) {
	e := newTestApp(t)
	x := e.task("ana", taskInput{Name: "Regar", Every: 1, Unit: unitDays})
	var wg sync.WaitGroup
	for i := range 8 {
		day := day0("2026-11-01").AddDate(0, 0, i)
		wg.Go(func() {
			var err error
			if i%2 == 0 {
				_, err = e.svc.markDone(context.Background(), "ana", x.ID, day)
			} else if code, _, body := apptest.API(t, e.url, "ana", "task.done", obj{"id": x.UID, "day": day.Format(time.DateOnly)}); code != 200 {
				t.Errorf("%d %s", code, body)
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got, _ := e.svc.store.task(t.Context(), "ana", x.ID); len(got.Done) != 8 || !got.Last.Equal(day0("2026-11-08")) {
		t.Errorf("quedan %d veces: %v", len(got.Done), got.Done)
	}
}

// Lo que hay al actualizar sigue igual y entra en changes, y la versión anterior puede seguir
// escribiendo encima.
func TestOpsMigration(t *testing.T) {
	ctx := t.Context()
	schema, pool := dbtest.Schema(t)
	box, _ := seal.Load("")
	old := fstest.MapFS{}
	all, _ := fs.Glob(migrations, "migrations/*.sql")
	for _, p := range all {
		if path.Base(p) < "002" {
			b, _ := fs.ReadFile(migrations, p)
			old[p] = &fstest.MapFile{Data: b}
		}
	}
	if err := db.Migrate(ctx, pool, schema, old, "migrations"); err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	sealed := func(name string) []byte {
		b, err := box.SealJSON(sealTask, taskData{Name: name, Every: 1, Unit: unitMonths})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// Tal como lo escribe la versión anterior.
	const insert = `INSERT INTO tasks (owner, due, notified, sealed) VALUES ($1, $2, $3, $4)`
	exec(insert, "ana", "2026-11-01", nil, sealed("De antes"))
	exec(insert, "luis", "2026-11-01", "2026-11-01", sealed("De luis"))
	reading, _ := box.SealJSON(sealReading, readingData{Meter: meterGas, Value: 7})
	exec(`INSERT INTO readings (owner, day, sealed) VALUES ('ana', '2026-11-01', $1)`, reading)
	if err := db.Migrate(ctx, pool, schema, migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	st := store{pool, box}
	list, err := st.tasks(ctx, "ana")
	if err != nil || len(list) != 1 || list[0].Name != "De antes" || len(list[0].UID) != 36 || list[0].Rev == 0 || !list[0].Notified.IsZero() {
		t.Fatalf("lo de antes: %+v %v", list, err)
	}
	if r, err := st.readings(ctx, "ana"); err != nil || len(r) != 1 || r[0].Value != 7 {
		t.Fatalf("lecturas: %+v %v", r, err)
	}
	lines := func() (live, gone int, last int64) {
		pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE NOT deleted), count(*) FILTER (WHERE deleted), max(seq) FROM changes WHERE owner = 'ana'`).Scan(&live, &gone, &last)
		return
	}
	if live, _, last := lines(); live != 1 || last != list[0].Rev {
		t.Errorf("changes: %d, %d", live, last)
	}
	exec(insert, "ana", "2026-12-01", nil, sealed("Desde la anterior"))
	exec(`UPDATE tasks SET due = $3, notified = $4, sealed = $5 WHERE owner = $1 AND id = $2`, "ana", list[0].ID, "2026-12-05", nil, sealed("Cambiada"))
	now, err := st.tasks(ctx, "ana")
	if err != nil || len(now) != 2 || now[1].Name != "Cambiada" || now[1].UID != list[0].UID || now[1].Rev <= now[0].Rev || now[0].UID == now[1].UID {
		t.Fatalf("lo escrito encima: %+v %v", now, err)
	}
	exec(`DELETE FROM tasks WHERE owner = $1 AND id = $2`, "ana", now[0].ID)
	if live, gone, last := lines(); live != 1 || gone != 1 || last <= now[1].Rev {
		t.Errorf("changes al final: %d %d %d", live, gone, last)
	}
}

// Los ejemplos que leen también los tests de la app de Android.
func TestFixtures(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	fixture := func(name, user, op string, in obj) {
		t.Helper()
		apptest.Fixture(t, "casa", name, []byte(e.api(user, op, in, nil, 200)))
	}
	e.svc.lastFetch = e.c.Now() // que no pida los precios: aún no han salido
	fixture("today.get-vacio", "eva", "today.get", obj{})

	e.f.set(func(f *fakeREE) { f.published["2026-11-10"] = true })
	e.svc.lastFetch = time.Time{}
	e.svc.refreshPrices(ctx)
	add := func(id string, in taskInput) {
		t.Helper()
		x := e.task("ana", in)
		if _, err := e.env.DB.Exec(ctx, `UPDATE tasks SET uid = $1 WHERE id = $2`, id, x.ID); err != nil {
			t.Fatal(err)
		}
	}
	const boiler = "019b5a60-0000-7000-8000-000000000001"
	add(boiler, taskInput{Name: "Revisión de la caldera", Every: 1, Unit: unitYears, Last: day0("2025-10-30"),
		Note: "La hace un técnico autorizado; guarda el justificante."})
	add("019b5a60-0000-7000-8000-000000000002", taskInput{Name: "Limpiar los filtros del aire acondicionado del salón, del pasillo y del dormitorio", Every: 3,
		Unit: unitMonths, Note: strings.Repeat("Con agua templada y jabón, y secos del todo antes de ponerlos. ", 4)})
	add("019b5a60-0000-7000-8000-000000000003", taskInput{Name: "Regar", Every: 10, Unit: unitDays, Last: day0("2026-11-01")})
	add("019b5a60-0000-7000-8000-000000000004", taskInput{Name: "Probar el detector de humo", Every: 26, Unit: unitWeeks, Due: day0("2027-03-01")})
	fixture("reading.set-primera", "ana", "reading.set", obj{"meter": "electricity", "day": "2026-10-10", "value": 12345.6})
	fixture("reading.set", "ana", "reading.set", obj{"meter": "electricity", "day": "2026-11-09", "value": 12555.6})
	e.api("ana", "reading.set", obj{"meter": "gas", "day": "2026-11-02", "value": 98.765}, nil, 200)
	fixture("today.get", "ana", "today.get", obj{})
	fixture("task.done", "ana", "task.done", obj{"id": boiler, "day": "2026-11-08"})
	fixture("task.done-borrada", "ana", "task.done", obj{"id": "019b5a60-0000-7000-8000-00000000000f", "day": "2026-11-08"})

	// El día que se atrasa la hora tiene 25, y las 2 dos veces. Con algún precio negativo.
	e.c.Set(at("2026-10-25", 12, 0))
	e.prices("2026-10-25", append([]float64{-0.004}, tomorrowPrices...)...)
	fixture("today.get-25-horas", "eva", "today.get", obj{})
}
