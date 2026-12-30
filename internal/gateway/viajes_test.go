package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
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

	"homeserver/platform/statefile"
)

// Los viajes entre la versión 2c y esta. testdata/2c lo escribió el código de la 2c (commit
// 28d235f), con datos inventados: Ana (admin, la única activa), Luis, Eva (admin,
// desactivada), una sesión de cada uno y otra del panel, dos tokens y dos códigos.

const secreto2c = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"

// ahora2c es cuándo se actualiza en estos tests.
var ahora2c = time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)

// reloj es una hora que solo cambia si el test quiere.
type reloj struct {
	mu sync.Mutex
	t  time.Time
}

func (r *reloj) now() time.Time       { r.mu.Lock(); defer r.mu.Unlock(); return r.t }
func (r *reloj) pon(t time.Time)      { r.mu.Lock(); defer r.mu.Unlock(); r.t = t }
func (r *reloj) pasa(d time.Duration) { r.pon(r.now().Add(d)) }

// instalacion es un srv en el disco y la pasarela que hay ahora sobre él.
type instalacion struct {
	*harness
	t     testing.TB
	srv   string
	reloj *reloj
	app   int // el puerto de la app «hola»
	site  *httptest.Server
}

func copia2c(t testing.TB) string {
	t.Helper()
	srv := t.TempDir()
	if err := os.CopyFS(srv, os.DirFS("testdata/2c")); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(srv, "env"), 0o700)
	if err := os.Rename(filepath.Join(srv, "gateway-env.txt"), filepath.Join(srv, "env", "gateway.env")); err != nil {
		t.Fatal(err)
	}
	return srv
}

func (i *instalacion) fichero(name string) string { return filepath.Join(i.srv, "state", name) }

func (i *instalacion) lee(name string) string {
	i.t.Helper()
	b, err := os.ReadFile(i.fichero(name))
	if err != nil {
		i.t.Fatal(err)
	}
	return string(b)
}

// de2c es una instalación de la 2c en la que arranca esta versión.
func de2c(t testing.TB) *instalacion {
	t.Helper()
	i := &instalacion{t: t, srv: copia2c(t), reloj: &reloj{t: ahora2c}}
	app := atiende(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "app:"+r.URL.Path+" user:"+r.Header.Get("X-Auth-User")+" cookie:"+r.Header.Get("Cookie"))
	})
	i.app = portOf(t, app)
	i.arranca()
	return i
}

// arranca pone una pasarela nueva sobre lo que haya en el disco, como hace serve.
func (i *instalacion) arranca() {
	i.t.Helper()
	env, _ := os.ReadFile(filepath.Join(i.srv, "env", "gateway.env"))
	cat := catalogo{apps: map[string]appSpec{
		"hola":    {Name: "hola", Port: i.app},
		"dossier": {Name: "dossier", Port: i.app, Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443}},
	}}
	g, err := monta(i.srv, valorEnv(env, "GATEWAY_PASSWORD_HASH"), valorEnv(env, claveTOTP), cat,
		&tokenStore{path: i.fichero("gateway-tokens.json")}, &recoveryStore{path: i.fichero("gateway-recovery.json")}, slog.New(slog.DiscardHandler))
	if err != nil {
		i.t.Fatal(err)
	}
	g.now = i.reloj.now
	g.repaso(g.clock())
	gw := httptest.NewServer(g.handler())
	i.t.Cleanup(gw.Close)
	i.site = httptest.NewServer(g.siteHandler("dossier"))
	i.t.Cleanup(i.site.Close)
	secreto, _ := leeSecreto(valorEnv(env, claveTOTP))
	i.harness = &harness{g: g, gw: gw, secret: secreto}
}

// codigo es el que enseña ahora la app de códigos. Uno ya usado no vale: cada vez pasa
// medio minuto.
func (i *instalacion) codigo(secreto []byte) string {
	i.reloj.pasa(totpStep * time.Second)
	return totpCode(secreto, pasoDe(i.reloj.now()))
}

func (i *instalacion) eventos() (out []string) {
	for _, e := range i.g.audit.recientes(1000) {
		out = append(out, e.Event)
	}
	return out
}

func (i *instalacion) cuenta(user string) (string, cuenta) {
	i.t.Helper()
	m, err := i.g.cuentas.lee()
	if err != nil {
		i.t.Fatal(err)
	}
	for id, c := range m {
		if c.User == user && c.Deleted.IsZero() {
			return id, c
		}
	}
	return "", cuenta{}
}

// conCodigo pone a una cuenta un código de verificación propio y da su secreto y los de
// recuperación.
func (i *instalacion) conCodigo(user string) (secreto []byte, codes []string) {
	i.t.Helper()
	txt := newTOTPSecret()
	secreto, _ = leeSecreto(txt)
	codes, hashes := nuevosCodigos(nCodigos)
	id, _ := i.cuenta(user)
	if _, err := i.g.cuentas.ponFactor(id, txt, pasoDe(i.reloj.now()), hashes, i.reloj.now()); err != nil {
		i.t.Fatal(err)
	}
	i.g.repaso(i.reloj.now()) // sus sesiones de antes
	return secreto, codes
}

// persona es alguien con su navegador: guarda y borra cookies, dice de dónde viene y pide
// páginas.
type persona struct {
	t       testing.TB
	base    string
	galleta map[string]string
	ip      string
	cab     map[string]string
	puerto  string // el que publica la pasarela, «:8443» en el de una app: el de la prueba es otro
}

func (i *instalacion) persona() *persona {
	return &persona{t: i.t, base: i.gw.URL, galleta: map[string]string{}, ip: "192.0.2.7"}
}

type contesta struct {
	*http.Response
	texto string
}

func (r contesta) va() string { return r.Header.Get("Location") }

func (n *persona) pide(method, ruta string, form url.Values) contesta {
	n.t.Helper()
	if form == nil {
		return n.crudo(method, ruta, "", nil)
	}
	return n.crudo(method, ruta, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
}

func (n *persona) crudo(method, ruta, tipo string, cuerpo io.Reader) contesta {
	n.t.Helper()
	req, err := http.NewRequest(method, n.base+ruta, cuerpo)
	if err != nil {
		n.t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("X-Forwarded-For", n.ip)
	if tipo != "" {
		req.Header.Set("Content-Type", tipo)
		req.Header.Set("Origin", n.base)
	}
	for k, v := range n.cab {
		req.Header.Set(k, v)
	}
	for k, v := range n.galleta {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		n.t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, c := range resp.Cookies() {
		if strings.HasPrefix(c.Name, cookiesPropias) && (!c.HttpOnly || !c.Secure || c.Path != "/" || c.SameSite != http.SameSiteLaxMode) {
			n.t.Errorf("cookie sin las protecciones: %+v", c)
		}
		if c.MaxAge < 0 {
			delete(n.galleta, c.Name)
		} else {
			n.galleta[c.Name] = c.Value
		}
	}
	return contesta{resp, string(b)}
}

func (n *persona) get(ruta string) contesta                   { return n.pide("GET", ruta, nil) }
func (n *persona) post(ruta string, form url.Values) contesta { return n.pide("POST", ruta, form) }

var reCSRF = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// envia rellena un formulario de esa página: con su token, como haría la persona.
func (n *persona) envia(pagina, ruta string, form url.Values) contesta {
	n.t.Helper()
	m := reCSRF.FindStringSubmatch(n.get(pagina).texto)
	if m == nil {
		n.t.Fatalf("%s: no tiene formulario", pagina)
	}
	form = maps.Clone(form)
	form.Set("csrf", m[1])
	return n.post(ruta, form)
}

func (n *persona) quiere(r contesta, status int, va string) {
	n.t.Helper()
	if r.StatusCode != status || r.va() != va {
		n.t.Fatalf("%d %q, quiero %d %q: %.600s", r.StatusCode, r.va(), status, va, r.texto)
	}
}

// entra con usuario, contraseña y, si tiene, código.
func (i *instalacion) entra(n *persona, user, clave string, secreto []byte) {
	i.t.Helper()
	r := n.post("/_login", url.Values{"username": {user}, "password": {clave}, "next": {"/"}})
	if secreto == nil {
		n.quiere(r, http.StatusSeeOther, "/")
		return
	}
	n.quiere(r, http.StatusSeeOther, "/_codigo")
	n.quiere(n.post("/_codigo", url.Values{"code": {i.codigo(secreto)}}), http.StatusSeeOther, "/")
}

// ---- Lo que lee la 2c ----

// Copia de los tipos de la 2c (28d235f), para leer y reescribir como lo haría ella: lo que
// no conoce, lo tira.
type (
	usuario2c struct {
		Name      string    `json:"name"`
		Hash      string    `json:"hash"`
		Apps      []string  `json:"apps"`
		Role      string    `json:"role"`
		Disabled  bool      `json:"disabled,omitempty"`
		Created   time.Time `json:"created"`
		LastLogin time.Time `json:"last_login,omitzero"`
	}
	sesion2c struct {
		ID       string    `json:"id"`
		User     string    `json:"user,omitempty"`
		Created  time.Time `json:"created"`
		LastSeen time.Time `json:"last_seen"`
		IP       string    `json:"ip"`
		Agent    string    `json:"agent"`
		CSRF     string    `json:"csrf"`
		Cred     string    `json:"cred,omitempty"`
	}
	token2c struct {
		Hash     string     `json:"hash"`
		User     string     `json:"user,omitempty"`
		Apps     []string   `json:"apps"`
		Created  time.Time  `json:"created"`
		Expires  *time.Time `json:"expires,omitempty"`
		LastUsed *time.Time `json:"last_used,omitempty"`
	}
)

func lee2c[T any](i *instalacion, name string) map[string]T {
	i.t.Helper()
	var m map[string]T
	if err := json.Unmarshal([]byte(i.lee(name)), &m); err != nil {
		i.t.Fatalf("la 2c no entiende %s: %v", name, err)
	}
	return m
}

// reescribe2c pasa un fichero por los tipos de la 2c, con un cambio.
func reescribe2c[T any](i *instalacion, name string, f func(map[string]T)) {
	i.t.Helper()
	m := lee2c[T](i, name)
	if f != nil {
		f(m)
	}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(i.fichero(name), b, 0o600); err != nil {
		i.t.Fatal(err)
	}
}

// por2c es lo que deja una temporada con la 2c: reescribe los tres ficheros en cuanto
// alguien entra, y no toca el de las cuentas.
func (i *instalacion) por2c() {
	reescribe2c[usuario2c](i, "gateway-users.json", nil)
	reescribe2c[sesion2c](i, "gateway-app-sessions.json", nil)
	reescribe2c[sesion2c](i, "gateway-sessions.json", nil)
	reescribe2c[token2c](i, "gateway-tokens.json", nil)
}

func cred2c(i *instalacion) string {
	env, _ := os.ReadFile(filepath.Join(i.srv, "env", "gateway.env"))
	sum := sha256.Sum256([]byte("cred:" + valorEnv(env, "GATEWAY_PASSWORD_HASH")))
	return hex.EncodeToString(sum[:8])
}

// ---- Los viajes ----

func TestDeLa2c(t *testing.T) {
	antes, _ := os.ReadFile("testdata/2c/state/gateway-users.json")
	i := de2c(t)
	if i.lee("gateway-users.json") != string(antes) {
		t.Error("al arrancar cambia gateway-users.json")
	}
	idAna, ana := i.cuenta("ana")
	idLuis, luis := i.cuenta("luis")
	if !regexp.MustCompile(`^acc_[a-z2-7]{16}$`).MatchString(idAna) || idLuis == "" || idLuis == idAna {
		t.Fatalf("ids: %q %q", idAna, idLuis)
	}
	if _, eva := i.cuenta("eva"); !ana.Panel || luis.Panel || eva.Panel {
		t.Fatal("se une la única cuenta de administrador activa, y solo ella")
	}
	if !slices.Contains(i.eventos(), "cuenta_vinculada") {
		t.Error("no queda apuntado a quién se ha unido Administración")
	}

	// Las cookies de antes siguen valiendo, y Eva, desactivada, sigue fuera.
	for galleta, ok := range map[string]bool{"galleta-ana": true, "galleta-luis": true, "galleta-eva": false} {
		n := i.persona()
		n.galleta[appCookie] = galleta
		if r := n.get("/hola/x"); (r.StatusCode == http.StatusOK) != ok {
			t.Errorf("%s: %d", galleta, r.StatusCode)
		}
	}
	// La de Ana es solo de contraseña: ve sus apps, y para lo demás le piden el código.
	n := i.persona()
	n.galleta[appCookie] = "galleta-ana"
	if r := n.get("/"); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, rutaAdministracion) {
		t.Errorf("inicio: %d", r.StatusCode)
	}
	n.quiere(n.get("/administracion/"), http.StatusSeeOther, "/_confirmar?next=%2Fadministracion%2F")
	n.quiere(n.get("/_cuenta/clave"), http.StatusSeeOther, "/_confirmar?next=%2F_cuenta%2Fclave")
	n.quiere(n.envia("/_confirmar?next=/administracion/", "/_confirmar", url.Values{"next": {"/administracion/"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	n.quiere(n.get("/administracion/"), http.StatusOK, "")

	// La del panel, igual: vale, pero hay que confirmar.
	p := i.persona()
	p.galleta[cookieName] = "galleta-panel"
	p.quiere(p.get("/"), http.StatusSeeOther, "/administracion/")
	p.quiere(p.get("/administracion/"), http.StatusSeeOther, "/_confirmar?next=%2Fadministracion%2F")
	// Y los tokens, y los códigos de recuperación de 8 letras, también en /login.
	if _, _, ok := i.g.tokens.check("token-de-prueba-agente-luis", "hola", ahora2c); !ok {
		t.Error("un token de antes no vale")
	}
	otro := i.persona()
	otro.quiere(otro.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {"ABCD EFGH"}}), http.StatusSeeOther, "/administracion/")
	otro.quiere(otro.get("/administracion/"), http.StatusOK, "")
}

// Una sesión de la 2c no caducaba por no usarla: conserva sus 90 días.
func TestSesionDe2cSinUso(t *testing.T) {
	i := de2c(t)
	i.reloj.pasa(40 * dia)
	n := i.persona()
	n.galleta[appCookie] = "galleta-ana"
	if r := n.get("/hola/x"); r.StatusCode != http.StatusOK {
		t.Fatalf("40 días sin uso: %d", r.StatusCode)
	}
	i.entra(n, "luis", "clave-de-luis-2c", nil)
	i.reloj.pasa(31 * dia)
	if r := n.get("/hola/x"); r.StatusCode == http.StatusOK {
		t.Fatal("una de ahora vale 31 días sin uso")
	}
}

// 3a → 2c: los tipos de la 2c leen lo mismo que hay aquí.
func TestLaVersionAnteriorLeeLoDeEsta(t *testing.T) {
	i := de2c(t)
	secreto, _ := i.conCodigo("luis")
	ana, luis := i.persona(), i.persona()
	i.entra(ana, "ana", "clave-de-ana-2c", i.secret)
	i.entra(luis, "luis", "clave-de-luis-2c", secreto)
	p := i.persona()
	p.quiere(p.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	codes, err := i.g.recovery.generate(2)
	if err != nil {
		t.Fatal(err)
	}
	i.g.appSessions.revokeCookie("galleta-luis", i.reloj.now())

	vale := func(hash, clave string) bool {
		ok, err := checkPassword(t.Context(), hash, clave)
		return ok && err == nil
	}
	users := lee2c[usuario2c](i, "gateway-users.json")
	if u := users["ana"]; len(users) != 3 || !vale(u.Hash, "clave-de-ana-2c") || u.Role != "admin" || !users["eva"].Disabled || u.LastLogin.IsZero() {
		t.Errorf("cuentas: %+v", users)
	}
	apps := lee2c[sesion2c](i, "gateway-app-sessions.json")
	for _, c := range []struct{ galleta, user string }{{ana.galleta[appCookie], "ana"}, {luis.galleta[appCookie], "luis"}, {"galleta-ana", "ana"}} {
		if s := apps[hashSession(c.galleta)]; s.User != c.user || s.CSRF == "" || s.Created.IsZero() {
			t.Errorf("sesión de %s: %+v", c.user, s)
		}
	}
	if _, ok := apps[hashSession("galleta-luis")]; ok {
		t.Error("una sesión cerrada aquí valdría en la 2c")
	}
	// La 2c cierra las del panel cuya huella no es exactamente la suya.
	panel := lee2c[sesion2c](i, "gateway-sessions.json")
	if len(panel) != 2 {
		t.Errorf("%d sesiones del panel", len(panel))
	}
	for _, s := range panel {
		if s.Cred != cred2c(i) {
			t.Errorf("la 2c cerraría esta sesión del panel: %+v", s)
		}
	}
	if tok := lee2c[token2c](i, "gateway-tokens.json")["agente-luis"]; tok.Hash != hashToken("token-de-prueba-agente-luis") {
		t.Errorf("token: %+v", tok)
	}
	// Los códigos de recuperación los hashea así la 2c, tal como se teclean.
	var hashes []string
	json.Unmarshal([]byte(i.lee("gateway-recovery.json")), &hashes)
	sum := sha256.Sum256([]byte("recovery:" + codes[0]))
	if !slices.Contains(hashes, hex.EncodeToString(sum[:])) {
		t.Error("la 2c no aceptaría un código de recuperación nuevo")
	}
	if env, _ := os.ReadFile(filepath.Join(i.srv, "env", "gateway.env")); valorEnv(env, claveTOTP) != secreto2c {
		t.Error("el código del panel ha cambiado solo")
	}
}

// 3a → 2c → 3a: los ids y los códigos siguen; solo hay que volver a dar el código.
func TestVueltaA2cYOtraVezAqui(t *testing.T) {
	i := de2c(t)
	secreto, _ := i.conCodigo("luis")
	ana, luis := i.persona(), i.persona()
	i.entra(ana, "ana", "clave-de-ana-2c", i.secret)
	i.entra(luis, "luis", "clave-de-luis-2c", secreto)
	ana.quiere(ana.get("/administracion/"), http.StatusOK, "")
	antes := i.lee("gateway-accounts.json")

	i.por2c()
	i.arranca()
	for _, n := range []*persona{ana, luis} {
		n.base = i.gw.URL
	}
	if i.lee("gateway-accounts.json") != antes {
		t.Error("el viaje cambia el fichero de cuentas")
	}
	for _, n := range []*persona{ana, luis} {
		if r := n.get("/hola/x"); r.StatusCode != http.StatusOK {
			t.Errorf("la sesión no sobrevive al viaje: %d", r.StatusCode)
		}
	}
	ana.quiere(ana.get("/administracion/"), http.StatusSeeOther, "/_confirmar?next=%2Fadministracion%2F")
	luis.quiere(luis.get("/_cuenta/clave"), http.StatusSeeOther, "/_confirmar?next=%2F_cuenta%2Fclave")
	otro := i.persona()
	i.entra(otro, "luis", "clave-de-luis-2c", secreto)
}

// Lo que se cambia estando en la 2c.
func TestCambiosHechosEn2c(t *testing.T) {
	i := de2c(t)
	secreto, _ := i.conCodigo("luis")
	idLuis, _ := i.cuenta("luis")
	ana, luis := i.persona(), i.persona()
	i.entra(ana, "ana", "clave-de-ana-2c", i.secret)
	i.entra(luis, "luis", "clave-de-luis-2c", secreto)
	i.por2c()
	// Ana cambia allí su contraseña; Luis se borra y se crea otro con su nombre, sin
	// quitar los tokens, que es lo que hace la 2c.
	nuevo := i.reloj.now()
	reescribe2c(i, "gateway-users.json", func(m map[string]usuario2c) {
		a := m["ana"]
		a.Hash = hashPassword("otra-clave-de-ana")
		m["ana"] = a
		m["luis"] = usuario2c{Name: "Luis", Hash: hashPassword("luis-el-nuevo"), Apps: []string{"hola"}, Role: "usuario", Created: nuevo}
	})
	i.arranca()
	for _, n := range []*persona{ana, luis} {
		n.base = i.gw.URL
		if r := n.get("/hola/x"); r.StatusCode == http.StatusOK {
			t.Error("sigue abierta una sesión de otra contraseña")
		}
	}
	id, c := i.cuenta("luis")
	if id == idLuis || c.Factor != nil {
		t.Errorf("el Luis nuevo hereda la cuenta del anterior: %q %+v", id, c)
	}
	m, _ := i.g.cuentas.lee()
	if vieja := m[idLuis]; vieja.Deleted.IsZero() {
		t.Error("la cuenta borrada no queda apuntada")
	}
	if !slices.Contains(i.eventos(), "cuenta_recreada") {
		t.Error("no se apunta que la cuenta es otra")
	}
	if _, _, ok := i.g.tokens.check("token-de-prueba-agente-luis", "hola", nuevo); ok {
		t.Error("el token del Luis anterior abre las apps del nuevo")
	}
	if _, _, ok := i.g.tokens.check("token-de-prueba-servicio", "hola", nuevo); !ok {
		t.Error("se lleva el token de otro")
	}
}

// «gateway totp» en la 2c es también el código de la cuenta unida: hay una sola fuente.
func TestCodigoCambiadoEn2c(t *testing.T) {
	i := de2c(t)
	env := filepath.Join(i.srv, "env", "gateway.env")
	b, _ := os.ReadFile(env)
	otro := newTOTPSecret()
	os.WriteFile(env, []byte(strings.Replace(string(b), secreto2c, otro, 1)), 0o600)
	i.arranca()
	secreto, _ := leeSecreto(otro)
	i.entra(i.persona(), "ana", "clave-de-ana-2c", secreto)
}

// ---- A quién se une Administración ----

func TestUnirElAdministrador(t *testing.T) {
	for nombre, c := range map[string]struct {
		pon  func(map[string]usuario2c)
		unir string
	}{
		"una":     {nil, "ana"},
		"ninguna": {func(m map[string]usuario2c) { u := m["ana"]; u.Role = "usuario"; m["ana"] = u }, ""},
		"varias":  {func(m map[string]usuario2c) { u := m["eva"]; u.Disabled = false; m["eva"] = u }, ""},
	} {
		t.Run(nombre, func(t *testing.T) {
			i := de2c(t)
			os.Remove(i.fichero("gateway-accounts.json"))
			reescribe2c(i, "gateway-users.json", c.pon)
			i.arranca()
			vinculada, problema, _ := i.g.estadoCuentas()
			if vinculada != c.unir || (problema == "") != (c.unir != "") {
				t.Fatalf("%q %q", vinculada, problema)
			}
			// Solo se mira al crear el fichero: después no se une a nadie sin pedirlo.
			reescribe2c(i, "gateway-users.json", func(m map[string]usuario2c) {
				for _, n := range []string{"ana", "eva"} {
					u := m[n]
					u.Role, u.Disabled = "admin", n == "eva"
					m[n] = u
				}
			})
			i.arranca()
			if v, _, _ := i.g.estadoCuentas(); v != c.unir {
				t.Fatalf("después se une a %q", v)
			}
			// Tener el rol no da Administración; ser la unida, sí. /login, siempre.
			n, secreto := i.persona(), i.secret
			if c.unir == "" {
				secreto = nil
			}
			i.entra(n, "ana", "clave-de-ana-2c", secreto)
			if r := n.get("/administracion/"); (r.StatusCode == http.StatusForbidden) != (c.unir == "") {
				t.Fatalf("Administración: %d", r.StatusCode)
			}
			p := i.persona()
			p.quiere(p.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
		})
	}
}

// Desactivada o sin el rol desde la 2c, la cuenta unida no abre Administración.
func TestUnidaSinRol(t *testing.T) {
	i := de2c(t)
	reescribe2c(i, "gateway-users.json", func(m map[string]usuario2c) { u := m["ana"]; u.Role = "usuario"; m["ana"] = u })
	i.arranca()
	n := i.persona()
	i.entra(n, "ana", "clave-de-ana-2c", i.secret)
	if r := n.get("/administracion/"); r.StatusCode != http.StatusForbidden || !strings.Contains(r.texto, "/login?next=") {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	if v, problema, reparable := i.g.estadoCuentas(); v != "" || problema == "" || reparable {
		t.Fatalf("no lo dice: %q %q", v, problema)
	}
}

// ---- El fichero de cuentas ----

func TestFicheroDeCuentasAlArrancar(t *testing.T) {
	for _, c := range []struct {
		nombre, cuentas string // «-»: no está
		clave, roto     bool
	}{
		{"primera vez", "-", false, false},
		{"falta y está la clave", "-", true, true},
		{"no se entiende", "{roto", false, true},
		{"vacío", "", false, true},
		{"sin nada dentro", "{}", false, true},
		{"null", "null", false, true},
		{"a medias", `{"acc_aaaaaaaaaaaaaaaa":{"user":"ana"}}`, false, true},
	} {
		t.Run(c.nombre, func(t *testing.T) {
			i := de2c(t)
			i.conCodigo("luis")
			if c.cuentas == "-" {
				os.Remove(i.fichero("gateway-accounts.json"))
			} else {
				os.WriteFile(i.fichero("gateway-accounts.json"), []byte(c.cuentas), 0o600)
			}
			if !c.clave {
				os.Remove(filepath.Join(i.srv, "env", claveCuentas))
			}
			i.arranca()
			if _, err := i.g.cuentas.lee(); errors.Is(err, errCuentasRotas) != c.roto {
				t.Fatalf("roto: %v", err)
			}
			if !c.roto {
				return
			}
			if b, err := os.ReadFile(i.fichero("gateway-accounts.json")); c.cuentas == "-" && err == nil || c.cuentas != "-" && string(b) != c.cuentas {
				t.Error("se rehace solo: quitaría los códigos sin decirlo")
			}
			i.comprobarRotas()
		})
	}
}

// comprobarRotas: lo que se puede y lo que no con las cuentas rotas, y cómo se arregla.
func (i *instalacion) comprobarRotas() {
	t := i.t
	t.Helper()
	i.g.repaso(i.reloj.now())
	i.g.repaso(i.reloj.now())
	n := 0
	for _, e := range i.eventos() {
		if e == "cuentas_rotas" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("cuentas_rotas se apunta %d veces", n)
	}
	ana := i.persona()
	ana.galleta[appCookie] = "galleta-ana"
	if r := ana.get("/hola/x"); r.StatusCode != http.StatusOK {
		t.Errorf("lo abierto deja de abrir sus apps: %d", r.StatusCode)
	}
	if r := ana.get("/"); r.StatusCode != http.StatusOK {
		t.Errorf("inicio: %d", r.StatusCode)
	}
	if r := ana.get("/administracion/"); r.StatusCode != http.StatusForbidden {
		t.Errorf("Administración con las cuentas rotas: %d", r.StatusCode)
	}
	// Una página _… no contesta 5xx a un GET: Libros instalada la cambiaría por la suya.
	ana.quiere(ana.get("/_cuenta/clave"), http.StatusSeeOther, "/_confirmar?next=%2F_cuenta%2Fclave")
	if r := ana.get("/_confirmar?next=%2F_cuenta%2Fclave"); r.StatusCode != http.StatusForbidden || !strings.Contains(r.texto, "reparación") {
		t.Errorf("confirmar: %d", r.StatusCode)
	}
	if r := ana.envia("/_cuenta", "/_cuenta", url.Values{"action": {"password"}, "current": {"clave-de-ana-2c"}, "new": {"nueva-clave-larga"}, "repeat": {"nueva-clave-larga"}}); r.StatusCode != http.StatusForbidden {
		t.Errorf("cambiar la contraseña: %d", r.StatusCode)
	}
	// Nadie entra: no se sabe quién tiene código.
	otro := i.persona()
	if r := otro.post("/_login", url.Values{"username": {"luis"}, "password": {"clave-de-luis-2c"}}); r.StatusCode != http.StatusServiceUnavailable || !strings.Contains(r.texto, "necesitan una reparación") {
		t.Errorf("entrar: %d %s", r.StatusCode, r.texto)
	}
	// /login no depende del fichero. El código de ahora ya se pudo usar: vale el siguiente.
	p := i.persona()
	if r := p.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {totpCode(i.secret, pasoDe(i.reloj.now()))}}); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("vale un código que ya se pudo usar: %d", r.StatusCode)
	}
	p.quiere(p.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	i.seguridadDice("Las cuentas necesitan una reparación", true)

	sin, err := i.g.reparaCuentas()
	if err != nil || strings.Join(sin, ",") != "eva,luis" {
		t.Fatalf("reparar: %v %v", sin, err)
	}
	if v, problema, _ := i.g.estadoCuentas(); v != "ana" || problema != "" {
		t.Errorf("tras reparar: %q %q", v, problema)
	}
	if _, err := i.g.reparaCuentas(); !errors.Is(err, errSanas) {
		t.Errorf("repara lo que está bien: %v", err)
	}
	if !slices.Contains(i.eventos(), "cuentas_reparadas") {
		t.Error("no queda apuntado")
	}
	i.entra(otro, "luis", "clave-de-luis-2c", nil)
	i.entra(i.persona(), "ana", "clave-de-ana-2c", i.secret)
}

// seguridadDice: Administración cuenta qué pasa, y solo ofrece «Reparar» si lo arregla.
func (i *instalacion) seguridadDice(que string, repara bool) {
	i.t.Helper()
	p := i.persona()
	p.quiere(p.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	texto := p.get("/panel/frag/security").texto
	if !strings.Contains(texto, que) || strings.Contains(texto, `value="reparar"`) != repara || strings.Contains(texto, "aparta el fichero") != repara {
		i.t.Errorf("Seguridad, con «%s» (reparar: %v): %.900s", que, repara, texto)
	}
}

// Se estropea con la pasarela en marcha: lo mismo.
func TestCuentasRotasEnMarcha(t *testing.T) {
	i := de2c(t)
	os.WriteFile(i.fichero("gateway-accounts.json"), []byte("{"), 0o600)
	i.comprobarRotas()
}

func TestClaveDeCuentasPerdida(t *testing.T) {
	i := de2c(t)
	secreto, codes := i.conCodigo("luis")
	os.Remove(filepath.Join(i.srv, "env", claveCuentas))
	i.arranca()
	i.seguridadDice(claveCuentas, false)
	// A la unida no le afecta.
	i.entra(i.persona(), "ana", "clave-de-ana-2c", i.secret)
	// Luis no puede con la app de códigos, pero sí con uno de recuperación.
	n := i.persona()
	n.post("/_login", url.Values{"username": {"luis"}, "password": {"clave-de-luis-2c"}})
	if r := n.post("/_codigo", url.Values{"code": {i.codigo(secreto)}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("código: %d", r.StatusCode)
	}
	n.quiere(n.post("/_codigo", url.Values{"code": {codes[0]}}), http.StatusSeeOther, "/")
	// No se crea otra clave mientras haya algo cifrado con la perdida.
	id, _ := i.cuenta("ana")
	if _, err := i.g.cuentas.ponFactor(id, newTOTPSecret(), 1, nil, ahora2c); err == nil {
		t.Error("crea otra clave encima de la perdida")
	}
	if _, err := os.Stat(filepath.Join(i.srv, "env", claveCuentas)); err == nil {
		t.Error("hay una clave nueva")
	}
	if err := i.g.quitaCodigo("luis"); err != nil {
		t.Fatal(err)
	}
	i.entra(i.persona(), "luis", "clave-de-luis-2c", nil)
}

// Sin gateway-users.json, o con él estropeado, no entra nadie en las apps, pero no se
// cierra ninguna sesión ni se da ninguna cuenta por borrada: al volver, todo sigue.
func TestUsuariosIlegibles(t *testing.T) {
	for nombre, rompe := range map[string]func(string){
		"roto":      func(p string) { os.WriteFile(p, []byte("{"), 0o600) },
		"no está":   func(p string) { os.Remove(p) },
		"en marcha": func(p string) { os.WriteFile(p, []byte("nada"), 0o600) },
	} {
		t.Run(nombre, func(t *testing.T) {
			i := de2c(t)
			bien, cuentas := i.lee("gateway-users.json"), i.lee("gateway-accounts.json")
			sesiones := len(lee2c[sesion2c](i, "gateway-app-sessions.json"))
			rompe(i.fichero("gateway-users.json"))
			if nombre != "en marcha" {
				i.arranca()
			}
			i.g.repaso(i.reloj.now())
			n := i.persona()
			n.galleta[appCookie] = "galleta-ana"
			if r := n.get("/hola/x"); r.StatusCode == http.StatusOK {
				t.Error("abre una app sin saber de quién es la cuenta")
			}
			p := i.persona()
			p.quiere(p.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
			i.seguridadDice("state/gateway-users.json", false)
			i.g.repaso(i.reloj.now())
			if len(lee2c[sesion2c](i, "gateway-app-sessions.json")) != sesiones {
				t.Error("se cierran sesiones")
			}
			var a, b map[string]cuenta
			json.Unmarshal([]byte(cuentas), &a)
			json.Unmarshal([]byte(i.lee("gateway-accounts.json")), &b)
			for id := range a {
				if id != clavePanel && !b[id].Deleted.IsZero() {
					t.Errorf("da por borrada a %s", b[id].User)
				}
			}
			os.WriteFile(i.fichero("gateway-users.json"), []byte(bien), 0o600)
			if r := n.get("/hola/x"); r.StatusCode != http.StatusOK {
				t.Errorf("al volver el fichero: %d", r.StatusCode)
			}
		})
	}
}

// Rotas las cuentas y sin gateway-users.json, repararlas las rehacía para nadie: al volver
// los usuarios, todos con otro id, sin código y sin quien abra Administración.
func TestRepararSinUsuarios(t *testing.T) {
	i := de2c(t)
	i.conCodigo("luis")
	bien := i.lee("gateway-users.json")
	os.Remove(i.fichero("gateway-users.json"))
	os.WriteFile(i.fichero("gateway-accounts.json"), []byte("{mal"), 0o600)
	i.arranca()
	i.persona().post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}) // el primero no vale con las cuentas rotas
	i.seguridadDice("state/gateway-users.json", false)
	if sin, err := i.g.reparaCuentas(); !errors.Is(err, errSinUsuarios) {
		t.Fatalf("repara: %v %v", sin, err)
	}
	if out, err := i.orden("reparar"); !errors.Is(err, errSinUsuarios) {
		t.Fatalf("por consola: %q %v", out, err)
	}
	if i.lee("gateway-accounts.json") != "{mal" {
		t.Fatal("ha tocado el fichero")
	}
	os.WriteFile(i.fichero("gateway-users.json"), []byte(bien), 0o600)
	i.seguridadDice("Las cuentas necesitan una reparación", true)
	if sin, err := i.g.reparaCuentas(); err != nil || strings.Join(sin, ",") != "eva,luis" {
		t.Fatalf("con los usuarios de vuelta: %v %v", sin, err)
	}
	if v, problema, _ := i.g.estadoCuentas(); v != "ana" || problema != "" {
		t.Fatalf("%q %q", v, problema)
	}
}

func TestSesionesRotas(t *testing.T) {
	i := de2c(t)
	os.WriteFile(i.fichero("gateway-app-sessions.json"), []byte("[1,"), 0o600)
	i.arranca()
	if !slices.Contains(i.eventos(), "sesiones_rotas") {
		t.Error("no lo dice")
	}
	if m, _ := filepath.Glob(i.fichero("gateway-app-sessions.json.roto-*")); len(m) != 1 {
		t.Errorf("no queda apartado: %v", m)
	}
	i.entra(i.persona(), "luis", "clave-de-luis-2c", nil)
	lee2c[sesion2c](i, "gateway-app-sessions.json") // y la 2c puede arrancar
}

// El repaso quita del fichero lo que aquí no vale: la 2c no lo mira y reviviría.
func TestRepasoQuitaSesiones(t *testing.T) {
	i := de2c(t)
	hay := func() (out []string) {
		for _, s := range lee2c[sesion2c](i, "gateway-app-sessions.json") {
			out = append(out, s.User)
		}
		slices.Sort(out)
		return out
	}
	if got := hay(); strings.Join(got, ",") != "ana,luis" {
		t.Fatalf("la de Eva, desactivada: %v", got)
	}
	// Contraseña cambiada por consola, con la pasarela en marcha.
	if err := (&userStore{path: i.fichero("gateway-users.json")}).ponHash("luis", hashPassword("por-la-consola")); err != nil {
		t.Fatal(err)
	}
	n := i.persona()
	n.galleta[appCookie] = "galleta-luis"
	if r := n.get("/hola/x"); r.StatusCode == http.StatusOK {
		t.Fatal("abre con la contraseña de antes")
	}
	// Nunca por la fecha: un reloj adelantado se las llevaría todas.
	i.g.repaso(i.reloj.now().Add(1000 * dia))
	if got := hay(); strings.Join(got, ",") != "ana" {
		t.Fatalf("tras el repaso: %v", got)
	}
}

// ---- Escrituras que fallan ----

// Con el disco lleno se puede entrar, que es como se hace sitio, y nada se da por hecho.
func TestDiscoLleno(t *testing.T) {
	i := de2c(t)
	_, codes := i.conCodigo("luis")
	guardaCon(t, func(string, []byte) error { return errors.New("sin espacio") })
	ana := i.persona()
	i.entra(ana, "ana", "clave-de-ana-2c", i.secret)
	ana.quiere(ana.get("/administracion/"), http.StatusOK, "")
	usado := totpCode(i.secret, pasoDe(i.reloj.now()))
	otro := i.persona()
	otro.post("/_login", url.Values{"username": {"ana"}, "password": {"clave-de-ana-2c"}})
	if r := otro.post("/_codigo", url.Values{"code": {usado}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("un código usado vale otra vez: %d", r.StatusCode)
	}
	// Uno de recuperación no se puede gastar, así que no vale.
	luis := i.persona()
	luis.post("/_login", url.Values{"username": {"luis"}, "password": {"clave-de-luis-2c"}})
	if r := luis.post("/_codigo", url.Values{"code": {codes[0]}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("recuperación sin poder gastarlo: %d", r.StatusCode)
	}
	p := i.persona()
	if r := p.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {"mnop-qrst"}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("recuperación de Administración sin poder gastarlo: %d", r.StatusCode)
	}
	clave := url.Values{"action": {"password"}, "current": {"clave-de-ana-2c"}, "new": {"nueva-clave-larga"}, "repeat": {"nueva-clave-larga"}}
	if r := ana.envia("/_cuenta/clave", "/_cuenta", clave); r.StatusCode != http.StatusInternalServerError || !strings.Contains(r.texto, "No ha cambiado nada") {
		t.Fatalf("cambiar la contraseña: %d", r.StatusCode)
	}
	if r := ana.envia("/_cuenta", "/_cuenta", url.Values{"action": {"logout-others"}}); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "No se ha podido guardar") {
		t.Fatalf("cerrar las demás: %d", r.StatusCode)
	}
	// Al haber sitio, el repaso guarda la sesión y el último código.
	guardaCon(t, statefile.Write)
	i.g.repaso(i.reloj.now())
	i.arranca()
	ana.base, otro.base = i.gw.URL, i.gw.URL
	ana.quiere(ana.get("/administracion/"), http.StatusOK, "")
	if r := otro.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {usado}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("el código usado vale tras reiniciar: %d", r.StatusCode)
	}
}

// La primera vez sin poder escribir: se trabaja en memoria y se guarda en cuanto se puede.
func TestPrimeraVezSinPoderEscribir(t *testing.T) {
	i := de2c(t)
	os.Remove(i.fichero("gateway-accounts.json"))
	guardaCon(t, func(string, []byte) error { return errors.New("sin espacio") })
	i.arranca()
	id, c := i.cuenta("ana")
	if !c.Panel {
		t.Fatal("sin unir")
	}
	n := i.persona()
	i.entra(n, "ana", "clave-de-ana-2c", i.secret)
	n.quiere(n.get("/administracion/"), http.StatusOK, "")
	guardaCon(t, statefile.Write)
	i.g.repaso(i.reloj.now())
	i.arranca()
	if id2, c := i.cuenta("ana"); id2 != id || !c.Panel {
		t.Fatalf("el id cambia al guardarlo: %q %q", id, id2)
	}
}

// Un corte entre dos escrituras. Cambiar el código de la unida son varias: se corta en
// cada una y se arranca con lo que haya quedado.
func TestCorteAlCambiarElCodigo(t *testing.T) {
	for corte := range 4 {
		i := de2c(t)
		viejos, _ := i.g.recovery.generate(2)
		n := 0
		guardaCon(t, func(path string, b []byte) error {
			if n++; n > corte {
				return errors.New("corte")
			}
			return statefile.Write(path, b)
		})
		txt := newTOTPSecret()
		b, _ := leeSecreto(txt)
		nuevo := totpCode(b, pasoDe(i.reloj.now()))
		id, _, _ := ponFactorPanel(i.g.cuentas, i.g.recovery, txt, b, pasoDe(i.reloj.now()))
		guardaCon(t, statefile.Write)
		i.arranca()
		if (id != "") != (corte > 0) || (i.g.cuentas.panel.actual().id == idFactor(b)) != (corte > 0) {
			t.Fatalf("corte %d: dice que ha cambiado: %q", corte, id)
		}
		i.entra(i.persona(), "ana", "clave-de-ana-2c", i.secret) // con el que haya
		if corte > 1 && i.g.cuentas.gasta(clavePanel, i.g.cuentas.panel.actual(), nuevo, i.reloj.now()) {
			t.Errorf("corte %d: el código con el que se comprobó vale otra vez", corte)
		}
		if corte < 3 && !i.g.recovery.use(viejos[0]) {
			t.Errorf("corte %d: ni los códigos de antes", corte)
		}
	}
}
