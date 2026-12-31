package app

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/identidad"
	"homeserver/platform/proxykey"
)

func TestInternalCalls(t *testing.T) {
	now := time.Now()
	sign := func(src, aud, path string, at time.Time) string {
		return identidad.FirmaInterna(testKey, src, aud, path, at)
	}
	const path = "/interno/hoy"
	good := sign("agenda", "gastos", path, now)
	for _, c := range []struct {
		name string
		path string
		h    http.Header
		ok   bool
		n    counts
	}{
		{"firmada", path, headers(identidad.HeaderInterna, good), true, counts{1}},
		{"firmada y con la clave", path, headers(identidad.HeaderInterna, good, proxykey.Header, testKey), true, counts{1}},
		{"solo la clave, de una versión de antes", path, headers(proxykey.Header, testKey), true, counts{1: 1}},
		{"sin nada", path, headers(), false, counts{}},
		{"otra clave", path, headers(proxykey.Header, "x"), false, counts{}},
		// Una firma que no vale no se arregla con la clave.
		{"no está en la lista", path, headers(identidad.HeaderInterna, sign("casa", "gastos", path, now), proxykey.Header, testKey), false, counts{3: 1}},
		{"no es para esta app", path, headers(identidad.HeaderInterna, sign("agenda", "casa", path, now), proxykey.Header, testKey), false, counts{3: 1}},
		{"firmada para otra ruta", "/interno/otra", headers(identidad.HeaderInterna, good, proxykey.Header, testKey), false, counts{3: 1}},
		{"ruta que no está en la lista", "/interno/otra", headers(identidad.HeaderInterna, sign("agenda", "gastos", "/interno/otra", now), proxykey.Header, testKey), false, counts{3: 1}},
		{"caducada", path, headers(identidad.HeaderInterna, sign("agenda", "gastos", path, now.Add(-2*time.Minute)), proxykey.Header, testKey), false, counts{3: 1}},
		{"futura", path, headers(identidad.HeaderInterna, sign("agenda", "gastos", path, now.Add(time.Minute)), proxykey.Header, testKey), false, counts{3: 1}},
		{"doble", path, headers(identidad.HeaderInterna, good, identidad.HeaderInterna, good, proxykey.Header, testKey), false, counts{3: 1}},
		{"con otra clave compartida", path, headers(identidad.HeaderInterna, identidad.FirmaInterna(strings.Repeat("0", 64), "agenda", "gastos", path, now)), false, counts{3: 1}},
		// Con persona es de la pasarela, no de una app.
		{"con persona", path, headers(identidad.Header, "v1.x.y", identidad.HeaderInterna, good, proxykey.Header, testKey), false, counts{3: 1}},
		{"pasada por la pasarela", path, headers(identidad.HeaderInterna, good, "X-Forwarded-Prefix", "/gastos"), false, counts{1}},
	} {
		d := testDoor(proxyRequired, testKey, closedURL())
		d.app = "gastos"
		c.h.Set("X-Auth-User", "eva")
		s := d.see(c.path, c.h)
		if s.internal != c.ok || s.leaks != "" {
			t.Errorf("%s: %+v", c.name, s)
		}
		if c.h.Get(identidad.HeaderInterna) != "" && s.id.User != "" {
			t.Errorf("%s: trae a una persona: %+v", c.name, s)
		}
		if got := d.counts(); got != c.n {
			t.Errorf("%s: cuenta %v, quiero %v", c.name, got, c.n)
		}
	}
}

// El modelo y el buscador los paga Hilo de su tope: las demás apps no los pueden pedir, ni él lo
// de otras.
func TestMotorCalls(t *testing.T) {
	now := time.Now()
	for _, path := range []string{"/interno/ia", "/interno/buscar", "/interno/pagina", "/interno/resumir"} {
		for _, from := range []string{"hilo", "agenda", "noticias", "gastos"} {
			d := testDoor(proxyRequired, testKey, closedURL())
			d.app = "asistente"
			h := headers(identidad.HeaderInterna, identidad.FirmaInterna(testKey, from, "asistente", path, now), proxykey.Header, testKey)
			want := from == "hilo"
			if path == "/interno/resumir" {
				want = from == "agenda" || from == "noticias"
			}
			if s := d.see(path, h); s.internal != want {
				t.Errorf("%s pide %s: %v", from, path, s.internal)
			}
		}
	}
}

// Lo que firma SignTo lo acepta la app a la que llama, y ninguna otra.
func TestSignTo(t *testing.T) {
	signed := func(key, app, url string) http.Header {
		req, _ := http.NewRequest("POST", url, nil)
		(&Env{Name: "agenda", proxyKey: key}).SignTo(app)(req)
		return req.Header
	}
	const inside, outside = "http://127.0.0.1:8105/interno/hoy", "https://ejemplo.com/interno/hoy"
	h := signed(testKey, "gastos", inside)
	if h.Get(proxykey.Header) != testKey { // para una app de la versión anterior
		t.Error("sin la clave compartida")
	}
	for app, ok := range map[string]bool{"gastos": true, "casa": false} {
		d := testDoor(proxyRequired, testKey, closedURL())
		if d.app = app; d.see("/interno/hoy", h).internal != ok {
			t.Errorf("en %s: %v", app, !ok)
		}
	}
	if h := signed(testKey, "gastos", outside); len(h) != 0 { // nunca fuera del móvil
		t.Errorf("hacia fuera: %v", h)
	}
	if h := signed("", "gastos", inside); len(h) != 0 {
		t.Errorf("sin clave: %v", h)
	}
}

// La lista de llamadas y el código dicen lo mismo: cada ruta /interno/ que atiende una
// app está en la lista, y al revés, y ninguna app firma para otra a la que no puede llamar.
//
// La de confirmar (ops.ConfirmPath) la atiende el motor en cada app con operaciones, y no
// hace falta que esté: que se pueda borrar desde el chat lo decide una persona, app a app.
func TestInternalCallsMatchApps(t *testing.T) {
	const confirm = "/interno/ops/confirmar"
	served := map[string]bool{} // «app ruta»
	usesOps := regexp.MustCompile(`\bops\.New\(`)
	serves := regexp.MustCompile(`"POST (/interno/[^"]+)"`)
	signs := regexp.MustCompile(`\.SignTo\("([a-z0-9_]+)"\)`)
	files, _ := filepath.Glob("../../apps/*/*.go")
	calls := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		app := filepath.Base(filepath.Dir(f))
		for _, m := range serves.FindAllSubmatch(b, -1) {
			served[app+" "+string(m[1])] = true
		}
		if usesOps.Match(b) {
			served[app+" "+confirm] = true
		}
		for _, m := range signs.FindAllSubmatch(b, -1) {
			calls++
			if !slices.ContainsFunc(internalCalls, func(c struct {
				from, to []string
				path     string
			}) bool {
				return callAllowed(app, string(m[1]), c.path)
			}) {
				t.Errorf("%s llama a %s, y no está en la lista", app, m[1])
			}
		}
	}
	if calls == 0 {
		t.Error("ninguna app firma: la prueba no comprueba nada")
	}
	listed := map[string]bool{}
	for _, c := range internalCalls {
		for _, to := range c.to {
			listed[to+" "+c.path] = true
		}
	}
	for s := range served {
		if !listed[s] && !strings.HasSuffix(s, " "+confirm) {
			t.Errorf("%s no está en la lista: nadie puede llamarla", s)
		}
	}
	for s := range listed {
		if !served[s] {
			t.Errorf("%s está en la lista y no existe", s)
		}
	}
}
