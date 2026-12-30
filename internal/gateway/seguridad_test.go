package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"homeserver/platform/statefile"
)

const dia = 24 * time.Hour

// ---- Sesiones (SEG-05) ----

func TestSesionConMaximoAbsoluto(t *testing.T) {
	s, _ := newSessionStore(filepath.Join(t.TempDir(), "s.json"), appSessionTTL, appSessionIdle)
	t0 := time.Now()
	cookie, _, _ := s.abre(session{User: "ana", IP: "192.0.2.1"}, t0)
	for d := 0; d <= 90; d += 10 { // en uso, así que la inactividad no la cierra
		if _, ok := s.get(cookie, "192.0.2.1", t0.Add(time.Duration(d)*dia)); !ok {
			t.Fatalf("cerrada a los %d días", d)
		}
	}
	if _, ok := s.get(cookie, "192.0.2.1", t0.Add(91*dia)); ok {
		t.Fatal("una sesión de 91 días sigue valiendo")
	}
}

// Una sesión guardada sin fecha de creación cuenta desde ahora, y solo una vez.
func TestSesionSinFechaDeCreacion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	b, _ := json.Marshal(map[string]any{hashSession("galleta"): map[string]any{"id": "x", "user": "ana", "last_seen": time.Now()}})
	os.WriteFile(path, b, 0o600)
	s, err := newSessionStore(path, appSessionTTL, appSessionIdle)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.get("galleta", "", time.Now()); !ok {
		t.Fatal("la actualización cierra una sesión abierta")
	}
	first := s.byHash[hashSession("galleta")].Created
	again, _ := newSessionStore(path, appSessionTTL, appSessionIdle)
	if got := again.byHash[hashSession("galleta")].Created; got.IsZero() || !got.Equal(first) {
		t.Fatalf("cada arranque vuelve a empezar la cuenta: %v y %v", first, got)
	}
}

// Con el almacenamiento lleno la pasarela arranca igual: sin ella no se podría
// entrar ni a hacer sitio. Tampoco la para un fichero estropeado: se aparta.
func TestArrancaSinPoderGuardarSesiones(t *testing.T) {
	dir := t.TempDir()
	guardada := func(user string) []byte {
		b, _ := json.Marshal(map[string]any{hashSession("galleta"): map[string]any{"id": "x", "user": user, "last_seen": time.Now()}})
		return b
	}
	for name, user := range map[string]string{"gateway-sessions.json": "", "gateway-app-sessions.json": "ana"} {
		os.WriteFile(filepath.Join(dir, name), guardada(user), 0o600)
	}
	guardaCon(t, func(string, []byte) error { return errors.New("sin espacio") })
	log := slog.New(slog.DiscardHandler)
	panel, apps, rotas := openSessions(dir, "hash-1", log)
	if len(rotas) > 0 {
		t.Fatalf("da por rotos ficheros que se leen: %v", rotas)
	}
	now := time.Now()
	for name, s := range map[string]*sessionStore{"panel": panel, "apps": apps} {
		if _, ok := s.get("galleta", "", now); !ok {
			t.Errorf("%s: pierde las sesiones", name)
		}
	}
	// Al haber sitio se guardan solas con el uso.
	guardarFichero = statefile.Write
	panel.get("galleta", "", now.Add(guardarUso+time.Minute))
	if b, _ := os.ReadFile(filepath.Join(dir, "gateway-sessions.json")); !strings.Contains(string(b), `"cred":"`) {
		t.Error("no se vuelve a intentar guardar")
	}

	os.WriteFile(filepath.Join(dir, "gateway-app-sessions.json"), []byte("{roto"), 0o600)
	_, apps, rotas = openSessions(dir, "hash-1", log)
	if len(rotas) != 1 || rotas[0] != "gateway-app-sessions.json" || len(apps.list(now)) != 0 {
		t.Errorf("fichero que no se entiende: %v", rotas)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "gateway-app-sessions.json.roto-*")); len(m) != 1 {
		t.Errorf("no queda apartado: %v", m)
	}
	if _, _, err := apps.abre(session{User: "ana"}, now); err != nil {
		t.Errorf("no se puede entrar después: %v", err)
	}
}

func TestCambiarContrasenaCierraLasDemasSesiones(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.appLogin(t, c, "ana", []string{"hola"}, "usuario")
	mine := h.g.appSessions.list(time.Now())[0]
	now := time.Now()
	other, _, _ := h.g.appSessions.abre(session{User: "ana", IP: "192.0.2.9", Agent: "otro móvil"}, now)
	eva, _, _ := h.g.appSessions.abre(session{User: "eva", IP: "192.0.2.9"}, now)
	cambio := func(actual string) int {
		req, _ := http.NewRequest("POST", h.gw.URL+"/hola/_cuenta", strings.NewReader(url.Values{"csrf": {mine.CSRF}, "action": {"password"},
			"current": {actual}, "new": {"otra-mas-larga"}, "repeat": {"otra-mas-larga"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		h.toma(c, resp)
		return resp.StatusCode
	}
	if st := cambio("mala"); st != http.StatusUnauthorized {
		t.Fatalf("contraseña actual mala: %d", st)
	}
	if _, ok := h.g.appSessions.get(other, "", now); !ok {
		t.Fatal("un cambio fallido cierra sesiones")
	}
	if st := cambio(h.claves["ana"]); st != http.StatusOK {
		t.Fatalf("cambio: %d", st)
	}
	if _, ok := h.g.appSessions.get(other, "", now); ok {
		t.Fatal("la sesión del otro dispositivo sigue abierta")
	}
	if _, ok := h.g.appSessions.get(eva, "", now); !ok {
		t.Fatal("cierra la sesión de otra cuenta")
	}
	if resp, _ := c.Get(h.gw.URL + "/hola/x"); resp.StatusCode != http.StatusOK {
		t.Fatalf("cierra también la sesión que cambia la contraseña: %d", resp.StatusCode)
	}
}

// La contraseña del panel se cambia por consola: al reiniciar se cierran las
// sesiones abiertas con la anterior, pero no las de antes de esta versión.
func TestCambiarContrasenaDelPanel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	now := time.Now()
	abrir := func(hash string) *sessionStore {
		s, err := newSessionStore(path, sessionTTL, sessionIdle)
		if err != nil {
			t.Fatal(err)
		}
		if hash != "" {
			if _, err := s.keepCred(hash, now); err != nil {
				t.Fatal(err)
			}
		}
		return s
	}
	vieja, _, _ := abrir("").abre(session{}, now) // versión anterior: sin huella
	nueva, _, _ := abrir("hash-1").abre(session{}, now)
	s := abrir("hash-1")
	for _, c := range []string{vieja, nueva} {
		if _, ok := s.get(c, "", now); !ok {
			t.Fatal("un reinicio sin cambios cierra sesiones")
		}
	}
	s = abrir("hash-2")
	for _, c := range []string{vieja, nueva} {
		if _, ok := s.get(c, "", now); ok {
			t.Fatal("la sesión sobrevive al cambio de contraseña")
		}
	}
}

// ---- Logins (SEG-06) ----

// 100 intentos a la vez de una dirección no pasan todos el control antes de
// contarse, y no impiden entrar a los demás ni en el panel.
func TestIntentosEnParalelo(t *testing.T) {
	h := newHarness(t)
	pass, _ := h.g.users.create("ana", "Ana", []string{"hola"}, "usuario")
	entra := func(ruta, ip string, form url.Values) int {
		req, _ := http.NewRequest("POST", h.gw.URL+ruta, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", ip)
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Error(err)
			return 0
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	var tried atomic.Int32
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			user := "ana"
			if i%2 == 0 {
				user = fmt.Sprintf("cuenta%d", i)
			}
			if entra("/hola/_login", "198.51.100.7", url.Values{"username": {user}, "password": {"mala"}}) != http.StatusTooManyRequests {
				tried.Add(1)
			}
		})
	}
	wg.Wait()
	if n := tried.Load(); n == 0 || n > 20 {
		t.Fatalf("han llegado a comprobarse %d contraseñas de una sola dirección", n)
	}
	if n := len(h.g.audit.recientes(1000)); n > 25 {
		t.Fatalf("%d líneas de auditoría", n)
	}
	if st := entra("/hola/_login", "198.51.100.7", url.Values{"username": {"ana"}, "password": {pass}}); st != http.StatusTooManyRequests {
		t.Fatalf("quien ataca sigue probando: %d", st)
	}
	if st := entra("/hola/_login", "203.0.113.5", url.Values{"username": {"ana"}, "password": {pass}}); st != http.StatusSeeOther {
		t.Fatalf("el dueño no puede entrar desde otra red: %d", st)
	}
	if st := entra("/login", "198.51.100.7", url.Values{"password": {"correcta-y-larga"}, "code": {h.code()}}); st != http.StatusSeeOther {
		t.Fatalf("el panel queda cerrado por los intentos en una app: %d", st)
	}
}

// Los ataques desde muchas redes tienen un tope, que no frena a quien ya tiene
// una sesión en su red.
func TestLimiteTotal(t *testing.T) {
	l := newLoginLimits(20, 10)
	now := time.Now()
	for i := range 10 {
		if try, _, _ := l.reserve(fmt.Sprint("c", i), fmt.Sprintf("198.51.100.%d", i), false, now); try == nil {
			t.Fatalf("intento %d rechazado", i)
		}
	}
	if try, wait, tell := l.reserve("ana", "203.0.113.1", false, now); try != nil || wait <= 0 || !tell {
		t.Fatal("no hay tope para los ataques repartidos")
	}
	if _, _, tell := l.reserve("eva", "203.0.113.2", false, now); tell {
		t.Fatal("cada bloqueo del total deja una línea en la auditoría")
	}
	try, _, _ := l.reserve("ana", "203.0.113.1", true, now)
	if try == nil {
		t.Fatal("el tope deja fuera al dueño en su red de siempre")
	}
	// No contaba en el total: acertar no deja sitio a nadie más.
	if try.good(); len(l.total.tries["*"]) != 10 {
		t.Fatalf("total tras acertar: %d", len(l.total.tries["*"]))
	}
}

func TestEsperaCreciente(t *testing.T) {
	b, now := newBackoff(), time.Now()
	for i := range backoffFree {
		if b.reserve("a", now) != 0 {
			t.Fatalf("intento %d con espera", i)
		}
	}
	for _, want := range []time.Duration{1, 2, 4, 8, 15, 15} {
		wait := b.reserve("a", now)
		if wait != want*time.Minute {
			t.Fatalf("espera %v, quiero %d min", wait, want)
		}
		now = now.Add(wait)
		if b.reserve("a", now) != 0 {
			t.Fatal("cumplida la espera no deja probar")
		}
	}
	if b.reserve("b", now) != 0 {
		t.Fatal("la espera de una clave frena a otra")
	}
	// Un intento que no se llega a comprobar no cuenta; acertar borra los fallos.
	b.release("b")
	if _, ok := b.m["b"]; ok {
		t.Fatal("un intento sin comprobar sigue contando")
	}
	if b.forget("a"); b.reserve("a", now) != 0 {
		t.Fatal("tras acertar sigue la espera")
	}
}

// Quien ha cumplido la espera y se encuentra el servidor ocupado puede probar
// otra vez en el momento.
func TestSinComprobarNoRepiteLaEspera(t *testing.T) {
	l, now := newLoginLimits(20, 100), time.Now()
	for range backoffFree {
		l.reserve("ana", "192.0.2.1", false, now)
	}
	now = now.Add(61 * time.Second)
	try, wait, _ := l.reserve("ana", "192.0.2.1", false, now)
	if try == nil {
		t.Fatalf("cumplida la espera no deja probar: %v", wait)
	}
	try.undo()
	now = now.Add(time.Second)
	if try, wait, _ = l.reserve("ana", "192.0.2.1", false, now); try == nil {
		t.Fatalf("hay que esperar otra vez: %v", wait)
	}
	// Este sí falla: cuenta como el sexto.
	if _, wait, _ = l.reserve("ana", "192.0.2.1", false, now); wait != 2*time.Minute {
		t.Fatalf("espera tras fallar: %v", wait)
	}
}

func TestFrenosConMemoriaAcotada(t *testing.T) {
	l, b, now := newLimiter(3, time.Hour), newBackoff(), time.Now()
	for i := range maxKeys + 500 {
		k := fmt.Sprint(i)
		l.reserve(k, now.Add(time.Duration(i)*time.Millisecond))
		b.reserve(k, now.Add(time.Duration(i)*time.Millisecond))
	}
	if len(l.tries) > maxKeys || len(b.m) > maxKeys {
		t.Fatalf("claves: %d y %d", len(l.tries), len(b.m))
	}
	if _, ok := b.m[fmt.Sprint(maxKeys+499)]; !ok {
		t.Fatal("se olvida lo último en vez de lo más antiguo")
	}
}

func TestRedDeUnaDireccion(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.7": "192.0.2.7", "::ffff:192.0.2.7": "192.0.2.7", "2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64", "2001:db8:1:2:ffff::1": "2001:db8:1:2::/64", "basura": "?", "": "?",
	} {
		if got := ipKey(in); got != want {
			t.Errorf("%q: %q, quiero %q", in, got, want)
		}
	}
}

// En la casilla del usuario se escribe a veces la contraseña: no acaba en la
// auditoría.
func TestAuditoriaSinLoTecleado(t *testing.T) {
	h := newHarness(t)
	h.g.users.create("ana", "Ana", []string{"hola"}, "usuario")
	for _, u := range []string{"mi-contrasena-secreta", "ana"} {
		http.PostForm(h.gw.URL+"/hola/_login", url.Values{"username": {u}, "password": {"mala"}})
	}
	b, _ := os.ReadFile(h.g.audit.fallos())
	if strings.Contains(string(b), "secreta") || !strings.Contains(string(b), `"usuario":"ana"`) {
		t.Fatalf("auditoría: %s", b)
	}
}

// ---- Caducidad de los tokens y caché (SEG-33, SEG-34) ----

func TestCaducidadDeTokenValidada(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.login(t, c)
	s := h.g.sessions.list(time.Now())[0]
	crear := func(name string, days ...string) int {
		req, _ := http.NewRequest("POST", h.gw.URL+"/panel/tokens", strings.NewReader(url.Values{"csrf": {s.CSRF}, "name": {name}, "apps": {"hola"}, "days": days}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for i, days := range [][]string{nil, {""}, {"-1"}, {"treinta"}, {"3651"}, {"9999999999"}, {"200000000"}, {"30.5"}} {
		if st := crear(fmt.Sprint("malo", i), days...); st != http.StatusBadRequest {
			t.Errorf("días %q: %d", days, st)
		}
	}
	if m, _ := h.g.tokens.list(); len(m) != 0 {
		t.Fatalf("tokens creados con una caducidad que no se entiende: %v", m)
	}
	crear("mes", "30")
	crear("siempre", "0")
	m, _ := h.g.tokens.list()
	if e := m["mes"]; e.Expires == nil || e.Expires.Sub(e.Created) != 30*dia {
		t.Fatalf("30 días: %+v", e)
	}
	if e, ok := m["siempre"]; !ok || e.Expires != nil {
		t.Fatalf("sin caducidad, pedido a propósito: %+v", e)
	}
	if _, err := h.g.tokens.create("negativo", "", []string{"*"}, -time.Hour); err == nil {
		t.Fatal("un plazo negativo da un token sin caducidad")
	}
}

func TestPaginasSinCache(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.login(t, c)
	h.appLogin(t, c, "ana", []string{"hola"}, "usuario")
	comprobar := func(name string, resp *http.Response, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Content-Security-Policy") != gatewayCSP {
			t.Errorf("%s (%d): %q %q", name, resp.StatusCode, resp.Header.Get("Cache-Control"), resp.Header.Get("Content-Security-Policy"))
		}
	}
	for _, p := range []string{"/", "/administracion/", "/panel/frag/security", "/hola/_cuenta", "/_cuenta/clave"} {
		resp, err := c.Get(h.gw.URL + p)
		comprobar(p, resp, err)
	}
	for _, p := range []string{"/hola/_login", "/_login", "/login"} {
		resp, err := http.Get(h.gw.URL + p)
		comprobar(p, resp, err)
	}
	// También las que responden con un error.
	resp, err := http.PostForm(h.gw.URL+"/hola/_login", url.Values{"username": {"ana"}, "password": {"mala"}})
	comprobar("login fallido", resp, err)
}

// ---- Avisos (SEG-11, SEG-18) ----

// fakeTelegram recibe los avisos; con down falla.
type fakeTelegram struct {
	mu   sync.Mutex
	down bool
	sent []string
}

func (f *fakeTelegram) set(down bool) {
	f.mu.Lock()
	f.down = down
	f.mu.Unlock()
}

func (f *fakeTelegram) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	return out
}

func avisosDe(t *testing.T, name, kind string, app http.HandlerFunc) (*harness, *fakeTelegram) {
	t.Helper()
	h := newHarness(t)
	f := &fakeTelegram{}
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var m tgMessage
		json.NewDecoder(r.Body).Decode(&m)
		f.sent = append(f.sent, m.Text)
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(tg.Close)
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	h.g.alerts.telegramAPI = tg.URL
	h.g.alerts.phone = func(context.Context) phoneStatus { return phoneStatus{} }
	writeEnvFile(h.g.assistantPath("claves.env"), map[string]string{"TELEGRAM_TOKEN": "123:abc", "TELEGRAM_USER_ID": "42"})
	h.g.apps = map[string]appSpec{name: {Name: name, Kind: kind, Port: portOf(t, srv)}}
	h.g.users.create("ana", "Ana", []string{name}, "usuario")
	c := defaultAlerts()
	c.User, c.QuietFrom, c.QuietTo = "ana", "", ""
	c.Apps.On = false
	h.g.alerts.saveConfig(c)
	return h, f
}

// Una app de la versión anterior contesta 405 al POST: ni aviso ni fallo, y en
// cuanto se actualiza llega lo que tenía.
func TestAvisosConUnaAppAnterior(t *testing.T) {
	var updated atomic.Bool
	h, tg := avisosDe(t, "agenda", "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/avisos" {
			return
		}
		if r.Method == "POST" != updated.Load() {
			w.WriteHeader(http.StatusMethodNotAllowed)
			io.WriteString(w, `[{"tipo":"x","texto":"esto no es un aviso"}]`)
			return
		}
		io.WriteString(w, `[{"tipo":"recordatorio","texto":"Dentista"}]`)
	})
	ctx, now := context.Background(), time.Now()
	h.g.checkAlerts(ctx, now)
	if got := tg.take(); len(got) != 0 || len(h.g.alerts.recentAlerts(5)) != 0 {
		t.Fatalf("con la app anterior: %q", got)
	}
	updated.Store(true)
	h.g.checkAlerts(ctx, now.Add(time.Minute))
	if got := tg.take(); len(got) != 1 || got[0] != "Dentista" {
		t.Fatalf("con la app actualizada: %q", got)
	}
}

// Los textos no quedan en claro en el disco, pero lo que no se pudo enviar
// sobrevive a un reinicio: la app ya lo dio por entregado.
func TestAvisosSinTextoEnElDisco(t *testing.T) {
	calls := 0
	h, tg := avisosDe(t, "agenda", "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/avisos" {
			return
		}
		if calls++; calls == 1 {
			io.WriteString(w, `[{"tipo":"recordatorio","texto":"Médico"},{"tipo":"recordatorio","texto":"Dentista"}]`)
			return
		}
		io.WriteString(w, `[]`)
	})
	enClaro := func() string {
		t.Helper()
		b, err := os.ReadFile(h.g.alerts.statePath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "Dentista") || strings.Contains(string(b), "dico") {
			t.Fatalf("texto en claro: %s", b)
		}
		return string(b)
	}
	reinicio := func() {
		tgURL, phone := h.g.alerts.telegramAPI, h.g.alerts.phone
		h.g.alerts = newAlerter(h.g.srvDir)
		h.g.alerts.telegramAPI, h.g.alerts.phone = tgURL, phone
	}
	ctx, now := context.Background(), time.Now()
	tg.set(true)
	h.g.checkAlerts(ctx, now)
	enClaro()
	if r := h.g.alerts.recentAlerts(5); len(r) != 2 || r[0].Error == "" || r[0].What() != "Agenda" {
		t.Fatalf("historial con el envío caído: %+v", r)
	}
	reinicio()
	tg.set(false)
	h.g.checkAlerts(ctx, now.Add(time.Minute))
	if got := tg.take(); strings.Join(got, ",") != "Médico,Dentista" {
		t.Fatalf("tras el reinicio: %q", got)
	}
	if b := enClaro(); strings.Contains(b, "sealed") {
		t.Fatalf("queda lo ya enviado: %s", b)
	}
	if r := h.g.alerts.recentAlerts(5); len(r) != 2 || r[0].Error != "" || r[1].Error != "" {
		t.Fatalf("historial tras enviarlos: %+v", r)
	}
	h.g.checkAlerts(ctx, now.Add(2*time.Minute))
	if got := tg.take(); len(got) != 0 {
		t.Fatalf("se repiten: %q", got)
	}
}

// El fichero de la versión anterior pierde los textos al arrancar, sin perder
// lo que faltaba por enviar ni lo ya avisado.
func TestMigrarEstadoDeAvisos(t *testing.T) {
	h, tg := avisosDe(t, "agenda", "", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `[]`) })
	now := time.Now().UTC().Truncate(time.Second)
	old := map[string]any{
		"init": true, "active": map[string]bool{"disco": true}, "deploys_at": now, "net_at": now, "chapters": map[string]float32{"7": 11},
		"pending": []string{"• Una serie: capítulo 11"},
		"log":     []any{map[string]any{"time": now, "kind": "agenda", "text": "Dentista", "error": "Telegram no responde"}},
		"outbox":  []any{map[string]any{"time": now, "kind": "agenda", "text": "Dentista"}},
	}
	if err := writeJSONFile(h.g.alerts.statePath, old); err != nil {
		t.Fatal(err)
	}
	if err := h.g.alerts.cleanState(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(h.g.alerts.statePath)
	if strings.Contains(string(b), "Dentista") || strings.Contains(string(b), "Una serie") {
		t.Fatalf("textos en claro tras migrar: %s", b)
	}
	s, err := h.g.alerts.state()
	if err != nil || !s.Init || !s.Active["disco"] || s.Chapters["7"] != 11 || len(s.pend.Chapters) != 1 || len(s.Log) != 1 {
		t.Fatalf("estado migrado: %v %+v", err, s)
	}
	h.g.checkAlerts(context.Background(), now.Add(time.Minute))
	if got := tg.take(); len(got) == 0 || got[0] != "Dentista" {
		t.Fatalf("el pendiente se pierde: %q", got)
	}
	if r := h.g.alerts.recentAlerts(9); r[len(r)-1].Error != "" {
		t.Fatalf("historial: %+v", r)
	}
}

// ---- Asistente ----

func TestTokenDelAsistenteSeRenueva(t *testing.T) {
	h := newHarness(t)
	g := h.g
	g.users.create("ana", "Ana", []string{"hola"}, "usuario")
	path := g.assistantPath("claves.env")
	// Como lo dejó la versión anterior: sin caducidad.
	old, err := g.tokens.create(assistantToken, "ana", []string{"hola"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	writeEnvFile(path, map[string]string{"APPS_TOKEN": old, "APPS_USER": "ana", "APPS": "hola", "LLM_API_KEY": "clave"})
	vale := func(tok string, now time.Time) bool { _, _, ok := g.tokens.check(tok, "hola", now); return ok }
	now := time.Now()
	g.renewAssistantToken(now)
	m := readEnvFile(path)
	tok := m["APPS_TOKEN"]
	if tok == old || !vale(tok, now) || m["LLM_API_KEY"] != "clave" || m["APPS"] != "hola" {
		t.Fatalf("sin renovar: %v", tok == old)
	}
	if _, e, _ := g.tokens.check(tok, "hola", now); e.Expires == nil || e.Expires.Sub(now).Round(time.Hour) != 90*dia || e.User != "ana" || strings.Join(e.Apps, ",") != "hola" {
		t.Fatalf("token nuevo: %+v", e)
	}
	if _, _, ok := g.tokens.check(tok, "otra", now); ok {
		t.Fatal("el token renovado vale para una app que no tenía")
	}
	// Sin corte: el viejo sigue valiendo un rato, y luego no.
	if !vale(old, now.Add(time.Hour)) || vale(old, now.Add(renewGrace+time.Hour)) {
		t.Fatal("el token anterior no vale durante el cambio, o vale para siempre")
	}
	// No se toca hasta que falta poco.
	g.renewAssistantToken(now.Add(50 * dia))
	if readEnvFile(path)["APPS_TOKEN"] != tok {
		t.Fatal("se renueva antes de tiempo")
	}
	later := now.Add(61 * dia)
	g.renewAssistantToken(later)
	tok2 := readEnvFile(path)["APPS_TOKEN"]
	if tok2 == tok || !vale(tok2, now.Add(140*dia)) || !vale(tok, later) {
		t.Fatal("no se renueva a falta de un mes")
	}
	// La pasarela se paró entre guardar el token y entregarlo: el asistente
	// tiene el anterior y se le da otro.
	m = readEnvFile(path)
	m["APPS_TOKEN"] = tok
	writeEnvFile(path, m)
	g.renewAssistantToken(later)
	if tok3 := readEnvFile(path)["APPS_TOKEN"]; tok3 == tok || !vale(tok3, later) || !vale(tok, later) {
		t.Fatal("una renovación a medias no se termina")
	}
	// Revocado a propósito: no revive.
	g.revokeAssistantTokens()
	last := readEnvFile(path)["APPS_TOKEN"]
	g.renewAssistantToken(later)
	if readEnvFile(path)["APPS_TOKEN"] != last || vale(last, later) || vale(tok, later) {
		t.Fatal("un token revocado vuelve a valer")
	}
}

// Quitar el token del asistente, también desde la consola, quita el de antes de
// renovarlo.
func TestRevocarTokenRenovado(t *testing.T) {
	s := &tokenStore{path: filepath.Join(t.TempDir(), "t.json")}
	now := time.Now()
	viejo, _ := s.create(assistantToken, "ana", []string{"hola"}, 0)
	otro, _ := s.create("otro", "ana", []string{"hola"}, 0)
	if ok, err := s.renew(assistantToken, viejo, 90*dia, 30*dia, now, func(string) error { return nil }); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := s.revoke(assistantToken); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.check(viejo, "hola", now); ok {
		t.Fatal("el token anterior sigue valiendo tras revocarlo")
	}
	if _, _, ok := s.check(otro, "hola", now); !ok {
		t.Fatal("revoca otro token")
	}
	if s.revoke(assistantToken) == nil || s.revoke("nadie") == nil {
		t.Fatal("no avisa de que no existe")
	}
}

// Si no se puede entregar el token nuevo, el de siempre sigue como estaba.
func TestRenovarSinPoderEntregar(t *testing.T) {
	s := &tokenStore{path: filepath.Join(t.TempDir(), "t.json")}
	now := time.Now()
	tok, _ := s.create("bot", "ana", []string{"hola"}, 10*dia)
	ok, err := s.renew("bot", tok, 90*dia, 30*dia, now, func(string) error { return errors.New("disco lleno") })
	if ok || err == nil {
		t.Fatal("da por buena una renovación fallida")
	}
	if _, _, ok := s.check(tok, "hola", now.Add(5*dia)); !ok {
		t.Fatal("el token deja de valer")
	}
	if m, _ := s.list(); len(m) != 1 {
		t.Fatalf("tokens: %v", m)
	}
}

func TestAjustesDelAsistente(t *testing.T) {
	h := newHarness(t)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: noRedirect}
	h.login(t, c)
	s := h.g.sessions.list(time.Now())[0]
	path := h.g.assistantPath("claves.env")
	guardar := func(form url.Values) int {
		form.Set("csrf", s.CSRF)
		form.Set("action", "save")
		form.Set("daily_limit", "200")
		resp, err := c.PostForm(h.gw.URL+"/panel/asistente", form)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	pagina := func() string {
		resp, err := c.Get(h.gw.URL + "/panel/frag/asistente")
		if err != nil {
			t.Fatal(err)
		}
		return body(t, resp)
	}
	const casilla = `name="allow_delete" value="1"`
	if p := pagina(); !strings.Contains(p, casilla) || strings.Contains(p, casilla+" checked") {
		t.Fatal("la casilla de borrar no está, o está marcada de fábrica")
	}

	// Un proveedor retirado: aviso, y guardar otra cosa no lo toca.
	antes := map[string]string{"LLM_PROVIDER": "groq", "LLM_BASE_URL": "https://api.groq.com/openai/v1", "LLM_API_KEY": "gsk_clave", "DAILY_LIMIT": "200"}
	writeEnvFile(path, antes)
	if p := pagina(); !strings.Contains(p, "ya no se ofrece") || !strings.Contains(p, `value="revisar" selected`) || strings.Contains(p, `value="groq"`) {
		t.Fatalf("sin aviso del proveedor retirado: %s", p)
	}
	if st := guardar(url.Values{"provider": {"revisar"}, "allow_delete": {"1"}}); st != http.StatusSeeOther {
		t.Fatalf("guardar con un proveedor retirado: %d", st)
	}
	m := readEnvFile(path)
	for k, v := range antes {
		if m[k] != v {
			t.Errorf("%s ha cambiado", k)
		}
	}
	if m["TALIA_BORRAR"] != "1" || !strings.Contains(pagina(), casilla+" checked") {
		t.Fatalf("la casilla de borrar no se guarda: %v", m)
	}

	// Con los de ahora hace falta el modelo: el asistente no sabe elegirlo.
	if st := guardar(url.Values{"provider": {"openai"}}); st != http.StatusBadRequest {
		t.Fatalf("OpenAI sin modelo: %d", st)
	}
	// Al elegir uno de los de ahora se va el aviso; desmarcar quita el permiso.
	if st := guardar(url.Values{"provider": {"openai"}, "llm_model": {"gpt-5.4-mini"}}); st != http.StatusSeeOther {
		t.Fatalf("OpenAI: %d", st)
	}
	if m = readEnvFile(path); m["LLM_BASE_URL"] != openAIBase || m["TALIA_BORRAR"] != "" || strings.Contains(pagina(), "ya no se ofrece") {
		t.Fatalf("tras cambiar de proveedor: %v", m)
	}

	// El tope de tokens: opcional, se guarda, se enseña y se quita.
	con := func(tokens string) url.Values {
		return url.Values{"provider": {"openai"}, "llm_model": {"gpt-5.4-mini"}, "daily_tokens": {tokens}}
	}
	for _, malo := range []string{"0", "-1", "99999", "100000001", "1e6", "muchos"} {
		if st := guardar(con(malo)); st != http.StatusBadRequest {
			t.Errorf("tope %q: %d", malo, st)
		}
	}
	if st := guardar(con("2000000")); st != http.StatusSeeOther || readEnvFile(path)["DAILY_TOKENS"] != "2000000" || !strings.Contains(pagina(), `value="2000000"`) {
		t.Fatalf("poner un tope de tokens: %d %v", st, readEnvFile(path))
	}
	os.WriteFile(h.g.assistantPath("estado.json"), []byte(`{"updated_at":"`+time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano)+`","tokens_today":45000,"tokens_limit":2000000}`), 0o600)
	if p := pagina(); !strings.Contains(p, "45.000 de 2.000.000 tokens") {
		t.Fatalf("el panel no enseña el tope: %s", p)
	}
	if st := guardar(con("")); st != http.StatusSeeOther || readEnvFile(path)["DAILY_TOKENS"] != "" {
		t.Fatalf("quitar el tope de tokens: %d", st)
	}
}

// ---- Tamaño de lo que se manda (SEG-35) ----

func TestLimiteDeCuerpo(t *testing.T) {
	h := newHarness(t)
	var got atomic.Int64
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		got.Store(n)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
	}))
	defer app.Close()
	port := portOf(t, app)
	h.g.apps = map[string]appSpec{
		"gastos": {Name: "gastos", Port: port}, "entreno": {Name: "entreno", Port: port, MaxUploadMB: 5},
		"libros": {Name: "libros", Port: port, MaxUploadMB: 250}, "agenda": {Name: "agenda", Port: port},
		"dossier": {Name: "dossier", Port: port, MaxUploadMB: 25, Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443}},
	}
	site := httptest.NewServer(h.g.siteHandler("dossier"))
	defer site.Close()
	tok, _ := h.g.tokens.create("t", "", []string{"*"}, 0)
	manda := func(base, method, ruta string, mb int, chunked bool) int {
		t.Helper()
		var b io.Reader = io.LimitReader(ceros{}, int64(mb)<<20)
		req, _ := http.NewRequest(method, base+ruta, b)
		if !chunked {
			req.ContentLength = int64(mb) << 20
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Expect", "100-continue") // que la respuesta llegue sin mandar todo
		tr := &http.Transport{ExpectContinueTimeout: 5 * time.Second}
		defer tr.CloseIdleConnections()
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatalf("%s %s de %d MB: %v", method, ruta, mb, err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, c := range []struct {
		base, method, ruta string
		mb, want           int
	}{
		{h.gw.URL, "POST", "/gastos/nuevo", 1, 200},
		{h.gw.URL, "POST", "/gastos/nuevo", 2, 413},
		{h.gw.URL, "POST", "/gastos/mcp", 3, 200},
		{h.gw.URL, "POST", "/libros/api/series", 2, 413},
		{h.gw.URL, "POST", "/libros/api/books", 60, 200},
		{h.gw.URL, "PUT", "/libros/api/books/7/cover", 5, 200},
		{h.gw.URL, "PUT", "/libros/api/books/7/cover", 8, 413},
		{h.gw.URL, "POST", "/entreno/fotos", 15, 200},
		{h.gw.URL, "POST", "/entreno/fotos/7/borrar", 2, 413},
		{h.gw.URL, "POST", "/entreno/importar", 5, 200},
		{h.gw.URL, "PUT", "/agenda/dav/ana/contactos/x/1.vcf", 3, 200},
		{h.gw.URL, "PUT", "/agenda/dav/ana/contactos/x/1.vcf", 5, 413},
		{site.URL, "POST", "/api/import", 25, 200},
		{site.URL, "POST", "/api/import", 40, 413},
	} {
		if st := manda(c.base, c.method, c.ruta, c.mb, false); st != c.want {
			t.Errorf("%s %s de %d MB: %d, quiero %d", c.method, c.ruta, c.mb, st, c.want)
		}
		if c.want == 200 && got.Load() != int64(c.mb)<<20 {
			t.Errorf("%s %s: a la app le llegan %d bytes", c.method, c.ruta, got.Load())
		}
	}
	// Sin decir el tamaño, se corta al pasarse.
	got.Store(0)
	if st := manda(h.gw.URL, "POST", "/gastos/nuevo", 3, true); st != http.StatusRequestEntityTooLarge {
		t.Errorf("sin Content-Length: %d", st)
	}
	if got.Load() > formLimit {
		t.Errorf("a la app le llegan %d bytes", got.Load())
	}
}

type ceros struct{}

func (ceros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

// Las apps de deploy/apps.json que suben ficheros siguen pudiendo.
func TestLimitesDeAppsJSON(t *testing.T) {
	cat, err := loadApps(filepath.Join("..", "..", "deploy", "apps.json"))
	if err != nil {
		t.Fatal(err)
	}
	apps := cat.apps
	for _, c := range []struct {
		app, method, path string
		mb                int64
	}{
		{"libros", "POST", "/api/books", 255}, {"libros", "PUT", "/api/books/12/cover", 5},
		{"entreno", "POST", "/importar", 5}, {"entreno", "POST", "/fotos", 16},
		{"papeles", "POST", "/doc/3/archivo", 16}, {"papeles", "POST", "/api/v1/file.add", 16}, {"dossier", "POST", "/api/import", 25},
	} {
		if got := limiteCuerpo(apps[c.app], c.method, c.path); got < c.mb<<20 {
			t.Errorf("%s %s: %d MB, hacen falta %d", c.app, c.path, got>>20, c.mb)
		}
	}
	for name, routes := range uploads {
		if _, ok := apps[name]; !ok {
			t.Errorf("uploads tiene una app que no existe: %s", name)
		}
		for _, u := range routes {
			if u.mb == 0 && apps[name].MaxUploadMB == 0 {
				t.Errorf("%s %s necesita max_upload_mb", name, u.path)
			}
		}
	}
}
