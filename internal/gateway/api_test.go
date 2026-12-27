package gateway

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/identidad"
	"homeserver/platform/ops"
	"homeserver/platform/proxykey"
)

// appConOps es una app con operaciones de mentira: apunta lo que le llega y contesta lo que
// se le diga.
type appConOps struct {
	mu   sync.Mutex
	hits int
	r    *http.Request // la última
	body string
	resp func(w http.ResponseWriter, r *http.Request) // nil: {"ok":true}
}

func (a *appConOps) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(r.Body)
	a.mu.Lock()
	a.hits, a.r, a.body = a.hits+1, r, string(b)
	resp := a.resp
	a.mu.Unlock()
	if err != nil {
		return
	}
	if resp != nil {
		resp(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(cabeceraPedido, r.Header.Get(cabeceraPedido)) // como el motor
	io.WriteString(w, `{"ok":true}`)
}

func (a *appConOps) ultima() (int, *http.Request, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hits, a.r, a.body
}

func (a *appConOps) contesta(f func(http.ResponseWriter, *http.Request)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.resp = f
}

// puertaAPI es la pasarela con esa app, una cuenta que la tiene, otra que no y los tokens.
type puertaAPI struct {
	*harness
	app                            *appConOps
	ana, eva                       *http.Client // eva no tiene gastos
	deAna, deEva, robot, deOtraApp string
}

func nuevaPuertaAPI(t *testing.T) *puertaAPI {
	t.Helper()
	p := &puertaAPI{harness: newHarness(t), app: &appConOps{}}
	srv := httptest.NewServer(p.app)
	t.Cleanup(srv.Close)
	for _, name := range []string{"gastos", "libros"} { // libros no está en conAPI
		p.g.apps[name] = appSpec{Name: name, Port: portOf(t, srv)}
	}
	conFirma(t, p.harness)
	p.ana, p.eva = p.client(), p.client()
	p.appLogin(t, p.ana, "ana", []string{"gastos", "hola", "libros"}, "usuario")
	p.appLogin(t, p.eva, "eva", []string{"hola"}, "usuario")
	token := func(name, user string, apps ...string) string {
		tok, err := p.g.tokens.create(name, user, apps, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	p.deAna, p.deEva = token("de-ana", "ana", "gastos"), token("de-eva", "eva", "gastos")
	p.robot, p.deOtraApp = token("robot", "", "gastos"), token("otra", "ana", "hola")
	return p
}

const crear = "/api/v1/gastos/movement.create"

// pide manda una petición como la de un programa; cab puede cambiar o quitar («») lo que lleva.
func (p *puertaAPI) pide(t *testing.T, c *http.Client, method, ruta string, cuerpo io.Reader, cab map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, p.gw.URL+ruta, cuerpo)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range cab {
		if v == "" {
			req.Header.Del(k)
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body(t, resp)
}

// esError comprueba que la respuesta es un error de la API, y ninguna otra cosa.
func esError(t *testing.T, resp *http.Response, cuerpo string, status int, code string) {
	t.Helper()
	var e struct {
		Error struct {
			Code, Message string
			RequestID     string `json:"request_id"`
		}
	}
	if err := json.Unmarshal([]byte(cuerpo), &e); err != nil || resp.StatusCode != status || e.Error.Code != code {
		t.Errorf("contesta %d %q; quiero %d %s", resp.StatusCode, cuerpo, status, code)
		return
	}
	if e.Error.Message == "" || e.Error.RequestID == "" || resp.Header.Get(cabeceraPedido) != e.Error.RequestID {
		t.Errorf("error incompleto: %s, %s: %s", cuerpo, cabeceraPedido, resp.Header.Get(cabeceraPedido))
	}
	cabecerasBuenas(t, resp)
	if got := (&ops.Error{Code: code}).Status(); got != status && status != http.StatusMethodNotAllowed {
		t.Errorf("%s es un %d en platform/ops y un %d aquí", code, got, status)
	}
}

func cabecerasBuenas(t *testing.T, resp *http.Response) {
	t.Helper()
	h := resp.Header
	if h.Get("Cache-Control") != "no-store" || h.Get("Cross-Origin-Resource-Policy") != "same-origin" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("faltan cabeceras: %v", h)
	}
	if ct := h.Get("Content-Type"); ct != "application/json" && resp.StatusCode != http.StatusNotModified {
		t.Errorf("es %q", ct)
	}
	if len(h.Values(cabeceraPedido)) != 1 || h.Get("Location") != "" {
		t.Errorf("sobra o falta algo: %v", h)
	}
	for k := range h {
		if strings.HasPrefix(k, "Access-Control-") {
			t.Errorf("lleva %s", k)
		}
	}
}

// Quién entra, y con qué se queda fuera.
func TestAPIQuienEntra(t *testing.T) {
	p := nuevaPuertaAPI(t)
	aqui := "http://" + strings.TrimPrefix(p.gw.URL, "http://")
	host, _, _ := net.SplitHostPort(strings.TrimPrefix(p.gw.URL, "http://"))
	bearer := func(tok string, mas ...string) map[string]string {
		m := map[string]string{"Authorization": "Bearer " + tok}
		for i := 0; i < len(mas); i += 2 {
			m[mas[i]] = mas[i+1]
		}
		return m
	}
	nadie := p.client()
	for name, k := range map[string]struct {
		c      *http.Client
		cab    map[string]string
		status int
		code   string
		user   string // si pasa, quién es para la app
	}{
		"nadie":                               {c: nadie, status: 401, code: "unauthenticated"},
		"nadie, desde un navegador":           {c: nadie, cab: map[string]string{"Accept": navegador, "Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "navigate"}, status: 401, code: "unauthenticated"},
		"cookie, de una página de aquí":       {c: p.ana, cab: map[string]string{"Sec-Fetch-Site": "same-origin"}, status: 200, user: "ana"},
		"cookie, con Origin y sin lo otro":    {c: p.ana, cab: map[string]string{"Origin": aqui}, status: 200, user: "ana"},
		"cookie, sin decir de dónde":          {c: p.ana, status: 403, code: "forbidden"},
		"cookie, desde otra web":              {c: p.ana, cab: map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://malo.example"}, status: 403, code: "forbidden"},
		"cookie, desde otra que miente":       {c: p.ana, cab: map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://malo.example"}, status: 403, code: "forbidden"},
		"cookie, desde el puerto de Dossier":  {c: p.ana, cab: map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "http://" + host + ":8443"}, status: 403, code: "forbidden"},
		"cookie, Dossier en uno antiguo":      {c: p.ana, cab: map[string]string{"Origin": "http://" + host + ":8443"}, status: 403, code: "forbidden"},
		"cookie, escrita en la barra":         {c: p.ana, cab: map[string]string{"Sec-Fetch-Site": "none"}, status: 403, code: "forbidden"},
		"cookie, origen nulo":                 {c: p.ana, cab: map[string]string{"Origin": "null"}, status: 403, code: "forbidden"},
		"cuenta sin la app":                   {c: p.eva, cab: map[string]string{"Sec-Fetch-Site": "same-origin"}, status: 403, code: "forbidden"},
		"token de ana":                        {c: nadie, cab: bearer(p.deAna), status: 200, user: "ana"},
		"token de ana, con la cookie de eva":  {c: p.eva, cab: bearer(p.deAna), status: 200, user: "ana"},
		"token de servicio":                   {c: nadie, cab: bearer(p.robot), status: 200, user: "token:robot"}, // el motor le dirá que no es nadie
		"token de quien no tiene la app":      {c: nadie, cab: bearer(p.deEva), status: 401, code: "unauthenticated"},
		"token de otra app":                   {c: nadie, cab: bearer(p.deOtraApp), status: 401, code: "unauthenticated"},
		"token malo con cookie buena":         {c: p.ana, cab: bearer("hs_inventado", "Sec-Fetch-Site", "same-origin"), status: 401, code: "unauthenticated"},
		"token vacío con cookie buena":        {c: p.ana, cab: map[string]string{"Authorization": "Bearer ", "Sec-Fetch-Site": "same-origin"}, status: 401, code: "unauthenticated"},
		"en minúsculas con cookie buena":      {c: p.ana, cab: map[string]string{"Authorization": "bearer " + p.deAna, "Sec-Fetch-Site": "same-origin"}, status: 401, code: "unauthenticated"},
		"Basic bueno con cookie buena":        {c: p.ana, cab: map[string]string{"Authorization": "Basic " + basic("ana", p.deAna), "Sec-Fetch-Site": "same-origin"}, status: 401, code: "unauthenticated"},
		"token bueno, desde otra web":         {c: nadie, cab: bearer(p.deAna, "Sec-Fetch-Site", "cross-site", "Origin", "https://malo.example"), status: 200, user: "ana"},
		"token bueno, y dice que es otra":     {c: nadie, cab: bearer(p.deAna, "X-Auth-User", "eva", "X-Auth-Role", "admin", identidad.HeaderInterna, "v1.e30.AAAA", proxykey.Header, "falsa"), status: 200, user: "ana"},
		"no es JSON":                          {c: nadie, cab: bearer(p.deAna, "Content-Type", "text/plain"), status: 400, code: "invalid_input"},
		"un formulario":                       {c: nadie, cab: bearer(p.deAna, "Content-Type", "application/x-www-form-urlencoded"), status: 400, code: "invalid_input"},
		"sin decir qué es":                    {c: nadie, cab: bearer(p.deAna, "Content-Type", ""), status: 400, code: "invalid_input"},
		"JSON con su juego de caracteres":     {c: nadie, cab: bearer(p.deAna, "Content-Type", "application/json; charset=utf-8"), status: 200, user: "ana"},
		"cookie con el tipo que no pregunta":  {c: p.ana, cab: map[string]string{"Sec-Fetch-Site": "same-origin", "Content-Type": "text/plain;application/json"}, status: 400, code: "invalid_input"},
		"cookie de otra web, tipo texto":      {c: p.ana, cab: map[string]string{"Sec-Fetch-Site": "cross-site", "Content-Type": "text/plain"}, status: 403, code: "forbidden"},
		"cabeceras de identidad y sin cuenta": {c: nadie, cab: map[string]string{"X-Auth-User": "ana", proxykey.Header: "falsa"}, status: 401, code: "unauthenticated"},
	} {
		t.Run(name, func(t *testing.T) {
			antes, _, _ := p.app.ultima()
			cab := map[string]string{cabeceraPedido: "el-de-fuera"}
			for c, v := range k.cab {
				cab[c] = v
			}
			resp, cuerpo := p.pide(t, k.c, "POST", crear+"?token=x", strings.NewReader(`{"a":1}`), cab)
			hits, r, llego := p.app.ultima()
			if k.code != "" {
				if hits != antes {
					t.Error("ha llegado a la app")
				}
				esError(t, resp, cuerpo, k.status, k.code)
				return
			}
			if resp.StatusCode != k.status || cuerpo != `{"ok":true}` || hits != antes+1 || llego != `{"a":1}` {
				t.Fatalf("%d %q; a la app %d veces %q", resp.StatusCode, cuerpo, hits-antes, llego)
			}
			cabecerasBuenas(t, resp)
			// A la app, como todo lo suyo: ni credenciales, ni la dirección, ni lo que diga ser.
			if r.URL.Path != "/api/v1/movement.create" || r.URL.RawQuery != "" || r.Method != "POST" {
				t.Errorf("llega a %s %s", r.Method, r.URL)
			}
			h := r.Header
			if h.Get("X-Auth-User") != k.user || h.Get("Authorization") != "" || h.Get("Cookie") != "" || h.Get(identidad.HeaderInterna) != "" ||
				h.Get(identidad.Header) == "" || h.Get(proxykey.Header) == "falsa" || h.Get("X-Forwarded-Prefix") != "/gastos" {
				t.Errorf("a la app: %v", h)
			}
			if id := h.Get(cabeceraPedido); id == "" || id == "el-de-fuera" || id != resp.Header.Get(cabeceraPedido) {
				t.Errorf("a la app le llega el pedido %q; a quien llama, %q", id, resp.Header.Get(cabeceraPedido))
			}
		})
	}

	// Una cuenta desactivada se queda fuera al momento, con lo que sea.
	p.g.users.update("ana", func(u *appUser) error { u.Disabled = true; return nil })
	for name, cab := range map[string]map[string]string{"cookie": {"Sec-Fetch-Site": "same-origin"}, "token": bearer(p.deAna)} {
		resp, cuerpo := p.pide(t, p.ana, "POST", crear, strings.NewReader(`{}`), cab)
		if resp.StatusCode != 401 {
			t.Errorf("desactivada, con %s:", name)
		}
		esError(t, resp, cuerpo, 401, "unauthenticated")
	}
}

func basic(user, pass string) string {
	r, _ := http.NewRequest("GET", "/", nil)
	r.SetBasicAuth(user, pass)
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Basic ")
}

// Solo contestan las apps con operaciones, solo a POST y solo por esta puerta.
func TestAPIRutas(t *testing.T) {
	p := nuevaPuertaAPI(t)
	p.g.retiradas = []string{"vieja"}
	conAPI["vieja"] = true // aunque tuviera operaciones: está retirada
	defer delete(conAPI, "vieja")
	de := map[string]string{"Authorization": "Bearer " + p.deAna}
	todo, err := p.g.tokens.create("todo", "ana", []string{"*"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	conTodo := map[string]string{"Authorization": "Bearer " + todo}
	for _, k := range []struct {
		method, ruta string
		status       int
		code         string
	}{
		{"POST", "/api/v1/libros/book.list", 404, "not_found"},
		{"POST", "/api/v1/nada/book.list", 404, "not_found"},
		{"POST", "/api/v1/vieja/item.list", 404, "not_found"},
		{"POST", "/api/v1/gastos", 404, "not_found"},
		{"POST", "/api/v1/gastos/", 404, "not_found"},
		{"POST", "/api/v1/gastos/movement", 404, "not_found"},
		{"POST", "/api/v1/gastos/movement.create/x", 404, "not_found"},
		{"POST", "/api/v1/gastos/movement.create%2F..%2F..%2Finterno", 404, "not_found"},
		{"POST", "/api/v1/gastos/%2e%2e%2finterno%2fhoy", 404, "not_found"},
		{"POST", "/api/v1/Gastos/movement.create", 404, "not_found"},
		{"POST", "/api/v2/gastos/movement.create", 404, "not_found"},
		{"POST", "/api/", 404, "not_found"},
		{"GET", crear, 405, "invalid_input"},
		{"PUT", crear, 405, "invalid_input"},
		{"OPTIONS", crear, 405, "invalid_input"},
		{"POST", "/api/v1/gastos/changes", 200, ""},
	} {
		resp, cuerpo := p.pide(t, p.client(), k.method, k.ruta, strings.NewReader("{}"), conTodo)
		if k.code == "" {
			if resp.StatusCode != k.status {
				t.Errorf("%s %s: %d %s", k.method, k.ruta, resp.StatusCode, cuerpo)
			}
			continue
		}
		esError(t, resp, cuerpo, k.status, k.code)
		if t.Failed() {
			t.Fatalf("en %s %s", k.method, k.ruta)
		}
		if k.status == 405 && resp.Header.Get("Allow") != "POST" {
			t.Errorf("%s: Allow %q", k.method, resp.Header.Get("Allow"))
		}
	}

	// Por la ruta de la app no se llega, se escriba como se escriba. Sin limpiar por el
	// camino: el cliente de Go resolvería los «..».
	hits, _, _ := p.app.ultima()
	for _, ruta := range []string{
		"/gastos/api/v1/movement.create", "/gastos/api/v1", "/gastos/api/v1/", "/gastos//api/v1/movement.create", "/gastos/./api/v1/movement.create",
		"/gastos/x/../api/v1/movement.create", "/gastos/api%2Fv1%2Fmovement.create", "/gastos/x%2F..%2Fapi/v1/movement.create", "/gastos/%2e/api/v1/movement.create",
		"/g%61stos/%61pi/v1/movement.create", "/gastos/api/v1/interno/..", "/gastos/api//v1/movement.create", "//gastos/api/v1/movement.create",
	} {
		if status := pideCrudo(t, p.gw.URL, "POST "+ruta, p.deAna); status != 404 && status != 307 && status != 301 {
			t.Errorf("%s: %d", ruta, status)
		}
	}
	if ahora, r, _ := p.app.ultima(); ahora != hits {
		t.Errorf("ha llegado a la app: %s", r.URL)
	}
	// Lo demás de la app sigue como estaba, también lo que se le parece.
	for _, ruta := range []string{"/gastos/api/v10/x", "/gastos/api/avisos", "/gastos/api"} {
		if resp, _ := p.pide(t, p.client(), "POST", ruta, strings.NewReader("{}"), de); resp.StatusCode != 200 {
			t.Errorf("%s: %d", ruta, resp.StatusCode)
		}
	}
	// Nadie puede llamarse así.
	fich := t.TempDir() + "/apps.json"
	os.WriteFile(fich, []byte(`{"apps":[{"name":"api","port":1}]}`), 0o600)
	if cat, err := loadApps(fich); err != nil || len(cat.apps) != 0 {
		t.Errorf("una app puede llamarse «api»: %v %v", cat.apps, err)
	}
	if !slices.IsSorted(AppsConAPI()) || !slices.Contains(AppsConAPI(), "gastos") {
		t.Errorf("AppsConAPI: %v", AppsConAPI())
	}
}

// pideCrudo manda la línea de petición tal cual.
func pideCrudo(t *testing.T, base, linea, token string) int {
	t.Helper()
	u, _ := url.Parse(base)
	c, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	io.WriteString(c, linea+" HTTP/1.1\r\nHost: "+u.Host+"\r\nAuthorization: Bearer "+token+"\r\nContent-Type: application/json\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(linea, err)
	}
	return resp.StatusCode
}

// La auditoría: un token malo queda apuntado, y con una app inventada nadie la llena.
func TestAPIAuditoria(t *testing.T) {
	p := nuevaPuertaAPI(t)
	apuntados := func() int {
		b, _ := os.ReadFile(p.g.audit.fallos())
		return strings.Count(string(b), "token_rechazado")
	}
	malo := map[string]string{"Authorization": "Bearer hs_inventado"}
	p.pide(t, p.client(), "POST", "/api/v1/inventada/x.y", strings.NewReader("{}"), malo)
	if n := apuntados(); n != 0 {
		t.Errorf("con una app inventada: %d", n)
	}
	p.pide(t, p.client(), "POST", crear, strings.NewReader("{}"), malo)
	if n := apuntados(); n != 1 {
		t.Errorf("un token malo se apunta %d veces", n)
	}
	b, _ := os.ReadFile(p.g.audit.fallos())
	if strings.Contains(string(b), "hs_inventado") || strings.Contains(string(b), "movement") {
		t.Errorf("la auditoría cuenta de más: %s", b)
	}
}

func TestAPITamano(t *testing.T) {
	p := nuevaPuertaAPI(t)
	de := map[string]string{"Authorization": "Bearer " + p.deAna}
	justo := `{"a":"` + strings.Repeat("x", cuerpoAPI-8) + `"}`
	if resp, cuerpo := p.pide(t, p.client(), "POST", crear, strings.NewReader(justo), de); resp.StatusCode != 200 {
		t.Errorf("con 64 KiB justos: %d %s", resp.StatusCode, cuerpo)
	}
	grande := justo + " "
	resp, cuerpo := p.pide(t, p.client(), "POST", crear, strings.NewReader(grande), de)
	esError(t, resp, cuerpo, 413, "payload_too_large")
	// Sin decir cuánto ocupa.
	resp, cuerpo = p.pide(t, p.client(), "POST", crear, io.MultiReader(strings.NewReader(grande), strings.NewReader(grande)), de)
	esError(t, resp, cuerpo, 413, "payload_too_large")
}

// 120 por minuto, por token y por cuenta: quien se pasa no deja sin sitio a otro.
func TestAPILimite(t *testing.T) {
	p := nuevaPuertaAPI(t)
	ahora := time.Now()
	p.g.now = func() time.Time { return ahora }
	pide := func(tok string) (*http.Response, string) {
		return p.pide(t, p.ana, "POST", crear, strings.NewReader("{}"), map[string]string{"Authorization": "Bearer " + tok})
	}
	for i := range maxAPI {
		if resp, cuerpo := pide(p.deAna); resp.StatusCode != 200 {
			t.Fatalf("la %d: %d %s", i+1, resp.StatusCode, cuerpo)
		}
	}
	resp, cuerpo := pide(p.deAna)
	esError(t, resp, cuerpo, 429, "rate_limited")
	if s, _ := strconv.Atoi(resp.Header.Get("Retry-After")); s != 10 {
		t.Errorf("Retry-After %q", resp.Header.Get("Retry-After"))
	}
	if resp, _ := pide(p.robot); resp.StatusCode != 200 {
		t.Errorf("otro token: %d", resp.StatusCode)
	}
	if resp, _ := p.pide(t, p.ana, "POST", crear, strings.NewReader("{}"), map[string]string{"Sec-Fetch-Site": "same-origin"}); resp.StatusCode != 200 {
		t.Errorf("la cuenta, con su sesión: %d", resp.StatusCode)
	}
	ahora = ahora.Add(ventanaAPI)
	if resp, _ := pide(p.deAna); resp.StatusCode != 200 {
		t.Errorf("un minuto después: %d", resp.StatusCode)
	}
}

// Lo que contesta la app llega tal cual; si no contesta, o contesta otra cosa, el error es
// el de siempre y se puede repetir.
func TestAPIRespuestas(t *testing.T) {
	p := nuevaPuertaAPI(t)
	de := map[string]string{"Authorization": "Bearer " + p.deAna, "If-None-Match": `W/"abc"`, "Idempotency-Key": "0123456789abcdef"}
	pide := func() (*http.Response, string) {
		return p.pide(t, p.client(), "POST", crear, strings.NewReader("{}"), de)
	}
	p.app.contesta(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != `W/"abc"` || r.Header.Get("Idempotency-Key") == "" {
			t.Errorf("no llegan las cabeceras de la API: %v", r.Header)
		}
		w.Header().Set("ETag", `W/"abc"`)
		w.WriteHeader(http.StatusNotModified)
	})
	if resp, cuerpo := pide(); resp.StatusCode != 304 || cuerpo != "" || resp.Header.Get("ETag") != `W/"abc"` {
		t.Errorf("304: %d %q %v", resp.StatusCode, cuerpo, resp.Header)
	} else {
		cabecerasBuenas(t, resp)
	}
	p.app.contesta(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Idempotent-Replayed", "true")
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":{"code":"conflict"}}`)
	})
	if resp, cuerpo := pide(); resp.StatusCode != 409 || cuerpo != `{"error":{"code":"conflict"}}` || resp.Header.Get("Idempotent-Replayed") != "true" {
		t.Errorf("409: %d %q %v", resp.StatusCode, cuerpo, resp.Header)
	}
	for name, f := range map[string]func(http.ResponseWriter, *http.Request){
		"una de antes de las operaciones": http.NotFound,
		"arrancando":                      func(w http.ResponseWriter, r *http.Request) { http.Error(w, "la app está arrancando", 503) },
		"una página":                      func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>secreto") },
		"muere a medias":                  func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		p.app.contesta(f)
		resp, cuerpo := pide()
		if resp.StatusCode != 503 || strings.Contains(cuerpo, "secreto") {
			t.Errorf("%s:", name)
		}
		esError(t, resp, cuerpo, 503, "unavailable")
		if resp.Header.Get("Retry-After") == "" {
			t.Errorf("%s: sin Retry-After", name)
		}
	}
	p.app.contesta(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	corto := plazosNormales
	corto.respuesta = 200 * time.Millisecond
	p.g.plazos = &corto
	resp, cuerpo := pide()
	esError(t, resp, cuerpo, 503, "unavailable")
	p.g.apps["gastos"] = appSpec{Name: "gastos", Port: 1}
	resp, cuerpo = pide()
	esError(t, resp, cuerpo, 503, "unavailable")
}

// La pasarela llena contesta en JSON a la API y en texto a lo demás. El /api/ de Dossier,
// que es suyo, sigue contestando lo de siempre en su puerto y en su MCP.
func TestAPISoloLaDeAqui(t *testing.T) {
	p := nuevaPuertaAPI(t)
	lleno := p.g.limitInflight(0, http.NotFoundHandler())
	w := httptest.NewRecorder()
	lleno.ServeHTTP(w, comoAPI(httptest.NewRequest("POST", crear, nil)))
	resp := w.Result()
	resp.Header.Set("X-Content-Type-Options", "nosniff") // la pone securityHeaders, por fuera
	esError(t, resp, w.Body.String(), 503, "unavailable")

	p.g.apps["dossier"] = appSpec{Name: "dossier", Port: 1, Site: &siteSpec{Listen: "127.0.0.1:0", PublicPort: 8443, MCP: "/api/mcp"}}
	tok, _ := p.g.tokens.create("talia", "", []string{"dossier"}, time.Hour)
	sitio := httptest.NewServer(p.g.siteHandler("dossier"))
	defer sitio.Close()
	for _, u := range []string{sitio.URL + "/api/mcp", sitio.URL + "/api/v1/gastos/movement.create", p.gw.URL + "/dossier/mcp"} {
		req, _ := http.NewRequest("POST", u, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := p.client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if got := body(t, resp); resp.StatusCode != 502 || got != "la app no responde\n" {
			t.Errorf("%s: %d %q", u, resp.StatusCode, got)
		}
	}
}
