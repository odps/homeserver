package gateway

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	pasado   = codigoReciente + time.Second
	idFicha  = "/api/v1/papeles/file/doc/0193b2f0-0000-7000-8000-000000000001"
	unFicha  = "/papeles/doc/1?a=1&b=2"
	aFicha   = "/papeles/_confirmar?next=%2Fpapeles%2Fdoc%2F1%3Fa%3D1%26b%3D2"
	aAjuste  = "/_cuenta/confirmar"
	suFicha  = "app:/doc/1 user:luis"
	ficheroC = "gateway-confirmar.json"
)

// conPapeles es una instalación con Papeles y Cartera, que Ana y Luis tienen. La app dice
// lo que le llega y pide que se guarde un rato.
type conPapeles struct {
	*conLlaves
	llega []string // método, ruta y cuerpo de cada petición
}

func papelesDeDos(t *testing.T) *conPapeles {
	t.Helper()
	c := &conPapeles{conLlaves: llavesDeDos(t)}
	c.ponApps()
	for _, u := range []string{"ana", "luis"} {
		if err := c.g.users.update(u, func(x *appUser) error { x.Apps = []string{"hola", "cartera", "papeles"}; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func (c *conPapeles) ponApps() {
	app := atiende(c.t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.llega = append(c.llega, r.Method+" "+r.URL.RequestURI()+" "+string(b))
		w.Header().Set("Cache-Control", "private, max-age=600")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, "{}")
			return
		}
		io.WriteString(w, "app:"+r.URL.Path+" user:"+r.Header.Get("X-Auth-User"))
	})
	for _, n := range appsConfirmadas {
		c.g.apps[n] = appSpec{Name: n, Port: portOf(c.t, app), MaxUploadMB: 1}
	}
}

// pon cambia el ajuste desde Mi cuenta, con el código reciente.
func (c *conPapeles) pon(n *persona, accion string) contesta {
	c.t.Helper()
	r := n.envia(aAjuste, "/_cuenta", url.Values{"action": {accion}})
	if r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "Hecho: ") {
		c.t.Fatalf("%s: %d %.600s", accion, r.StatusCode, r.texto)
	}
	return r
}

// abre y noAbre: con el código reciente se llega a la app; sin él, a ella no le llega nada.
func (c *conPapeles) abre(n *persona, ruta string) contesta {
	c.t.Helper()
	antes := len(c.llega)
	r := n.get(ruta)
	if r.StatusCode != http.StatusOK || len(c.llega) != antes+1 {
		c.t.Fatalf("%s no se abre: %d %q %.300s", ruta, r.StatusCode, r.va(), r.texto)
	}
	return r
}

func (c *conPapeles) noLlega(que string, f func() contesta) contesta {
	c.t.Helper()
	antes := len(c.llega)
	r := f()
	if len(c.llega) != antes || strings.Contains(r.texto, "user:luis") {
		c.t.Fatalf("%s: llega a la app: %d %.300s", que, r.StatusCode, r.texto)
	}
	return r
}

// como pide con otras cabeceras, y las deja como estaban.
func (n *persona) como(cab map[string]string, f func() contesta) contesta {
	antes := n.cab
	n.cab = cab
	defer func() { n.cab = antes }()
	return f()
}

var deJS = map[string]string{"Sec-Fetch-Mode": "cors", "Sec-Fetch-Site": "same-origin", "Accept": "*/*"}

func (n *persona) operacion(ruta string) contesta {
	return n.como(map[string]string{"Sec-Fetch-Mode": "cors", "Sec-Fetch-Site": "same-origin", "Content-Type": "application/json"},
		func() contesta { return n.post("/api/v1/"+ruta, url.Values{}) })
}

// Apagado de serie: no cambia nada, ni se escribe ningún fichero.
func TestConfirmarApagadoDeSerie(t *testing.T) {
	c := papelesDeDos(t)
	c.reloj.pasa(time.Hour)
	if r := c.abre(c.luis, unFicha); r.Header.Get("Cache-Control") != "private, max-age=600" {
		t.Errorf("%v", r.Header)
	}
	if r := c.luis.operacion("papeles/docs.list"); r.StatusCode != http.StatusOK {
		t.Errorf("api: %d %s", r.StatusCode, r.texto)
	}
	c.g.repaso(c.reloj.now())
	if _, err := os.Stat(c.fichero(ficheroC)); err == nil {
		t.Error("se ha escrito el fichero")
	}
	if r := c.luis.get("/_cuenta"); !strings.Contains(r.texto, "Confirmar para abrir Cartera y Papeles") || !strings.Contains(r.texto, "Apagado") {
		t.Errorf("Mi cuenta: %.900s", r.texto)
	}
}

func TestConfirmarParaAbrir(t *testing.T) {
	c := papelesDeDos(t)
	c.pon(c.luis, "ask-on")
	if r := c.abre(c.luis, unFicha); r.Header.Get("Cache-Control") != "private, no-store" {
		t.Errorf("al volver atrás se vería: %v", r.Header)
	}
	c.reloj.pasa(pasado)

	// Páginas: a confirmar, y de vuelta donde iba.
	c.luis.quiere(c.noLlega("página", func() contesta { return c.luis.get(unFicha) }), http.StatusSeeOther, aFicha)
	c.luis.quiere(c.noLlega("HEAD", func() contesta { return c.luis.pide("HEAD", unFicha, nil) }), http.StatusSeeOther, aFicha)
	c.luis.quiere(c.noLlega("cartera", func() contesta { return c.luis.get("/cartera/") }), http.StatusSeeOther, "/cartera/_confirmar?next=%2Fcartera%2F")
	// Ficheros, y lo que pide una página abierta: ni redirección ni contenido.
	for _, ruta := range []string{"/papeles/archivo/11", "/papeles/archivo/11/mini", "/papeles/archivo/11/descargar", "/papeles//archivo/11", "/papeles/mcp"} {
		r := c.noLlega(ruta, func() contesta { return c.luis.como(deJS, func() contesta { return c.luis.get(ruta) }) })
		if r.StatusCode != http.StatusForbidden && r.StatusCode != http.StatusMovedPermanently && r.StatusCode != http.StatusTemporaryRedirect {
			t.Errorf("%s: %d", ruta, r.StatusCode)
		}
	}
	// La API y sus ficheros, con la forma de siempre.
	for _, r := range []contesta{
		c.noLlega("api", func() contesta { return c.luis.operacion("papeles/docs.list") }),
		c.noLlega("api de cartera", func() contesta { return c.luis.operacion("cartera/overview.get") }),
		c.noLlega("fichero de la api", func() contesta { return c.luis.como(deJS, func() contesta { return c.luis.get(idFicha) }) }),
	} {
		c.dice(r, http.StatusForbidden, "forbidden")
		if r.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%v", r.Header)
		}
	}
	// El icono y el manifiesto son públicos, y las demás apps siguen como estaban.
	if r := c.abre(c.luis, "/papeles/static/icon.svg"); r.Header.Get("Cache-Control") != "private, max-age=600" {
		t.Errorf("icono: %v", r.Header)
	}
	c.luis.quiere(c.luis.get("/hola/x"), http.StatusOK, "")
	// A Ana no le cambia nada.
	c.abre(c.ana, unFicha)

	// La página que lo pide dice para qué, y al cancelar no se queda dando vueltas.
	r := c.luis.get(aFicha)
	if r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "Para abrir Papeles.") || !strings.Contains(r.texto, `href="/">Cancelar`) {
		t.Fatalf("%d %.900s", r.StatusCode, r.texto)
	}
	r = c.luis.envia(aFicha, "/papeles/_confirmar", url.Values{"next": {unFicha}, "code": {"000000"}})
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("con otro código: %d", r.StatusCode)
	}
	c.noLlega("tras fallar", func() contesta { return c.luis.get(unFicha) })
	// Con la llave, y con el código.
	c.luis.quiere(c.luis.confirma(c.deLuis, unFicha), http.StatusSeeOther, unFicha)
	c.abre(c.luis, unFicha)
	c.reloj.pasa(pasado)
	c.noLlega("otra vez", func() contesta { return c.luis.get(unFicha) })
	c.luis.quiere(c.luis.envia(aFicha, "/papeles/_confirmar", url.Values{"next": {unFicha}, "code": {c.codigo(c.secretoLuis)}}), http.StatusSeeOther, unFicha)
	c.abre(c.luis, unFicha)
	// Usarla no alarga el rato.
	for range 5 {
		c.reloj.pasa(codigoReciente / 6)
		c.abre(c.luis, unFicha)
	}
	c.reloj.pasa(codigoReciente / 5)
	c.noLlega("usándola", func() contesta { return c.luis.get(unFicha) })
}

// La cookie de antes de confirmar no sube, y la del panel no cuenta.
func TestConfirmarParaAbrirCookies(t *testing.T) {
	c := papelesDeDos(t)
	c.pon(c.luis, "ask-on")
	c.reloj.pasa(pasado)
	robada := c.persona()
	robada.galleta[appCookie] = c.luis.galleta[appCookie]
	c.luis.quiere(c.luis.confirma(c.deLuis, "/papeles/"), http.StatusSeeOther, "/papeles/")
	if robada.galleta[appCookie] == c.luis.galleta[appCookie] {
		t.Fatal("la cookie no cambia")
	}
	c.noLlega("la cookie de antes", func() contesta { return robada.get(unFicha) })

	// En este navegador está también el panel, con su código recién dado.
	n := c.siEntra(c.deLuis)
	c.reloj.pasa(pasado)
	n.quiere(n.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {c.codigo(c.secret)}, "next": {"/administracion/"}}), http.StatusSeeOther, "/administracion/")
	c.noLlega("con el panel", func() contesta { return n.get(unFicha) })
	delete(n.galleta, appCookie)
	c.noLlega("solo con el panel", func() contesta { return n.get(unFicha) })

	// Un token no tiene a quién preguntar: sigue entrando, y solo a lo suyo.
	tok, err := c.g.tokens.create("agente", "luis", []string{"papeles"}, 90*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if r := c.api("papeles/docs.list", tok, campos{}); r.StatusCode != http.StatusOK {
		t.Errorf("token: %d %s", r.StatusCode, r.texto)
	}
	// Uno que no vale no se arregla con la cookie.
	c.luis.cab = map[string]string{"Authorization": "Bearer hs_inventado"}
	c.noLlega("token malo", func() contesta { return c.luis.get(unFicha) })
}

// Varias pestañas son la misma cookie: confirmar en una vale para la otra, y lo que esta
// tuviera a medio escribir sigue valiendo.
func TestConfirmarParaAbrirPestanas(t *testing.T) {
	c := papelesDeDos(t)
	c.pon(c.luis, "ask-on")
	ajustes := reCSRF.FindStringSubmatch(c.luis.get("/_cuenta").texto)[1]
	c.reloj.pasa(pasado)
	c.noLlega("una", func() contesta { return c.luis.get("/papeles/") })
	c.noLlega("otra", func() contesta { return c.luis.get("/cartera/") })
	c.luis.quiere(c.luis.confirma(c.deLuis, "/papeles/"), http.StatusSeeOther, "/papeles/")
	c.abre(c.luis, "/papeles/")
	c.abre(c.luis, "/cartera/")
	// La segunda, que se quedó en la de confirmar, pasa sin pedir otro código.
	c.luis.quiere(c.luis.get("/cartera/_confirmar?next=%2Fcartera%2F"), http.StatusSeeOther, "/cartera/")
	if r := c.luis.post("/_cuenta", url.Values{"csrf": {ajustes}, "action": {"name"}, "name": {"Luis"}}); r.StatusCode != http.StatusOK {
		t.Errorf("el formulario de antes: %d", r.StatusCode)
	}
}

// Un formulario que llega tarde se repite con el código, sin perder lo escrito. Uno con
// ficheros no se puede: se dice.
func TestConfirmarParaAbrirFormularios(t *testing.T) {
	c := papelesDeDos(t)
	c.pon(c.luis, "ask-on")
	c.reloj.pasa(pasado)
	form := url.Values{"titulo": {"DNI <de> Leo & Ana"}, "aviso": {"30", "7"}, "nota": {"ñ\r\ndos"}}
	r := c.noLlega("formulario", func() contesta { return c.luis.post("/papeles/doc/1?x=1", form) })
	if r.StatusCode != http.StatusOK || !strings.Contains(r.texto, `action="/papeles/doc/1?x=1"`) || !strings.Contains(r.texto, "DNI &lt;de&gt; Leo &amp; Ana") ||
		!strings.Contains(r.texto, `href="/">Cancelar`) || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v %.1500s", r.StatusCode, r.Header, r.texto)
	}
	mal := url.Values{"_code": {"000000"}}
	for k, v := range form {
		mal[k] = v
	}
	if r := c.noLlega("mal código", func() contesta { return c.luis.post("/papeles/doc/1?x=1", mal) }); r.StatusCode != http.StatusUnauthorized || !strings.Contains(r.texto, "DNI &lt;de&gt;") {
		t.Fatalf("%d", r.StatusCode)
	}
	mal["_code"] = []string{c.codigo(c.secretoLuis)}
	if r := c.luis.post("/papeles/doc/1?x=1", mal); r.StatusCode != http.StatusOK || !strings.HasPrefix(r.texto, suFicha) {
		t.Fatalf("%d %.600s", r.StatusCode, r.texto)
	}
	if got, want := c.llega[len(c.llega)-1], "POST /doc/1?x=1 "+form.Encode(); got != want {
		t.Fatalf("llega %q, quiero %q", got, want)
	}
	c.abre(c.luis, unFicha) // y vale para lo demás

	c.reloj.pasa(pasado)
	// Un botón suelto, sin ningún campo («Poner al día los avisos»), también.
	r = c.noLlega("sin campos", func() contesta { return c.luis.post("/papeles/agenda", url.Values{}) })
	if !strings.Contains(r.texto, `name="_code"`) || strings.Contains(r.texto, "habías rellenado") {
		t.Fatalf("%d %.1500s", r.StatusCode, r.texto)
	}
	c.luis.quiere(c.luis.post("/papeles/agenda", url.Values{"_code": {c.codigo(c.secretoLuis)}}), http.StatusOK, "")
	if got := c.llega[len(c.llega)-1]; got != "POST /agenda " {
		t.Fatalf("llega %q", got)
	}

	c.reloj.pasa(pasado)
	// Desde otra web no se pinta nada que confirmar.
	r = c.noLlega("de otra web", func() contesta {
		return c.luis.como(map[string]string{"Origin": "https://otra.example", "Sec-Fetch-Site": "cross-site"}, func() contesta { return c.luis.post("/papeles/doc/1", form) })
	})
	if r.StatusCode != http.StatusForbidden || strings.Contains(r.texto, "DNI") {
		t.Fatalf("%d %.300s", r.StatusCode, r.texto)
	}
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	f, _ := m.CreateFormFile("archivo", "dni.jpg")
	f.Write(bytes.Repeat([]byte("x"), 600<<10))
	m.Close()
	antes := len(c.llega)
	// Con mala cobertura tarda más que un formulario: aun así, se le contesta.
	c.g.plazos = &plazos{cuerpo: 100 * time.Millisecond, respuesta: 100 * time.Millisecond, subida: 10 * time.Second, escritura: time.Second}
	defer func() { c.g.plazos = nil }()
	req, _ := http.NewRequest("POST", c.gw.URL+"/papeles/doc/1/archivo", conPausa{&b, 20 * time.Millisecond})
	for k, v := range map[string]string{"Content-Type": m.FormDataContentType(), "Accept": "text/html", "Sec-Fetch-Mode": "navigate", "Origin": c.gw.URL} {
		req.Header.Set(k, v)
	}
	req.AddCookie(&http.Cookie{Name: appCookie, Value: c.luis.galleta[appCookie]})
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	texto := body(t, resp)
	if b.Len() > 0 {
		t.Errorf("se corta con %d bytes por llegar: el navegador no vería la página", b.Len())
	}
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(texto, "No se ha guardado") || !strings.Contains(texto, "/papeles/_confirmar?next=%2Fpapeles%2F") || len(c.llega) != antes {
		t.Fatalf("subida: %d %.600s", resp.StatusCode, texto)
	}
}

// El alta de un papel es siempre multipart. Sin ningún fichero puesto se repite como cualquier
// otro formulario, y a la app le llega como lo espera.
func TestConfirmarParaAbrirMultiparte(t *testing.T) {
	c := papelesDeDos(t)
	c.pon(c.luis, "ask-on")
	c.reloj.pasa(pasado)
	const alta = "/papeles/doc/0/archivo"
	type fichero struct{ nombre, dentro string }
	manda := func(campos url.Values, f fichero, referer string) contesta {
		t.Helper()
		var b bytes.Buffer
		m := multipart.NewWriter(&b)
		w, _ := m.CreateFormFile("archivo", f.nombre)
		io.WriteString(w, f.dentro)
		for _, k := range clavesDe(campos) {
			for _, v := range campos[k] {
				m.WriteField(k, v)
			}
		}
		m.Close()
		return c.luis.como(map[string]string{"Referer": referer}, func() contesta { return c.luis.crudo("POST", alta, m.FormDataContentType(), &b) })
	}
	form := url.Values{"titulo": {"DNI <de> Leo"}, "aviso": {"30", "7"}, "notas": {"ñ\r\ndos"}, "numero": {""}}
	r := c.noLlega("sin fichero", func() contesta { return manda(form, fichero{}, "") })
	if r.StatusCode != http.StatusOK || !strings.Contains(r.texto, `action="`+alta+`" enctype="multipart/form-data"`) || !strings.Contains(r.texto, `name="titulo" value="DNI &lt;de&gt; Leo"`) ||
		strings.Contains(r.texto, `name="archivo"`) || !strings.Contains(r.texto, "no se pierde") {
		t.Fatalf("%d %.2500s", r.StatusCode, r.texto)
	}
	con := func(code string) url.Values {
		out := url.Values{"_code": {code}}
		for k, v := range form {
			out[k] = v
		}
		return out
	}
	if r := c.noLlega("mal código", func() contesta { return manda(con("000000"), fichero{}, "") }); r.StatusCode != http.StatusUnauthorized || !strings.Contains(r.texto, "DNI &lt;de&gt;") {
		t.Fatalf("%d", r.StatusCode)
	}
	if r := manda(con(c.codigo(c.secretoLuis)), fichero{}, ""); r.StatusCode != http.StatusOK || !strings.HasPrefix(r.texto, "app:/doc/0/archivo user:luis") {
		t.Fatalf("%d %.600s", r.StatusCode, r.texto)
	}
	llega := strings.TrimPrefix(c.llega[len(c.llega)-1], "POST /doc/0/archivo ")
	leido, err := multipart.NewReader(strings.NewReader(llega), strings.TrimPrefix(strings.SplitN(llega, "\r\n", 2)[0], "--")).ReadForm(1 << 20)
	if err != nil {
		t.Fatal(err, llega)
	}
	if got := url.Values(leido.Value).Encode(); got != form.Encode() || len(leido.File) != 0 {
		t.Errorf("llega %q, quiero %q", got, form.Encode())
	}

	// Lo que no se repite: un fichero, aunque esté vacío, y lo que pasa del tope. Se vuelve al
	// formulario, si es de aquí y se puede abrir.
	c.reloj.pasa(pasado)
	larga := url.Values{"notas": {strings.Repeat("x", maxRepetido)}}
	for _, x := range []struct {
		campos  url.Values
		f       fichero
		referer string
		vuelve  string
	}{
		{form, fichero{"dni.jpg", "x"}, c.gw.URL + "/papeles/doc/nuevo?tipo=dni", "/papeles/doc/nuevo?tipo=dni"},
		{form, fichero{"vacio.pdf", ""}, c.gw.URL + "/papeles/doc/3", "/papeles/doc/3"},
		{form, fichero{"", "x"}, "", "/papeles/"},
		{larga, fichero{}, c.gw.URL + alta, "/papeles/"},
		{form, fichero{"dni.jpg", "x"}, "https://otra.example/papeles/doc/3", "/papeles/"},
		{form, fichero{"dni.jpg", "x"}, c.gw.URL + "/cartera/", "/papeles/"},
		{form, fichero{"dni.jpg", "x"}, c.gw.URL + "/papeles/%2e%2e/cartera/", "/papeles/"},
		{form, fichero{"dni.jpg", "x"}, c.gw.URL + "/papeles/_logout", "/papeles/"},
	} {
		r := c.noLlega(x.referer, func() contesta { return manda(x.campos, x.f, x.referer) })
		if r.StatusCode != http.StatusForbidden || !strings.Contains(r.texto, "No se ha guardado") || !strings.Contains(r.texto, `href="/papeles/_confirmar?next=`+url.QueryEscape(x.vuelve)+`"`) {
			t.Errorf("%v %q: %d %.900s", x.f, x.referer, r.StatusCode, r.texto)
		}
	}
	// A medias, no se entiende: tampoco.
	r = c.noLlega("a medias", func() contesta {
		return c.luis.crudo("POST", alta, "multipart/form-data; boundary=x", strings.NewReader("--x\r\nContent-Disp"))
	})
	if r.StatusCode != http.StatusForbidden {
		t.Errorf("a medias: %d", r.StatusCode)
	}
}

// conPausa se da a trozos, despacio.
type conPausa struct {
	r io.Reader
	d time.Duration
}

func (p conPausa) Read(b []byte) (int, error) {
	time.Sleep(p.d)
	return p.r.Read(b)
}

// Quien llega con «Abrir en la web» ha dado la huella a la app, no aquí: se le pide. Y si
// en ese navegador ya había una sesión suya, tampoco pasa por ella.
func TestConfirmarAlAbrirDesdeLaApp(t *testing.T) {
	m := movilDeLuis(t)
	c := &conPapeles{conLlaves: &conLlaves{instalacion: m.instalacion}}
	c.ponApps()
	if err := c.g.users.update("luis", func(x *appUser) error { x.Apps = []string{"hola", "cartera", "papeles"}; return nil }); err != nil {
		t.Fatal(err)
	}
	c.pon(m.luis, "ask-on")
	if r := m.tel.entra(); r.StatusCode != http.StatusOK {
		t.Fatalf("token: %d", r.StatusCode)
	}
	n := c.persona()
	n.quiere(m.tel.abre(n, campos{"path": "/papeles/doc/1"}), http.StatusSeeOther, "/papeles/doc/1")
	n.quiere(c.noLlega("sesión nueva", func() contesta { return n.get("/papeles/doc/1") }), http.StatusSeeOther, "/papeles/_confirmar?next=%2Fpapeles%2Fdoc%2F1")
	c.reloj.pasa(pasado)
	if r := m.tel.entra(); r.StatusCode != http.StatusOK {
		t.Fatalf("token: %d", r.StatusCode)
	}
	m.luis.quiere(m.tel.abre(m.luis, campos{"path": "/papeles/doc/1"}), http.StatusSeeOther, "/papeles/doc/1")
	c.noLlega("sesión de antes", func() contesta { return m.luis.get("/papeles/doc/1") })
	// La app sigue entrando a la API con su token.
	if r := c.api("papeles/docs.list", m.tel.tok, campos{}); r.StatusCode != http.StatusOK {
		t.Errorf("la app: %d %s", r.StatusCode, r.texto)
	}
	n.quiere(n.envia("/papeles/_confirmar?next=%2Fpapeles%2Fdoc%2F1", "/papeles/_confirmar", url.Values{"next": {"/papeles/doc/1"}, "code": {c.codigo(m.secreto)}}), http.StatusSeeOther, "/papeles/doc/1")
	c.abre(n, "/papeles/doc/1")
}

// Quitarlo pide lo mismo que abrir: si no, no serviría de nada.
func TestQuitarElConfirmar(t *testing.T) {
	c := papelesDeDos(t)
	c.pon(c.luis, "ask-on")
	csrf := reCSRF.FindStringSubmatch(c.luis.get("/_cuenta").texto)[1]
	c.reloj.pasa(pasado)
	c.luis.quiere(c.luis.get(aAjuste), http.StatusSeeOther, "/_confirmar?next=%2F_cuenta%2Fconfirmar")
	c.luis.quiere(c.luis.post("/_cuenta", url.Values{"csrf": {csrf}, "action": {"ask-off"}}), http.StatusSeeOther, "/_confirmar?next=%2F_cuenta%2Fconfirmar")
	if r := c.luis.post("/_cuenta", url.Values{"csrf": {"otro"}, "action": {"ask-off"}}); r.StatusCode != http.StatusForbidden {
		t.Errorf("sin el token del formulario: %d", r.StatusCode)
	}
	c.noLlega("sigue puesto", func() contesta { return c.luis.get(unFicha) })
	c.luis.quiere(c.luis.confirma(c.deLuis, aAjuste), http.StatusSeeOther, aAjuste)
	c.pon(c.luis, "ask-off")
	c.reloj.pasa(pasado)
	c.abre(c.luis, unFicha)
	if ev := strings.Join(c.eventos(), " "); !strings.Contains(ev, "confirmar_apps_puesto") || !strings.Contains(ev, "confirmar_apps_quitado") {
		t.Errorf("auditoría: %s", ev)
	}
}

// El fichero: aguanta un reinicio, una vuelta a la versión anterior y reparar las cuentas; no
// pasa a otra cuenta del mismo nombre, y si no se entiende, se pide.
func TestFicheroDelConfirmar(t *testing.T) {
	c := papelesDeDos(t)
	c.pon(c.luis, "ask-on")
	reescribe2c[cuenta](c.instalacion, "gateway-accounts.json", nil)
	c.arranca()
	c.ponApps()
	c.luis.base, c.ana.base = c.gw.URL, c.gw.URL
	c.reloj.pasa(pasado)
	c.noLlega("tras reiniciar", func() contesta { return c.luis.get(unFicha) })

	bueno := c.lee(ficheroC)
	os.WriteFile(c.fichero(ficheroC), []byte("{roto"), 0o600)
	c.noLlega("roto", func() contesta { return c.luis.get(unFicha) })
	c.noLlega("roto, otra cuenta", func() contesta { return c.ana.get(unFicha) })
	c.ana.quiere(c.ana.confirma(c.deAna, unFicha), http.StatusSeeOther, unFicha)
	c.abre(c.ana, unFicha)
	if r := c.ana.envia(aAjuste, "/_cuenta", url.Values{"action": {"ask-off"}}); r.StatusCode != http.StatusInternalServerError || c.lee(ficheroC) != "{roto" {
		t.Errorf("encima de uno roto: %d", r.StatusCode)
	}
	os.WriteFile(c.fichero(ficheroC), []byte(bueno), 0o600)

	c.g.repaso(c.reloj.now())
	if c.lee(ficheroC) != bueno {
		t.Error("el repaso toca el de una cuenta que sigue")
	}
	if err := c.g.users.update("luis", func(x *appUser) error { x.Created = x.Created.Add(time.Hour); return nil }); err != nil {
		t.Fatal(err)
	}
	u, _ := c.g.users.get("luis")
	if c.g.cuentas.confirmar.puesto("luis", u) {
		t.Error("lo hereda otra cuenta con el mismo nombre")
	}
	c.g.repaso(c.reloj.now())
	if s := c.lee(ficheroC); strings.Contains(s, "luis") {
		t.Errorf("no se olvida el de una cuenta que ya no está: %s", s)
	}
}

// Sin código de verificación no hay con qué confirmar: no se puede poner.
func TestConfirmarSinCodigo(t *testing.T) {
	c := papelesDeDos(t)
	clave, err := c.g.users.create("eloy", "Eloy", []string{"papeles"}, "usuario")
	if err != nil {
		t.Fatal(err)
	}
	c.g.repaso(c.reloj.now())
	n := c.persona()
	c.entra(n, "eloy", clave, nil)
	r := n.get(aAjuste)
	if r.StatusCode != http.StatusOK || strings.Contains(r.texto, "ask-on") || !strings.Contains(r.texto, "/_cuenta/codigo") || strings.Contains(r.texto, "Cartera") {
		t.Fatalf("%d %.900s", r.StatusCode, r.texto)
	}
	csrf := reCSRF.FindStringSubmatch(n.get("/_cuenta").texto)[1]
	if r := n.post("/_cuenta", url.Values{"csrf": {csrf}, "action": {"ask-on"}}); r.StatusCode != http.StatusConflict {
		t.Errorf("%d", r.StatusCode)
	}
	c.abre(n, "/papeles/")
}
