package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/identidad"
	"homeserver/platform/proxykey"
)

// dossierFalso contesta como el de verdad (comprobado con su código y con su librería de MCP):
// el MCP, por eventos y solo si se aceptan las dos formas; la ruta de los PDF, 401 y una cookie
// la primera vez.
type dossierFalso struct {
	mu       sync.Mutex
	estados  map[string]string // id → estado, por su nombre
	fallo    string            // lo que contestan sus herramientas, si no va
	conCola  bool              // sabe dar lo que hay por validar
	colaMal  bool              // y falla al darlo
	pedidos  []string          // herramienta y argumentos, o la ruta del PDF
	cab      http.Header       // de la última
	apagado  bool              // el conector, en sus ajustes
	pdf      string
	sinSuJar bool // no abre sesión: no cree a la pasarela
}

func (d *dossierFalso) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cab = r.Header
	switch {
	case r.URL.Path == "/api/pdf" && r.Method == http.MethodGet:
		if _, err := r.Cookie("dossier_session"); err != nil {
			if !d.sinSuJar {
				http.SetCookie(w, &http.Cookie{Name: "dossier_session", Value: "suya", Path: "/", HttpOnly: true})
			}
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		d.pedidos = append(d.pedidos, r.URL.RequestURI())
		if d.estados[r.URL.Query().Get("application")] == "" || r.URL.Query().Get("doc") != "resume" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `attachment; filename="Ana_Prueba_CV.pdf"`)
		io.WriteString(w, d.pdf)
	case r.URL.Path == "/api/mcp" && r.Method == http.MethodPost && !d.apagado:
		if a := r.Header.Get("Accept"); !strings.Contains(a, "application/json") || !strings.Contains(a, "text/event-stream") {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		var in struct {
			Method string
			Params struct {
				Name      string
				Arguments json.RawMessage
			}
		}
		json.NewDecoder(r.Body).Decode(&in)
		d.pedidos = append(d.pedidos, in.Params.Name+" "+string(in.Params.Arguments))
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", d.herramienta(in.Params.Name, in.Params.Arguments))
	default:
		d.pedidos = append(d.pedidos, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (d *dossierFalso) herramienta(nombre string, args json.RawMessage) string {
	da := func(texto string, mal bool) string {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"isError": mal, "content": []any{map[string]string{"type": "text", "text": texto}}}})
		return string(b)
	}
	if d.fallo != "" {
		return da(d.fallo, true)
	}
	var in struct{ ID, Status string }
	json.Unmarshal(args, &in)
	switch nombre {
	case "list_applications":
		return da(`[
  {"id":"cmuno","title":"Diseño en Ejemplo","company":"Ejemplo S. L.","role":"Diseñadora de producto","location":"Madrid","status":"Interview","updated":"2026-12-20","posting":"https://empleo.example/1","link":"http://127.0.0.1/applications/cmuno"},
  {"id":"cmdos","title":"Una con un título larguísimo que no cabe en una línea ni en dos, con su nombre legal entero y todo lo demás","company":"","role":"","location":"","status":"No response","updated":"2026-11-02","link":"http://127.0.0.1/applications/cmdos"}]`, false)
	case "get_application":
		if d.estados[in.ID] == "" {
			return da("That application no longer exists.", true)
		}
		if in.ID == "cmdos" { // sin nada de lo que puede faltar, y con una dirección que no se abre
			return da(`{"id":"cmdos","title":"Otra","company":"","role":"","location":"","mode":"","salary":"","status":"`+d.estados[in.ID]+`","posting_url":"javascript:alert(1)","posting":"","match":null,"resume":"","cover_letter":"","link":"x"}`, false)
		}
		return da(`{"id":"cmuno","title":"Diseño en Ejemplo","company":"Ejemplo S. L.","role":"Diseñadora de producto","location":"Madrid","mode":"Híbrido","salary":"30.000–35.000 €","status":"`+d.estados[in.ID]+`",
 "posting_url":"https://empleo.example/1","posting":"Buscamos a alguien.\n\nQue sepa dibujar.",
 "match":{"items":[{"requirement":"Tres años de experiencia","result":"covered","skill":null,"experienceIds":[],"note":"Cuatro en Taller de Prueba","mustHave":true,"addable":null},{"requirement":"Alemán","result":"gap","skill":null,"experienceIds":[],"note":null}]},
 "resume":"## Resumen\nTexto privado del currículum","cover_letter":"","link":"x"}`, false)
	case "set_application_status":
		d.estados[in.ID] = strings.ReplaceAll(in.Status[:1]+strings.ToLower(in.Status[1:]), "_", " ")
		return da(`{"id":"`+in.ID+`","status":"`+d.estados[in.ID]+`","changed":true}`, false)
	case "dossier_queue_list":
		if d.colaMal {
			return da("secreto de la base", true)
		}
		if d.conCola {
			return da(`{"items":[
 {"application_id":"cmtres","role":"Ilustradora","company":"Otra S. A.","odds":7,"verdict":"Encaja casi todo, salvo el idioma.","warnings":["Es una agencia"],"stage":"needs-you","closed":false,"deadline":"2027-01-10","open_url":"https://empleo.example/3","questions":2},
 {"application_id":"cmcuatro","role":"Maquetadora","company":"","odds":null,"verdict":"","warnings":[],"stage":"queued","closed":true,"deadline":null,"open_url":"","questions":0}]}`, false)
		}
	}
	return `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"Tool ` + nombre + ` not found"}}`
}

// ve da lo que se le ha pedido desde la última vez.
func (d *dossierFalso) ve() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.pedidos
	d.pedidos = nil
	return p
}

func (d *dossierFalso) cambia(f func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f()
}

// conDossier es el móvil de Luis, que tiene Dossier.
func conDossier(t *testing.T) (*conMovil, *dossierFalso) {
	t.Helper()
	c := movilDeLuis(t)
	d := &dossierFalso{estados: map[string]string{"cmuno": "Interview", "cmdos": "No response"}, pdf: "%PDF-1.4 de mentira"}
	c.g.apps[appDossier] = appSpec{Name: appDossier, Port: portOf(t, atiende(t, d.ServeHTTP)), Kind: "node", Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443, MCP: "/api/mcp"}}
	c.g.users.update("luis", func(u *appUser) error { u.Apps = append(u.Apps, appDossier); return nil })
	return c, d
}

func (c *conMovil) dossier(op string, in any) contesta { return c.api("dossier/"+op, c.tel.tok, in) }

func TestDossierEjemplos(t *testing.T) {
	c, d := conDossier(t)
	ejemplo := func(nombre string, r contesta) {
		t.Helper()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", nombre, r.StatusCode, r.texto)
		}
		cabecerasBuenas(t, r.Response)
		apptest.Fixture(t, "dossier", nombre, []byte(r.texto))
	}
	ejemplo("home.get-sin-ofertas", c.dossier("home.get", campos{}))
	d.cambia(func() { d.conCola = true })
	ejemplo("home.get", c.dossier("home.get", campos{}))
	// Si solo fallan las ofertas, las candidaturas llegan igual.
	d.cambia(func() { d.colaMal = true })
	ejemplo("home.get-fallan-las-ofertas", c.dossier("home.get", campos{}))
	ejemplo("application.get", c.dossier("application.get", campos{"id": "cmuno"}))
	ejemplo("application.get-minima", c.dossier("application.get", campos{"id": "cmdos"}))
	ejemplo("application.mark", c.dossier("application.mark", campos{"id": "cmuno", "from": "interview", "status": "offer"}))
	ejemplo("application.mark-ya-no-esta", c.dossier("application.mark", campos{"id": "cmnada", "from": "sent", "status": "offer"}))
}

// A Dossier le llega quién es, con la clave, y nada de lo que trae el móvil.
func TestDossierIdentidad(t *testing.T) {
	c, d := conDossier(t)
	clave := conFirma(t, c.harness)
	mira := func(que string) {
		t.Helper()
		if h := d.cab; h.Get("X-Auth-User") != "luis" || h.Get(proxykey.Header) != clave || h.Get("Authorization") != "" || h.Get(identidad.Header) != "" {
			t.Errorf("%s: %v", que, h)
		}
	}
	for op, in := range map[string]campos{"home.get": {}, "application.pdf": {"id": "cmuno", "doc": "resume"}} {
		if r := c.dossier(op, in); r.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", op, r.StatusCode, r.texto)
		}
		mira(op)
	}
}

// Quien no tiene Dossier no llega, y a lo que no está en la lista no llega nadie.
func TestDossierQuienYQue(t *testing.T) {
	c, d := conDossier(t)
	for _, op := range []string{"settings.get", "settings.update", "secret.set", "profile.get", "application.delete", "application.list", "tools.call", "changes"} {
		c.dice(c.dossier(op, campos{}), http.StatusNotFound, "not_found")
	}
	for _, ruta := range []string{"/api/v1/dossier/file/pdf/01234567-89ab-cdef-0123-456789abcdef", "/api/v1/dossier/home.get"} { // con GET, nada
		if status := pideCrudo(t, c.gw.URL, "GET "+ruta, c.tel.tok); status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
			t.Errorf("GET %s: %d", ruta, status)
		}
	}
	c.dice(c.api("dossier/home.get", "", campos{}), http.StatusUnauthorized, "unauthenticated")
	c.g.users.update("luis", func(u *appUser) error {
		u.Apps = slices.DeleteFunc(u.Apps, func(a string) bool { return a == appDossier })
		return nil
	})
	for op := range opsDossier {
		c.dice(c.dossier(op, campos{}), http.StatusForbidden, "forbidden")
	}
	if p := d.ve(); len(p) > 0 {
		t.Errorf("ha llegado %q", p)
	}
	delete(c.g.apps, appDossier)
	c.dice(c.dossier("home.get", campos{}), http.StatusNotFound, "not_found")
}

// Solo la app. Un token de servicio no es nadie, y Dossier no lo sabe: se lo daría todo.
func TestDossierSoloLaApp(t *testing.T) {
	c, d := conDossier(t)
	token := func(name, user string, apps ...string) string {
		tok, err := c.g.tokens.create(name, user, apps, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + tok
	}
	deLuis := token("de-luis", "luis", appDossier)
	sesion := c.luis.galleta[appCookie]
	if sesion == "" {
		t.Fatal("Luis no ha entrado")
	}
	for op := range opsDossier {
		for que, k := range map[string]struct {
			cab    map[string]string
			status int
		}{
			"token de servicio":  {map[string]string{"Authorization": token("robot-"+strings.ReplaceAll(op, ".", "-"), "", appDossier)}, http.StatusForbidden},
			"token de Luis":      {map[string]string{"Authorization": deLuis}, http.StatusForbidden},
			"token de otra app":  {map[string]string{"Authorization": token("otra-"+strings.ReplaceAll(op, ".", "-"), "luis", "hola")}, http.StatusUnauthorized},
			"DAV":                {map[string]string{"Authorization": "Basic " + basic("luis", strings.TrimPrefix(deLuis, "Bearer "))}, http.StatusUnauthorized},
			"navegador":          {map[string]string{"Cookie": appCookie + "=" + sesion, "Sec-Fetch-Site": "same-origin"}, http.StatusForbidden},
			"puerto de Dossier":  {map[string]string{"Cookie": appCookie + "=" + sesion, "Sec-Fetch-Site": "same-site"}, http.StatusForbidden},
			"dice que es la app": {map[string]string{"Authorization": deLuis, "X-Auth-Via": "app", "X-Auth-User": "luis"}, http.StatusForbidden},
		} {
			req, _ := http.NewRequest("POST", c.gw.URL+"/api/v1/dossier/"+op, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Forwarded-For", "192.0.2.7")
			for n, v := range k.cab {
				req.Header.Set(n, v)
			}
			resp, err := http.DefaultTransport.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			if resp.Body.Close(); resp.StatusCode != k.status {
				t.Errorf("%s, %s: %d, quiero %d", que, op, resp.StatusCode, k.status)
			}
		}
	}
	if p := d.ve(); len(p) > 0 {
		t.Errorf("ha llegado %q", p)
	}
}

// contestaCrudo pone en el puerto de Dossier algo que contesta eso, sea lo que sea.
func (c *conMovil) contestaCrudo(t *testing.T, texto string) {
	c.g.apps[appDossier] = appSpec{Name: appDossier, Kind: "node", Port: portOf(t, atiende(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if con, _, err := w.(http.Hijacker).Hijack(); err == nil {
			io.WriteString(con, texto)
			con.Close()
		}
	}))}
}

// Lo que no se entiende, ni se enseña ni se apunta, ni se da por bueno; y de una respuesta sin fin
// se lee hasta el tope.
func TestDossierContestaMal(t *testing.T) {
	c, _ := conDossier(t)
	var log bytes.Buffer
	c.g.log = slog.New(slog.NewTextHandler(&log, nil))
	herramienta := func(texto string) string {
		b, _ := json.Marshal(texto)
		return "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n\r\n" + `{"result":{"content":[{"text":` + string(b) + `}]}}`
	}
	for que, texto := range map[string]string{
		"cabecera":       "HTTP/1.1 200 OK\r\nsecreto sin dos puntos\r\n\r\n",
		"estado":         "HTTP/1.1 secreto x\r\n\r\n",
		"redirección":    "HTTP/1.1 303 See Other\r\nLocation: http://[secreto\r\n\r\n",
		"otra dirección": "HTTP/1.1 303 See Other\r\nLocation: /login?next=secreto\r\n\r\n",
		"texto":          "HTTP/1.1 200 OK\r\n\r\nsecreto",
		"cortada":        "HTTP/1.1 200 OK\r\nContent-Length: 900\r\n\r\nsecreto",
		"nada":           herramienta("null"),
		"otra":           herramienta(`{"id":"secreto","status":"Draft"}`),
		"enorme":         "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n\r\n" + strings.Repeat(" ", maxDossier) + strings.SplitN(herramienta(`{"id":"cmuno","status":"Interview"}`), "\r\n\r\n", 2)[1],
		"PDF enorme":     "HTTP/1.1 200 OK\r\n\r\n%PDF-" + strings.Repeat("x", maxPDF),
	} {
		c.contestaCrudo(t, texto)
		for op, in := range map[string]campos{"application.get": {"id": "cmuno"}, "application.mark": {"id": "cmuno", "from": "interview", "status": "offer"}, "application.pdf": {"id": "cmuno", "doc": "resume"}} {
			if r := c.dossier(op, in); r.StatusCode != http.StatusServiceUnavailable || strings.Contains(r.texto, "secreto") {
				t.Errorf("%s, %s: %d %.200s", que, op, r.StatusCode, r.texto)
			}
		}
		if s := log.String(); s == "" || strings.Contains(s, "secreto") || strings.Contains(s, "cmuno") {
			t.Errorf("%s, en el registro: %.600s", que, s)
		}
		log.Reset()
	}
}

// Un Dossier que no contesta no se lleva por delante la pasarela, y quien se cansa de esperar no
// deja un error suyo en el registro.
func TestDossierLento(t *testing.T) {
	c, _ := conDossier(t)
	var log bytes.Buffer
	c.g.log = slog.New(slog.NewTextHandler(&log, nil))
	dentro := make(chan struct{}, 2*maxALaVez)
	c.g.apps[appDossier] = appSpec{Name: appDossier, Kind: "node", Port: portOf(t, atiende(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body) // con el cuerpo leído, se entera de que se ha ido
		dentro <- struct{}{}
		<-r.Context().Done()
	}))}
	ctx, seCansan := context.WithCancel(context.Background())
	defer seCansan()
	for range maxALaVez {
		req, _ := http.NewRequestWithContext(ctx, "POST", c.gw.URL+"/api/v1/dossier/application.pdf", strings.NewReader(`{"id":"cmuno","doc":"resume"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.tel.tok)
		go http.DefaultTransport.RoundTrip(req)
	}
	for range maxALaVez {
		<-dentro
	}
	antes := time.Now()
	c.dice(c.dossier("home.get", campos{}), http.StatusServiceUnavailable, "unavailable")
	if d := time.Since(antes); d > esperaDossier/2 {
		t.Errorf("ha esperado %s", d)
	}
	seCansan()
	for fin := time.Now().Add(10 * time.Second); len(huecosDossier) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(fin) {
			t.Fatalf("quedan %d dentro", len(huecosDossier))
		}
	}
	if log.Len() > 0 {
		t.Errorf("en el registro: %s", log.String())
	}
}

func TestDossierMarca(t *testing.T) {
	c, d := conDossier(t)
	marca := func(id, from, status string) contesta {
		return c.dossier("application.mark", campos{"id": id, "from": from, "status": status})
	}
	const lee = `get_application {"id":"cmdos"}`
	for range 2 { // repetir no lo apunta otra vez
		if r := marca("cmdos", "no_response", "interview"); r.StatusCode != http.StatusOK || r.texto != `{"application":{"id":"cmdos","status":"interview"}}` {
			t.Fatalf("%d %s", r.StatusCode, r.texto)
		}
	}
	if p := d.ve(); !slices.Equal(p, []string{lee, `set_application_status {"id":"cmdos","status":"INTERVIEW"}`, lee}) {
		t.Errorf("%q", p)
	}
	// La han cambiado en la web mientras el móvil no tenía red: gana la web.
	c.dice(marca("cmdos", "no_response", "rejected"), http.StatusConflict, "conflict")
	if p := d.ve(); !slices.Equal(p, []string{lee}) || d.estados["cmdos"] != "Interview" {
		t.Errorf("%q, %q", p, d.estados["cmdos"])
	}
	// Los de dos palabras, también.
	if r := marca("cmdos", "interview", "no_response"); r.StatusCode != http.StatusOK || d.estados["cmdos"] != "No response" {
		t.Errorf("%d %s, %q", r.StatusCode, r.texto, d.estados["cmdos"])
	}
	d.ve()
	for _, mal := range []campos{{"id": "cmdos", "from": "no_response", "status": "borrada"}, {"id": "cmdos", "status": "sent"}, {"id": "cmdos", "from": "no_response", "status": "SENT"}, {"id": "cmdos", "from": "no_response", "status": "sent", "x": 1}} {
		c.dice(c.dossier("application.mark", mal), http.StatusBadRequest, "invalid_input")
	}
	if r := marca("../x", "sent", "offer"); r.texto != `{"application":null}` {
		t.Errorf("%s", r.texto)
	}
	if p := d.ve(); len(p) > 0 {
		t.Errorf("ha llegado %q", p)
	}
}

func TestDossierPDF(t *testing.T) {
	c, d := conDossier(t)
	pide := func(id, doc string) contesta { return c.dossier("application.pdf", campos{"id": id, "doc": doc}) }
	r := pide("cmuno", "resume")
	if h := r.Header; r.StatusCode != http.StatusOK || r.texto != d.pdf || h.Get("Content-Type") != "application/pdf" || h.Get("Cache-Control") != "no-store" ||
		!strings.Contains(h.Get("Content-Disposition"), "Ana_Prueba_CV.pdf") || len(h.Values("Set-Cookie")) > 0 {
		t.Fatalf("%d %q %v", r.StatusCode, r.texto, h)
	}
	if p := d.ve(); !slices.Equal(p, []string{"/api/pdf?application=cmuno&doc=resume"}) {
		t.Errorf("%q", p)
	}
	c.dice(pide("cmuno", "letter"), http.StatusNotFound, "not_found") // no tiene
	c.dice(pide("cmnada", "resume"), http.StatusNotFound, "not_found")
	d.ve()
	c.dice(pide("cmuno&doc=base", "resume"), http.StatusNotFound, "not_found")
	c.dice(pide("cmuno", "base"), http.StatusBadRequest, "invalid_input") // el del perfil, no
	if p := d.ve(); len(p) > 0 {
		t.Errorf("ha llegado %q", p)
	}
	d.cambia(func() { d.pdf = "<html>" })
	c.dice(pide("cmuno", "resume"), http.StatusServiceUnavailable, "unavailable")
	d.cambia(func() { d.sinSuJar = true })
	c.dice(pide("cmuno", "resume"), http.StatusServiceUnavailable, "unavailable")
}

// Si Dossier falla, se dice que no responde: ni que ya no está, que haría al móvil borrar lo
// suyo, ni por qué, que puede llevar un dato.
func TestDossierFalla(t *testing.T) {
	c, d := conDossier(t)
	var log bytes.Buffer
	c.g.log = slog.New(slog.NewTextHandler(&log, nil))
	mal := func() {
		t.Helper()
		for op, in := range map[string]campos{"home.get": {}, "application.get": {"id": "cmuno"}, "application.mark": {"id": "cmuno", "from": "interview", "status": "offer"}} {
			r := c.dossier(op, in)
			c.dice(r, http.StatusServiceUnavailable, "unavailable")
			if strings.Contains(r.texto, "secreto") {
				t.Errorf("cuenta por qué: %s", r.texto)
			}
		}
	}
	d.cambia(func() { d.fallo = "secreto de la base" })
	mal()
	d.cambia(func() { d.fallo, d.apagado = "", true })
	mal()
	c.g.apps[appDossier] = appSpec{Name: appDossier, Port: 1, Kind: "node"}
	mal()
	c.dice(c.dossier("application.pdf", campos{"id": "cmuno", "doc": "resume"}), http.StatusServiceUnavailable, "unavailable")
	if s := log.String(); s == "" || strings.Contains(s, "secreto") || strings.Contains(s, "cmuno") {
		t.Errorf("en el registro: %s", s)
	}
}
