package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"homeserver/platform/identidad"
	"homeserver/platform/proxykey"
)

const testKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fakeGateway da la clave pública como la pasarela, y se puede «reiniciar» con otra.
type fakeGateway struct {
	url    string
	signer atomic.Pointer[identidad.Firmante]
	down   atomic.Bool
	asked  atomic.Int32
}

func newFakeGateway(t testing.TB) *fakeGateway {
	g := &fakeGateway{}
	g.restart(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.asked.Add(1)
		if g.down.Load() || r.URL.Path != identidad.Ruta {
			http.NotFound(w, r)
			return
		}
		b, err := g.signer.Load().Respuesta(testKey, r.URL.Query().Get("n"))
		if err != nil {
			t.Error(err)
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	g.url = srv.URL
	return g
}

func (g *fakeGateway) restart(t testing.TB) {
	f, err := identidad.NuevoFirmante()
	if err != nil {
		t.Fatal(err)
	}
	g.signer.Store(f)
}

var ana = identidad.Quien{Aud: "notas", Sub: "acc_x", Usr: "ana", Name: "Ana Núñez", Role: "usuario", Via: "web", AMR: []string{"pwd"}}

func (g *fakeGateway) sign(q identidad.Quien, now time.Time) string {
	return g.signer.Load().Firma(q, now)
}

// closedURL es una dirección en la que no hay nadie.
func closedURL() string {
	srv := httptest.NewServer(nil)
	defer srv.Close()
	return srv.URL
}

func testDoor(mode proxyMode, key, gateway string) *door {
	return newDoor("notas", key, mode, gateway, slog.New(slog.DiscardHandler))
}

// seen es lo que ve el handler de la app detrás de la puerta.
type seen struct {
	id       Identity
	internal bool
	leaks    string // lo que no debía llegar
}

// counts son firmadas, solo clave, sin comprobar y malas.
type counts [4]int64

func (d *door) counts() counts {
	return counts{d.usage.good.Load(), d.usage.keyOnly.Load(), d.usage.unchecked.Load(), d.usage.bad.Load()}
}

func (d *door) see(path string, h http.Header) seen {
	var s seen
	r := httptest.NewRequest("POST", path, nil)
	r.RemoteAddr = "127.0.0.1:50000"
	r.Header = h.Clone()
	d.guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s = seen{id: User(r), internal: Internal(r)}
		for _, k := range []string{proxykey.Header, identidad.Header, identidad.HeaderInterna} {
			s.leaks += strings.Join(r.Header.Values(k), "")
		}
	})).ServeHTTP(httptest.NewRecorder(), r)
	return s
}

func headers(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i < len(kv); i += 2 {
		h.Add(kv[i], kv[i+1])
	}
	return h
}

// Cada combinación de firma y clave compartida (la tabla de «Qué hace la app» del diseño
// de la 3a). En X-Auth-* va siempre otra persona, con más permisos: así se ve de dónde
// ha salido la identidad.
func TestGuard(t *testing.T) {
	g := newFakeGateway(t)
	now := time.Now()
	good := g.sign(ana, now)
	other := ana
	other.Aud = "gastos"
	stranger := newFakeGateway(t) // firma con una clave que no es la de esta pasarela
	tampered := good[:len(good)-6] + "AAAAAA"
	wrongKey := testKey[:63] + "0"

	const (
		none, fromSign, fromHeaders = "", "ana", "eva"
	)
	for _, c := range []struct {
		name       string
		signed     []string
		shared     string
		up, down   string // quién es, con la pasarela en marcha y sin poder llegar a ella
		upN, downN counts
	}{
		{"buena, sin clave", []string{good}, "", fromSign, none, counts{1}, counts{}},
		{"buena y clave", []string{good}, testKey, fromSign, fromHeaders, counts{1}, counts{2: 1}},
		{"buena y otra clave", []string{good}, wrongKey, fromSign, none, counts{1}, counts{}},
		{"cambiada y clave", []string{tampered}, testKey, none, fromHeaders, counts{3: 1}, counts{2: 1}},
		{"cambiada, sin clave", []string{tampered}, "", none, none, counts{3: 1}, counts{}},
		{"de otro y clave", []string{stranger.sign(ana, now)}, testKey, none, fromHeaders, counts{3: 1}, counts{2: 1}},
		{"de otra app y clave", []string{g.sign(other, now)}, testKey, none, fromHeaders, counts{3: 1}, counts{2: 1}},
		{"caducada y clave", []string{g.sign(ana, now.Add(-2*time.Minute))}, testKey, none, fromHeaders, counts{3: 1}, counts{2: 1}},
		{"futura y clave", []string{g.sign(ana, now.Add(time.Minute))}, testKey, none, fromHeaders, counts{3: 1}, counts{2: 1}},
		{"doble y clave", []string{good, good}, testKey, none, none, counts{3: 1}, counts{3: 1}},
		{"vacía y clave", []string{""}, testKey, none, none, counts{3: 1}, counts{3: 1}},
		{"basura y clave", []string{"v1.x.y"}, testKey, none, none, counts{3: 1}, counts{3: 1}},
		{"sin firma, con clave", nil, testKey, fromHeaders, fromHeaders, counts{1: 1}, counts{1: 1}},
		{"sin firma y otra clave", nil, wrongKey, none, none, counts{}, counts{}},
		{"sin firma, clave corta", nil, "x", none, none, counts{}, counts{}},
		{"sin nada", nil, "", none, none, counts{}, counts{}},
	} {
		h := headers("X-Auth-User", "eva", "X-Auth-Name", "Eva", "X-Auth-Role", "admin", "X-Forwarded-Prefix", "/notas")
		for _, s := range c.signed {
			h.Add(identidad.Header, s)
		}
		if c.shared != "" {
			h.Set(proxykey.Header, c.shared)
		}
		check := func(where, url, want string, n counts) {
			t.Helper()
			d := testDoor(proxyRequired, testKey, url)
			s := d.see("/x", h)
			id := map[string]Identity{none: {}, fromSign: {"ana", "Ana Núñez", "usuario", "web"}, fromHeaders: {"eva", "Eva", "admin", ""}}[want]
			if s.id != id || s.internal || s.leaks != "" {
				t.Errorf("%s, %s: %+v, quiero %+v", c.name, where, s, id)
			}
			if got := d.counts(); got != n {
				t.Errorf("%s, %s: cuenta %v, quiero %v", c.name, where, got, n)
			}
			// Sin poder leer proxy.key no se cree a nadie, traiga lo que traiga.
			if s := testDoor(proxyBroken, "", url).see("/x", h); s != (seen{}) {
				t.Errorf("%s, %s, sin proxy.key: %+v", c.name, where, s)
			}
		}
		check("con pasarela", g.url, c.up, c.upN)
		check("sin pasarela", closedURL(), c.down, c.downN)
	}

	// Desarrollo (HS_DEV=1 sin clave): se cree lo que llegue.
	if s := testDoor(proxyDev, "", g.url).see("/x", headers("X-Auth-User", "eva", "X-Forwarded-Prefix", "/notas")); s.id.User != "eva" {
		t.Errorf("desarrollo: %+v", s)
	}
	if s := testDoor(proxyDev, "", g.url).see("/interno/hoy", nil); !s.internal {
		t.Error("desarrollo: interna rechazada")
	}
	// Un modo sin poner (el valor cero) con la clave vacía no abre nada.
	var zero proxyMode
	if s := testDoor(zero, "", g.url).see("/interno/hoy", headers("X-Auth-User", "eva")); s != (seen{}) {
		t.Errorf("valor cero: %+v", s)
	}
}

// Un icono o /health llegan solo con la clave, sin persona: no son motivo para esperar a
// quitarla.
func TestKeyOnlyWithoutPerson(t *testing.T) {
	d := testDoor(proxyRequired, testKey, closedURL())
	d.see("/static/icon.svg", headers(proxykey.Header, testKey, "X-Auth-User", ""))
	d.see("/health", headers(proxykey.Header, testKey))
	if d.counts() != (counts{}) || d.usage.last.Load() != 0 {
		t.Errorf("cuentan: %v", d.counts())
	}
	d.see("/interno/hoy", headers(proxykey.Header, testKey))
	if d.counts() != (counts{1: 1}) || d.usage.last.Load() == 0 {
		t.Errorf("una llamada entre apps sin firmar: %v", d.counts())
	}
}

// Quien se va mientras se pregunta por la clave ni entra ni cuenta: no dice nada de cómo
// llegan las identidades.
func TestGoneWhileWaiting(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	defer srv.Close()
	defer close(block)
	d := testDoor(proxyRequired, testKey, srv.URL)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, "GET", "/x", nil)
	r.Header = headers(identidad.Header, newFakeGateway(t).sign(ana, time.Now()), proxykey.Header, testKey, "X-Auth-User", "ana")
	d.guard(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if User(r).User != "" {
			t.Error("entra")
		}
	})).ServeHTTP(httptest.NewRecorder(), r)
	if d.counts() != (counts{}) {
		t.Errorf("cuenta: %v", d.counts())
	}
}

// Al reiniciar, la pasarela firma con otra clave. Con la app llena de peticiones a la vez,
// ninguna acaba en 401, tampoco si se reinicia varias veces seguidas.
func TestGatewayRestartUnderLoad(t *testing.T) {
	g := newFakeGateway(t)
	d := testDoor(proxyRequired, testKey, g.url)
	app := httptest.NewServer(d.guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if User(r).User != "ana" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	})))
	defer app.Close()
	const clients = 50
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: clients}} // sin él, una conexión por petición
	defer client.CloseIdleConnections()
	var living sync.RWMutex // la pasarela que para acaba lo que tiene a medias antes de que arranque otra
	send := func() {
		living.RLock()
		defer living.RUnlock()
		req, _ := http.NewRequest("GET", app.URL, nil)
		req.Header.Set(identidad.Header, g.sign(ana, time.Now())) // sin la clave compartida: como en la 3b
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		io.Copy(io.Discard, resp.Body)
		if resp.Body.Close(); resp.StatusCode != http.StatusOK {
			t.Errorf("responde %d", resp.StatusCode)
		}
	}
	var total atomic.Int64
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range clients {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					send()
					total.Add(1)
				}
			}
		})
	}
	const restarts = 3
	for range restarts {
		time.Sleep(300 * time.Millisecond)
		living.Lock()
		g.restart(t)
		living.Unlock()
	}
	time.Sleep(1500 * time.Millisecond)
	close(stop)
	wg.Wait()
	if n := d.counts(); n != (counts{total.Load()}) {
		t.Errorf("de %d: %v", total.Load(), n)
	}
	if n := g.asked.Load(); n < 2 || n > 6 { // una por segundo, no una por petición
		t.Errorf("ha pedido la clave %d veces", n)
	}
}

// Con la pasarela en una dirección que la app no conoce, las apps siguen, sin esperar en
// cada petición, y lo dicen una vez.
func TestGatewayElsewhere(t *testing.T) {
	logs := &strings.Builder{}
	g := newFakeGateway(t)
	g.down.Store(true)
	d := newDoor("notas", testKey, proxyRequired, g.url, slog.New(slog.NewTextHandler(logs, nil)))
	send := func() Identity {
		return d.see("/x", headers(identidad.Header, g.sign(ana, time.Now()), proxykey.Header, testKey, "X-Auth-User", "ana")).id
	}
	for range 4 {
		if send().User != "ana" {
			t.Fatal("se queda fuera")
		}
	}
	start := time.Now()
	for range 100 {
		send()
	}
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Errorf("espera a una pasarela que no está: %v", took)
	}
	if n := strings.Count(logs.String(), "no da su clave pública"); n != 1 {
		t.Errorf("lo dice %d veces", n)
	}
	// Y en cuanto la da, se comprueban.
	g.down.Store(false)
	for deadline := time.Now().Add(5 * time.Second); d.usage.good.Load() == 0; send() {
		if time.Now().After(deadline) {
			t.Fatal("no vuelve a comprobar")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(logs.String(), "ya da su clave pública") {
		t.Error("no dice que ya va")
	}
}

// /health le cuenta a la pasarela cómo llegan las identidades; a los demás, no: ni a otra
// app del móvil ni a quien entre por la pasarela.
func TestHealthReport(t *testing.T) {
	d := testDoor(proxyRequired, testKey, closedURL())
	d.see("/x", headers(proxykey.Header, testKey, "X-Auth-User", "ana"))
	h := d.guard(health("notas", func(context.Context) error { return nil }, func() bool { return true }, &d.usage, time.Now, slog.New(slog.DiscardHandler)))
	ask := func(head http.Header) (out struct {
		Version, DB string
		Identidad   *struct {
			Firmadas, Malas int64
			SoloClave       int64     `json:"solo_clave"`
			Desde           time.Time `json:"desde"`
			Ultima          time.Time `json:"ultima_sin_firma"`
		}
	}) {
		r := httptest.NewRequest("GET", "/health", nil)
		r.Header = head
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.DB != "ok" || out.Version == "" {
			t.Fatalf("%v %s", err, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "ana") {
			t.Errorf("dice de quién: %s", rec.Body)
		}
		return out
	}
	if got := ask(headers(proxykey.Header, testKey)).Identidad; got == nil || got.SoloClave != 1 || got.Desde.IsZero() || got.Ultima.IsZero() {
		t.Errorf("a la pasarela: %+v", got)
	}
	for name, head := range map[string]http.Header{"sin clave": headers(), "otra clave": headers(proxykey.Header, "x"),
		"por la pasarela": headers(proxykey.Header, testKey, "X-Forwarded-Prefix", "/notas")} {
		if ask(head).Identidad != nil {
			t.Errorf("%s: también", name)
		}
	}
}

func TestLoadProxyKey(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	t.Setenv(proxykey.EnvFile, "")
	// Sin la variable no se arranca, y solo HS_DEV=1 exacto lo permite.
	for _, dev := range []string{"", "0", "true"} {
		t.Setenv(envDev, dev)
		if key, mode, err := loadProxyKey(os.Getenv, log); !errors.Is(err, errNoProxyKey) || key != "" || mode == proxyDev {
			t.Fatalf("sin variable y HS_DEV=%q: %v %v", dev, mode, err)
		}
	}
	t.Setenv(envDev, "1")
	if key, mode, err := loadProxyKey(os.Getenv, log); key != "" || mode != proxyDev || err != nil {
		t.Fatalf("desarrollo: %v %v", mode, err)
	}
	// HS_DEV no debilita nada si la variable está: ni con la clave ni sin ella.
	path := filepath.Join(t.TempDir(), proxykey.File)
	t.Setenv(proxykey.EnvFile, path)
	if key, mode, err := loadProxyKey(os.Getenv, log); key != "" || mode != proxyBroken || err != nil {
		t.Fatalf("sin fichero: %v", mode)
	}
	os.WriteFile(path, []byte(testKey+"\n"), 0o600)
	if key, mode, err := loadProxyKey(os.Getenv, log); key != testKey || mode != proxyRequired || err != nil {
		t.Fatalf("con fichero: %v", mode)
	}
}

// Sin la clave, Serve falla antes de conectar con la base (la dirección de aquí
// no vale) y antes de escuchar: el updater ve /health caído y vuelve atrás.
func TestServeNeedsProxyKey(t *testing.T) {
	t.Setenv("DATABASE_URL", "esto no es una dirección")
	t.Setenv(proxykey.EnvFile, "")
	t.Setenv(envDev, "")
	a := App{Name: "x", Setup: func(*Env) error { t.Error("Setup sin clave"); return nil }}
	if err := Serve(t.Context(), a, os.Getenv, slog.New(slog.DiscardHandler)); !errors.Is(err, errNoProxyKey) {
		t.Fatalf("arranca sin clave: %v", err)
	}
	t.Setenv(envDev, "1")
	if err := Serve(t.Context(), a, os.Getenv, slog.New(slog.DiscardHandler)); err == nil || errors.Is(err, errNoProxyKey) {
		t.Fatalf("HS_DEV=1 debe pasar de la clave: %v", err)
	}
}

// Lo que cuesta la puerta en cada petición, con la clave de antes y con la firma.
func BenchmarkGuard(b *testing.B) {
	g := newFakeGateway(b)
	d := testDoor(proxyRequired, testKey, g.url)
	h := d.guard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for name, head := range map[string]http.Header{
		"clave":   headers("X-Auth-User", "ana", proxykey.Header, testKey),
		"firmada": headers("X-Auth-User", "ana", proxykey.Header, testKey, identidad.Header, g.sign(ana, time.Now().Add(20*time.Second))),
	} {
		b.Run(name, func(b *testing.B) {
			r := httptest.NewRequest("GET", "/x", nil)
			b.ReportAllocs()
			for b.Loop() {
				r.Header = head.Clone()
				h.ServeHTTP(nil, r)
			}
		})
	}
	if n := d.counts(); n[2]+n[3] > 0 {
		b.Fatal(n)
	}
}
