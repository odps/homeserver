package gateway

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/identidad"
	"homeserver/platform/proxykey"
)

// appQueApunta es una app que guarda las cabeceras que le llegan a cada ruta.
type appQueApunta struct {
	mu  sync.Mutex
	por map[string]http.Header
}

func (a *appQueApunta) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.por[r.URL.Path] = r.Header.Clone()
	a.mu.Unlock()
	if r.URL.Path == "/api/avisos" {
		w.Write([]byte(`[]`))
		return
	}
	w.Write([]byte(`{"version":"v","db":"ok"}`))
}

func (a *appQueApunta) llego(t *testing.T, ruta string) http.Header {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	h, ok := a.por[ruta]
	if !ok {
		t.Fatalf("a la app no le llega %s", ruta)
	}
	delete(a.por, ruta)
	return h
}

// conFirma prepara la pasarela para firmar, como en serve, y da la clave compartida.
func conFirma(t *testing.T, h *harness) string {
	t.Helper()
	fichero := filepath.Join(t.TempDir(), proxykey.File)
	if _, err := proxykey.Ensure(fichero); err != nil {
		t.Fatal(err)
	}
	clave, err := proxykey.Load(fichero)
	if err != nil {
		t.Fatal(err)
	}
	h.g.appKey = newAppKey(fichero, slog.New(slog.DiscardHandler))
	if h.g.firma, err = identidad.NuevoFirmante(); err != nil {
		t.Fatal(err)
	}
	return clave
}

// Lo que llega a las apps por cada camino: quién es, firmado para esa app, y nada de lo
// que haya puesto el cliente para hacerse pasar por la pasarela.
func TestIdentidadALasApps(t *testing.T) {
	h := newHarness(t)
	app := &appQueApunta{por: map[string]http.Header{}}
	backend := httptest.NewServer(app)
	defer backend.Close()
	port := portOf(t, backend)
	h.g.apps = map[string]appSpec{
		"notas":   {Name: "notas", Port: port},
		"lista":   {Name: "lista", Port: port, Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8444}},
		"dossier": {Name: "dossier", Port: port, Kind: "node", Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443, MCP: "/api/mcp"}},
	}
	clave := conFirma(t, h)
	nodo, sitio := httptest.NewServer(h.g.siteHandler("dossier")), httptest.NewServer(h.g.siteHandler("lista"))
	defer nodo.Close()
	defer sitio.Close()

	c := h.client()
	todas := []string{"notas", "lista", "dossier"}
	h.appLogin(t, c, "ana", todas, "usuario")
	gu, _ := url.Parse(h.gw.URL)
	for _, s := range []*httptest.Server{nodo, sitio} {
		u, _ := url.Parse(s.URL)
		c.Jar.SetCookies(u, c.Jar.Cookies(gu))
	}
	deAna, err := h.g.tokens.create("agente", "ana", todas, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	servicio, err := h.g.tokens.create("robot", "", todas, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	// Una identidad de verdad, pero de otra persona y sacada de otra petición.
	robada := h.g.firma.Firma(identidad.Quien{Aud: "notas", Usr: "eva", Role: "admin"}, time.Now())
	pide := func(dir string, antes func(*http.Request)) {
		t.Helper()
		req, _ := http.NewRequest("GET", dir, nil)
		for k, v := range map[string]string{"X-Auth-User": "eva", "X-Auth-Name": "Eva", "X-Auth-Role": "admin", proxykey.Header: "falsa",
			identidad.Header: robada, identidad.HeaderInterna: "v1.e30.AAAA",
			// Un proxy quita lo que se nombra aquí: no puede llevarse lo que pone la pasarela.
			"Connection": "keep-alive, X-Auth-User, X-Auth-Role, " + identidad.Header + ", " + proxykey.Header} {
			req.Header.Set(k, v)
		}
		req.AddCookie(&http.Cookie{Name: "__Host-hs_paso", Value: "x"})
		req.AddCookie(&http.Cookie{Name: "__Host-hs_disp", Value: "x"})
		req.AddCookie(&http.Cookie{Name: "propia", Value: "sí"})
		if antes != nil {
			antes(req)
		}
		cliente := c
		if req.Header.Get("Authorization") != "" {
			cliente = h.client() // sin la sesión
		}
		resp, err := cliente.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	comprobador := identidad.NuevoComprobador(h.gw.URL, clave) // el de la app: pide la clave a la pasarela

	ana := identidad.Quien{Usr: "ana", Name: "ana", Role: "usuario"}
	if u, ok := h.g.users.get("ana"); ok {
		ana.Name = u.Name
	}
	con := func(q identidad.Quien, via string, amr ...string) identidad.Quien {
		q.Via, q.AMR = via, amr
		return q
	}
	for _, p := range []struct {
		name, dir, ruta string
		antes           func(*http.Request)
		aud             string // vacío: sin firmar
		quien           identidad.Quien
	}{
		{"web", h.gw.URL + "/notas/x", "/x", nil, "notas", con(ana, "web", "pwd")},
		{"token de una persona", h.gw.URL + "/notas/mcp", "/mcp", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+deAna) }, "notas", con(ana, "token", "token")},
		{"token de servicio", h.gw.URL + "/notas/mcp", "/mcp", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+servicio) }, "notas",
			con(identidad.Quien{Usr: "token:robot", Name: "robot", Role: "servicio"}, "token", "token")},
		{"calendario", h.gw.URL + "/notas/dav/", "/dav/", func(r *http.Request) { r.SetBasicAuth("ana", deAna) }, "notas", con(ana, "dav", "token")},
		{"en su puerto", sitio.URL + "/perfil", "/perfil", nil, "lista", con(ana, "web", "pwd")},
		{"de otro repositorio", nodo.URL + "/perfil", "/perfil", nil, "", con(ana, "web")},
		{"y su MCP", h.gw.URL + "/dossier/mcp", "/api/mcp", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+deAna) }, "", con(ana, "token")},
		{"un icono", h.gw.URL + "/notas/static/icon.svg", "/static/icon.svg", nil, "", identidad.Quien{}},
	} {
		pide(p.dir, p.antes)
		got := app.llego(t, p.ruta)
		if got.Get(proxykey.Header) != clave || len(got.Values(proxykey.Header)) != 1 {
			t.Errorf("%s: la clave no es la de la pasarela", p.name)
		}
		nombre, _ := url.QueryUnescape(got.Get("X-Auth-Name"))
		if got.Get("X-Auth-User") != p.quien.Usr || got.Get("X-Auth-Role") != p.quien.Role || nombre != p.quien.Name || len(got.Values("X-Auth-User")) > 1 {
			t.Errorf("%s: %q %q %q", p.name, got.Values("X-Auth-User"), got.Values("X-Auth-Role"), nombre)
		}
		if got.Get(identidad.HeaderInterna) != "" || got.Get("Authorization") != "" {
			t.Errorf("%s: pasa lo del cliente", p.name)
		}
		if cookies := got.Get("Cookie"); strings.Contains(cookies, "__Host-hs_") || !strings.Contains(cookies, "propia") {
			t.Errorf("%s: cookies %q", p.name, cookies)
		}
		firmadas := got.Values(identidad.Header)
		if p.aud == "" {
			if len(firmadas) != 0 {
				t.Errorf("%s: va firmada", p.name)
			}
			continue
		}
		if len(firmadas) != 1 {
			t.Errorf("%s: %d firmas", p.name, len(firmadas))
			continue
		}
		q, err := comprobador.Comprueba(t.Context(), firmadas[0], p.aud, time.Now())
		if err != nil {
			t.Errorf("%s: %v", p.name, err)
			continue
		}
		if q.Usr != p.quien.Usr || q.Name != p.quien.Name || q.Role != p.quien.Role || q.Via != p.quien.Via || !slices.Equal(q.AMR, p.quien.AMR) {
			t.Errorf("%s: firma %+v, quiero %+v", p.name, q, p.quien)
		}
		if reciente := time.Since(time.Unix(q.AuthTime, 0)) < time.Minute; reciente != (q.Via == "web") || q.Via != "web" && q.AuthTime != 0 {
			t.Errorf("%s: auth_time %d", p.name, q.AuthTime)
		}
		// La de una app no vale en otra.
		if _, err := comprobador.Comprueba(t.Context(), firmadas[0], "otra", time.Now()); err != identidad.ErrMala {
			t.Errorf("%s: vale en otra app: %v", p.name, err)
		}
	}

	// Lo que pide la pasarela por su cuenta: los avisos, en nombre de alguien, y /health.
	cfg := defaultAlerts()
	cfg.User = "ana"
	for nombre, aud := range map[string]string{"notas": "notas", "dossier": ""} {
		h.g.alertApp(context.Background(), cfg, nombre, func(n appNotice) string { return n.Text }, func(string, appNotice) {})
		got := app.llego(t, "/api/avisos")
		if got.Get("X-Auth-User") != "ana" || got.Get(proxykey.Header) != clave || (got.Get(identidad.Header) != "") != (aud != "") {
			t.Errorf("avisos de %s: %v", nombre, got)
		}
		if aud == "" {
			continue
		}
		if q, err := comprobador.Comprueba(t.Context(), got.Get(identidad.Header), aud, time.Now()); err != nil || q.Usr != "ana" || q.Via != "avisos" || q.AMR != nil || q.AuthTime != 0 {
			t.Errorf("avisos: %+v %v", q, err)
		}
	}
	h.g.checkApps(context.Background())
	if got := app.llego(t, "/health"); got.Get(proxykey.Header) != clave || got.Get("X-Auth-User") != "" || got.Get(identidad.Header) != "" {
		t.Errorf("/health: %v", got)
	}
}

// Sin par de claves (los tests) o sin clave compartida todavía, todo sigue: va lo que haya.
func TestFirmarSinNada(t *testing.T) {
	g := &gateway{apps: map[string]appSpec{"notas": {Name: "notas"}}}
	h := http.Header{}
	h.Set(identidad.Header, "del cliente")
	h.Set(proxykey.Header, "del cliente")
	g.firmar(h, "notas", quien{User: "ana", Name: "Ana Núñez", Role: "usuario"})
	if h.Get(identidad.Header) != "" || h.Get(proxykey.Header) != "" || h.Get("X-Auth-Name") != "Ana+N%C3%BA%C3%B1ez" {
		t.Errorf("%v", h)
	}
}

func TestClavePublica(t *testing.T) {
	h := newHarness(t)
	clave := conFirma(t, h)
	sitio := httptest.NewServer(h.g.siteHandler("dossier"))
	defer sitio.Close()
	const n = "00112233445566778899aabbccddeeff"
	pide := func(metodo, dir string, cab ...string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(metodo, dir, nil)
		for i := 0; i < len(cab); i += 2 {
			req.Header.Set(cab[i], cab[i+1])
		}
		resp, err := h.client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if strings.Contains(string(b), clave) {
			t.Error("enseña la clave compartida")
		}
		return resp.StatusCode, string(b)
	}
	dir := h.gw.URL + identidad.Ruta + "?n=" + n
	if code, body := pide("GET", dir); code != 200 || !strings.Contains(body, `"prueba"`) {
		t.Errorf("a una app: %d %s", code, body)
	}
	for name, got := range map[string]func() (int, string){
		"de fuera":          func() (int, string) { return pide("GET", dir, "X-Forwarded-For", "203.0.113.9") },
		"de fuera, vacía":   func() (int, string) { return pide("GET", dir, "X-Forwarded-For", "") },
		"por el otro sitio": func() (int, string) { return pide("GET", sitio.URL+identidad.Ruta+"?n="+n) },
	} {
		if code, body := got(); code != 404 || strings.Contains(body, "prueba") {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, body := pide("POST", dir); code < 400 || strings.Contains(body, "prueba") {
		t.Errorf("POST: %d %s", code, body)
	}
	if code, _ := pide("GET", h.gw.URL+identidad.Ruta); code != 400 {
		t.Errorf("sin n: %d", code)
	}
	h.g.firma = nil
	if code, _ := pide("GET", dir); code != 503 {
		t.Errorf("sin firmar: %d", code)
	}
}

// Una app en marcha cree a la pasarela también después de que reinicie, sin que nadie
// vuelva a entrar. platform/app prueba lo mismo con muchas peticiones a la vez.
func TestReinicioDeLaPasarela(t *testing.T) {
	h := newHarness(t)
	clave := conFirma(t, h)
	c := identidad.NuevoComprobador(h.gw.URL, clave)
	for vuelta := range 2 {
		cab := http.Header{}
		h.g.firmar(cab, "hola", quien{User: "ana", Role: "usuario"})
		if q, err := c.Comprueba(t.Context(), cab.Get(identidad.Header), "hola", time.Now()); err != nil || q.Usr != "ana" {
			t.Fatalf("vuelta %d: %+v %v", vuelta, q, err)
		}
		h.g.firma, _ = identidad.NuevoFirmante()
	}
}

func TestListasSinClave(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	hace := func(dias int) time.Time { return now.AddDate(0, 0, -dias) }
	g := &gateway{apps: map[string]appSpec{"dossier": {Name: "dossier", Kind: "node"}, "a": {}, "b": {}, "c": {}, "d": {}, "e": {}}}
	apps := []appStatus{
		{Name: "a", Identidad: &usoIdentidad{Desde: hace(8), Firmadas: 3, Malas: 2}},
		{Name: "b", Identidad: &usoIdentidad{Desde: hace(6)}},                            // poco tiempo en marcha
		{Name: "c", Identidad: &usoIdentidad{Desde: hace(30), UltimaSinFirma: hace(1)}},  // la usó ayer
		{Name: "d", Identidad: &usoIdentidad{Desde: hace(30), UltimaSinFirma: hace(20)}}, // hace mucho
		{Name: "e"}, // no contesta, o es de la versión anterior
		{Name: "dossier"},
	}
	if listas, total := g.listasSinClave(apps, now); listas != 2 || total != 5 {
		t.Errorf("%d de %d", listas, total)
	}
}

// Lo que cuenta cada app en /health llega a Administración; una de la versión anterior no
// lo dice, y no es un fallo.
func TestUsoEnElEstado(t *testing.T) {
	h := newHarness(t)
	nueva := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"app":"n","version":"v","db":"ok","identidad":{"firmadas":5,"solo_clave":4,"sin_comprobar":3,"malas":2,"desde":"2026-12-20T10:00:00Z","ultima_sin_firma":"2026-12-21T10:00:00Z"}}`)
	}))
	defer nueva.Close()
	vieja := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"app":"v","version":"v","db":"ok"}`)
	}))
	defer vieja.Close()
	h.g.apps = map[string]appSpec{"n": {Name: "n", Port: portOf(t, nueva)}, "v": {Name: "v", Port: portOf(t, vieja)}}
	got := h.g.checkApps(context.Background())
	want := usoIdentidad{5, 4, 3, 2, time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)}
	if len(got) != 2 || !got[0].OK || got[0].Identidad == nil || *got[0].Identidad != want {
		t.Errorf("la nueva: %+v", got)
	}
	if !got[1].OK || got[1].Identidad != nil {
		t.Errorf("la de antes: %+v", got[1])
	}
}

// Los avisos de seguridad llegan encendidos a quien ya tenía su configuración guardada, y
// se pueden apagar.
func TestAvisosDeSeguridadDeSerie(t *testing.T) {
	a := newAlerter(t.TempDir())
	os.MkdirAll(filepath.Dir(a.configPath), 0o700)
	os.WriteFile(a.configPath, []byte(`{"enabled":true,"backups":{"failed":true}}`), 0o600)
	c := a.config()
	if !c.Security.On {
		t.Error("apagados con la configuración de antes")
	}
	c.Security.On = false
	if err := a.saveConfig(c); err != nil || a.config().Security.On {
		t.Errorf("no se apagan: %v", err)
	}
	var s alertsState
	json.Unmarshal([]byte(`{"init":true}`), &s)
	if !s.SecurityAt.IsZero() || (sentAlert{Kind: "seguridad"}).What() != "Seguridad" {
		t.Error("estado o nombre de la clase")
	}
}
