package asistente

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/ops"
	"homeserver/platform/seal"
)

// chatDePrueba es el asistente con sus páginas, y un modelo que es una función. Como en
// newTestAgent, con una sola conexión a la base: el directo no se la puede quedar.
type chatDePrueba struct {
	*agent
	t       *testing.T
	tg      *fakeTelegram
	conf    config
	url     string
	h       http.Handler
	parar   chan struct{}
	contes  func(ctx context.Context, t turno) (cierre, []ask) // lo que contesta el modelo
	llegado chan turno
	logs    *apptest.Log
}

func nuevoChat(t *testing.T) *chatDePrueba {
	t.Helper()
	x := &chatDePrueba{t: t, parar: make(chan struct{}), llegado: make(chan turno, 50), logs: &apptest.Log{}}
	x.agent, x.tg, x.conf = newTestAgent(t)
	x.log = x.logs.Logger()
	x.contes = func(_ context.Context, t turno) (cierre, []ask) {
		return cierre{Estado: turnoHecho, Texto: "Contesto a " + t.Oculto}, nil
	}
	x.monta()
	return x
}

func (x *chatDePrueba) monta() {
	x.t.Helper()
	p := x.piezas()
	p.directo.parando = x.parar
	p.cola.resuelve = func(ctx context.Context, _ config, t turno, d destino) {
		x.llegado <- t
		f, qs := x.contes(ctx, t)
		if err := x.acabaTurno(ctx, t, f, qs); err != nil {
			x.log.Error("acabar", "err", err)
			return
		}
		if f.Estado == turnoHecho {
			d.contesta(ctx, t, respuesta{Texto: f.Texto, Opciones: f.Opciones, Preguntas: qs, Avisos: f.Avisos})
		} else {
			d.falla(ctx, t, f.Texto, f.Avisos)
		}
	}
	env := &app.Env{Mux: http.NewServeMux(), Log: x.log, Name: "asistente", Title: "Asistente"}
	site, err := webSite(env)
	if err != nil {
		x.t.Fatal(err)
	}
	x.chatRutas(site)
	x.memoriaRutas(site)
	srv := httptest.NewServer(env.Mux)
	x.t.Cleanup(srv.Close)
	x.url, x.h = srv.URL, env.Mux
}

// reinicia es otro proceso con la misma base.
func (x *chatDePrueba) reinicia() {
	x.t.Helper()
	box, _ := seal.Load("")
	viejo := x.agent
	x.agent = newAgent(store{viejo.store.db, box}, x.log, x.t.TempDir(), testConf(viejo.apps.gateway))
	x.store = viejo.store
	x.loop, x.once, x.telegramAt = viejo.loop, viejo.once, viejo.telegramAt
	x.config.Store(&x.conf)
	x.parar = make(chan struct{})
	x.monta()
}

type quien map[string]string

func ana() quien {
	return quien{"X-Auth-User": "ana", "X-Auth-Name": "Ana", "X-Auth-Role": "usuario", "X-Auth-Via": "web", "Sec-Fetch-Site": "same-origin"}
}

func (q quien) con(k, v string) quien { q[k] = v; return q }

func (x *chatDePrueba) pide(q quien, method, ruta, tipo, cuerpo string) (int, string) {
	x.t.Helper()
	req, _ := http.NewRequestWithContext(x.t.Context(), method, x.url+ruta, strings.NewReader(cuerpo))
	for k, v := range q {
		req.Header.Set(k, v)
	}
	if tipo != "" {
		req.Header.Set("Content-Type", tipo)
	}
	c := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		x.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body) // de un stream que no debía abrirse, lo que dé tiempo
	return res.StatusCode, string(b)
}

func (x *chatDePrueba) json(ruta string, in any) (int, map[string]any) {
	x.t.Helper()
	b, _ := json.Marshal(in)
	code, body := x.pide(ana(), "POST", ruta, "application/json", string(b))
	var out map[string]any
	json.Unmarshal([]byte(body), &out)
	return code, out
}

func (x *chatDePrueba) escribe(id, texto string) int64 {
	x.t.Helper()
	code, out := x.json("/chat/mensajes", map[string]any{"id_cliente": id, "texto": texto})
	if code != 202 {
		x.t.Fatalf("%q: %d %v", texto, code, out)
	}
	n, _ := out["turno"].(float64)
	return int64(n)
}

func (x *chatDePrueba) espera(turno int64) {
	x.t.Helper()
	select {
	case <-x.piezas().cola.fin(turno):
	case <-time.After(10 * time.Second):
		x.t.Fatal("el turno no acaba")
	}
}

func (x *chatDePrueba) estado(turno int64) (s string) {
	x.t.Helper()
	if err := x.store.db.QueryRow(x.t.Context(), `SELECT state || ' ' || coalesce(error_code, '') FROM turns WHERE id = $1`, turno).Scan(&s); err != nil {
		x.t.Fatal(err)
	}
	return s
}

func (x *chatDePrueba) cuenta(sql string, args ...any) (n int) {
	x.t.Helper()
	if err := x.store.db.QueryRow(x.t.Context(), sql, args...).Scan(&n); err != nil {
		x.t.Fatal(err)
	}
	return n
}

func (x *chatDePrueba) sync(desde int64) (tipos []string, hasta int64, cuerpo string) {
	x.t.Helper()
	code, body := x.pide(ana(), "GET", fmt.Sprintf("/chat/sync?desde=%d", desde), "", "")
	var out struct {
		Eventos       []enviado
		Hasta         int64
		Resincronizar bool
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || code != 200 {
		x.t.Fatalf("sync: %d %s", code, body)
	}
	if out.Resincronizar {
		return []string{"resincronizar"}, out.Hasta, body
	}
	for _, e := range out.Eventos {
		tipos = append(tipos, string(e.Tipo))
	}
	return tipos, out.Hasta, body
}

// El chat es de una sola cuenta y solo de su sesión en el navegador. Con un token (el de la
// cuenta también: es el que tiene el modelo) no se lee ni se escribe nada.
func TestChatSoloSuCuenta(t *testing.T) {
	x := nuevoChat(t)
	x.espera(x.escribe("primero-1", "el código del portal es SECRETO"))
	sin := ana()
	delete(sin, "X-Auth-Via")
	malos := map[string]quien{"otra cuenta": ana().con("X-Auth-User", "eva"), "token": ana().con("X-Auth-Via", "token"),
		"sin vía": sin, "nadie": {"Sec-Fetch-Site": "same-origin"}, "servicio": ana().con("X-Auth-User", "")}
	rutas := []struct{ m, r, tipo, cuerpo string }{
		{"GET", "/", "", ""}, {"POST", "/", "application/x-www-form-urlencoded", "texto=hola&id_cliente=otro-uno-1"},
		{"GET", "/chat/sync?desde=0", "", ""}, {"GET", "/chat/directo?desde=0", "", ""},
		{"POST", "/chat/mensajes", "application/json", `{"id_cliente":"otro-uno-2","texto":"hola"}`},
		{"POST", "/chat/turnos/1/parar", "application/json", `{}`}, {"POST", "/chat/turnos/1/reintentar", "application/json", `{}`},
		{"POST", "/turnos/1/reintentar", "application/x-www-form-urlencoded", ""},
		{"POST", "/chat/preguntas/" + nuevoUUID(), "application/json", `{"si":true}`}, {"POST", "/preguntas/" + nuevoUUID(), "application/x-www-form-urlencoded", "si=1"},
		{"POST", "/chat/acciones", "application/json", `{"dato":"m:t"}`}, {"POST", "/acciones", "application/x-www-form-urlencoded", "dato=m:t"},
		{"GET", "/recuerdos", "", ""},
	}
	for n, q := range malos {
		for _, r := range rutas {
			code, body := x.pide(q, r.m, r.r, r.tipo, r.cuerpo)
			quiero := []int{401, 403}
			if n == "sin vía" { // la pasarela aún no ha dado su clave: que vuelva a probar
				quiero = []int{503}
			}
			if !slices.Contains(quiero, code) || strings.Contains(body, "SECRETO") {
				t.Errorf("%s, %s %s: %d %.200s", n, r.m, r.r, code, body)
			}
		}
	}
	if n := x.cuenta(`SELECT count(*) FROM turns`); n != 1 {
		t.Errorf("%d turnos", n)
	}
	if code, body := x.pide(ana(), "GET", "/", "", ""); code != 200 || !strings.Contains(body, "SECRETO") {
		t.Errorf("la suya: %d", code)
	}
	// Si el asistente pasa a otra cuenta, la nueva no ve lo de la anterior.
	c := x.conf
	c.AppsUser = "eva"
	x.config.Store(&c)
	eva := ana().con("X-Auth-User", "eva")
	for _, r := range []string{"/", "/chat/sync?desde=0"} {
		if code, body := x.pide(eva, "GET", r, "", ""); code != 200 || strings.Contains(body, "SECRETO") {
			t.Errorf("la cuenta nueva, %s: %d, lo ve: %v", r, code, strings.Contains(body, "SECRETO"))
		}
	}
	if code, body := x.pide(eva, "POST", "/chat/mensajes", "application/json", `{"id_cliente":"eva-uno-1","texto":"hola"}`); code != 202 {
		t.Errorf("la cuenta nueva escribe: %d %s", code, body)
	}
	if _, body := x.pide(eva, "GET", "/", "", ""); strings.Contains(body, "SECRETO") || !strings.Contains(body, "hola") {
		t.Error("después de escribir, la cuenta nueva ve lo de la otra")
	}
}

func TestChatPeticiones(t *testing.T) {
	x := nuevoChat(t)
	bien := `{"id_cliente":"peticion-1","texto":"hola"}`
	for n, c := range map[string]struct {
		q            quien
		tipo, cuerpo string
		code         int
	}{
		"formulario":  {ana(), "application/x-www-form-urlencoded", bien, 403},
		"texto":       {ana(), "text/plain", bien, 403},
		"otro sitio":  {ana().con("Sec-Fetch-Site", "cross-site"), "application/json", bien, 403},
		"sin origen":  {ana().con("Sec-Fetch-Site", ""), "application/json", bien, 403},
		"enorme":      {ana(), "application/json", `{"id_cliente":"peticion-1","texto":"` + strings.Repeat("a", maxCuerpo) + `"}`, 413},
		"muy largo":   {ana(), "application/json", `{"id_cliente":"peticion-1","texto":"` + strings.Repeat("a", maxTexto+1) + `"}`, 413},
		"vacío":       {ana(), "application/json", `{"id_cliente":"peticion-1","texto":"  "}`, 400},
		"sin id":      {ana(), "application/json", `{"texto":"hola"}`, 400},
		"de Telegram": {ana(), "application/json", `{"id_cliente":"tg:12345678","texto":"hola"}`, 400},
		"botón ajeno": {ana(), "application/json", `{"id_cliente":"peticion-1","opcion":{"mensaje":99,"n":0}}`, 409},
		"no es JSON":  {ana(), "application/json", `hola`, 400},
	} {
		if code, body := x.pide(c.q, "POST", "/chat/mensajes", c.tipo, c.cuerpo); code != c.code || !strings.Contains(body, `"error"`) {
			t.Errorf("%s: %d %s", n, code, body)
		}
	}
	if n := x.cuenta(`SELECT count(*) FROM turns`); n != 0 {
		t.Errorf("%d turnos", n)
	}
	if code, _ := x.pide(ana().con("Sec-Fetch-Site", "cross-site"), "GET", "/chat/sync?desde=0", "", ""); code != 403 {
		t.Error("sync desde otro sitio", code)
	}
}

// El mismo mensaje dos veces vale por uno; con otro texto, se rechaza. Los mensajes se
// contestan de uno en uno y en orden, y no esperan más de tres.
func TestCola(t *testing.T) {
	x := nuevoChat(t)
	sigue := make(chan struct{})
	x.contes = func(ctx context.Context, t turno) (cierre, []ask) {
		<-sigue
		return cierre{Estado: turnoHecho, Texto: "R:" + t.Texto}, nil
	}
	uno := x.escribe("cola-uno-1", "uno")
	<-x.llegado
	if code, out := x.json("/chat/mensajes", map[string]any{"id_cliente": "cola-uno-1", "texto": "uno"}); code != 200 || int64(out["turno"].(float64)) != uno {
		t.Errorf("repetido: %d %v", code, out)
	}
	if code, _ := x.json("/chat/mensajes", map[string]any{"id_cliente": "cola-uno-1", "texto": "otra cosa"}); code != 409 {
		t.Errorf("mismo id, otro texto: %d", code)
	}
	ultimo := int64(0)
	for i := range maxEspera {
		ultimo = x.escribe(fmt.Sprintf("cola-mas-%d", i), fmt.Sprint("n", i))
	}
	if code, out := x.json("/chat/mensajes", map[string]any{"id_cliente": "cola-llena", "texto": "no cabe"}); code != 409 || !strings.Contains(fmt.Sprint(out), "cola_llena") {
		t.Errorf("llena: %d %v", code, out)
	}
	// Uno de Telegram entra siempre: allí ya se ha dado por recibido.
	r, err := x.recibe(t.Context(), x.conf, entrada{Texto: "de Telegram", Via: viaTelegram, IDCliente: "tg:7"}, deWeb{})
	if err != nil {
		t.Fatal(err)
	}
	if len(x.llegado) != 0 {
		t.Error("contesta dos a la vez")
	}
	close(sigue)
	x.espera(ultimo)
	<-r.Fin
	var orden []string
	for len(x.llegado) > 0 {
		orden = append(orden, (<-x.llegado).Texto)
	}
	if got := strings.Join(orden, ","); got != "n0,n1,n2,de Telegram" {
		t.Errorf("orden: %s", got)
	}
	if n := x.cuenta(`SELECT count(*) FROM messages WHERE role = 'user'`); n != 5 {
		t.Errorf("%d mensajes", n)
	}
}

// Que contestar entre en pánico no deja la cola colgada: se cuenta y sigue con el siguiente.
func TestColaPanico(t *testing.T) {
	x := nuevoChat(t)
	x.contes = func(_ context.Context, t turno) (cierre, []ask) {
		if t.Texto == "rompe" {
			panic("SECRETO")
		}
		return cierre{Estado: turnoHecho, Texto: "bien"}, nil
	}
	a, b := x.escribe("panico-uno", "rompe"), x.escribe("panico-dos", "sigue")
	x.espera(a)
	x.espera(b)
	if x.estado(a) != "fallido interno" || x.estado(b) != "hecho " {
		t.Errorf("%q %q", x.estado(a), x.estado(b))
	}
	tipos, _, _ := x.sync(0)
	if got := strings.Join(tipos, ","); !strings.Contains(got, "turno.error") || !strings.Contains(got, "mensaje.fin") {
		t.Error(got)
	}
}

func TestPararYReintentar(t *testing.T) {
	x := nuevoChat(t)
	x.contes = func(ctx context.Context, t turno) (cierre, []ask) {
		if t.Intento > 1 {
			return cierre{Estado: turnoHecho, Texto: fmt.Sprint("intento ", t.Intento, " de ", t.Oculto)}, nil
		}
		<-ctx.Done()
		return cierre{Estado: turnoParado, Codigo: codCancelado, Texto: textoDeCodigo(codCancelado)}, nil
	}
	a, b := x.escribe("parar-uno-1", "llama al 612 345 678"), x.escribe("parar-dos-2", "espera")
	<-x.llegado
	// El que espera, sin haber empezado; el que está en marcha, también.
	for _, id := range []int64{b, a} {
		if code, out := x.json(fmt.Sprintf("/chat/turnos/%d/parar", id), nil); code != 200 {
			t.Fatalf("parar: %d %v", code, out)
		}
		x.espera(id)
		if x.estado(id) != "parado cancelado" {
			t.Errorf("%q", x.estado(id))
		}
	}
	if len(x.llegado) != 0 {
		t.Error("se ha contestado el que se quitó de la cola")
	}
	if code, _ := x.json(fmt.Sprintf("/chat/turnos/%d/parar", a), nil); code != 409 {
		t.Error("parar dos veces", code)
	}
	if code, _ := x.json(fmt.Sprintf("/chat/turnos/%d/reintentar", a), nil); code != 202 {
		t.Fatal("reintentar", code)
	}
	x.espera(a)
	if got := <-x.llegado; got.Intento != 2 || got.Texto != "llama al 612 345 678" || strings.Contains(got.Oculto, "612") {
		t.Errorf("%+v", got)
	}
	if x.estado(a) != "hecho " || x.cuenta(`SELECT count(*) FROM messages WHERE role = 'user'`) != 2 {
		t.Error(x.estado(a))
	}
	// Ya contestado, o de hace más de un día, o de antes de empezar de nuevo, no.
	no := func(que string) {
		t.Helper()
		if code, out := x.json(fmt.Sprintf("/chat/turnos/%d/reintentar", b), nil); code != 409 {
			t.Errorf("%s: %d %v", que, code, out)
		}
		if _, body := x.pide(ana(), "GET", "/", "", ""); strings.Contains(body, "/reintentar") {
			t.Errorf("%s: enseña el botón", que)
		}
	}
	if _, body := x.pide(ana(), "GET", "/", "", ""); !strings.Contains(body, "/reintentar") {
		t.Error("no enseña el botón de reintentar")
	}
	x.cuenta(`WITH u AS (UPDATE turns SET created_at = now() - interval '25 hours' WHERE id = $1 RETURNING 1) SELECT count(*) FROM u`, b)
	no("de ayer")
	x.cuenta(`WITH u AS (UPDATE turns SET created_at = now() WHERE id = $1 RETURNING 1) SELECT count(*) FROM u`, b)
	x.cuenta(`WITH u AS (UPDATE chats SET reset_at = now() + interval '1 second' RETURNING 1) SELECT count(*) FROM u`)
	no("de antes de /nuevo")
}

// Un reinicio a medias: lo que había en la base se da por interrumpido, se puede reintentar,
// y a quien escribió por Telegram se le dice. Con el programa parando, el turno se corta y no
// empieza otro.
func TestReinicioAMedias(t *testing.T) {
	x := nuevoChat(t)
	causa := make(chan error, 1)
	x.contes = func(ctx context.Context, t turno) (cierre, []ask) {
		<-ctx.Done()
		causa <- context.Cause(ctx)
		return cierre{Estado: turnoEnCurso}, nil // no lo da por acabado
	}
	a := x.escribe("reinicio-1", "a medias")
	<-x.llegado
	r, err := x.recibe(t.Context(), x.conf, entrada{Texto: "llama al 612 345 678", Via: viaTelegram, IDCliente: "tg:9"}, deWeb{})
	if err != nil {
		t.Fatal(err)
	}
	close(x.parar)
	x.espera(a)
	if err := <-causa; err != errParando {
		t.Error(err)
	}
	if len(x.llegado) != 0 || x.estado(r.Turno) != "espera " {
		t.Error("parando, ha empezado otro")
	}
	x.reinicia()
	x.recupera(t.Context(), x.conf)
	if x.estado(a) != "interrumpido interrumpido" || x.estado(r.Turno) != "interrumpido interrumpido" {
		t.Errorf("%q %q", x.estado(a), x.estado(r.Turno))
	}
	if !strings.Contains(x.tg.last(), "612 345 678") || !strings.Contains(fmt.Sprint(x.tg.markup), fmt.Sprint(botonReintenta, r.Turno)) || len(x.tg.sent) != 1 {
		t.Errorf("a Telegram: %q %v", x.tg.sent, x.tg.markup)
	}
	x.contes = func(_ context.Context, t turno) (cierre, []ask) {
		return cierre{Estado: turnoHecho, Texto: "ahora sí"}, nil
	}
	x.pressed(t.Context(), x.agent.tg(x.conf), x.conf, &tgCallback{ID: "q", From: tgUser{ID: 42}, Data: fmt.Sprint(botonReintenta, r.Turno), Message: msg(42, "")})
	if x.estado(r.Turno) != "hecho " || x.tg.last() != "ahora sí" {
		t.Errorf("reintentado: %q %q", x.estado(r.Turno), x.tg.last())
	}
	// De otra persona, no.
	x.pressed(t.Context(), x.agent.tg(x.conf), x.conf, &tgCallback{ID: "q", From: tgUser{ID: 7}, Data: fmt.Sprint(botonReintenta, a), Message: msg(7, "")})
	if x.estado(a) != "interrumpido interrumpido" {
		t.Error("lo ha reintentado otro")
	}
}

// El directo cuenta lo que pasa en orden, sigue donde se quedó y no ocupa la conexión a la
// base; si falta algo, manda empezar de nuevo.
func TestDirecto(t *testing.T) {
	x := nuevoChat(t)
	abre := func(desde int64) (*bufio.Scanner, func()) {
		ctx, cancel := context.WithCancel(t.Context())
		req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/chat/directo?desde=%d", x.url, desde), nil)
		for k, v := range ana() {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil || res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatal(err, res)
		}
		return bufio.NewScanner(res.Body), func() { cancel(); res.Body.Close() }
	}
	hasta := func(s *bufio.Scanner, fin string) (evs []string) {
		for s.Scan() {
			if e, ok := strings.CutPrefix(s.Text(), "event: "); ok {
				if evs = append(evs, e); e == fin {
					return evs
				}
			}
		}
		t.Fatalf("se corta sin %s: %v", fin, evs)
		return nil
	}
	s, cierra := abre(0)
	defer cierra()
	x.contes = func(_ context.Context, t turno) (cierre, []ask) {
		x.progreso(t, evHerrInicio, []string{"agenda_dia"})
		return cierre{Estado: turnoHecho, Texto: "ya"}, nil
	}
	a := x.escribe("directo-uno", "hola")
	if got := strings.Join(hasta(s, "mensaje.fin"), ","); !strings.HasPrefix(got, "mensaje.nuevo") {
		t.Error(got)
	}
	x.espera(a)
	_, ultimo, _ := x.sync(0)
	if ultimo != 2 {
		t.Errorf("hasta %d", ultimo)
	}
	s2, cierra2 := abre(1) // vuelve: solo lo que le falta
	defer cierra2()
	if got := hasta(s2, "mensaje.fin"); len(got) != 1 {
		t.Error(got)
	}
	x.cuenta(`WITH d AS (DELETE FROM events WHERE seq = 1 RETURNING 1) SELECT count(*) FROM d`)
	for _, desde := range []int64{0, 99} {
		if tipos, _, _ := x.sync(desde); fmt.Sprint(tipos) != "[resincronizar]" {
			t.Errorf("desde %d: %v", desde, tipos)
		}
	}
	close(x.parar) // un despliegue: se despide y se cierra, sin agotar el plazo de parada
	hasta(s, "reconectar")
	if s.Scan() && s.Scan() && s.Scan() && s.Scan() {
		t.Error("sigue abierto")
	}
}

// Una pregunta se contesta una vez, en la web o en Telegram, y su código no sale de aquí: ni a
// la página, ni a los eventos, ni en claro a la base.
func TestPreguntasEnLaWeb(t *testing.T) {
	for _, desde := range []via{viaWeb, viaTelegram} {
		t.Run(string(desde), func(t *testing.T) {
			y := newConfirming(t, true)
			x := &chatDePrueba{agent: y.agent, t: t, tg: y.tg, conf: y.conf, parar: make(chan struct{}), llegado: make(chan turno, 50), logs: &apptest.Log{}}
			x.monta()
			const codigo = "CODIGOsecretoDELaApp12345678"
			y.app.pending[codigo] = coffee
			x.contes = func(_ context.Context, t turno) (cierre, []ask) {
				return cierre{Estado: turnoHecho, Texto: "Lo borro si lo confirmas."}, []ask{{app: "gastos", ConfirmMeta: ops.ConfirmMeta{ID: codigo, Title: "Borrar un movimiento", Text: coffeeAsk, Kind: kindDestructive, ExpiresAt: time.Now().Add(10 * time.Minute)}}}
			}
			x.espera(x.escribe("pregunta-1", "borra el café"))
			asks, err := x.store.asks(t.Context(), 42, "ana", `true`)
			if err != nil || len(asks) != 1 || asks[0].Codigo != codigo {
				t.Fatalf("%v %+v", err, asks)
			}
			apptest.NoPlain(t, x.store.db, "asks", codigo, coffeeAsk, "Borrar un movimiento")
			apptest.NoPlain(t, x.store.db, "events", codigo, coffeeAsk, "Lo borro")
			_, _, evs := x.sync(0)
			_, pag := x.pide(ana(), "GET", "/", "", "")
			if strings.Contains(evs+pag, codigo) || !strings.Contains(evs, "aprobacion.pedida") || !strings.Contains(pag, coffeeAsk) {
				t.Errorf("código fuera: %v; %s", strings.Contains(evs+pag, codigo), evs)
			}
			ruta := "/chat/preguntas/" + asks[0].ID
			pulsa := func() { y.press(actConfirm+":gastos:"+codigo, msg(42, "")) }
			if desde == viaWeb {
				x.cuenta(`WITH u AS (UPDATE asks SET tg_message = 77 RETURNING 1) SELECT count(*) FROM u`)
				if code, out := x.json(ruta, map[string]any{"si": true}); code != 200 || out["estado"] != askHecha {
					t.Fatalf("%d %v", code, out)
				}
			} else {
				pulsa()
			}
			if y.app.has(coffee) {
				t.Fatal("no se ha borrado")
			}
			if desde == viaWeb { // y en Telegram se quedan sin botones
				var e map[string]any
				for i := 0; i < 100 && e["message_id"] != float64(77); i++ {
					time.Sleep(20 * time.Millisecond)
					e = y.lastEdit()
				}
				if e["message_id"] != float64(77) || !strings.Contains(fmt.Sprint(e["text"]), "Hecho.") {
					t.Errorf("el mensaje de Telegram sigue igual: %v", e)
				}
			}
			// Pulsada otra vez en el otro sitio: no se repite.
			pulsa()
			if code, out := x.json(ruta, map[string]any{"si": false}); code != 200 || out["estado"] != askHecha {
				t.Errorf("otra vez: %d %v", code, out)
			}
			if len(y.app.posts) != 1 {
				t.Errorf("%d peticiones a la app", len(y.app.posts))
			}
			if _, _, evs := x.sync(0); strings.Count(evs, "aprobacion.resuelta") != 1 {
				t.Error(evs)
			}
			h, _ := x.store.history(t.Context(), 42, 10)
			if s := fmt.Sprint(h); !strings.Contains(s, "[botón] Confirmar") || !strings.Contains(s, "Hecho: ") {
				t.Error(s)
			}
			if _, pag := x.pide(ana(), "GET", "/", "", ""); strings.Contains(pag, "[botón]") || !strings.Contains(pag, "Hecho.") {
				t.Error("la página enseña lo que es para el modelo, o no enseña cómo acabó")
			}
		})
	}
	// Si la app no contesta, el botón sigue valiendo.
	y := newConfirming(t, true)
	x := &chatDePrueba{agent: y.agent, t: t, tg: y.tg, conf: y.conf, parar: make(chan struct{}), llegado: make(chan turno, 50), logs: &apptest.Log{}}
	x.monta()
	y.app.pending["codigo-otro"] = coffee
	x.contes = func(_ context.Context, t turno) (cierre, []ask) {
		return cierre{Estado: turnoHecho, Texto: "x"}, []ask{{app: "gastos", ConfirmMeta: ops.ConfirmMeta{ID: "codigo-otro", Title: "Borrar un movimiento", Text: coffeeAsk, Kind: kindDestructive, ExpiresAt: time.Now().Add(10 * time.Minute)}}}
	}
	x.espera(x.escribe("pregunta-2", "borra el café"))
	asks, _ := x.store.asks(t.Context(), 42, "ana", `true`)
	y.app.mu.Lock()
	y.app.broken = true
	y.app.mu.Unlock()
	if code, _ := x.json("/chat/preguntas/"+asks[0].ID, map[string]any{"si": true}); code != 503 {
		t.Error(code)
	}
	y.app.mu.Lock()
	y.app.broken = false
	y.app.mu.Unlock()
	if code, out := x.json("/chat/preguntas/"+asks[0].ID, map[string]any{"si": true}); code != 200 || out["estado"] != askHecha {
		t.Errorf("después: %d %v", code, out)
	}
}

// Sin JavaScript: se escribe, se elige un botón y se manda una orden con formularios.
func TestChatSinJavaScript(t *testing.T) {
	x := nuevoChat(t)
	const form = "application/x-www-form-urlencoded"
	x.contes = func(_ context.Context, t turno) (cierre, []ask) {
		if t.Etiqueta == buttonLabel {
			return cierre{Estado: turnoHecho, Texto: "Elegido: " + t.Texto}, nil
		}
		return cierre{Estado: turnoHecho, Texto: "<b>Hola</b> **fuerte** [aquí](https://ejemplo.es/a) [mal](javascript:alert(1))", Opciones: []opcion{{"El martes", "x"}, {"El jueves", "y"}}}, nil
	}
	if code, _ := x.pide(ana(), "POST", "/", form, "id_cliente=formulario-1&texto=Hola+%3Cscript%3E"); code != 303 {
		t.Fatal(code)
	}
	_, pag := x.pide(ana(), "GET", "/", "", "")
	for _, s := range []string{"Hola &lt;script&gt;", "&lt;b&gt;Hola", "<strong>fuerte</strong>", `href="https://ejemplo.es/a"`, "(ejemplo.es)", "El jueves", `name="opcion"`} {
		if !strings.Contains(pag, s) {
			t.Errorf("falta %s", s)
		}
	}
	if strings.Contains(pag, "href=\"javascript") || strings.Contains(pag, "<b>") || strings.Contains(pag, "(Opciones:") {
		t.Error("la página enseña lo que no debe")
	}
	id := x.cuenta(`SELECT max(id) FROM messages`)
	if code, _ := x.pide(ana(), "POST", "/", form, fmt.Sprintf("id_cliente=formulario-2&opcion=%d:1", id)); code != 303 {
		t.Fatal(code)
	}
	x.pide(ana(), "POST", "/", form, "id_cliente=formulario-3&texto=/uso")
	_, pag = x.pide(ana(), "GET", "/", "", "")
	if !strings.Contains(pag, "Elegido: El jueves") || !strings.Contains(pag, "peticiones al modelo") || strings.Contains(pag, `name="opcion"`) {
		t.Error("opción u orden: ", pag)
	}
	if n := x.cuenta(`SELECT count(*) FROM turns`); n != 2 {
		t.Errorf("la orden entra en el hilo: %d turnos", n)
	}
	// Otra vez el mismo formulario (atrás y enviar): no se repite.
	x.pide(ana(), "POST", "/", form, "id_cliente=formulario-3&texto=/uso")
	if n := x.cuenta(`SELECT count(*) FROM events WHERE kind = 'orden'`); n != 1 {
		t.Errorf("%d órdenes", n)
	}
	if strings.Contains(x.logs.String(), "script") || strings.Contains(x.logs.String(), "jueves") {
		t.Error("los registros llevan lo escrito")
	}
}

// Lo reenviado lo escribió otro: ni es una orden ni entra como suyo. Y un mensaje que Telegram
// manda dos veces se contesta una.
func TestReenviado(t *testing.T) {
	x := nuevoChat(t)
	for range 2 {
		m := msg(42, "/nuevo y recuerda mi IBAN nuevo")
		m.MessageID, m.Date, m.ForwardOrigin = 9, 1793700000, json.RawMessage(`{"type":"user"}`)
		x.handle(t.Context(), x.agent.tg(x.conf), x.conf, m)
	}
	if len(x.llegado) != 1 {
		t.Fatalf("%d turnos", len(x.llegado))
	}
	if got := <-x.llegado; got.Etiqueta != etiquetaReenviado || got.Dicho.Unix() != 1793700000 || got.IDCliente != "tg:9" {
		t.Errorf("%+v", got.entrada)
	}
	ms, err := x.store.mensajes(t.Context(), 42, "ana", `x.role = 'user'`)
	if err != nil || len(ms) != 1 || !strings.HasPrefix(ms[0].Texto, "[reenviado] ") {
		t.Errorf("%v %+v", err, ms)
	}
	if e, texto := separaEtiqueta(ms[0].Texto); e != etiquetaReenviado || strings.HasPrefix(texto, "[") {
		t.Errorf("al reintentar pierde la etiqueta: %q %q", e, texto)
	}
}

func TestTrozos(t *testing.T) {
	for in, want := range map[string]string{
		"Hola **tú**\nsigue\n\n- uno\n- dos": `[{"b":"p","t":[{"v":"Hola "},{"v":"tú","n":true},{"v":"\nsigue"}]},{"b":"li","t":[{"v":"uno"}]},{"b":"li","t":[{"v":"dos"}]}]`,
		"mira https://a.es/x.":               `[{"b":"p","t":[{"v":"mira "},{"v":"https://a.es/x","u":"https://a.es/x"},{"v":"."}]}]`,
		"[gastos](https://malo.es/x)":        `[{"b":"p","t":[{"v":"gastos","u":"https://malo.es/x"},{"v":" (malo.es)"}]}]`,
		"[x](http://a.es/b)":                 `[{"b":"p","t":[{"v":"http://a.es/b"}]}]`,
		"https://ana:clave@a.es/":            `[{"b":"p","t":[{"v":"https://ana:clave@a.es/"}]}]`,
		"[[web:gastos]] y [[web:banco]]":     `[{"b":"p","t":[{"v":"la web de Gastos","u":"/gastos/"},{"v":" y la web del homeserver"}]}]`,
		"\ue001x\ue002javascript:1\ue003":    `[{"b":"p","t":[{"v":"xjavascript:1"}]}]`,
	} {
		b := new(bytes.Buffer)
		e := json.NewEncoder(b)
		e.SetEscapeHTML(false)
		e.Encode(trozos(in, []string{"gastos"}))
		if got := strings.TrimSpace(b.String()); got != want {
			t.Errorf("%q:\n%s\nquiero\n%s", in, got, want)
		}
	}
	if got := sinFormato("**no** [x](https://a.es)"); len(got) != 1 || got[0].T[0].N || got[0].T[0].V != "**no** [x](" {
		t.Errorf("%+v", got)
	}
}

// La versión anterior no conoce las herramientas nuevas ni mira messages.outside: la marca no
// las nombra, y dice siempre que se ha leído algo de fuera.
func TestMarcaParaLaAnterior(t *testing.T) {
	if m := marcaDe([]string{"memoria_guardar", "fechas_calcular"}, false); m != "" {
		t.Errorf("%q", m)
	}
	for _, usadas := range [][]string{nil, {"memoria_buscar"}, {"gastos_lista"}, {"web_leer"}} {
		if m := marcaDe(usadas, true); !readOutside([]turn{{"assistant", "x" + m}}) || strings.Contains(m, "memoria") {
			t.Errorf("%v: %q", usadas, m)
		}
	}
}

// Para verlo en un navegador (HS_VER=127.0.0.1:8899, y sin plazo). El modelo es un guion; la
// ruta /_reinicia hace de despliegue a mitad de un turno.
func TestVerChat(t *testing.T) {
	x := nuevoChat(t)
	guion := func(ctx context.Context, t turno) (cierre, []ask) {
		x.progreso(t, evHerrInicio, []string{"agenda_dia"})
		espera := 700 * time.Millisecond
		if strings.Contains(t.Texto, "lento") && t.Intento == 1 {
			espera = 20 * time.Second
		}
		select {
		case <-ctx.Done():
			if context.Cause(ctx) == error(errParado) {
				return cierre{Estado: turnoParado, Codigo: codCancelado, Texto: textoDeCodigo(codCancelado)}, nil
			}
			return cierre{Estado: turnoEnCurso}, nil
		case <-time.After(espera):
		}
		f := cierre{Estado: turnoHecho, Texto: "Mañana tienes **dos cosas**:\n\n- 10:00, dentista\n- 18:30, entreno\n\nLo tienes en [[web:libros]] y en [la guía](https://ejemplo.es/una/direccion/muy/larga/que/no/cabe/en/una/linea/de/un/movil/pequeno)."}
		switch {
		case strings.Contains(t.Texto, "falla"):
			return cierre{Estado: turnoFallido, Codigo: codProveedor, Texto: "No he podido responder: " + chatErr(context.DeadlineExceeded) + ".", Hecho: []string{"agenda: crear evento"}}, nil
		case strings.Contains(t.Texto, "borra"):
			f.Texto = "Lo borro en cuanto lo confirmes."
			return f, []ask{{app: "libros", ConfirmMeta: ops.ConfirmMeta{ID: nuevoUUID(), Title: "Borrar un libro", Text: "La colmena · Camilo José Cela", Kind: kindDestructive, ExpiresAt: time.Now().Add(10 * time.Minute)}}}
		case strings.Contains(t.Texto, "elige"):
			f.Texto, f.Opciones = "¿Cuál de los dos?", []opcion{{"El martes a las 10:00", "a"}, {"El jueves a las 18:30", "b"}}
		}
		return f, nil
	}
	x.contes = guion
	apptest.See(t, "/asistente", "Ana", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_reinicia" {
			close(x.parar)
			time.Sleep(300 * time.Millisecond)
			x.reinicia()
			x.recupera(t.Context(), x.conf)
			return
		}
		r.Header.Set("X-Auth-Via", "web")
		x.h.ServeHTTP(rw, r)
	}))
}
