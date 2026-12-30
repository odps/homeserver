package gateway

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAperturas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aperturas.json")
	a := newAperturas(path)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, madrid)
	guarda := func(a *aperturas, now time.Time, want string) {
		t.Helper()
		if err := a.repaso(now); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(path); string(b) != want {
			t.Errorf("%s, quiero %s", b, want)
		}
	}
	guarda(a, now, "")  // sin nada que contar no se escribe
	for m := range 60 { // una hora seguida en ella es una apertura
		a.abre("ana", "casa", now.Add(time.Duration(m)*time.Minute))
	}
	a.abre("luis", "casa", now.Add(time.Hour))
	a.abre("ana", "leer", now.Add(time.Hour))
	a.abre("ana", "casa", now.Add(2*time.Hour))
	guarda(a, now.Add(2*time.Hour), `{"2026-12-01":{"casa":3,"leer":1}}`)
	if len(a.antes) != 1 {
		t.Error("en memoria se queda", a.antes)
	}

	// Otro proceso sigue donde iba, y lo que cumple el plazo se borra.
	a = newAperturas(path)
	a.abre("ana", "casa", now.AddDate(0, 0, 40))
	guarda(a, now.AddDate(0, 0, 40), `{"2026-12-01":{"casa":3,"leer":1},"2027-01-10":{"casa":1}}`)
	v, desde := a.vista([]string{"agenda", "casa", "leer"}, now.AddDate(0, 0, 40))
	if desde != "2026-12-01" || v[0] != (aperturasVista{App: "casa", Hoy: 1, Semana: 1, Mes: 1, Dias: 1, Ultima: "2027-01-10"}) ||
		v[1] != (aperturasVista{App: "agenda"}) || v[2] != (aperturasVista{App: "leer", Ultima: "2026-12-01"}) {
		t.Errorf("%s %+v", desde, v)
	}
	guarda(a, now.AddDate(0, 0, diasAperturas-1), `{"2026-12-01":{"casa":3,"leer":1},"2027-01-10":{"casa":1}}`)
	guarda(a, now.AddDate(0, 0, diasAperturas), `{"2027-01-10":{"casa":1}}`)

	// Uno roto no la para: se empieza de nuevo.
	os.WriteFile(path, []byte("{roto"), 0o600)
	a = newAperturas(path)
	a.abre("ana", "casa", now)
	guarda(a, now, `{"2026-12-01":{"casa":1}}`)
}

// Qué cuenta y qué no, por el camino de verdad.
func TestQueEsAbrir(t *testing.T) {
	h := newHarness(t)
	h.g.aperturas = newAperturas(filepath.Join(t.TempDir(), "aperturas.json"))
	n := func() int { v, _ := h.g.aperturas.vista([]string{"hola"}, h.g.clock()); return v[0].Hoy }
	pide := func(q quien, kv ...string) {
		r := httptest.NewRequest("GET", "/hola/", nil)
		for j := 0; j < len(kv); j += 2 {
			r.Header.Set(kv[j], kv[j+1])
		}
		h.g.apuntaApertura(conQuien(r, q), "hola")
	}
	for _, c := range []struct {
		q  quien
		kv []string
	}{
		{quien{}, nil},
		{quien{User: "ana", Via: "token"}, nil},
		{quien{User: "ana", Via: "web"}, []string{"Sec-Fetch-Dest", "image"}},
		{quien{User: "ana", Via: "web"}, []string{"Sec-Fetch-Dest", "document", "Sec-Purpose", "prefetch;prerender"}},
		{quien{User: "ana", Via: "app"}, nil},
	} {
		if pide(c.q, c.kv...); n() != 0 {
			t.Fatalf("cuenta %+v %v", c.q, c.kv)
		}
	}
	pide(quien{User: "ana", Via: "web"}, "Sec-Fetch-Dest", "document")
	pide(quien{User: "luis", Via: "app"}, "Idempotency-Key", "x")
	if n() != 2 {
		t.Fatal(n())
	}

	// Y pasando por la pasarela.
	h = newHarness(t)
	h.g.aperturas = newAperturas(filepath.Join(t.TempDir(), "aperturas.json"))
	c := h.client()
	h.appLogin(t, c, "ana", []string{"hola"}, "usuario")
	c.Get(h.gw.URL + "/hola/")
	c.Get(h.gw.URL + "/hola/otra")
	if n() != 1 {
		t.Error("por la pasarela:", n())
	}
}

func TestMemoria(t *testing.T) {
	u := nuevaUnidad(t)
	u.g.proc = t.TempDir()
	pon := func(pid, fichero, s string) {
		os.MkdirAll(filepath.Join(u.g.proc, pid), 0o700)
		os.WriteFile(filepath.Join(u.g.proc, pid, fichero), []byte(s), 0o600)
	}
	// El 7 es el de todos los servicios de la prueba; tiene un hijo, y ese, otro que no deja ver
	// smaps_rollup. El 10 no es suyo.
	pon("7", "status", "Name:\ths\nPPid:\t1\nVmRSS:\t  200000 kB\n")
	pon("7", "smaps_rollup", "0-1 ---p 0 0 [rollup]\nRss:  200000 kB\nPss:   51200 kB\nPss_Dirty: 9 kB\n")
	pon("8", "status", "PPid:\t7\nVmRSS:\t3072 kB\n")
	pon("8", "smaps_rollup", "Pss:  1024 kB\n")
	pon("9", "status", "PPid:\t8\nVmRSS:\t2048 kB\n")
	pon("10", "status", "PPid:\t1\nVmRSS:\t999999 kB\n")
	u.g.aperturas = newAperturas(filepath.Join(t.TempDir(), "aperturas.json"))
	if html := u.frag(t, "apps"); !strings.Contains(html, "· 53 MB<") || !strings.Contains(html, "Aún no se ha abierto ninguna") {
		t.Error(html)
	}
	u.g.aperturas.abre("ana", "aa", u.g.clock())
	html := u.frag(t, "apps")
	if !strings.Contains(html, "hoy 1 · 7 días 1 · 30 días 1 (en 1 día)<") || !strings.Contains(html, "ninguna vez") || strings.Contains(html, "ana<") {
		t.Error(html)
	}
	u.g.proc = filepath.Join(u.g.proc, "no")
	if html := u.frag(t, "apps"); strings.Contains(html, " MB<") {
		t.Error("sin /proc dice cuánto ocupan")
	}
}
