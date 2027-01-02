package asistente

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/ops"
)

var deLaConversacion = []string{"messages", "summaries", "tool_results", "asks", "pseudonyms", "locations"}

// llenaChat deja algo en cada tabla de la conversación, y lo que no se tiene que borrar.
func (x *chatDePrueba) llenaChat() {
	x.t.Helper()
	x.contes = func(context.Context, turno) (cierre, []ask) {
		return cierre{Estado: turnoHecho, Texto: "¿Lo borro?"}, []ask{{app: "libros", ConfirmMeta: ops.ConfirmMeta{ID: nuevoUUID(), Title: "Borrar un libro", Text: "La colmena", Kind: kindDestructive, ExpiresAt: time.Now().Add(10 * time.Minute)}}}
	}
	x.espera(x.escribe("llena-uno-1", "llama al 612 345 678"))
	for _, q := range []string{
		`INSERT INTO summaries (chat_id, upto_id, sealed, last_at) VALUES (42, 1, 'x', now())`,
		`INSERT INTO tool_results (chat_id, turn_id, tool, writes, state, call_key, sealed) VALUES (42, 1, 'x', false, 'hecha', 1, 'x')`,
		`INSERT INTO locations (chat_id, sealed, until) VALUES (42, 'x', now() + interval '1 hour')`,
		`INSERT INTO usage (day, requests) VALUES ('2026-11-03', 1)`,
	} {
		x.sql(q)
	}
	for _, m := range []recuerdo{{Texto: "Prefiere el tren", Estado: recuerdoGuardado}, {Texto: "Su casero es Luis", Estado: recuerdoPendiente}} {
		m.Categoria = "persona"
		if _, err := x.store.apuntaRecuerdo(x.t.Context(), "ana", m); err != nil {
			x.t.Fatal(err)
		}
	}
	for _, tabla := range deLaConversacion {
		if x.cuenta(`SELECT count(*) FROM `+tabla) == 0 {
			x.t.Fatalf("%s está vacía", tabla)
		}
	}
}

func TestBorrarElChat(t *testing.T) {
	x := nuevoChat(t)
	x.llenaChat()
	_, antes, _ := x.sync(0)
	gasto := x.cuenta(`SELECT count(*) FROM usage`)

	_, body := x.bien("chat.clear", campos{}) // sin keep se borra
	var r struct{ Seq int64 }
	json.Unmarshal([]byte(body), &r)
	if r.Seq != antes+1 {
		t.Errorf("seq %d, y antes %d", r.Seq, antes)
	}
	for _, tabla := range deLaConversacion {
		if n := x.cuenta(`SELECT count(*) FROM ` + tabla); n != 0 {
			t.Errorf("%s: quedan %d", tabla, n)
		}
	}
	if got := textos(t, x.agent, "ana"); got != "Prefiere el tren" {
		t.Errorf("recuerdos: %q", got)
	}
	if n := x.cuenta(`SELECT count(*) FROM memories`); n != 1 {
		t.Errorf("%d recuerdos", n)
	}
	if x.cuenta(`SELECT count(*) FROM usage`) != gasto || x.cuenta(`SELECT count(*) FROM turns`) != 1 {
		t.Error("se ha ido el gasto o el turno")
	}
	// Quien mira, y quien viene de más atrás o de hace días, reciben solo eso.
	for _, desde := range []int64{0, 1, antes} {
		if tipos, hasta, _ := x.sync(desde); fmt.Sprint(tipos) != "[conversacion.borrada]" || hasta != r.Seq {
			t.Errorf("desde %d: %v, hasta %d", desde, tipos, hasta)
		}
	}
	p, _ := x.bien("chat.get", campos{})
	if p.que() != "" || p.Seq != r.Seq {
		t.Errorf("la app: %q, %d", p.que(), p.Seq)
	}
	_, pag := x.pide(ana(), "GET", "/", "", "")
	hilo := pag[strings.Index(pag, `id="hilo"`):]
	if !strings.Contains(hilo, "¿En qué te ayudo?") || strings.Contains(hilo, `class="fallido"`) || strings.Contains(hilo, `class="pensando"`) || strings.Contains(hilo, `class="raya`) {
		t.Error("la página no queda como nueva")
	}
	if h, _ := x.store.history(t.Context(), 42, 10); len(h) != 0 {
		t.Errorf("al modelo le llega %v", h)
	}

	// Otra vez no cambia nada, ni aunque luego se pida empezar sin borrar.
	for _, keep := range []bool{false, true} {
		if _, otra := x.bien("chat.clear", campos{"keep": keep}); otra != body {
			t.Errorf("repetido, keep %v: %s", keep, otra)
		}
	}

	// Un mensaje de antes que el móvil repite: ni se hace ni se enseña.
	for len(x.llegado) > 0 {
		<-x.llegado
	}
	code, out := x.json("/chat/mensajes", map[string]any{"id_cliente": "llena-uno-1", "texto": "llama al 612 345 678"})
	if code != 200 || out["borrado"] != true || len(x.llegado) != 0 || x.cuenta(`SELECT count(*) FROM messages`) != 0 {
		t.Errorf("repetido: %d %v", code, out)
	}
	if code, body := x.api("chat.send", campos{"id": "llena-uno-1", "text": "llama al 612 345 678"}); code != 200 {
		t.Errorf("repetido desde la app: %d %s", code, body)
	} else if !strings.Contains(body, fmt.Sprintf(`"seq":%d`, r.Seq)) { // con él, la app lo da ya por hecho
		t.Errorf("repetido desde la app, sin el último seq: %s", body)
	}

	// Y se sigue hablando, con seq hacia delante y las etiquetas desde el principio.
	x.contes = func(_ context.Context, t turno) (cierre, []ask) {
		return cierre{Estado: turnoHecho, Texto: "vale"}, nil
	}
	x.espera(x.escribe("despues-uno", "llama al 699 111 222"))
	if got := <-x.llegado; !strings.Contains(got.Oculto, "TEL_1") {
		t.Errorf("al modelo: %q", got.Oculto)
	}
	if tipos, hasta, _ := x.sync(r.Seq); len(tipos) == 0 || tipos[0] != "mensaje.nuevo" || hasta <= r.Seq {
		t.Errorf("después: %v %d", tipos, hasta)
	}
	if strings.Contains(x.logs.String(), "612") || strings.Contains(x.logs.String(), "colmena") {
		t.Error("los registros llevan lo que se ha hablado")
	}
}

// keep es /nuevo: la raya, aunque no haya nada detrás, y lo de antes se sigue viendo.
func TestEmpezarSinBorrar(t *testing.T) {
	x := nuevoChat(t)
	x.llenaChat()
	_, uno := x.bien("chat.clear", campos{"keep": true})
	_, dos := x.bien("chat.clear", campos{"keep": true})
	if uno != dos || x.cuenta(`SELECT count(*) FROM events WHERE kind = 'conversacion.nueva'`) != 1 {
		t.Errorf("%s %s", uno, dos)
	}
	p, body := x.bien("chat.get", campos{})
	if !strings.HasSuffix(p.que(), "nueva") && !strings.Contains(body, "Conversación nueva") || !strings.Contains(body, "¿Lo borro?") {
		t.Errorf("%s: %s", p.que(), body)
	}
	_, pag := x.pide(ana(), "GET", "/", "", "")
	if strings.Count(pag, "<span>Conversación nueva</span>") != 1 || !strings.Contains(pag, "¿Lo borro?") {
		t.Error("la página no pone la raya")
	}
	x.contes = func(context.Context, turno) (cierre, []ask) { return cierre{Estado: turnoHecho, Texto: "vale"}, nil }
	x.espera(x.escribe("sin-borrar-1", "hola"))
	if _, pag = x.pide(ana(), "GET", "/", "", ""); strings.Count(pag, "<span>Conversación nueva</span>") != 1 {
		t.Error("la raya sale dos veces, o ninguna")
	}
}

// Solo lo de la cuenta: ni lo de otra, ni lo de cuando el chat era de otra.
func TestBorrarSoloLoSuyo(t *testing.T) {
	x := nuevoChat(t)
	x.espera(x.escribe("suyo-uno-1", "hola"))
	sello := x.store.box.SealString(sealTurn, "de luis")
	x.sql(`UPDATE chats SET owner_since = now() - interval '1 hour'`)
	x.sql(`INSERT INTO messages (chat_id, role, sealed, created_at) VALUES (42, 'user', $1, now() - interval '2 hours'), (43, 'user', $1, now())`, sello)
	x.sql(`INSERT INTO events (chat_id, seq, owner, kind, sealed) VALUES (43, 1, 'luis', 'orden', 'x')`)
	x.sql(`INSERT INTO pseudonyms (chat_id, label, kind, value_key, sealed) VALUES (43, 'TEL_1', 'TEL', 1, 'x')`)
	if _, err := x.store.apuntaRecuerdo(t.Context(), "luis", recuerdo{Texto: "x", Categoria: "persona", Estado: recuerdoPendiente}); err != nil {
		t.Fatal(err)
	}
	x.bien("chat.clear", campos{})
	for q, n := range map[string]int{`messages WHERE chat_id = 42`: 1, `messages WHERE chat_id = 43`: 1, `events WHERE chat_id = 43`: 1, `pseudonyms WHERE chat_id = 43`: 1, `memories WHERE owner = 'luis'`: 1} {
		if got := x.cuenta(`SELECT count(*) FROM ` + q); got != n {
			t.Errorf("%s: %d, quiero %d", q, got, n)
		}
	}
	if _, body := x.bien("chat.get", campos{}); strings.Contains(body, "de luis") {
		t.Error("se ve lo de la otra cuenta")
	}
}

func TestBorrarOcupada(t *testing.T) {
	x := nuevoChat(t)
	sigue := make(chan struct{})
	x.contes = func(context.Context, turno) (cierre, []ask) {
		<-sigue
		return cierre{Estado: turnoHecho, Texto: "ya"}, nil
	}
	n := x.escribe("ocupada-uno", "hola")
	<-x.llegado
	for _, keep := range []bool{false, true} {
		code, body := x.api("chat.clear", campos{"keep": keep})
		x.mal("ocupada", code, body, 409, "ocupada")
	}
	if code, out := x.json("/chat/vaciar", map[string]any{"guardar": false}); code != 409 || codigoDe(out) != "ocupada" {
		t.Errorf("%d %v", code, out)
	}
	close(sigue)
	x.espera(n)
	if x.cuenta(`SELECT count(*) FROM messages`) != 2 {
		t.Error("se ha borrado algo")
	}
	// Uno a medias en la base, que la cola no conoce.
	x.sql(`UPDATE turns SET state = 'en_curso'`)
	code, body := x.api("chat.clear", campos{})
	x.mal("a medias", code, body, 409, "ocupada")
	// Y una confirmación que se está haciendo.
	x.sql(`UPDATE turns SET state = 'hecho'`)
	x.piezas().cola.preguntas.Lock()
	code, body = x.api("chat.clear", campos{})
	x.piezas().cola.preguntas.Unlock()
	x.mal("confirmando", code, body, 409, "ocupada")
	x.bien("chat.clear", campos{})
}

// Un mensaje que llega a la vez queda entero, o borrado entero: con sus etiquetas.
func TestBorrarALaVez(t *testing.T) {
	x := nuevoChat(t)
	for i := range 20 {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			x.recibe(t.Context(), x.conf, entrada{Texto: fmt.Sprintf("llama al 612 345 %03d", i), Via: viaWeb, IDCliente: fmt.Sprintf("a-la-vez-%d", i)}, deWeb{})
		}()
		go func() {
			defer wg.Done()
			x.chatNuevo(t.Context(), x.conf, false)
		}()
		wg.Wait()
		for x.ocupada(42) {
			time.Sleep(time.Millisecond)
		}
		ms, err := x.store.mensajes(t.Context(), 42, "ana", `x.role = 'user'`)
		if err != nil {
			t.Fatal(err)
		}
		if n := x.cuenta(`SELECT count(*) FROM messages`); n != 2*len(ms) {
			t.Fatalf("a medias: %d de %d", len(ms), n)
		}
		for _, m := range ms {
			if s := newPseudonyms(x.store, 42, false).reveal(t.Context(), m.Texto); !strings.Contains(s, "612 345") {
				t.Fatalf("sin su etiqueta: %q", s)
			}
		}
	}
}

// Lo que se contestó a una orden se olvida, pero no que ya se atendió.
func TestBorrarOlvidaLasOrdenes(t *testing.T) {
	x := nuevoChat(t)
	x.geo.Nominatim = fakeGeo(t).URL
	_, antes := x.bien("chat.send", campos{"id": "orden-uno-1", "text": "/uso"})
	sitio := campos{"id": "orden-sitio", "lat": 40.4301234, "lon": -3.7012345}
	x.bien("chat.location", sitio)
	x.bien("chat.clear", campos{})
	if _, otra := x.bien("chat.send", campos{"id": "orden-uno-1", "text": "/uso"}); otra != antes {
		t.Errorf("%s, y antes %s", otra, antes)
	}
	if _, body := x.bien("chat.location", sitio); strings.Contains(body, "Chamberí") {
		t.Errorf("sabe dónde estaba: %s", body)
	}
	if n := x.cuenta(`SELECT (SELECT count(*) FROM locations) + (SELECT count(*) FROM events WHERE kind = 'orden')`); n != 0 {
		t.Error("se han hecho otra vez")
	}
}

// La página pregunta, con y sin JavaScript.
func TestBorrarEnLaPagina(t *testing.T) {
	x := nuevoChat(t)
	const form = "application/x-www-form-urlencoded"
	abierta := `aria-labelledby="vaciar-h" open>`
	_, pag := x.pide(ana(), "GET", "/?vaciar=1", "", "")
	if !strings.Contains(pag, "con-chat chat-vacio") || strings.Contains(pag, abierta) {
		t.Error("vacía, no hay nada que borrar")
	}
	x.espera(x.escribe("pagina-uno-1", "hola"))
	_, pag = x.pide(ana(), "GET", "/", "", "")
	if strings.Contains(pag, "chat-vacio") || strings.Contains(pag, abierta) || !strings.Contains(pag, `/?vaciar=1#vaciar"`) {
		t.Error("el botón")
	}
	if code, _ := x.pide(ana(), "POST", "/", form, "id_cliente=pagina-dos-2&texto=/borrar"); code != 303 || x.cuenta(`SELECT count(*) FROM messages`) != 2 {
		t.Errorf("/borrar tiene que preguntar: %d", code)
	}
	_, pag = x.pide(ana(), "GET", "/?vaciar=1", "", "")
	for _, s := range []string{abierta, "Borrar y empezar", "Empezar sin borrar", "Cancelar", "no se puede deshacer", "siguen en Telegram"} {
		if !strings.Contains(pag, s) {
			t.Errorf("falta %q", s)
		}
	}
	c := x.conf
	c.TelegramToken, c.TelegramUser = "", 0
	x.config.Store(&c)
	if _, pag = x.pide(ana(), "GET", "/?vaciar=1", "", ""); strings.Contains(pag, "siguen en Telegram") {
		t.Error("no tiene Telegram")
	}
	x.config.Store(&x.conf)
	if _, pag = x.pide(ana(), "GET", "/recuerdos", "", ""); strings.Contains(pag, `id="chat-nuevo"`) {
		t.Error("el botón es solo del chat")
	}

	for n, q := range map[string]quien{"otra cuenta": ana().con("X-Auth-User", "eva"), "token": ana().con("X-Auth-Via", "token"), "otra web": ana().con("Sec-Fetch-Site", "cross-site")} {
		if code, _ := x.pide(q, "POST", "/vaciar", form, "que=borrar"); code != 403 {
			t.Errorf("%s: %d", n, code)
		}
		if code, _ := x.pide(q, "POST", "/chat/vaciar", "application/json", `{"guardar":false}`); code != 403 {
			t.Errorf("%s, JSON: %d", n, code)
		}
	}
	// Sin decir cuál de las dos, ninguna.
	if code, _ := x.pide(ana(), "POST", "/vaciar", form, ""); code != 400 {
		t.Error(code)
	}
	if code, _ := x.json("/chat/vaciar", map[string]any{}); code != 400 {
		t.Error(code)
	}
	if code, _ := x.pide(ana(), "POST", "/chat/vaciar", form, "guardar=false"); code < 400 {
		t.Error(code)
	}
	if x.cuenta(`SELECT count(*) FROM messages`) != 2 || x.cuenta(`SELECT count(*) FROM events WHERE kind LIKE 'conversacion%'`) != 0 {
		t.Fatal("se ha borrado sin querer")
	}
	if code, _ := x.pide(ana(), "POST", "/vaciar", form, "que=guardar"); code != 303 || x.cuenta(`SELECT count(*) FROM messages`) != 2 {
		t.Errorf("sin borrar: %d", code)
	}
	if code, _ := x.pide(ana(), "POST", "/vaciar", form, "que=borrar"); code != 303 || x.cuenta(`SELECT count(*) FROM messages`) != 0 {
		t.Errorf("borrar: %d", code)
	}
	x.espera(x.escribe("pagina-tres-3", "hola"))
	if code, out := x.json("/chat/vaciar", map[string]any{"guardar": false}); code != 200 || out["seq"] == nil || x.cuenta(`SELECT count(*) FROM messages`) != 0 {
		t.Errorf("con JavaScript: %d %v", code, out)
	}
	js := delChat(t, "chat.js")
	if strings.Count(js, "'conversacion.borrada'") != 2 {
		t.Error("chat.js tiene que escuchar el evento y atenderlo")
	}
}

// En Telegram /borrar pregunta con botones, que caducan.
func TestBorrarEnTelegram(t *testing.T) {
	x := nuevoChat(t)
	ctx, tg := t.Context(), x.agent.tg(x.conf)
	x.llenaChat()
	x.sql(`UPDATE asks SET tg_message = 77`)
	pulsa := func(de int64, dato string) {
		m := msg(de, "")
		m.MessageID = 5
		x.pressed(ctx, tg, x.conf, &tgCallback{ID: "q", From: tgUser{ID: de}, Data: dato, Message: m})
	}
	dicho := func() string {
		x.tg.mu.Lock()
		defer x.tg.mu.Unlock()
		return fmt.Sprint(x.tg.edits)
	}
	x.handle(ctx, tg, x.conf, msg(42, "/borrar 12"))
	if !strings.Contains(x.tg.last(), "/borrarnota") || strings.Contains(fmt.Sprint(x.tg.markup), botonBorra) {
		t.Errorf("/borrar 12: %s", x.tg.last())
	}
	x.handle(ctx, tg, x.conf, msg(42, "/borrarnota"))
	if strings.Contains(x.tg.last(), "¿Borro la conversación?") {
		t.Error("/borrarnota se confunde con /borrar")
	}
	x.handle(ctx, tg, x.conf, msg(42, "/borrar"))
	b, _ := json.Marshal(x.tg.markup[len(x.tg.markup)-1])
	_, dato, _ := strings.Cut(string(b), botonBorra+borraTodo)
	dato, _, _ = strings.Cut(dato, `"`)
	dato = strings.TrimSuffix(dato, `\`)
	if !strings.Contains(x.tg.last(), "siguen en Telegram") || dato == "" {
		t.Fatalf("%s %s", x.tg.last(), b)
	}
	quedan := func() int { return x.cuenta(`SELECT count(*) FROM messages`) }
	hay := quedan()
	viejo := strconv.FormatInt(time.Now().Add(-time.Hour).UnixMicro(), baseMinima)
	for _, d := range []string{borraNo, borraTodo, borraTodo + "???", borraTodo + viejo} {
		pulsa(42, botonBorra+d)
	}
	pulsa(7, botonBorra+borraTodo+dato) // otra persona
	if quedan() != hay {
		t.Fatal("ha borrado sin que se lo digan")
	}
	pulsa(42, botonBorra+borraTodo+dato)
	if quedan() != 0 || !strings.Contains(dicho(), "Conversación borrada") {
		t.Errorf("quedan %d: %s", quedan(), dicho())
	}
	x.hasta("la pregunta se queda sin botones", func() bool { return strings.Contains(dicho(), "La colmena") })
	// Un botón de antes con una etiqueta que ya no es de nadie no llega al modelo.
	for len(x.llegado) > 0 {
		<-x.llegado
	}
	deAntes := func(cuando string) {
		t.Helper()
		m := msg(42, "")
		m.Date = time.Now().Add(-time.Hour).Unix()
		x.pressed(ctx, tg, x.conf, &tgCallback{ID: "q", From: tgUser{ID: 42}, Data: "b:Llama a «TEL_1»", Message: m})
		if len(x.llegado) != 0 || !strings.Contains(x.tg.last(), "ya no vale") {
			t.Errorf("%s: %d turnos: %s", cuando, len(x.llegado), x.tg.last())
		}
	}
	deAntes("recién borrada")
	// Ni cuando la etiqueta ya es de otro, ni empezando otra vez sin borrar.
	x.contes = func(context.Context, turno) (cierre, []ask) { return cierre{Estado: turnoHecho, Texto: "vale"}, nil }
	x.espera(x.escribe("otra-uno-1", "llama al 699 111 222"))
	<-x.llegado
	deAntes("hablado después")
	x.bien("chat.clear", campos{"keep": true})
	deAntes("y empezada otra")
	apptest.NoPlain(t, x.store.db, "events", "612 345", "La colmena")
}

// El modelo no puede: solo dice dónde se hace.
func TestElModeloNoBorraElChat(t *testing.T) {
	x := nuevoChat(t)
	for name := range toolMap(x.agent) {
		if strings.Contains(name, "borrar_chat") || strings.Contains(name, "conversacion") {
			t.Error(name)
		}
	}
	if n := normas(x.conf); !strings.Contains(n, "«Chat nuevo»") || !strings.Contains(n, "/borrar") {
		t.Error("no sabe decir dónde")
	}
	for app, s := range queHace {
		if strings.Contains(strings.ToLower(s), "leer después") {
			t.Errorf("%s: %s", app, s)
		}
	}
	for app, s := range guiaApp {
		if strings.Contains(s, "Leer después") {
			t.Errorf("%s: %s", app, s)
		}
	}
}

// Lo que esperaba un sí se retira también en su app: el botón de Telegram puede seguir ahí.
func TestBorrarRetiraLasPreguntas(t *testing.T) {
	x := nuevoChat(t)
	pedido := make(chan ops.ConfirmRequest, 5)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in ops.ConfirmRequest
		json.NewDecoder(r.Body).Decode(&in)
		pedido <- in
		json.NewEncoder(w).Encode(ops.ConfirmReply{})
	}))
	t.Cleanup(srv.Close)
	x.apps.ops = map[string]opsApp{"libros": {srv.URL, func(*http.Request) {}}}
	x.conf.Apps = append(x.conf.Apps, "libros")
	x.config.Store(&x.conf)
	x.llenaChat()
	x.bien("chat.clear", campos{})
	select {
	case in := <-pedido:
		if !in.Cancel || in.User != "ana" {
			t.Errorf("%+v", in)
		}
	case <-time.After(5 * time.Second):
		t.Error("la app no se entera")
	}
}

// Una actualización de la ubicación en tiempo real renueva la que hay; no trae de vuelta la borrada.
func TestBorrarLaUbicacionEnDirecto(t *testing.T) {
	x := nuevoChat(t)
	x.geo.Nominatim = fakeGeo(t).URL
	ctx, tg := t.Context(), x.agent.tg(x.conf)
	m := msg(42, "")
	m.Location = &tgLocation{Latitude: 40.5, Longitude: -3.6, LivePeriod: 3600}
	x.gotLocation(ctx, tg, 42, m, false)
	x.gotLocation(ctx, tg, 42, m, true)
	if x.cuenta(`SELECT count(*) FROM locations`) != 1 {
		t.Fatal("no la guarda")
	}
	x.bien("chat.clear", campos{})
	x.gotLocation(ctx, tg, 42, m, true)
	if n := x.cuenta(`SELECT count(*) FROM locations`); n != 0 {
		t.Errorf("vuelve sola: %d", n)
	}
}
