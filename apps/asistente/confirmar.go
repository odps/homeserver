package asistente

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/ops"
	"homeserver/platform/textx"
)

// Confirmaciones. Lo que borra en una app con operaciones (platform/ops) no se hace al
// pedirlo: la app lo deja apuntado con un código y contesta qué se borraría, sacado de lo
// que tiene guardado. Lo mismo con lo que escribe, si en la conversación se ha leído algo
// de fuera. El programa, no el modelo, enseña un botón con ese texto; al pulsarlo, llama a
// la app con el código.
//
// El modelo no puede confirmar: no hay herramienta para ello, el código no le llega (viaja
// en _meta, no en el resultado) y los botones que pinta él llevan siempre «b:» delante.
// Quien sabe si el código vale, caduca o ya se usó es la app. Aquí se guarda qué se ha
// preguntado (asks), para que se vea y se pueda contestar igual en Telegram y en la web.

// opsApp es una app a la que se le puede confirmar algo: su dirección y env.SignTo.
type opsApp struct {
	base string
	sign func(*http.Request)
}

// maxAsks son las confirmaciones que caben en un mensaje.
const maxAsks = 5

// ask es algo que falta por confirmar.
type ask struct {
	app, call string // call: la llamada que lo pidió
	byButton  bool   // no se ha leído nada de fuera: solo se ha contestado con un botón
	deSuyo    bool   // ni una cosa ni otra: es un recuerdo que no lo ha dicho con esas palabras
	ops.ConfirmMeta

	// Del freno (freno.go): lo que se hará al pulsar, cómo se dice cada cosa y en qué vuelta se pidió.
	llamadas []llamada
	trozos   []string
	vuelta   int
}

// asking acompaña a una llamada a una app con operaciones: le dice si se ha leído algo de
// fuera y trae lo que pregunte.
type asking struct {
	outside bool
	got     *ops.ConfirmMeta
}

type askingKey struct{}

func withAsking(ctx context.Context, q *asking) context.Context {
	return context.WithValue(ctx, askingKey{}, q)
}

func askingFrom(ctx context.Context) *asking {
	if q, ok := ctx.Value(askingKey{}).(*asking); ok {
		return q
	}
	return &asking{outside: true} // si no se sabe, que pregunte
}

// reAskID es la forma de un código. En callback_data caben 64 bytes.
var reAskID = lazyRe(`^[A-Za-z0-9_-]{16,40}$`)

// take saca del resultado de una herramienta la pregunta que lleve. false, no lleva: es un
// resultado normal. Sin un código que se pueda usar no hay botón, pero sigue sin estar
// hecho.
func (q *asking) take(meta mcp.Meta) bool {
	v, ok := meta[ops.MetaConfirm]
	if !ok {
		return false
	}
	b, _ := json.Marshal(v)
	var c ops.ConfirmMeta
	if json.Unmarshal(b, &c) == nil && reAskID().MatchString(c.ID) && strings.TrimSpace(c.Text) != "" {
		q.got = &c
	}
	return true
}

// opOf dice qué operación hay detrás de una herramienta; vacía, ninguna. Solo cuenta lo
// que digan las apps a las que se les puede confirmar.
func (m *appTools) opOf(app string, meta mcp.Meta) ops.OpMeta {
	var op ops.OpMeta
	if _, ok := m.ops[app]; ok {
		b, _ := json.Marshal(meta[ops.MetaOp])
		json.Unmarshal(b, &op)
	}
	return op
}

const (
	kindCommand     = "command"
	kindDestructive = "destructive"
)

// asksFirst dice si una herramienta que borra se le puede ofrecer al modelo, porque la app
// pregunta antes. Tienen que decirlo las dos partes: la lista de aquí y la herramienta. Una
// de la versión anterior de la app, o de otra app con ese nombre, sigue sin ofrecerse.
func asksFirst(name string, op ops.OpMeta) bool {
	return reviewed[name]&asks != 0 && op.ID != "" && op.Kind == kindDestructive
}

const (
	refusedMany = "No se ha hecho: ya hay cinco cosas esperando a que la persona pulse su botón y no caben más en un mensaje. " +
		"Dile que confirme esas y que te pida las demás después: van de cinco en cinco."
	refusedAsked = "Eso ya está preguntado en este mensaje: falta que la persona pulse el botón. No lo repitas."
)

// refuseAsk dice por qué no se hace una llamada que acabaría en otra pregunta.
func (s *turnState) refuseAsk(t tool, name, args string) string {
	if t.op.Kind != kindDestructive && !(t.op.Kind == kindCommand && s.tainted) {
		return ""
	}
	for _, q := range s.asked {
		// Dos gastos iguales son dos gastos; borrar dos veces lo mismo, no.
		if t.op.Kind == kindDestructive && q.call == name+args {
			return refusedAsked
		}
	}
	if len(s.asked) >= maxAsks {
		return refusedMany
	}
	return ""
}

// pendingNote es lo que queda en el historial de lo que no está hecho todavía: sin ella, el
// modelo lo daría por hecho en el mensaje siguiente.
func pendingNote(asked []ask) string {
	if len(asked) == 0 {
		return ""
	}
	what := make([]string, len(asked))
	for i, q := range asked {
		what[i] = line(q.Title) + ": " + q.resumen()
	}
	return "\n(Pendiente de que la persona pulse el botón: " + strings.Join(what, " | ") + ")"
}

// line deja en una línea un texto de una app. No se recorta: es lo que se va a confirmar.
func line(s string) string { return textx.Line(s, maxTextoAsk) }

// ---- Los botones ----

// showAsk enseña una pregunta. La respuesta que habla del botón ya se ha mandado: si él no
// llega, hay que decirlo.
func (a *agent) showAsk(ctx context.Context, tg telegram, chat int64, q ask) {
	id, err := tg.sendAsk(ctx, chat, q, time.Now())
	if err != nil {
		select {
		case <-time.After(askRetry):
		case <-ctx.Done():
			return // se está parando, y tampoco llegaría el aviso
		}
		id, err = tg.sendAsk(ctx, chat, q, time.Now()) // si llegan los dos, valen por uno
	}
	if err == nil {
		if id > 0 { // para poder quitar los botones si se contesta en la web
			a.enSuelta(q.app, q.ID, func(s *askSuelta) { s.Mensaje = id })
			if _, err := a.store.db.Exec(ctx, `UPDATE asks SET tg_message = $3 WHERE chat_id = $1 AND code_key = $2`, chat, a.store.askKey(q.app, q.ID), id); err != nil {
				a.log.Error("apuntar una pregunta", "err", toolErr(err))
			}
		}
		return
	}
	a.log.Warn("enviar una confirmación", "err", err)
	// Puede haber llegado aunque Telegram no lo haya dicho. Se retira: si no, al pedirlo otra
	// vez habría dos botones que valen, y un gasto se apuntaría dos veces.
	reply, _, err := a.confirmAny(ctx, a.cfg(), q.app, q.ID, true)
	if err != nil {
		a.log.Warn("retirar una confirmación", "app", q.app, "err", toolErr(err))
	}
	if reply.Done {
		return // ha llegado, y ya lo ha pulsado
	}
	if err := a.retiraAsk(ctx, chat, q); err != nil {
		a.log.Error("retirar una pregunta", "err", toolErr(err))
	}
	if err := tg.send(ctx, chat, line(q.Title)+": no he podido enseñarte el botón, así que no se ha hecho. Pídemelo otra vez, o hazlo en la web."); err != nil {
		a.log.Warn("avisar de que falta un botón", "err", err)
	}
	// Sin esto, el modelo seguiría creyendo que hay un botón esperando.
	saved := newPseudonyms(a.store, chat, false).hideText(ctx, "No se ha hecho, porque el botón no ha llegado: "+q.resumen()+". Si lo vuelve a pedir, hay que llamar otra vez a la herramienta")
	if err := a.store.addTurns(ctx, chat, turn{"user", buttonLabel + " (no ha llegado)"}, turn{"assistant", saved + askMark(q.why() == whyOutside, "")}); err != nil {
		a.log.Error("guardar conversación", "err", err)
	}
}

// askMark es la marca del turno que cuenta cómo ha acabado una pregunta. outside: se
// preguntó por haber leído algo de fuera, así que su texto puede ser de otro, y ya no tiene
// por qué estar en el historial lo que se leyó.
func askMark(outside bool, tool string) string {
	var used []string
	if validToolName().MatchString(tool) {
		used = append(used, tool)
	}
	if outside {
		used = append(used, outsideText)
	}
	return toolsMark(used)
}

const (
	whyOutside = "Lo pregunto porque en esta conversación he leído algo de fuera."
	whyButton  = "Lo pregunto porque has contestado con un botón, y lo que pone en los botones lo escribo yo."
	whyOwn     = "Lo pregunto porque no lo has dicho con esas palabras."
)

// why es el motivo que se le da a la persona; vacío si se borra, que siempre se pregunta.
func (q ask) why() string {
	switch {
	case q.Kind == kindDestructive:
		return ""
	case q.byButton:
		return whyButton
	case q.deSuyo:
		return whyOwn
	}
	return whyOutside
}

const askRetry = time.Second

// sendAsk manda el mensaje con los dos botones. El texto va tal cual, sin pasar por
// plainText: es lo que la persona tiene que poder leer entero antes de decir que sí.
// Devuelve el número del mensaje, si Telegram lo dice.
func (t telegram) sendAsk(ctx context.Context, chat int64, q ask, now time.Time) (int64, error) {
	yes, why := "Confirmar", q.why()
	if q.Kind == kindDestructive {
		yes = "Borrar"
	}
	if why != "" {
		why += "\n"
	}
	left := "1 minuto"
	if n := int(q.ExpiresAt.Sub(now).Round(time.Minute) / time.Minute); n > 1 {
		left = fmt.Sprintf("%d minutos", n)
	}
	button := func(text, act string) map[string]string {
		return map[string]string{"text": text, "callback_data": act + ":" + q.app + ":" + q.ID}
	}
	var sent tgMessage
	err := t.call(ctx, "sendMessage", map[string]any{"chat_id": chat,
		"text":                 line(q.Title) + "\n" + line(q.Text) + "\n" + why + "Caduca en " + left + ".",
		"link_preview_options": map[string]bool{"is_disabled": true},
		"reply_markup":         map[string]any{"inline_keyboard": [][]map[string]string{{button(yes, actConfirm), button("No", actCancel)}}}}, &sent)
	return sent.MessageID, err
}

const (
	actConfirm = "c"
	actCancel  = "n"
)

// askData lee el callback_data de esos botones.
func askData(data string) (act, app, id string, ok bool) {
	p := strings.Split(data, ":")
	if len(p) != 3 || p[0] != actConfirm && p[0] != actCancel || !reAskID().MatchString(p[2]) {
		return "", "", "", false
	}
	return p[0], p[1], p[2], true
}

const (
	saidGone    = "Ya no vale. Pídemelo otra vez."
	saidChanged = "Ha cambiado desde que te lo pregunté. Pídemelo otra vez."
	saidNotDone = "No se ha hecho."
	saidRetry   = "Ahora no contesta. Vuelve a pulsarlo en un momento."
)

// errRetry es que no se sabe si se ha hecho: el botón se queda, y pulsarlo otra vez no lo
// repite.
var errRetry = errors.New("sin respuesta de la app")

// esDueno dice si un botón lo ha pulsado la persona dueña, en su chat privado con el bot.
func esDueno(c config, cb *tgCallback) bool {
	m := cb.Message
	return c.TelegramUser != 0 && cb.From.ID == c.TelegramUser && m != nil && m.Chat.Type == "private" && m.Chat.ID == cb.From.ID
}

// answerAsk atiende la pulsación de uno de esos botones. Vale si es la persona dueña, en su
// chat privado con el bot: un privado tiene su mismo número, así que un mensaje reenviado o
// un grupo no sirven.
func (a *agent) answerAsk(ctx context.Context, tg telegram, cb *tgCallback, act, app, id string) {
	c := a.cfg() // la de ahora, no la de cuando se empezó a escuchar
	m := cb.Message
	if !esDueno(c, cb) {
		a.log.Warn("botón de confirmar pulsado por otra persona o en otro chat")
		tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID}, nil)
		return
	}
	// Si está apuntada, puede que ya se haya contestado en la web.
	p, err := a.pulsaSinApuntar(ctx, c, m, act, app, id)
	if p.apuntada != nil {
		q, err := a.resuelveAsk(ctx, c, *p.apuntada, act == actConfirm, viaTelegram)
		if err != nil {
			tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID, "text": saidRetry, "show_alert": true}, nil)
			return
		}
		tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID}, nil)
		a.quitaBotones(ctx, tg, m.Chat.ID, m.MessageID, q.Fin)
		return
	}
	if err != nil {
		a.log.Warn("confirmar", "app", app, "err", toolErr(err))
		tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID, "text": saidRetry, "show_alert": true}, nil)
		return
	}
	reply, outcome, what := p.reply, p.outcome, p.what
	a.log.Info("confirmar", "app", app, "hecho", reply.Done)
	tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID}, nil)
	text := outcome
	if what != "" {
		text = what + " — " + outcome
	}
	before, again := a.answeredBefore(id, text)
	if again && !reply.Done {
		text = before // dos toques seguidos en «No»: el segundo ya no encuentra nada
	}
	a.quitaBotones(ctx, tg, m.Chat.ID, m.MessageID, text)
	if again || p.suelta {
		return // ya está en el historial, o llegará a él con su turno
	}
	pressed, tool := "Confirmar", ""
	if act == actCancel {
		pressed = "No"
	}
	if reply.Done {
		outcome, tool = "Hecho", reply.Tool
	}
	mark := askMark(slices.Contains(strings.Split(m.Text, "\n"), whyOutside), tool)
	saved := strings.TrimSuffix(outcome, ".") + ": " + cmp.Or(what, "lo que te pregunté")
	saved = newPseudonyms(a.store, m.Chat.ID, false).hideText(ctx, saved) + mark
	if err := a.store.addTurns(ctx, m.Chat.ID, turn{"user", buttonLabel + " " + pressed}, turn{"assistant", saved}); err != nil {
		a.log.Error("guardar conversación", "err", err)
	}
}

// pulsada es lo que ha pasado al pulsar en Telegram el botón de una pregunta.
type pulsada struct {
	apuntada      *filaAsk // está guardada: la contesta resuelveAsk, y lo demás va vacío
	suelta        bool     // su turno aún no se ha podido guardar
	reply         ops.ConfirmReply
	outcome, what string
}

// pulsaSinApuntar busca la pregunta y, si no está guardada, se la contesta a la app: es de la
// versión anterior, o su turno aún no se ha podido guardar. Entre lo uno y lo otro no se guarda
// (guardaOtraVez): si no, se quedaría pendiente en la web.
func (a *agent) pulsaSinApuntar(ctx context.Context, c config, m *tgMessage, act, app, id string) (p pulsada, err error) {
	mu := &a.piezas().cola.preguntas
	mu.Lock()
	defer mu.Unlock()
	list, err := a.store.asks(ctx, m.Chat.ID, c.AppsUser, `x.code_key = $3`, a.store.askKey(app, id))
	if err != nil {
		a.log.Error("buscar una pregunta", "err", toolErr(err))
	} else if len(list) == 1 {
		p.apuntada = &list[0]
		return p, nil
	}
	if esFreno(app, id) && act == actConfirm {
		// Sin guardar no se puede apuntar que ya se ha usado, y dos toques lo harían dos veces.
		espera := err != nil
		a.enSuelta(app, id, func(s *askSuelta) { espera = espera || s.Estado == "" })
		if espera {
			return p, errRetry
		}
	}
	if p.reply, p.outcome, err = a.confirmAny(ctx, c, app, id, act == actCancel); err != nil {
		return p, err
	}
	// Si ya no vale, la app no dice de qué era: se saca del propio mensaje.
	p.what = line(p.reply.Text)
	if lines := strings.Split(m.Text, "\n"); p.what == "" && len(lines) > 1 {
		p.what = line(lines[1])
	}
	p.suelta = a.enSuelta(app, id, func(s *askSuelta) {
		if s.Estado == "" { // un segundo toque ya no encuentra nada
			s.Estado, s.Que, s.Fin, s.Si = estadoAsk(p.reply.Done, p.outcome), p.what, p.outcome, act == actConfirm
			if p.reply.Done {
				s.Tool = p.reply.Tool
			}
		}
		if m.MessageID > 0 {
			s.Mensaje = m.MessageID
		}
	})
	return p, nil
}

// quitaBotones deja en el mensaje de una pregunta cómo ha acabado.
func (a *agent) quitaBotones(ctx context.Context, tg telegram, chat, message int64, text string) {
	if err := tg.call(ctx, "editMessageText", map[string]any{"chat_id": chat, "message_id": message, "text": text,
		"link_preview_options": map[string]bool{"is_disabled": true},
		"reply_markup":         map[string]any{"inline_keyboard": [][]map[string]string{}}}, nil); err != nil {
		a.log.Warn("quitar los botones", "err", err)
	}
}

// answeredBefore dice si ya se contestó a ese código, y con qué; si no, apunta text. En
// memoria: lo peor que pasa al reiniciar es que salga dos veces en el historial.
func (a *agent) answeredBefore(id, text string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if before, ok := a.answered[id]; ok {
		return before, true
	}
	if a.answered == nil || len(a.answered) > 100 {
		a.answered = map[string]string{}
	}
	a.answered[id] = text
	return "", false
}

// confirmAny es confirm, también para lo que pregunta el propio asistente.
func (a *agent) confirmAny(ctx context.Context, c config, app, id string, cancel bool) (ops.ConfirmReply, string, error) {
	if esFreno(app, id) {
		if cancel {
			return a.retiraFrenada(ctx, c, id)
		}
		return ops.ConfirmReply{}, saidGone, nil // la que se puede hacer pasa por resuelveAsk
	}
	if app == appPropia {
		return a.confirmaRecuerdo(ctx, c, id, cancel)
	}
	return a.confirm(ctx, c, app, id, cancel)
}

// ---- Las preguntas, apuntadas ----

const sealAsk = "asistente/asks"

// Los estados de asks.
const (
	askPendiente = "pendiente"
	askHecha     = "hecha"
	askNo        = "no"
	askCaducada  = "caducada"
)

// askGuardada es lo que va cifrado. El texto es el que ve la persona, con sus datos reales:
// lo tiene que poder leer entero, y al modelo no llega (a él le va pendingNote).
type askGuardada struct {
	App    string `json:"app"`
	Codigo string `json:"codigo"`
	Titulo string `json:"titulo"`
	Texto  string `json:"texto"`
	Porque string `json:"porque,omitempty"`
	Borra  bool   `json:"borra,omitempty"`
	Fin    string `json:"fin,omitempty"` // cómo ha acabado, para enseñarlo

	Llamadas []llamada `json:"llamadas,omitempty"` // lo que se hará al pulsar, mientras no se pulse (freno.go)
}

// filaAsk es una pregunta apuntada. ID es lo que conoce la página; Codigo no sale de aquí.
type filaAsk struct {
	ID        string
	Chat      int64
	Dueno     string
	Turno     int64
	Estado    string
	TgMessage int64
	Caduca    time.Time
	askGuardada
}

func (s store) askKey(app, code string) int64 { return s.box.Token("pregunta", app+"\x00"+code) }

func (q ask) guardada() askGuardada {
	return askGuardada{App: q.app, Codigo: q.ID, Titulo: line(q.Title), Texto: line(q.Text), Porque: q.why(), Borra: q.Kind == kindDestructive, Llamadas: q.llamadas}
}

// askSuelta es lo que se sabe de una pregunta que ya se ve en Telegram y que aún no se ha
// podido guardar, porque la base no contestaba. Se guarda con su turno.
type askSuelta struct {
	Mensaje  int64  // su número en Telegram
	Estado   string // vacío, sin contestar
	Que, Fin string // de qué era y cómo ha acabado
	Tool     string
	Si       bool // ha pulsado que sí
	Contada  bool // el historial ya lo dice
	historia string
}

func estadoAsk(done bool, outcome string) string {
	switch {
	case done:
		return askHecha
	case outcome == saidGone || outcome == saidChanged:
		return askCaducada
	}
	return askNo
}

// contado es cómo queda en el historial.
func contado(outcome, what string, done bool) string {
	if done {
		outcome = "Hecho"
	}
	return strings.TrimSuffix(outcome, ".") + ": " + what
}

func pulsado(si bool) string {
	if si {
		return buttonLabel + " Confirmar"
	}
	return buttonLabel + " No"
}

// sueltaAsks da por enseñadas sin guardar las de un turno; olvidaSueltas, por resueltas.
func (a *agent) sueltaAsks(qs []ask) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sueltas == nil {
		a.sueltas = map[int64]*askSuelta{}
	}
	for _, q := range qs {
		a.sueltas[a.store.askKey(q.app, q.ID)] = &askSuelta{}
	}
}

func (a *agent) olvidaSueltas(ctx context.Context, chat int64, qs []ask, guardadas bool) {
	for _, q := range qs {
		key := a.store.askKey(q.app, q.ID)
		a.mu.Lock()
		s := a.sueltas[key]
		delete(a.sueltas, key)
		a.mu.Unlock()
		if guardadas || s == nil || s.Estado == "" || s.Contada {
			continue
		}
		// El turno se da por fallido, pero lo que se pulsó, pulsado está.
		text := newPseudonyms(a.store, chat, false).hideText(ctx, contado(s.Fin, acorta(cmp.Or(s.Que, line(q.Text))), s.Estado == askHecha)) + marcaAsk(q.why() == whyOutside, s.Tool)
		if err := a.store.addTurns(ctx, chat, turn{"user", pulsado(s.Si)}, turn{"assistant", text}); err != nil {
			a.log.Error("guardar conversación", "err", toolErr(err))
		}
	}
}

// enSuelta cambia lo que se sabe de una pregunta sin guardar; false, si no lo es.
func (a *agent) enSuelta(app, id string, f func(*askSuelta)) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sueltas[a.store.askKey(app, id)]
	if s != nil {
		f(s)
	}
	return s != nil
}

// lasSueltas da lo que se sabe de las que se enseñaron sin guardar, y cuáles de todas siguen sin
// contestar.
func (a *agent) lasSueltas(ctx context.Context, p *pseudonyms, qs []ask) (sueltas map[int64]askSuelta, faltan []ask) {
	sueltas = map[int64]askSuelta{}
	for _, q := range qs {
		var s askSuelta
		if a.enSuelta(q.app, q.ID, func(x *askSuelta) { s = *x }) {
			s.historia = p.hideText(ctx, contado(s.Fin, acorta(cmp.Or(s.Que, line(q.Text))), s.Estado == askHecha)) + marcaAsk(q.why() == whyOutside, s.Tool)
			sueltas[a.store.askKey(q.app, q.ID)] = s
		}
		if s.Estado == "" {
			faltan = append(faltan, q)
		}
	}
	return sueltas, faltan
}

// ponSuelta apunta en una pregunta recién guardada lo que ya había pasado con ella.
func (a *agent) ponSuelta(ctx context.Context, tx pgx.Tx, t turno, q ask, s askSuelta) error {
	key := a.store.askKey(q.app, q.ID)
	if s.Mensaje > 0 {
		if _, err := tx.Exec(ctx, `UPDATE asks SET tg_message = $3 WHERE chat_id = $1 AND code_key = $2`, t.Chat, key, s.Mensaje); err != nil {
			return err
		}
	}
	if s.Estado == "" {
		return nil
	}
	g := q.guardada()
	g.Llamadas, g.Fin = nil, cmp.Or(s.Que, g.Texto)+" — "+s.Fin
	if g.deRecuerdo() { // como en resuelveAsk: de un recuerdo no queda copia
		g.Texto, g.Fin = "", s.Fin
	}
	sealed, err := a.store.box.SealJSON(sealAsk, g)
	if err != nil {
		return err
	}
	var id string
	if err := tx.QueryRow(ctx, `UPDATE asks SET state = $3, sealed = $4, resolved_at = now() WHERE chat_id = $1 AND code_key = $2 RETURNING id::text`,
		t.Chat, key, s.Estado, sealed).Scan(&id); err != nil {
		return err
	}
	if !s.Contada {
		now := a.ahora()
		if _, err := a.store.ponMensaje(ctx, tx, t.Chat, 0, "user", pulsado(s.Si), now, false); err != nil {
			return err
		}
		if _, err := a.store.ponMensaje(ctx, tx, t.Chat, 0, "assistant", s.historia, now, q.why() == whyOutside); err != nil {
			return err
		}
	}
	_, err = a.store.publica(ctx, tx, t.Chat, t.Dueno, t.ID, evResuelta, evAsk{id})
	return err
}

// ponAsk apunta una pregunta y su evento.
func (s store) ponAsk(ctx context.Context, tx pgx.Tx, t turno, q ask) error {
	sealed, err := s.box.SealJSON(sealAsk, q.guardada())
	if err != nil {
		return err
	}
	id := nuevoUUID()
	tag, err := tx.Exec(ctx, `INSERT INTO asks (id, chat_id, owner, turn_id, code_key, sealed, expires_at) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (chat_id, code_key) DO NOTHING`, id, t.Chat, t.Dueno, t.ID, s.askKey(q.app, q.ID), sealed, q.ExpiresAt)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	_, err = s.publica(ctx, tx, t.Chat, t.Dueno, t.ID, evPedida, evAsk{id})
	return err
}

// asks lee las de la cuenta que cumplan where.
func (s store) asks(ctx context.Context, chat int64, dueno, where string, args ...any) ([]filaAsk, error) {
	rows, err := s.db.Query(ctx, `SELECT x.id::text, coalesce(x.turn_id, 0), x.state, coalesce(x.tg_message, 0), x.expires_at, x.sealed
		FROM asks x, chats c WHERE `+deEstaCuenta+` AND x.owner = $2 AND `+where+` ORDER BY x.created_at, x.id`, append([]any{chat, dueno}, args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (q filaAsk, err error) {
		var sealed []byte
		q.Chat, q.Dueno = chat, dueno
		if err := r.Scan(&q.ID, &q.Turno, &q.Estado, &q.TgMessage, &q.Caduca, &sealed); err != nil {
			return q, err
		}
		return q, s.box.OpenJSON(sealAsk, sealed, &q.askGuardada)
	})
}

// resuelveAsk es el único camino para contestar una pregunta apuntada, se pulse donde se
// pulse: se lo dice a la app, apunta cómo ha acabado y lo enseña en los dos sitios. Si ya se
// había contestado, devuelve lo que pasó. Con errRetry no se sabe si se ha hecho, y se puede
// volver a pulsar: los códigos son de un uso.
func (a *agent) resuelveAsk(ctx context.Context, c config, q filaAsk, si bool, por via) (filaAsk, error) {
	mu := &a.piezas().cola.preguntas
	mu.Lock()
	defer mu.Unlock()
	list, err := a.store.asks(ctx, q.Chat, q.Dueno, `x.id = $3`, q.ID) // como esté ahora
	if err != nil {
		return q, err
	}
	if len(list) == 0 {
		return q, errRetry
	}
	if q = list[0]; q.Estado != askPendiente {
		return q, nil
	}
	var reply ops.ConfirmReply
	var outcome string
	if esFreno(q.App, q.Codigo) {
		reply, outcome, err = a.haceFrenadas(ctx, c, q, si)
	} else {
		reply, outcome, err = a.confirmAny(ctx, c, q.App, q.Codigo, !si)
	}
	if err != nil {
		a.log.Warn("confirmar", "app", q.App, "err", toolErr(err))
		return q, errRetry
	}
	a.log.Info("confirmar", "app", q.App, "hecho", reply.Done)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	what := cmp.Or(line(reply.Text), q.Texto)
	q.Estado = estadoAsk(reply.Done, outcome)
	fuera, tool := q.Porque == whyOutside, ""
	if reply.Done {
		tool = reply.Tool
	}
	corto := what
	if esFreno(q.App, q.Codigo) {
		corto = acorta(q.Titulo + ". " + what)
	}
	guardado := newPseudonyms(a.store, q.Chat, false).hideText(ctx, contado(outcome, corto, reply.Done)) + marcaAsk(fuera, tool)
	q.Fin = what + " — " + outcome
	alGuardar := q.askGuardada
	alGuardar.Llamadas = nil
	if q.deRecuerdo() { // lo que se recuerda está en memories: aquí, y olvidado, ya no
		alGuardar.Texto, alGuardar.Fin = "", outcome
	}
	sealed, err := a.store.box.SealJSON(sealAsk, alGuardar)
	if err != nil {
		return q, err
	}
	err = pgx.BeginFunc(ctx, a.store.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE asks SET state = $2, sealed = $3, resolved_at = now() WHERE id = $1`, q.ID, q.Estado, sealed); err != nil {
			return err
		}
		now := a.ahora()
		if _, err := a.store.ponMensaje(ctx, tx, q.Chat, 0, "user", pulsado(si), now, false); err != nil {
			return err
		}
		if _, err := a.store.ponMensaje(ctx, tx, q.Chat, 0, "assistant", guardado, now, fuera); err != nil {
			return err
		}
		_, err := a.store.publica(ctx, tx, q.Chat, q.Dueno, q.Turno, evResuelta, evAsk{q.ID})
		return err
	})
	if err != nil {
		// En la app ya está. Si se vuelve a pulsar, contestará lo mismo sin repetirlo.
		a.log.Error("apuntar una confirmación", "err", toolErr(err))
		return q, errRetry
	}
	a.avisaPaginas(q.Chat)
	if por != viaTelegram && q.TgMessage != 0 && c.TelegramToken != "" {
		a.once("quitar botones", func(ctx context.Context) { a.quitaBotones(ctx, a.tg(c), q.Chat, q.TgMessage, q.Fin) })
	}
	return q, nil
}

// marcaAsk es askMark sin lo que la versión anterior no conoce (soloAqui).
func marcaAsk(fuera bool, tool string) string {
	if soloAqui[tool] {
		tool = ""
	}
	return askMark(fuera, tool)
}

// retiraAsk da por caducada una pregunta que no se ha podido enseñar.
func (a *agent) retiraAsk(ctx context.Context, chat int64, q ask) error {
	if a.enSuelta(q.app, q.ID, func(s *askSuelta) {
		if s.Estado == "" {
			s.Estado, s.Fin, s.Contada = askCaducada, saidNotDone, true
		}
	}) {
		return nil
	}
	list, err := a.store.asks(ctx, chat, a.cfg().AppsUser, `x.code_key = $3 AND x.state = 'pendiente'`, a.store.askKey(q.app, q.ID))
	if err != nil || len(list) == 0 {
		return err
	}
	f := list[0]
	f.Llamadas, f.Fin = nil, f.Texto+" — "+saidNotDone
	if f.deRecuerdo() { // como en resuelveAsk: de un recuerdo no queda copia
		f.Texto, f.Fin = "", saidNotDone
	}
	sealed, err := a.store.box.SealJSON(sealAsk, f.askGuardada)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, a.store.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE asks SET state = 'caducada', sealed = $2, resolved_at = now() WHERE id = $1 AND state = 'pendiente'`, f.ID, sealed); err != nil {
			return err
		}
		_, err := a.store.publica(ctx, tx, chat, f.Dueno, f.Turno, evResuelta, evAsk{f.ID})
		return err
	})
	a.avisaPaginas(chat)
	return err
}

// nuevoUUID es un identificador al azar (UUID v4).
func nuevoUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// confirm lleva la respuesta de la persona a la app. Con error no se sabe si se ha hecho.
func (a *agent) confirm(ctx context.Context, c config, app, id string, cancel bool) (reply ops.ConfirmReply, outcome string, err error) {
	target, ok := a.apps.ops[app]
	if !ok || c.AppsUser == "" || !slices.Contains(c.Apps, app) {
		return reply, saidNotDone, nil
	}
	ctx, done := context.WithTimeout(ctx, 30*time.Second)
	defer done()
	if !cancel {
		// La llamada de abajo no pasa por la pasarela, que es quien sabe si la cuenta sigue
		// teniendo la app: se le pregunta antes.
		opens, err := a.apps.opens(ctx, app, c.AppsToken)
		if err != nil {
			return reply, "", err
		}
		if !opens {
			return reply, saidNotDone, nil
		}
	}
	body, _ := json.Marshal(ops.ConfirmRequest{User: c.AppsUser, ID: id, Cancel: cancel})
	req, err := http.NewRequestWithContext(ctx, "POST", target.base+ops.ConfirmPath, bytes.NewReader(body))
	if err != nil {
		return reply, "", errRetry
	}
	req.Header.Set("Content-Type", "application/json")
	target.sign(req)
	resp, err := localHTTP.Do(req)
	if err != nil {
		return reply, "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return reply, "", errRetry
	}
	switch {
	case resp.StatusCode == http.StatusOK:
		if json.Unmarshal(b, &reply) != nil {
			return ops.ConfirmReply{}, "", errRetry
		}
		if reply.Done {
			return reply, "Hecho.", nil // también si ahora ha dicho que no: ya estaba
		}
		return reply, saidNotDone, nil
	case resp.StatusCode == http.StatusNotFound:
		return reply, saidGone, nil
	case resp.StatusCode == http.StatusConflict:
		return reply, saidChanged, nil
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return reply, "", errRetry
	}
	a.log.Warn("la app no deja confirmar", "app", app, "estado", resp.StatusCode)
	var e struct {
		Error struct{ Code, Message string }
	}
	json.Unmarshal(b, &e)
	if e.Error.Code == "invalid_input" && e.Error.Message != "" { // está escrito para la persona
		return reply, saidNotDone + " " + textx.Line(e.Error.Message, 300), nil
	}
	return reply, saidNotDone, nil
}

// localHTTP es para hablar con el propio servidor. No sigue redirecciones: la firma y el
// token son para una dirección.
var localHTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// opens dice si el token de las apps sigue abriendo esa, pidiéndole sus herramientas por la
// pasarela. No, si la cuenta está desactivada, ha perdido la app o se ha retirado el token.
func (m *appTools) opens(ctx context.Context, app, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	req, err := http.NewRequestWithContext(ctx, "POST", m.gateway+"/"+app+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		return false, errRetry
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := localHTTP.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return false, nil
	}
	return false, errRetry
}
