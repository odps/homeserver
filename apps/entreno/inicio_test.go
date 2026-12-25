package entreno

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// queryCount cuenta las consultas de un pool.
type queryCount struct{ n atomic.Int32 }

func (q *queryCount) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.n.Add(1)
	return ctx
}
func (q *queryCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// oneConn es el mismo pool con una sola conexión: quien pida otra mientras
// recorre unas filas o dentro de una transacción se queda esperando para
// siempre, y el test lo enseña. En producción hay dos.
func oneConn(t *testing.T, pool *pgxpool.Pool, tracer pgx.QueryTracer) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config()
	cfg.MinConns, cfg.MinIdleConns, cfg.MaxConns = 0, 0, 1
	cfg.ConnConfig.Tracer = tracer
	one, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(one.Close)
	return one
}

// home pide el inicio con la identidad que pondría la pasarela.
func home(t *testing.T, e *webEnv, user string) string {
	t.Helper()
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Auth-User", user)
	r.Header.Set("X-Auth-Role", "usuario")
	rec := httptest.NewRecorder()
	e.env.Mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("inicio: %d %s", rec.Code, rec.Body)
	}
	// Solo el contenido: la cabecera y el pie son de todas las páginas.
	_, body, _ := strings.Cut(rec.Body.String(), "<main")
	body, _, ok := strings.Cut(body, "</main>")
	if !ok {
		t.Fatal("inicio sin <main>")
	}
	return body
}

// seedHistory guarda diez meses de entrenos inventados, siempre los mismos,
// con lo que puede confundir a la propuesta: un ejercicio en dos rutinas,
// otro dos veces en la misma sesión, uno que solo se hizo hace más de seis
// meses, uno propio, sesiones de hoy y de mañana, y días sueltos que no son
// de ninguna rutina.
func seedHistory(t *testing.T, svc *service, today time.Time) []routine {
	t.Helper()
	ctx := context.Background()
	own, err := svc.store.addCustom(ctx, "ana", "Blorpo en polea", "reps")
	if err != nil {
		t.Fatal(err)
	}
	split := [][]string{
		{"bench_press", "lateral_raise", "dead_bug", own},
		{"back_squat", "romanian_deadlift", "seated_calf_raise", "hollow_hold"},
		{"lat_pulldown", "face_pull", "bench_press", "farmer_carry"},
	}
	for _, day := range split {
		for _, k := range day {
			if _, ok := lookup(k); !ok && k != own {
				t.Fatalf("no existe %s", k)
			}
		}
	}
	sets := func(key string, n, i int) exerciseLog {
		e := exerciseLog{Key: key, Name: key}
		for s := 0; s < 3+i%2; s++ {
			st := setLog{RIR: rirP((n + s) % 4)}
			switch key {
			case "hollow_hold":
				st.Seconds = 30 + 5*(n%4)
			case "farmer_carry":
				st.Meters, st.Kg = 20, 22+float64(n%3)*2
			case "bench_press": // estancado
				st.Reps, st.Kg, st.RIR = 6, 60, rirP(0)
			default:
				st.Reps, st.Kg = 6+(n+s)%5, 20+2.5*float64((n*7+i*3)%12)
			}
			e.Sets = append(e.Sets, st)
		}
		return e
	}
	for n, d := 0, -300; d <= 1; d++ {
		if (d+300)%2 == 1 && d != 0 && d != 1 {
			continue
		}
		at := today.AddDate(0, 0, d)
		var exs []exerciseLog
		for i, k := range split[n%3] {
			exs = append(exs, sets(k, n, i))
		}
		switch {
		case d < -200 && n%5 == 0:
			exs = append(exs, sets("leg_press", n, 0)) // solo hace mucho
		case n%7 == 3:
			exs = append(exs, sets(split[n%3][0], n+1, 1)) // dos veces el mismo día
		case n%11 == 5:
			exs = exs[:1] // no se parece a su rutina
		}
		if d == 1 {
			at = at.Add(-10 * time.Hour)
		}
		if _, err := svc.store.saveSession(ctx, "ana", at, "web", []string{fmt.Sprintf("nota %d", n)}, exs); err != nil {
			t.Fatal(err)
		}
		n++
	}
	// Una segunda sesión el mismo día de hoy, más temprano.
	if _, err := svc.store.saveSession(ctx, "ana", today.Add(-6*time.Hour), "asistente", nil, []exerciseLog{sets("lat_pulldown", 2, 0)}); err != nil {
		t.Fatal(err)
	}
	// Lo de otra persona no cuenta para nada.
	if _, err := svc.store.saveSession(ctx, "luis", today.AddDate(0, 0, -1), "web", nil, []exerciseLog{sets("bench_press", 1, 0), sets("curl", 1, 0)}); err != nil {
		t.Fatal(err)
	}
	item := func(k string, lo, hi int) routineItem {
		return routineItem{Key: k, Sets: 3, Min: lo, Max: hi, RIR: 2, RestSec: 90}
	}
	for _, r := range []routine{
		{Name: "Empuje", Days: []int{1}, Items: []routineItem{item("bench_press", 6, 8), item("lateral_raise", 8, 10), item("dead_bug", 8, 12), item(own, 8, 10)}},
		{Name: "Pierna", Days: []int{2}, Items: []routineItem{item("back_squat", 5, 7), item("romanian_deadlift", 6, 8), item("seated_calf_raise", 8, 10), item("hollow_hold", 30, 45)}},
		{Name: "Tirón", Items: []routineItem{item("lat_pulldown", 8, 10), item("face_pull", 8, 10), item("bench_press", 8, 10), item("farmer_carry", 20, 40), item("lat_pulldown", 12, 15)}},
		{Name: "Rara", Items: []routineItem{item("leg_press", 8, 10), item("hip_thrust", 8, 10), item("lateral_raise", 8, 10)}},
	} {
		if _, err := svc.store.saveRoutine(ctx, "ana", r); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 8; i++ {
		kg := 78 - float64(i)*0.3
		if _, err := svc.store.saveBody(ctx, "ana", today.AddDate(0, 0, -7*i), bodyLog{Kg: &kg}, true); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.store.addCardio(ctx, "ana", cardioLog{Type: "correr", Start: today.AddDate(0, 0, -5*i).Add(-time.Hour), Seconds: 1800 + 60*i, Meters: 5000}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.store.saveGoals(ctx, "ana", goals{Kcal: 2400, Prot: 150}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.store.addMeals(ctx, "ana", today, "web", []mealEntry{{Meal: "comida", Name: "Arroz", macros: macros{Kcal: 520, Prot: 12}}}); err != nil {
		t.Fatal(err)
	}
	list, err := svc.store.routines(ctx, "ana")
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// planDump es todo lo que decide el plan, también lo que no sale en JSON.
func planDump(t *testing.T, svc *service, r routine, now time.Time) string {
	t.Helper()
	items, err := svc.plan(context.Background(), "ana", r, now)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, p := range items {
		j, _ := json.Marshal(map[string]any{"item": p.Item, "plan": p, "ultima": p.Last, "propuesta": p.Target, "hoy": p.DoneToday})
		b.Write(j)
		b.WriteByte('\n')
	}
	return b.String()
}

// El inicio y las propuestas de cada rutina son los de siempre, línea a línea.
// El fichero salió del código que leía el historial entero (seis meses de
// sesiones y todas las veces de cada ejercicio); con ENTRENO_DORADO=1 se
// vuelve a escribir.
func TestHomeGolden(t *testing.T) {
	env := newWebEnv(t)
	svc := env.svc
	monday := time.Date(2026, 11, 2, 19, 30, 0, 0, madrid)
	routines := seedHistory(t, svc, monday)
	var b strings.Builder
	for d := 0; d < 4; d++ { // lunes y martes, por el día de la semana; luego, rotando
		now := monday.AddDate(0, 0, d)
		svc.now = func() time.Time { return now }
		fmt.Fprintf(&b, "=== %s\n%s\n", now.Format("2006-01-02"), home(t, env, "ana"))
		for _, r := range routines {
			fmt.Fprintf(&b, "--- %s\n%s", r.Name, planDump(t, svc, r, now))
		}
	}
	path := filepath.Join("testdata", "inicio.dorado")
	if os.Getenv("ENTRENO_DORADO") != "" {
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, exp := filled(b.String()), filled(string(want))
	for i := 0; i < max(len(got), len(exp)); i++ {
		g, e := "(nada)", "(nada)"
		if i < len(got) {
			g = got[i]
		}
		if i < len(exp) {
			e = exp[i]
		}
		if g != e {
			t.Fatalf("línea %d:\n%s\nquería\n%s", i+1, g, e)
		}
	}
}

// filled son las líneas de s que no están en blanco: esas las deciden las plantillas de
// la carcasa.
func filled(s string) []string {
	return slices.DeleteFunc(strings.Split(s, "\n"), func(l string) bool { return strings.TrimSpace(l) == "" })
}

// El inicio hace las mismas consultas tenga la rutina los ejercicios que
// tenga, y no pide otra conexión mientras usa una.
func TestHomeBounded(t *testing.T) {
	count := &queryCount{}
	env := newWebEnv(t)
	svc := env.svc
	svc.store.db = oneConn(t, svc.store.db, count)
	monday := time.Date(2026, 11, 2, 19, 30, 0, 0, madrid)
	svc.now = func() time.Time { return monday }
	short := seedHistory(t, svc, monday)[0]
	queries := func() int32 {
		count.n.Store(0)
		home(t, env, "ana")
		return count.n.Load()
	}
	few := queries()
	for _, k := range []string{"back_squat", "romanian_deadlift", "face_pull", "farmer_carry", "leg_press", "hip_thrust"} {
		short.Items = append(short.Items, routineItem{Key: k, Sets: 3, Min: 8, Max: 10, RIR: 2, RestSec: 90})
	}
	if _, err := svc.store.saveRoutine(context.Background(), "ana", short); err != nil {
		t.Fatal(err)
	}
	many := queries()
	t.Logf("consultas: %d con 4 ejercicios, %d con 10", few, many)
	if few != many || many > 14 {
		t.Fatalf("consultas del inicio: %d con 4 ejercicios y %d con 10", few, many)
	}
}
