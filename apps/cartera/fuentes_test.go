package cartera

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/netguard"
)

func TestSources(t *testing.T) {
	c := apptest.NewClock(testNow())
	fm := newFakeMarket(t, c.Now)
	m := newMarket(testURLs(fm), fm.Listener.Addr().String())
	m.now = c.Now
	ctx := context.Background()

	// Kraken: BTC es XBT; solo pares en euros.
	list, err := m.searchKraken(ctx, "btc")
	if err != nil || len(list) != 1 || list[0].SourceID != "XBTEUR" || list[0].Symbol != "BTC" || list[0].Currency != "EUR" || list[0].ref() != "kraken:XBTEUR" {
		t.Fatalf("buscar en Kraken: %+v %v", list, err)
	}
	if list, _ := m.searchKraken(ctx, "E"); len(list) != 0 {
		t.Fatalf("con una letra no busca por el principio: %+v", list)
	}
	qs, err := m.krakenQuotes(ctx, []string{"XBTEUR", "ETHEUR", "NOEXISTE"})
	if err != nil || len(qs) != 2 || qs["XBTEUR"].Price != 60000 || qs["XBTEUR"].Prev != 58000 || qs["ETHEUR"].Price != 2000 {
		t.Fatalf("cotizaciones de Kraken: %+v %v", qs, err)
	}
	if fm.count("/0/public/Ticker") != 1 || fm.count("/0/public/AssetPairs") != 1 {
		t.Fatal("una sola llamada para todos los pares, y los pares se guardan")
	}
	h, err := m.krakenHistory(ctx, "XBTEUR")
	if err != nil || h.len() != 400 || h.Closes[0] != 30000 {
		t.Fatalf("histórico de Kraken: %d %v", h.len(), err)
	}

	// CoinGecko: la variación de 24 h da el «cierre anterior».
	gl, err := m.searchGecko(ctx, "ejemplo")
	if err != nil || len(gl) != 1 || gl[0].SourceID != "ejemplo-coin" || gl[0].Symbol != "EJC" {
		t.Fatalf("buscar en CoinGecko: %+v %v", gl, err)
	}
	gq, err := m.geckoQuotes(ctx, []string{"ejemplo-coin"})
	if err != nil || !near(gq["ejemplo-coin"].change(), 2.5) {
		t.Fatalf("precio de CoinGecko: %+v %v", gq, err)
	}
	if gh, err := m.geckoHistory(ctx, "ejemplo-coin", 365); err != nil || gh.len() != 200 {
		t.Fatalf("histórico de CoinGecko: %d %v", gh.len(), err)
	}

	// Yahoo: por ISIN, sin índices; la moneda la da el gráfico.
	yl, err := m.searchYahoo(ctx, "IE0000000002")
	if err != nil || len(yl) != 1 || yl[0].SourceID != "EJEM.AS" || yl[0].Kind != "etf" || yl[0].ISIN != "IE0000000002" {
		t.Fatalf("buscar en Yahoo: %+v %v", yl, err)
	}
	info, err := m.yahooChart(ctx, "ACME", "5d")
	if err != nil || info.Currency != "USD" || info.Price != 110 || info.Prev != 108 || info.Kind != "accion" || info.Name != "Acme Corp" {
		t.Fatalf("gráfico de Yahoo: %+v %v", info, err)
	}
	if _, err := m.yahooChart(ctx, "NADA", "5d"); !errors.Is(err, errNoMatch) {
		t.Fatalf("símbolo que no existe: %v", err)
	}
	if st := m.statuses()[sourceYahoo]; st.Err != "" {
		t.Fatal("un 404 no es un fallo de la fuente")
	}

	// Un 429 de Yahoo: se marca el error y se espera, sin reintentar.
	fm.set(func(f *fakeMarket) { f.yahoo429 = true })
	before := fm.count("/v8/finance/chart")
	if _, err := m.yahooChart(ctx, "ACME", "5d"); !errors.Is(err, errSourceWait) {
		t.Fatalf("429: %v", err)
	}
	if _, err := m.yahooChart(ctx, "ACME", "5d"); !errors.Is(err, errSourceWait) || fm.count("/v8/finance/chart") != before+1 {
		t.Fatal("tras un 429 se vuelve a pedir enseguida")
	}
	st := m.statuses()[sourceYahoo]
	if st.Err == "" || st.Until.Sub(c.Now()) < 14*time.Minute {
		t.Fatalf("estado tras el 429: %+v", st)
	}
	fm.set(func(f *fakeMarket) { f.yahoo429 = false })
	c.Add(16 * time.Minute)
	if _, err := m.yahooChart(ctx, "ACME", "5d"); err != nil || m.statuses()[sourceYahoo].Err != "" {
		t.Fatalf("pasada la espera vuelve: %v", err)
	}
	if !m.ready(sourceKraken) {
		t.Fatal("un fallo de Yahoo no afecta a Kraken")
	}

	// Frankfurter.
	r, err := m.fxSeries(ctx, day("2026-11-02"))
	if err != nil || len(r) != 5 || r["2026-11-02"]["USD"] != 1.10 {
		t.Fatalf("cambios: %+v %v", r, err)
	}

	// Referencias: solo fuentes conocidas e ids sin caracteres raros.
	for ref, ok := range map[string]bool{"kraken:XBTEUR": true, "yahoo:EJEM.AS": true, "coingecko:ejemplo-coin": true,
		"manual:X": false, "kraken:": false, "yahoo:../x": false, "yahoo:A B": false, "otra:X": false} {
		if _, _, got := parseRef(ref); got != ok {
			t.Errorf("parseRef(%q) = %v", ref, got)
		}
	}
}

// En producción, solo por HTTPS a las fuentes, y nunca a la red local.
func TestAllowedHosts(t *testing.T) {
	m := newMarket(defaultURLs)
	for raw, want := range map[string]error{
		"http://api.kraken.com/0/public/Ticker": netguard.ErrURL, "https://evil.example/x": netguard.ErrHost, "https://api.kraken.com.evil.example/": netguard.ErrHost,
		"https://localhost:1/x": netguard.ErrBlocked, "https://127.0.0.1/": netguard.ErrBlocked, "https://100.101.102.103/": netguard.ErrBlocked,
	} {
		if _, err := m.http.Get(raw); !errors.Is(netguard.Reason(err), want) {
			t.Errorf("%s: %v", raw, err)
		}
	}
	for _, u := range []string{defaultURLs.Kraken, defaultURLs.Gecko, defaultURLs.Yahoo, defaultURLs.FX} {
		if !slices.Contains(marketHosts, "."+strings.TrimPrefix(u, "https://")) {
			t.Errorf("%s no está entre las permitidas", u)
		}
	}
}
