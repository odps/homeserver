package habitos

import (
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/fmtes"
)

// Datos de ejemplo genéricos (el repositorio es público): hábitos corrientes
// y notas inventadas.

// El jueves 12 de noviembre de 2026 a mediodía (hora de Madrid).
func testNow() time.Time { return time.Date(2026, 11, 12, 12, 0, 0, 0, madrid) }

// at es una hora de hoy en Madrid.
func at(hh, mm int) time.Time {
	n := testNow()
	return time.Date(n.Year(), n.Month(), n.Day(), hh, mm, 0, 0, madrid)
}

// ago es el día de hace n días (respecto a testNow).
func ago(n int) time.Time { return fmtes.Day(testNow()).Add(-time.Duration(n) * dayUnit) }

// testApp es la app montada con la base de datos de pruebas y un reloj parado en testNow.
type testApp struct {
	t    *testing.T
	env  *app.Env
	logs *apptest.Log
	svc  *service
	c    *apptest.Clock
	url  string
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	env, logs := apptest.NewEnv(t, Spec())
	c := apptest.NewClock(testNow())
	svc := newService(env, c.Now)
	newOps(env, svc).Mount()
	addTools(env, svc)
	if _, err := newWeb(env, svc); err != nil {
		t.Fatal(err)
	}
	return &testApp{t, env, logs, svc, c, apptest.Serve(t, env)}
}

func newTestService(t *testing.T) (*service, *apptest.Clock) {
	t.Helper()
	e := newTestApp(t)
	return e.svc, e.c
}

// mk es un hábito de ejemplo creado hace created días.
func mk(id int64, name, kind string, target float64, f freq, created int) habit {
	return habit{ID: id, Created: ago(created).Add(10 * time.Hour), habitData: habitData{Name: name, Kind: kind, Target: target, Freq: f}}
}

// marked son marcas de los días de hace n días (cantidad 1).
func marked(days ...int) marks {
	m := marks{}
	for _, n := range days {
		m[fmtes.ISODay(ago(n))] = 1
	}
	return m
}
