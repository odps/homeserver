package coche

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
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

func (e *testApp) car(user string) (out carOut) {
	e.t.Helper()
	e.op(user, "car.get", obj{}, 200, &out)
	return out
}

func (e *testApp) refuel(user, vehicle, on string, km int, liters float64, cents int64) refuelDTO {
	e.t.Helper()
	var out newRefuelOut
	e.op(user, "refuel.create", obj{"vehicle_id": vehicle, "day": on, "km": km, "liters": liters, "total_cents": cents}, 200, &out)
	return out.Refuel
}

func (e *testApp) vehicle(user string, in vehicleInput) vehicle {
	e.t.Helper()
	id, err := e.svc.addVehicle(e.t.Context(), user, in)
	if err != nil {
		e.t.Fatal(err)
	}
	v, err := e.svc.store.vehicle(e.t.Context(), user, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return v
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

func (e *testApp) spent(user string) (out []expense) {
	e.t.Helper()
	out, err := e.svc.store.expenses(e.t.Context(), user, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func TestOpsCar(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	e.op("", "car.get", obj{}, 401, nil)
	if body := e.op("ana", "car.get", obj{}, 200, nil); body != `{"vehicles":[]}` {
		t.Fatalf("sin nada: %s", body)
	}
	v := e.vehicle("ana", vehicleInput{Name: "Ibiza de prueba", Plate: "0000TST", Fuel: "gasolina", StartKm: 10000})
	if out := e.car("ana"); out.Stations != nil || len(out.Vehicles) != 1 || len(out.Vehicles[0].Months) != 12 {
		t.Fatalf("recién añadido y sin precios: %+v", out)
	}
	for i := range 12 {
		e.refuel("ana", v.UID, fmt.Sprintf("2026-%02d-10", i/2+5), 12000+500*i, 30, 4500)
	}
	if _, err := e.svc.addExpense(ctx, "ana", expenseInput{VehicleID: v.ID, Kind: "seguro", Day: day("2026-11-02"), Amount: 300.1}); err != nil {
		t.Fatal(err)
	}
	e.task("ana", taskInput{VehicleID: v.ID, Kind: "otro", Name: "Seguro", NextDay: day("2027-03-01")})
	e.task("ana", taskInput{VehicleID: v.ID, Kind: "itv", NextDay: day("2026-11-10")})
	e.svc.tasks.Pass(ctx) // los precios
	calls := func() (n int) {
		e.fm.set(func(f *fakeMinisterio) {
			for _, x := range f.calls {
				n += x
			}
		})
		return n
	}
	before := calls()
	body := e.op("ana", "car.get", obj{}, 200, nil)
	out := e.car("ana")
	x := out.Vehicles[0]
	if x.ID != v.UID || x.Name != "Ibiza de prueba" || x.Unit != "l" || x.StartKm != 10000 || x.LastKm != 17500 || x.LastKmDay != "2026-10-10" ||
		x.AvgL100 != 6 || x.LastL100 != 6 || x.KmPerDay <= 0 {
		t.Errorf("vehículo: %+v", x)
	}
	if len(x.Refuels) != recentRefuels || x.Refuels[0].Km != 17500 || x.Refuels[0].L100 != 6 || x.Refuels[0].Price != 1.5 || x.Refuels[9].Km != 13000 {
		t.Errorf("los últimos, del más nuevo al más antiguo: %+v", x.Refuels)
	}
	if x.Months[0].Month != "2025-12" || x.Months[11] != (monthDTO{"2026-11", 0, 30010}) || x.Months[10] != (monthDTO{"2026-10", 9000, 0}) {
		t.Errorf("gasto: %+v", x.Months)
	}
	if !x.Tasks[1].OneOff || x.Tasks[0].OneOff {
		t.Errorf("el seguro no dice cada cuánto, y la ITV sí: %+v", x.Tasks)
	}
	if len(x.Tasks) != 2 || x.Tasks[0].Kind != "inspection" || x.Tasks[1].Kind != "other" || x.Tasks[1].Name != "Seguro" {
		t.Errorf("lo que toca, lo más urgente primero: %+v", x.Tasks)
	}
	s := out.Stations
	if s == nil || s.Town != "Valencia" || s.Fuel != "Gasolina 95 E5" || len(s.Items) != 4 ||
		s.Items[0] != (stationDTO{"BAJOCOSTE EJEMPLO", "Calle Falsa, 123", 1.399}) || !s.UpdatedAt.Equal(time.Date(2026, 11, 6, 11, 30, 0, 0, madrid)) {
		t.Errorf("gasolineras: %+v", s)
	}
	if strings.Contains(body, "0000TST") {
		t.Error("sale la matrícula")
	}
	if n := calls(); n != before {
		t.Errorf("mirar el coche pide algo por la red: %d veces", n-before)
	}
	if got := e.car("luis"); len(got.Vehicles) != 0 || got.Stations != nil {
		t.Errorf("luis ve lo de ana: %+v", got)
	}
	e.vehicle("eva", vehicleInput{Name: "Eléctrico", Fuel: "electrico"})
	if got := e.car("eva"); got.Stations != nil || got.Vehicles[0].Unit != "kWh" {
		t.Errorf("un eléctrico no necesita gasolineras: %+v", got)
	}

	// La huella cambia también con lo que no pasa por changes, y solo entonces.
	ask := func(tag string) (int, string) {
		code, h, _ := apptest.API(t, e.url, "ana", "car.get", obj{}, "If-None-Match", tag)
		return code, h.Get("ETag")
	}
	_, tag := ask("")
	if code, _ := ask(tag); code != 304 {
		t.Errorf("sin cambios: %d", code)
	}
	if err := e.svc.store.deleteExpense(ctx, "ana", e.spent("ana")[0].ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := ask(tag); code != 200 {
		t.Errorf("con un gasto menos: %d", code)
	}
}

func TestOpsRefuel(t *testing.T) {
	e := newTestApp(t)
	v := e.vehicle("ana", vehicleInput{Name: "Furgo", Fuel: "diesel", StartKm: 10000})
	first := e.refuel("ana", v.UID, "2026-10-20", 11000, 40, 6000)
	if first.ID == "" || first.Rev == 0 || first.L100 != 0 || first.Partial || first.Price != 1.5 {
		t.Fatalf("el primero: %+v", first)
	}
	// Con la misma clave, el mismo; el móvil va un día adelantado.
	in := obj{"vehicle_id": v.UID, "day": "2026-11-07", "km": 11500, "liters": 30.5, "total_cents": 4389}
	once := e.op("ana", "refuel.create", in, 200, nil, "Idempotency-Key", "prueba-misma-clave")
	if again := e.op("ana", "refuel.create", in, 200, nil, "Idempotency-Key", "prueba-misma-clave"); again != once {
		t.Fatalf("repetido: %s, y antes %s", again, once)
	}
	list := e.car("ana").Vehicles[0].Refuels
	if len(list) != 2 || list[0].Day != "2026-11-06" || list[0].L100 != 6.1 || list[0].Price != 1.439 || list[0].TotalCents != 4389 {
		t.Fatalf("apuntados: %+v", list)
	}
	var part newRefuelOut
	e.op("ana", "refuel.create", obj{"vehicle_id": v.UID, "day": "2026-11-06", "km": 11600, "liters": 5, "total_cents": 700, "partial": true}, 200, &part)
	if !part.Refuel.Partial || part.Refuel.L100 != 0 {
		t.Errorf("sin llenar: %+v", part.Refuel)
	}

	bad := func(field string, value any, status int, says string) {
		t.Helper()
		in := maps.Clone(in)
		in["km"], in[field] = 11700, value
		if body := e.op("ana", "refuel.create", in, status, nil); !strings.Contains(body, says) {
			t.Errorf("%s %v: %s", field, value, body)
		}
	}
	bad("km", 10500, 400, "no cuadran con el repostaje del 20 oct")
	bad("km", 9000, 400, "menos km que los iniciales")
	bad("km", 60000000, 400, `"field":"km"`)
	bad("liters", 0, 400, "Faltan los litros")
	bad("liters", -3, 400, "negativos")
	bad("total_cents", 0, 400, "total pagado")
	bad("total_cents", 438900, 400, "no parece bien")
	bad("day", "7/11/2026", 400, `"field":"day"`)
	bad("vehicle_id", noID, 404, "")
	bad("vehicle_id", "no es un id", 404, "")
	luis := maps.Clone(in)
	luis["km"] = 20000
	e.op("luis", "refuel.create", luis, 404, nil)

	// Borrar lo que no está, o lo de otra persona, contesta igual y no toca nada.
	for _, user := range []string{"luis", "ana", "ana"} {
		if body := e.op(user, "refuel.delete", obj{"id": first.ID}, 200, nil); body != "{}" {
			t.Errorf("borrar: %s", body)
		}
		if n, want := len(e.car("ana").Vehicles[0].Refuels), map[string]int{"luis": 3, "ana": 2}[user]; n != want {
			t.Fatalf("tras borrar %s quedan %d, y no %d", user, n, want)
		}
	}
	if n := len(e.car("luis").Vehicles); n != 0 {
		t.Error("luis ve la furgo de ana")
	}
}

func TestOpsTaskDone(t *testing.T) {
	e := newTestApp(t)
	v := e.vehicle("ana", vehicleInput{Name: "Furgo", Fuel: "diesel", StartKm: 10000})
	e.refuel("ana", v.UID, "2026-08-01", 10300, 30, 4500)
	itv := e.task("ana", taskInput{VehicleID: v.ID, Kind: "itv", NextDay: day("2026-11-10")})
	done := func(user string, in obj) *taskDTO {
		t.Helper()
		in["id"] = itv.UID
		var out taskDoneOut
		e.op(user, "task.done", in, 200, &out)
		return out.Task
	}
	now := func() task {
		t.Helper()
		x, err := e.svc.store.task(t.Context(), "ana", itv.ID)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}

	if got := done("luis", obj{"day": "2026-11-05"}); got != nil || !now().LastDay.IsZero() || len(e.spent("luis")) != 0 {
		t.Fatalf("luis da por hecho lo de ana: %+v", got)
	}
	got := done("ana", obj{"day": "2026-11-05", "km": 12000, "cost_cents": 4550, "next_day": "2028-10-15"}) // no a los 24 meses justos
	if got == nil || got.ID != itv.UID || got.DueDay != "2028-10-15" || got.SoonFrom != "2028-09-15" || got.OverFrom != "2028-10-16" || got.Rev <= itv.Rev {
		t.Fatalf("hecha: %+v", got)
	}
	if x := e.spent("ana"); len(x) != 1 || x[0].Amount != 45.5 || x[0].Km != 12000 || x[0].TaskID != itv.ID || x[0].Kind != "mantenimiento" || x[0].Origin != "app" {
		t.Fatalf("su gasto: %+v", x)
	}
	// Otra vez el mismo día, con otra clave: lo que falta se queda y no hay otro gasto.
	if got := done("ana", obj{"day": "2026-11-05"}); got.DueDay != "2028-10-15" || now().LastKm != 12000 {
		t.Fatalf("repetida: %+v", got)
	}
	done("ana", obj{"day": "2026-11-05", "km": 12100, "cost_cents": 5000})
	if x := e.spent("ana"); len(x) != 1 || x[0].Amount != 50 || x[0].Km != 12100 || now().LastKm != 12100 {
		t.Fatalf("corregida: %+v", x)
	}
	// Una anterior que llega tarde deja su gasto, y nada más.
	if got := done("ana", obj{"day": "2026-09-01", "km": 11000, "cost_cents": 100, "next_day": "2027-01-01"}); got.DueDay != "2028-10-15" {
		t.Fatalf("la que llega tarde: %+v", got)
	}
	done("ana", obj{"day": "2026-09-01"}) // y repetida, igual
	if x := e.spent("ana"); len(x) != 2 || x[0].Km != 11000 || x[0].Amount != 1 || !now().LastDay.Equal(day("2026-11-05")) || now().LastKm != 12100 {
		t.Fatalf("la que llega tarde: %+v %+v", x, now())
	}
	// Una futura es de hoy; sin próxima, sale de cada cuánto toca.
	if got := done("ana", obj{"day": "2026-11-08"}); got.DueDay != "2028-11-06" || !now().LastDay.Equal(day("2026-11-06")) || now().LastKm < 12100 {
		t.Fatalf("con el reloj adelantado: %+v %+v", got, now())
	}
	for _, in := range []obj{{"day": ""}, {"day": "2026-11-05", "next_day": "2026-11-05"}, {"day": "2026-11-05", "next_day": "9999-12-31"},
		{"day": "2026-11-05", "km": 9000}, {"day": "2026-11-05", "cost_cents": -1}} {
		in["id"] = itv.UID
		e.op("ana", "task.done", in, 400, nil)
	}
	if x := e.spent("ana"); len(x) != 3 {
		t.Fatalf("lo que no vale apunta un gasto: %+v", x)
	}
	// Si la próxima ya toca, avisa una vez, aunque se repita.
	e.svc.store.takeNotices(t.Context(), "ana", e.c.Now())
	for range 2 {
		done("ana", obj{"day": "2026-11-06", "next_day": "2026-11-09"})
	}
	if n, err := e.svc.store.takeNotices(t.Context(), "ana", e.c.Now()); err != nil || len(n) != 1 {
		t.Fatalf("avisos: %+v %v", n, err)
	}
	if err := e.svc.store.deleteTask(t.Context(), "ana", itv.ID); err != nil {
		t.Fatal(err)
	}
	if got := done("ana", obj{"day": "2026-11-06"}); got != nil || len(e.spent("ana")) != 3 {
		t.Fatalf("una tarea que ya no está: %+v", got)
	}
}

// TestTaskDates: el móvil solo compara fechas, y tiene que salirle lo mismo que a la web.
func TestTaskDates(t *testing.T) {
	today := day("2026-11-06")
	for _, x := range []struct {
		name       string
		in         taskData
		km         int
		perDay     float64
		soon, over string
	}{
		{"por fecha", taskData{NextDay: day("2026-12-20")}, 0, 0, "2026-11-20", "2026-12-21"},
		{"vence hoy", taskData{NextDay: today}, 0, 0, "2026-10-07", "2026-11-07"},
		{"por km", taskData{NextKm: 12000}, 10000, 40, "2026-12-01", "2026-12-26"},
		{"por km, pasada", taskData{NextKm: 12000}, 12000, 40, "2026-11-06", "2026-11-06"},
		{"por km, sin saber el ritmo", taskData{NextKm: 12000}, 11500, 0, "2026-11-06", ""},
		{"lejísimos", taskData{NextKm: 900000}, 10000, 1, "", ""},
		{"lo que llegue antes", taskData{NextKm: 12000, NextDay: day("2026-12-10")}, 10000, 40, "2026-11-10", "2026-12-11"},
		{"sin nada", taskData{}, 10000, 40, "", ""},
	} {
		st := dueOf(task{taskData: x.in}, x.km, x.perDay, today)
		d := taskOf(st, x.perDay, today)
		if d.SoonFrom != x.soon || d.OverFrom != x.over {
			t.Errorf("%s: pronto %q y vencida %q", x.name, d.SoonFrom, d.OverFrom)
		}
		passed := func(from string) bool { return from != "" && from <= "2026-11-06" }
		if passed(d.OverFrom) != (st.Status == dueOver) || passed(d.SoonFrom) != (st.Status == dueSoon || st.Status == dueOver) {
			t.Errorf("%s: la web dice %s", x.name, st.Status)
		}
	}
}

// TestDueKeepsDone: la pasada de los avisos no deshace un «hecho» que llega a la vez.
func TestDueKeepsDone(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	v := e.vehicle("ana", vehicleInput{Name: "Furgo", Fuel: "diesel", StartKm: 10000})
	itv := e.task("ana", taskInput{VehicleID: v.ID, Kind: "itv", NextDay: day("2026-12-01")})
	e.c.Set(testNow().AddDate(0, 0, 20)) // ahora sí toca avisar
	finished := make(chan error, 1)
	err := e.reg.Write(ctx, "ana", func(ctx context.Context, tx pgx.Tx) error {
		go func() { _, err := e.svc.checkDue(context.WithoutCancel(ctx), "ana"); finished <- err }()
		waitBlocked(t, tx, finished)
		itv.LastDay, itv.NextDay = day("2026-11-25"), time.Time{}
		return e.svc.store.in(tx).updateTask(ctx, "ana", itv)
	})
	if err == nil {
		err = <-finished
	}
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.store.task(ctx, "ana", itv.ID); err != nil || !got.LastDay.Equal(day("2026-11-25")) {
		t.Fatalf("se ha perdido el «hecho»: %+v %v", got, err)
	}
}

// TestOneAtATime: lo que llega por la web mientras el móvil escribe espera, y ve lo que ha dejado.
func TestOneAtATime(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	v := e.vehicle("ana", vehicleInput{Name: "Furgo", Fuel: "diesel", StartKm: 10000})
	first := refuelInput{VehicleID: v.ID, Day: day("2026-11-01"), Km: 11000, Liters: 30, Total: 45, Full: true}
	moved, err := e.svc.addRefuel(ctx, "ana", first)
	if err != nil {
		t.Fatal(err)
	}
	paid, err := e.svc.addExpense(ctx, "ana", expenseInput{VehicleID: v.ID, Kind: "otro", Day: first.Day, Amount: 10})
	if err != nil {
		t.Fatal(err)
	}
	add := func(s *service, on string, km int) error {
		in := first
		in.Day, in.Km = day(on), km
		_, err := s.addRefuel(ctx, "ana", in)
		return err
	}
	// during hace web mientras otra transacción tiene el cerrojo, y after, dentro de ella
	// cuando web ya espera.
	during := func(web, after func(s *service) error) error {
		t.Helper()
		finished := make(chan error, 1)
		if err := e.reg.Write(ctx, "ana", func(ctx context.Context, tx pgx.Tx) error {
			go func() { finished <- web(e.svc) }()
			if !waitBlocked(t, tx, finished) {
				return nil
			}
			return after(e.svc.with(e.svc.store.in(tx)))
		}); err != nil {
			t.Fatal(err)
		}
		return <-finished
	}
	if err := during(func(s *service) error { return add(s, "2026-11-03", 11500) },
		func(s *service) error { return add(s, "2026-11-02", 12000) }); !app.IsBad(err) {
		t.Errorf("apuntar con menos km que uno anterior: %v", err)
	}
	if err := during(func(s *service) error {
		in := first
		in.Km = 12500
		_, err := s.updateRefuel(ctx, "ana", moved.ID, in)
		return err
	}, func(s *service) error { return add(s, "2026-11-04", 12400) }); !app.IsBad(err) {
		t.Errorf("corregir con más km que uno posterior: %v", err)
	}
	nothing := func(*service) error { return nil }
	paid.Note = "corregido"
	if err := during(func(s *service) error { return s.store.updateExpense(ctx, "ana", paid) }, nothing); err != nil {
		t.Error(err)
	}
	if err := during(func(s *service) error { return s.store.deleteExpense(ctx, "ana", paid.ID) }, nothing); err != nil {
		t.Error(err)
	}
}

// waitBlocked espera a que alguien pida el cerrojo que tiene tx. Falso, y el test falla, si
// quien tenía que pedirlo ha acabado sin él.
func waitBlocked(t *testing.T, tx pgx.Tx, finished chan error) bool {
	t.Helper()
	for waiting := 0; ; time.Sleep(5 * time.Millisecond) {
		if err := tx.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND pid IN (SELECT pid FROM pg_stat_activity WHERE pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting); err != nil {
			t.Error(err)
			return false
		}
		if waiting > 0 {
			return true
		}
		if len(finished) > 0 {
			t.Error("ha escrito sin esperar al cerrojo de la persona")
			return false
		}
	}
}

func TestOpsPrivacy(t *testing.T) {
	e := newTestApp(t)
	v := e.vehicle("ana", vehicleInput{Name: "Furgo canaria", Plate: "0000TST", Fuel: "diesel", StartKm: 10000})
	itv := e.task("ana", taskInput{VehicleID: v.ID, Kind: "itv", Name: "Revisión canaria", NextDay: day("2026-12-01")})
	r := e.refuel("ana", v.UID, "2026-11-01", 11234, 41.23, 6543)
	e.op("ana", "task.done", obj{"id": itv.UID, "day": "2026-11-05", "km": 11987, "cost_cents": 4567}, 200, nil)
	e.op("ana", "refuel.create", obj{"vehicle_id": v.UID, "day": "2026-11-05", "km": 11111, "liters": 41.23, "total_cents": 6543}, 400, nil)
	e.op("ana", "refuel.delete", obj{"id": r.ID}, 200, nil)
	e.refuel("ana", v.UID, "2026-11-01", 11234, 41.23, 6543)
	e.car("ana")
	words := []string{"canaria", "0000TST", "11234", "11987", "41.23", "65.43", "6543", "45.67", "4567", "inspection", "diesel"}
	for _, table := range []string{"vehicles", "refuels", "maintenance", "expenses", "changes", "idempotency"} {
		apptest.NoPlain(t, e.env.DB, table, words...)
	}
	for _, w := range words {
		if strings.Contains(e.logs.String(), w) {
			t.Errorf("en el log sale %q", w)
		}
	}
	e.c.Add(40 * dayUnit)
	if err := e.reg.Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.env.DB.QueryRow(t.Context(), `SELECT count(*) FROM idempotency`).Scan(&n); err != nil || n != 0 {
		t.Errorf("quedan %d respuestas guardadas: %v", n, err)
	}
}

// TestMigrateOperations: una base de la versión anterior, con datos, pasa a la 002 sin que
// cambie nada de lo que había; y el SQL de aquella versión sigue valiendo, que el updater puede
// volver a ella.
func TestMigrateOperations(t *testing.T) {
	ctx := t.Context()
	name, pool := dbtest.Schema(t)
	first, err := migrations.ReadFile("migrations/001_coche.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, pool, name, fstest.MapFS{"migrations/001_coche.sql": {Data: first}}, "migrations"); err != nil {
		t.Fatal(err)
	}
	box, err := seal.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed := func(context string, v any) []byte {
		b, err := box.SealJSON(context, v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if tag, err := pool.Exec(ctx, sql, args...); err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("%.40s: %v %v", sql, tag, err)
		}
	}
	// Con el SQL de la versión anterior.
	insert := func(owner, vname string) (id int64) {
		t.Helper()
		var tid int64
		if err := pool.QueryRow(ctx, `INSERT INTO vehicles (owner, created_at, sealed) VALUES ($1, $2, $3) RETURNING id`,
			owner, testNow(), sealed(sealVehicle, vehicleData{Name: vname, Fuel: "diesel"})).Scan(&id); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO refuels (owner, vehicle_id, day, sealed) VALUES ($1, $2, $3, $4)`, owner, id, "2026-11-02",
			sealed(sealRefuel, refuelData{Km: 100, Liters: 10, Price: 1.5, Total: 15, Full: true}))
		if err := pool.QueryRow(ctx, `INSERT INTO maintenance (owner, vehicle_id, sealed) VALUES ($1, $2, $3) RETURNING id`,
			owner, id, sealed(sealTask, taskData{Kind: "itv", Name: "ITV", EveryMonths: 12})).Scan(&tid); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO expenses (owner, vehicle_id, maintenance_id, day, sealed) VALUES ($1, $2, $3, $4, $5)`, owner, id, tid, "2026-11-02",
			sealed(sealExpense, expenseData{Kind: "mantenimiento", Amount: 40}))
		return id
	}
	uno := insert("ana", "Uno")
	insert("luis", "Dos")
	dump := func() (out []string) {
		t.Helper()
		rows, _ := pool.Query(ctx, `SELECT concat_ws('|', 'v', id, owner, created_at, encode(sealed, 'hex')) FROM vehicles
			UNION ALL SELECT concat_ws('|', 'r', id, owner, vehicle_id, day, created_at, encode(sealed, 'hex')) FROM refuels
			UNION ALL SELECT concat_ws('|', 'm', id, owner, vehicle_id, created_at, encode(sealed, 'hex')) FROM maintenance
			UNION ALL SELECT concat_ws('|', 'e', id, owner, vehicle_id, maintenance_id, day, created_at, encode(sealed, 'hex')) FROM expenses ORDER BY 1`)
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := dump()
	if err := db.Migrate(ctx, pool, name, migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	if after := dump(); len(after) != 8 || !slices.Equal(after, before) {
		t.Fatalf("la migración ha cambiado lo que había:\n%q\n%q", before, after)
	}

	// lines son las de changes de una persona, y tienen que cuadrar con lo que hay.
	lines := func(owner string) map[string]int {
		t.Helper()
		var bad int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM (
				SELECT owner, uid, 'vehicle' entity, rev FROM vehicles UNION ALL SELECT owner, uid, 'refuel', rev FROM refuels
				UNION ALL SELECT owner, uid, 'task', rev FROM maintenance) r
			FULL JOIN (SELECT * FROM changes WHERE NOT deleted) c ON c.owner = r.owner AND c.entity_id = r.uid AND c.entity = r.entity AND c.seq = r.rev
			WHERE r.uid IS NULL OR c.entity_id IS NULL OR r.rev = 0`).Scan(&bad); err != nil || bad != 0 {
			t.Fatalf("%d líneas de changes no cuadran: %v", bad, err)
		}
		rows, _ := pool.Query(ctx, `SELECT entity || CASE WHEN deleted THEN ' borrado' ELSE '' END FROM changes WHERE owner = $1`, owner)
		list, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int{}
		for _, x := range list {
			out[x]++
		}
		return out
	}
	if got := lines("ana"); !maps.Equal(got, map[string]int{"vehicle": 1, "refuel": 1, "task": 1}) {
		t.Fatalf("lo que había no está en changes: %v", got)
	}
	st := store{db: pool, box: box}
	was, err := st.tasks(ctx, "ana", uno)
	if err != nil {
		t.Fatal(err)
	}

	// La versión anterior sigue escribiendo.
	insert("ana", "Tres")
	exec(`UPDATE vehicles SET sealed = $3 WHERE owner = $1 AND id = $2`, "ana", uno, sealed(sealVehicle, vehicleData{Name: "Uno B"}))
	exec(`UPDATE maintenance SET sealed = $3 WHERE owner = $1 AND id = $2`, "ana", was[0].ID, sealed(sealTask, taskData{Kind: "itv", Name: "ITV B"}))
	if got := lines("ana"); !maps.Equal(got, map[string]int{"vehicle": 2, "refuel": 2, "task": 2}) {
		t.Fatalf("lo que escribe la anterior: %v", got)
	}
	now, err := st.tasks(ctx, "ana", uno)
	if err != nil || len(now) != 1 || now[0].UID != was[0].UID || now[0].Rev <= was[0].Rev || now[0].Name != "ITV B" {
		t.Fatalf("tareas: %+v %v", now, err)
	}
	exec(`DELETE FROM vehicles WHERE owner = $1 AND id = $2`, "ana", uno) // y se lleva lo suyo
	if got := lines("ana"); !maps.Equal(got, map[string]int{"vehicle": 1, "refuel": 1, "task": 1, "vehicle borrado": 1, "refuel borrado": 1, "task borrado": 1}) {
		t.Fatalf("tras borrar: %v", got)
	}
}

var uuids = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f-]{21}`)

// Los ejemplos que leen también los tests de la app de Android: dos coches inventados.
func TestFixtures(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	// Los ids salen al azar: en los ejemplos, por el orden en que aparecen, y siempre el mismo
	// para la misma cosa.
	fixed := map[string]string{}
	save := func(name, op string, in any, code int, out any) {
		t.Helper()
		body := e.op("ana", op, in, code, out, "X-Request-Id", "prueba-coche")
		apptest.Fixture(t, "coche", name, []byte(uuids.ReplaceAllStringFunc(body, func(id string) string {
			if fixed[id] == "" {
				fixed[id] = fmt.Sprintf("019b5a60-3f1c-7d2a-8a51-%012d", len(fixed)+1)
			}
			return fixed[id]
		})))
	}
	save("car.get-vacio", "car.get", obj{}, 200, nil)

	v := e.vehicle("ana", vehicleInput{Name: "Ibiza", Fuel: "gasolina", StartKm: 42000})
	save("car.get-recien-anadido", "car.get", obj{}, 200, nil)
	for i, x := range []struct {
		day    string
		km     int
		liters float64
		cents  int64
	}{{"2026-07-04", 42100, 38.2, 5722}, {"2026-08-01", 42710, 36.9, 5461}, {"2026-08-29", 43320, 37.51, 5589}, {"2026-10-03", 43980, 40.02, 5919}} {
		r, err := e.svc.addRefuel(ctx, "ana", refuelInput{VehicleID: v.ID, Day: day(x.day), Km: x.km, Liters: x.liters, Total: float64(x.cents) / 100, Full: true,
			Station: map[int]string{1: "Gasolinera de la autovía de Ejemplo, salida 12, sentido Pueblo de Ejemplo"}[i]})
		if err != nil {
			t.Fatal(r, err)
		}
	}
	for _, x := range []expenseInput{{Kind: "seguro", Day: day("2026-03-15"), Amount: 312.4}, {Kind: "parking", Day: day("2026-11-02"), Amount: 6.35}} {
		x.VehicleID = v.ID
		if _, err := e.svc.addExpense(ctx, "ana", x); err != nil {
			t.Fatal(err)
		}
	}
	itv := e.task("ana", taskInput{VehicleID: v.ID, Kind: "itv", NextDay: day("2026-11-20")})
	e.task("ana", taskInput{VehicleID: v.ID, Kind: "otro", Name: "Seguro a todo riesgo con franquicia y asistencia en carretera", NextDay: day("2027-03-15")})
	e.task("ana", taskInput{VehicleID: v.ID, Kind: "aceite", LastKm: 30000, LastDay: day("2025-10-20")})
	e.task("ana", taskInput{VehicleID: v.ID, Kind: "neumaticos", EveryKm: 40000})
	e.vehicle("ana", vehicleInput{Name: "El eléctrico de la empresa que usamos los fines de semana", Fuel: "electrico"})
	e.svc.tasks.Pass(ctx)
	save("car.get", "car.get", obj{}, 200, nil)
	var made newRefuelOut
	in := obj{"vehicle_id": v.UID, "day": "2026-11-06", "km": 44590, "liters": 37.2, "total_cents": 5353}
	save("refuel.create", "refuel.create", in, 200, &made)
	in["km"] = 43000
	save("refuel.create-rechazo", "refuel.create", in, 400, nil)
	save("refuel.delete", "refuel.delete", obj{"id": made.Refuel.ID}, 200, nil)
	save("task.done", "task.done", obj{"id": itv.UID, "day": "2026-11-06", "cost_cents": 4550, "next_day": "2028-11-06"}, 200, nil)
	save("task.done-ya-no-esta", "task.done", obj{"id": noID, "day": "2026-11-06"}, 200, nil)
}
