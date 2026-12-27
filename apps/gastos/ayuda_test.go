package gastos

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/hora"
	"homeserver/platform/ops"
)

// Datos de ejemplo genéricos (el repositorio es público): conceptos, tiendas y
// suscripciones inventadas o de marcas conocidas, nunca de nadie.

// at es una hora del lunes 9 de noviembre de 2026, el día de los tests.
func at(h, m int) time.Time { return time.Date(2026, 11, 9, h, m, 0, 0, hora.Madrid) }

var day = apptest.Day

func near(a, b float64) bool { return math.Abs(a-b) < 0.005 }

// testApp es la app montada con la base de datos de pruebas, a mediodía.
type testApp struct {
	t    *testing.T
	env  *app.Env
	logs *apptest.Log
	svc  *service
	reg  *ops.Registry
	c    *apptest.Clock
	url  string
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	env, logs := apptest.NewEnv(t, Spec())
	c := apptest.NewClock(at(12, 0))
	svc := newService(env, c.Now)
	o := newOps(env, svc)
	o.reg.Mount()
	if err := addWeb(env, o); err != nil {
		t.Fatal(err)
	}
	return &testApp{t: t, env: env, logs: logs, svc: svc, reg: o.reg, c: c, url: apptest.Serve(t, env)}
}

func (e *testApp) get(path, user string) (int, string) {
	e.t.Helper()
	code, _, body := apptest.Do(e.t, "GET", e.url+path, user, nil)
	return code, body
}

func (e *testApp) post(path, user string, form url.Values) (code int, location, body string) {
	e.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	var h http.Header
	code, h, body = apptest.Do(e.t, "POST", e.url+path, user, form)
	return code, h.Get("Location"), body
}

// seed apunta a ana unos meses de ejemplo.
func (e *testApp) seed() {
	e.t.Helper()
	ctx := context.Background()
	must := func(err error) {
		e.t.Helper()
		if err != nil {
			e.t.Fatal(err)
		}
	}
	pets, err := e.svc.addCategory(ctx, "ana", "Mascotas", 4000)
	must(err)
	_, _, err = e.svc.addRule(ctx, "ana", "veterinario", pets, false)
	must(err)
	c, err := e.svc.loadCats(ctx, "ana")
	must(err)
	must(e.svc.setBudgets(ctx, "ana", map[int64]int64{c.byKey["comida"].ID: 35000, c.byKey["ocio"].ID: 12000, c.byKey["transporte"].ID: 9000}))
	add := func(d time.Time, kind string, amount float64, concept, cat, account, note, origin string) {
		e.t.Helper()
		x, _ := c.find(cat)
		_, err := e.svc.addMovement(ctx, "ana", movInput{Kind: kind, Day: d, Cents: cents(amount), Concept: concept, CatID: x.ID, Account: account, Note: note, Origin: origin})
		must(err)
	}
	today := e.svc.today()
	ago := func(n int) time.Time { return today.AddDate(0, 0, -n) }
	add(ago(0), kindExpense, 23.4, "Gasolinera de ejemplo", "transporte", "Tarjeta", "", originWeb)
	add(ago(0), kindExpense, 3.2, "Café", "ocio", "Efectivo", "", originAssistant)
	add(ago(1), kindExpense, 87.65, "Supermercado del barrio", "comida", "Tarjeta", "compra de la semana", originWeb)
	add(ago(2), kindExpense, 12.99, "Plataforma de ejemplo", keySubs, "Tarjeta", "", originSub)
	add(ago(3), kindExpense, 164, "Cena con amigos en un restaurante con un nombre muy largo para ver cómo se parte", "ocio", "Tarjeta", "", originWeb)
	add(ago(4), kindExpense, 210, "Supermercado grande", "comida", "Tarjeta", "", originWeb)
	add(ago(5), kindExpense, 42, "Pienso y veterinario", "mascotas", "", "", originWeb)
	add(ago(6), kindExpense, 18, "Regalo", keyOther, "", "", originWeb)
	add(ago(8), kindIncome, 1650, "Nómina", keyIncome, "Cuenta de ejemplo", "", originWeb)
	add(ago(8), kindIncome, 25, "Devolución de una compra", "ropa", "", "", originWeb)
	for i := 1; i <= 5; i++ {
		m, n := time.Date(2026, time.Month(11-i), 1, 0, 0, 0, 0, time.UTC), float64(i)
		add(m.AddDate(0, 0, 2), kindIncome, 1650, "Nómina", keyIncome, "", "", originWeb)
		add(m.AddDate(0, 0, 4), kindExpense, 300+n*20, "Supermercado", "comida", "", "", originWeb)
		add(m.AddDate(0, 0, 9), kindExpense, 650, "Alquiler", "vivienda", "", "", originWeb)
		add(m.AddDate(0, 0, 14), kindExpense, 80-n*5, "Cine y cena", "ocio", "", "", originWeb)
	}
	for _, x := range []subInput{
		{Name: "Gimnasio de ejemplo", Cents: 3500, Period: "mensual", Next: day("2026-11-05"), Notice: 1},
		{Name: "Plataforma de ejemplo", Cents: 1299, Period: "mensual", Next: day("2026-11-09"), Notice: 3},
		{Name: "Música de ejemplo", Cents: 1099, Period: "mensual", Next: day("2026-11-12")},
		{Name: "Clases semanales", Cents: 1500, Period: "semanal", Next: day("2026-11-16"), Notice: -1},
		{Name: "Seguro del coche de ejemplo", Cents: 42000, Period: "anual", Next: day("2027-03-01"), Notice: 15, CatID: c.byKey["transporte"].ID},
	} {
		_, err := e.svc.addSub(ctx, "ana", x)
		must(err)
	}
}

// id busca en una página el de una de las rutas («/movimiento/») por lo que dice el
// enlace.
func (e *testApp) id(page, route, text string) string {
	e.t.Helper()
	_, body := e.get(page, "ana")
	before, _, ok := strings.Cut(body, text)
	i := strings.LastIndex(before, route)
	if !ok || i < 0 {
		e.t.Fatalf("%s: no hay un enlace a %s con %q", page, route, text)
	}
	id, _, _ := strings.Cut(before[i+len(route):], `"`)
	return id
}
