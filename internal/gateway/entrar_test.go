package gateway

import (
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---- Entrar ----

func TestEntrarConCodigo(t *testing.T) {
	i := de2c(t)
	secreto, codes := i.conCodigo("luis")
	luis := url.Values{"username": {" Luis "}, "password": {"clave-de-luis-2c"}, "next": {"/hola/x?a=1"}}
	n := i.persona()
	n.quiere(n.post("/_login", luis), http.StatusSeeOther, "/_codigo")
	if n.galleta[appCookie] != "" {
		t.Fatal("abre una sesión solo con la contraseña")
	}
	if n.quiere(n.get("/hola/x"), http.StatusSeeOther, "/hola/_login?next=%2Fhola%2Fx"); n.galleta[pasoCookie] == "" {
		t.Fatal("sin cookie para el segundo paso")
	}
	if r := n.get("/_codigo"); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, `name="code"`) || !strings.Contains(r.texto, `autocomplete="one-time-code"`) {
		t.Fatalf("página del código: %d", r.StatusCode)
	}
	if r := n.get("/_codigo?con=recuperacion"); !strings.Contains(r.texto, "recuperación") {
		t.Fatal("no se puede dar uno de recuperación")
	}
	if r := n.post("/_codigo", url.Values{"code": {"000000"}}); r.StatusCode != http.StatusUnauthorized || !strings.Contains(r.texto, "En el servidor son las 10:00:00") {
		t.Fatalf("código malo: %d %s", r.StatusCode, r.texto)
	}
	n.quiere(n.post("/_codigo", url.Values{"code": {i.codigo(secreto)}}), http.StatusSeeOther, "/hola/x?a=1")
	if n.galleta[pasoCookie] != "" {
		t.Error("la cookie del primer paso se queda")
	}
	if r := n.get("/hola/x"); r.StatusCode != http.StatusOK || strings.Contains(r.texto, cookiesPropias) {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	n.quiere(n.get("/_login?next=/hola/"), http.StatusSeeOther, "/hola/")

	// Uno de recuperación, escrito como salga, y una sola vez.
	escrito := strings.ToUpper(strings.ReplaceAll(codes[0], "-", " "))
	otro := i.persona()
	otro.post("/_login", luis)
	otro.quiere(otro.post("/_codigo", url.Values{"code": {escrito}, "con": {"recuperacion"}}), http.StatusSeeOther, "/hola/x?a=1")
	otro = i.persona()
	otro.post("/_login", luis)
	if r := otro.post("/_codigo", url.Values{"code": {codes[0]}, "con": {"recuperacion"}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("un código de recuperación vale dos veces: %d", r.StatusCode)
	}
	// El de la unida se gasta igual, y en /login es el mismo.
	panel := url.Values{"password": {"panel-de-prueba-largo"}, "code": {"abcd-efgh"}}
	p := i.persona()
	p.quiere(p.post("/login", panel), http.StatusSeeOther, "/administracion/")
	ana := i.persona()
	ana.post("/_login", url.Values{"username": {"ana"}, "password": {"clave-de-ana-2c"}})
	if r := ana.post("/_codigo", url.Values{"code": {"abcd-efgh"}, "con": {"recuperacion"}}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("vale dos veces el de Administración: %d", r.StatusCode)
	}
	if c, _ := i.g.cuentaDe("luis"); c.Quedan != nCodigos-1 {
		t.Errorf("quedan %d", c.Quedan)
	}
}

// Exista o no la cuenta, y tenga o no código, con la contraseña mal se contesta lo mismo.
func TestEntrarNoDiceQuienExiste(t *testing.T) {
	i := de2c(t)
	i.conCodigo("luis")
	var textos []string
	for _, u := range []string{"luis", "nadie", "eva"} {
		r := i.persona().post("/_login", url.Values{"username": {u}, "password": {"mala"}})
		if r.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: %d", u, r.StatusCode)
		}
		textos = append(textos, strings.ReplaceAll(r.texto, `value="`+u+`"`, ""))
	}
	// Eva está desactivada: ni con la buena.
	r := i.persona().post("/_login", url.Values{"username": {"eva"}, "password": {"clave-de-eva-2c"}})
	textos = append(textos, strings.ReplaceAll(r.texto, `value="eva"`, ""))
	if slices.Sort(textos); textos[0] != textos[3] {
		t.Error("las respuestas no son iguales")
	}
}

// El segundo paso es de quien dio la contraseña, con esa contraseña, por ese puerto y
// durante cinco minutos.
func TestSegundoPasoQueYaNoVale(t *testing.T) {
	luis := url.Values{"username": {"luis"}, "password": {"clave-de-luis-2c"}, "next": {"/hola/"}}
	caducado := "/_login?caducado=1&next=%2F"
	for nombre, c := range map[string]struct {
		pasa func(*instalacion, *persona)
		va   string
	}{
		"sin cookie":       {func(_ *instalacion, n *persona) { clear(n.galleta) }, caducado},
		"cookie inventada": {func(_ *instalacion, n *persona) { n.galleta[pasoCookie] = "x" }, caducado},
		"tarde":            {func(i *instalacion, _ *persona) { i.reloj.pasa(pasoVida + time.Second) }, caducado},
		"otra contraseña":  {func(i *instalacion, _ *persona) { i.g.users.ponHash("luis", hashPassword("una-distinta-larga")) }, "/_login?caducado=1&next=%2Fhola%2F"},
		"otro código":      {func(i *instalacion, _ *persona) { i.conCodigo("luis") }, "/_login?caducado=1&next=%2Fhola%2F"},
		"cuenta desactivada": {func(i *instalacion, _ *persona) {
			i.g.users.update("luis", func(u *appUser) error { u.Disabled = true; return nil })
		}, "/_login?caducado=1&next=%2Fhola%2F"},
		"reinicio": {func(i *instalacion, _ *persona) { i.g.pasos = newPasos() }, caducado},
	} {
		t.Run(nombre, func(t *testing.T) {
			i := de2c(t)
			secreto, _ := i.conCodigo("luis")
			n := i.persona()
			n.quiere(n.post("/_login", luis), http.StatusSeeOther, "/_codigo")
			c.pasa(i, n)
			n.quiere(n.post("/_codigo", url.Values{"code": {i.codigo(secreto)}}), http.StatusSeeOther, c.va)
			if n.galleta[appCookie] != "" {
				t.Fatal("entra")
			}
			if r := n.get("/_login?caducado=1"); !strings.Contains(r.texto, "empieza otra vez") {
				t.Error("no dice qué ha pasado")
			}
		})
	}
	t.Run("otro puerto", func(t *testing.T) {
		i := de2c(t)
		secreto, _ := i.conCodigo("luis")
		n := i.persona()
		n.post("/_login", luis)
		n.base = i.site.URL
		n.quiere(n.post("/_hs/_codigo", url.Values{"code": {i.codigo(secreto)}}), http.StatusSeeOther, "/_hs/_login?caducado=1&next=%2F")
	})
	t.Run("quinto fallo", func(t *testing.T) {
		i := de2c(t)
		secreto, _ := i.conCodigo("luis")
		n := i.persona()
		n.post("/_login", luis)
		for k := range pasoFallos {
			if r := n.post("/_codigo", url.Values{"code": {"000000"}}); r.StatusCode != http.StatusUnauthorized || (n.galleta[pasoCookie] == "") != (k == pasoFallos-1) {
				t.Fatalf("fallo %d: %d", k+1, r.StatusCode)
			}
		}
		n.quiere(n.post("/_codigo", url.Values{"code": {i.codigo(secreto)}}), http.StatusSeeOther, caducado)
	})
}

// Dos pasos a la vez no se pisan, y no se guardan sin límite.
func TestPasosAcotados(t *testing.T) {
	p, now := newPasos(), time.Now()
	primera := p.abre(paso{user: "ana"}, now)
	for k := range maxPasos + 20 {
		p.abre(paso{user: "luis"}, now.Add(time.Duration(k)*time.Millisecond))
	}
	if len(p.m) > maxPasos {
		t.Fatalf("%d", len(p.m))
	}
	if _, ok := p.mira(primera, now); ok {
		t.Fatal("se tira el más nuevo en vez del más viejo")
	}
}

// En el puerto de Dossier, las mismas páginas en /_hs/.
func TestEntrarPorElOtroPuerto(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	n.base = i.site.URL
	n.quiere(n.get("/jobs"), http.StatusSeeOther, "/_hs/_login?next=%2Fjobs")
	n.quiere(n.post("/_hs/_login", url.Values{"username": {"ana"}, "password": {"clave-de-ana-2c"}, "next": {"/jobs"}}), http.StatusSeeOther, "/_hs/_codigo")
	n.quiere(n.post("/_hs/_codigo", url.Values{"code": {i.codigo(i.secret)}, "next": {"/"}}), http.StatusSeeOther, "/jobs")
	if r := n.get("/jobs"); r.StatusCode != http.StatusOK || strings.Contains(r.texto, cookiesPropias) {
		t.Fatalf("%d %s", r.StatusCode, r.texto)
	}
	if r := n.get("/_hs/_cuenta"); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, `action="/_hs/_cuenta"`) {
		t.Fatalf("Mi cuenta: %d", r.StatusCode)
	}
	n.quiere(n.get("/_hs/"), http.StatusSeeOther, "https://127.0.0.1/")
	// Administración está en el otro.
	if r := n.get("/_hs/administracion/"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("%d", r.StatusCode)
	}
	n.quiere(n.post("/_hs/_logout", url.Values{}), http.StatusSeeOther, "/_hs/_login")
	n.quiere(n.get("/jobs"), http.StatusSeeOther, "/_hs/_login?next=%2Fjobs")
}

// ---- Un código, una vez ----

func TestCodigoUnaSolaVez(t *testing.T) {
	i := de2c(t)
	i.reloj.pasa(time.Hour)
	code := totpCode(i.secret, pasoDe(i.reloj.now()))
	ana := url.Values{"username": {"ana"}, "password": {"clave-de-ana-2c"}}
	// En paralelo solo entra uno, venga por donde venga: es el mismo código en /login.
	var bien atomic.Int32
	var wg sync.WaitGroup
	for k := range 8 {
		n := i.persona()
		n.ip = fmt.Sprintf("192.0.2.%d", 50+k)
		if k%2 == 0 {
			n.post("/_login", ana)
		}
		wg.Go(func() {
			ruta, form := "/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {code}}
			if k%2 == 0 {
				ruta, form = "/_codigo", url.Values{"code": {code}}
			}
			if n.post(ruta, form).StatusCode == http.StatusSeeOther {
				bien.Add(1)
			}
		})
	}
	wg.Wait()
	if bien.Load() != 1 {
		t.Fatalf("el mismo código entra %d veces", bien.Load())
	}
	// Tampoco tras reiniciar, ni con el reloj un poco atrás.
	i.arranca()
	for _, atras := range []time.Duration{0, 30 * time.Second} {
		i.reloj.pasa(-atras)
		n := i.persona()
		if r := n.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {code}}); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("tras reiniciar: %d", r.StatusCode)
		}
	}
}

// Al entrar en dos sitios en el mismo medio minuto, el segundo código es el bueno, pero ya
// está usado: se dice, en vez de mandar a mirar el reloj o a gastar uno de recuperación.
func TestCodigoYaUsado(t *testing.T) {
	i := de2c(t)
	suyo, _ := i.conCodigo("luis")
	for user, secreto := range map[string][]byte{"ana": i.secret, "luis": suyo} {
		movil, pc := i.persona(), i.persona()
		i.entra(movil, user, "clave-de-"+user+"-2c", secreto)
		pc.quiere(pc.post("/_login", url.Values{"username": {user}, "password": {"clave-de-" + user + "-2c"}}), http.StatusSeeOther, "/_codigo")
		mismo := totpCode(secreto, pasoDe(i.reloj.now()))
		if r := pc.post("/_codigo", url.Values{"code": {mismo}}); r.StatusCode != http.StatusUnauthorized || !strings.Contains(r.texto, "ya se ha usado. Espera") || strings.Contains(r.texto, "En el servidor son") {
			t.Fatalf("%s: %d %.900s", user, r.StatusCode, r.texto)
		}
		if r := pc.post("/_codigo", url.Values{"code": {"000000"}}); !strings.Contains(r.texto, "En el servidor son") {
			t.Errorf("%s: uno malo no dice la hora", user)
		}
		pc.quiere(pc.post("/_codigo", url.Values{"code": {i.codigo(secreto)}}), http.StatusSeeOther, "/")
	}
}

// Con el reloj atrás ningún código vale, y se puede salir: con uno de recuperación o con
// «gateway totp», que empieza de cero.
func TestRelojAtras(t *testing.T) {
	i := de2c(t)
	i.entra(i.persona(), "ana", "clave-de-ana-2c", i.secret)
	i.reloj.pasa(-48 * time.Hour)
	n := i.persona()
	n.post("/_login", url.Values{"username": {"ana"}, "password": {"clave-de-ana-2c"}})
	if r := n.post("/_codigo", url.Values{"code": {i.codigo(i.secret)}}); r.StatusCode != http.StatusUnauthorized || !strings.Contains(r.texto, "En el servidor son") {
		t.Fatalf("%d: esperar no arregla nada, y hay que decir la hora", r.StatusCode)
	}
	n.quiere(n.post("/_codigo", url.Values{"code": {"abcdefgh"}, "con": {"recuperacion"}}), http.StatusSeeOther, "/")
	nuevo := i.totpPorConsola()
	i.entra(i.persona(), "ana", "clave-de-ana-2c", nuevo)

	// Lo mismo si «gateway totp» se hizo estando en la 2c, que no apunta ningún paso.
	i.reloj.pasa(-48 * time.Hour)
	otro := newTOTPSecret()
	if err := setEnv(filepath.Join(i.srv, "env", "gateway.env"), claveTOTP, otro); err != nil {
		t.Fatal(err)
	}
	i.arranca()
	secreto, _ := leeSecreto(otro)
	i.entra(i.persona(), "ana", "clave-de-ana-2c", secreto)
}

// ---- Fijar la sesión y robar la cookie ----

func TestCookieNuevaEnCadaPaso(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	n.galleta[appCookie] = "puesta-por-otro"
	i.entra(n, "luis", "clave-de-luis-2c", nil)
	if n.galleta[appCookie] == "puesta-por-otro" {
		t.Fatal("se queda con la cookie que traía")
	}
	// Al confirmar cambia, y la de antes solo puede lo que ya podía, durante un rato.
	a := i.persona()
	a.galleta[appCookie] = "galleta-ana"
	ladron := i.persona()
	ladron.galleta[appCookie] = "galleta-ana"
	conf := url.Values{"next": {"/administracion/"}, "code": {i.codigo(i.secret)}}
	a.quiere(a.envia("/_confirmar?next=/administracion/", "/_confirmar", conf), http.StatusSeeOther, "/administracion/")
	if a.galleta[appCookie] == "galleta-ana" {
		t.Fatal("confirmar no cambia la cookie")
	}
	a.quiere(a.get("/administracion/"), http.StatusOK, "")
	ladron.quiere(ladron.get("/administracion/"), http.StatusSeeOther, "/_confirmar?next=%2Fadministracion%2F")
	if r := ladron.get("/hola/x"); r.StatusCode != http.StatusOK || ladron.galleta[appCookie] != "galleta-ana" {
		t.Fatalf("lo que estaba a medias se corta: %d", r.StatusCode)
	}
	if ses := i.g.sesionesDe(i.visitaDe(a)); len(ses) != 2 { // la suya y la del panel
		t.Errorf("la de antes sale en la lista: %+v", ses)
	}
	i.reloj.pasa(graciaCookie + time.Second)
	if r := ladron.get("/hola/x"); r.StatusCode == http.StatusOK {
		t.Fatal("la cookie de antes no muere")
	}
	if r := a.get("/hola/x"); r.StatusCode != http.StatusOK {
		t.Fatalf("la nueva: %d", r.StatusCode)
	}
	i.g.repaso(i.reloj.now())
	if _, ok := lee2c[sesion2c](i, "gateway-app-sessions.json")[hashSession("galleta-ana")]; ok {
		t.Fatal("reviviría en la 2c")
	}
}

// Con la cookie de antes todavía viva, otro da un código y la cambia también. De esa sesión
// solo queda una abierta: no hay dos con el mismo id, una de ellas sin salir en la lista.
func TestCookieCambiadaDosVeces(t *testing.T) {
	i := de2c(t)
	conf := func(n *persona) {
		n.quiere(n.envia("/_confirmar?next=/administracion/", "/_confirmar", url.Values{"next": {"/administracion/"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	}
	a, ladron := i.persona(), i.persona()
	a.galleta[appCookie], ladron.galleta[appCookie] = "galleta-ana", "galleta-ana"
	conf(a)
	conf(ladron)
	if a.get("/hola/x").StatusCode == http.StatusOK || a.get("/administracion/").StatusCode == http.StatusOK {
		t.Fatal("las dos siguen abiertas con el mismo id")
	}
	vivas := 0
	for _, s := range lee2c[session](i, "gateway-app-sessions.json") {
		if s.User == "ana" && s.Hasta.IsZero() {
			vivas++
		}
	}
	if vivas != 1 {
		t.Fatalf("%d vivas", vivas)
	}
	// Quien vuelve a entrar ve la otra y la cierra.
	i.entra(a, "ana", "clave-de-ana-2c", i.secret)
	if ses := i.g.sesionesDe(i.visitaDe(a)); len(ses) != 3 { // la suya, la del otro y la del panel
		t.Fatalf("en la lista: %+v", ses)
	}
	a.quiere(a.envia("/_cuenta", "/_cuenta", url.Values{"action": {"logout-others"}}), http.StatusOK, "")
	if ladron.get("/hola/x").StatusCode == http.StatusOK || ladron.get("/administracion/").StatusCode == http.StatusOK {
		t.Fatal("«Cerrar las demás» deja dentro al otro")
	}
	a.quiere(a.get("/administracion/"), http.StatusOK, "")
}

// visitaDe es lo que la pasarela sabe de alguien.
func (i *instalacion) visitaDe(n *persona) visita {
	r, _ := http.NewRequest("GET", i.gw.URL+"/", nil)
	for k, v := range n.galleta {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	r.RemoteAddr = "192.0.2.7:1234"
	v, _ := i.g.visitaDe(r)
	return v
}

// La cookie se manda otra vez una vez al día, no en cada página, y no alarga los 90 días.
func TestCookieUnaVezAlDia(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	i.entra(n, "luis", "clave-de-luis-2c", nil)
	manda := func() (dura int) {
		for _, c := range n.get("/hola/x").Cookies() {
			if c.Name == appCookie {
				dura = c.MaxAge
			}
		}
		return dura
	}
	if manda() != 0 {
		t.Error("la repite recién entrado")
	}
	i.reloj.pasa(25 * time.Hour)
	if d := manda(); d <= 0 || d > int((89*dia).Seconds()) {
		t.Errorf("al día siguiente dura %d s", d)
	}
	if manda() != 0 {
		t.Error("la repite en la página siguiente")
	}
}

// ---- Confirmar ----

// Qué hace falta para cada página, según quién la abre. Es la tabla de «Confirmar» y la de
// «Dos sesiones en el mismo navegador».
func TestQuienAbreCadaPagina(t *testing.T) {
	i := de2c(t)
	secreto, _ := i.conCodigo("luis")
	nadie := i.persona()
	luis, luisMedias := i.persona(), i.persona()
	ana, anaVieja := i.persona(), i.persona()
	i.entra(luis, "luis", "clave-de-luis-2c", secreto)
	id, _ := i.cuenta("luis")
	cookie, _, _ := i.g.appSessions.abre(session{User: "luis", Cred: i.credDe("luis"), Fac: i.g.cuentas.factorDe(id, i.cuentaDe(id)).id, AMR: amrPwd}, i.reloj.now())
	luisMedias.galleta[appCookie] = cookie
	i.entra(anaVieja, "ana", "clave-de-ana-2c", i.secret)
	panelViejo := i.persona()
	panelViejo.quiere(panelViejo.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	i.reloj.pasa(codigoReciente + time.Minute)
	i.entra(ana, "ana", "clave-de-ana-2c", i.secret)
	i.entra(luis, "luis", "clave-de-luis-2c", secreto)
	// Luis, con su código recién dado, en un navegador donde quedó la del panel.
	luisConPanel := i.persona()
	luisConPanel.galleta[appCookie], luisConPanel.galleta[cookieName] = luis.galleta[appCookie], panelViejo.galleta[cookieName]
	// Ana ha confirmado; la del panel de ese navegador, no.
	anaConPanel := i.persona()
	anaConPanel.galleta[appCookie], anaConPanel.galleta[cookieName] = ana.galleta[appCookie], panelViejo.galleta[cookieName]

	conf := func(p string) string { return "303 /_confirmar?next=" + url.QueryEscape(p) }
	login := func(p string) string { return "303 /_login?next=" + url.QueryEscape(p) }
	adm, clave, frag := "/administracion/", "/_cuenta/clave", "/panel/frag/security"
	for _, c := range []struct {
		quien  string
		n      *persona
		quiere map[string]string
	}{
		{"nadie", nadie, map[string]string{"/": login("/"), adm: login(adm), clave: login(clave), "/_cuenta": login("/_cuenta"), frag: "401 "}},
		{"Luis", luis, map[string]string{"/": "200 ", adm: "403 ", clave: "200 ", "/_cuenta": "200 ", frag: "403 "}},
		{"Luis a medias", luisMedias, map[string]string{"/": "200 ", adm: "403 ", clave: conf(clave), "/_cuenta": "200 ", "/hola/x": "200 "}},
		{"Ana", ana, map[string]string{"/": "200 ", adm: "200 ", clave: "200 ", frag: "200 "}},
		{"Ana, hace rato", anaVieja, map[string]string{"/": "200 ", adm: conf(adm), clave: conf(clave), "/_cuenta": "200 ", frag: "403 "}},
		{"solo el panel, hace rato", panelViejo, map[string]string{"/": "303 " + adm, adm: conf(adm), clave: login(clave), frag: "403 ", "/hola/x": "303 /hola/_login?next=%2Fhola%2Fx"}},
		// El código de Luis no hace reciente la del panel.
		{"Luis y el panel", luisConPanel, map[string]string{"/": "200 ", adm: conf(adm), clave: "200 ", frag: "403 "}},
		{"Ana y el panel", anaConPanel, map[string]string{adm: "200 ", frag: "200 "}},
	} {
		for ruta, quiere := range c.quiere {
			if r := c.n.get(ruta); fmt.Sprint(r.StatusCode, " ", r.va()) != quiere {
				t.Errorf("%s en %s: %d %s, quiero %s", c.quien, ruta, r.StatusCode, r.va(), quiere)
			}
		}
	}
	// Confirmar hacia Administración con el código de Luis no la abre; con el del panel sí,
	// y sube la del panel, no la de Luis.
	form := func(code string) url.Values { return url.Values{"next": {adm}, "code": {code}} }
	if r := luisConPanel.envia("/_confirmar?next="+adm, "/_confirmar", form(i.codigo(secreto))); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("el código de Luis abre Administración: %d", r.StatusCode)
	}
	suya := luisConPanel.galleta[appCookie]
	luisConPanel.quiere(luisConPanel.envia("/_confirmar?next="+adm, "/_confirmar", form(i.codigo(i.secret))), http.StatusSeeOther, adm)
	if luisConPanel.galleta[appCookie] != suya || luisConPanel.galleta[cookieName] == panelViejo.galleta[cookieName] {
		t.Error("cambia la cookie que no es")
	}
	luisConPanel.quiere(luisConPanel.get(adm), http.StatusOK, "")
	// A medias, con su código pasa a completa.
	luisMedias.quiere(luisMedias.envia("/_confirmar?next="+clave, "/_confirmar", url.Values{"next": {clave}, "code": {i.codigo(secreto)}}), http.StatusSeeOther, clave)
	luisMedias.quiere(luisMedias.get(clave), http.StatusOK, "")
	// Diez minutos fijos: usarla no los alarga.
	for range 5 {
		i.reloj.pasa(3 * time.Minute)
		ana.get(adm)
	}
	ana.quiere(ana.get(adm), http.StatusSeeOther, "/_confirmar?next=%2Fadministracion%2F")
	// Ni con el reloj atrás.
	i.reloj.pasa(-20 * time.Minute)
	ana.quiere(ana.get(adm), http.StatusSeeOther, "/_confirmar?next=%2Fadministracion%2F")
}

func (i *instalacion) credDe(user string) string {
	u, _ := i.g.users.get(user)
	return credCuenta(u.Hash)
}

func (i *instalacion) cuentaDe(id string) cuenta { m, _ := i.g.cuentas.lee(); return m[id] }

// Un envío de Administración sin código reciente no se pierde ni se ejecuta: se repite con
// el código, con todos sus campos.
func TestEnvioSinCodigoReciente(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	i.entra(n, "ana", "clave-de-ana-2c", i.secret)
	csrf := reCSRF.FindStringSubmatch(n.get("/administracion/").texto)[1]
	i.reloj.pasa(codigoReciente + time.Minute)
	form := url.Values{"csrf": {csrf}, "action": {"create"}, "username": {"marta"}, "name": {`Marta "la" <b>`}, "role": {"usuario"}, "apps": {"hola", "dossier"}}
	existe := func() bool { _, ok := i.g.users.get("marta"); return ok }

	r := n.post("/panel/users", form)
	if r.StatusCode != http.StatusOK || existe() || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d", r.StatusCode)
	}
	for _, want := range []string{`action="/panel/users"`, `name="username" value="marta"`, `name="name" value="Marta &#34;la&#34; &lt;b&gt;"`,
		`name="apps" value="hola"`, `name="apps" value="dossier"`, `name="_code"`} {
		if !strings.Contains(r.texto, want) {
			t.Errorf("falta %s", want)
		}
	}
	form.Set(campoCodigo, "000000")
	if r = n.post("/panel/users", form); r.StatusCode != http.StatusUnauthorized || existe() || strings.Contains(r.texto, "000000") {
		t.Fatalf("con el código mal: %d", r.StatusCode)
	}
	// «No tengo el código» es el mismo envío, para dar uno de recuperación.
	sin := url.Values{"csrf": {csrf}, "action": {"create"}, "username": {"marta"}, campoCodigo: {""}, campoCon: {conRecupera}}
	if r = n.post("/panel/users", sin); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "Código de recuperación") || existe() {
		t.Fatalf("recuperación: %d", r.StatusCode)
	}
	// Sin el token del formulario no se enseña nada de lo que venía.
	malo := url.Values{"csrf": {"x"}, "username": {"marta"}, campoCodigo: {i.codigo(i.secret)}}
	if r = n.post("/panel/users", malo); r.StatusCode != http.StatusForbidden || strings.Contains(r.texto, "marta") {
		t.Fatalf("sin CSRF: %d", r.StatusCode)
	}
	form.Set(campoCodigo, i.codigo(i.secret))
	if r = n.post("/panel/users", form); r.StatusCode != http.StatusOK || !existe() {
		t.Fatalf("con el código: %d %s", r.StatusCode, r.texto)
	}
	if u, _ := i.g.users.get("marta"); u.Name != form.Get("name") || len(u.Apps) != 2 {
		t.Errorf("se pierde algo: %+v", u)
	}
	n.quiere(n.get("/administracion/"), http.StatusOK, "") // y ha quedado confirmado
}

// Una página pintada con una sesión sirve aunque ahora mande la otra.
func TestTokenDeCualquieraDeLasDosSesiones(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	n.quiere(n.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	delPanel := reCSRF.FindStringSubmatch(n.get("/administracion/").texto)[1]
	i.entra(n, "ana", "clave-de-ana-2c", i.secret)
	n.quiere(n.post("/panel/tokens/revoke", url.Values{"csrf": {delPanel}, "name": {"servicio"}}), http.StatusSeeOther, "/administracion/?ok=revocado#security")
	// La de otro que no la abre, no.
	luis := i.persona()
	i.entra(luis, "luis", "clave-de-luis-2c", nil)
	m := luis.galleta[appCookie]
	sesLuis, _ := i.g.appSessions.get(m, "", i.reloj.now())
	n.galleta[appCookie] = m
	if r := n.post("/panel/tokens/revoke", url.Values{"csrf": {sesLuis.CSRF}, "name": {"agente-luis"}}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("vale el token del formulario de una sesión que no abre Administración: %d", r.StatusCode)
	}
}

// Sin código de verificación puesto, Administración está cerrada y dice cómo se abre. No
// da vueltas.
func TestSinCodigoPuesto(t *testing.T) {
	i := de2c(t)
	i.g.cuentas.panel = nuevoFactorPanel("", "")
	i.g.repaso(i.reloj.now())
	n := i.persona()
	i.entra(n, "ana", "clave-de-ana-2c", nil)
	if r := n.get("/hola/x"); r.StatusCode != http.StatusOK {
		t.Fatalf("sus apps: %d", r.StatusCode)
	}
	for _, ruta := range []string{"/administracion/", "/_confirmar?next=/administracion/"} {
		if r := n.get(ruta); r.StatusCode != http.StatusForbidden || !strings.Contains(r.texto, "gateway totp") {
			t.Errorf("%s: %d %s", ruta, r.StatusCode, r.va())
		}
	}
	if r := n.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {"1"}}); r.StatusCode != http.StatusServiceUnavailable || !strings.Contains(r.texto, "gateway totp") {
		t.Errorf("/login: %d", r.StatusCode)
	}
	// Y no se pone desde la web solo con la contraseña.
	if r := n.envia("/_cuenta/codigo", "/_cuenta", url.Values{"action": {"factor-start"}, "current": {"clave-de-ana-2c"}}); r.StatusCode != http.StatusConflict || strings.Contains(r.texto, "data:image") {
		t.Errorf("activar: %d", r.StatusCode)
	}
}

// Los tokens abren sus apps, y nada de lo que es de la persona.
func TestTokenFueraDeLasApps(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	n.cab = map[string]string{"Authorization": "Bearer token-de-prueba-agente-luis"}
	if r := n.get("/hola/x"); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "user:luis") {
		t.Fatalf("su app: %d", r.StatusCode)
	}
	for _, ruta := range []string{"/", "/_cuenta", "/hola/_cuenta", "/hola/_cuenta/clave", "/administracion/", "/panel/frag/security", "/_confirmar"} {
		if r := n.get(ruta); r.StatusCode == http.StatusOK {
			t.Errorf("GET %s con un token: %d", ruta, r.StatusCode)
		}
	}
	for _, ruta := range []string{"/hola/_cuenta", "/hola/_cuenta/nombre", "/panel/users"} {
		if r := n.post(ruta, url.Values{"action": {"logout-all"}}); r.StatusCode < 400 {
			t.Errorf("POST %s con un token: %d", ruta, r.StatusCode)
		}
	}
	// Ni acompañado de una sesión que sí puede.
	n.galleta[appCookie] = "galleta-luis"
	if r := n.get("/hola/_cuenta"); r.StatusCode != http.StatusForbidden {
		t.Errorf("token y cookie: %d", r.StatusCode)
	}
}

// Un enlace o un formulario de otra web no saca ni confirma a nadie.
func TestDesdeOtraWeb(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	n.galleta[appCookie] = "galleta-ana"
	n.cab = map[string]string{"Origin": "https://otra.example", "Sec-Fetch-Site": "cross-site"}
	for _, ruta := range []string{"/_logout", "/logout", "/hola/_logout", "/_confirmar", "/_codigo", "/_login", "/_cuenta", "/panel/users"} {
		if r := n.post(ruta, url.Values{"code": {"1"}}); r.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d", ruta, r.StatusCode)
		}
	}
	n.cab = nil
	if r := n.post("/_confirmar", url.Values{"code": {i.codigo(i.secret)}, "next": {"/administracion/"}}); r.StatusCode != http.StatusForbidden {
		t.Errorf("confirmar sin el token del formulario: %d", r.StatusCode)
	}
}

func TestSalir(t *testing.T) {
	i := de2c(t)
	for ruta, va := range map[string]string{"/_logout": "/_login", "/logout": "/_login", "/hola/_logout": "/hola/_login"} {
		n := i.persona()
		i.entra(n, "luis", "clave-de-luis-2c", nil)
		n.quiere(n.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
		app, panel := n.galleta[appCookie], n.galleta[cookieName]
		n.quiere(n.post(ruta, url.Values{}), http.StatusSeeOther, va)
		if n.galleta[appCookie] != "" || n.galleta[cookieName] != "" || n.galleta[salidaCookie] != "1" {
			t.Errorf("%s: cookies %v", ruta, n.galleta)
		}
		n.galleta[appCookie], n.galleta[cookieName] = app, panel
		if v := i.visitaDe(n); v.Ses != nil || v.Panel != nil {
			t.Errorf("%s: la cookie guardada sigue valiendo", ruta)
		}
	}
	if r := i.persona().get("/_logout"); r.StatusCode != http.StatusNotFound {
		t.Errorf("GET /_logout: %d", r.StatusCode)
	}
}

// ---- Frenos ----

// Fuerza bruta de un código con la contraseña sabida: por cuenta, desde una red o desde
// muchas, y con una cookie robada, que hace conocida la red que quiera.
func TestFuerzaBrutaDelCodigo(t *testing.T) {
	now := time.Now()
	probados := func(l *limiteCodigos, clave string, redes int, conocida bool) (n int) {
		for k := range 2000 {
			if try, _, _ := l.reserve(clave, fmt.Sprintf("198.51.%d.%d", k%redes/250, k%redes%250), conocida, now); try != nil {
				n++
			}
		}
		return n
	}
	for nombre, c := range map[string]struct {
		redes int
		max   int
	}{"una red": {1, backoffFree}, "500 redes": {500, codigosMax}} {
		if n := probados(newLimiteCodigos(), "ana", c.redes, false); n != c.max {
			t.Errorf("%s: %d intentos", nombre, n)
		}
		if n := probados(newLimiteCodigos(), "ana", c.redes, true); n != c.max {
			t.Errorf("%s con la cookie: %d intentos", nombre, n)
		}
	}
	l := newLimiteCodigos()
	probados(l, "ana", 500, false)
	if try, _, _ := l.reserve("luis", "203.0.113.1", false, now); try == nil {
		t.Error("una cuenta gasta los intentos de otra")
	}
	if try, _, _ := l.reserve("ana", "203.0.113.1", true, now); try == nil {
		t.Error("el dueño, en su red, paga lo que gasta otro en la calle")
	}
	if try, wait, tell := l.reserve("ana", "203.0.113.2", false, now); try != nil || wait <= 0 || tell {
		t.Error("cada bloqueo se apunta")
	}
	if try, _, _ := l.reserve("ana", "203.0.113.2", false, now.Add(codigosVentana)); try == nil {
		t.Error("no se puede volver a probar pasada la ventana")
	}
	// Acertar no gasta.
	l = newLimiteCodigos()
	for range 3 * codigosMax {
		try, _, _ := l.reserve("ana", "203.0.113.1", false, now)
		if try == nil {
			t.Fatal("acertar cuenta como fallo")
		}
		try.bien()
	}
}

// El quinto código mal en un día avisa, vengan de donde vengan y volviendo a empezar.
func TestQuintoFalloAvisa(t *testing.T) {
	i := de2c(t)
	i.conCodigo("luis")
	avisos := func() (n int) {
		for _, e := range i.eventos() {
			if e == "codigos_fallados" {
				n++
			}
		}
		return n
	}
	for k := range 8 {
		n := i.persona()
		n.ip = fmt.Sprintf("198.51.100.%d", k)
		n.post("/_login", url.Values{"username": {"luis"}, "password": {"clave-de-luis-2c"}})
		n.post("/_codigo", url.Values{"code": {"000000"}})
		if want := min(1, (k+1)/codigosAviso); avisos() != want {
			t.Fatalf("tras %d fallos, %d avisos", k+1, avisos())
		}
	}
	l, now := newLimiteCodigos(), time.Now()
	for range 3 {
		l.falla("ana", now)
		l.falla("ana", now)
		if l.falla("ana", now.Add(25*time.Hour)) {
			t.Fatal("junta los de dos días")
		}
		now = now.Add(100 * time.Hour)
	}
}

// El reloj del móvil salta atrás al ponerse en hora: los fallos de antes no cierran la
// puerta hasta que vuelva a ser esa hora.
func TestFrenosConElRelojAtras(t *testing.T) {
	now := time.Now()
	antes := now.Add(-48 * time.Hour)
	b, l := newBackoff(), newLimiter(2, loginWindow)
	b.reserve("ana", now)
	if wait := b.reserve("ana", antes); wait != 0 {
		t.Errorf("el segundo intento espera %s", wait)
	}
	for range backoffFree {
		b.reserve("luis", now)
	}
	if wait := b.reserve("luis", antes); wait != time.Minute {
		t.Errorf("tras cinco fallos espera %s", wait)
	}
	l.reserve("*", now)
	l.reserve("*", now)
	if !l.reserve("*", antes) {
		t.Error("el límite de la red sigue lleno")
	}
	if l.reserve("x", now); !l.reserve("x", now.Add(-time.Second)) || l.reserve("x", now.Add(-time.Second)) {
		t.Error("dos peticiones a la vez no se saltan el límite")
	}
}

// Al confirmar, además, cada sesión tiene sus intentos.
func TestFrenoAlConfirmar(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	n.galleta[appCookie] = "galleta-ana"
	form := url.Values{"next": {"/administracion/"}, "code": {"000000"}}
	for k := range backoffFree {
		n.ip = fmt.Sprintf("198.51.100.%d", k)
		if r := n.envia("/_confirmar?next=/administracion/", "/_confirmar", form); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("intento %d: %d", k, r.StatusCode)
		}
	}
	n.ip = "198.51.100.99"
	r := n.envia("/_confirmar?next=/administracion/", "/_confirmar", form)
	if r.StatusCode != http.StatusTooManyRequests || r.Header.Get("Retry-After") == "" {
		t.Fatalf("sexto: %d", r.StatusCode)
	}
	i.reloj.pasa(61 * time.Second)
	form.Set("code", i.codigo(i.secret))
	n.quiere(n.envia("/_confirmar?next=/administracion/", "/_confirmar", form), http.StatusSeeOther, "/administracion/")
}

// ---- Dispositivos ----

func TestDispositivoNuevo(t *testing.T) {
	i := de2c(t)
	nuevos := func() (n int) {
		for _, e := range i.eventos() {
			if e == "dispositivo_nuevo" {
				n++
			}
		}
		return n
	}
	n := i.persona()
	n.galleta[appCookie] = "galleta-luis"
	n.galleta[dispCookie] = "puesta-por-otro"
	i.entra(n, "luis", "clave-de-luis-2c", nil) // ya tenía sesión aquí: no es nuevo
	if nuevos() != 0 {
		t.Fatal("avisa de un navegador con una sesión suya")
	}
	if n.galleta[dispCookie] == "puesta-por-otro" {
		t.Fatal("se queda con una cookie que no ha dado la pasarela")
	}
	n.post("/_logout", url.Values{})
	i.entra(n, "luis", "clave-de-luis-2c", nil)
	if nuevos() != 0 {
		t.Fatal("no lo reconoce después de salir")
	}
	i.entra(n, "ana", "clave-de-ana-2c", i.secret) // para Ana sí lo es
	if nuevos() != 1 {
		t.Fatalf("otra cuenta en el mismo navegador: %d", nuevos())
	}
	entra := func(p *persona) {
		p.quiere(p.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	}
	p := i.persona()
	entra(p)
	if nuevos() != 2 {
		t.Fatalf("/login en un navegador nuevo: %d", nuevos())
	}
	p.post("/logout", url.Values{})
	entra(p)
	if nuevos() != 2 {
		t.Fatal("/login no lo reconoce")
	}
	id, _ := i.cuenta("luis")
	for k := range 30 {
		i.g.cuentas.dispositivo(id, fmt.Sprint("h", k))
	}
	if d := i.cuentaDe(id).Devices; len(d) != maxDispositivos || d[len(d)-1] != "h29" {
		t.Fatalf("%d: %v", len(d), d)
	}
}

// Las direcciones de antes siguen llevando a algún sitio, y una app retirada no existe ni
// para quien la tenía.
func TestDireccionesDeAntes(t *testing.T) {
	i := de2c(t)
	nadie, luis := i.persona(), i.persona()
	luis.galleta[appCookie] = "galleta-luis"
	for _, c := range []struct {
		n      *persona
		ruta   string
		status int
		va     string
		dice   string
	}{
		{nadie, "/hola/_login", 200, "", `action="/hola/_login"`},
		{nadie, "/hola/_cuenta", 303, "/hola/_login?next=%2Fhola%2F_cuenta", ""},
		{nadie, "/login", 200, "", `href="/_login`},
		{nadie, "/login", 200, "", `maxlength="24"`},
		{luis, "/hola/_cuenta", 200, "", `action="/hola/_cuenta"`},
		{luis, "/hola/_login", 303, "/hola/", ""},
		{luis, "/administracion/", 403, "", "/login?next="},
		{luis, "/dossier/", 303, "https://127.0.0.1:8443/", ""},
	} {
		if r := c.n.get(c.ruta); r.StatusCode != c.status || r.va() != c.va || !strings.Contains(r.texto, c.dice) {
			t.Errorf("%s: %d %q %.300s", c.ruta, r.StatusCode, r.va(), r.texto)
		}
	}
	delete(i.g.apps, "hola")
	i.g.retiradas = append(i.g.retiradas, "hola")
	agente := i.persona()
	agente.cab = map[string]string{"Authorization": "Bearer token-de-prueba-agente-luis"}
	for _, n := range []*persona{luis, agente} {
		if r := n.get("/hola/"); r.StatusCode != http.StatusNotFound {
			t.Errorf("retirada: %d", r.StatusCode)
		}
	}
	if u, _ := i.g.users.get("luis"); !slices.Contains(u.Apps, "hola") {
		t.Error("se reescribe la cuenta de quien la tenía")
	}
}
