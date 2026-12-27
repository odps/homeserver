package gateway

import (
	"bytes"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	reManual  = regexp.MustCompile(`id="clave">([A-Z2-7 ]+)<`)
	reAlta    = regexp.MustCompile(`name="alta" value="([^"]+)"`)
	reCodigos = regexp.MustCompile(`<li>([a-z2-7]{4}(?:-[a-z2-7]{4}){3})</li>`)
)

// activa pone o cambia el código desde Mi cuenta y da su secreto y los de recuperación.
func (i *instalacion) activa(n *persona, clave string) (secreto []byte, codes []string) {
	i.t.Helper()
	r := n.envia("/_cuenta/codigo", "/_cuenta", url.Values{"action": {"factor-start"}, "current": {clave}})
	m := reManual.FindStringSubmatch(r.texto)
	if r.StatusCode != http.StatusOK || m == nil || !strings.Contains(r.texto, "data:image/png;base64,") {
		i.t.Fatalf("empezar: %d %.900s", r.StatusCode, r.texto)
	}
	secreto, err := leeSecreto(strings.ReplaceAll(m[1], " ", ""))
	if err != nil {
		i.t.Fatal(err)
	}
	csrf, alta := reCSRF.FindStringSubmatch(r.texto)[1], reAlta.FindStringSubmatch(r.texto)[1]
	if r = n.post("/_cuenta", url.Values{"action": {"factor-confirm"}, "csrf": {csrf}, "alta": {alta}, "code": {"000000"}}); r.StatusCode != http.StatusUnauthorized || !strings.Contains(r.texto, m[1]) {
		i.t.Fatalf("con el código mal: %d", r.StatusCode)
	}
	if r = n.post("/_cuenta", url.Values{"action": {"factor-confirm"}, "csrf": {csrf}, "alta": {alta}, "code": {i.codigo(secreto)}}); r.StatusCode != http.StatusOK {
		i.t.Fatalf("comprobar: %d %.900s", r.StatusCode, r.texto)
	}
	for _, c := range reCodigos.FindAllStringSubmatch(r.texto, -1) {
		codes = append(codes, c[1])
	}
	if len(codes) != nCodigos {
		i.t.Fatalf("%d códigos de recuperación", len(codes))
	}
	return secreto, codes
}

func (i *instalacion) abre(galleta string) bool {
	n := i.persona()
	n.galleta[appCookie] = galleta
	return n.get("/hola/x").StatusCode == http.StatusOK
}

func TestActivarCambiarYQuitar(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	i.entra(n, "luis", "clave-de-luis-2c", nil)
	if r := n.envia("/_cuenta/codigo", "/_cuenta", url.Values{"action": {"factor-start"}, "current": {"mala"}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sin la contraseña: %d", r.StatusCode)
	}
	if r := n.envia("/_cuenta", "/_cuenta", url.Values{"action": {"factor-confirm"}, "code": {"123456"}}); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("comprobar sin empezar: %d", r.StatusCode)
	}
	antes := n.galleta[appCookie]
	s1, codes := i.activa(n, "clave-de-luis-2c")
	if i.abre("galleta-luis") || i.abre(antes) {
		t.Fatal("al activar no se cierran las demás")
	}
	if n.quiere(n.get("/_cuenta/clave"), http.StatusOK, ""); n.galleta[appCookie] == antes {
		t.Fatal("la misma cookie")
	}
	// Ni el secreto ni los códigos quedan en claro en ningún fichero.
	filepath.WalkDir(i.srv, func(p string, d os.DirEntry, err error) error {
		b, _ := os.ReadFile(p)
		if bytes.Contains(b, []byte(b32.EncodeToString(s1))) || bytes.Contains(b, []byte(codes[0])) {
			t.Errorf("en claro en %s", p)
		}
		return nil
	})
	// El código con el que se comprobó ya está usado.
	id, _ := i.cuenta("luis")
	if i.g.cuentas.gasta(id, factor{i.cuentaDe(id).Factor.ID, s1}, totpCode(s1, pasoDe(i.reloj.now())), i.reloj.now()) {
		t.Fatal("vale dos veces")
	}
	i.entra(i.persona(), "luis", "clave-de-luis-2c", s1)

	// Cambiarlo pide un código reciente. Las contraseñas no se repiten en la página de
	// confirmar: se vuelve al formulario, vacío.
	csrf := reCSRF.FindStringSubmatch(n.get("/_cuenta/codigo").texto)[1]
	i.reloj.pasa(codigoReciente + time.Minute)
	for accion, pagina := range paginaDe {
		if strings.HasPrefix(accion, "logout-") {
			continue // cerrar sesiones solo pide que esté completa
		}
		r := n.post("/_cuenta", url.Values{"csrf": {csrf}, "action": {accion}, "current": {"clave-de-luis-2c"}, "new": {"x"}})
		if n.quiere(r, http.StatusSeeOther, "/_confirmar?next="+url.QueryEscape(pagina)); strings.Contains(r.texto, "clave-de-luis") {
			t.Fatal("la contraseña sale en la página")
		}
	}
	if _, c := i.cuenta("luis"); c.Factor == nil {
		t.Fatal("se ha quitado sin código")
	}
	i.entra(n, "luis", "clave-de-luis-2c", s1)
	s2, _ := i.activa(n, "clave-de-luis-2c")
	otro := i.persona()
	otro.post("/_login", url.Values{"username": {"luis"}, "password": {"clave-de-luis-2c"}})
	for _, malo := range []string{i.codigo(s1), codes[1]} {
		if r := otro.post("/_codigo", url.Values{"code": {malo}}); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("vale lo del código de antes: %d", r.StatusCode)
		}
	}
	otro.quiere(otro.post("/_codigo", url.Values{"code": {i.codigo(s2)}}), http.StatusSeeOther, "/")

	// Códigos nuevos: los de antes dejan de valer.
	r := n.envia("/_cuenta/codigos", "/_cuenta", url.Values{"action": {"recovery-new"}})
	nuevos := reCodigos.FindAllStringSubmatch(r.texto, -1)
	if len(nuevos) != nCodigos {
		t.Fatalf("%d códigos nuevos", len(nuevos))
	}
	if h := i.cuentaDe(id).Recovery; !slices.Contains(h, hashRecovery(nuevos[0][1])) || len(h) != nCodigos {
		t.Fatal("no son los guardados")
	}

	if r := n.envia("/_cuenta/codigo", "/_cuenta", url.Values{"action": {"factor-remove"}, "current": {"mala"}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("quitar sin la contraseña: %d", r.StatusCode)
	}
	if r := n.envia("/_cuenta/codigo", "/_cuenta", url.Values{"action": {"factor-remove"}, "current": {"clave-de-luis-2c"}}); r.StatusCode != http.StatusOK {
		t.Fatalf("quitar: %d", r.StatusCode)
	}
	if c := i.cuentaDe(id); c.Factor != nil || c.Recovery != nil || c.LastStep != 0 {
		t.Fatalf("queda algo: %+v", c)
	}
	if n.get("/hola/x").StatusCode != http.StatusOK || otro.get("/hola/x").StatusCode == http.StatusOK {
		t.Fatal("se queda esta sesión y se cierran las demás")
	}
	for _, e := range []string{"codigo_activado", "codigo_cambiado", "codigos_nuevos", "codigo_quitado"} {
		if !slices.Contains(i.eventos(), e) {
			t.Errorf("sin apuntar %s", e)
		}
	}
}

// Hacer códigos no pide la contraseña: sin freno, una sesión llenaría la auditoría con
// ellos, y con las confirmaciones que se hacen gastándolos.
func TestCodigosNuevosSinParar(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	i.entra(n, "luis", "clave-de-luis-2c", nil)
	secreto, _ := i.activa(n, "clave-de-luis-2c")
	pide := func(n *persona) contesta {
		return n.envia("/_cuenta/codigos", "/_cuenta", url.Values{"action": {"recovery-new"}})
	}
	var ultimo string
	for k := range 2 * maxCodigosNuevos {
		r := pide(n)
		if k < maxCodigosNuevos {
			n.quiere(r, http.StatusOK, "")
			ultimo = reCodigos.FindStringSubmatch(r.texto)[1]
		} else if r.StatusCode != http.StatusTooManyRequests || reCodigos.MatchString(r.texto) {
			t.Fatalf("la %d: %d", k+1, r.StatusCode)
		}
	}
	hechos := 0
	for _, e := range i.eventos() {
		if e == "codigos_nuevos" {
			hechos++
		}
	}
	if hechos != maxCodigosNuevos {
		t.Fatalf("se apuntan %d", hechos)
	}
	// Lo que no se hace no estropea los que ya se tienen, ni frena a otra sesión suya.
	if _, c := i.cuenta("luis"); !slices.Contains(c.Recovery, hashRecovery(ultimo)) {
		t.Fatal("los últimos que se enseñaron no valen")
	}
	otra := i.persona()
	i.entra(otra, "luis", "clave-de-luis-2c", secreto)
	otra.quiere(pide(otra), http.StatusOK, "")
	// Y a esta se le pasa.
	i.reloj.pasa(loginWindow)
	n.quiere(n.envia("/_confirmar", "/_confirmar", url.Values{"code": {i.codigo(secreto)}, "next": {"/_cuenta/codigos"}}), http.StatusSeeOther, "/_cuenta/codigos")
	n.quiere(pide(n), http.StatusOK, "")
}

// Los diez minutos para comprobar un código nuevo.
func TestAltaDeCodigoCaduca(t *testing.T) {
	p, now := newPasos(), time.Now()
	resguardo := p.abreAlta("a", "s", now)
	if _, ok := p.miraAlta("b", resguardo, now); ok {
		t.Error("vale en otra sesión")
	}
	if _, ok := p.miraAlta("a", resguardo, now.Add(altaVida)); !ok {
		t.Error("caduca antes")
	}
	if _, ok := p.miraAlta("a", resguardo, now.Add(altaVida+time.Second)); ok {
		t.Error("no caduca")
	}
}

// Quien tenga la cookie robada mientras se activa el código no puede hacer que se lo
// enseñen, ni acabar de activarlo.
func TestAltaDeCodigoConLaCookieRobada(t *testing.T) {
	i := de2c(t)
	n, ladron := i.persona(), i.persona()
	i.entra(n, "luis", "clave-de-luis-2c", nil)
	r := n.envia("/_cuenta/codigo", "/_cuenta", url.Values{"action": {"factor-start"}, "current": {"clave-de-luis-2c"}})
	clave, alta := reManual.FindStringSubmatch(r.texto)[1], reAlta.FindStringSubmatch(r.texto)[1]
	secreto, _ := leeSecreto(strings.ReplaceAll(clave, " ", ""))
	ladron.galleta[appCookie] = n.galleta[appCookie]
	for _, resguardo := range []string{"", "x"} {
		for _, code := range []string{"000000", i.codigo(secreto)} {
			r := ladron.envia("/_cuenta", "/_cuenta", url.Values{"action": {"factor-confirm"}, "alta": {resguardo}, "code": {code}})
			if r.StatusCode != http.StatusBadRequest || strings.Contains(r.texto, clave) || strings.Contains(r.texto, "data:image/png") || !strings.Contains(r.texto, "empieza otra vez") {
				t.Fatalf("%q, %s: %d", resguardo, code, r.StatusCode)
			}
		}
	}
	if _, c := i.cuenta("luis"); c.Factor != nil {
		t.Fatal("lo activa otro")
	}
	// Y a su dueño no se lo estropea.
	n.quiere(n.envia("/_cuenta", "/_cuenta", url.Values{"action": {"factor-confirm"}, "alta": {alta}, "code": {i.codigo(secreto)}}), http.StatusOK, "")
	if ladron.get("/hola/x").StatusCode == http.StatusOK {
		t.Error("la cookie robada sigue abriendo sus apps")
	}
}

// El código de la cuenta que abre Administración: se cambia aquí, no se quita, y es el
// mismo de /login y de la 2c.
func TestCodigoDeLaUnida(t *testing.T) {
	i := de2c(t)
	ana, panel := i.persona(), i.persona()
	i.entra(ana, "ana", "clave-de-ana-2c", i.secret)
	panel.quiere(panel.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	if r := ana.envia("/_cuenta/codigo", "/_cuenta", url.Values{"action": {"factor-remove"}, "current": {"clave-de-ana-2c"}}); r.StatusCode != http.StatusConflict || !strings.Contains(r.texto, "Protege Administración") {
		t.Fatalf("quitarlo: %d", r.StatusCode)
	}
	env := filepath.Join(i.srv, "env", "gateway.env")
	antes, _ := os.ReadFile(env)
	secreto, codes := i.activa(ana, "clave-de-ana-2c")
	b, _ := os.ReadFile(env)
	if valorEnv(b, claveTOTP) != b32.EncodeToString(secreto) || valorEnv(b, "GATEWAY_PASSWORD_HASH") != valorEnv(antes, "GATEWAY_PASSWORD_HASH") {
		t.Fatalf("gateway.env: %s", b)
	}
	if _, c := i.cuenta("ana"); c.Factor != nil || c.Recovery != nil {
		t.Fatal("hay dos fuentes")
	}
	ana.quiere(ana.get("/administracion/"), http.StatusOK, "")
	if r := panel.get("/administracion/"); r.StatusCode == http.StatusOK || !strings.Contains(r.va(), "/_login") {
		t.Fatalf("la del panel sigue abierta: %d %s", r.StatusCode, r.va())
	}
	if r := panel.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {codes[0]}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("/login con un código de recuperación nuevo: %d", r.StatusCode)
	}
	if i.g.recovery.use("abcd-efgh") {
		t.Fatal("valen los códigos de antes")
	}
	i.arranca()
	i.entra(i.persona(), "ana", "clave-de-ana-2c", secreto)
}

func TestCambiarLaContrasena(t *testing.T) {
	i := de2c(t)
	ana, otra, panel := i.persona(), i.persona(), i.persona()
	i.entra(otra, "ana", "clave-de-ana-2c", i.secret)
	panel.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}})
	i.entra(ana, "ana", "clave-de-ana-2c", i.secret)
	cambia := func(n *persona, actual, nueva, repite string) contesta {
		return n.envia("/_cuenta/clave", "/_cuenta", url.Values{"action": {"password"}, "current": {actual}, "new": {nueva}, "repeat": {repite}})
	}
	for _, c := range []struct {
		actual, nueva, repite string
		status                int
	}{
		{"mala", "nueva-clave-larga", "nueva-clave-larga", http.StatusUnauthorized},
		{"clave-de-ana-2c", "nueva-clave-larga", "otra-clave-larga", http.StatusBadRequest},
		{"clave-de-ana-2c", "once-letras", "once-letras", http.StatusBadRequest}, // la que abre Administración: 12
	} {
		if r := cambia(ana, c.actual, c.nueva, c.repite); r.StatusCode != c.status || strings.Contains(r.texto, c.nueva) {
			t.Fatalf("%+v: %d", c, r.StatusCode)
		}
	}
	if otra.get("/hola/x").StatusCode != http.StatusOK {
		t.Fatal("un intento fallido cierra sesiones")
	}
	if r := cambia(ana, "clave-de-ana-2c", "nueva-clave-larga", "nueva-clave-larga"); r.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	ana.quiere(ana.get("/administracion/"), http.StatusOK, "")
	if otra.get("/hola/x").StatusCode == http.StatusOK || panel.get("/administracion/").StatusCode == http.StatusOK {
		t.Fatal("siguen abiertas las demás, o la del panel")
	}
	suya, _ := i.g.appSessions.get(ana.galleta[appCookie], "", i.reloj.now())
	for _, s := range lee2c[sesion2c](i, "gateway-app-sessions.json") {
		if s.User == "ana" && s.ID != suya.ID {
			t.Error("las demás siguen en el fichero, y la 2c las abriría")
		}
	}
	// Las demás cuentas, 10.
	luis := i.persona()
	i.entra(luis, "luis", "clave-de-luis-2c", nil)
	if r := cambia(luis, "clave-de-luis-2c", "once-letras", "once-letras"); r.StatusCode != http.StatusOK {
		t.Fatalf("Luis: %d", r.StatusCode)
	}
	if r := cambia(luis, "once-letras", "nueve-let", "nueve-let"); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("nueve letras: %d", r.StatusCode)
	}
}

func TestCerrarSesiones(t *testing.T) {
	i := de2c(t)
	ana, luis := i.persona(), i.persona()
	i.entra(ana, "ana", "clave-de-ana-2c", i.secret)
	i.entra(luis, "luis", "clave-de-luis-2c", nil)
	una := func(n *persona, id string) int {
		return n.envia("/_cuenta", "/_cuenta", url.Values{"action": {"logout-one"}, "id": {id}}).StatusCode
	}
	deAna, _ := i.g.appSessions.get(ana.galleta[appCookie], "", i.reloj.now())
	delPanel := i.g.sessions.list(i.reloj.now())[0]
	for _, id := range []string{deAna.ID, delPanel.ID, ""} {
		if st := una(luis, id); st != http.StatusNotFound {
			t.Errorf("Luis cierra la sesión %q: %d", id, st)
		}
	}
	if !i.abre(ana.galleta[appCookie]) || len(i.g.sessions.list(i.reloj.now())) != 1 {
		t.Fatal("Luis ha cerrado una que no es suya")
	}
	if ids := i.g.sesionesDe(i.visitaDe(luis)); len(ids) != 2 {
		t.Errorf("Luis ve %d sesiones", len(ids))
	}
	// Ana sí ve y cierra la del panel, y la suya de antes.
	if ids := i.g.sesionesDe(i.visitaDe(ana)); len(ids) != 3 {
		t.Errorf("Ana ve %d sesiones", len(ids))
	}
	if st := una(ana, delPanel.ID); st != http.StatusOK || len(i.g.sessions.list(i.reloj.now())) != 0 {
		t.Errorf("Ana no cierra la del panel: %d", st)
	}
	if r := ana.envia("/_cuenta", "/_cuenta", url.Values{"action": {"logout-others"}}); r.StatusCode != http.StatusOK || i.abre("galleta-ana") || !i.abre(ana.galleta[appCookie]) {
		t.Errorf("cerrar las demás: %d", r.StatusCode)
	}
	ana.quiere(ana.envia("/_cuenta", "/_cuenta", url.Values{"action": {"logout-all"}}), http.StatusSeeOther, "/_login")
	if len(i.g.sesionesDe(visita{Ses: deAna, quien: quien{User: "ana"}})) != 0 {
		t.Error("cerrar todas deja alguna")
	}
	// A medias no se ven ni se cierran.
	i.conCodigo("luis")
	id, _ := i.cuenta("luis")
	medias := i.persona()
	medias.galleta[appCookie], _, _ = i.g.appSessions.abre(session{User: "luis", Cred: i.credDe("luis"), Fac: i.cuentaDe(id).Factor.ID, AMR: amrPwd}, i.reloj.now())
	medias.quiere(medias.envia("/_cuenta", "/_cuenta", url.Values{"action": {"logout-others"}}), http.StatusSeeOther, "/_confirmar?next=%2F_cuenta")
}

func TestNombreDesdeMiCuenta(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	n.galleta[appCookie] = "galleta-luis"
	if r := n.envia("/_cuenta", "/_cuenta", url.Values{"action": {"name"}, "name": {"  Luis   Pérez "}}); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "Luis Pérez") {
		t.Fatalf("%d", r.StatusCode)
	}
	if r := n.envia("/_cuenta", "/_cuenta", url.Values{"action": {"name"}, "name": {strings.Repeat("a", 61)}}); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("largo: %d", r.StatusCode)
	}
	if u, _ := i.g.users.get("luis"); u.Name != "Luis Pérez" {
		t.Fatalf("%q", u.Name)
	}
}

// ---- Administración sobre las cuentas ----

func TestAdministrarCuentas(t *testing.T) {
	i := de2c(t)
	g := i.g
	desactiva := func(u *appUser) error { u.Disabled = true; return nil }
	baja := func(u *appUser) error { u.Role = "usuario"; return nil }
	for _, f := range []func(*appUser) error{desactiva, baja} {
		if err := g.cambiaCuenta("ana", f); err != errVinculada {
			t.Errorf("cierra Administración: %v", err)
		}
	}
	if err := g.bajaCuenta("ana"); err != errVinculada {
		t.Errorf("borra la que la abre: %v", err)
	}
	if u, ok := g.users.get("ana"); !ok || u.Disabled || u.Role != "admin" {
		t.Fatalf("%+v", u)
	}
	if err := g.cambiaCuenta("ana", func(u *appUser) error { u.Name = "Ana B."; return nil }); err != nil {
		t.Errorf("lo demás sí se puede: %v", err)
	}

	// Desactivar cierra; contraseña nueva, también, y con la unida las del panel.
	secreto, _ := i.conCodigo("luis")
	luis := i.persona()
	i.entra(luis, "luis", "clave-de-luis-2c", secreto)
	clave, err := g.claveNueva("luis")
	if err != nil || luis.get("/hola/x").StatusCode == http.StatusOK {
		t.Fatalf("contraseña nueva: %v", err)
	}
	i.entra(luis, "luis", clave, secreto)
	if _, err := g.claveNueva("ana"); err != nil || len(g.sessions.list(i.reloj.now())) != 0 {
		t.Fatalf("las del panel siguen: %v", err)
	}
	if err := g.quitaCodigo("ana"); err == nil {
		t.Error("quita el código de Administración")
	}
	if err := g.quitaCodigo("luis"); err != nil || luis.get("/hola/x").StatusCode == http.StatusOK {
		t.Errorf("quitar el código de Luis: %v", err)
	}
	if err := g.quitaCodigo("luis"); err == nil {
		t.Error("quita uno que no hay")
	}

	// Borrar se lleva sus tokens, y el nombre no lo estrena otro sin querer.
	id, _ := i.cuenta("luis")
	i.entra(luis, "luis", clave, nil)
	if err := g.bajaCuenta("luis"); err != nil {
		t.Fatal(err)
	}
	if luis.get("/hola/x").StatusCode == http.StatusOK {
		t.Error("sigue dentro")
	}
	if m, _ := g.tokens.list(); len(m) != 1 || m["servicio"].Hash == "" {
		t.Errorf("tokens: %v", m)
	}
	if _, err := g.altaCuenta("Luis", "Otro", []string{"hola"}, "usuario", false); err != errNombreUsado {
		t.Fatalf("hereda sus datos: %v", err)
	}
	if _, ok := g.users.get("luis"); ok {
		t.Fatal("creada a pesar de todo")
	}
	if _, err := g.altaCuenta("luis", "Luis", []string{"hola"}, "usuario", true); err != nil {
		t.Fatal(err)
	}
	if id2, c := i.cuenta("luis"); id2 != id || c.Factor != nil {
		t.Errorf("la misma persona recupera su id, sin código: %q %q", id, id2)
	}
	if _, err := g.altaCuenta("marta", "", nil, "usuario", false); err != nil {
		t.Fatal(err)
	}
	antes := i.lee("gateway-accounts.json")
	if g.repaso(i.reloj.now()); i.lee("gateway-accounts.json") != antes || slices.Contains(i.eventos(), "cuenta_recreada") {
		t.Error("el repaso no está de acuerdo con el alta")
	}
	// Borrada desde la 2c, y creada otra vez desde aquí antes del repaso.
	reescribe2c(i, "gateway-users.json", func(m map[string]usuario2c) { delete(m, "marta") })
	if _, err := g.altaCuenta("marta", "", nil, "usuario", false); err != errNombreUsado {
		t.Errorf("borrada en la 2c: %v", err)
	}
}
