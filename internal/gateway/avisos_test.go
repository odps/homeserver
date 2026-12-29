package gateway

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"homeserver/platform/webpush"
)

// ---- Un servidor con una app que avisa, Telegram y un servicio de push, todos de mentira ----

// servicioPush es el de Google, Mozilla…: guarda a quién se manda y contesta lo que se le diga.
type servicioPush struct {
	mu      sync.Mutex
	estado  int
	espera  string // Retry-After
	antes   func() // se llama en cada envío, para hacerlo esperar
	llegan  []string
	tamanos map[int]bool
	urge    string // la urgencia del último
	cuerpo  []byte // y lo que lleva, cifrado
}

func (s *servicioPush) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	antes := s.antes
	s.mu.Unlock()
	if antes != nil {
		antes()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.llegan = append(s.llegan, r.URL.Path)
	if s.tamanos == nil {
		s.tamanos = map[int]bool{}
	}
	s.tamanos[len(b)] = true
	s.urge, s.cuerpo = r.Header.Get("Urgency"), b
	h := http.Header{}
	if s.espera != "" {
		h.Set("Retry-After", s.espera)
	}
	return &http.Response{StatusCode: s.estado, Header: h, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

func (s *servicioPush) pon(estado int, espera string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.estado, s.espera = estado, espera
}

func (s *servicioPush) toma() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.llegan
	s.llegan = nil
	return out
}

type conAvisos struct {
	*instalacion
	push *servicioPush
	tg   string // la dirección del Telegram de mentira

	mu       sync.Mutex
	telegram []string
	caido    bool
	alLlegar func()
	hay      []string // lo que la agenda tiene por avisar
	agenda   int

	hechos      []string // lo que se le ha dicho a la agenda que está hecho, y lo que contesta
	estadoHecho int
	tarda       time.Duration
}

// avisosDeLuis es una instalación donde los avisos son de Luis, que tiene la agenda.
func avisosDeLuis(t *testing.T) *conAvisos {
	t.Helper()
	a := &conAvisos{instalacion: de2c(t), push: &servicioPush{estado: http.StatusCreated}, estadoHecho: http.StatusOK}
	tg := atiende(t, func(w http.ResponseWriter, r *http.Request) {
		var m tgMessage
		json.NewDecoder(r.Body).Decode(&m)
		a.mu.Lock()
		f := a.alLlegar
		a.mu.Unlock()
		if f != nil {
			f()
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.caido {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		a.telegram = append(a.telegram, m.Text)
		w.Write([]byte(`{"ok":true}`))
	})
	a.tg = tg.URL
	a.agenda = portOf(t, atiende(t, sana(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/avisos/hecho" {
			b, _ := io.ReadAll(r.Body)
			a.mu.Lock()
			a.hechos = append(a.hechos, r.Header.Get("X-Auth-User")+" "+string(b))
			estado, tarda := a.estadoHecho, a.tarda
			a.mu.Unlock()
			time.Sleep(tarda)
			if estado == http.StatusSeeOther {
				w.Header().Set("Location", "/otra")
			}
			w.WriteHeader(estado)
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		out := []appNotice{}
		for _, s := range a.hay {
			kind := "recordatorio"
			if strings.HasPrefix(s, inicioBuenosDias) {
				kind = "resumen"
			}
			n := appNotice{Kind: kind, Text: s, Posponer: strings.HasPrefix(s, "Recordatorio: ")}
			if strings.HasPrefix(s, "Recordatorio: Tarea") {
				n.Hecho = "t7"
			}
			out = append(out, n)
		}
		a.hay = nil
		json.NewEncoder(w).Encode(out)
	})))
	writeEnvFile(filepath.Join(a.srv, "data", assistantApp, "claves.env"), map[string]string{"TELEGRAM_TOKEN": "123:abc", "TELEGRAM_USER_ID": "42"})
	a.g.users.update("luis", func(u *appUser) error { u.Apps = []string{"agenda", "hola"}; return nil })
	c := defaultAlerts()
	c.User, c.PublicURL, c.QuietFrom, c.QuietTo = "luis", "https://srv.example", "", ""
	c.Apps.On = false
	c.Backups.PCDays, c.Backups.Failed = 0, false
	c.Security.On = false // la auditoría va con la hora de verdad y no con el reloj de aquí
	if err := a.g.alerts.saveConfig(c); err != nil {
		t.Fatal(err)
	}
	a.conecta()
	return a
}

// conecta pone a la pasarela de ahora los servicios de mentira.
func (a *conAvisos) conecta() {
	a.t.Helper()
	a.g.apps["agenda"] = appSpec{Name: "agenda", Port: a.agenda}
	a.g.alerts.telegramAPI = a.tg
	a.g.alerts.phone = func(context.Context) phoneStatus { return phoneStatus{} }
	em, err := a.g.alerts.push.emisor()
	if err != nil {
		a.t.Fatal(err)
	}
	em.SoloTests(a.push)
}

func (a *conAvisos) reinicia() { a.arranca(); a.conecta() }

func (a *conAvisos) config(f func(*alertsConfig)) {
	a.t.Helper()
	c := a.g.alerts.config()
	f(&c)
	if err := a.g.alerts.saveConfig(c); err != nil {
		a.t.Fatal(err)
	}
}

// avisa hace una ronda en la que la agenda tiene esos avisos.
func (a *conAvisos) avisa(textos ...string) {
	a.mu.Lock()
	a.hay = append(a.hay, textos...)
	a.mu.Unlock()
	a.reloj.pasa(time.Minute)
	a.g.checkAlerts(context.Background(), a.reloj.now())
}

func (a *conAvisos) tomaTelegram() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.telegram
	a.telegram = nil
	return out
}

func (a *conAvisos) deLuis() []avisoGuardado {
	a.t.Helper()
	d, _ := a.g.duenoAvisos("luis")
	list, err := a.g.alerts.bandeja.lista(d)
	if err != nil {
		a.t.Fatal(err)
	}
	return list
}

func (a *conAvisos) subs(user string) []suscripcion {
	a.t.Helper()
	d, ok := a.g.duenoAvisos(user)
	if !ok { // desactivada
		u, _ := a.g.users.get(user)
		d = duenoAvisos{User: user, Desde: u.Created}
	}
	list, err := a.g.alerts.push.de(d)
	if err != nil {
		a.t.Fatal(err)
	}
	return list
}

func destinoDe(nombre string) webpush.Destino {
	k, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	rand.Read(auth)
	b64 := base64.RawURLEncoding
	return webpush.Destino{Endpoint: "https://fcm.googleapis.com/fcm/send/" + nombre, P256dh: b64.EncodeToString(k.PublicKey().Bytes()), Auth: b64.EncodeToString(auth)}
}

func (n *persona) token() string {
	n.t.Helper()
	m := reCSRF.FindStringSubmatch(n.get("/_cuenta").texto)
	if m == nil {
		n.t.Fatal("sin formulario")
	}
	return m[1]
}

// manda es un fetch con JSON, como el de la página.
func (n *persona) manda(ruta, token, tipo, cuerpo string) contesta {
	n.t.Helper()
	req, _ := http.NewRequest("POST", n.base+ruta, strings.NewReader(cuerpo))
	req.Header.Set("Content-Type", tipo)
	req.Header.Set("Origin", n.base)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 16) Chrome/140 Mobile Safari/537.36")
	if token != "" {
		req.Header.Set("X-CSRF", token)
	}
	for k, v := range n.galleta {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		n.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return contesta{resp, string(b)}
}

// activa los avisos en ese navegador.
func (n *persona) activa(d webpush.Destino) (id string) {
	n.t.Helper()
	b, _ := json.Marshal(d)
	r := n.manda("/avisos/api/push", n.token(), "application/json", string(b))
	var out struct{ ID string }
	if json.Unmarshal([]byte(r.texto), &out); r.StatusCode != http.StatusCreated || out.ID == "" {
		n.t.Fatalf("activar: %d %s", r.StatusCode, r.texto)
	}
	return out.ID
}

func (a *conAvisos) luis() *persona {
	a.t.Helper()
	n := a.persona()
	a.entra(n, "luis", "clave-de-luis-2c", nil)
	return n
}

// ---- La ronda ----

// El mismo aviso llega a los tres sitios: por Telegram, letra por letra como siempre; en la
// bandeja, por partes; y al navegador, sin nada de lo que dice.
func TestAvisoEnLosTresSitios(t *testing.T) {
	a := avisosDeLuis(t)
	n := a.luis()
	n.activa(destinoDe("uno"))
	appendJSONL(t, a.g.deploysPath(), map[string]any{"time": a.reloj.now().Add(-time.Hour), "event": "x"})
	a.avisa("Dentista a las 10:00\nCalle Mayor", "Una cita bastante más larga que la otra, con su descripción entera\n\nVer: https://srv.example/agenda/dia/3?x=1")
	want := []string{"Dentista a las 10:00\nCalle Mayor", "Una cita bastante más larga que la otra, con su descripción entera\n\nVer: https://srv.example/agenda/dia/3?x=1"}
	if got := a.tomaTelegram(); !slices.Equal(got, want) {
		t.Fatalf("Telegram: %q", got)
	}
	list := a.deLuis()
	if len(list) != 2 || list[1].Titulo != "Agenda" || list[1].Cuerpo != want[0] || list[1].Enlace != "/agenda/" || list[1].Grupo != grupoApps ||
		list[0].Cuerpo != "Una cita bastante más larga que la otra, con su descripción entera" || list[0].Enlace != "/agenda/dia/3?x=1" {
		t.Fatalf("bandeja: %+v", list)
	}
	if got := a.push.toma(); len(got) != 2 || len(a.push.tamanos) != 1 {
		t.Fatalf("push: %v, tamaños %v", got, a.push.tamanos)
	}
	// Nada se repite.
	a.avisa()
	if len(a.tomaTelegram())+len(a.push.toma()) != 0 || len(a.deLuis()) != 2 {
		t.Fatal("se repiten")
	}
	// Apagados, no entra nada.
	a.config(func(c *alertsConfig) { c.Enabled = false })
	a.avisa("No")
	if len(a.deLuis()) != 2 || len(a.push.toma()) != 0 {
		t.Fatal("con los avisos apagados entra")
	}
}

// El «Buenos días» de un día cargado: entero en la bandeja, que es adonde lleva tocarlo, y
// en Telegram, lo que cabe, con las líneas enteras y su enlace.
func TestBuenosDias(t *testing.T) {
	a := avisosDeLuis(t)
	n := a.luis()
	corto := inicioBuenosDias + "Lunes, 2 de noviembre\n\n📅 Hoy\n• 10:00–11:00 · Dentista\n\n📰 Noticias\n• Titular (El País y 3 más)"
	a.avisa(corto)
	if got := a.tomaTelegram(); len(got) != 1 || got[0] != corto+"\n\nTu agenda: https://srv.example/agenda/" {
		t.Fatalf("Telegram: %q", got)
	}
	if av := a.deLuis()[0]; av.Titulo != "Buenos días" || av.Enlace != "" || !strings.HasPrefix(av.Cuerpo, "Lunes, 2 de noviembre\n\n📅 Hoy\n") || !strings.HasSuffix(av.Cuerpo, "3 más)") {
		t.Fatalf("bandeja: %+v", av)
	}

	largo := inicioBuenosDias + "Martes, 3 de noviembre\n\n✉️ Correo\n" + strings.Repeat("• 🔔 Un correo con su asunto, que ocupa lo suyo\n", 120) +
		"\n📰 Noticias\n• El último titular (El País)"
	a.avisa(largo)
	got := a.tomaTelegram()
	if len(got) != 1 || len(utf16.Encode([]rune(got[0]))) > 4096 || !strings.HasSuffix(got[0], "lo suyo\n… El resto, en Avisos.\n\nTu agenda: https://srv.example/agenda/") {
		t.Fatalf("Telegram: %d %q", len(got), got)
	}
	if av := a.deLuis()[0]; av.Cuerpo != strings.TrimPrefix(largo, inicioBuenosDias) {
		t.Fatalf("en la bandeja no está entero: %q", av.Cuerpo)
	}
	if s := n.get("/avisos/").texto; !strings.Contains(s, "Buenos días</span>") || !strings.Contains(s, "El último titular (El País)") {
		t.Fatal("en la página no se puede leer entero")
	}
	// Uno desmedido tampoco pasa a la bandeja sin límite.
	a.avisa(inicioBuenosDias + strings.Repeat("• línea entera\n", 5000))
	if c := a.deLuis()[0].Cuerpo; len(utf16.Encode([]rune(c))) > maxAviso+2 || !strings.HasSuffix(c, "• línea entera\n…") {
		t.Fatalf("sin límite o a medias: %d", len(c))
	}
}

func TestRecortaAviso(t *testing.T) {
	for _, x := range []struct {
		s     string
		cabe  int
		corto string
		si    bool
	}{
		{"uno\ndos", 7, "uno\ndos", false},
		{"uno\ndos\ntres", 7, "uno\ndos", true},
		{"uno\ndos\ntres", 9, "uno\ndos", true},
		{"🔔🔔", 4, "🔔🔔", false}, // cada una cuenta dos
		{"uno dos tres\n🔔🔔", 15, "uno dos tres", true},
		{"Primero\n• a\n\nTítulo\n• una línea larga", 26, "Primero\n• a", true}, // sin el título suelto
		{"una sola línea muy larga", 12, "una sola", true},
		{"T\nuna descripción larguísima en una línea", 25, "T\nuna descripción", true},
	} {
		if c, si := recortaAviso(x.s, x.cabe); c != x.corto || si != x.si {
			t.Errorf("%q a %d: %q %v", x.s, x.cabe, c, si)
		}
	}
}

// Nada de esto toca el chat: la pasarela no le pide ni le manda nada al asistente.
func TestAvisosFueraDelChat(t *testing.T) {
	a := avisosDeLuis(t)
	pedido := make(chan string, 10)
	a.g.apps[assistantApp] = appSpec{Name: assistantApp, Port: portOf(t, atiende(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			pedido <- r.Method + " " + r.URL.Path
		}
		w.Write([]byte(`{"version":"x","db":"ok"}`))
	}))}
	n := a.luis()
	n.activa(destinoDe("uno"))
	a.avisa("Dentista")
	n.quiere(n.get("/avisos/"), http.StatusOK, "")
	if len(pedido) > 0 {
		t.Fatalf("al asistente le llega %s", <-pedido)
	}
}

func TestPartesDeUnAviso(t *testing.T) {
	a := avisosDeLuis(t)
	a.g.apps["libros"] = appSpec{Name: "libros", Port: 1}
	c := a.g.alerts.config()
	for _, x := range []struct{ user, kind, texto, titulo, cuerpo, enlace string }{
		{"luis", "agenda", "Buenos días\n\nHoy: nada\n\nTu agenda: https://srv.example/agenda/", "Agenda", "Buenos días\n\nHoy: nada", "/agenda/"},
		{"luis", "capitulos", "Nuevo X: capítulo 2\nhttps://srv.example/libros/#/comics/7", "Capítulos nuevos", "Nuevo X: capítulo 2", "/libros/#/comics/7"},
		{"luis", "dossier", "A draft is ready\nhttps://srv.example:8443/applications/1", "Dossier", "A draft is ready", "https://srv.example:8443/applications/1"},
		// Ni un puerto que no es de ninguna app ni un sitio de fuera son el enlace del aviso.
		{"luis", "dossier", "Mira https://srv.example:9999/x", "Dossier", "Mira https://srv.example:9999/x", "/dossier/"},
		{"luis", "agenda", "Reunión en https://meet.example/abc", "Agenda", "Reunión en https://meet.example/abc", "/agenda/"},
		{"luis", "agenda", "Mal https://luis@srv.example/x", "Agenda", "Mal https://luis@srv.example/x", "/agenda/"},
		{"luis", "agenda", "Mal https://srv.example//malo.example/x", "Agenda", "Mal https://srv.example//malo.example/x", "/agenda/"},
		{"luis", "seguridad", avisoClave, "Seguridad", "Se ha cambiado una contraseña.", "/_cuenta"},
		{"ana", "seguridad", avisoMira, "Seguridad", "Mira Administración, Seguridad.", "/administracion/#security"},
		{"ana", "disco", "Queda poco espacio: 1.0 GB libres.", "Espacio libre", "Queda poco espacio: 1.0 GB libres.", "/administracion/"},
		{"luis", "disco", "Queda poco espacio: 1.0 GB libres.", "Espacio libre", "Queda poco espacio: 1.0 GB libres.", ""}, // no la abre
		{"luis", "app", "La app casa lleva 5 min sin funcionar: x.", "App caída", "La app casa lleva 5 min sin funcionar: x.", ""},
		{"luis", "app", "La app casa vuelve a funcionar.", "App recuperada", "La app casa vuelve a funcionar.", ""},
		{"luis", "app", "2 apps de la unidad x llevan 5 min sin funcionar: a y b.", "Apps caídas", "2 apps de la unidad x llevan 5 min sin funcionar: a y b.", ""},
		{"luis", "app", "2 apps de la unidad x vuelven a funcionar: a y b.", "Apps recuperadas", "2 apps de la unidad x vuelven a funcionar: a y b.", ""},
	} {
		c.User = x.user
		got := a.g.paraBandeja(c, pendingAlert{sentAlert: sentAlert{Kind: x.kind}, Text: x.texto})
		if got.Titulo != x.titulo || got.Cuerpo != x.cuerpo || got.Enlace != x.enlace {
			t.Errorf("%q: %q, %q, %q", x.texto, got.Titulo, got.Cuerpo, got.Enlace)
		}
	}
	if grupoDe("app") != grupoServidor || grupoDe("bateria_baja") != grupoServidor || grupoDe("capitulos") != grupoApps || grupoDe("series") != grupoApps {
		t.Error("grupos")
	}
}

// Sin bot, la bandeja y el push van igual.
func TestAvisosSinBot(t *testing.T) {
	a := avisosDeLuis(t)
	os.Remove(a.g.alerts.keysPath)
	n := a.luis()
	n.activa(destinoDe("uno"))
	a.avisa("Dentista")
	if len(a.deLuis()) != 1 || len(a.push.toma()) != 1 {
		t.Fatal("sin bot no llega")
	}
	// Y ni consta como fallo ni se queda en una cola que no va a salir.
	s, _ := a.g.alerts.state()
	if len(s.pend.Outbox) != 0 || len(s.Log) != 1 || s.Log[0].Error != "" {
		t.Fatalf("cola %d, historial %+v", len(s.pend.Outbox), s.Log)
	}
}

// Con un grupo apagado en Telegram, lo suyo ni se manda ni cuenta como fallo, tampoco lo que
// ya esperaba; el otro grupo sigue.
func TestTelegramApagadoPorGrupo(t *testing.T) {
	a := avisosDeLuis(t)
	a.avisa() // la primera ronda solo apunta por dónde van los eventos
	a.mu.Lock()
	a.caido = true
	a.mu.Unlock()
	a.avisa("En cola")
	a.mu.Lock()
	a.caido = false
	a.mu.Unlock()
	a.config(func(c *alertsConfig) { c.TelegramOff = []string{grupoApps} })
	appendJSONL(t, a.g.deploysPath(), map[string]any{"time": a.reloj.now().Add(time.Second), "event": "descartada", "tag": "v9", "prev": "v8", "detail": "x"})
	// Ni un momento en la cola: si la pasarela muere ahí, la versión anterior lo mandaría.
	bueno := guardarFichero
	guardarFichero = func(path string, b []byte) error {
		err := bueno(path, b)
		if path == a.g.alerts.statePath {
			s, _ := newAlerter(a.srv).state()
			for _, p := range s.pend.Outbox {
				if p.Text == "Dentista" {
					t.Error("está en la cola de Telegram")
				}
			}
		}
		return err
	}
	a.avisa("Dentista")
	guardarFichero = bueno
	if got := a.tomaTelegram(); len(got) != 1 || !strings.Contains(got[0], "v9") {
		t.Fatalf("Telegram: %q", got)
	}
	if len(a.deLuis()) != 3 {
		t.Fatalf("bandeja: %+v", a.deLuis())
	}
	for _, s := range a.g.alerts.recentAlerts(9) {
		if s.Error != "" {
			t.Errorf("cuenta como fallo: %+v", s)
		}
	}
	a.config(func(c *alertsConfig) { c.TelegramOff = nil })
	a.avisa()
	if got := a.tomaTelegram(); len(got) != 0 {
		t.Fatalf("al encenderlo salen los de antes: %q", got)
	}
}

// Un fichero de antes, sin el campo, y una página de antes, sin las casillas, son encendido.
func TestTelegramEncendidoDeSerie(t *testing.T) {
	a := avisosDeLuis(t)
	os.WriteFile(a.g.alerts.configPath, []byte(`{"enabled":true,"user":"luis"}`), 0o600)
	if c := a.g.alerts.config(); !c.porTelegram(grupoApps) || !c.porTelegram(grupoServidor) {
		t.Fatal("un fichero viejo los apaga")
	}
	c := defaultAlerts()
	for _, p := range []struct {
		extra string
		off   []string
	}{{"", nil}, {"&con_telegram=1&telegram_servidor=1", []string{grupoApps}}, {"", []string{grupoApps}},
		{"&con_telegram=1", []string{grupoApps, grupoServidor}}, {"&con_telegram=1&telegram_apps=1&telegram_servidor=1", nil}} {
		r := httptest.NewRequest("POST", "/panel/avisos", strings.NewReader("chapters_at=20:00&network_minutes=3"+
			"&battery_low=25&battery_high=90&temp_battery=45&temp_cpu=80&apps_minutes=5&disk_gb=2&backups_pc_days=3"+p.extra))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := applyAlertsForm(&c, r); err != nil || !slices.Equal(c.TelegramOff, p.off) {
			t.Fatalf("%q: %v, quiero %v (%v)", p.extra, c.TelegramOff, p.off, err)
		}
	}
}

// Telegram parado no retrasa el push, ni el push parado a Telegram: cada uno contesta solo
// cuando el otro ya ha recibido lo suyo.
func TestNingunoEsperaAlOtro(t *testing.T) {
	for _, parado := range []string{"telegram", "push"} {
		t.Run(parado, func(t *testing.T) {
			a := avisosDeLuis(t)
			n := a.luis()
			n.activa(destinoDe("uno"))
			llega := make(chan struct{})
			var una sync.Once
			avisa := func() { una.Do(func() { close(llega) }) }
			espera := func() {
				select {
				case <-llega:
				case <-time.After(5 * time.Second):
					t.Error("el otro no llega hasta que contesta este")
				}
			}
			a.mu.Lock()
			a.push.mu.Lock()
			a.alLlegar, a.push.antes = espera, avisa
			if parado == "push" {
				a.alLlegar, a.push.antes = avisa, espera
			}
			a.push.mu.Unlock()
			a.mu.Unlock()
			a.avisa("Dentista")
			if len(a.tomaTelegram()) != 1 || len(a.push.toma()) != 1 {
				t.Fatal("no llegan los dos")
			}
		})
	}
}

// Con Telegram sin contestar, solo se espera por el primero de la cola.
func TestTelegramMudo(t *testing.T) {
	a := avisosDeLuis(t)
	n := 0
	a.g.alerts.http = &http.Client{Transport: viaje(func(*http.Request) (*http.Response, error) { n++; return nil, errors.New("sin red") })}
	a.avisa("uno", "dos", "tres")
	if n != 1 {
		t.Fatalf("%d intentos", n)
	}
	a.g.alerts.http = http.DefaultClient
	a.avisa()
	if got := a.tomaTelegram(); !slices.Equal(got, []string{"uno", "dos", "tres"}) {
		t.Fatalf("al volver: %q", got)
	}
}

type viaje func(*http.Request) (*http.Response, error)

func (f viaje) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// La pasarela muere en cada punto: lo recogido acaba una vez en la bandeja, y en el disco no
// hay nada en claro.
func TestReinicioAMitad(t *testing.T) {
	for _, corta := range []string{"bandeja.json", "avisos-estado.json 2", "push.json 2"} {
		t.Run(corta, func(t *testing.T) {
			a := avisosDeLuis(t)
			a.avisa()
			n := a.luis()
			n.activa(destinoDe("uno"))
			nombre, _, segunda := strings.Cut(corta, " ")
			// Desde ahí no se escribe nada más: es como si hubiera muerto.
			bueno, muerta, veces := guardarFichero, false, 0
			var mu sync.Mutex
			guardarFichero = func(path string, b []byte) error {
				mu.Lock()
				defer mu.Unlock()
				if filepath.Base(path) == nombre {
					if veces++; veces == 2 || !segunda {
						muerta = true
					}
				}
				if muerta {
					return errors.New("apagón")
				}
				return bueno(path, b)
			}
			a.avisa("Dentista privado")
			guardarFichero = bueno
			if !muerta {
				t.Fatal("no ha pasado por ahí")
			}
			a.reinicia()
			a.avisa()
			a.avisa()
			if list := a.deLuis(); len(list) != 1 || list[0].Cuerpo != "Dentista privado" {
				t.Fatalf("bandeja: %+v", list)
			}
			sinClaro(t, a.srv, "Dentista", "fcm.googleapis.com")
		})
	}
}

func sinClaro(t *testing.T, srv string, textos ...string) {
	t.Helper()
	filepath.WalkDir(srv, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		for _, s := range textos {
			if strings.Contains(string(b), s) {
				t.Errorf("%s lleva %q en claro", p, s)
			}
		}
		return nil
	})
}

// El disco lleno: se ve igual, uno borrado no vuelve, y al haber sitio se guarda.
func TestBandejaConElDiscoLleno(t *testing.T) {
	a := avisosDeLuis(t)
	bueno := guardarFichero
	guardarFichero = func(path string, b []byte) error {
		if filepath.Base(path) == "bandeja.json" {
			return errors.New("lleno")
		}
		return bueno(path, b)
	}
	defer func() { guardarFichero = bueno }()
	a.avisa("uno", "dos")
	if len(a.tomaTelegram()) != 2 || len(a.deLuis()) != 2 {
		t.Fatal("la bandeja impide lo demás")
	}
	d, _ := a.g.duenoAvisos("luis")
	a.g.alerts.bandeja.borra(d, func(x avisoGuardado) bool { return x.Cuerpo == "uno" })
	a.avisa()
	if list := a.deLuis(); len(list) != 1 || list[0].Cuerpo != "dos" {
		t.Fatalf("vuelve el borrado: %+v", list)
	}
	guardarFichero = bueno
	a.avisa()
	a.reinicia()
	if list := a.deLuis(); len(list) != 1 || len(a.tomaTelegram()) != 0 {
		t.Fatalf("tras el reinicio: %+v", list)
	}
}

// Con el disco lleno del todo, lo que dura se avisa una vez, y no en cada ronda: por
// Telegram, por el push y en la bandeja, que se llenaría y echaría a los demás.
func TestDiscoLlenoAvisaUnaVez(t *testing.T) {
	a := avisosDeLuis(t)
	n := a.luis()
	n.activa(destinoDe("uno"))
	a.avisa("el de antes")
	a.tomaTelegram()
	a.push.toma()
	a.g.alerts.phone = func(context.Context) phoneStatus { return phoneStatus{DiskFreeGB: 0.1, DiskUsedPct: 99} }
	bueno := guardarFichero
	guardarFichero = func(string, []byte) error { return errors.New("lleno") }
	defer func() { guardarFichero = bueno }()
	for range 5 {
		a.avisa()
	}
	if tg, push, list := a.tomaTelegram(), a.push.toma(), a.deLuis(); len(tg) != 1 || len(push) != 1 || len(list) != 2 {
		t.Fatalf("Telegram %d, push %d, bandeja %d", len(tg), len(push), len(list))
	}
	guardarFichero = bueno
	a.avisa()
	a.reinicia()
	a.g.alerts.phone = func(context.Context) phoneStatus { return phoneStatus{DiskFreeGB: 0.1, DiskUsedPct: 99} }
	a.avisa()
	if len(a.tomaTelegram()) != 0 || len(a.deLuis()) != 2 {
		t.Fatal("al haber sitio no se guarda, y se repite")
	}
}

// Un fichero que no se entiende se aparta y se empieza; los avisos siguen saliendo.
func TestBandejaRota(t *testing.T) {
	a := avisosDeLuis(t)
	a.avisa("uno")
	os.WriteFile(a.fichero("bandeja.json"), []byte(`{"sealed":"AAAA"}`), 0o600)
	os.WriteFile(a.fichero("push.json"), []byte(`basura`), 0o600)
	a.reinicia()
	a.avisa("dos")
	if list := a.deLuis(); len(list) != 1 || list[0].Cuerpo != "dos" || len(a.tomaTelegram()) != 2 {
		t.Fatalf("%+v", list)
	}
	for _, f := range []string{"bandeja.json", "push.json"} {
		if m, _ := filepath.Glob(a.fichero(f + ".roto-*")); len(m) != 1 {
			t.Errorf("%s: %v", f, m)
		}
	}
}

func TestBandejaAcotada(t *testing.T) {
	a := avisosDeLuis(t)
	d, _ := a.g.duenoAvisos("luis")
	b, now := a.g.alerts.bandeja, a.reloj.now()
	var list []porGuardar
	for i := range maxBandeja + 5 {
		list = append(list, porGuardar{d, avisoGuardado{ID: fmt.Sprint(i), Hora: now.Add(time.Duration(i) * time.Second)}})
	}
	b.mete(list)
	b.mete(list[:3])
	if got := a.deLuis(); len(got) != maxBandeja || got[0].ID != fmt.Sprint(maxBandeja+4) {
		t.Fatalf("%d", len(got))
	}
	luego := now.Add(diasBandeja + 10*time.Second)
	for m := -ratoFirme; m <= 0; m += ratoFirme / 6 {
		a.g.repaso(luego.Add(m))
	}
	if got := a.deLuis(); len(got) != maxBandeja-5 {
		t.Fatalf("pasado el plazo quedan %d", len(got))
	}
	// La cuenta borrada se lleva lo suyo.
	if err := a.g.bajaCuenta("luis"); err != nil {
		t.Fatal(err)
	}
	a.g.repaso(now)
	if len(b.cajones) != 0 {
		t.Fatal("queda la bandeja de una cuenta borrada")
	}
}

// Con el reloj adelantado un rato no se borra por la fecha: no volvería.
func TestRelojAdelantado(t *testing.T) {
	a := avisosDeLuis(t)
	a.luis().activa(destinoDe("uno"))
	a.avisa("uno")
	now := a.reloj.now()
	for i := range 10 {
		a.g.repaso(now.Add(time.Duration(i) * time.Minute))
	}
	for i := range 60 { // una hora con otra fecha
		a.g.repaso(now.Add(400*24*time.Hour + time.Duration(i)*time.Minute))
	}
	a.g.repaso(now.Add(time.Hour))
	if len(a.deLuis()) != 1 || len(a.subs("luis")) != 1 {
		t.Fatalf("avisos %d, suscripciones %d", len(a.deLuis()), len(a.subs("luis")))
	}
}

// ---- Las páginas ----

func TestPaginaDeAvisos(t *testing.T) {
	a := avisosDeLuis(t)
	a.config(func(c *alertsConfig) { c.QuietFrom, c.QuietTo = "00:00", "23:59" })
	a.avisa("uno <b>x</b>", "dos", "tres")
	n, ana := a.luis(), a.persona()
	a.entra(ana, "ana", "clave-de-ana-2c", a.secret)
	list := a.deLuis()
	r := n.get("/avisos/")
	if r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "uno &lt;b&gt;x&lt;/b&gt;") || strings.Contains(r.texto, "<b>x</b>") || !strings.Contains(r.texto, "Hoy") {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	if a.deLuis()[0].Leido {
		t.Fatal("abrir la página los marca leídos")
	}
	if !strings.Contains(n.get("/").texto, `href="/avisos/"`) || strings.Contains(ana.get("/").texto, `href="/avisos/"`) {
		t.Error("el inicio no lo enseña a quien los recibe, o lo enseña a quien no")
	}
	n.quiere(n.get("/avisos"), http.StatusMovedPermanently, "/avisos/")

	uno := n.get("/avisos/api/aviso/" + list[0].ID)
	var av map[string]any
	json.Unmarshal([]byte(uno.texto), &av)
	if uno.StatusCode != http.StatusOK || av["cuerpo"] != "tres" || av["titulo"] != "Agenda" || av["silencioso"] != true || av["enlace"] != "/agenda/" || uno.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %s", uno.StatusCode, uno.texto)
	}
	// De otra cuenta, como si no estuviera: ni se lee, ni se marca, ni se borra.
	if r := ana.get("/avisos/api/aviso/" + list[0].ID); r.StatusCode != http.StatusNotFound || strings.Contains(r.texto, "tres") {
		t.Fatalf("Ana lee el de Luis: %d", r.StatusCode)
	}
	tAna := ana.token()
	if r := ana.post("/avisos/leidos", url.Values{"csrf": {tAna}, "id": {list[0].ID}}); r.StatusCode != http.StatusNotFound {
		t.Fatalf("Ana marca el de Luis: %d", r.StatusCode)
	}
	ana.post("/avisos/borrar", url.Values{"csrf": {tAna}, "id": {list[0].ID}})
	if got := a.deLuis(); len(got) != 3 || got[0].Leido {
		t.Fatalf("Ana toca lo de Luis: %+v", got)
	}

	// Sin el token del formulario no se hace nada.
	for _, ruta := range []string{"leidos", "borrar", "push/quitar", "push/prueba"} {
		if r := n.post("/avisos/"+ruta, url.Values{"id": {list[0].ID}}); r.StatusCode != http.StatusForbidden {
			t.Errorf("%s sin token: %d", ruta, r.StatusCode)
		}
	}
	if r := n.manda("/avisos/api/push", "", "application/json", `{}`); r.StatusCode != http.StatusForbidden {
		t.Errorf("alta sin token: %d", r.StatusCode)
	}
	// Desde otra web, tampoco con él.
	tok := n.token()
	n.cab = map[string]string{"Sec-Fetch-Site": "cross-site"}
	if r := n.post("/avisos/borrar", url.Values{"csrf": {tok}, "id": {list[0].ID}}); r.StatusCode != http.StatusForbidden {
		t.Errorf("desde otra web: %d", r.StatusCode)
	}
	n.cab = nil

	// «Todos» son los que se veían: el que llega después sigue sin leer.
	a.avisa("cuatro")
	n.quiere(n.post("/avisos/leidos", url.Values{"csrf": {tok}, "todos": {"1"}, "hasta": {list[0].ID}}), http.StatusSeeOther, "/avisos/")
	var est struct {
		Sin    int    `json:"sin_leer"`
		Ultimo string `json:"ultimo"`
		Clave  string `json:"clave"`
	}
	json.Unmarshal([]byte(n.get("/avisos/api/estado").texto), &est)
	if est.Sin != 1 || est.Ultimo != a.deLuis()[0].ID || len(est.Clave) != 87 {
		t.Fatalf("estado: %+v", est)
	}
	n.quiere(n.post("/avisos/borrar", url.Values{"csrf": {tok}, "leidos": {"1"}}), http.StatusSeeOther, "/avisos/")
	if got := a.deLuis(); len(got) != 1 || got[0].Cuerpo != "cuatro" {
		t.Fatalf("quedan %+v", got)
	}
	// A un fetch, sin página.
	if r := n.manda("/avisos/leidos", tok, "application/x-www-form-urlencoded", "id="+url.QueryEscape(est.Ultimo)); r.StatusCode != http.StatusNoContent || !a.deLuis()[0].Leido {
		t.Fatalf("fetch: %d", r.StatusCode)
	}

	sw := n.get("/avisos/sw.js")
	if sw.StatusCode != http.StatusOK || !strings.HasPrefix(sw.Header.Get("Content-Type"), "text/javascript") || sw.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("sw.js: %d %v", sw.StatusCode, sw.Header)
	}
}

// Si el último que se veía ya no está, «Todos» marca los de hasta entonces y no los nuevos.
// Y lo que ya no está se cuenta con el camino de vuelta a la bandeja.
func TestLeerLoQueYaNoEsta(t *testing.T) {
	a := avisosDeLuis(t)
	a.avisa("uno")
	a.avisa("dos")
	n := a.luis()
	m := regexp.MustCompile(`name="hasta" value="([^"]+)"><input type="hidden" name="hora" value="([^"]+)"`).FindStringSubmatch(n.get("/avisos/").texto)
	if m == nil {
		t.Fatal("sin formulario")
	}
	hasta, hora := m[1], strings.ReplaceAll(m[2], "&#43;", "+")
	a.avisa("tres")
	d, _ := a.g.duenoAvisos("luis")
	a.g.alerts.bandeja.borra(d, func(x avisoGuardado) bool { return x.ID == hasta })
	tok := n.token()
	n.quiere(n.post("/avisos/leidos", url.Values{"csrf": {tok}, "todos": {"1"}, "hasta": {hasta}, "hora": {hora}}), http.StatusSeeOther, "/avisos/")
	if l := a.deLuis(); len(l) != 2 || l[0].Leido || !l[1].Leido {
		t.Fatalf("%+v", l)
	}
	n.cab = map[string]string{"Sec-Fetch-Mode": "navigate", "Accept": "text/html"}
	if r := n.post("/avisos/leidos", url.Values{"csrf": {tok}, "id": {hasta}}); r.StatusCode != http.StatusNotFound || !strings.Contains(r.texto, `href="/avisos/"`) {
		t.Fatalf("uno que no está: %d %s", r.StatusCode, r.texto)
	}
	delete(n.galleta, appCookie)
	if r := n.post("/avisos/leidos", url.Values{"csrf": {tok}, "id": {hasta}}); r.StatusCode != http.StatusUnauthorized || !strings.Contains(r.texto, `/_login?next=%2Favisos%2F`) {
		t.Fatalf("sin sesión: %d %s", r.StatusCode, r.texto)
	}
}

func TestRecorta(t *testing.T) {
	for _, x := range []string{"", "corto", strings.Repeat("a", letrasCorto+20), "1\n2\n3\n4\n5\n6"} {
		if c, e := recorta(x); c != x || e != "" {
			t.Errorf("%.20q: %q, %q", x, c, e)
		}
	}
	largo := strings.Repeat("ñandú ", 200)
	if c, e := recorta(largo); e != largo || !strings.HasSuffix(c, "ñandú…") || utf8.RuneCountInString(c) > letrasCorto+1 {
		t.Errorf("%q", c)
	}
	largas := strings.Repeat(strings.Repeat("a b ", 15)+"fin\n", 8)
	if c, _ := recorta(largas); !strings.HasSuffix(c, "fin…") {
		t.Errorf("a media línea: %q", c)
	}
	lineas := strings.Repeat("una línea del resumen\n", 20)
	if c, e := recorta(lineas); e != lineas || strings.Count(c, "\n") != lineasCorto-1 {
		t.Errorf("%q", c)
	}
}

// Quien no va a recibir avisos lo lee, en vez de activarlos para nada.
func TestAvisosParados(t *testing.T) {
	a := avisosDeLuis(t)
	n, ana := a.luis(), a.persona()
	a.entra(ana, "ana", "clave-de-ana-2c", a.secret)
	if strings.Contains(n.get("/avisos/").texto, "data-parado") {
		t.Error("a Luis sí le llegan")
	}
	if s := ana.get("/avisos/").texto; !strings.Contains(s, "data-parado hidden") || !strings.Contains(s, "no recibe avisos") {
		t.Error("a Ana no se le dice")
	}
	a.config(func(c *alertsConfig) { c.Enabled = false })
	if s := n.get("/avisos/").texto; !strings.Contains(s, "data-parado") || !strings.Contains(s, "apagados en Administración") {
		t.Error("apagados, no lo dice")
	}
}

// Lo que el service worker pide solo no alarga la sesión de un navegador que nadie abre.
func TestElServiceWorkerNoCuentaComoUso(t *testing.T) {
	a := avisosDeLuis(t)
	a.avisa("uno")
	n, id := a.luis(), a.deLuis()[0].ID
	visto := func() time.Time { return a.g.appSessions.list(a.reloj.now())[0].LastSeen }
	antes := visto()
	for range 29 {
		a.reloj.pasa(24 * time.Hour)
		n.quiere(n.get("/avisos/api/aviso/"+id), http.StatusOK, "")
		n.quiere(n.get("/avisos/sw.js"), http.StatusOK, "")
	}
	if !visto().Equal(antes) {
		t.Fatal("cuenta como uso")
	}
	a.reloj.pasa(48 * time.Hour)
	if r := n.get("/avisos/api/aviso/" + id); r.StatusCode == http.StatusOK {
		t.Fatal("la sesión no caduca")
	}
}

// Estas páginas son de la persona: ni sin entrar, ni con un token, ni con la sesión del panel.
func TestAvisosSoloConCuenta(t *testing.T) {
	a := avisosDeLuis(t)
	a.avisa("uno")
	tok, err := a.g.tokens.create("prog", "luis", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	nadie, prog := a.persona(), a.persona()
	prog.cab = map[string]string{"Authorization": "Bearer " + tok}
	id := a.deLuis()[0].ID
	for _, ruta := range []string{"/avisos/", "/avisos/sw.js", "/avisos/api/aviso/" + id, "/avisos/api/estado"} {
		if r := nadie.get(ruta); r.StatusCode != http.StatusSeeOther || !strings.HasPrefix(r.va(), "/_login") {
			t.Errorf("%s sin entrar: %d %s", ruta, r.StatusCode, r.va())
		}
		if r := prog.get(ruta); r.StatusCode != http.StatusForbidden {
			t.Errorf("%s con un token: %d", ruta, r.StatusCode)
		}
	}
	nadie.cab = map[string]string{"Accept": "*/*", "Sec-Fetch-Mode": "cors"}
	if r := nadie.get("/avisos/api/aviso/" + id); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("el service worker sin sesión: %d", r.StatusCode)
	}
	if r := prog.post("/avisos/borrar", url.Values{"id": {id}}); r.StatusCode != http.StatusForbidden || len(a.deLuis()) != 1 {
		t.Errorf("un token borra: %d", r.StatusCode)
	}
	if !reserved["avisos"] {
		t.Error("una app se podría llamar avisos")
	}
}

func TestTituloDia(t *testing.T) {
	now := time.Date(2026, 12, 28, 23, 30, 0, 0, time.UTC) // ya es 29 en Madrid
	for quiero, d := range map[string]time.Time{"Hoy": now, "Ayer": now.Add(-time.Hour), "dom 27 dic": now.Add(-26 * time.Hour), "sáb 28 nov": now.AddDate(0, -1, -1)} {
		if got := tituloDia(d, now); got != quiero {
			t.Errorf("%v: %q, quiero %q", d, got, quiero)
		}
	}
}

// ---- Las suscripciones ----

func TestAltaDePush(t *testing.T) {
	a := avisosDeLuis(t)
	n := a.luis()
	tok := n.token()
	bien, _ := json.Marshal(destinoDe("uno"))
	for _, x := range []struct {
		tipo, cuerpo string
		status       int
	}{
		{"text/plain", string(bien), http.StatusUnsupportedMediaType},
		{"application/json", "{", http.StatusBadRequest},
		{"application/json", strings.Replace(string(bien), "fcm.googleapis.com", "127.0.0.1", 1), http.StatusBadRequest},
		{"application/json", `{"endpoint":"` + strings.Repeat("a", 5<<10) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		if r := n.manda("/avisos/api/push", tok, x.tipo, x.cuerpo); r.StatusCode != x.status {
			t.Errorf("%.60s: %d, quiero %d", x.cuerpo, r.StatusCode, x.status)
		}
	}
	d := destinoDe("uno")
	id := n.activa(d)
	if otra := n.activa(d); otra != id {
		t.Error("volver a unirse es otra suscripción")
	}
	s := a.subs("luis")
	if len(s) != 1 || s[0].Aparato != "Chrome en Android" {
		t.Fatalf("%+v", s)
	}
	// El mismo navegador con otra dirección: la de antes sobra.
	n.activa(destinoDe("dos"))
	if s := a.subs("luis"); len(s) != 1 || !strings.HasSuffix(s[0].Destino.Endpoint, "dos") {
		t.Fatalf("%+v", s)
	}
	// Y el mismo navegador con otra persona: es de quien ha entrado ahora.
	ana := a.persona()
	a.entra(ana, "ana", "clave-de-ana-2c", a.secret)
	ana.activa(d)
	luis := a.luis()
	luis.activa(d)
	if len(a.subs("ana")) != 0 || len(a.subs("luis")) != 2 {
		t.Fatalf("Ana %d, Luis %d", len(a.subs("ana")), len(a.subs("luis")))
	}
	// Como mucho diez: se va la que lleva más sin usarse.
	for i := range maxPush {
		a.reloj.pasa(time.Minute)
		otro := a.persona()
		otro.galleta[appCookie], _, _ = a.g.appSessions.abre(session{User: "luis", Cred: a.credDe("luis"), AMR: amrPwd}, a.reloj.now())
		otro.activa(destinoDe(fmt.Sprint("n", i)))
	}
	if s := a.subs("luis"); len(s) != maxPush || !strings.HasSuffix(s[maxPush-1].Destino.Endpoint, "n0") {
		t.Fatalf("%d", len(s))
	}
	// La auditoría lo cuenta, sin la dirección.
	b := a.lee("audit.jsonl")
	if !strings.Contains(b, "push_alta") || !strings.Contains(b, "push_baja") || strings.Contains(b, "fcm.") {
		t.Fatalf("auditoría: %s", b)
	}
	sinClaro(t, a.srv, "fcm.googleapis.com")
}

// Quita la suscripción lo que quita la confianza en ese navegador, venga de donde venga.
func TestLoQueQuitaUnaSuscripcion(t *testing.T) {
	clave := func(n *persona) contesta {
		return n.envia("/_cuenta/clave", "/_cuenta", url.Values{"action": {"password"}, "current": {"clave-de-luis-2c"}, "new": {"nueva-clave-larga"}, "repeat": {"nueva-clave-larga"}})
	}
	for nombre, x := range map[string]struct {
		hace   func(a *conAvisos, n *persona)
		quedan int
	}{
		"salir":             {func(a *conAvisos, n *persona) { n.post("/_logout", url.Values{}) }, 0},
		"cerrarla de lejos": {func(a *conAvisos, n *persona) { a.g.appSessions.revokeUser("luis", a.reloj.now()) }, 0},
		"cerrar las demás": {func(a *conAvisos, n *persona) {
			otro := a.luis()
			otro.envia("/_cuenta", "/_cuenta", url.Values{"action": {"logout-others"}})
		}, 0},
		"cambiar la contraseña": {func(a *conAvisos, n *persona) {
			if r := clave(n); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "se vuelven a activar en Avisos") {
				a.t.Errorf("no lo dice: %d", r.StatusCode)
			}
		}, 0},
		// Ya, y no en el repaso: sin ninguna otra sesión que cerrar.
		"cambiar la contraseña con una sola sesión": {func(a *conAvisos, n *persona) {
			id := a.subs("luis")[0].Sesion
			a.g.appSessions.repasa(a.reloj.now(), func(s *session) bool { return s.User == "luis" && s.ID != id })
			if r := clave(n); r.StatusCode != http.StatusOK {
				a.t.Errorf("%d", r.StatusCode)
			}
		}, 0},
		"contraseña nueva": {func(a *conAvisos, n *persona) { a.g.claveNueva("luis") }, 0},
		"desactivar": {func(a *conAvisos, n *persona) {
			a.g.cambiaCuenta("luis", func(u *appUser) error { u.Disabled = true; return nil })
		}, 0},
		"borrar": {func(a *conAvisos, n *persona) { a.g.bajaCuenta("luis") }, 0},
		"desde la consola": {func(a *conAvisos, n *persona) {
			// Otro proceso, y con la sesión ya caducada: en el repaso.
			a.reloj.pasa(appSessionIdle + time.Hour)
			n.get("/avisos/")
			a.g.users.ponHash("luis", hashPassword("otra-clave-larga"))
			a.g.repaso(a.reloj.now())
		}, 0},

		"cambiar de cookie": {func(a *conAvisos, n *persona) {
			nueva, _, ok := a.g.appSessions.cambia(n.galleta[appCookie], a.reloj.now(), func(*session) {})
			if !ok {
				a.t.Fatal("no cambia")
			}
			n.galleta[appCookie] = nueva
			a.reloj.pasa(graciaCookie + time.Minute)
			a.g.repaso(a.reloj.now())
		}, 1},
		"cerrar las demás desde aquí, recién cambiada la cookie": {func(a *conAvisos, n *persona) {
			now := a.reloj.now()
			n.galleta[appCookie], _, _ = a.g.appSessions.cambia(n.galleta[appCookie], now, func(*session) {})
			a.g.appSessions.revokeOthers("luis", a.subs("luis")[0].Sesion, now)
		}, 1},
		"volver a entrar": {func(a *conAvisos, n *persona) {
			a.entra(n, "luis", "clave-de-luis-2c", nil)
			if r := n.get("/avisos/api/estado"); !strings.Contains(r.texto, `"este":true`) {
				a.t.Errorf("no es la de esta sesión: %s", r.texto)
			}
		}, 1},
		"caducar sola": {func(a *conAvisos, n *persona) {
			a.reloj.pasa(appSessionIdle + time.Hour)
			n.get("/avisos/")
			a.g.repaso(a.reloj.now())
		}, 1},
		"volver a entrar tras caducar": {func(a *conAvisos, n *persona) {
			a.reloj.pasa(appSessionIdle + time.Hour)
			n.get("/avisos/")
			a.entra(n, "luis", "clave-de-luis-2c", nil)
			if r := n.get("/avisos/api/estado"); !strings.Contains(r.texto, `"este":true`) {
				a.t.Errorf("no es la de esta sesión: %s", r.texto)
			}
		}, 1},
		"y salir": {func(a *conAvisos, n *persona) {
			a.reloj.pasa(appSessionIdle + time.Hour)
			n.get("/avisos/")
			a.entra(n, "luis", "clave-de-luis-2c", nil)
			n.post("/_logout", url.Values{})
		}, 0},
		"entrar otra persona tras caducar": {func(a *conAvisos, n *persona) {
			a.reloj.pasa(appSessionIdle + time.Hour)
			a.entra(n, "ana", "clave-de-ana-2c", a.secret)
		}, 0},
		"entrar otro en otro sitio": {func(a *conAvisos, n *persona) { a.luis() }, 1},
	} {
		t.Run(nombre, func(t *testing.T) {
			t.Parallel()
			a := avisosDeLuis(t)
			n := a.luis()
			n.activa(destinoDe("uno"))
			x.hace(a, n)
			if got := len(a.g.alerts.push.subs); got != x.quedan {
				t.Fatalf("quedan %d, quiero %d", got, x.quedan)
			}
			a.reinicia() // y en el disco, lo mismo
			a.g.limpiaPush(time.Time{})
			if got := len(a.g.alerts.push.subs); got != x.quedan {
				t.Fatalf("tras reiniciar quedan %d, quiero %d", got, x.quedan)
			}
		})
	}
}

// Un fallo del servicio se reintenta dos horas; un 429, cuando él dice; un 410 es una baja.
func TestReintentosDelPush(t *testing.T) {
	a := avisosDeLuis(t)
	n := a.luis()
	n.activa(destinoDe("uno"))
	a.push.pon(http.StatusInternalServerError, "")
	a.avisa("uno")
	a.avisa()
	if got := a.push.toma(); len(got) != 2 {
		t.Fatalf("reintentos: %d", len(got))
	}
	a.push.pon(http.StatusTooManyRequests, "600")
	a.avisa()
	a.push.toma()
	a.push.pon(http.StatusCreated, "")
	a.avisa("dos")
	if got := a.push.toma(); len(got) != 0 {
		t.Fatal("no respeta la espera")
	}
	a.reinicia() // la espera y la cola sobreviven
	a.reloj.pasa(10 * time.Minute)
	a.avisa()
	if got := a.push.toma(); len(got) != 2 {
		t.Fatalf("pasada la espera salen %d", len(got))
	}
	if s := a.subs("luis")[0]; s.Fallos != 0 || len(s.Cola) != 0 || s.Bien.IsZero() {
		t.Fatalf("%+v", s)
	}
	// Uno ya leído no se manda tarde, y a las dos horas se deja.
	a.push.pon(http.StatusBadGateway, "")
	a.avisa("tres", "cuatro")
	d, _ := a.g.duenoAvisos("luis")
	a.g.alerts.bandeja.lee(d, a.deLuis()[1].ID) // tres
	a.push.toma()
	a.push.pon(http.StatusCreated, "")
	a.avisa()
	if got := a.push.toma(); len(got) != 1 {
		t.Fatalf("leído: salen %d", len(got))
	}
	a.push.pon(http.StatusBadGateway, "")
	a.avisa("cinco")
	a.push.toma()
	a.reloj.pasa(maxReintento)
	a.avisa()
	if got := a.push.toma(); len(got) != 0 || len(a.subs("luis")[0].Cola) != 0 {
		t.Fatalf("a las dos horas sigue: %d", len(got))
	}
	a.push.pon(http.StatusGone, "")
	a.avisa("seis")
	if len(a.subs("luis")) != 0 || len(a.deLuis()) != 6 {
		t.Fatal("la baja no se quita, o se lleva el aviso")
	}
}

func TestPruebaDePush(t *testing.T) {
	a := avisosDeLuis(t)
	n, ana := a.luis(), a.persona()
	a.entra(ana, "ana", "clave-de-ana-2c", a.secret)
	id := n.activa(destinoDe("uno"))
	a.luis().activa(destinoDe("dos"))
	tok := n.token()
	prueba := func() contesta { return n.post("/avisos/push/prueba", url.Values{"csrf": {tok}, "id": {id}}) }
	for _, ruta := range []string{"prueba", "quitar"} {
		if r := ana.post("/avisos/push/"+ruta, url.Values{"csrf": {ana.token()}, "id": {id}}); r.StatusCode != http.StatusNotFound {
			t.Fatalf("Ana, %s: %d", ruta, r.StatusCode)
		}
	}
	n.quiere(prueba(), http.StatusSeeOther, "/avisos/?ok=prueba")
	if got := a.push.toma(); len(got) != 1 || !strings.HasSuffix(got[0], "uno") || len(a.deLuis()) != 1 {
		t.Fatalf("%v, bandeja %d", got, len(a.deLuis()))
	}
	if r := prueba(); r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("otra seguida: %d", r.StatusCode)
	}
	a.reloj.pasa(entrePrueba)
	a.push.pon(http.StatusBadGateway, "")
	if r := prueba(); r.StatusCode != http.StatusBadGateway {
		t.Fatalf("sin servicio: %d", r.StatusCode)
	}
	a.reloj.pasa(entrePrueba)
	a.push.pon(http.StatusNotFound, "")
	if r := prueba(); r.StatusCode != http.StatusGone || len(a.subs("luis")) != 1 {
		t.Fatalf("de baja: %d", r.StatusCode)
	}
	id = a.subs("luis")[0].ID
	n.quiere(n.post("/avisos/push/quitar", url.Values{"csrf": {tok}, "id": {id}}), http.StatusSeeOther, "/avisos/?ok=quitado")
	if len(a.subs("luis")) != 0 {
		t.Fatal("no se quita")
	}
}

// Rondas, altas, bajas y lecturas a la vez (con -race).
func TestAvisosALaVez(t *testing.T) {
	a := avisosDeLuis(t)
	n := a.luis()
	tok := n.token()
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 15 {
			a.avisa(fmt.Sprint("aviso ", i))
		}
	})
	for i := range 3 {
		wg.Go(func() {
			otro := a.persona()
			for j := range 6 {
				now := a.reloj.now()
				galleta, s, _ := a.g.appSessions.abre(session{User: "luis", Cred: a.credDe("luis"), AMR: amrPwd}, now)
				otro.galleta[appCookie] = galleta
				otro.activa(destinoDe(fmt.Sprint(i, "-", j)))
				a.g.appSessions.revokeSuya("luis", s.ID, now)
			}
		})
		wg.Go(func() {
			lee := &persona{t: t, base: n.base, galleta: map[string]string{appCookie: n.galleta[appCookie]}, ip: n.ip}
			for range 10 {
				lee.get("/avisos/")
				if l := a.deLuis(); len(l) > 0 {
					lee.post("/avisos/leidos", url.Values{"csrf": {tok}, "todos": {"1"}, "hasta": {l[0].ID}})
				}
				a.g.repaso(a.reloj.now())
			}
		})
	}
	wg.Wait()
	if len(a.deLuis()) != 15 || len(a.subs("luis")) != 0 {
		t.Fatalf("avisos %d, suscripciones %d", len(a.deLuis()), len(a.subs("luis")))
	}
}
