package agenda

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"homeserver/platform/geo"
)

func TestWeatherInSummary(t *testing.T) {
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/search":
			asked = r.URL.Query().Get("name")
			io.WriteString(w, `{"results":[{"name":"Madrid","latitude":40.42,"longitude":-3.70}]}`)
		case "/v1/forecast":
			io.WriteString(w, `{"current":{"temperature_2m":10,"weather_code":3},"hourly":{"time":["2026-11-03T18:00"],"precipitation_probability":[70]},
				"daily":{"time":["2026-11-03"],"weather_code":[61],"temperature_2m_max":[17],"temperature_2m_min":[9],
				"precipitation_probability_max":[70],"precipitation_sum":[3],"wind_speed_10m_max":[12]}}`)
		}
	}))
	defer srv.Close()
	svc := newTestService(t)
	svc.geo = geo.New()
	svc.geo.Meteo, svc.geo.Geocoding = srv.URL, srv.URL
	ctx := context.Background()
	svc.store.ensureUser(ctx, "ana")
	day := time.Date(2026, 11, 3, 7, 0, 0, 0, madrid)

	// Sin casa ni ciudad, no hay tiempo.
	if text, _ := svc.summary(ctx, "ana", day, false); strings.Contains(text, "Tiempo") {
		t.Fatalf("sin ciudad: %s", text)
	}
	p, _ := svc.store.prefs(ctx, "ana")
	p.Home = "Calle Mayor 3, 28013 Madrid"
	svc.store.savePrefs(ctx, "ana", p)
	text, _ := svc.summary(ctx, "ana", day, false)
	if !strings.Contains(text, "\n\n🌧 Tiempo\n• Madrid: lluvia, 9–17 °C; lluvia probable 18:00–19:00 (70 %)") {
		t.Fatalf("resumen:\n%s", text)
	}
	if asked != "Madrid" {
		t.Fatalf("a Open-Meteo solo debe ir la ciudad, no la dirección: %q", asked)
	}
	if err := svc.changeSettings(ctx, "ana", settingsIn{CiudadTiempo: ptr("Sevilla")}); err != nil {
		t.Fatal(err)
	}
	svc.summary(ctx, "ana", day, false)
	if asked != "Sevilla" {
		t.Fatalf("la ciudad elegida manda: %q", asked)
	}
	// Una dirección no entra como ciudad; si ya estaba guardada (o la escriben
	// en la web), tampoco sale.
	for _, addr := range []string{"Calle Pez 3, 28013 Madrid", "Calle Pez 3", "Calle Pez, Madrid"} {
		if err := svc.changeSettings(ctx, "ana", settingsIn{CiudadTiempo: &addr}); err == nil {
			t.Errorf("acepta %q como ciudad", addr)
		}
	}
	p, _ = svc.store.prefs(ctx, "ana")
	p.WeatherCity = "Calle Pez 3, 28013 Madrid"
	svc.store.savePrefs(ctx, "ana", p)
	svc.summary(ctx, "ana", day, false)
	if asked != "Madrid" {
		t.Fatalf("a Open-Meteo sale %q", asked)
	}
}

// El fallo del tiempo no deja en el registro dónde está la persona.
func TestWeatherErrorWithoutCity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) }))
	svc := newTestService(t)
	svc.geo = geo.New()
	svc.geo.Meteo, svc.geo.Geocoding = srv.URL, srv.URL
	var logged bytes.Buffer
	svc.log = slog.New(slog.NewTextHandler(&logged, nil))
	ctx := context.Background()
	svc.store.ensureUser(ctx, "ana")
	if err := svc.changeSettings(ctx, "ana", settingsIn{CiudadTiempo: ptr("Villainventada")}); err != nil {
		t.Fatal(err)
	}
	svc.weather(ctx, "ana") // no la encuentra
	srv.Close()
	svc.weather(ctx, "ana") // sin red: el error lleva la dirección pedida
	if s := logged.String(); strings.Count(s, "tiempo") != 2 || strings.Contains(s, "Villainventada") {
		t.Fatalf("registro: %s", s)
	}
}

// La ciudad del tiempo sale de la dirección sin el código postal, sin «CP»
// ni el país; la elegida a mano manda.
func TestWeatherCityFromHome(t *testing.T) {
	for home, want := range map[string]string{
		"Calle Mayor 3, 28013 Madrid":               "Madrid",
		"Calle Falsa 1, Valencia, CP":               "Valencia",
		"Calle Falsa 1, Valencia, CP 46001":         "Valencia",
		"Calle Falsa 1, CP 46001 Valencia":          "Valencia",
		"Calle Falsa 1, C.P. 46001, Valencia":       "Valencia",
		"Calle Falsa 1, 46001 Valencia, España":     "Valencia",
		"Avenida de Ejemplo 2, Alboraya (Valencia)": "Alboraya",
		"Calle Falsa 1":                             "",
		"Calle Falsa 1, CP":                         "",
	} {
		if got := (prefs{Home: home}).weatherCity(); got != want {
			t.Errorf("%q → %q, quería %q", home, got, want)
		}
	}
	for city, want := range map[string]string{
		"Valencia":                      "Valencia",
		" Alcalá de Henares ":           "Alcalá de Henares",
		"Madrid, España":                "Madrid",
		"Calle Falsa 1, 46001 Valencia": "Valencia",
		"Calle Falsa 1":                 "Sevilla", // no se sabe: la de casa
		"Calle Falsa, 46001":            "Sevilla",
	} {
		if got := (prefs{Home: "Calle Otra 2, Sevilla", WeatherCity: city}).weatherCity(); got != want {
			t.Errorf("elegida %q → %q, quería %q", city, got, want)
		}
	}
}
