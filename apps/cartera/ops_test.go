package cartera

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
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

func (e *testApp) portfolio(user string) (out portfolioDTO) {
	e.t.Helper()
	e.op(user, "portfolio.get", obj{}, 200, &out)
	return out
}

// buy añade un activo de su fuente y apunta una compra; con qty 0, solo lo sigue.
func (e *testApp) buy(user, ref string, on time.Time, qty, price float64) asset {
	e.t.Helper()
	a, _, err := e.svc.addFound(e.t.Context(), user, ref, "", "", qty == 0)
	if err == nil && qty > 0 {
		_, err = e.svc.addOp(e.t.Context(), user, opInput{AssetID: a.ID, Kind: opBuy, Day: on, Qty: qty, Price: price, Platform: "Kraken"})
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

func (e *testApp) alerts(user string) []alert {
	e.t.Helper()
	list, err := e.svc.store.alerts(e.t.Context(), user)
	if err != nil {
		e.t.Fatal(err)
	}
	return list
}

func (e *testApp) calls() (n int) {
	e.fm.set(func(f *fakeMarket) {
		for _, x := range f.calls {
			n += x
		}
	})
	return n
}

func TestOpsPortfolio(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	e.op("", "portfolio.get", obj{}, 401, nil)
	if body := e.op("ana", "portfolio.get", obj{}, 200, nil); body !=
		`{"value_cents":0,"cost_cents":0,"gain_cents":0,"gain_pct":0,"total_gain_cents":0,"positions":[],"watched":[],"alerts":[],"chart":[],"warnings":[]}` {
		t.Fatalf("sin nada: %s", body)
	}

	btc := e.buy("ana", "kraken:XBTEUR", day("2026-03-02"), 0.5, 40000)
	acme := e.buy("ana", "yahoo:ACME", day("2026-10-01"), 10, 100)
	sold := e.buy("ana", "yahoo:EJEM.AS", day("2026-10-01"), 1, 70)
	if _, err := e.svc.addOp(ctx, "ana", opInput{AssetID: sold.ID, Kind: opSell, Day: day("2026-10-02"), Qty: 1, Price: 80}); err != nil {
		t.Fatal(err)
	}
	e.buy("ana", "kraken:ETHEUR", time.Time{}, 0, 0)
	e.svc.setWatch(ctx, "ana", btc.ID, true)
	e.svc.setWatch(ctx, "ana", acme.ID, true)
	if _, _, err := e.svc.addManual(ctx, "ana", "RARO", "", "otro", "USD", 0, true); err != nil {
		t.Fatal(err)
	}
	e.svc.tasks.Pass(ctx) // los cambios de divisas
	before := e.calls()

	p := e.portfolio("ana")
	// 0,5 BTC a 60.000 (abrió a 58.000) y 10 ACME a 110 $ (cerró a 108), con el euro a 1,10 $.
	if p.ValueCents != 3000000+100000 || p.CostCents != 2000000+90909 || p.GainCents != 1000000+9091 || p.TotalGainCents != p.GainCents+1000 || p.DayCents != 100000+1818 {
		t.Errorf("resumen: %+v", p)
	}
	if len(p.Positions) != 2 || p.Positions[0].AssetID != btc.UID || p.Positions[1].AssetID != acme.UID {
		t.Fatalf("posiciones, de mayor a menor y sin lo vendido: %+v", p.Positions)
	}
	x := p.Positions[1]
	if x.Symbol != "ACME" || x.Quantity != 10 || x.Currency != "USD" || x.Price != 110 || x.PriceFrom != "market" || !x.PriceAt.Equal(testNow()) ||
		*x.ValueCents != 100000 || *x.GainCents != 9091 || *x.GainPct != 10 || x.DayPct != 1.85 {
		t.Errorf("ACME: %+v", x)
	}
	var names []string
	for _, w := range p.Watched {
		names = append(names, fmt.Sprint(w.Symbol, " ", w.Price, w.Currency, w.PriceFrom))
	}
	if got := strings.Join(names, ", "); got != "ACME 110USDmarket, BTC 60000EURmarket, ETH 2000EURmarket, RARO 0USD" {
		t.Errorf("seguidos: %s", got)
	}
	last := p.Chart[len(p.Chart)-1]
	if len(p.Chart) != chartDays+1 || last.Day != "2026-11-06" || last.ValueCents != p.ValueCents || last.CostCents != p.CostCents {
		t.Errorf("gráfica: %d puntos, el último %+v", len(p.Chart), last)
	}
	if n := e.calls(); n != before {
		t.Errorf("mirar la cartera pide precios por la red: %d veces", n-before)
	}
	if got := e.portfolio("luis"); len(got.Positions)+len(got.Watched)+len(got.Alerts)+len(got.Chart) != 0 || got.ValueCents != 0 {
		t.Errorf("luis ve lo de ana: %+v", got)
	}

	// La huella cambia con lo que no pasa por changes, y solo entonces.
	ask := func(tag string) (int, string) {
		code, h, _ := apptest.API(t, e.url, "ana", "portfolio.get", obj{}, "If-None-Match", tag)
		return code, h.Get("ETag")
	}
	_, tag := ask("")
	if code, _ := ask(tag); code != 304 {
		t.Errorf("sin cambios: %d", code)
	}
	e.svc.store.setQuote(ctx, "ana", btc.ID, quote{Price: 60001, Prev: 58000, Currency: "EUR", At: testNow()})
	if code, _ := ask(tag); code != 200 {
		t.Errorf("con otro precio: %d", code)
	}
}

func TestPriceFrom(t *testing.T) {
	now := testNow()
	h := series{Days: []int32{epochDay(day("2026-11-04"))}, Closes: []float64{7}}
	buy := func(px float64) operation {
		return operation{AssetID: 1, Day: day("2026-11-02"), opData: opData{Kind: opBuy, Qty: 1, Price: px, Currency: "EUR"}}
	}
	for want, x := range map[string]struct {
		a    asset
		q    map[int64]quote
		h    map[int64]series
		at   string
		cost float64
	}{
		"market":    {asset{ID: 1, assetData: assetData{Source: sourceKraken}}, map[int64]quote{1: {Price: 8, At: now}}, nil, "2026-11-06T11:00:00Z", 5},
		"manual":    {asset{ID: 1, assetData: assetData{Source: sourceManual, Manual: 9, ManualAt: now}}, nil, nil, "2026-11-06T11:00:00Z", 5},
		"close":     {asset{ID: 1, assetData: assetData{Source: sourceYahoo}}, nil, map[int64]series{1: h}, "2026-11-04T00:00:00Z", 5},
		"operation": {asset{ID: 1, assetData: assetData{Source: sourceYahoo}}, nil, nil, "0001-01-01T00:00:00Z", 5},
		"":          {asset{ID: 1, assetData: assetData{Source: sourceYahoo}}, nil, nil, "0001-01-01T00:00:00Z", 0},
	} {
		x.a.Currency = "EUR"
		pf := compute([]asset{x.a}, []operation{buy(x.cost)}, x.q, x.h, fxTable{}, now)
		d := positionOf(pf.Positions[0])
		if d.PriceFrom != want || d.PriceAt.Format(time.RFC3339) != x.at || (d.ValueCents == nil) != (want == "") || d.Currency != "EUR" {
			t.Errorf("%q: %+v", want, d)
		}
	}
	if c := cents(1e30); c != maxCents || cents(-1e30) != -maxCents || cents(-12.34) != -1234 {
		t.Errorf("céntimos: %d", c)
	}
	if v := pct2(-0.001); math.Signbit(v) {
		t.Error("sale un -0")
	}
	if v := pct2(math.Inf(1)); math.IsInf(v, 0) {
		t.Error("sale un infinito, que no cabe en JSON")
	}
}

// Lo de otro día no es «hoy», ni en las posiciones ni en lo que se sigue; las criptos no cierran.
func TestDayOfAnotherDay(t *testing.T) {
	e := newTestApp(t)
	for _, ref := range []string{"yahoo:ACME", "kraken:XBTEUR"} {
		a := e.buy("ana", ref, day("2026-11-02"), 1, 100)
		if err := e.svc.setWatch(t.Context(), "ana", a.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	look := func() string {
		p := e.portfolio("ana")
		return fmt.Sprint(p.Positions[0].DayPct, p.Positions[1].DayPct, p.Watched[1].DayPct, p.Watched[0].DayPct)
	}
	if got := look(); got != "3.45 1.85 3.45 1.85" {
		t.Errorf("el mismo día: %s", got)
	}
	e.c.Add(dayUnit)
	if got := look(); got != "3.45 0 3.45 0" {
		t.Errorf("al día siguiente: %s", got)
	}
}

// Dos activos con el mismo símbolo salen siempre en el mismo orden: si no, la lista baila y la
// huella dice que ha cambiado algo.
func TestSameSymbolOrder(t *testing.T) {
	list := []asset{{ID: 1, assetData: assetData{Symbol: "BTC"}}, {ID: 2, assetData: assetData{Symbol: "btc"}}, {ID: 3, assetData: assetData{Symbol: "BTC"}}}
	for range 50 {
		pf := compute(list, nil, nil, nil, fxTable{}, testNow())
		if p := pf.Positions; p[0].Asset.ID != 1 || p[1].Asset.ID != 2 || p[2].Asset.ID != 3 {
			t.Fatalf("orden: %d, %d, %d", p[0].Asset.ID, p[1].Asset.ID, p[2].Asset.ID)
		}
	}
}

// La tarea ya ha visto la alerta encendida, y mientras tanto otro (la web, el móvil) la apaga:
// ni avisa ni la vuelve a encender.
func TestCheckAlertsWaits(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	btc := e.buy("ana", "kraken:XBTEUR", time.Time{}, 0, 0)
	id, err := e.svc.store.addAlert(ctx, "ana", alert{AssetID: btc.ID, alertData: alertData{Kind: alertAbove, Threshold: 1, Repeat: true}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	if err := e.reg.Write(ctx, "ana", func(_ context.Context, tx pgx.Tx) error {
		go func() { _, err := e.svc.checkAlerts(ctx, "ana"); done <- err }()
		for waiting := false; !waiting; { // con el plazo del test
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks h JOIN pg_locks w ON w.locktype = 'advisory' AND NOT w.granted
				AND (w.classid, w.objid, w.objsubid) = (h.classid, h.objid, h.objsubid)
				WHERE h.locktype = 'advisory' AND h.granted AND h.pid = pg_backend_pid())`).Scan(&waiting); err != nil {
				return err
			}
		}
		return e.svc.store.in(tx).setAlertActive(ctx, "ana", id, false)
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a := e.alerts("ana")[0]; a.Active || !a.Fired.IsZero() {
		t.Errorf("la han apagado y queda %+v", a)
	}
	if list, _ := e.svc.store.takeNotices(ctx, "ana", e.c.Now()); len(list) != 0 {
		t.Errorf("ha avisado: %+v", list)
	}
}

func TestOpsCreateAlert(t *testing.T) {
	e := newTestApp(t)
	btc := e.buy("ana", "kraken:XBTEUR", day("2026-03-02"), 0.5, 40000)
	before := e.calls()
	in := obj{"asset_id": btc.UID, "kind": "above", "price": 70000}

	// Repetir con la misma clave contesta lo mismo y no crea otra.
	var out createAlertOut
	first := e.op("ana", "alert.create", in, 200, &out, "Idempotency-Key", "prueba-la-misma-clave")
	if again := e.op("ana", "alert.create", in, 200, nil, "Idempotency-Key", "prueba-la-misma-clave"); again != first || len(e.alerts("ana")) != 1 {
		t.Fatalf("repetida: %s, y quedan %d", again, len(e.alerts("ana")))
	}
	a := out.Alert
	if a.ID == "" || a.Rev == 0 || a.AssetID != btc.UID || a.Symbol != "BTC" || a.Text != "BTC por encima de 70.000 € (una vez)" || !a.Active || !a.FiredAt.IsZero() || a.LastNotice != "" {
		t.Errorf("alerta: %+v", a)
	}
	// Si ya se cumple con lo guardado, salta: una vez se apaga; cada vez, no.
	in = obj{"asset_id": btc.UID, "kind": "below", "price": 61000}
	e.op("ana", "alert.create", in, 200, &out)
	if a := out.Alert; a.Active || !a.FiredAt.Equal(testNow()) || !strings.HasPrefix(a.LastNotice, "📉 BTC ha bajado de 61.000 €: ahora 60.000 €") {
		t.Errorf("ya se cumple: %+v", a)
	}
	in["repeat"] = true
	if e.op("ana", "alert.create", in, 200, &out); !out.Alert.Active || out.Alert.FiredAt.IsZero() || out.Alert.Text != "BTC por debajo de 61.000 € (cada vez)" {
		t.Errorf("cada vez: %+v", out.Alert)
	}
	if list, _ := e.svc.store.takeNotices(t.Context(), "ana", e.c.Now()); len(list) != 2 {
		t.Errorf("avisos: %+v", list)
	}
	if n := e.calls(); n != before {
		t.Errorf("crear una alerta pide precios por la red: %d veces", n-before)
	}
	if p := e.portfolio("ana"); len(p.Alerts) != 3 || p.Alerts[2].ID != out.Alert.ID || p.Alerts[2].Rev != out.Alert.Rev {
		t.Errorf("en la pantalla: %+v", p.Alerts)
	}

	for field, bad := range map[string][]any{"kind": {"", "encima", "day"}, "price": {0, -1, 2e12}} {
		for _, v := range bad {
			in := obj{"asset_id": btc.UID, "kind": "above", "price": 70000}
			in[field] = v
			if body := e.op("ana", "alert.create", in, 400, nil); !strings.Contains(body, `"field":"`+field+`"`) {
				t.Errorf("%s = %v: %s", field, v, body)
			}
		}
	}
	// Lo de otra persona es como lo que no existe.
	for _, id := range []string{btc.UID, noID, "no es un id", ""} {
		e.op("luis", "alert.create", obj{"asset_id": id, "kind": "above", "price": 1}, 404, nil)
	}
	if n := len(e.alerts("ana")) + len(e.alerts("luis")); n != 3 {
		t.Errorf("algo que no vale ha creado alertas: %d", n)
	}
	for range maxAlerts - 3 {
		if _, err := e.svc.store.addAlert(t.Context(), "ana", alert{AssetID: btc.ID, alertData: alertData{Kind: alertAbove, Threshold: 1e6}}); err != nil {
			t.Fatal(err)
		}
	}
	if body := e.op("ana", "alert.create", in, 400, nil); !strings.Contains(body, "Has llegado al máximo de alertas.") {
		t.Errorf("lleno: %s", body)
	}
}

func (e *testApp) operations(user string) []operation {
	e.t.Helper()
	list, err := e.svc.store.ops(e.t.Context(), user)
	if err != nil {
		e.t.Fatal(err)
	}
	return list
}

func TestOpsCreateOperation(t *testing.T) {
	e := newTestApp(t)
	acme := e.buy("ana", "yahoo:ACME", day("2026-10-01"), 10, 100)
	before := e.calls()
	in := obj{"asset_id": acme.UID, "kind": "buy", "day": "2026-11-05", "quantity": 2.5, "price": 104, "fee": 1, "platform": "kraken", "note": "  de prueba "}

	// Repetir con la misma clave contesta lo mismo y no apunta otra.
	var out createOperationOut
	first := e.op("ana", "operation.create", in, 200, &out, "Idempotency-Key", "prueba-la-misma-clave")
	if again := e.op("ana", "operation.create", in, 200, nil, "Idempotency-Key", "prueba-la-misma-clave"); again != first || len(e.operations("ana")) != 2 {
		t.Fatalf("repetida: %s, y hay %d", again, len(e.operations("ana")))
	}
	if p := out.Position; p.AssetID != acme.UID || p.Quantity != 12.5 || p.Currency != "USD" || !slices.Equal(p.Platforms, []string{"Kraken"}) || p.ValueCents == nil {
		t.Errorf("cómo queda: %+v", p)
	}
	want := opData{Kind: opBuy, Qty: 2.5, Price: 104, Fee: 1, Currency: "USD", Platform: "Kraken", Note: "de prueba", Origin: "app"}
	if o := e.operations("ana")[1]; o.opData != want || fmtes.ISODay(o.Day) != "2026-11-05" {
		t.Errorf("guardada: %+v", o)
	}
	if p := e.portfolio("ana"); p.Positions[0].Quantity != 12.5 {
		t.Errorf("en la pantalla: %+v", p.Positions)
	}

	// Cada clase con lo suyo: el total vale por el precio, y una recompensa sin él, lo de ese día.
	for _, x := range []struct {
		in   obj
		want opData
	}{
		{obj{"kind": "sell", "quantity": 2, "total": 230, "currency": "EUR"}, opData{Kind: opSell, Qty: 2, Price: 115, Currency: "EUR"}},
		{obj{"kind": "dividend", "total": 12.4, "fee": 2.36}, opData{Kind: opDividend, Amount: 12.4, Fee: 2.36, Currency: "USD"}},
		{obj{"kind": "reward", "quantity": 0.5}, opData{Kind: opReward, Qty: 0.5, Price: 110, Currency: "USD"}},
		{obj{"kind": "fee", "total": 3}, opData{Kind: opFee, Amount: 3, Currency: "USD"}},
		{obj{"kind": "fee", "quantity": 1}, opData{Kind: opFee, Qty: 1, Currency: "USD"}},
	} {
		x.in["asset_id"], x.in["day"], x.want.Origin = acme.UID, "2026-11-06", "app"
		e.op("ana", "operation.create", x.in, 200, &out)
		list := e.operations("ana")
		if o := list[len(list)-1]; o.opData != x.want {
			t.Errorf("%v: %+v", x.in, o.opData)
		}
	}
	if out.Position.Quantity != 10 { // 12,5 − 2 + 0,5 − 1
		t.Errorf("tras todo: %+v", out.Position)
	}
	if n := e.calls(); n != before {
		t.Errorf("apuntar pide precios por la red: %d veces", n-before)
	}

	n := len(e.operations("ana"))
	for field, bad := range map[string][]any{
		"kind": {"", "compra", "transfer"}, "day": {"", "ayer", "2026-11-07", "1989-12-31", "2026-02-30"}, "quantity": {0, -1, 2e12}, "price": {0, -1},
		"fee": {-1}, "currency": {"euros"}, "asset_id": {noID, "no es un id", ""},
	} {
		for _, v := range bad {
			in := obj{"asset_id": acme.UID, "kind": "buy", "day": "2026-11-05", "quantity": 1, "price": 100}
			in[field] = v
			if body := e.op("ana", "operation.create", in, 400, nil); !strings.Contains(body, `"field":"`+field+`"`) {
				t.Errorf("%s = %v: %s", field, v, body)
			}
		}
	}
	e.op("ana", "operation.create", obj{"asset_id": acme.UID, "kind": "dividend", "day": "2026-11-05"}, 400, nil)
	// Lo de otra persona es como lo que no existe, y no se toca.
	if body := e.op("luis", "operation.create", obj{"asset_id": acme.UID, "kind": "buy", "day": "2026-11-05", "quantity": 1, "price": 1}, 400, nil); !strings.Contains(body, "ya no está en tu cartera") {
		t.Errorf("luis en lo de ana: %s", body)
	}
	if len(e.operations("ana")) != n || len(e.operations("luis")) != 0 {
		t.Error("algo que no vale se ha apuntado")
	}
}

// No sale más de lo que hay, tampoco con fecha de antes; y lo que ya estaba mal no lo impide todo.
func TestOpsSellTooMuch(t *testing.T) {
	e := newTestApp(t)
	acme := e.buy("ana", "yahoo:ACME", day("2026-10-01"), 10, 100)
	e.svc.tasks.Pass(t.Context()) // los cambios de divisas
	sell := func(on string, n float64, want int) string {
		t.Helper()
		return e.op("ana", "operation.create", obj{"asset_id": acme.UID, "kind": "sell", "day": on, "quantity": n, "price": 110}, want, nil)
	}
	if body := sell("2026-11-06", 10.5, 400); !strings.Contains(body, "En esa fecha te quedaban 10, y has puesto 10,5.") || !strings.Contains(body, `"field":"quantity"`) {
		t.Error(body)
	}
	if body := sell("2026-09-30", 1, 400); !strings.Contains(body, "no te quedaba nada") {
		t.Error(body)
	}
	sell("2026-11-05", 7, 200)
	// El 20 de octubre había 10, pero 7 salieron después.
	if body := sell("2026-10-20", 4, 400); !strings.Contains(body, "te quedaban 3,") {
		t.Error(body)
	}
	if body := e.op("ana", "operation.create", obj{"asset_id": acme.UID, "kind": "fee", "day": "2026-11-06", "quantity": 4}, 400, nil); !strings.Contains(body, "te quedaban 3,") {
		t.Error(body)
	}
	// Comprado y vendido el mismo día, y vendido todo con lo que se ve redondeado.
	e.op("ana", "operation.create", obj{"asset_id": acme.UID, "kind": "buy", "day": "2026-11-06", "quantity": 0.123456786, "price": 100}, 200, nil)
	sell("2026-11-06", 3.12345679, 200)
	p := e.portfolio("ana")
	if len(p.Positions) != 0 || len(p.Warnings) != 0 {
		t.Errorf("vendido todo: %+v %v", p.Positions, p.Warnings)
	}
	// En la web se puede dejar algo sin su compra: lo demás se sigue pudiendo apuntar.
	if _, err := e.svc.addOp(t.Context(), "ana", opInput{AssetID: acme.ID, Kind: opSell, Day: day("2026-08-01"), Qty: 5, Price: 90}); err != nil {
		t.Fatal(err)
	}
	e.op("ana", "operation.create", obj{"asset_id": acme.UID, "kind": "buy", "day": "2026-11-06", "quantity": 2, "price": 100}, 200, nil)
	sell("2026-11-06", 2, 200)
	sell("2026-11-06", 1, 400)
}

func TestOpsDeleteAlert(t *testing.T) {
	e := newTestApp(t)
	btc := e.buy("ana", "kraken:XBTEUR", time.Time{}, 0, 0)
	st := e.svc.store
	for _, a := range []alert{{AssetID: btc.ID, alertData: alertData{Kind: alertAbove, Threshold: 70000}}, {alertData: alertData{Kind: alertDay, Threshold: 5}}} {
		if _, err := st.addAlert(t.Context(), "ana", a); err != nil {
			t.Fatal(err)
		}
	}
	list := e.alerts("ana")
	// Ni se toca la de otra persona ni se cuenta que existe.
	e.op("luis", "alert.delete", obj{"id": list[0].UID}, 200, nil)
	e.op("ana", "alert.delete", obj{"id": "1"}, 404, nil)
	if len(e.alerts("ana")) != 2 {
		t.Fatal("ha quitado lo que no debía")
	}
	for range 2 { // la segunda ya no está
		if body := e.op("ana", "alert.delete", obj{"id": list[1].UID}, 200, nil); body != "{}" {
			t.Errorf("quitar: %s", body)
		}
	}
	if left := e.alerts("ana"); len(left) != 1 || left[0].ID != list[0].ID {
		t.Errorf("quedan %+v", left)
	}
}

// Todo lo que escribe en lo que lleva disparadores toma antes que nada el cerrojo del motor: el
// de los disparadores llega con la fila ya cogida, y dos podrían esperarse una a la otra.
func TestOneLock(t *testing.T) {
	e := newTestApp(t)
	st := e.svc.store
	for name, write := range map[string]func(ctx context.Context, a asset, al alert) error{
		"añadir": func(ctx context.Context, _ asset, _ alert) error {
			_, _, err := st.addAsset(ctx, "ana", assetData{Symbol: "OTRO", Source: sourceManual}, false)
			return err
		},
		"editar": func(ctx context.Context, a asset, _ alert) error { return st.updateAsset(ctx, "ana", a) },
		"seguir": func(ctx context.Context, a asset, _ alert) error { return st.setWatch(ctx, "ana", a.ID, true) },
		"borrar": func(ctx context.Context, a asset, _ alert) error { return st.deleteAsset(ctx, "ana", a.ID) },
		"alerta": func(ctx context.Context, _ asset, _ alert) error {
			_, err := st.addAlert(ctx, "ana", alert{alertData: alertData{Kind: alertDay, Threshold: 5}})
			return err
		},
		"encender":      func(ctx context.Context, _ asset, al alert) error { return st.setAlertActive(ctx, "ana", al.ID, true) },
		"saltar":        func(ctx context.Context, _ asset, al alert) error { return st.saveAlertState(ctx, "ana", al) },
		"quitar alerta": func(ctx context.Context, _ asset, al alert) error { return st.deleteAlert(ctx, "ana", al.ID) },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			a, _, err := st.addAsset(ctx, "ana", assetData{Symbol: name, Source: sourceManual, Currency: "EUR"}, false)
			if err != nil {
				t.Fatal(err)
			}
			al := alert{AssetID: a.ID, Active: true, alertData: alertData{Kind: alertAbove, Threshold: 1}}
			if al.ID, err = st.addAlert(ctx, "ana", al); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			var waiting, rows int
			err = e.reg.Write(ctx, "ana", func(_ context.Context, tx pgx.Tx) error {
				go func() { done <- write(ctx, a, al) }()
				for waiting == 0 { // con el plazo del test
					if err := tx.QueryRow(ctx, `SELECT count(DISTINCT w.pid), count(r.relation) FROM pg_locks h
						JOIN pg_locks w ON w.locktype = 'advisory' AND NOT w.granted AND (w.classid, w.objid, w.objsubid) = (h.classid, h.objid, h.objsubid)
						LEFT JOIN pg_locks r ON r.pid = w.pid AND r.mode = 'RowExclusiveLock' AND r.relation IN ('assets'::regclass, 'alerts'::regclass)
						WHERE h.locktype = 'advisory' AND h.granted AND h.pid = pg_backend_pid()`).Scan(&waiting, &rows); err != nil {
						return err
					}
					select {
					case err := <-done:
						done <- err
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

func TestOpsPrivacy(t *testing.T) {
	e := newTestApp(t)
	btc := e.buy("ana", "kraken:XBTEUR", day("2026-03-02"), 0.5, 40000)
	var out createAlertOut
	e.op("ana", "alert.create", obj{"asset_id": btc.UID, "kind": "below", "price": 61234}, 200, &out)
	e.op("ana", "alert.delete", obj{"id": out.Alert.ID}, 200, nil)
	e.op("ana", "alert.create", obj{"asset_id": btc.UID, "kind": "above", "price": 71234}, 200, nil)
	e.op("ana", "alert.create", obj{"asset_id": noID, "kind": "above", "price": 71234}, 404, nil)
	e.op("ana", "operation.create", obj{"asset_id": btc.UID, "kind": "sell", "day": "2026-11-05", "quantity": 0.1234, "price": 51234, "platform": "MiBroker", "note": "secreta"}, 200, nil)
	e.op("ana", "operation.create", obj{"asset_id": btc.UID, "kind": "sell", "day": "2026-11-05", "quantity": 81234, "price": 1}, 400, nil)
	e.portfolio("ana")
	words := []string{"BTC", "XBT", "61234", "61.234", "71234", "71.234", "60.000", "below", "above", "debajo", "encima", "0.1234", "0,1234", "51234", "81234", "81.234", "MiBroker", "secreta", "venta", "sell"}
	for _, table := range []string{"assets", "alerts", "operations", "changes", "idempotency"} {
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
	first, err := migrations.ReadFile("migrations/001_cartera.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, pool, name, fstest.MapFS{"migrations/001_cartera.sql": {Data: first}}, "migrations"); err != nil {
		t.Fatal(err)
	}
	box, err := seal.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	st := store{db: pool, box: box}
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
	insert := func(owner, symbol string) (id int64) {
		t.Helper()
		d := assetData{Symbol: symbol, Name: symbol, Source: sourceManual, Currency: "EUR", Manual: 5}
		if err := pool.QueryRow(ctx, `INSERT INTO assets (owner, key_token, watch, sealed) VALUES ($1, $2, $3, $4) RETURNING id`,
			owner, st.assetToken(d), false, sealed(sealAsset, d)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO operations (owner, asset_id, day, sealed) VALUES ($1, $2, $3, $4)`, owner, id, "2026-11-02",
			sealed(sealOp, opData{Kind: opBuy, Qty: 2, Price: 4, Currency: "EUR"}))
		exec(`INSERT INTO alerts (owner, asset_id, sealed) VALUES ($1, $2, $3)`, owner, id, sealed(sealAlert, alertData{Kind: alertAbove, Threshold: 9}))
		return id
	}
	uno := insert("ana", "UNO")
	insert("luis", "DOS")
	dump := func() (out []string) {
		t.Helper()
		rows, _ := pool.Query(ctx, `SELECT concat_ws('|', id, owner, key_token, watch, created_at, encode(sealed, 'hex')) FROM assets
			UNION ALL SELECT concat_ws('|', id, owner, asset_id, active, crossed, created_at, fired_at, encode(sealed, 'hex')) FROM alerts
			UNION ALL SELECT concat_ws('|', id, owner, asset_id, day, created_at, encode(sealed, 'hex')) FROM operations ORDER BY 1`)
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
	if after := dump(); len(after) != 6 || !slices.Equal(after, before) {
		t.Fatalf("la migración ha cambiado lo que había:\n%q\n%q", before, after)
	}

	// lines son las de changes de una persona, y tienen que cuadrar con lo que hay.
	lines := func(owner string) map[string]int {
		t.Helper()
		var bad int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM (
				SELECT owner, uid, 'asset' entity, rev FROM assets UNION ALL SELECT owner, uid, 'alert', rev FROM alerts) r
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
	if got := lines("ana"); !maps.Equal(got, map[string]int{"asset": 1, "alert": 1}) {
		t.Fatalf("lo que había no está en changes: %v", got)
	}
	was, err := st.alerts(ctx, "ana")
	if err != nil {
		t.Fatal(err)
	}

	// La versión anterior sigue escribiendo.
	tres := insert("ana", "TRES")
	exec(`UPDATE assets SET sealed = $3, watch = $4 WHERE owner = $1 AND id = $2`, "ana", tres, sealed(sealAsset, assetData{Symbol: "TRES B"}), true)
	exec(`UPDATE alerts SET active = $3, crossed = $4, fired_at = $5, sealed = $6 WHERE owner = $1 AND id = $2`, "ana", was[0].ID, false, true, testNow(),
		sealed(sealAlert, alertData{Kind: alertAbove, Threshold: 9, Last: "saltó"}))
	if got := lines("ana"); !maps.Equal(got, map[string]int{"asset": 2, "alert": 2}) {
		t.Fatalf("lo que escribe la anterior: %v", got)
	}
	now, err := st.alerts(ctx, "ana")
	if err != nil || len(now) != 2 || now[0].UID != was[0].UID || now[0].Rev <= was[0].Rev || now[0].Active || now[0].Last != "saltó" {
		t.Fatalf("alertas: %+v %v", now, err)
	}
	exec(`DELETE FROM assets WHERE owner = $1 AND id = $2`, "ana", uno) // y se lleva su alerta
	if got := lines("ana"); !maps.Equal(got, map[string]int{"asset": 1, "alert": 1, "asset borrado": 1, "alert borrado": 1}) {
		t.Fatalf("tras borrar: %v", got)
	}
}

var uuids = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f-]{21}`)

// Los ejemplos que leen también los tests de la app de Android: una cartera inventada.
func TestFixtures(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	// Los ids salen al azar: en los ejemplos, por el orden en que aparecen, y siempre el mismo
	// para la misma cosa.
	fixed := map[string]string{}
	save := func(name, op string, in any, code int) {
		t.Helper()
		body := e.op("ana", op, in, code, nil, "X-Request-Id", "prueba-cartera")
		apptest.Fixture(t, "cartera", name, []byte(uuids.ReplaceAllStringFunc(body, func(id string) string {
			if fixed[id] == "" {
				fixed[id] = fmt.Sprintf("019b5a60-3f1c-7d2a-8a51-%012d", len(fixed)+1)
			}
			return fixed[id]
		})))
	}
	save("portfolio.get-vacia", "portfolio.get", obj{}, 200)

	e.fm.set(func(f *fakeMarket) {
		f.kraken = map[string][2]float64{"XBTEUR": {50120, 49950}, "ETHEUR": {2000, 2100}}
		f.gecko["ejemplo-coin"] = [2]float64{0.00001234, 0}
	})
	start := fmtes.Day(testNow()).AddDate(0, 0, -9)
	btc := e.buy("ana", "kraken:XBTEUR", start, 0.0125, 48900)
	e.buy("ana", "yahoo:ACME", start.AddDate(0, 0, 3), 12, 111.5)
	etf := e.buy("ana", "yahoo:EJEM.AS", start.AddDate(0, 0, 4), 30, 80.5)
	coin := e.buy("ana", "coingecko:ejemplo-coin", start, 150000, 0.00002)
	eth := e.buy("ana", "kraken:ETHEUR", time.Time{}, 0, 0)
	e.svc.setWatch(ctx, "ana", btc.ID, true)
	fund, _, err := e.svc.addManual(ctx, "ana", "FONDOX", "Fondo de ejemplo garantizado de rentabilidad objetivo 2030, clase A acumulación", "fondo", "EUR", 12.5, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.addOp(ctx, "ana", opInput{AssetID: fund.ID, Kind: opBuy, Day: start, Qty: 100.5, Price: 12, Fee: 3}); err != nil {
		t.Fatal(err)
	}
	// Las fuentes falsas dan cierres que no pegan con estos precios.
	for id, x := range map[int64][2]float64{btc.ID: {48900, 120}, eth.ID: {2300, -25}, coin.ID: {0.00002, -0.0000008}, etf.ID: {81.6, -0.2}} {
		var h series
		for i := range 9 {
			h.Days, h.Closes = append(h.Days, epochDay(start)+int32(i)), append(h.Closes, x[0]+x[1]*float64(i))
		}
		if err := e.svc.store.setHistory(ctx, "ana", id, h, fmtes.Day(testNow())); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.svc.addManual(ctx, "ana", "SINPRECIO", "", "otro", "USD", 0, true); err != nil {
		t.Fatal(err)
	}
	// Sin precio (sale el de su compra, sin hora) y en una moneda sin cambio: el total lo avisa.
	odd, _, err := e.svc.addManual(ctx, "ana", "RARO", "", "otro", "SEK", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.addOp(ctx, "ana", opInput{AssetID: odd.ID, Kind: opBuy, Day: start, Qty: 2, Price: 15}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []alert{
		{AssetID: eth.ID, alertData: alertData{Kind: alertDrop, Threshold: 20, Days: 30, Repeat: true}},
		{alertData: alertData{Kind: alertBelow, Threshold: 1000}},
	} {
		if _, err := e.svc.store.addAlert(ctx, "ana", a); err != nil {
			t.Fatal(err)
		}
	}
	e.svc.tasks.Pass(ctx)
	e.c.Add(4 * time.Minute)
	save("alert.create", "alert.create", obj{"asset_id": btc.UID, "kind": "above", "price": 55000, "repeat": true}, 200)
	save("alert.create-ya-se-cumple", "alert.create", obj{"asset_id": eth.UID, "kind": "below", "price": 2050}, 200)
	save("alert.create-rechazo", "alert.create", obj{"asset_id": btc.UID, "kind": "above", "price": 0}, 400)
	save("portfolio.get", "portfolio.get", obj{}, 200)
	save("operation.create", "operation.create", obj{"asset_id": btc.UID, "kind": "buy", "day": "2026-11-05", "quantity": 0.0025, "price": 50000, "fee": 0.5, "platform": "Kraken"}, 200)
	save("operation.create-de-mas", "operation.create", obj{"asset_id": btc.UID, "kind": "sell", "day": "2026-11-06", "quantity": 1.5, "price": 50000}, 400)
	save("operation.create-sin-activo", "operation.create", obj{"asset_id": noID, "kind": "sell", "day": "2026-11-06", "quantity": 1, "price": 5}, 400)
	save("alert.delete", "alert.delete", obj{"id": e.alerts("ana")[0].UID}, 200)
}
