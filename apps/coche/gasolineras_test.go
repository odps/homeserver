package coche

import (
	"context"
	"errors"
	"net/url"
	"os"
	"slices"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/netguard"
)

func TestFuelSource(t *testing.T) {
	c := apptest.NewClock(testNow())
	fm := newFakeMinisterio(t)
	f := newFuelSource(fm.URL+"/PreciosCarburantes", fm.Listener.Addr().String())
	f.now = c.Now
	ctx := context.Background()

	ms, err := f.municipios(ctx)
	if err != nil || len(ms) != 124 || ms[0].ID != 7214 || ms[0].Name != "Valencia" || ms[0].Province != "Valencia / València" {
		t.Fatalf("municipios: %d %+v %v", len(ms), ms[:1], err)
	}

	p, err := f.stations(ctx, 7214)
	if err != nil {
		t.Fatal(err)
	}
	// La de venta restringida no sale; el AdBlue no es un carburante.
	if len(p.Stations) != 4 || !p.Fetched.Equal(c.Now()) || !p.Updated.Equal(time.Date(2026, 11, 6, 11, 30, 0, 0, madrid)) {
		t.Fatalf("estaciones: %d %v %v", len(p.Stations), p.Fetched, p.Updated)
	}
	s := p.Stations[1]
	if s.ID != "2" || s.Brand != "BAJOCOSTE EJEMPLO" || s.Address != "Calle Falsa, 123" || s.Town != "Valencia" || s.Hours != "L-D: 24H" ||
		s.Prices["g95"] != 1.399 || s.Prices["goa"] != 1.349 || s.Prices["g98"] != 1.559 || len(s.Prices) != 3 {
		t.Fatalf("estación: %+v", s)
	}
	best, avg := p.cheapest("g95", 2)
	if len(best) != 2 || best[0].Brand != "BAJOCOSTE EJEMPLO" || best[1].Price != 1.459 || !near(avg, (1.459+1.399+1.519+1.489)/4) {
		t.Fatalf("más baratas: %+v %v", best, avg)
	}
	if best, _ := p.cheapest("goa", 5); len(best) != 3 || best[0].Brand != "LA DEL PUEBLO" {
		t.Fatalf("diésel: %+v", best)
	}
	if best, avg := p.cheapest("glp", 5); best != nil || avg != 0 {
		t.Fatal("GLP: ninguna")
	}

	// Si falla, se espera antes de volver a pedir.
	fm.set(func(f *fakeMinisterio) { f.fail = true })
	before := fm.count("/EstacionesTerrestres/FiltroMunicipio/7214")
	if _, err := f.stations(ctx, 7214); !errors.Is(err, errSourceWait) {
		t.Fatalf("caído: %v", err)
	}
	if _, err := f.stations(ctx, 7214); !errors.Is(err, errSourceWait) || fm.count("/EstacionesTerrestres/FiltroMunicipio/7214") != before+1 {
		t.Fatal("tras un fallo se vuelve a pedir enseguida")
	}
	if st := f.state(); st.Err != "error 503" || st.Until.Sub(c.Now()) != 5*time.Minute {
		t.Fatalf("estado: %+v", st)
	}
	fm.set(func(f *fakeMinisterio) { f.fail = false })
	c.Add(6 * time.Minute)
	if _, err := f.stations(ctx, 7214); err != nil || f.state().Err != "" {
		t.Fatalf("pasada la espera vuelve: %v", err)
	}
	if _, err := f.stations(ctx, 0); err == nil {
		t.Fatal("municipio 0")
	}
}

// En producción, solo por HTTPS al Ministerio, y nunca a la red local.
func TestAllowedHosts(t *testing.T) {
	f := newFuelSource(defaultFuelURL)
	for raw, want := range map[string]error{
		"http://sedeaplicaciones.minetur.gob.es/x": netguard.ErrURL, "https://evil.example/x": netguard.ErrHost,
		"https://sedeaplicaciones.minetur.gob.es.evil.example/": netguard.ErrHost, "https://otro.minetur.gob.es/": netguard.ErrHost,
		"https://localhost:1/x": netguard.ErrBlocked, "https://192.168.1.10/": netguard.ErrBlocked, "https://100.101.102.103/": netguard.ErrBlocked, "https://[::1]/": netguard.ErrBlocked,
	} {
		if _, err := f.http.Get(raw); !errors.Is(netguard.Reason(err), want) {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if u, err := url.Parse(defaultFuelURL); err != nil || !slices.Contains(fuelHosts, u.Host) {
		t.Errorf("%s no está permitida", defaultFuelURL)
	}
}

// Contra el servicio de verdad: COCHE_LIVE=1 go test ./apps/coche -run Live -v
func TestLive(t *testing.T) {
	if os.Getenv("COCHE_LIVE") == "" {
		t.Skip("sin COCHE_LIVE")
	}
	f, ctx := newFuelSource(defaultFuelURL), context.Background()
	ms, err := f.municipios(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d municipios; buscar «valencia»: %+v", len(ms), searchMunicipios(ms, "valencia", 3))
	p, err := f.stations(ctx, defaultMunicipio.ID)
	if err != nil {
		t.Fatal(err)
	}
	best, avg := p.cheapest("g95", 3)
	t.Logf("%d estaciones, precios de %v; gasolina 95 media %.3f; la más barata %+v", len(p.Stations), p.Updated, avg, best)
	if len(p.Stations) == 0 || len(best) == 0 || p.Updated.IsZero() {
		t.Fatal("respuesta vacía")
	}
}
