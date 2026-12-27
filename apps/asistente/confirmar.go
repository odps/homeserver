package asistente

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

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
// Aquí no se guarda nada: quien sabe si el código vale, caduca o ya se usó es la app.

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
	ops.ConfirmMeta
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
		what[i] = line(q.Title) + ": " + line(q.Text)
	}
	return "\n(Pendiente de que la persona pulse el botón: " + strings.Join(what, " | ") + ")"
}

// line deja en una línea un texto de una app. No se recorta: es lo que se va a confirmar.
func line(s string) string { return textx.Line(s, 2000) }

// ---- Los botones ----

// showAsk enseña una pregunta. La respuesta que habla del botón ya se ha mandado: si él no
// llega, hay que decirlo.
func (a *agent) showAsk(ctx context.Context, tg telegram, chat int64, q ask) {
	err := tg.sendAsk(ctx, chat, q, time.Now())
	if err != nil {
		select {
		case <-time.After(askRetry):
		case <-ctx.Done():
			return // se está parando, y tampoco llegaría el aviso
		}
		err = tg.sendAsk(ctx, chat, q, time.Now()) // si llegan los dos, valen por uno
	}
	if err == nil {
		return
	}
	a.log.Warn("enviar una confirmación", "err", err)
	// Puede haber llegado aunque Telegram no lo haya dicho. Se retira: si no, al pedirlo otra
	// vez habría dos botones que valen, y un gasto se apuntaría dos veces.
	reply, _, err := a.confirm(ctx, a.cfg(), q.app, q.ID, true)
	if err != nil {
		a.log.Warn("retirar una confirmación", "app", q.app, "err", toolErr(err))
	}
	if reply.Done {
		return // ha llegado, y ya lo ha pulsado
	}
	if err := tg.send(ctx, chat, line(q.Title)+": no he podido enseñarte el botón, así que no se ha hecho. Pídemelo otra vez, o hazlo en la web."); err != nil {
		a.log.Warn("avisar de que falta un botón", "err", err)
	}
	// Sin esto, el modelo seguiría creyendo que hay un botón esperando.
	saved := newPseudonyms(a.store, chat, false).hideText(ctx, "No se ha hecho, porque el botón no ha llegado: "+line(q.Text)+". Si lo vuelve a pedir, hay que llamar otra vez a la herramienta")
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
)

// why es el motivo que se le da a la persona; vacío si se borra, que siempre se pregunta.
func (q ask) why() string {
	switch {
	case q.Kind == kindDestructive:
		return ""
	case q.byButton:
		return whyButton
	}
	return whyOutside
}

const askRetry = time.Second

// sendAsk manda el mensaje con los dos botones. El texto va tal cual, sin pasar por
// plainText: es lo que la persona tiene que poder leer entero antes de decir que sí.
func (t telegram) sendAsk(ctx context.Context, chat int64, q ask, now time.Time) error {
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
	return t.call(ctx, "sendMessage", map[string]any{"chat_id": chat,
		"text":                 line(q.Title) + "\n" + line(q.Text) + "\n" + why + "Caduca en " + left + ".",
		"link_preview_options": map[string]bool{"is_disabled": true},
		"reply_markup":         map[string]any{"inline_keyboard": [][]map[string]string{{button(yes, actConfirm), button("No", actCancel)}}}}, nil)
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

// answerAsk atiende la pulsación de uno de esos botones. Vale si es la persona dueña, en su
// chat privado con el bot: un privado tiene su mismo número, así que un mensaje reenviado o
// un grupo no sirven.
func (a *agent) answerAsk(ctx context.Context, tg telegram, cb *tgCallback, act, app, id string) {
	c := a.cfg() // la de ahora, no la de cuando se empezó a escuchar
	m := cb.Message
	if c.TelegramUser == 0 || cb.From.ID != c.TelegramUser || m == nil || m.Chat.Type != "private" || m.Chat.ID != cb.From.ID {
		a.log.Warn("botón de confirmar pulsado por otra persona o en otro chat")
		tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID}, nil)
		return
	}
	reply, outcome, err := a.confirm(ctx, c, app, id, act == actCancel)
	if err != nil {
		a.log.Warn("confirmar", "app", app, "err", toolErr(err))
		tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID, "text": saidRetry, "show_alert": true}, nil)
		return
	}
	a.log.Info("confirmar", "app", app, "hecho", reply.Done)
	tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID}, nil)
	// Si ya no vale, la app no dice de qué era: se saca del propio mensaje.
	what := line(reply.Text)
	if lines := strings.Split(m.Text, "\n"); what == "" && len(lines) > 1 {
		what = line(lines[1])
	}
	text := outcome
	if what != "" {
		text = what + " — " + outcome
	}
	before, again := a.answeredBefore(id, text)
	if again && !reply.Done {
		text = before // dos toques seguidos en «No»: el segundo ya no encuentra nada
	}
	if err := tg.call(ctx, "editMessageText", map[string]any{"chat_id": m.Chat.ID, "message_id": m.MessageID, "text": text,
		"link_preview_options": map[string]bool{"is_disabled": true},
		"reply_markup":         map[string]any{"inline_keyboard": [][]map[string]string{}}}, nil); err != nil {
		a.log.Warn("quitar los botones", "err", err)
	}
	if again {
		return // ya está en el historial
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
