package cartera

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func madridAt(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, madrid)
	if err != nil {
		panic(err)
	}
	return t
}

// TestQuoteDue: a Yahoo se le pide con la bolsa abierta y, cerrada, solo lo
// que falte del cierre. El 6-11-2026 es viernes.
func TestQuoteDue(t *testing.T) {
	stock := func(id string) asset { return asset{assetData: assetData{Kind: "accion", SourceID: id}} }
	fund := asset{assetData: assetData{Kind: "fondo", SourceID: "0P0000EJEM.F"}}
	for _, x := range []struct {
		name       string
		a          asset
		now, asked string
		want       bool
	}{
		{"Madrid abierta", stock("EJEM.MC"), "2026-11-06 12:00", "2026-11-06 11:45", true},
		{"Madrid, justo antes de abrir", stock("EJEM.MC"), "2026-11-06 08:50", "2026-11-06 08:35", true},
		{"Madrid de madrugada", stock("EJEM.MC"), "2026-11-06 03:00", "2026-11-05 18:40", false},
		{"Madrid, el cierre con margen", stock("EJEM.MC"), "2026-11-06 18:30", "2026-11-06 18:15", true},
		{"Madrid, una última vez tras el margen", stock("EJEM.MC"), "2026-11-06 18:45", "2026-11-06 18:30", true},
		{"Madrid cerrada", stock("EJEM.MC"), "2026-11-06 19:00", "2026-11-06 18:45", false},
		{"Madrid el sábado", stock("EJEM.MC"), "2026-11-07 12:00", "2026-11-06 18:45", false},
		{"Madrid el domingo sin el cierre del viernes", stock("EJEM.MC"), "2026-11-08 12:00", "2026-11-06 16:00", true},
		{"nunca pedida, en domingo", stock("EJEM.MC"), "2026-11-08 12:00", "", true},
		{"Nueva York abre a las 15:30 de Madrid", stock("ACME"), "2026-11-06 15:40", "2026-11-05 23:15", true},
		{"Nueva York por la mañana", stock("ACME"), "2026-11-06 12:00", "2026-11-05 23:15", false},
		{"Nueva York con guion", stock("ACME-B"), "2026-11-07 12:00", "2026-11-06 23:15", false},
		// Del 25-10 al 1-11 Europa ya ha cambiado la hora y Estados Unidos no.
		{"Nueva York, semana del cambio de hora", stock("ACME"), "2026-10-26 14:35", "2026-10-23 23:15", true},
		{"bolsa que no está en la tabla", stock("EJEM.XX"), "2026-11-08 03:00", "2026-11-08 02:45", true},
		{"otro tipo", asset{assetData: assetData{Kind: "otro", SourceID: "EJC-EUR"}}, "2026-11-08 03:00", "2026-11-08 02:45", true},
		{"fondo, cada hora", fund, "2026-11-06 22:00", "2026-11-06 21:30", false},
		{"fondo, pasada la hora", fund, "2026-11-06 22:00", "2026-11-06 21:00", true},
		{"fondo en domingo", fund, "2026-11-08 12:00", "2026-11-07 23:00", false},
	} {
		var asked time.Time
		if x.asked != "" {
			asked = madridAt(x.asked)
		}
		if got := quoteDue(x.a, madridAt(x.now), asked); got != x.want {
			t.Errorf("%s: %v", x.name, got)
		}
	}
}

// TestClosedMarket: el fin de semana no se pide nada de bolsa, y las alertas
// de ese activo siguen funcionando, también al abrir el lunes.
func TestClosedMarket(t *testing.T) {
	svc, fm, c := newTestService(t)
	ctx := context.Background()
	const chart, ticker = "/v8/finance/chart", "/0/public/Ticker"
	acme, _, err := svc.addFound(ctx, "ana", "yahoo:ACME", "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	// La cripto, de otra persona: ana solo tiene bolsa.
	if _, _, err := svc.addFound(ctx, "luis", "kraken:XBTEUR", "", "", true); err != nil {
		t.Fatal(err)
	}
	c.Set(madridAt("2026-11-07 00:05")) // sábado: Nueva York ya ha cerrado
	svc.tasks.Pass(ctx)                 // el cierre y los históricos
	charts, tickers := fm.count(chart), fm.count(ticker)
	for range 8 {
		c.Add(15 * time.Minute)
		svc.tasks.Pass(ctx)
	}
	if n := fm.count(chart) - charts; n != 0 {
		t.Fatalf("pide %d veces a Yahoo con la bolsa cerrada", n)
	}
	if n := fm.count(ticker) - tickers; n != 8 {
		t.Fatalf("las criptos cotizan siempre: %d peticiones a Kraken", n)
	}

	// Una alerta que ya se cumple salta aunque la bolsa siga cerrada…
	if _, err := svc.store.addAlert(ctx, "ana", alert{AssetID: acme.ID, alertData: alertData{Kind: alertAbove, Threshold: 100}}); err != nil {
		t.Fatal(err)
	}
	c.Add(15 * time.Minute)
	svc.tasks.Pass(ctx)
	if got, _ := svc.store.takeNotices(ctx, "ana", c.Now()); len(got) != 1 || !strings.Contains(got[0].Text, "ACME ha superado 100") {
		t.Fatalf("alerta con la bolsa cerrada: %+v", got)
	}
	// …y una de un precio nuevo, en la primera pasada del lunes con la bolsa abierta.
	if _, err := svc.store.addAlert(ctx, "ana", alert{AssetID: acme.ID, alertData: alertData{Kind: alertBelow, Threshold: 95}}); err != nil {
		t.Fatal(err)
	}
	fm.set(func(f *fakeMarket) { f.yahoo["ACME"] = [3]float64{90, 110} })
	c.Set(madridAt("2026-11-09 12:00"))
	svc.tasks.Pass(ctx)
	charts = fm.count(chart)
	c.Set(madridAt("2026-11-09 15:20"))
	svc.tasks.Pass(ctx)
	if n := fm.count(chart) - charts; n != 1 {
		t.Fatalf("al abrir: %d peticiones", n)
	}
	if got, _ := svc.store.takeNotices(ctx, "ana", c.Now()); len(got) != 1 || !strings.Contains(got[0].Text, "ACME ha bajado de 95") {
		t.Fatalf("alerta al abrir: %+v", got)
	}
}

// TestQuoteWrites: una cotización que no cambia solo se guarda cada media hora.
func TestQuoteWrites(t *testing.T) {
	svc, fm, c := newTestService(t)
	ctx := context.Background()
	if _, _, err := svc.addFound(ctx, "ana", "kraken:XBTEUR", "", "", true); err != nil {
		t.Fatal(err)
	}
	svc.tasks.Pass(ctx)
	// xmin cambia con cada escritura de la fila.
	version := func() (v string) {
		if err := svc.store.db.QueryRow(ctx, `SELECT xmin::text FROM quotes`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	last, writes := version(), 0
	step := func() {
		c.Add(5 * time.Minute)
		svc.tasks.Pass(ctx)
		if v := version(); v != last {
			last = v
			writes++
		}
	}
	for range 5 {
		step()
	}
	if writes != 0 {
		t.Fatalf("%d escrituras sin cambiar el precio", writes)
	}
	step()
	if writes != 1 {
		t.Fatal("a la media hora se tiene que apuntar que sigue igual")
	}
	fm.set(func(f *fakeMarket) { f.kraken["XBTEUR"] = [2]float64{60001, 58000} })
	step()
	if q, _ := svc.store.quotes(ctx, "ana"); writes != 2 {
		t.Fatalf("no guarda el precio nuevo: %+v", q)
	}
}

func TestWorthSaving(t *testing.T) {
	old := quote{Price: 10, Prev: 9, Currency: "EUR", At: madridAt("2026-11-06 23:20")}
	for name, x := range map[string]struct {
		q    quote
		want bool
	}{
		"igual":       {quote{10, 9, "EUR", madridAt("2026-11-06 23:45")}, false},
		"más vieja":   {quote{10, 9, "EUR", madridAt("2026-11-06 22:00")}, false},
		"otro precio": {quote{10.01, 9, "EUR", old.At}, true},
		"otro cierre": {quote{10, 9.5, "EUR", old.At}, true},
		"otra moneda": {quote{10, 9, "USD", old.At}, true},
		"otro día":    {quote{10, 9, "EUR", madridAt("2026-11-07 00:01")}, true},
		"media hora":  {quote{10, 9, "EUR", old.At.Add(30 * time.Minute)}, true},
	} {
		if got := old.worthSaving(x.q); got != x.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// TestYahooPause: en producción la tarea separa las peticiones a Yahoo,
// también entre las cotizaciones y los históricos.
func TestYahooPause(t *testing.T) {
	if s := newService(store{}, nil, slog.New(slog.DiscardHandler), time.Now); s.yahooGap <= 0 {
		t.Fatal("la pausa entre peticiones a Yahoo está apagada")
	}
	svc, fm, c := newTestService(t)
	var mu sync.Mutex
	var times []time.Time
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		fm.serve(w, r)
	}))
	t.Cleanup(proxy.Close)
	urls := testURLs(fm)
	urls.Yahoo = proxy.URL
	svc.market = newMarket(urls, fm.Listener.Addr().String(), proxy.Listener.Addr().String())
	svc.market.now = c.Now
	ctx := context.Background()
	for _, ref := range []string{"yahoo:ACME", "yahoo:EJEM.AS"} {
		if _, _, err := svc.addFound(ctx, "ana", ref, "", "", true); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	times = nil
	mu.Unlock()
	svc.yahooGap = 60 * time.Millisecond
	c.Set(madridAt("2026-11-09 16:00"))
	svc.tasks.Pass(ctx)
	mu.Lock()
	defer mu.Unlock()
	if len(times) != 4 {
		t.Fatalf("%d peticiones: dos cotizaciones y dos históricos", len(times))
	}
	for i := 1; i < len(times); i++ {
		if d := times[i].Sub(times[i-1]); d < 50*time.Millisecond {
			t.Errorf("petición %d a los %v de la anterior", i, d)
		}
	}
}

// TestNextRound: se duerme hasta lo siguiente, y lo que se empieza a seguir
// adelanta la pasada.
func TestNextRound(t *testing.T) {
	svc, _, c := newTestService(t)
	ctx := context.Background()
	in := func() time.Duration { return svc.tasks.Next().Sub(c.Now()) }
	if in() != 0 {
		t.Fatal("la primera pasada es ya")
	}
	svc.tasks.Pass(ctx)
	if d := in(); d != idleCheck {
		t.Fatalf("sin ningún activo: %v", d)
	}
	a, _, err := svc.addFound(ctx, "ana", "yahoo:ACME", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if in() != 0 {
		t.Fatal("un activo nuevo no adelanta la pasada")
	}
	c.Add(time.Hour)
	svc.tasks.Pass(ctx)
	if d := in(); d != idleCheck {
		t.Fatalf("un activo que ni se tiene ni se sigue: %v", d)
	}
	if err := svc.setWatch(ctx, "ana", a.ID, true); err != nil {
		t.Fatal(err)
	}
	if in() > 5*time.Minute {
		t.Fatalf("al seguirlo: %v", in())
	}
	c.Add(15 * time.Minute)
	svc.tasks.Pass(ctx)
	if d := in(); d != every[sourceYahoo] {
		t.Fatalf("solo con Yahoo: %v", d)
	}
	c.Set(madridAt("2026-11-06 23:55"))
	svc.tasks.Pass(ctx)
	if d := in(); d != 5*time.Minute {
		t.Fatalf("lo diario, a medianoche: %v", d)
	}
}

// TestUnfinishedRound: si la pasada entra en pánico a medias, se repite entera, no se
// da por hecha.
func TestUnfinishedRound(t *testing.T) {
	svc, fm, c := newTestService(t)
	ctx := context.Background()
	btc, _, err := svc.addFound(ctx, "ana", "kraken:XBTEUR", "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	svc.tasks.Pass(ctx)
	fm.set(func(f *fakeMarket) { f.kraken["XBTEUR"] = [2]float64{70000, 58000} })
	if _, err := svc.store.addAlert(ctx, "ana", alert{AssetID: btc.ID, alertData: alertData{Kind: alertAbove, Threshold: 65000}}); err != nil {
		t.Fatal(err)
	}
	c.Add(5 * time.Minute)
	good := svc.market
	svc.market = nil // entra en pánico con lo de Kraken ya apuntado como pedido
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("la prueba no comprueba nada")
			}
		}()
		svc.tasks.Pass(ctx)
	}()
	svc.market = good
	svc.tasks.Pass(ctx)
	if n, err := svc.store.takeNotices(ctx, "ana", c.Now()); err != nil || len(n) != 1 {
		t.Fatalf("no repite la pasada: %+v %v", n, err)
	}
}

// TestExchangeRetry: si no se consiguen los cambios de divisas, se vuelven a pedir ese
// mismo día, y mientras los precios siguen a su ritmo.
func TestExchangeRetry(t *testing.T) {
	svc, fm, c := newTestService(t)
	ctx := context.Background()
	if _, _, err := svc.addFound(ctx, "ana", "kraken:XBTEUR", "", "", true); err != nil {
		t.Fatal(err)
	}
	fx := svc.market.urls.FX
	svc.market.urls.FX = "http://127.0.0.1:1" // no responde nadie
	svc.tasks.Pass(ctx)
	if got, _ := svc.store.fx(ctx); !got.last().IsZero() {
		t.Fatal("la prueba no comprueba nada")
	}
	svc.market.urls.FX = fx
	tickers := fm.count("/0/public/Ticker")
	for range 12 {
		c.Add(5 * time.Minute)
		svc.tasks.Pass(ctx)
	}
	if n := fm.count("/0/public/Ticker") - tickers; n != 12 {
		t.Errorf("%d peticiones a Kraken en una hora", n)
	}
	if got, _ := svc.store.fx(ctx); got.last().IsZero() {
		t.Error("no vuelve a pedir los cambios")
	}
}
