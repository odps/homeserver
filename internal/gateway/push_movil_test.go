package gateway

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/statefile"
	"homeserver/platform/webpush"
)

// ---- Los avisos en un móvil con la app ----

func (m *telefono) activa(nombre string) webpush.Destino {
	m.i.t.Helper()
	d := destinoDe(nombre)
	if r := m.hub("push.set", d); r.StatusCode != http.StatusOK || r.texto != "{}" {
		m.i.t.Fatalf("push.set: %d %s", r.StatusCode, r.texto)
	}
	return d
}

// otroMovil es un segundo móvil de esa persona.
func (c *conMovil) otroMovil(n *persona) *telefono {
	c.conAvisos.t.Helper()
	tel := c.telefono()
	tel.une(n)
	if r := tel.entra(); r.StatusCode != http.StatusOK {
		c.conAvisos.t.Fatalf("token: %d %s", r.StatusCode, r.texto)
	}
	return tel
}

func acaban(rutas []string, en ...string) bool {
	if len(rutas) != len(en) {
		return false
	}
	slices.Sort(rutas)
	slices.Sort(en)
	for i := range en {
		if !strings.HasSuffix(rutas[i], "/"+en[i]) {
			return false
		}
	}
	return true
}

func TestAvisosEnElMovil(t *testing.T) {
	c := movilDeLuis(t)
	c.dice(c.tel.hub("push.test", campos{}), http.StatusConflict, "push_off")
	mala := destinoDe("x")
	mala.Endpoint = "https://malo.example/x"
	c.dice(c.tel.hub("push.set", mala), http.StatusBadRequest, "invalid_input")
	c.dice(c.tel.hub("push.set", campos{}), http.StatusBadRequest, "invalid_input")

	d := c.tel.activa("uno")
	antes := c.lee("push.json")
	c.tel.hub("push.set", d) // lo mismo no cambia nada
	if c.lee("push.json") != antes || len(c.subs("luis")) != 1 {
		t.Fatal("repetirlo lo cambia")
	}
	c.tel.activa("dos") // y otra dirección la sustituye
	otro := c.otroMovil(c.luis)
	otro.activa("tres")
	nav := c.luis
	nav.activa(destinoDe("cuatro"))
	s := c.subs("luis")
	if len(s) != 3 || s[2].Movil != c.tel.id || s[2].Sesion != "" || s[1].Movil != otro.id || s[0].Movil != "" {
		t.Fatalf("%+v", s)
	}
	c.avisa("Recordatorio: Dentista")
	if got := c.push.toma(); !acaban(got, "dos", "tres", "cuatro") || len(c.push.tamanos) != 1 {
		t.Fatalf("%v, tamaños %v", got, c.push.tamanos)
	}

	// En la página: sin «Probar», y se puede quitar.
	p := nav.get("/avisos/").texto
	if strings.Count(p, "App en Pixel &lt;9&gt;") < 2 || strings.Count(p, `action="/avisos/push/prueba"`) != 1 || strings.Count(p, `action="/avisos/push/quitar"`) != 3 {
		t.Fatalf("%.3000s", p)
	}
	if r := nav.post("/avisos/push/prueba", url.Values{"csrf": {nav.token()}, "id": {s[1].ID}}); r.StatusCode != http.StatusNotFound {
		t.Errorf("probar un móvil desde la web: %d", r.StatusCode)
	}
	nav.quiere(nav.post("/avisos/push/quitar", url.Values{"csrf": {nav.token()}, "id": {s[1].ID}}), http.StatusSeeOther, "/avisos/?ok=quitado")
	c.dice(otro.hub("push.test", campos{}), http.StatusConflict, "push_off")

	// La prueba, a este y a ninguno más.
	c.push.toma()
	if r := c.tel.hub("push.test", campos{}); r.texto != "{}" || !acaban(c.push.toma(), "dos") {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	if a := c.deLuis()[0]; a.Tipo != "prueba" || !strings.Contains(a.Cuerpo, "este móvil") || a.Enlace != "" {
		t.Errorf("%+v", a)
	}
	c.dice(c.tel.hub("push.test", campos{}), http.StatusTooManyRequests, "rate_limited")
	c.reloj.pasa(entrePrueba)
	c.push.pon(http.StatusBadGateway, "")
	c.dice(c.tel.hub("push.test", campos{}), http.StatusServiceUnavailable, "unavailable")
	c.reloj.pasa(entrePrueba)
	c.push.pon(http.StatusGone, "")
	c.dice(c.tel.hub("push.test", campos{}), http.StatusConflict, "push_off")
	c.push.pon(http.StatusCreated, "")

	c.tel.activa("cinco")
	for range 2 {
		if r := c.tel.hub("push.unset", campos{}); r.texto != "{}" || len(c.subs("luis")) != 1 {
			t.Fatalf("%s %+v", r.texto, c.subs("luis"))
		}
	}
	if b := c.lee("audit.jsonl"); !strings.Contains(b, "App en Pixel") || strings.Contains(b, "fcm.") || strings.Contains(b, c.tel.id) {
		t.Error("la auditoría")
	}
	sinClaro(t, c.srv, "fcm.googleapis.com", c.tel.id)
}

// Solo el token de un móvil: ni una sesión de navegador, ni un token de la cuenta.
func TestPushSoloDesdeLaApp(t *testing.T) {
	c := movilDeLuis(t)
	c.tel.activa("uno")
	for _, op := range []string{"push.key", "push.set", "push.unset", "push.test", "notice.get", "notice.done", "notice.snooze"} {
		if r := c.luis.manda("/api/v1/hub/"+op, c.luis.token(), "application/json", "{}"); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s con una sesión: %d", op, r.StatusCode)
		}
		c.dice(c.api("hub/"+op, "", campos{}), http.StatusUnauthorized, "unauthenticated")
		if r := c.tel.hub(op, campos{"de_mas": 1}); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s con un campo que no existe: %d", op, r.StatusCode)
		}
	}
	if len(c.subs("luis")) != 1 {
		t.Error("se ha quitado")
	}
}

// Sus avisos valen mientras valga el móvil, y ni uno más después.
func TestLoQueQuitaLosAvisosDeUnMovil(t *testing.T) {
	for nombre, p := range map[string]struct {
		pasa  func(*conMovil)
		sigue bool
	}{
		"quitarlo en Mi cuenta": {func(c *conMovil) {
			c.luis.envia("/_cuenta/moviles", "/_cuenta", url.Values{"action": {"device-remove"}, "id": {c.tel.id}})
		}, false},
		"desvincular": {func(c *conMovil) { c.tel.hub("device.unlink", campos{}) }, false},
		"unirlo otra vez": {func(c *conMovil) {
			x := *c.tel
			x.une(c.luis)
		}, false},
		"cuenta desactivada": {func(c *conMovil) {
			c.g.cambiaCuenta("luis", func(u *appUser) error { u.Disabled = true; return nil })
		}, false},
		"cuenta borrada":   {func(c *conMovil) { c.g.bajaCuenta("luis") }, false},
		"sin código":       {func(c *conMovil) { c.g.quitaCodigo("luis") }, false},
		"nueva contraseña": {func(c *conMovil) { c.g.claveNueva("luis") }, false},
		"él quita su código": {func(c *conMovil) {
			c.luis.envia("/_cuenta/codigo", "/_cuenta", url.Values{"action": {"factor-remove"}, "current": {"clave-de-luis-2c"}})
		}, false},
		"él cambia su contraseña": {func(c *conMovil) {
			r := c.luis.envia("/_cuenta/clave", "/_cuenta", url.Values{"action": {"password"}, "current": {"clave-de-luis-2c"}, "new": {"otra-clave-larga"}, "repeat": {"otra-clave-larga"}})
			if !strings.Contains(r.texto, "Tus móviles con la app siguen unidos") || strings.Contains(r.texto, "se vuelven a activar en Avisos") {
				c.conAvisos.t.Errorf("%.900s", r.texto)
			}
		}, true},
		"cerrar las demás": {func(c *conMovil) {
			c.luis.envia("/_cuenta", "/_cuenta", url.Values{"action": {"logout-others"}})
		}, true},
		"salir en el navegador":           {func(c *conMovil) { c.luis.post("/_logout", url.Values{}) }, true},
		"otra persona entra donde estaba": {func(c *conMovil) { c.entra(c.luis, "ana", "clave-de-ana-2c", c.secret) }, true},
		"90 días sin ningún aviso": {func(c *conMovil) {
			for range 200 {
				c.reloj.pasa(12 * time.Hour)
				c.tel.entra()
				c.g.repasoAvisos(c.reloj.now())
			}
			for range 8 {
				c.reloj.pasa(30 * time.Minute)
				c.g.repaso(c.reloj.now())
			}
		}, true},
	} {
		t.Run(nombre, func(t *testing.T) {
			t.Parallel()
			c := movilDeLuis(t)
			c.tel.activa("uno")
			p.pasa(c)
			mira := func() {
				t.Helper()
				if got := len(c.g.alerts.push.subs); (got == 1) != p.sigue {
					t.Fatalf("quedan %d", got)
				}
			}
			mira() // ya, sin esperar al repaso
			c.push.toma()
			c.avisa("uno")
			c.g.repaso(c.reloj.now())
			mira()
			if got := c.push.toma(); (len(got) == 1) != p.sigue {
				t.Fatalf("sale %v", got)
			}
			c.reinicia()
			c.g.repaso(c.reloj.now())
			mira()
		})
	}
}

// Quitado desde la consola, que es otro proceso, no sale nada aunque el repaso no haya pasado.
func TestMovilQuitadoSinRepaso(t *testing.T) {
	c := movilDeLuis(t)
	c.tel.activa("uno")
	c.g.users.ponHash("luis", hashPassword("una-distinta-larga"))
	c.avisa("uno")
	if got := c.push.toma(); len(got) != 0 {
		t.Fatalf("sale %v", got)
	}
	c.g.repaso(c.reloj.now())
	if len(c.g.alerts.push.subs) != 0 {
		t.Fatal("no se quita")
	}
}

// Un fichero que no se lee no quita nada, y al arreglarlo sale lo que esperaba.
func TestPushConLosMovilesIlegibles(t *testing.T) {
	c := movilDeLuis(t)
	c.tel.activa("uno")
	bueno, _ := os.ReadFile(c.fichero("dispositivos.json"))
	os.WriteFile(c.fichero("dispositivos.json"), []byte("{roto"), 0o600)
	c.avisa("uno")
	c.g.repaso(c.reloj.now())
	c.g.alCerrarSesion([]string{""})
	if len(c.subs("luis")) != 1 || len(c.push.toma()) != 0 {
		t.Fatal("se quita, o sale sin saber si el móvil vale")
	}
	os.WriteFile(c.fichero("dispositivos.json"), bueno, 0o600)
	c.avisa()
	if got := c.push.toma(); !acaban(got, "uno") {
		t.Fatalf("%v", got)
	}
}

// Una versión anterior guarda la suscripción sin decir de qué móvil es: al volver aquí se sabe.
func TestPushDeUnMovilTrasOtraVersion(t *testing.T) {
	c := movilDeLuis(t)
	c.tel.activa("uno")
	p := c.g.alerts.push
	p.mu.Lock()
	p.subs[0].Movil = ""
	p.guarda(true)
	p.mu.Unlock()
	c.reinicia()
	c.g.repaso(c.reloj.now())
	if s := c.subs("luis"); len(s) != 1 || s[0].Movil != c.tel.id {
		t.Fatalf("%+v", s)
	}
}

type logSeguro struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logSeguro) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logSeguro) toma() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.b.Reset()
	return l.b.String()
}

var _ io.Writer = (*logSeguro)(nil)

func TestLoQueTardaElMovil(t *testing.T) {
	c := movilDeLuis(t)
	var out logSeguro
	c.g.log = slog.New(slog.NewTextHandler(&out, nil))
	c.tel.activa("uno")
	lista := func() string {
		if r := c.tel.hub("notice.list", campos{}); r.StatusCode != http.StatusOK {
			t.Fatalf("%d", r.StatusCode)
		}
		return out.toma()
	}
	if s := lista(); s != "" {
		t.Fatalf("sin haberle mandado nada: %s", s)
	}
	c.avisa("Recordatorio: Dentista en secreto")
	c.reloj.pasa(3 * time.Second)
	if s := lista(); strings.Count(s, "aviso en el móvil") != 1 || !strings.Contains(s, "tardanza_s=3") || strings.Contains(s, "secreto") || strings.Contains(s, c.deLuis()[0].ID) {
		t.Fatalf("%s", s)
	}
	if s := lista(); s != "" {
		t.Fatalf("dos veces: %s", s)
	}
	// Cuenta desde el primero sin confirmar, y vale también notice.get.
	c.avisa("dos")
	c.avisa("tres")
	c.tel.hub("notice.get", campos{"id": c.deLuis()[0].ID})
	if s := out.toma(); !strings.Contains(s, "tardanza_s=60") {
		t.Fatalf("%s", s)
	}
	c.avisa("cuatro")
	c.reloj.pasa(diaPush)
	c.tel.entra()
	if s := lista(); s != "" {
		t.Fatalf("a las 24 h: %s", s)
	}
}

// Dos móviles activando, apagando y mirando mientras salen avisos (con -race).
func TestDosMovilesALaVez(t *testing.T) {
	c := movilDeLuis(t)
	tels := []*telefono{c.tel, c.otroMovil(c.luis)}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 10 {
			c.avisa("Recordatorio: Tarea")
			c.g.repaso(c.reloj.now())
		}
	})
	for i, tel := range tels {
		wg.Go(func() {
			for j := range 8 {
				tel.hub("push.set", destinoDe(string(rune('a'+i))+string(rune('a'+j))))
				var l avisosApp
				json.Unmarshal([]byte(tel.hub("notice.list", campos{}).texto), &l)
				if len(l.Notices) > 0 {
					tel.hub("notice.snooze", campos{"id": l.Notices[0].ID, "until": c.reloj.now()})
					tel.hub("notice.done", campos{"id": l.Notices[0].ID})
				}
				if j == 3 {
					tel.hub("push.unset", campos{})
				}
			}
		})
	}
	wg.Wait()
	if s := c.subs("luis"); len(s) != 2 || s[0].Movil == s[1].Movil || len(c.deLuis()) != 10 {
		t.Fatalf("%d suscripciones, %d avisos", len(s), len(c.deLuis()))
	}
}

// ---- Leído en otro sitio ----

func TestLeidoEnOtroSitio(t *testing.T) {
	c := movilDeLuis(t)
	otro := c.otroMovil(c.luis)
	c.tel.activa("uno")
	otro.activa("dos")
	c.luis.activa(destinoDe("nav"))
	var id string
	nuevo := func() {
		t.Helper()
		c.tel.entra()
		otro.entra()
		c.avisa("Recordatorio: Tarea")
		id = c.deLuis()[0].ID
		if got := c.push.toma(); !acaban(got, "uno", "dos", "nav") || c.push.urge != "high" {
			t.Fatalf("%v %s", got, c.push.urge)
		}
	}
	// sale mira a quién le llega en la ronda siguiente, y que en la otra ya no.
	sale := func(que string, a ...string) {
		t.Helper()
		c.avisa()
		if got := c.push.toma(); !acaban(got, a...) || len(got) > 0 && c.push.urge != "normal" || len(c.push.tamanos) != 1 {
			t.Fatalf("%s: %v %s, tamaños %v", que, got, c.push.urge, c.push.tamanos)
		}
		c.avisa()
		if got := c.push.toma(); len(got) != 0 {
			t.Fatalf("%s, otra vez: %v", que, got)
		}
	}
	web := func(ruta string, v url.Values) {
		v.Set("csrf", c.luis.token())
		c.luis.post(ruta, v)
	}

	nuevo()
	sale("sin leer")
	web("/avisos/leidos", url.Values{"id": {id}})
	sale("leído en la web", "uno", "dos")
	nuevo()
	c.tel.hub("notice.read", campos{"id": id})
	sale("leído en un móvil", "dos")
	nuevo()
	c.tel.hub("notice.read", campos{"up_to": id, "at": c.reloj.now()})
	sale("todos, en un móvil", "dos")
	nuevo()
	otro.hub("notice.done", campos{"id": id})
	sale("hecho", "uno")
	nuevo()
	c.tel.pospon(id, c.reloj.now().Add(72*time.Hour))
	sale("pospuesto", "dos")
	nuevo()
	uno := id
	nuevo()
	c.tel.hub("notice.delete", campos{"id": uno})
	c.tel.hub("notice.delete", campos{"id": id})
	sale("dos borrados, uno solo", "dos")
	nuevo()
	uno = id
	nuevo()
	web("/avisos/leidos", url.Values{"id": {id}})
	c.tel.hub("notice.read", campos{"id": uno}) // este no: lo que no sabe es el otro
	sale("el móvil ha leído otro", "uno", "dos")

	// Con uno nuevo en esa ronda basta: al mirar ve los dos.
	nuevo()
	web("/avisos/leidos", url.Values{"id": {id}})
	nuevo()
	sale("con uno nuevo")
	// Si falla no se repite, y no estorba al siguiente.
	web("/avisos/leidos", url.Values{"id": {id}})
	c.push.pon(http.StatusBadGateway, "")
	c.avisa()
	c.push.toma()
	c.push.pon(http.StatusCreated, "")
	sale("ha fallado")
	// A las 24 h la notificación ya la ha quitado el repaso del móvil.
	nuevo()
	c.reloj.pasa(diaPush)
	d, _ := c.g.duenoAvisos("luis")
	if hay, _ := c.g.alerts.bandeja.lee(d, id); !hay {
		t.Fatal("no se ha leído")
	}
	sale("al día siguiente")
	// Si el servicio dice que ese móvil ya no está, se quita.
	nuevo()
	c.tel.hub("notice.read", campos{"id": id})
	c.push.pon(http.StatusGone, "")
	c.avisa()
	if s := c.subs("luis"); len(s) != 2 || s[1].Movil != c.tel.id {
		t.Fatalf("%+v", s)
	}
}

// abrePush descifra lo que le ha llegado al servicio, como hará el móvil.
func abrePush(t *testing.T, k *ecdh.PrivateKey, auth, sobre []byte) string {
	t.Helper()
	pub := sobre[21 : 21+int(sobre[20])]
	otra, err := ecdh.P256().NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	comun, _ := k.ECDH(otra)
	ikm, _ := hkdf.Key(sha256.New, comun, auth, "WebPush: info\x00"+string(k.PublicKey().Bytes())+string(pub), 32)
	clave, _ := hkdf.Key(sha256.New, ikm, sobre[:16], "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, sobre[:16], "Content-Encoding: nonce\x00", 12)
	bloque, _ := aes.NewCipher(clave)
	gcm, _ := cipher.NewGCM(bloque)
	claro, err := gcm.Open(nil, nonce, sobre[21+len(pub):], nil)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimRight(string(claro), "\x00\x02")
}

// El de «leído en otro sitio» no dice cuál: si la app no puede mirar, no tiene que contar nada.
func TestLeidoEnOtroSitioVaSinId(t *testing.T) {
	c := movilDeLuis(t)
	k, _ := ecdh.P256().GenerateKey(rand.Reader)
	d := destinoDe("uno")
	d.P256dh = base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes())
	auth, _ := base64.RawURLEncoding.DecodeString(d.Auth)
	if r := c.tel.hub("push.set", d); r.texto != "{}" {
		t.Fatal(r.texto)
	}
	c.avisa("Recordatorio: Tarea")
	id := c.deLuis()[0].ID
	if got := abrePush(t, k, auth, c.push.cuerpo); got != `{"v":1,"id":"`+id+`"}` {
		t.Fatal(got)
	}
	c.luis.post("/avisos/leidos", url.Values{"csrf": {c.luis.token()}, "id": {id}})
	c.avisa()
	if got := abrePush(t, k, auth, c.push.cuerpo); got != `{"v":1,"id":""}` || len(c.push.tamanos) != 1 {
		t.Fatalf("%s, tamaños %v", got, c.push.tamanos)
	}
}

// ---- Quitado en la web ----

func TestQuitarEnLaWebVale(t *testing.T) {
	c := movilDeLuis(t)
	renueva := func(nombre string) contesta {
		d := destinoDe(nombre)
		return c.tel.hub("push.set", campos{"endpoint": d.Endpoint, "p256dh": d.P256dh, "auth": d.Auth, "renew": true})
	}
	quita := func() contesta {
		return c.luis.post("/avisos/push/quitar", url.Values{"csrf": {c.luis.token()}, "id": {c.subs("luis")[0].ID}})
	}
	c.tel.activa("uno")
	if r := renueva("dos"); r.texto != "{}" || len(c.subs("luis")) != 1 {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	// Se ha caído sola: la app la vuelve a poner.
	c.push.pon(http.StatusGone, "")
	c.avisa("uno")
	c.push.pon(http.StatusCreated, "")
	if len(c.subs("luis")) != 0 || renueva("tres").StatusCode != http.StatusOK || len(c.subs("luis")) != 1 {
		t.Fatal("no la renueva")
	}
	// Sin poder apuntarlo no se quita: la app la volvería a poner.
	guardaCon(t, func(string, []byte) error { return errors.New("sin espacio") })
	if r := quita(); r.StatusCode != http.StatusServiceUnavailable || len(c.subs("luis")) != 1 {
		t.Fatalf("%d", r.StatusCode)
	}
	guardarFichero = statefile.Write

	c.luis.quiere(quita(), http.StatusSeeOther, "/avisos/?ok=quitado")
	c.dice(renueva("tres"), http.StatusConflict, "push_off")
	c.reinicia()
	c.tel.entra()
	c.dice(renueva("cuatro"), http.StatusConflict, "push_off")
	if len(c.subs("luis")) != 0 {
		t.Fatal("ha vuelto")
	}
	c.tel.activa("cuatro") // ha pulsado «Activar», y lo de antes se olvida
	c.tel.hub("push.unset", campos{})
	if r := renueva("cuatro"); r.texto != "{}" || len(c.subs("luis")) != 1 {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
}
