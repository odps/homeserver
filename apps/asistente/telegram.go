package asistente

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Cliente mínimo de la Bot API de Telegram. Se reciben los mensajes con long
// polling: no hay que abrir puertos.

type telegram struct {
	base  string // https://api.telegram.org
	token string
	http  *http.Client
}

type tgUser struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
}

type tgMessage struct {
	MessageID int64  `json:"message_id"`
	From      tgUser `json:"from"`
	Chat      struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	// Date es cuándo lo escribió, en segundos.
	Date     int64         `json:"date"`
	Text     string        `json:"text"`
	Location *tgLocation   `json:"location"`
	Photo    []tgPhotoSize `json:"photo"`
	Document *tgFileRef    `json:"document"`
	Voice    *tgFileRef    `json:"voice"`
	Audio    *tgFileRef    `json:"audio"`
	Caption  string        `json:"caption"`
	// ForwardOrigin viene en lo reenviado: lo escribió otro (etiquetaReenviado).
	ForwardOrigin json.RawMessage `json:"forward_origin"`
}

// dicho es cuándo se escribió; sin fecha, now.
func (m *tgMessage) dicho(now time.Time) time.Time {
	if m.Date <= 0 {
		return now
	}
	return time.Unix(m.Date, 0)
}

// idCliente es lo que hace que el mismo mensaje dos veces valga por uno.
func (m *tgMessage) idCliente() string {
	if m.MessageID <= 0 {
		return ""
	}
	return fmt.Sprintf("tg:%d", m.MessageID)
}

type tgLocation struct {
	Latitude   float64 `json:"latitude"`
	Longitude  float64 `json:"longitude"`
	LivePeriod int     `json:"live_period"` // segundos; 0 si no es en tiempo real
}

type tgUpdate struct {
	UpdateID int64       `json:"update_id"`
	Message  *tgMessage  `json:"message"`
	Edited   *tgMessage  `json:"edited_message"` // la ubicación en tiempo real llega así
	Callback *tgCallback `json:"callback_query"` // un botón pulsado
}

var errUnauthorized = errors.New("Telegram rechaza el token del bot")

func (t telegram) call(ctx context.Context, method string, params, out any) error {
	body, _ := json.Marshal(params)
	req, _ := http.NewRequestWithContext(ctx, "POST", t.base+"/bot"+t.token+"/"+method, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.http.Do(req)
	if err != nil {
		// El error de net/http incluye la URL, que lleva el token: no se propaga.
		return fmt.Errorf("Telegram no responde (%s)", strings.ReplaceAll(err.Error(), t.token, "…"))
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&r); err != nil {
		return fmt.Errorf("respuesta de Telegram no válida (%s)", resp.Status)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound {
		return errUnauthorized
	}
	if !r.OK {
		return fmt.Errorf("Telegram: %s", r.Description)
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

func (t telegram) me(ctx context.Context) (tgUser, error) {
	var u tgUser
	err := t.call(ctx, "getMe", map[string]any{}, &u)
	return u, err
}

func (t telegram) updates(ctx context.Context, offset int64, wait time.Duration) ([]tgUpdate, error) {
	var u []tgUpdate
	err := t.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": int(wait.Seconds()), "allowed_updates": []string{"message", "edited_message", "callback_query"}}, &u)
	return u, err
}

// send manda un texto con el formato HTML de Telegram, en trozos si es largo.
// Si Telegram rechaza el formato, lo manda como texto plano.
func (t telegram) send(ctx context.Context, chat int64, text string) error {
	for _, part := range splitMessage(plainText(text), 3500) {
		err := t.call(ctx, "sendMessage", map[string]any{"chat_id": chat, "text": part,
			"link_preview_options": map[string]bool{"is_disabled": true}}, nil)
		if err != nil {
			return err
		}
	}
	return nil
}

func (t telegram) typing(ctx context.Context, chat int64) {
	t.call(ctx, "sendChatAction", map[string]any{"chat_id": chat, "action": "typing"}, nil)
}

// splitMessage parte un texto largo por párrafos o líneas.
func splitMessage(s string, max int) []string {
	var parts []string
	for len(s) > max {
		cut := strings.LastIndex(s[:max], "\n\n")
		if cut < max/2 {
			cut = strings.LastIndex(s[:max], "\n")
		}
		if cut < max/2 {
			cut = max
		}
		parts = append(parts, strings.TrimSpace(s[:cut]))
		s = strings.TrimSpace(s[cut:])
	}
	if s != "" {
		parts = append(parts, s)
	}
	return parts
}

// ---- Contestar un turno ----

// porTelegram contesta por Telegram: «escribiendo…», el texto con sus botones, las preguntas
// y, si toca, la nota de voz.
func (a *agent) porTelegram(tg telegram) destino { return aTelegram{a, tg} }

type aTelegram struct {
	a  *agent
	tg telegram
}

func (d aTelegram) empieza(ctx context.Context, t turno) (para func()) {
	done := make(chan struct{})
	d.a.once("escribiendo", func(context.Context) {
		tick := time.NewTicker(4 * time.Second)
		defer tick.Stop()
		for {
			d.tg.typing(ctx, t.Chat)
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	})
	return sync.OnceFunc(func() { close(done) })
}

func (d aTelegram) contesta(ctx context.Context, t turno, r respuesta) error {
	textos, datos := make([]string, len(r.Opciones)), make([]string, len(r.Opciones))
	for i, o := range r.Opciones {
		textos[i], datos[i] = o.Texto, o.Dato
	}
	if err := d.tg.sendButtons(ctx, t.Chat, r.Texto, textos, datos); err != nil {
		return err
	}
	d.avisa(ctx, t.Chat, r.Avisos)
	for _, q := range r.Preguntas {
		d.a.showAsk(ctx, d.tg, t.Chat, q)
	}
	d.a.speakReply(ctx, d.tg, t.Chat, r.Texto, t.Voz)
	return nil
}

func (d aTelegram) avisa(ctx context.Context, chat int64, avisos []aviso) {
	for _, v := range avisos {
		if err := d.tg.sendAviso(ctx, chat, v); err != nil {
			d.a.log.Warn("enviar un aviso", "err", err)
		}
	}
}

func (d aTelegram) falla(ctx context.Context, t turno, texto string, avisos []aviso) {
	ctx = context.WithoutCancel(ctx)
	if err := d.tg.send(ctx, t.Chat, texto); err != nil {
		d.a.log.Warn("enviar", "err", err)
	}
	d.avisa(ctx, t.Chat, avisos)
}

// sendAviso manda una línea del programa con sus botones, cada uno en su fila.
func (t telegram) sendAviso(ctx context.Context, chat int64, v aviso) error {
	if len(v.Botones) == 0 {
		return t.send(ctx, chat, v.Texto)
	}
	parts := splitMessage(plainText(v.Texto), 3500)
	if len(parts) == 0 {
		return nil
	}
	for _, part := range parts[:len(parts)-1] {
		if err := t.send(ctx, chat, part); err != nil {
			return err
		}
	}
	return t.call(ctx, "sendMessage", map[string]any{"chat_id": chat, "text": parts[len(parts)-1],
		"link_preview_options": map[string]bool{"is_disabled": true},
		"reply_markup":         map[string]any{"inline_keyboard": teclado(v.Botones)}}, nil)
}

func teclado(botones []opcion) [][]map[string]string {
	filas := [][]map[string]string{}
	for _, b := range botones {
		filas = append(filas, []map[string]string{{"text": b.Texto, "callback_data": b.Dato}})
	}
	return filas
}

// botonReintenta vuelve a poner en la cola el turno que lleva detrás.
const botonReintenta = "t:r:"

// avisaInterrumpido cuenta que se quedó algo sin contestar por un reinicio. Si estaba en ello,
// puede que la respuesta sí le llegara y lo que faltase fuera guardarla.
func (a *agent) avisaInterrumpido(ctx context.Context, tg telegram, t turno, enCurso bool, sealed []byte, repite bool, hecho []string, duda string) {
	que := "tu último mensaje"
	if s, err := a.store.box.OpenString(sealTurn, sealed); err == nil {
		if _, texto := separaEtiqueta(s); texto != "" {
			texto = newPseudonyms(a.store, t.Chat, false).reveal(ctx, texto)
			if c := cutClean(texto, 80); c != texto {
				texto = c + "…"
			}
			que = "«" + line(texto) + "»"
		}
	}
	v := aviso{Texto: "Me he reiniciado antes de contestarte a " + que + "."}
	pideOtra := " Vuelve a mandármela."
	if enCurso {
		v.Texto = "Me he reiniciado mientras contestaba a " + que + "."
		pideOtra = " Si no te ha llegado la respuesta, vuelve a mandármela."
	}
	if len(hecho) > 0 {
		v.Texto += " Ya había hecho esto: " + strings.Join(hecho, ", ") + "."
	}
	v.Texto += duda
	if repite {
		v.Botones = []opcion{{"Reintentar", fmt.Sprint(botonReintenta, t.ID)}}
		if enCurso {
			v.Texto += " Si no te ha llegado la respuesta, dale a Reintentar."
		}
	} else {
		v.Texto += pideOtra
	}
	if err := tg.sendAviso(ctx, t.Chat, v); err != nil {
		a.log.Warn("avisar de un turno interrumpido", "err", err)
	}
}
