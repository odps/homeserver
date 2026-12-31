package asistente

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"homeserver/platform/apptest"
)

// proveedor contesta como el del modelo a lo que diga responde, y guarda lo que se le pide.
type proveedor struct {
	pedido   chan map[string]any
	responde func(w http.ResponseWriter, r *http.Request, req map[string]any)
}

func (p *proveedor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	json.NewDecoder(r.Body).Decode(&req)
	p.pedido <- req
	p.responde(w, r, req)
}

const respuestaMotor = `{"choices":[{"message":{"role":"assistant","content":"{\"pregunta\":\"¿Qué es una hora?\"}"},"finish_reason":"stop"}],
	"usage":{"prompt_tokens":1000,"completion_tokens":200,"prompt_tokens_details":{"cached_tokens":400}}}`

func bien(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
	io.WriteString(w, respuestaMotor)
}

// newTestMotor es un motor con un proveedor de mentira, gpt-5.4-mini de modelo y el registro a
// la vista.
func newTestMotor(t *testing.T, responde func(http.ResponseWriter, *http.Request, map[string]any)) (*motor, *proveedor, *apptest.Log) {
	t.Helper()
	a, _, c := newTestAgent(t)
	p := &proveedor{make(chan map[string]any, 50), responde}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	c.BaseURL, c.BraveKey, c.Model = srv.URL, "clave-brave", "gpt-5.4-mini"
	a.config.Store(&c)
	a.model = c.Model
	logs := &apptest.Log{}
	a.log = logs.Logger()
	return newMotor(a), p, logs
}

func (m *motor) llama(ctx context.Context, path, body string, cambia ...func(*http.Request)) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	m.rutas(mux)
	req := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:5555"
	for _, f := range cambia {
		f(req)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

const pideLectura = `{"model":"gpt-5.4","effort":"high","max_output":40000,"system":"Escribes lecturas en JSON.","user":"Babilonia y el sesenta"}`

func leeIA(t *testing.T, rec *httptest.ResponseRecorder) (out iaOut) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMotorIA(t *testing.T) {
	m, p, logs := newTestMotor(t, bien)
	out := leeIA(t, m.llama(t.Context(), "/interno/ia", pideLectura))
	// (600·2,50 + 400·0,25 + 200·15) · 0,86
	want := iaOut{Text: `{"pregunta":"¿Qué es una hora?"}`, Micros: 3956, In: 1000, Cached: 400, Out: 200, Model: "gpt-5.4", Finish: "stop"}
	if out != want {
		t.Errorf("%+v", out)
	}
	req := <-p.pedido
	if req["model"] != "gpt-5.4" || req["reasoning_effort"] != "high" || req["max_completion_tokens"] != 40000.0 ||
		fmt.Sprint(req["response_format"]) != "map[type:json_object]" || req["tools"] != nil ||
		fmt.Sprint(req["messages"]) != "[map[content:Escribes lecturas en JSON. role:system] map[content:Babilonia y el sesenta role:user]]" {
		t.Errorf("se pide %v", req)
	}
	if l := logs.String(); !strings.Contains(l, "micros=3956") || strings.Contains(l, "Babilonia") || strings.Contains(l, "lecturas") || strings.Contains(l, "hora") {
		t.Errorf("registro: %s", l)
	}
	// Sin sistema ni la palabra JSON, que el proveedor exige.
	leeIA(t, m.llama(t.Context(), "/interno/ia", `{"model":"","effort":"","max_output":10,"user":"hola"}`))
	if req := <-p.pedido; req["model"] != "gpt-5.4-mini" || req["reasoning_effort"] != nil || !strings.Contains(fmt.Sprint(req["messages"]), "un objeto JSON") {
		t.Errorf("se pide %v", req)
	}
}

// Los mensajes de Talia no cambian: solo se le pide JSON para otra app.
func TestSinJSONParaTalia(t *testing.T) {
	m, p, _ := newTestMotor(t, bien)
	if _, _, err := m.a.llm(m.a.cfg()).chat(t.Context(), []chatMessage{{Role: "user", Content: "hola"}}, nil, "auto"); err != nil {
		t.Fatal(err)
	}
	if req := <-p.pedido; req["response_format"] != nil {
		t.Errorf("se pide %v", req)
	}
}

// Lo que hace otra app no gasta de Talia ni depende de lo que haya gastado ella.
func TestMotorAparteDeTalia(t *testing.T) {
	m, p, _ := newTestMotor(t, func(w http.ResponseWriter, r *http.Request, req map[string]any) {
		if req["reasoning_effort"] != nil {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"Unsupported parameter: 'reasoning_effort'"}}`)
			return
		}
		bien(w, r, req)
	})
	a, ctx := m.a, t.Context()
	a.gastado(t, topeDeFabrica) // ya no le queda nada
	tablas := []string{"usage", "kv", "messages", "turns", "notes", "pseudonyms"}
	foto := func() (s string) {
		for _, tabla := range tablas {
			var filas string
			if err := a.store.db.QueryRow(ctx, `SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM `+tabla+` x`).Scan(&filas); err != nil {
				t.Fatal(err)
			}
			s += tabla + ":" + filas + "\n"
		}
		return s
	}
	antes := foto()
	leeIA(t, m.llama(ctx, "/interno/ia", `{"model":"gpt-5.4-mini","effort":"low","max_output":100,"system":"JSON","user":"llama al +34 612 345 678"}`))
	if despues := foto(); despues != antes {
		t.Errorf("antes:\n%s\ndespués:\n%s", antes, despues)
	}
	a.gastando.mu.Lock()
	if a.gastando.micros != 0 {
		t.Errorf("queda apartado %d", a.gastando.micros)
	}
	a.gastando.mu.Unlock()
	// Que aquí se rechace un esfuerzo no hace que Talia deje de pedirlo.
	<-p.pedido
	<-p.pedido
	a.llm(a.cfg()).pide(ctx, []chatMessage{{Role: "user", Content: "hola"}}, nil, peticion{esfuerzo: "low", salida: 10})
	if req := <-p.pedido; req["reasoning_effort"] != "low" {
		t.Errorf("Talia pide %v", req)
	}
}

// Lo que parece un dato personal no llega al proveedor, y vuelve en la respuesta.
func TestMotorConEtiquetas(t *testing.T) {
	m, p, _ := newTestMotor(t, func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		io.WriteString(w, `{"choices":[{"message":{"content":"{\"cita\":\"llama al «TEL_1»\"}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1}}`)
	})
	out := leeIA(t, m.llama(t.Context(), "/interno/ia", `{"model":"gpt-5.4","effort":"low","max_output":100,"system":"JSON","user":"llama al +34 612 345 678"}`))
	if out.Text != `{"cita":"llama al +34 612 345 678"}` {
		t.Errorf("vuelve %s", out.Text)
	}
	if s := fmt.Sprint(<-p.pedido); strings.Contains(s, "612") || !strings.Contains(s, "«TEL_1»") || !strings.Contains(s, "etiquetas") {
		t.Errorf("se manda %s", s)
	}
}

func TestMotorQuienLlama(t *testing.T) {
	m, p, _ := newTestMotor(t, bien)
	m.a.web = newWebClient(true)
	m.a.web.braveURL = m.a.cfg().BaseURL
	for path, body := range map[string]string{"/interno/ia": pideLectura, "/interno/buscar": `{"q":"hora"}`, "/interno/pagina": `{"url":"` + m.a.cfg().BaseURL + `"}`} {
		for name, f := range map[string]func(*http.Request){
			"de fuera":       func(r *http.Request) { r.RemoteAddr = "192.168.1.20:5555" },
			"por la entrada": func(r *http.Request) { r.Header.Set("X-Forwarded-Prefix", "/asistente") },
			"con persona":    func(r *http.Request) { r.Header.Set("HS-Identity", "v1.x.y") },
		} {
			if rec := m.llama(t.Context(), path, body, f); rec.Code != http.StatusForbidden {
				t.Errorf("%s, %s: %d", path, name, rec.Code)
			}
		}
		if rec := m.llama(t.Context(), path, body, func(r *http.Request) { r.Method = "GET" }); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s con GET: %d", path, rec.Code)
		}
		if len(p.pedido) != 0 {
			t.Fatalf("%s: se ha pedido algo", path)
		}
		if rec := m.llama(t.Context(), path, body); rec.Code == http.StatusForbidden {
			t.Errorf("%s: no deja a una app del servidor", path)
		}
		for len(p.pedido) > 0 {
			<-p.pedido
		}
	}
}

func TestMotorCuerposMalos(t *testing.T) {
	m, p, _ := newTestMotor(t, bien)
	ia := func(model, effort string, max int, user string) string {
		return toJSON(iaIn{Model: model, Effort: effort, MaxOutput: max, User: user})
	}
	for _, c := range []struct {
		name, path, body string
		code             int
	}{
		{"vacío", "/interno/ia", "", 400},
		{"no es JSON", "/interno/ia", "hola", 400},
		{"dos seguidos", "/interno/ia", pideLectura + pideLectura, 400},
		{"otro tipo", "/interno/ia", `{"max_output":"mucho","user":"x"}`, 400},
		{"sin texto", "/interno/ia", ia("gpt-5.4", "low", 10, " "), 400},
		{"modelo raro", "/interno/ia", ia("gpt 5\n", "low", 10, "x"), 400},
		{"esfuerzo raro", "/interno/ia", ia("gpt-5.4", "máximo", 10, "x"), 400},
		{"sin salida", "/interno/ia", ia("gpt-5.4", "low", 0, "x"), 400},
		{"demasiada salida", "/interno/ia", ia("gpt-5.4", "low", motorSalida+1, "x"), 400},
		{"enorme", "/interno/ia", ia("gpt-5.4", "low", 10, strings.Repeat("x", motorCuerpo)), 413},
		{"sin búsqueda", "/interno/buscar", `{"q":" "}`, 400},
		{"búsqueda larga", "/interno/buscar", `{"q":"` + strings.Repeat("ñ", motorBusqueda+1) + `"}`, 400},
		{"otro idioma", "/interno/buscar", `{"q":"hora","lang":"es&count=20"}`, 400},
		{"búsqueda enorme", "/interno/buscar", `{"q":"` + strings.Repeat("x", motorCuerpo) + `"}`, 413},
		{"sin página", "/interno/pagina", `{}`, 400},
		{"sin https", "/interno/pagina", `{"url":"http://example.com/"}`, 400},
		{"un fichero", "/interno/pagina", `{"url":"file:///etc/passwd"}`, 400},
		{"con contraseña", "/interno/pagina", `{"url":"https://u:p@example.com/"}`, 400},
		{"la red de casa", "/interno/pagina", `{"url":"https://127.0.0.1:1/"}`, 502},
	} {
		rec := m.llama(t.Context(), c.path, c.body)
		var e motorError
		if json.Unmarshal(rec.Body.Bytes(), &e); rec.Code != c.code || e.Error == "" || strings.Contains(e.Error, "127.0.0.1") {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body)
		}
	}
	if len(p.pedido) != 0 {
		t.Error("se ha preguntado al modelo")
	}
}

// Si el proveedor no tiene el modelo, contesta el configurado, se dice cuál y se cobra al suyo.
func TestMotorOtroModelo(t *testing.T) {
	for _, falta := range []struct {
		code int
		body string
	}{
		{404, `{"error":{"code":"DeploymentNotFound","message":"The API deployment for this resource does not exist."}}`},
		{400, `{"error":{"message":"gpt-5.4 is not a valid model ID"}}`},
	} {
		m, _, logs := newTestMotor(t, func(w http.ResponseWriter, r *http.Request, req map[string]any) {
			if req["model"] != "gpt-5.4-mini" {
				w.WriteHeader(falta.code)
				io.WriteString(w, falta.body)
				return
			}
			bien(w, r, req)
		})
		// (600·0,75 + 400·0,075 + 200·4,50) · 0,86, hacia arriba
		if out := leeIA(t, m.llama(t.Context(), "/interno/ia", pideLectura)); out.Model != "gpt-5.4-mini" || out.Micros != 1187 {
			t.Errorf("%+v", out)
		}
		if !strings.Contains(logs.String(), "otro=true") {
			t.Errorf("registro: %s", logs)
		}
	}
	// Otro 400 no es eso: no se pregunta dos veces.
	m, p, logs := newTestMotor(t, func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"message":"no vale: Babilonia"}}`)
	})
	rec := m.llama(t.Context(), "/interno/ia", pideLectura)
	if rec.Code != http.StatusBadGateway || len(p.pedido) != 1 || strings.Contains(rec.Body.String()+logs.String(), "Babilonia") {
		t.Errorf("%d %s, %d peticiones\n%s", rec.Code, rec.Body, len(p.pedido), logs)
	}
}

func TestMotorLimitado(t *testing.T) {
	var n atomic.Int32
	espera := "1"
	m, _, _ := newTestMotor(t, func(w http.ResponseWriter, r *http.Request, req map[string]any) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", espera)
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		bien(w, r, req)
	})
	empieza := time.Now()
	leeIA(t, m.llama(t.Context(), "/interno/ia", pideLectura))
	if n.Load() != 2 || time.Since(empieza) < time.Second {
		t.Errorf("no espera lo que le piden: %d en %v", n.Load(), time.Since(empieza))
	}
	// Una espera larga no se hace aquí: se le dice a quien lo pide.
	n.Store(0)
	espera = "3600"
	if rec := m.llama(t.Context(), "/interno/ia", pideLectura); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "3600" || n.Load() != 1 {
		t.Errorf("%d %v, %d peticiones", rec.Code, rec.Header(), n.Load())
	}
}

// Lo que ha costado se dice también cuando no sale nada.
func TestMotorFallaYCuesta(t *testing.T) {
	m, _, _ := newTestMotor(t, func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		io.WriteString(w, `{"choices":[{"message":{"content":""},"finish_reason":"content_filter"}],"usage":{"prompt_tokens":1000}}`)
	})
	var e motorError
	rec := m.llama(t.Context(), "/interno/ia", pideLectura)
	if json.Unmarshal(rec.Body.Bytes(), &e); rec.Code != http.StatusUnprocessableEntity || e.Micros != 2150 {
		t.Errorf("filtro: %d %s", rec.Code, rec.Body)
	}
	m, _, _ = newTestMotor(t, func(_ http.ResponseWriter, r *http.Request, _ map[string]any) { <-r.Context().Done() })
	m.plazo = 100 * time.Millisecond
	e = motorError{}
	rec = m.llama(t.Context(), "/interno/ia", pideLectura)
	// Lo escrito hasta el corte también se paga: 11 tokens en 100 ms, a 12,9 micros.
	if json.Unmarshal(rec.Body.Bytes(), &e); rec.Code != http.StatusGatewayTimeout || e.Micros < 142+20 {
		t.Errorf("plazo: %d %s", rec.Code, rec.Body)
	}
}

// Si quien pregunta se va, se corta la petición al proveedor. Con un servidor de verdad: es
// net/http quien se entera.
func TestMotorCancelado(t *testing.T) {
	cortada := make(chan struct{})
	m, p, _ := newTestMotor(t, func(_ http.ResponseWriter, r *http.Request, _ map[string]any) {
		<-r.Context().Done()
		close(cortada)
	})
	mux := http.NewServeMux()
	m.rutas(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	acaba := make(chan error, 1)
	go func() {
		// Sin tamaño, como lo manda quien no lo sabe: el final del cuerpo hay que leerlo.
		req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/interno/ia", io.MultiReader(strings.NewReader(pideLectura)))
		_, err := http.DefaultClient.Do(req)
		acaba <- err
	}()
	<-p.pedido
	cancel()
	if err := <-acaba; err == nil {
		t.Error("contesta")
	}
	select {
	case <-cortada:
	case <-time.After(5 * time.Second):
		t.Fatal("sigue preguntando")
	}
	for range 100 { // y deja su sitio a otra
		if len(m.turno) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("no suelta el turno")
}

func TestMotorCuatroALaVez(t *testing.T) {
	sigue := make(chan struct{})
	m, p, _ := newTestMotor(t, func(w http.ResponseWriter, r *http.Request, req map[string]any) {
		<-sigue
		bien(w, r, req)
	})
	const todas = 7
	acaban := make(chan int, todas)
	for range todas {
		go func() { acaban <- m.llama(t.Context(), "/interno/ia", pideLectura).Code }()
	}
	for range motorALaVez {
		<-p.pedido
	}
	select {
	case <-p.pedido:
		t.Error("entra una quinta")
	case <-time.After(200 * time.Millisecond):
	}
	// La que se cansa de esperar se va sin preguntar.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	m.llama(ctx, "/interno/ia", pideLectura)
	close(sigue)
	for range todas {
		if code := <-acaban; code != http.StatusOK {
			t.Errorf("%d", code)
		}
	}
	if n := len(p.pedido); n != todas-motorALaVez {
		t.Errorf("%d peticiones después", n)
	}
}

func TestMotorSinClaves(t *testing.T) {
	m, p, _ := newTestMotor(t, bien)
	c := m.a.cfg()
	c.APIKey, c.BraveKey = "", ""
	m.a.config.Store(&c)
	for path, body := range map[string]string{"/interno/ia": pideLectura, "/interno/buscar": `{"q":"hora"}`} {
		if rec := m.llama(t.Context(), path, body); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "configurad") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if len(p.pedido) != 0 {
		t.Error("se ha preguntado algo")
	}
}

func TestMotorBuscaYLee(t *testing.T) {
	m, _, logs := newTestMotor(t, bien)
	lang := "es"
	code, results := http.StatusOK, `{"title":"La <b>hora</b>","url":"https://example.com/hora","description":"Sesenta &amp; sesenta"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/larga" {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<title>La hora</title><p>"+strings.Repeat("ñu ", motorPagina)+"</p>")
			return
		}
		if r.URL.Query().Get("q") != "hora babilonia" || r.URL.Query().Get("search_lang") != lang || r.Header.Get("X-Subscription-Token") != "clave-brave" {
			t.Errorf("se busca %s", r.URL)
		}
		w.WriteHeader(code)
		io.WriteString(w, `{"web":{"results":[`+results+`]}}`)
	}))
	defer srv.Close()
	m.a.web = newWebClient(true)
	m.a.web.braveURL = srv.URL
	busca := func() *httptest.ResponseRecorder {
		return m.llama(t.Context(), "/interno/buscar", `{"q":" hora babilonia "}`)
	}
	if rec := busca(); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"results":[{"title":"La hora","url":"https://example.com/hora","text":"Sesenta \u0026 sesenta"}]}` {
		t.Errorf("buscar: %d %s", rec.Code, rec.Body)
	}
	results = "" // no encontrar nada no es un fallo
	if rec := busca(); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"results":[]}` {
		t.Errorf("sin resultados: %d %s", rec.Code, rec.Body)
	}
	lang = "en"
	if rec := m.llama(t.Context(), "/interno/buscar", `{"q":"hora babilonia","lang":"en"}`); rec.Code != 200 {
		t.Errorf("en inglés: %d %s", rec.Code, rec.Body)
	}
	lang = "es"
	code = http.StatusTooManyRequests // que espere: no es que no funcione
	if rec := busca(); rec.Code != http.StatusTooManyRequests || strings.Contains(rec.Body.String()+logs.String(), "babilonia") {
		t.Errorf("con prisa: %d %s", rec.Code, rec.Body)
	}
	code = http.StatusInternalServerError
	if rec := busca(); rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String()+logs.String(), "babilonia") || !strings.Contains(logs.String(), "500") {
		t.Errorf("buscador caído: %d %s\n%s", rec.Code, rec.Body, logs)
	}
	var page struct{ Title, Text string }
	rec := m.llama(t.Context(), "/interno/pagina", `{"url":"`+srv.URL+`/larga"}`)
	if json.Unmarshal(rec.Body.Bytes(), &page); rec.Code != 200 || page.Title != "La hora" || len([]rune(page.Text)) > motorPagina || len([]rune(page.Text)) < motorPagina-10 || strings.Contains(page.Text, "recortado") {
		t.Errorf("página: %d %q, %d letras", rec.Code, page.Title, len([]rune(page.Text)))
	}
}

// Lo que se manda son artículos: un año con unas siglas no es una matrícula, ni una cantidad un
// teléfono, y sin verlos se escribe mal. Lo que no puede ser otra cosa se sigue tapando.
func TestMotorNoTapaFechas(t *testing.T) {
	for _, s := range []string{"On 10 April 1912 RMS Titanic left", "a 1997 BBC documentary", "about 650 000 000 years ago", "in 650000000 grams, 34 650 000 000 more"} {
		if msgs, p := motorMensajes(t.Context(), store{}, iaIn{System: "JSON", User: s}); fmt.Sprint(msgs[1].Content) != s || len(p.byLabel) != 0 {
			t.Errorf("%q llega como %q", s, msgs[1].Content)
		}
	}
	datos := "a@b.example, +34 612 345 678, 0034612345678, (+44) 20 7946 0958, 12345678Z, ES91 2100 0418 4502 0005 1332, 4111 1111 1111 1111"
	msgs, _ := motorMensajes(t.Context(), store{}, iaIn{System: "JSON", User: datos})
	if s := fmt.Sprint(msgs[1].Content); strings.ContainsAny(reHidden().ReplaceAllString(s, ""), "0123456789@") {
		t.Errorf("se manda %q", s)
	}
	// A Talia no le cambia nada.
	if s := newPseudonyms(store{}, 0, true).hideText(t.Context(), "1234 BCD, 612 345 678"); s != "«MATRICULA_1», «TEL_1»" {
		t.Errorf("a Talia le llega %q", s)
	}
}
