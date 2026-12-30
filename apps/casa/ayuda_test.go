package casa

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/fmtes"
)

// Datos de ejemplo genéricos (el repositorio es público). Los precios del
// 9 de noviembre de 2026 son una respuesta real de REE, recortada
// (testdata); los de otros días, inventados. Nunca se llama a la red real.

// El lunes 9 de noviembre de 2026 a mediodía.
func testNow() time.Time { return time.Date(2026, 11, 9, 12, 0, 0, 0, madrid) }

func at(day string, hh, mm int) time.Time {
	d := day0(day)
	return time.Date(d.Year(), d.Month(), d.Day(), hh, mm, 0, 0, madrid)
}

var day0 = apptest.Day

func near(a, b float64) bool { return math.Abs(a-b) < 0.0005 }

// tomorrowPrices son los precios inventados del 10 de noviembre (€/kWh):
// muy baratos a mediodía y caros por la tarde.
var tomorrowPrices = []float64{0.12, 0.11, 0.10, 0.09, 0.09, 0.10, 0.13, 0.18, 0.22, 0.20, 0.15, 0.08,
	0.06, 0.05, 0.07, 0.12, 0.18, 0.24, 0.30, 0.33, 0.31, 0.26, 0.20, 0.15}

// fixtureReply es la respuesta real de REE del 9 de noviembre de 2026.
func fixtureReply(t *testing.T) reeReply {
	t.Helper()
	b, err := os.ReadFile("testdata/ree_2026-11-09.json")
	if err != nil {
		t.Fatal(err)
	}
	var r reeReply
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// fakeREE hace de apidatos.ree.es.
type fakeREE struct {
	*httptest.Server
	mu        sync.Mutex
	published map[string]bool // días publicados además del 9
	fail      int             // responde este código en vez de los datos
	calls     int
	last      string // última consulta
}

func newFakeREE(t *testing.T) *fakeREE {
	fixture, err := os.ReadFile("testdata/ree_2026-11-09.json")
	if err != nil {
		t.Fatal(err)
	}
	var real map[string]any
	json.Unmarshal(fixture, &real)
	f := &fakeREE{published: map[string]bool{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls++
		f.last = r.URL.RawQuery
		if r.URL.Path != reePath || r.URL.Query().Get("time_trunc") != "hour" || r.URL.Query().Get("geo_ids") != reeGeo {
			http.NotFound(w, r)
			return
		}
		if f.fail != 0 {
			w.WriteHeader(f.fail)
			w.Write([]byte(`{"errors":[{"status":"502","title":"Error Interno"}]}`))
			return
		}
		from, err1 := fmtes.ParseDay(strings.TrimSuffix(r.URL.Query().Get("start_date"), "T00:00"))
		to, err2 := fmtes.ParseDay(strings.TrimSuffix(r.URL.Query().Get("end_date"), "T23:59"))
		if err1 != nil || err2 != nil {
			http.Error(w, "fechas", 400)
			return
		}
		var values []map[string]any
		for d := from; !d.After(to); d = d.Add(dayUnit) {
			switch {
			case fmtes.ISODay(d) == "2026-11-09":
				for _, inc := range real["included"].([]any) {
					m := inc.(map[string]any)
					if m["id"] == reePVPC {
						for _, v := range m["attributes"].(map[string]any)["values"].([]any) {
							values = append(values, v.(map[string]any))
						}
					}
				}
			case f.published[fmtes.ISODay(d)]:
				for i, p := range tomorrowPrices {
					t := midnight(d).Add(time.Duration(i) * time.Hour)
					values = append(values, map[string]any{"value": p * 1000, "datetime": t.Format("2006-01-02T15:04:05.000-07:00")})
				}
			}
		}
		if len(values) == 0 {
			w.WriteHeader(502)
			w.Write([]byte(`{"errors":[{"status":"502","title":"Error Interno","detail":"Los datos solicitados no están disponibles"}]}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"included": []any{
			map[string]any{"type": "PVPC", "id": reePVPC, "attributes": map[string]any{"values": values}},
			map[string]any{"type": "Precio mercado spot", "id": "600", "attributes": map[string]any{"values": []any{map[string]any{"value": 1, "datetime": "2026-11-09T00:00:00.000+01:00"}}}},
		}})
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeREE) set(fn func(*fakeREE)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeREE) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// newTestService da un servicio con base de datos de pruebas y el REE
// falso.
func newTestService(t *testing.T) (*service, *fakeREE, *apptest.Clock) {
	t.Helper()
	e := newTestApp(t)
	return e.svc, e.f, e.c
}

// testApp es la app montada con la base de datos de pruebas y el REE falso, a mediodía.
type testApp struct {
	t    *testing.T
	env  *app.Env
	logs *apptest.Log
	svc  *service
	f    *fakeREE
	c    *apptest.Clock
	url  string
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	env, logs := apptest.NewEnv(t, Spec())
	c := apptest.NewClock(testNow())
	f := newFakeREE(t)
	r := newREE(f.URL, f.Listener.Addr().String())
	r.now = c.Now
	var pending sync.WaitGroup // lo que se pide sin esperar acaba antes de cerrar la base
	t.Cleanup(pending.Wait)
	svc := newService(store{env.DB, env.Box}, r, env.Log, c.Now, func(_ string, fn func(context.Context)) {
		pending.Go(func() { fn(context.Background()) })
	})
	newOps(env, svc).Mount()
	addTools(env, svc)
	if _, err := newWeb(env, svc); err != nil {
		t.Fatal(err)
	}
	return &testApp{t, env, logs, svc, f, c, apptest.Serve(t, env)}
}

func (e *testApp) get(path, user string) (int, string) {
	e.t.Helper()
	code, _, body := apptest.Do(e.t, "GET", e.url+path, user, nil)
	return code, body
}

func (e *testApp) post(path, user string, form url.Values) (int, string, string) {
	e.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	code, h, body := apptest.Do(e.t, "POST", e.url+path, user, form)
	return code, h.Get("Location"), body
}
