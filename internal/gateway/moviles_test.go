package gateway

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/identidad"
	"homeserver/platform/llave"
	"homeserver/platform/statefile"
)

// ---- Un móvil con la app ----

type telefono struct {
	i       *instalacion
	k       *ecdsa.PrivateKey
	id, tok string
}

func (i *instalacion) telefono() *telefono {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		i.t.Fatal(err)
	}
	return &telefono{i: i, k: k}
}

func (m *telefono) publica() string {
	der, _ := x509.MarshalPKIXPublicKey(&m.k.PublicKey)
	return enB64.EncodeToString(der)
}

func (m *telefono) firma(texto string) string {
	sum := sha256.Sum256([]byte(texto))
	b, err := ecdsa.SignASN1(rand.Reader, m.k, sum[:])
	if err != nil {
		m.i.t.Fatal(err)
	}
	return enB64.EncodeToString(b)
}

// api pide una operación como la app: sin cookies ni cabeceras de navegador.
func (i *instalacion) api(ruta, tok string, in any) contesta {
	i.t.Helper()
	b, ok := in.(string)
	if !ok {
		j, _ := json.Marshal(in)
		b = string(j)
	}
	req, _ := http.NewRequest("POST", i.gw.URL+"/api/v1/"+ruta, strings.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "192.0.2.77")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		i.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return contesta{resp, string(out)}
}

func (r contesta) code() string {
	var e struct{ Error errorAPI }
	json.Unmarshal([]byte(r.texto), &e)
	return e.Error.Code
}

type campos = map[string]any

const verificador = "un-verificador-de-prueba-de-cuarenta-y-tres-letras"

func retoDe(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func paginaUnir() string {
	return rutaVincular + "?" + url.Values{"code_challenge": {retoDe(verificador)}, "state": {"s1"}, "model": {"Pixel <9>"}}.Encode()
}

// pideCodigo es la persona diciendo que sí en la página, y el código con el que vuelve.
func (i *instalacion) pideCodigo(n *persona) string {
	i.t.Helper()
	r := n.envia(paginaUnir(), rutaVincular, url.Values{"code_challenge": {retoDe(verificador)}, "state": {"s1"}, "model": {"Pixel <9>"}})
	u, err := url.Parse(r.va())
	if err != nil || r.StatusCode != http.StatusSeeOther || u.Scheme != esquemaApp || u.Host != "vinculado" || u.Query().Get("state") != "s1" || u.Query().Get("code") == "" {
		i.t.Fatalf("unir: %d %q %.500s", r.StatusCode, r.va(), r.texto)
	}
	return u.Query().Get("code")
}

func (m *telefono) alta(code string) campos {
	return campos{"code": code, "verifier": verificador, "public_key": m.publica(), "signature": m.firma("homeserver/alta\n" + code),
		"model": "Pixel <9>", "os": "Android 16", "app_version": "2026.12.28-abc1234"}
}

func (m *telefono) une(n *persona) contesta {
	m.i.t.Helper()
	r := m.i.api("hub/device.link", "", m.alta(m.i.pideCodigo(n)))
	var out movilUnido
	if json.Unmarshal([]byte(r.texto), &out); r.StatusCode != http.StatusOK || out.DeviceID == "" {
		m.i.t.Fatalf("alta: %d %s", r.StatusCode, r.texto)
	}
	m.id = out.DeviceID
	return r
}

func (m *telefono) reto() string {
	m.i.t.Helper()
	var out retoMovil
	if r := m.i.api("hub/device.challenge", "", campos{"device_id": m.id}); json.Unmarshal([]byte(r.texto), &out) != nil || out.Challenge == "" || out.ExpiresIn != 120 {
		m.i.t.Fatalf("reto: %d %s", r.StatusCode, r.texto)
	}
	return out.Challenge
}

func (m *telefono) pide(reto string) contesta {
	return m.i.api("hub/device.token", "", campos{"device_id": m.id, "challenge": reto, "signature": m.firma("homeserver/token\n" + m.id + "\n" + reto), "app_version": "2026.12.28-abc1234"})
}

// entra pide un token y se lo queda si se lo dan.
func (m *telefono) entra() contesta {
	m.i.t.Helper()
	r := m.pide(m.reto())
	var out accesoDado
	if json.Unmarshal([]byte(r.texto), &out); r.StatusCode == http.StatusOK {
		m.tok = out.AccessToken
	}
	return r
}

func (m *telefono) hub(op string, in any) contesta { return m.i.api("hub/"+op, m.tok, in) }

// abre abre una página en ese navegador, como hace la app.
func (m *telefono) abre(n *persona, in campos) contesta {
	m.i.t.Helper()
	r := m.hub("web.open", in)
	var out webAbierta
	json.Unmarshal([]byte(r.texto), &out)
	_, ruta, ok := strings.Cut(out.URL, m.i.gw.Listener.Addr().String())
	if r.StatusCode != http.StatusOK || !ok {
		m.i.t.Fatalf("web.open: %d %s", r.StatusCode, r.texto)
	}
	return n.get(ruta)
}

func (i *instalacion) dice(r contesta, status int, code string) {
	i.t.Helper()
	if r.StatusCode != status || r.code() != code {
		i.t.Fatalf("%d %s, quiero %d %s", r.StatusCode, r.texto, status, code)
	}
}

type conMovil struct {
	*conAvisos
	luis    *persona
	secreto []byte
	tel     *telefono
}

// movilDeLuis es una instalación donde Luis, que recibe los avisos, ha unido un móvil.
func movilDeLuis(t *testing.T) *conMovil {
	t.Helper()
	c := &conMovil{conAvisos: avisosDeLuis(t)}
	c.secreto, _ = c.conCodigo("luis")
	c.luis = c.persona()
	c.entra(c.luis, "luis", "clave-de-luis-2c", c.secreto)
	c.tel = c.telefono()
	c.tel.une(c.luis)
	if r := c.tel.entra(); r.StatusCode != http.StatusOK {
		t.Fatalf("token: %d %s", r.StatusCode, r.texto)
	}
	return c
}

// ---- Unir ----

func TestUnirUnMovil(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	sigue := "next=" + url.QueryEscape(paginaUnir())
	n.quiere(n.get(paginaUnir()), http.StatusSeeOther, "/_login?"+sigue)
	i.entra(n, "luis", "clave-de-luis-2c", nil)
	if r := n.get(paginaUnir()); r.StatusCode != http.StatusConflict || !strings.Contains(r.texto, "/_cuenta/codigo") {
		t.Fatalf("sin código activado: %d", r.StatusCode)
	}
	secreto, _ := i.conCodigo("luis")
	n = i.persona()
	n.quiere(n.post("/_login", url.Values{"username": {"luis"}, "password": {"clave-de-luis-2c"}, "next": {paginaUnir()}}), http.StatusSeeOther, "/_codigo")
	n.quiere(n.post("/_codigo", url.Values{"code": {i.codigo(secreto)}}), http.StatusSeeOther, paginaUnir())
	i.reloj.pasa(codigoReciente + time.Second)
	n.quiere(n.get(paginaUnir()), http.StatusSeeOther, "/_confirmar?"+sigue)
	n.quiere(n.envia("/_confirmar?"+sigue, "/_confirmar", url.Values{"next": {paginaUnir()}, "code": {i.codigo(secreto)}}), http.StatusSeeOther, paginaUnir())

	r := n.get(paginaUnir())
	if r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "Pixel &lt;9&gt;") || !strings.Contains(r.texto, "luis") ||
		!strings.Contains(r.texto, `href="`+esquemaApp+`://vinculado?error=cancelled&amp;state=s1"`) {
		t.Fatalf("%d %.1500s", r.StatusCode, r.texto)
	}
	// La vuelta de un formulario la corta form-action si no nombra el esquema de la app.
	if csp := r.Header.Get("Content-Security-Policy"); !strings.HasSuffix(csp, "form-action 'self' "+esquemaApp+":") || r.Header.Get("Referrer-Policy") != "no-referrer" || r.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("%q", csp)
	}
	if csp := n.get("/_cuenta").Header.Get("Content-Security-Policy"); csp != gatewayCSP {
		t.Errorf("las demás páginas: %q", csp)
	}
	datos := url.Values{"code_challenge": {retoDe(verificador)}, "state": {"s1"}, "model": {"Pixel"}}
	if r := n.post(rutaVincular, datos); r.StatusCode != http.StatusForbidden || strings.Contains(r.texto+r.va(), "code=") {
		t.Fatalf("sin csrf: %d", r.StatusCode)
	}
	for _, mala := range []string{"?state=s1", "?code_challenge=corto&state=s1", "?code_challenge=" + retoDe("x")} {
		if r := n.get(rutaVincular + mala); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d", mala, r.StatusCode)
		}
	}
	datos.Set("vuelve", "1")
	if r := n.envia(paginaUnir(), rutaVincular, datos); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, `href="`+esquemaApp+`://vinculado?code=`) || !strings.Contains(r.texto, "Volver a la app") {
		t.Fatalf("el botón de volver: %d %.900s", r.StatusCode, r.texto)
	}

	tel := i.telefono()
	code := i.pideCodigo(n)
	otro := i.telefono()
	mala := tel.alta(code)
	mala["public_key"] = otro.publica()
	i.dice(i.api("hub/device.link", "", mala), http.StatusBadRequest, "invalid_input")
	// Una firma mala no gasta el código; con la buena, vale una vez.
	if r := i.api("hub/device.link", "", tel.alta(code)); r.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	i.dice(i.api("hub/device.link", "", tel.alta(code)), http.StatusBadRequest, "invalid_input")
	sinVerificador := tel.alta(i.pideCodigo(n))
	sinVerificador["verifier"] = "otro"
	i.dice(i.api("hub/device.link", "", sinVerificador), http.StatusBadRequest, "invalid_input")
	p384 := i.telefono() // firma bien, pero con otra curva
	p384.k, _ = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	i.dice(i.api("hub/device.link", "", p384.alta(i.pideCodigo(n))), http.StatusBadRequest, "invalid_input")
	code = i.pideCodigo(n)
	i.reloj.pasa(vidaCodigoApp)
	i.dice(i.api("hub/device.link", "", tel.alta(code)), http.StatusBadRequest, "invalid_input")
	code = i.pideCodigo(n)
	i.g.claveNueva("luis")
	i.dice(i.api("hub/device.link", "", tel.alta(code)), http.StatusBadRequest, "invalid_input")

	if ev := i.eventos(); !slices.Contains(ev, "movil_nuevo") || !slices.Contains(ev, "movil_fallido") || textoSeguridad("movil_nuevo") == "" {
		t.Errorf("no queda apuntado: %v", ev)
	}
}

// El mismo móvil que se une otra vez sustituye al de antes, y no caben más de diez.
func TestMovilesDeUnaCuenta(t *testing.T) {
	c := movilDeLuis(t)
	id, _ := c.cuenta("luis")
	antes := c.tel.id
	n := c.persona()
	c.tel.abre(n, campos{"path": "/"})
	c.tel.une(c.luis)
	if r := n.get("/hola/x"); r.StatusCode == http.StatusOK {
		t.Error("sigue abierta la sesión de antes")
	}
	m, _, _ := c.g.cuentas.moviles.lee()
	if len(m[id].Moviles) != 1 || c.tel.id == antes {
		t.Fatalf("%+v", m[id])
	}
	c.tel.une(c.luis)
	for range maxMoviles - 1 {
		c.g.cuentas.moviles.nuevos = newLimiter(maxMoviles, loginWindow)
		c.telefono().une(c.luis)
	}
	if r := c.luis.get(paginaUnir()); r.StatusCode != http.StatusConflict || !strings.Contains(r.texto, "/_cuenta/moviles") {
		t.Fatalf("%d", r.StatusCode)
	}
	if r := c.luis.get("/_cuenta/moviles"); strings.Count(r.texto, "Pixel &lt;9&gt; (") < maxMoviles-1 || !strings.Contains(r.texto, "Android 16") {
		t.Fatalf("no se distinguen: %.2000s", r.texto)
	}
	// Con un código pedido antes de llenarse, tampoco.
	u, _ := c.g.users.get("luis")
	e := c.g.cuentas.de("luis", u)
	code := c.g.cuentas.moviles.daCodigo(codigoApp{uso: usoAlta, user: "luis", cuenta: e.id, cred: credCuenta(u.Hash), fac: e.f.id, reto: retoDe(verificador)}, c.reloj.now())
	c.g.cuentas.moviles.nuevos = newLimiter(maxMoviles, loginWindow)
	c.dice(c.api("hub/device.link", "", c.telefono().alta(code)), http.StatusConflict, "conflict")
}

// ---- Pedir un token ----

func TestTokenDeUnMovil(t *testing.T) {
	c := movilDeLuis(t)
	reto := c.tel.reto()
	if r := c.tel.pide(reto); r.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	c.dice(c.tel.pide(reto), http.StatusUnauthorized, "invalid_challenge")
	reto = c.tel.reto()
	c.reloj.pasa(vidaRetoMovil)
	c.dice(c.tel.pide(reto), http.StatusUnauthorized, "invalid_challenge")

	otro := c.telefono()
	otro.une(c.luis)
	c.dice(c.tel.pide(otro.reto()), http.StatusUnauthorized, "invalid_challenge") // el reto es de otro móvil
	c.dice((&telefono{i: c.instalacion, k: otro.k, id: c.tel.id}).entra(), http.StatusUnauthorized, "unauthenticated")
	// Lo firmado para el alta no vale para el token.
	reto = c.tel.reto()
	c.dice(c.api("hub/device.token", "", campos{"device_id": c.tel.id, "challenge": reto, "signature": c.tel.firma("homeserver/alta\n" + reto), "app_version": ""}), http.StatusUnauthorized, "unauthenticated")
	// Con uno que no existe el reto es igual, y solo entonces se dice que ya no vale.
	c.dice((&telefono{i: c.instalacion, k: otro.k, id: "dev_inventado"}).entra(), http.StatusUnauthorized, "device_revoked")

	if r := c.tel.hub("home.get", campos{}); r.StatusCode != http.StatusOK {
		t.Fatalf("%d", r.StatusCode)
	}
	c.reloj.pasa(vidaAcceso)
	c.dice(c.tel.hub("home.get", campos{}), http.StatusUnauthorized, "unauthenticated")
	c.tel.entra()
	c.reinicia() // los tokens están en memoria: la app pide otro
	c.dice(c.tel.hub("home.get", campos{}), http.StatusUnauthorized, "unauthenticated")
	if r := c.tel.entra(); r.StatusCode != http.StatusOK || !strings.HasPrefix(c.tel.tok, prefijoAcceso) {
		t.Fatalf("%d", r.StatusCode)
	}
	// Con basura se acaba esperando, y al resto no le afecta.
	for range 25 {
		(&telefono{i: c.instalacion, k: otro.k, id: "dev_inventado"}).pide("x")
	}
	c.dice(c.tel.pide("x"), http.StatusTooManyRequests, "rate_limited")
	if r := c.tel.hub("home.get", campos{}); r.StatusCode != http.StatusOK {
		t.Fatalf("con token: %d", r.StatusCode)
	}
}

// Los retos de aquí viven menos que los de las llaves, y el margen no los alarga.
func TestVidaDelReto(t *testing.T) {
	if vidaRetoMovil >= llave.VidaReto {
		t.Fatal("los retos de platform/llave duran menos que lo que dice expires_in")
	}
	s, now := newMovilStore(t.TempDir(), t.TempDir()), time.Now()
	reto := s.daReto("a", now)
	desde, resto, _ := strings.Cut(reto, ".")
	if s.gastaReto(reto, "b", now) || s.gastaReto("z"+desde+"."+resto, "a", now) || s.gastaReto(resto, "a", now) || s.gastaReto(reto, "a", now.Add(vidaRetoMovil)) {
		t.Fatal("vale uno que no es")
	}
	if !s.gastaReto(reto, "a", now.Add(vidaRetoMovil-time.Second)) || s.gastaReto(reto, "a", now) {
		t.Fatal("no vale una vez, y solo una")
	}
}

// ---- Hasta dónde llega ----

func TestElTokenSoloAbreLaAPI(t *testing.T) {
	c := movilDeLuis(t)
	app := &appConOps{}
	port := portOf(t, atiende(t, app.ServeHTTP))
	for _, name := range []string{"gastos", "noticias"} {
		c.g.apps[name] = appSpec{Name: name, Port: port}
	}
	c.g.users.update("luis", func(u *appUser) error { u.Apps = []string{"hola", "noticias", "dossier"}; return nil })
	con := func(method, ruta string) contesta {
		n := c.persona()
		n.cab = map[string]string{"Authorization": "Bearer " + c.tel.tok}
		return n.pide(method, ruta, nil)
	}
	for _, ruta := range []string{"/hola/x", "/hola/mcp", "/dossier/mcp", "/hola/dav/", "/noticias/api/v1/digest.get", "/avisos/", "/avisos/api/estado", "/_cuenta", "/_cuenta/moviles", "/administracion/", "/panel/frag/usuarios", "/descargas/", paginaUnir(), "/"} {
		for _, method := range []string{"GET", "POST"} {
			// O un no, o a entrar; /dossier/… solo dice cuál es su puerto.
			r := con(method, ruta)
			aEntrar := r.StatusCode == http.StatusSeeOther && strings.Contains(r.va(), "/_login?next=")
			if no := r.StatusCode >= 400 && r.StatusCode < 500; !no && !aEntrar && !strings.Contains(r.va(), ":8443/") {
				t.Errorf("%s %s: %d %s", method, ruta, r.StatusCode, r.va())
			}
		}
	}
	if hits, _, _ := app.ultima(); hits != 0 {
		t.Fatal("llega a la app")
	}
	n := c.persona()
	n.base, n.cab = c.site.URL, map[string]string{"Authorization": "Bearer " + c.tel.tok}
	if r := n.get("/jobs"); r.StatusCode == http.StatusOK {
		t.Error("abre Dossier por su puerto")
	}

	// En la API, sus apps y ninguna más.
	c.dice(c.api("gastos/movement.create", c.tel.tok, campos{}), http.StatusForbidden, "forbidden")
	if r := c.api("noticias/digest.get", c.tel.tok, campos{}); r.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	_, req, _ := app.ultima()
	firmada := strings.Split(req.Header.Get(identidad.Header), ".")
	var q identidad.Quien
	b, _ := base64.RawURLEncoding.DecodeString(firmada[1])
	if json.Unmarshal(b, &q); q.Via != "app" || q.Usr != "luis" || q.Aud != "noticias" || req.Header.Get("Authorization") != "" {
		t.Fatalf("%+v", q)
	}
	// Y lo del hub, solo con uno de estos.
	tok, _ := c.g.tokens.create("agente", "luis", []string{"*"}, time.Hour)
	c.dice(c.api("hub/home.get", tok, campos{}), http.StatusUnauthorized, "unauthenticated")
	c.dice(c.api("hub/home.get", "", campos{}), http.StatusUnauthorized, "unauthenticated")
	if r := c.luis.manda("/api/v1/hub/home.get", "", "application/json", "{}"); r.code() != "unauthenticated" {
		t.Errorf("con la cookie: %d %s", r.StatusCode, r.texto)
	}
	c.dice(c.tel.hub("home.get", campos{"otro": 1}), http.StatusBadRequest, "invalid_input")
	c.dice(c.tel.hub("home.get", "{}{}"), http.StatusBadRequest, "invalid_input")
	c.dice(c.tel.hub("no.existe", campos{}), http.StatusNotFound, "not_found")
}

// ---- Cuándo deja de valer ----

func TestLoQueQuitaUnMovil(t *testing.T) {
	for nombre, p := range map[string]struct {
		pasa  func(*conMovil)
		sigue bool
	}{
		"quitarlo en Mi cuenta": {func(c *conMovil) {
			if r := c.luis.envia("/_cuenta/moviles", "/_cuenta", url.Values{"action": {"device-remove"}, "id": {c.tel.id}}); !strings.Contains(r.texto, "Móvil quitado.") {
				c.conAvisos.t.Fatalf("%d %.600s", r.StatusCode, r.texto)
			}
		}, false},
		"desvincular": {func(c *conMovil) {
			if r := c.tel.hub("device.unlink", campos{}); r.StatusCode != http.StatusOK || r.texto != "{}" {
				c.conAvisos.t.Fatalf("%d %s", r.StatusCode, r.texto)
			}
		}, false},
		"cuenta desactivada": {func(c *conMovil) {
			c.g.cambiaCuenta("luis", func(u *appUser) error { u.Disabled = true; return nil })
		}, false},
		"cuenta borrada":   {func(c *conMovil) { c.g.bajaCuenta("luis") }, false},
		"sin código":       {func(c *conMovil) { c.g.quitaCodigo("luis") }, false},
		"nueva contraseña": {func(c *conMovil) { c.g.claveNueva("luis") }, false},
		"desde la consola": {func(c *conMovil) {
			con := &consolaCuentas{users: c.g.users, cuentas: newCuentaStore(c.srv+"/state", c.srv+"/env", ""), recovery: c.g.recovery, tokens: c.g.tokens, audit: c.g.audit, out: io.Discard}
			if err := con.cuenta([]string{"clave", "luis"}); err != nil {
				c.conAvisos.t.Fatal(err)
			}
		}, false},
		"desde la versión anterior": {func(c *conMovil) { c.g.users.ponHash("luis", hashPassword("una-distinta-larga")) }, false},
		"él quita su código": {func(c *conMovil) {
			c.luis.envia("/_cuenta/codigo", "/_cuenta", url.Values{"action": {"factor-remove"}, "current": {"clave-de-luis-2c"}})
		}, false},
		"él cambia su contraseña": {func(c *conMovil) {
			r := c.luis.envia("/_cuenta/clave", "/_cuenta", url.Values{"action": {"password"}, "current": {"clave-de-luis-2c"}, "new": {"otra-clave-larga"}, "repeat": {"otra-clave-larga"}})
			if !strings.Contains(r.texto, "Tus móviles con la app siguen unidos") {
				c.conAvisos.t.Errorf("no lo dice: %.900s", r.texto)
			}
		}, true},
		"cerrar las demás": {func(c *conMovil) {
			if r := c.luis.envia("/_cuenta", "/_cuenta", url.Values{"action": {"logout-others"}}); !strings.Contains(r.texto, "Los móviles con la app siguen unidos") {
				c.conAvisos.t.Errorf("no lo dice: %.900s", r.texto)
			}
		}, true},
	} {
		t.Run(nombre, func(t *testing.T) {
			c := movilDeLuis(t)
			nav := c.persona()
			nav.quiere(c.tel.abre(nav, campos{"path": "/hola/x"}), http.StatusSeeOther, "/hola/x")
			nav.quiere(nav.get("/hola/x"), http.StatusOK, "")
			p.pasa(c)
			if r := nav.get("/hola/x"); r.StatusCode == http.StatusOK { // también al cerrar las demás
				t.Error("su sesión sigue abierta")
			}
			for range 2 {
				if p.sigue {
					if r := c.tel.hub("home.get", campos{}); r.StatusCode != http.StatusOK {
						t.Fatalf("%d %s", r.StatusCode, r.texto)
					}
					if r := c.tel.entra(); r.StatusCode != http.StatusOK {
						t.Fatalf("%d %s", r.StatusCode, r.texto)
					}
				} else {
					c.dice(c.tel.hub("home.get", campos{}), http.StatusUnauthorized, "unauthenticated")
					c.dice(c.tel.entra(), http.StatusUnauthorized, "device_revoked")
				}
				c.g.repaso(c.reloj.now())
			}
			m, _, _ := c.g.cuentas.moviles.lee()
			quedan := 0
			for _, l := range m {
				quedan += len(l.Moviles)
			}
			if guarda := p.sigue || nombre == "cuenta desactivada"; guarda != (quedan == 1) {
				t.Errorf("quedan %d", quedan)
			}
		})
	}
}

func TestMovilSinUsar(t *testing.T) {
	c := movilDeLuis(t)
	c.reloj.pasa(80 * 24 * time.Hour)
	if r := c.tel.entra(); r.StatusCode != http.StatusOK {
		t.Fatalf("%d", r.StatusCode)
	}
	c.reloj.pasa(80 * 24 * time.Hour) // el último uso cuenta
	c.g.repaso(c.reloj.now())
	if r := c.tel.entra(); r.StatusCode != http.StatusOK {
		t.Fatalf("%d", r.StatusCode)
	}
	// Recién saltado el reloj no se borra nada; cuando lleva un rato bien, sí.
	c.reloj.pasa(diasMovil + time.Hour)
	c.g.repaso(c.reloj.now())
	if m, _, _ := c.g.cuentas.moviles.lee(); len(m) != 1 {
		t.Fatal("se borra con el reloj recién cambiado")
	}
	for range 7 {
		c.reloj.pasa(30 * time.Minute)
		c.g.repaso(c.reloj.now())
	}
	c.dice(c.tel.entra(), http.StatusUnauthorized, "device_revoked")
}

// Mientras no se pueda leer lo que hay, la app espera: nunca borra lo suyo por un fallo.
func TestMovilesQueNoSeLeen(t *testing.T) {
	for _, fichero := range []string{"dispositivos.json", "gateway-accounts.json", "gateway-users.json"} {
		t.Run(fichero, func(t *testing.T) {
			c := movilDeLuis(t)
			bueno, _ := os.ReadFile(c.fichero(fichero))
			os.WriteFile(c.fichero(fichero), []byte("{roto"), 0o600)
			for range 2 {
				c.dice(c.tel.entra(), http.StatusServiceUnavailable, "unavailable")
				c.dice(c.tel.hub("home.get", campos{}), http.StatusServiceUnavailable, "unavailable")
				c.g.repaso(c.reloj.now())
			}
			if err := os.WriteFile(c.fichero(fichero), bueno, 0o600); err != nil {
				t.Fatal(err)
			}
			if r := c.tel.entra(); r.StatusCode != http.StatusOK { // restaurado, todo sigue
				t.Fatalf("%d %s", r.StatusCode, r.texto)
			}
		})
	}
	c := movilDeLuis(t)
	os.WriteFile(c.fichero("dispositivos.json"), []byte("{roto"), 0o600)
	c.g.repaso(c.reloj.now())
	if !slices.Contains(c.eventos(), "moviles_rotos") {
		t.Error("no se dice")
	}
	// Quien une otro empieza de cero, y el roto queda al lado.
	otro := c.telefono()
	otro.une(c.luis)
	if r := otro.entra(); r.StatusCode != http.StatusOK {
		t.Fatalf("%d", r.StatusCode)
	}
	if ls, _ := os.ReadDir(c.srv + "/state"); !slices.ContainsFunc(ls, func(d os.DirEntry) bool { return strings.HasPrefix(d.Name(), "dispositivos.json.roto-") }) {
		t.Error("no se aparta")
	}
}

// Con el disco lleno, quitarlo vale ya, y se guarda cuando hay sitio.
func TestQuitarUnMovilSinSitio(t *testing.T) {
	c := movilDeLuis(t)
	guardaCon(t, func(string, []byte) error { return errors.New("sin espacio") })
	if r := c.luis.envia("/_cuenta/moviles", "/_cuenta", url.Values{"action": {"device-remove"}, "id": {c.tel.id}}); r.StatusCode != http.StatusInternalServerError {
		t.Fatalf("%d", r.StatusCode)
	}
	c.dice(c.tel.entra(), http.StatusUnauthorized, "device_revoked")
	guardarFichero = statefile.Write
	c.g.repaso(c.reloj.now())
	c.reinicia()
	c.dice(c.tel.entra(), http.StatusUnauthorized, "device_revoked")
}

// ---- Abrir una página ----

func TestAbrirDesdeLaApp(t *testing.T) {
	c := movilDeLuis(t)
	for _, mala := range []string{"//otro.example", "https://otro.example/", `/\otro.example`, "/\t/otro.example", "hola", "javascript:alert(1)", "/hola/../_app/vincular",
		"/_app/abrir?c=x", "/_app/vincular", "/%5Fapp/vincular", "/_login", "/_logout", "/hola/_confirmar", "/login", "/logout", "/api/v1/hub/home.get"} {
		c.dice(c.tel.hub("web.open", campos{"path": mala}), http.StatusBadRequest, "invalid_input")
	}
	c.dice(c.tel.hub("web.open", campos{}), http.StatusBadRequest, "invalid_input")
	c.dice(c.tel.hub("web.open", campos{"path": "/", "app": "hola"}), http.StatusBadRequest, "invalid_input")
	c.dice(c.tel.hub("web.open", campos{"app": "dossier"}), http.StatusForbidden, "forbidden") // Luis no la tiene
	c.dice(c.tel.hub("web.open", campos{"app": "inventada"}), http.StatusForbidden, "forbidden")

	n := c.persona()
	r := c.tel.abre(n, campos{"path": "/hola/x?a=1#b"})
	n.quiere(r, http.StatusSeeOther, "/hola/x?a=1#b")
	if r.Header.Get("Referrer-Policy") != "no-referrer" || r.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("%v", r.Header)
	}
	v := c.visitaDe(n)
	if v.User != "luis" || !v.Completa || v.Reciente || v.Ses.Movil != c.tel.id || !v.Auth.IsZero() {
		t.Fatalf("%+v %+v", v.quien, v.Ses)
	}
	// Lo delicado pide el código, y al darlo sigue siendo la sesión de ese móvil.
	n.quiere(n.get("/_cuenta/clave"), http.StatusSeeOther, "/_confirmar?next=%2F_cuenta%2Fclave")
	n.quiere(n.envia("/_confirmar?next=/_cuenta/clave", "/_confirmar", url.Values{"next": {"/_cuenta/clave"}, "code": {c.codigo(c.secreto)}}), http.StatusSeeOther, "/_cuenta/clave")
	if v := c.visitaDe(n); !v.Reciente || v.Ses.Movil != c.tel.id {
		t.Fatalf("%+v", v.Ses)
	}
	// Con una sesión suya no se cambia nada.
	galleta := n.galleta[appCookie]
	n.quiere(c.tel.abre(n, campos{"app": "hola"}), http.StatusSeeOther, "/hola/")
	if n.galleta[appCookie] != galleta {
		t.Error("cambia la sesión")
	}
	// La de otra persona, solo diciendo que sí: el enlace lo puede mandar cualquiera.
	ana := c.persona()
	c.entra(ana, "ana", "clave-de-ana-2c", c.secret)
	deAna := ana.galleta[appCookie]
	r = c.tel.abre(ana, campos{"path": "/hola/"})
	m := regexp.MustCompile(`name="c" value="([^"]+)"`).FindStringSubmatch(r.texto)
	if r.StatusCode != http.StatusOK || m == nil || !strings.Contains(r.texto, "¿Cambiar de cuenta?") || ana.galleta[appCookie] != deAna || c.visitaDe(ana).User != "ana" {
		t.Fatalf("no pregunta: %d %q %.900s", r.StatusCode, r.va(), r.texto)
	}
	si := url.Values{"c": {m[1]}}
	if r := ana.post(rutaAbrir, si); r.StatusCode != http.StatusForbidden || c.visitaDe(ana).User != "ana" {
		t.Fatalf("sin csrf: %d", r.StatusCode)
	}
	if r := c.persona().post(rutaAbrir, si); r.StatusCode != http.StatusForbidden {
		t.Fatalf("un POST sin sesión: %d", r.StatusCode)
	}
	ana.quiere(ana.envia(rutaAbrir+"?c="+m[1], rutaAbrir, si), http.StatusSeeOther, "/hola/")
	if r := ana.get(rutaAbrir + "?c=" + m[1]); r.StatusCode != http.StatusBadRequest {
		t.Errorf("el código vale otra vez: %d", r.StatusCode)
	}
	if v := c.visitaDe(ana); v.User != "luis" {
		t.Fatalf("%+v", v.quien)
	}
	if _, ok := c.g.appSessions.mira(deAna, c.reloj.now()); ok {
		t.Error("la de Ana sigue abierta")
	}

	// Un uso, un minuto, y no vale el de unir un móvil.
	var out webAbierta
	json.Unmarshal([]byte(c.tel.hub("web.open", campos{"path": "/"}).texto), &out)
	_, q, _ := strings.Cut(out.URL, "?")
	c.persona().quiere(c.persona().get(rutaAbrir+"?"+q), http.StatusSeeOther, "/")
	json.Unmarshal([]byte(c.tel.hub("web.open", campos{"path": "/"}).texto), &out)
	_, tarde, _ := strings.Cut(out.URL, "?")
	c.reloj.pasa(vidaCodigoApp)
	for _, q := range []string{q, tarde, "c=", "c=" + c.pideCodigo(c.luis)} {
		x := c.persona()
		if r := x.get(rutaAbrir + "?" + q); r.StatusCode != http.StatusBadRequest || x.galleta[appCookie] != "" {
			t.Errorf("%s: %d", q, r.StatusCode)
		}
	}
	// Dossier, a su puerto.
	c.g.users.update("luis", func(u *appUser) error { u.Apps = append(u.Apps, "dossier"); return nil })
	x := c.persona()
	x.quiere(c.tel.abre(x, campos{"app": "dossier"}), http.StatusSeeOther, "https://127.0.0.1:8443/")

	// Quitado el móvil, un código pedido antes no abre.
	json.Unmarshal([]byte(c.tel.hub("web.open", campos{"path": "/"}).texto), &out)
	_, q, _ = strings.Cut(out.URL, "?")
	c.tel.hub("device.unlink", campos{})
	if r := c.persona().get(rutaAbrir + "?" + q); r.StatusCode != http.StatusBadRequest {
		t.Errorf("de un móvil quitado: %d", r.StatusCode)
	}
}

// El repaso cierra la sesión de un móvil que se ha ido sin cerrarla (la pasarela se cayó en
// medio, o lo quitó la consola), y la que ha pasado por la versión anterior, que no guarda de
// qué móvil es.
func TestSesionSinSuMovil(t *testing.T) {
	for nombre, pasa := range map[string]func(*conMovil){
		"quitado": func(c *conMovil) { c.g.cuentas.moviles.quita(c.tel.id) },
		"no dice de cuál es": func(c *conMovil) {
			c.g.appSessions.repasa(c.reloj.now(), func(s *session) bool { s.Movil = ""; return false })
		},
	} {
		t.Run(nombre, func(t *testing.T) {
			c := movilDeLuis(t)
			n := c.persona()
			c.tel.abre(n, campos{"path": "/"})
			c.g.repaso(c.reloj.now())
			n.quiere(n.get("/hola/x"), http.StatusOK, "")
			pasa(c)
			c.g.repaso(c.reloj.now())
			if r := n.get("/hola/x"); r.StatusCode == http.StatusOK {
				t.Error("sigue abierta")
			}
			c.luis.quiere(c.luis.get("/hola/x"), http.StatusOK, "") // y ninguna más
		})
	}
}

func TestDescargas(t *testing.T) {
	c := movilDeLuis(t)
	c.persona().quiere(c.persona().get(rutaDescargas), http.StatusSeeOther, "/_login?next=%2Fdescargas%2F")
	r := c.luis.get(rutaDescargas)
	for _, s := range []string{`href="` + apkApp + `"`, `href="` + esquemaApp + "://servidor?u=" + url.QueryEscape("https://"+c.gw.Listener.Addr().String()) + `"`, "Abre esta página en el móvil"} {
		if !strings.Contains(r.texto, s) {
			t.Errorf("falta %s", s)
		}
	}
	for _, p := range []string{"/", "/_cuenta/moviles"} {
		if !strings.Contains(c.luis.get(p).texto, `href="/descargas/"`) {
			t.Errorf("%s no lleva a ella", p)
		}
	}
}

// ---- Lo que contesta ----

// ejemplo compara con api/fixtures/hub, cambiando lo que es distinto cada vez.
func (c *conMovil) ejemplo(op string, r contesta, cambia ...string) {
	c.conAvisos.t.Helper()
	if r.StatusCode != http.StatusOK || r.Header.Get("Cache-Control") != "no-store" || r.Header.Get(cabeceraPedido) == "" {
		c.conAvisos.t.Fatalf("%s: %d %s", op, r.StatusCode, r.texto)
	}
	apptest.Fixture(c.conAvisos.t, "hub", op, []byte(strings.NewReplacer(cambia...).Replace(r.texto)))
}

func TestEjemplosDelHub(t *testing.T) {
	c := movilDeLuis(t)
	c.g.apps["noticias"] = appSpec{Name: "noticias", Title: "Noticias", Port: 1}
	c.g.apps["leer"] = appSpec{Name: "leer", Title: "Guardados", Port: 1, Inside: "noticias"}
	c.g.apps["oculta"] = appSpec{Name: "oculta", Port: 1, Hidden: true}
	c.g.apps[assistantApp] = appSpec{Name: assistantApp, Title: "Talia", Port: 1}
	c.g.users.update("luis", func(u *appUser) error {
		u.Apps = []string{"hola", "noticias", "leer", "oculta", assistantApp, "dossier"}
		return nil
	})
	tel := c.telefono()
	r := tel.une(c.luis)
	c.ejemplo("device.link", r, tel.id, "dev_ejemplo")
	r = c.api("hub/device.challenge", "", campos{"device_id": tel.id})
	var reto retoMovil
	json.Unmarshal([]byte(r.texto), &reto)
	c.ejemplo("device.challenge", r, reto.Challenge, "reto-de-ejemplo")
	r = tel.pide(reto.Challenge)
	var dado accesoDado
	json.Unmarshal([]byte(r.texto), &dado)
	c.ejemplo("device.token", r, dado.AccessToken, "hsd_ejemplo")
	tel.tok = dado.AccessToken

	d, _ := c.g.duenoAvisos("luis")
	otro, _ := c.g.duenoAvisos("ana")
	pon := func(d duenoAvisos, id string, hora time.Time, tipo, titulo, cuerpo, enlace string) porGuardar {
		return porGuardar{d, avisoGuardado{ID: id, Hora: hora, Tipo: tipo, Titulo: titulo, Cuerpo: cuerpo, Enlace: enlace}}
	}
	tarea := pon(d, "aviso-2", ahora2c.Add(-time.Hour+time.Second/2), "agenda", "Agenda", "Recordatorio: Llamar al taller\nVence hoy a las 09:00.", "/agenda/")
	tarea.Aviso.Ref, tarea.Aviso.Posponer, tarea.Aviso.Silencioso = "t7", true, true
	c.g.alerts.bandeja.mete([]porGuardar{
		pon(otro, "de-ana", ahora2c, "app", "De Ana", "", ""),
		pon(d, "aviso-1", ahora2c.Add(-2*time.Hour), "gastos", "Dossier", "Una oferta nueva", "https://prueba.example:8443/jobs"),
		tarea,
		pon(d, "aviso-3", ahora2c, "noticias", "Noticias", "Ya está el resumen de hoy.", "/noticias/"),
	})
	c.g.alerts.bandeja.lee(d, "aviso-1")
	// El chat, solo si es suyo.
	for _, user := range []string{"", "ana", "luis"} {
		c.asistenteDe(user)
		r = tel.hub("home.get", campos{})
		if suyo := strings.Contains(r.texto, `"chat":true`); suyo != (user == "luis") || suyo != strings.Contains(r.texto, `"id":"asistente"`) {
			t.Errorf("asistente de %q: %s", user, r.texto)
		}
	}
	c.ejemplo("home.get", r)
	r = tel.hub("notice.list", campos{"limit": 2})
	c.ejemplo("notice.list", r)
	var lista avisosApp
	json.Unmarshal([]byte(r.texto), &lista)
	c.ejemplo("notice.snooze", tel.hub("notice.snooze", campos{"id": "aviso-2", "until": "2026-12-26T18:30:00+01:00"}))
	c.ejemplo("notice.get", tel.hub("notice.get", campos{"id": "aviso-2"}))
	c.ejemplo("notice.done", tel.hub("notice.done", campos{"id": "aviso-2"}))

	// Lo que sigue, aunque hayan borrado el último que se vio; uno de otro puerto no lleva enlace.
	c.g.alerts.bandeja.borra(d, func(a avisoGuardado) bool { return a.ID == "aviso-2" })
	var sigue avisosApp
	json.Unmarshal([]byte(tel.hub("notice.list", campos{"before": lista.Next}).texto), &sigue)
	if len(sigue.Notices) != 1 || sigue.Notices[0].ID != "aviso-1" || !sigue.Notices[0].Read || sigue.Notices[0].Link != "" || sigue.Next != "" {
		t.Fatalf("%+v", sigue)
	}
	for _, mal := range []campos{{"limit": 0}, {"limit": 101}, {"before": "x"}} {
		c.dice(tel.hub("notice.list", mal), http.StatusBadRequest, "invalid_input")
	}
	c.g.alerts.bandeja.mete([]porGuardar{pon(d, "aviso-4", ahora2c.Add(time.Minute), "copias", "Otra", "", "")})
	c.ejemplo("notice.read", tel.hub("notice.read", campos{"up_to": "aviso-3", "at": lista.Notices[0].At}))
	c.dice(tel.hub("notice.read", campos{"id": "de-ana"}), http.StatusNotFound, "not_found")
	c.dice(tel.hub("notice.read", campos{}), http.StatusBadRequest, "invalid_input")
	for range 2 { // si ya no está, también
		c.ejemplo("notice.delete", tel.hub("notice.delete", campos{"id": "aviso-1"}))
	}
	if r := tel.hub("notice.read", campos{"id": "aviso-4"}); r.texto != `{"unread":0}` {
		t.Fatalf("%s", r.texto)
	}
	tel.hub("notice.delete", campos{"id": "de-ana"})
	if list, _ := c.g.alerts.bandeja.lista(otro); len(list) != 1 || list[0].Leido {
		t.Fatal("se toca la bandeja de otra persona")
	}

	r = tel.hub("web.open", campos{"path": "/"})
	var abierta webAbierta
	json.Unmarshal([]byte(r.texto), &abierta)
	c.ejemplo("web.open", r, abierta.URL, "https://prueba.example/_app/abrir?c=ejemplo")
	// La clave es distinta en cada servidor; el ejemplo es la de la RFC 8292.
	em, _ := c.g.alerts.push.emisor()
	c.ejemplo("push.key", tel.hub("push.key", campos{}), em.Clave(), "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8")
	c.ejemplo("push.set", tel.hub("push.set", destinoDe("uno")))
	c.ejemplo("push.test", tel.hub("push.test", campos{}))
	for range 2 { // si no había, también
		c.ejemplo("push.unset", tel.hub("push.unset", campos{}))
	}
	c.ejemplo("device.unlink", tel.hub("device.unlink", campos{}))
}

func (c *conMovil) asistenteDe(user string) {
	c.conAvisos.t.Helper()
	if err := writeEnvFile(c.g.assistantPath("claves.env"), map[string]string{"TELEGRAM_TOKEN": "123:abc", "APPS_USER": user}); err != nil {
		c.conAvisos.t.Fatal(err)
	}
}

// En el disco, cifrado; y ni un token, reto o código en la auditoría ni en ningún sitio.
func TestMovilesEnElDisco(t *testing.T) {
	c := movilDeLuis(t)
	code := c.pideCodigo(c.luis)
	reto := c.tel.reto()
	c.dice(c.tel.pide("x"+reto), http.StatusUnauthorized, "invalid_challenge")
	var out webAbierta
	json.Unmarshal([]byte(c.tel.hub("web.open", campos{"path": "/hola/privada"}).texto), &out)
	_, web, _ := strings.Cut(out.URL, "c=")
	c.persona().get(rutaAbrir + "?c=" + web)
	b, _ := os.ReadFile(c.fichero("dispositivos.json"))
	if len(b) == 0 || bytes.Contains(b, []byte("Pixel")) || bytes.Contains(b, []byte(c.tel.id)) {
		t.Fatal("dispositivos.json en claro")
	}
	sinClaro(t, c.srv, c.tel.tok, code, reto, web, "/hola/privada", c.tel.publica())
}
