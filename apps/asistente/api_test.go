package asistente

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/ops"
)

// movilDe es la app en un móvil unido a esa cuenta, como lo dice la pasarela.
func movilDe(user string) quien {
	return quien{"X-Auth-User": user, "X-Auth-Name": user, "X-Auth-Role": "usuario", "X-Auth-Via": "app", "X-Request-Id": "pedido-1"}
}

type campos = map[string]any

func (x *chatDePrueba) api(op string, in any) (int, string) {
	x.t.Helper()
	b, _ := json.Marshal(in)
	return x.pide(movilDe("ana"), "POST", "/api/v1/"+op, "application/json", string(b))
}

// bien es api para lo que tiene que ir bien.
func (x *chatDePrueba) bien(op string, in any) (p paginaAPI, body string) {
	x.t.Helper()
	code, body := x.api(op, in)
	if code != 200 {
		x.t.Fatalf("%s: %d %s", op, code, body)
	}
	json.Unmarshal([]byte(body), &p)
	return p, body
}

func (x *chatDePrueba) manda(id, texto string) int64 {
	x.t.Helper()
	_, body := x.bien("chat.send", campos{"id": id, "text": texto})
	var r recibido
	json.Unmarshal([]byte(body), &r)
	return r.Turn
}

// mal comprueba la forma del error, y que sea ese.
func (x *chatDePrueba) mal(que string, code int, body string, status int, codigo string) {
	x.t.Helper()
	var e struct {
		Error struct {
			Code, Message string
			RequestID     string `json:"request_id"`
		}
	}
	json.Unmarshal([]byte(body), &e)
	if code != status || e.Error.Code != codigo || e.Error.Message == "" || e.Error.RequestID != "pedido-1" {
		x.t.Errorf("%s: %d %s; quiero %d %s", que, code, body, status, codigo)
	}
}

// que da los tipos de los elementos, en orden.
func (p paginaAPI) que() string {
	var out []string
	for _, e := range p.Items {
		b, _ := json.Marshal(e)
		m := map[string]any{}
		json.Unmarshal(b, &m)
		for k := range m {
			out = append(out, k)
		}
	}
	return strings.Join(out, " ")
}

// Solo la app, y solo la cuenta del asistente. Al revés tampoco: lo de la app no abre la página.
func TestAPISoloLaApp(t *testing.T) {
	x := nuevoChat(t)
	x.ponVoz()
	x.espera(x.manda("primero-1", "el código del portal es SECRETO"))
	ct, form := formularioCon("a.pdf", []byte("%PDF-1.4"), "id_cliente", "otro-uno-3", "tipo", "pdf")
	rutas := map[string]string{"chat.get": `{}`, "chat.send": `{"id":"otro-uno-1","text":"hola"}`, "chat.location": `{"id":"otro-uno-2","lat":1,"lon":1}`,
		"chat.stop": `{"turn":1}`, "chat.retry": `{"turn":1}`, "chat.answer": `{"ask":"` + nuevoUUID() + `","yes":true}`, "chat.action": `{"data":"m:t"}`, "chat.clear": `{"keep":false}`,
		"chat.attach": form, "otra.cosa": `{}`}
	malos := map[string]quien{"otra cuenta": movilDe("eva"), "navegador": movilDe("ana").con("X-Auth-Via", "web").con("Sec-Fetch-Site", "same-origin"),
		"token": movilDe("ana").con("X-Auth-Via", "token"), "DAV": movilDe("ana").con("X-Auth-Via", "dav"), "avisos": movilDe("ana").con("X-Auth-Via", "avisos"),
		"servicio": movilDe("token:robot").con("X-Auth-Role", "servicio").con("X-Auth-Via", "token"), "sin vía": movilDe("ana").con("X-Auth-Via", "")}
	for op, cuerpo := range rutas {
		tipo := "application/json"
		if op == "chat.attach" {
			tipo = ct
		}
		for n, q := range malos {
			quiero := 403
			if n == "sin vía" { // aún no se tiene la clave de la pasarela: que lo repita
				quiero = 503
			}
			code, body := x.pide(q, "POST", "/api/v1/"+op, tipo, cuerpo)
			x.mal(n+", "+op, code, body, quiero, "sin_permiso")
			if strings.Contains(body, "SECRETO") {
				t.Errorf("%s, %s: lo lee", n, op)
			}
		}
	}
	if n := x.cuenta(`SELECT count(*) FROM turns`); n != 1 {
		t.Errorf("%d turnos", n)
	}
	for _, r := range []struct{ m, r, tipo, cuerpo string }{
		{"GET", "/", "", ""}, {"POST", "/", "application/x-www-form-urlencoded", "texto=hola&id_cliente=otro-uno-1"},
		{"GET", "/chat/sync?desde=0", "", ""}, {"GET", "/chat/directo?desde=0", "", ""}, {"GET", "/recuerdos", "", ""},
		{"POST", "/chat/mensajes", "application/json", `{"id_cliente":"otro-uno-2","texto":"hola"}`}, {"POST", "/chat/adjuntos", ct, form},
		{"POST", "/chat/ubicacion", "application/json", `{"lat":1,"lon":1}`}, {"POST", "/chat/turnos/1/parar", "application/json", `{}`},
		{"POST", "/chat/preguntas/" + nuevoUUID(), "application/json", `{"si":true}`}, {"POST", "/chat/acciones", "application/json", `{"dato":"m:t"}`},
	} {
		if code, body := x.pide(movilDe("ana").con("Sec-Fetch-Site", "same-origin"), r.m, r.r, r.tipo, r.cuerpo); code != 403 || strings.Contains(body, "SECRETO") {
			t.Errorf("la app en la página, %s %s: %d", r.m, r.r, code)
		}
	}
	code, body := x.api("otra.cosa", campos{})
	x.mal("no existe", code, body, 404, "not_found")

	// Si el asistente pasa a otra cuenta, la nueva no ve lo de la anterior.
	c := x.conf
	c.AppsUser = "eva"
	x.config.Store(&c)
	if code, body := x.pide(movilDe("eva"), "POST", "/api/v1/chat.get", "application/json", `{}`); code != 200 || strings.Contains(body, "SECRETO") {
		t.Errorf("la cuenta nueva: %d %s", code, body)
	}
	code, body = x.api("chat.get", campos{})
	x.mal("la de antes", code, body, 403, "sin_permiso")
}

// Repetir un id contesta lo mismo y no lo hace otra vez.
func TestAPIEnviar(t *testing.T) {
	x := nuevoChat(t)
	uno := x.manda("enviar-uno-1", "uno")
	if x.espera(uno); x.manda("enviar-uno-1", "uno") != uno {
		t.Error("repetido, otro turno")
	}
	code, body := x.api("chat.send", campos{"id": "enviar-uno-1", "text": "otra cosa"})
	x.mal("otro texto", code, body, 409, "repetido")
	code, body = x.api("chat.send", campos{"id": "enviar-dos-2", "text": strings.Repeat("a", maxTexto+1)})
	x.mal("largo", code, body, 413, "demasiado_largo")
	code, body = x.api("chat.send", campos{"id": "corto", "text": "hola"})
	x.mal("id", code, body, 400, codInterno)
	code, body = x.pide(movilDe("ana"), "POST", "/api/v1/chat.send", "application/json", "hola")
	x.mal("no es JSON", code, body, 400, codInterno)

	// Lo que ha esperado sin red lleva su hora.
	_, body = x.bien("chat.send", campos{"id": "enviar-tarde", "text": "de antes", "ago": 7200})
	var tarde recibido
	json.Unmarshal([]byte(body), &tarde)
	x.espera(tarde.Turn) // su respuesta también mueve el seq que se mira abajo
	if n := x.cuenta(`SELECT count(*) FROM turns WHERE via = 'web' AND client_id = 'enviar-tarde' AND said_at BETWEEN now() - interval '121 minutes' AND now() - interval '119 minutes'`); n != 1 {
		t.Error("no lleva su hora")
	}

	// Una orden no es un turno: da su seq, y la misma otra vez.
	_, a := x.bien("chat.send", campos{"id": "enviar-orden", "text": "/ayuda"})
	_, b := x.bien("chat.send", campos{"id": "enviar-orden", "text": "/ayuda"})
	p, _ := x.bien("chat.get", campos{})
	if a != b || strings.Contains(a, "turn") || strings.Count(p.que(), "orden") != 1 || !strings.Contains(a, fmt.Sprintf(`"seq":%d`, p.Seq)) {
		t.Errorf("%s %s %d %s", a, b, p.Seq, p.que())
	}

	// La opción 0 vale, y lo que dice sale de lo guardado.
	x.contes = func(context.Context, turno) (cierre, []ask) {
		return cierre{Estado: turnoHecho, Texto: "¿Cuál?", Opciones: []opcion{{Texto: "La primera"}, {Texto: "La otra"}}}, nil
	}
	x.espera(x.manda("enviar-pide", "elige"))
	p, _ = x.bien("chat.get", campos{})
	m := p.Items[len(p.Items)-1].Mensaje
	if m == nil || len(m.Opciones) != 2 {
		t.Fatalf("sin opciones: %s", p.que())
	}
	for len(x.llegado) > 0 {
		<-x.llegado
	}
	x.bien("chat.send", campos{"id": "enviar-opcion", "message": m.ID, "option": 0})
	if got := <-x.llegado; got.Texto != "La primera" || got.Etiqueta != buttonLabel {
		t.Errorf("%+v", got.entrada)
	}
	code, body = x.api("chat.send", campos{"id": "enviar-opcion-9", "message": m.ID, "option": 9})
	x.mal("opción", code, body, 409, "ya_no_vale")
}

func TestAPIColaLlena(t *testing.T) {
	x := nuevoChat(t)
	sigue := make(chan struct{})
	defer close(sigue)
	x.contes = func(context.Context, turno) (cierre, []ask) {
		<-sigue
		return cierre{Estado: turnoHecho, Texto: "ya"}, nil
	}
	x.manda("llena-uno-1", "uno")
	<-x.llegado
	for i := range maxEspera {
		x.manda(fmt.Sprintf("llena-mas-%d", i), "más")
	}
	code, body := x.api("chat.send", campos{"id": "llena-no-cabe", "text": "no cabe"})
	x.mal("llena", code, body, 409, "cola_llena")
}

func TestAPIPararYReintentar(t *testing.T) {
	x := nuevoChat(t)
	x.contes = func(ctx context.Context, t turno) (cierre, []ask) {
		if t.Intento > 1 {
			return cierre{Estado: turnoHecho, Texto: "a la segunda"}, nil
		}
		<-ctx.Done()
		return cierre{Estado: turnoParado, Codigo: codCancelado, Texto: textoDeCodigo(codCancelado)}, nil
	}
	id := x.manda("parar-api-1", "espera")
	<-x.llegado
	if _, body := x.bien("chat.stop", campos{"turn": id}); body != "{}\n" {
		t.Error(body)
	}
	x.espera(id)
	p, _ := x.bien("chat.get", campos{})
	if e := p.Items[len(p.Items)-1].Error; e == nil || !e.Reintentable || e.Turno != id {
		t.Fatalf("%s", p.que())
	}
	code, body := x.api("chat.stop", campos{"turn": id})
	x.mal("parar otra vez", code, body, 409, "ya_no_vale")
	x.bien("chat.retry", campos{"turn": id})
	x.espera(id)
	code, body = x.api("chat.retry", campos{"turn": id})
	x.mal("reintentar lo contestado", code, body, 409, "ya_no_vale")
	if p, _ := x.bien("chat.get", campos{}); p.que() != "dia mensaje mensaje" {
		t.Error(p.que())
	}
}

func TestAPIPreguntas(t *testing.T) {
	x := nuevoChat(t)
	app := newOpsServer(t, true)
	x.apps.ops = map[string]opsApp{"gastos": {app.URL, func(r *http.Request) { r.Header.Set("X-Firma", "asistente→gastos") }}}
	x.apps.gateway = app.URL
	c := x.conf
	c.Apps = []string{"gastos"}
	x.config.Store(&c)
	app.pending["CODIGO-1"], app.pending["CODIGO-2"] = coffee, "Pan"
	x.contes = func(context.Context, turno) (cierre, []ask) {
		q := func(id, text string) ask {
			return ask{app: "gastos", ConfirmMeta: ops.ConfirmMeta{ID: id, Title: "Borrar un movimiento", Text: text, Kind: kindDestructive, ExpiresAt: time.Now().Add(time.Minute)}}
		}
		return cierre{Estado: turnoHecho, Texto: "Confírmalo"}, []ask{q("CODIGO-1", coffeeAsk), q("CODIGO-2", "Pan")}
	}
	x.espera(x.manda("pregunta-api", "borra el café"))
	p, body := x.bien("chat.get", campos{})
	if p.que() != "dia mensaje mensaje pregunta pregunta" || strings.Contains(body, "CODIGO") {
		t.Fatal(p.que())
	}
	si, no := p.Items[3].Pregunta.ID, p.Items[4].Pregunta.ID
	if p.Items[3].Pregunta.Texto != coffeeAsk {
		si, no = no, si
	}
	code, body := x.api("chat.answer", campos{"ask": si})
	x.mal("sin decir qué", code, body, 400, codInterno)
	for range 2 { // la app pudo quedarse sin la respuesta
		if _, body := x.bien("chat.answer", campos{"ask": si, "yes": true}); !strings.Contains(body, `"state":"hecha"`) || !strings.Contains(body, "Café") {
			t.Error(body)
		}
	}
	if _, body := x.bien("chat.answer", campos{"ask": no, "yes": false}); !strings.Contains(body, `"state":"no"`) {
		t.Error(body)
	}
	if app.has(coffee) || len(app.posts) != 2 {
		t.Errorf("%d peticiones", len(app.posts))
	}
	for _, id := range []string{nuevoUUID(), "x"} {
		code, body := x.api("chat.answer", campos{"ask": id, "yes": true})
		x.mal("no está", code, body, 409, "ya_no_vale")
	}
	code, body = x.api("chat.action", campos{"data": "x"})
	x.mal("un botón que no es", code, body, 409, "ya_no_vale")
	if _, body := x.bien("chat.action", campos{"data": botonTodoNo}); !strings.HasPrefix(body, `{"texto":[{"b":"p"`) {
		t.Error(body)
	}
}

func TestAPIAdjuntos(t *testing.T) {
	x := nuevoChat(t)
	sube := func(id, tipo, texto string, datos []byte) (int, string) {
		ct, form := formularioCon("cosa", datos, "id_cliente", id, "tipo", tipo, "texto", texto)
		return x.pide(movilDe("ana"), "POST", "/api/v1/chat.attach", ct, form)
	}
	audio := []byte("OggS una nota")
	code, body := sube("nota-api-0", "voz", "", audio) // sin whisper no se arregla repitiéndolo
	x.mal("sin voz", code, body, 409, "sin_voz")
	if strings.Contains(body, "móvil") || !strings.Contains(body, "Tu servidor") { // el suyo no tiene la culpa
		t.Error(body)
	}
	dir, _ := x.ponVoz()
	for range 2 {
		if code, body := sube("nota-api-1", "voz", "", audio); code != 200 || !strings.Contains(body, `"text":"compra pan y leche"`) {
			t.Errorf("voz: %d %s", code, body)
		}
	}
	if n := llamadas(dir, "whisper"); n != 1 {
		t.Errorf("la transcribe %d veces", n)
	}
	suelta, err := cogeVoz()
	if err != nil {
		t.Fatal(err)
	}
	code, body = sube("nota-api-2", "voz", "", audio)
	x.mal("otra a la vez", code, body, 409, "voz_ocupada")
	suelta()
	for range 2 {
		if code, body := sube("foto-api-1", "foto", "mira", fotoConLugar(t, 8, 8, 80, false)); code != 200 || strings.Contains(body, "text") {
			t.Errorf("foto: %d %s", code, body)
		}
	}
	code, body = sube("pdf-api-1", "pdf", "", append([]byte("%PDF-"), make([]byte, maxAttachment)...))
	x.mal("grande", code, body, 413, "demasiado_grande")
	code, body = sube("pdf-api-2", "pdf", "", []byte("no lo es"))
	x.mal("no es un PDF", code, body, 422, "no_se_lee")
	code, body = sube("pdf-api-3", "", "", []byte("%PDF-"))
	x.mal("sin tipo", code, body, 400, codInterno)
	code, body = x.api("chat.attach", campos{})
	x.mal("sin formulario", code, body, 400, codInterno)
	if n := x.cuenta(`SELECT count(*) FROM turns`); n != 2 {
		t.Errorf("%d turnos", n)
	}
}

func TestAPIUbicacion(t *testing.T) {
	x := nuevoChat(t)
	x.geo.Nominatim = fakeGeo(t).URL
	for _, mal := range []campos{{"lat": 1, "lon": 1}, {"id": "sitio-uno-1", "lat": 91, "lon": 1}, {"id": "sitio-uno-1", "lat": 1}} {
		code, body := x.api("chat.location", mal)
		x.mal(fmt.Sprint(mal), code, body, 400, codInterno)
	}
	in := campos{"id": "sitio-uno-1", "lat": 40.4301234, "lon": -3.7012345}
	_, a := x.bien("chat.location", in)
	_, b := x.bien("chat.location", in)
	if a != b || !strings.Contains(a, "Chamberí, Madrid") || strings.Contains(a+x.logs.String(), "40.43") {
		t.Errorf("%s %s", a, b)
	}
	if p, _ := x.bien("chat.get", campos{}); p.que() != "dia orden" || p.Items[1].Orden.Seq != p.Seq {
		t.Errorf("repetida, se cuenta otra vez: %s", p.que())
	}
	x.bien("chat.location", campos{"id": "sitio-uno-2", "lat": 40.4, "lon": -3.7})
	if n := x.cuenta(`SELECT count(*) FROM events`); n != 2 {
		t.Errorf("%d eventos", n)
	}
}

// chat.get espera a que cambie algo y contesta con el estado de ese momento.
func TestAPIEspera(t *testing.T) {
	x := nuevoChat(t)
	sigue := make(chan struct{})
	x.contes = func(_ context.Context, t turno) (cierre, []ask) {
		x.progreso(t, evTurnoInicio, nil)
		<-sigue
		x.progreso(t, evHerrInicio, []string{"agenda_dia"})
		<-sigue
		return cierre{Estado: turnoHecho, Texto: "Nada"}, nil
	}
	type contesta struct {
		p    paginaAPI
		body string
		tras time.Duration
	}
	pide := func(in campos) <-chan contesta {
		ch := make(chan contesta, 1)
		go func() {
			defer close(ch) // si api falla, que no se quede esperando
			antes := time.Now()
			code, body := x.api("chat.get", in)
			c := contesta{body: body, tras: time.Since(antes)}
			if json.Unmarshal([]byte(body), &c.p); code != 200 {
				c.body = fmt.Sprint(code, " ", body)
			}
			ch <- c
		}()
		return ch
	}
	esperan := func(n int) {
		t.Helper()
		d := &x.piezas().directo
		hasta(t, "que haya esperando", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.largas == n })
	}
	if c := <-pide(campos{"seq": 0, "wait": 1}); c.body != "{\"seq\":0}\n" || c.tras < time.Second {
		t.Fatalf("sin cambios: %s, tras %s", c.body, c.tras)
	}
	if c := <-pide(campos{"seq": 0}); c.tras > 900*time.Millisecond || c.p.Items != nil {
		t.Errorf("sin wait: %s, tras %s", c.body, c.tras)
	}

	ch := pide(campos{"seq": 0, "wait": 20})
	esperan(1)
	id := x.manda("espera-api", "¿qué tengo hoy?")
	c := <-ch
	if c.p.Seq != 1 || c.p.que() != "dia mensaje espera" {
		t.Fatalf("al llegar: %s", c.body)
	}
	<-x.llegado
	c = <-pide(campos{"seq": 1, "wait": 20})
	if c.body != fmt.Sprintf("{\"seq\":1,\"doing\":{\"turn\":%d}}\n", id) {
		t.Fatalf("al empezar: %s", c.body)
	}
	ch = pide(campos{"seq": 1, "doing": c.p.Doing, "wait": 20})
	esperan(1)
	sigue <- struct{}{}
	c = <-ch
	if c.p.Items != nil || c.p.Doing != (haciendoAPI{id, "Mirando la agenda…"}) {
		t.Fatalf("lo que hace: %s", c.body)
	}
	// Acaba entre dos peticiones: la siguiente lo ve sin esperar.
	doing := c.p.Doing
	close(sigue)
	x.espera(id)
	c = <-pide(campos{"seq": 1, "doing": doing, "wait": 20})
	if c.tras > 5*time.Second || c.p.que() != "dia mensaje mensaje" || c.p.Doing.Turno != 0 {
		t.Fatalf("al acabar: %s, tras %s", c.body, c.tras)
	}
	// Lo que se mira en un momento se sigue viendo mientras el modelo piensa.
	uno := turno{ID: id, Chat: 42}
	x.progreso(uno, evTurnoInicio, nil)
	x.progreso(uno, evHerrInicio, []string{"agenda_dia"})
	x.progreso(uno, evHerrFin, []string{"agenda_dia"})
	if c := <-pide(campos{"seq": c.p.Seq, "doing": campos{"turn": id}, "wait": 20}); c.p.Doing.Texto != "Mirando la agenda…" {
		t.Errorf("lo que ya ha mirado: %s", c.body)
	}
	// Dejar de hacer algo, aunque no haya nada nuevo que leer, también despierta.
	x.progreso(uno, evTurnoInicio, nil)
	ch = pide(campos{"seq": c.p.Seq, "doing": campos{"turn": id}, "wait": 20})
	esperan(1)
	x.piezas().directo.acaba(42, id)
	if c := <-ch; c.tras > 5*time.Second || c.p.Items != nil || c.p.Doing.Turno != 0 {
		t.Errorf("al dejarlo: %s, tras %s", c.body, c.tras)
	}
	// Reintentar (desde la web, aquí) cambia la página sin dejar un evento: va entera, una vez.
	uno.Intento = 2
	ch = pide(campos{"seq": c.p.Seq, "wait": 20})
	esperan(1)
	x.progreso(uno, evTurnoInicio, nil)
	if c := <-ch; c.p.Items == nil || c.p.Doing.Turno != id {
		t.Errorf("al reintentar: %s", c.body)
	}
	x.progreso(uno, evHerrInicio, []string{"agenda_dia"})
	x.progreso(uno, evHerrFin, []string{"agenda_dia"})
	if c := <-pide(campos{"seq": c.p.Seq, "doing": campos{"turn": id}, "wait": 20}); c.p.Items != nil || c.p.Doing.Texto == "" {
		t.Errorf("el reintento sigue: %s", c.body)
	}
	if c := <-pide(campos{"seq": c.p.Seq, "wait": 20}); c.p.Items == nil {
		t.Errorf("el reintento, ya empezado: %s", c.body)
	}
	x.piezas().directo.acaba(42, id)
	// De otra vida: la página entera.
	if c := <-pide(campos{"seq": 999, "wait": 20}); c.p.que() != "dia mensaje mensaje" || c.p.Seq != 2 {
		t.Errorf("seq de otra base: %s", c.body)
	}
	// Los sitios son contados, y se devuelven.
	var todas []<-chan contesta
	for range maxLargas {
		todas = append(todas, pide(campos{"seq": 2, "wait": 20}))
	}
	esperan(maxLargas)
	code, body := x.api("chat.get", campos{"seq": 2, "wait": 20})
	x.mal("no caben más", code, body, 503, codInterno)
	x.bien("chat.get", campos{"seq": 2}) // sin esperar, sí
	close(x.parar)
	for _, ch := range todas {
		if c := <-ch; c.tras > 5*time.Second || c.body != "{\"seq\":2}\n" {
			t.Errorf("al parar: %s, tras %s", c.body, c.tras)
		}
	}
	esperan(0)
}

// Quien estaba esperando no ve lo de la cuenta a la que pasa el asistente.
func TestAPIEsperaCambiaDeCuenta(t *testing.T) {
	x := nuevoChat(t)
	ch := make(chan string, 1)
	go func() {
		defer close(ch)
		code, body := x.api("chat.get", campos{"seq": 0, "wait": 20})
		ch <- fmt.Sprint(code, body)
	}()
	d := &x.piezas().directo
	hasta(t, "que espere", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.largas == 1 })
	c := x.conf
	c.AppsUser = "eva"
	x.config.Store(&c)
	if _, err := x.recibe(t.Context(), c, entrada{Texto: "de Eva", Via: viaWeb, IDCliente: "de-eva-1"}, deWeb{}); err != nil {
		t.Fatal(err)
	}
	if got := <-ch; !strings.HasPrefix(got, "403") || strings.Contains(got, "de Eva") {
		t.Error(got)
	}
}

func TestAPILoAnterior(t *testing.T) {
	x := nuevoChat(t)
	for i := range maxPagina + 5 {
		x.sql(`INSERT INTO messages (chat_id, role, sealed) VALUES (42, 'user', $1)`, x.store.box.SealString(sealTurn, fmt.Sprint("m", i)))
	}
	x.sql(`INSERT INTO chats (chat_id, reset_at, owner, owner_since) VALUES (42, '-infinity', 'ana', '-infinity')`)
	p, _ := x.bien("chat.get", campos{})
	if p.que() != "dia"+strings.Repeat(" mensaje", maxPagina) || p.More != p.Items[1].Mensaje.ID {
		t.Fatalf("%d %s", p.More, p.que())
	}
	p, _ = x.bien("chat.get", campos{"before": p.More, "wait": 20})
	if p.que() != "dia"+strings.Repeat(" mensaje", 5) || p.More != 0 || p.Items[5].Mensaje.Texto[0].T[0].V != "m4" {
		t.Errorf("%d %s", p.More, p.que())
	}
}

// ---- Los ejemplos ----

// ejemplo compara con api/fixtures/asistente, que lee también la app.
func (x *chatDePrueba) ejemplo(nombre, op string, in any) {
	x.t.Helper()
	_, body := x.bien(op, in)
	apptest.Fixture(x.t, "asistente", nombre, []byte(body))
}

func cuando(s string) time.Time {
	c, err := time.ParseInLocation("2006-01-02 15:04:05", s, madrid)
	if err != nil {
		panic(err)
	}
	return c
}

// La historia de los ejemplos, con todos los tipos de elementos.
func TestEjemplosDelChat(t *testing.T) {
	x := nuevoChat(t)
	c := x.conf
	c.APIKey = ""
	x.config.Store(&c)
	x.ejemplo("chat.get-vacio", "chat.get", campos{})
	c = x.conf
	c.Apps = append(slices.Clone(c.Apps), "agenda")
	x.config.Store(&c)
	x.nuevo.ahora = func() time.Time { return cuando("2026-12-28 20:30:00") } // una pregunta, aún sin caducar

	x.sql(`INSERT INTO chats (chat_id, reset_at, owner, owner_since) VALUES (42, $1, 'ana', '-infinity')`, cuando("2026-12-29 08:59:59"))
	id := func(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
	turno := func(n int, via, estado string, puede bool) {
		x.sql(`INSERT INTO turns (id, chat_id, owner, client_id, via, state, can_retry, said_at) VALUES ($1, 42, 'ana', $2, $3, $4, $5, now())`, n, id(n), via, estado, puede)
	}
	mensaje := func(n, turno int, role, hora, texto string) {
		x.sql(`INSERT INTO messages (id, chat_id, role, sealed, turn_id, said_at, created_at) VALUES ($1, 42, $2, $3, $4, $5, $5)`,
			n, role, x.store.box.SealString(sealTurn, texto), turno, cuando(hora))
	}
	evento := func(seq, turno int, tipo tipoEvento, hora string, datos any) {
		sealed, err := x.store.box.SealJSON(sealEvento, datos)
		if err != nil {
			t.Fatal(err)
		}
		x.sql(`INSERT INTO events (chat_id, seq, owner, kind, turn_id, sealed, created_at) VALUES (42, $1, 'ana', $2, nullif($3, 0), $4, $5)`, seq, string(tipo), turno, sealed, cuando(hora))
	}
	pregunta := func(n int, estado string, g askGuardada) {
		sealed, err := x.store.box.SealJSON(sealAsk, g)
		if err != nil {
			t.Fatal(err)
		}
		x.sql(`INSERT INTO asks (id, chat_id, owner, turn_id, code_key, sealed, state, expires_at) VALUES ($1, 42, 'ana', 42, $2, $3, $4, $5)`, id(n), n, sealed, estado, cuando("2026-12-28 20:35:09"))
	}
	olvidar := func(n int) []opcion { return []opcion{{Texto: "Olvidar", Dato: botonOlvida + id(n)}} }

	turno(41, "telegram", "hecho", true)
	mensaje(101, 41, "user", "2026-12-28 20:15:00", "¿Qué tengo mañana?")
	mensaje(102, 41, "assistant", "2026-12-28 20:15:06", "Mañana tienes **dos cosas**:\n- 09:30, llevar el coche al taller\n- 18:00, **clase de cerámica**\n\n"+
		"Lo tienes en [[web:agenda]] y el taller en [su página](https://taller.example/citas).")
	turno(42, "web", "hecho", false)
	mensaje(103, 42, "user", "2026-12-28 20:20:00", "[foto] Apunta la revisión y quita la cita vieja")
	mensaje(104, 42, "assistant", "2026-12-28 20:20:09", "Te pido que confirmes las dos cosas.")
	evento(207, 42, evMensajeFin, "2026-12-28 20:20:09", evMensaje{ID: 104, Avisos: []avisoGuardado{{Texto: "Lo recordaré: «El taller cierra los sábados»", Botones: olvidar(71)}}})
	revision := "Revisión del coche, 12 de enero a las 10:00"
	pregunta(61, askHecha, askGuardada{Titulo: "Crear evento", Texto: revision, Porque: whyOutside, Fin: revision + " — Hecho."})
	pregunta(62, askPendiente, askGuardada{Titulo: "Borrar evento", Texto: "Revisión del coche, 5 de enero a las 10:00", Borra: true})
	evento(211, 0, evOrden, "2026-12-29 09:00:00", evOrdenDada{Pide: "/nuevo", Aviso: avisoGuardado{Texto: "Conversación nueva. ¿En qué te ayudo?"}})
	turno(43, "web", "fallido", false)
	mensaje(105, 43, "user", "2026-12-29 09:01:00", "[PDF: recibo-luz.pdf] "+miraEsto)
	evento(213, 43, evTurnoError, "2026-12-29 09:01:20", evError{Codigo: codProveedor, Mensaje: "El modelo no ha contestado. El PDF no se guarda: vuelve a mandarlo."})
	turno(44, "web", "parado", true)
	mensaje(106, 44, "user", "2026-12-29 09:03:00", "Apunta pan y leche y dime qué hay de cena")
	evento(215, 44, evTurnoError, "2026-12-29 09:03:10", evError{Codigo: codCancelado, Mensaje: "Lo has parado.", Hecho: []string{"Añadir a la compra: pan y leche"}})
	evento(216, 0, evOrden, "2026-12-29 09:03:10", evOrdenDada{Aviso: avisoGuardado{Texto: "Lo recordaré: «Los martes cena ligera»", Botones: olvidar(72)}})
	turno(45, "web", "en_curso", true)
	mensaje(107, 45, "user", "2026-12-29 09:05:00", "¿Y el sábado estoy libre?")
	x.sql(`UPDATE chats SET last_seq = 217`)
	x.progreso(turnoDePrueba(45), evTurnoInicio, nil)
	x.ejemplo("chat.get", "chat.get", campos{})
	x.progreso(turnoDePrueba(45), evHerrInicio, []string{"agenda_dia"})
	x.ejemplo("chat.get-haciendo", "chat.get", campos{"seq": 217, "doing": campos{"turn": 45}, "wait": 20})
	x.piezas().directo.acaba(42, 45)
	x.ejemplo("chat.get-igual", "chat.get", campos{"seq": 217})

	// Lo de antes ha caducado, y Talia ofrece dos botones.
	x.sql(`DELETE FROM messages WHERE id < 107`)
	x.sql(`DELETE FROM events`)
	x.sql(`UPDATE turns SET state = 'hecho'`)
	x.sql(`UPDATE chats SET last_seq = 218, reset_at = '-infinity'`)
	mensaje(108, 45, "assistant", "2026-12-29 09:05:07", "Sí, todo el día. ¿Te apunto algo?\n(Opciones: Sí, comida | No, gracias)")
	x.ejemplo("chat.get-opciones", "chat.get", campos{})
	pregunta(63, askHecha, askGuardada{Texto: "Revisión del coche, 5 de enero a las 10:00", Fin: "Revisión del coche, 5 de enero a las 10:00 — Hecho."})
	x.ejemplo("chat.answer", "chat.answer", campos{"ask": id(63), "yes": true})
	x.ejemplo("chat.action", "chat.action", campos{"data": botonOlvida + id(71)})
}

func turnoDePrueba(id int64) turno { return turno{ID: id, Chat: 42} }

// Lo que contesta al escribir.
func TestEjemplosDeEscribir(t *testing.T) {
	x := nuevoChat(t)
	mapa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"address":{"suburb":"Centro","city":"Villaprueba"}}`)
	}))
	t.Cleanup(mapa.Close)
	x.geo.Nominatim = mapa.URL
	x.contes = func(ctx context.Context, _ turno) (cierre, []ask) {
		<-ctx.Done()
		return cierre{Estado: turnoParado, Codigo: codCancelado, Texto: "Lo has parado."}, nil
	}
	x.sql(`ALTER SEQUENCE turns_id_seq RESTART WITH 45`)
	x.ejemplo("chat.send", "chat.send", campos{"id": "ejemplo-uno", "text": "¿Y el sábado estoy libre?"})
	<-x.llegado
	dir, _ := x.ponVoz()
	escribeFichero(t, dir, "dicho", "Recuérdame llamar al taller el lunes")
	ct, form := formularioCon("nota.ogg", []byte("OggS una nota"), "id_cliente", "ejemplo-voz", "tipo", "voz")
	code, body := x.pide(movilDe("ana"), "POST", "/api/v1/chat.attach", ct, form)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	apptest.Fixture(t, "asistente", "chat.attach", []byte(body))
	x.ejemplo("chat.stop", "chat.stop", campos{"turn": 45})
	x.espera(45)
	x.ejemplo("chat.retry", "chat.retry", campos{"turn": 45})
	for _, id := range []int64{45, 46} {
		x.bien("chat.stop", campos{"turn": id})
		x.espera(id)
	}
	x.sql(`UPDATE chats SET last_seq = 210`)
	x.ejemplo("chat.send-orden", "chat.send", campos{"id": "ejemplo-orden", "text": "/ayuda"})
	x.sql(`UPDATE chats SET last_seq = 218`)
	x.ejemplo("chat.location", "chat.location", campos{"id": "ejemplo-sitio", "lat": 40.1, "lon": -3.1})
	x.ejemplo("chat.clear", "chat.clear", campos{"keep": false})
}

func escribeFichero(t *testing.T, dir, nombre, texto string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, nombre), []byte(texto), 0o600); err != nil {
		t.Fatal(err)
	}
}
