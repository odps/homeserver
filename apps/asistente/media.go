package asistente

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Lo que no es texto: botones, fotos y documentos, y notas de voz.
//
//   - Botones: el modelo termina su respuesta con [[botones: Sí | No]] y aquí
//     se pintan bajo el mensaje. Pulsar uno es como escribir esa respuesta. Los que
//     confirman algo son otros, y los pone el programa: confirmar.go.
//   - Fotos e imágenes, y PDF: se mandan al modelo tal cual (decisión del
//     02-11-2026: lee mejor que un OCR, aunque la IA ve lo que haya en ellas).
//     En el historial queda solo «[foto]» y el pie, no la imagen.
//   - Notas de voz: se transcriben en el propio móvil con whisper.cpp; nada
//     sale del servidor. La transcripción sigue el camino de un texto.

type tgPhotoSize struct {
	FileID   string `json:"file_id"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	FileSize int    `json:"file_size"`
}

type tgFileRef struct {
	FileID   string `json:"file_id"`
	FileName string `json:"file_name"`
	MimeType string `json:"mime_type"`
	FileSize int    `json:"file_size"`
	Duration int    `json:"duration"`
}

// etiquetaReenviado va delante de lo que la persona reenvía: no lo ha escrito ella.
const etiquetaReenviado = "[reenviado]"

// etiquetaFicheroReenviado es la misma para una foto o un PDF. La versión anterior no conoce la
// otra, y esta la toma por la de una foto: también para ella es de fuera.
const etiquetaFicheroReenviado = "[foto reenviada]"

type tgCallback struct {
	ID      string     `json:"id"`
	From    tgUser     `json:"from"`
	Message *tgMessage `json:"message"`
	Data    string     `json:"data"`
}

const (
	maxVoiceBytes = 15 << 20 // la Bot API no deja bajar más de 20 MB
	// Una foto o un PDF van enteros al modelo y se pagan por tamaño (un PDF,
	// por página).
	maxAttachment = 5 << 20
)

const (
	tooBigVoice      = said("el audio es demasiado grande")
	tooBigAttachment = said("pasa de 5 MB, que es lo máximo que puedo mirar. Mándame una foto más pequeña o solo las páginas que hagan falta")
	errTelegramFile  = said("Telegram no me lo ha dado; vuelve a mandarlo")
)

// download baja un fichero que se ha mandado al bot, si no pasa de limit bytes
// (tooBig es el error si pasa).
func (t telegram) download(ctx context.Context, fileID string, limit int, tooBig error) ([]byte, error) {
	var f struct {
		FilePath string `json:"file_path"`
		FileSize int    `json:"file_size"`
	}
	if err := t.call(ctx, "getFile", map[string]any{"file_id": fileID}, &f); err != nil {
		return nil, err
	}
	if f.FileSize > limit {
		return nil, tooBig
	}
	if f.FilePath == "" {
		return nil, errTelegramFile
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", t.base+"/file/bot"+t.token+"/"+f.FilePath, nil)
	resp, err := t.http.Do(req)
	if err != nil {
		return nil, errTelegramFile // el error llevaría el token
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errTelegramFile
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, errTelegramFile
	}
	if len(data) > limit { // el tamaño que da Telegram es orientativo
		return nil, tooBig
	}
	return data, nil
}

// ---- Botones ----

var reButtons = lazyRe(`(?s)\n?\s*\[\[\s*botones\s*:\s*([^\]]+)\]\]\s*$`)

// splitButtons separa del texto la línea de botones (como mucho 4, de hasta
// 40 caracteres).
func splitButtons(reply string) (string, []string) {
	m := reButtons().FindStringSubmatchIndex(reply)
	if m == nil {
		return reply, nil
	}
	var opts []string
	for _, o := range strings.Split(reply[m[2]:m[3]], "|") {
		if o = strings.TrimSpace(o); o != "" && len(opts) < 4 {
			if o = strings.TrimSpace(cutClean(o, 40)); o != "" {
				opts = append(opts, o)
			}
		}
	}
	return strings.TrimSpace(reply[:m[0]]), opts
}

// sendButtons manda el texto con botones bajo el último trozo. data es lo que
// vuelve al pulsar cada uno: la opción con sus etiquetas, porque el dato real
// recortado ya no se reconocería para ocultárselo al modelo.
func (t telegram) sendButtons(ctx context.Context, chat int64, text string, opts, data []string) error {
	if len(opts) == 0 {
		return t.send(ctx, chat, text)
	}
	parts := splitMessage(plainText(text), 3500)
	for _, part := range parts[:len(parts)-1] {
		if err := t.send(ctx, chat, part); err != nil {
			return err
		}
	}
	var row []map[string]string
	for i, o := range opts {
		d := data[i]
		if len(d) > 60 {
			d = reLabel().ReplaceAllString(d, "«$1$2»") // sin la pista
		}
		for n := 60; len(d) > 60; n-- { // callback_data: 64 bytes como mucho
			d = cutClean(d, n)
		}
		row = append(row, map[string]string{"text": o, "callback_data": "b:" + d})
	}
	return t.call(ctx, "sendMessage", map[string]any{"chat_id": chat, "text": parts[len(parts)-1],
		"link_preview_options": map[string]bool{"is_disabled": true},
		"reply_markup":         map[string]any{"inline_keyboard": [][]map[string]string{row}}}, nil)
}

// pressed atiende la pulsación de un botón: quita los botones del mensaje y
// sigue la conversación como si se hubiera escrito esa opción.
func (a *agent) pressed(ctx context.Context, tg telegram, c config, cb *tgCallback) {
	if act, app, id, ok := askData(cb.Data); ok {
		a.answerAsk(ctx, tg, cb, act, app, id)
		return
	}
	if strings.HasPrefix(cb.Data, "m:") || strings.HasPrefix(cb.Data, botonReintenta) {
		a.pressedAviso(ctx, tg, cb)
		return
	}
	tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID}, nil)
	if c.TelegramUser == 0 || cb.From.ID != c.TelegramUser || cb.Message == nil || !strings.HasPrefix(cb.Data, "b:") {
		return
	}
	chat := cb.Message.Chat.ID
	tg.call(ctx, "editMessageReplyMarkup", map[string]any{"chat_id": chat, "message_id": cb.Message.MessageID,
		"reply_markup": map[string]any{"inline_keyboard": [][]map[string]string{}}}, nil)
	choice := strings.TrimPrefix(cb.Data, "b:")
	tg.send(ctx, chat, "👉 "+newPseudonyms(a.store, chat, false).revealAnswer(ctx, choice))
	a.atiende(ctx, tg, c, chat, entrada{Texto: choice, Dicho: a.ahora(), Via: viaTelegram, Etiqueta: buttonLabel})
}

// pressedAviso atiende los botones de lo que dice el programa: un recuerdo, o reintentar.
func (a *agent) pressedAviso(ctx context.Context, tg telegram, cb *tgCallback) {
	c := a.cfg() // la de ahora, no la de cuando se empezó a escuchar
	m := cb.Message
	tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": cb.ID}, nil)
	if !esDueno(c, cb) {
		a.log.Warn("botón pulsado por otra persona o en otro chat")
		return
	}
	edita := func(texto string, botones []opcion) {
		if err := tg.call(ctx, "editMessageText", map[string]any{"chat_id": m.Chat.ID, "message_id": m.MessageID, "text": plainText(texto),
			"link_preview_options": map[string]bool{"is_disabled": true},
			"reply_markup":         map[string]any{"inline_keyboard": teclado(botones)}}, nil); err != nil {
			a.log.Warn("cambiar un aviso", "err", err)
		}
	}
	if s, ok := strings.CutPrefix(cb.Data, botonReintenta); ok {
		id, _ := strconv.ParseInt(s, 10, 64)
		r, err := a.reintenta(ctx, c, id, a.porTelegram(tg))
		switch {
		case errors.Is(err, errNoReintenta):
			edita("Eso ya no se puede reintentar. Escríbemelo otra vez.", nil)
		case err != nil:
			a.log.Warn("reintentar", "err", toolErr(err))
			tg.send(ctx, m.Chat.ID, "Ahora no puedo. Vuelve a pulsarlo en un momento.")
		default:
			edita(strings.SplitN(m.Text, "\n", 2)[0]+" Lo intento otra vez.", nil)
			select {
			case <-r.Fin:
			case <-ctx.Done():
			}
		}
		return
	}
	if v, ok := a.accionMemoria(ctx, c, cb.Data); ok {
		edita(v.Texto, v.Botones)
	}
}

// ---- Fotos y documentos ----

// attachment es lo que va al modelo junto al texto: una parte de contenido
// del formato de OpenAI (image_url o file).
func imagePart(mime string, data []byte) map[string]any {
	return map[string]any{"type": "image_url", "image_url": map[string]string{
		"url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), "detail": "auto"}}
}

func pdfPart(data []byte) map[string]any {
	return map[string]any{"type": "file", "file": map[string]string{
		"filename": "documento.pdf", "file_data": "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(data)}}
}

// bestPhoto elige el tamaño más grande que no pase de 1600 px (suficiente
// para leer un documento sin gastar de más).
func bestPhoto(sizes []tgPhotoSize) tgPhotoSize {
	best := sizes[0]
	for _, s := range sizes {
		if max(s.Width, s.Height) <= 1600 && s.Width*s.Height >= best.Width*best.Height {
			best = s
		}
	}
	return best
}

// gotFile atiende una foto o un documento.
func (a *agent) gotFile(ctx context.Context, tg telegram, c config, m *tgMessage) {
	chat := m.Chat.ID
	var id, mime, label string
	if m.Document != nil && m.Document.FileSize > maxAttachment { // sin pedírselo siquiera a Telegram
		tg.send(ctx, chat, "No he podido abrir el fichero: "+tooBigAttachment.Error()+".")
		return
	}
	switch {
	case len(m.Photo) > 0:
		id, mime, label = bestPhoto(m.Photo).FileID, "image/jpeg", "[foto]"
	case m.Document != nil && strings.HasPrefix(m.Document.MimeType, "image/"):
		id, mime, label = m.Document.FileID, m.Document.MimeType, "[imagen: "+fileName(m.Document)+"]"
	case m.Document != nil && m.Document.MimeType == "application/pdf":
		id, mime, label = m.Document.FileID, "application/pdf", "[PDF: "+fileName(m.Document)+"]"
	default:
		tg.send(ctx, chat, "De los documentos solo sé leer imágenes y PDF.")
		return
	}
	data, err := tg.download(ctx, id, maxAttachment, tooBigAttachment)
	if err != nil {
		tg.send(ctx, chat, "No he podido abrir el fichero: "+fileErr(err)+".")
		return
	}
	part := imagePart(mime, data)
	if mime == "application/pdf" {
		part = pdfPart(data)
	}
	text := strings.TrimSpace(m.Caption)
	if text == "" {
		text = "Mira esto y dime qué es y si hay algo que convenga apuntar (una cita, un plazo, un gasto)."
	}
	if len(m.ForwardOrigin) > 0 { // el pie, y el nombre del fichero, son de otra persona
		label, text = etiquetaFicheroReenviado, "("+strings.Trim(label, "[]")+") "+text
	}
	a.atiende(ctx, tg, c, chat, entrada{Texto: text, Dicho: m.dicho(a.ahora()), Via: viaTelegram, IDCliente: m.idCliente(),
		Etiqueta: label, Partes: []map[string]any{part}})
}

// fileName es el nombre de un fichero para el historial, sin corchetes ni saltos de línea:
// cierran la marca y lo de detrás parecería escrito por la persona.
func fileName(f *tgFileRef) string {
	return strings.NewReplacer("[", "(", "]", ")").Replace(strings.Join(strings.Fields(f.FileName), " "))
}

// fileErr es lo que se cuenta de un fichero que no se ha podido bajar.
func fileErr(err error) string {
	var own said
	if errors.As(err, &own) {
		return own.Error()
	}
	return errTelegramFile.Error()
}

// ---- Notas de voz ----

// transcriber pasa audio a texto con whisper.cpp en el propio móvil.
type transcriber struct {
	ffmpeg, whisper, model string
	tmp                    string // aquí, no en /tmp: en Android no siempre existe
	threads                int
}

func newTranscriber(dataDir string, conf func(key, def string) string) transcriber {
	t := transcriber{ffmpeg: conf("FFMPEG_BIN", ""), whisper: conf("WHISPER_BIN", filepath.Join(dataDir, "whisper", "whisper-cli")),
		model: conf("WHISPER_MODEL", filepath.Join(dataDir, "whisper", "modelo.bin")),
		tmp:   filepath.Join(dataDir, "tmp"), threads: 4}
	if t.ffmpeg == "" {
		t.ffmpeg = "ffmpeg"
		// El servicio puede arrancar sin el PATH de Termux.
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			t.ffmpeg = "/data/data/com.termux/files/usr/bin/ffmpeg"
		}
	}
	return t
}

var errNoWhisper error = said("no puedo escuchar notas de voz: falta instalar whisper en el móvil")

func (t transcriber) ready() bool {
	_, e1 := os.Stat(t.model)
	_, e2 := exec.LookPath(t.whisper)
	_, e3 := exec.LookPath(t.ffmpeg)
	return e1 == nil && e2 == nil && e3 == nil
}

// transcribe convierte el audio (OGG/Opus de Telegram u otro) a WAV de 16 kHz
// y lo transcribe en español. Los ficheros temporales se borran al acabar.
func (t transcriber) transcribe(ctx context.Context, audio []byte) (string, error) {
	if !t.ready() {
		return "", errNoWhisper
	}
	text := ""
	err := withTemp(t.tmp, "voz-", func(dir string) (err error) {
		text, err = t.transcribeIn(ctx, dir, audio)
		return err
	})
	return text, err
}

func (t transcriber) transcribeIn(ctx context.Context, dir string, audio []byte) (string, error) {
	in, wav := filepath.Join(dir, "nota.ogg"), filepath.Join(dir, "nota.wav")
	if err := os.WriteFile(in, audio, 0o600); err != nil {
		return "", err
	}
	if err := privateFile(wav); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	// Los errores no llevan lo que escriben los programas: puede ser la nota.
	if err := exec.CommandContext(ctx, t.ffmpeg, "-nostdin", "-y", "-loglevel", "error", "-i", in, "-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le", wav).Run(); err != nil {
		return "", fmt.Errorf("ffmpeg: %w", err)
	}
	var stdout bytes.Buffer
	cmd := exec.CommandContext(ctx, t.whisper, "-m", t.model, "-l", "es", "-t", fmt.Sprint(t.threads), "-nt", "-np", "-f", wav)
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", said("la nota es demasiado larga para transcribirla aquí")
		}
		return "", fmt.Errorf("whisper: %w", err)
	}
	text := strings.Join(strings.Fields(stdout.String()), " ")
	if text == "" || text == "[BLANK_AUDIO]" {
		return "", said("no he entendido nada en la nota")
	}
	return text, nil
}

// gotVoice transcribe una nota de voz (o un audio) y la contesta como texto.
func (a *agent) gotVoice(ctx context.Context, tg telegram, c config, m *tgMessage) {
	chat := m.Chat.ID
	f := m.Voice
	if f == nil {
		f = m.Audio
	}
	if f.Duration > 600 {
		tg.send(ctx, chat, "La nota es muy larga: como mucho 10 minutos.")
		return
	}
	if !a.voice.ready() {
		tg.send(ctx, chat, errNoWhisper.Error()+".")
		return
	}
	tg.typing(ctx, chat)
	data, err := tg.download(ctx, f.FileID, maxVoiceBytes, tooBigVoice)
	if err != nil {
		tg.send(ctx, chat, "No he podido bajar la nota: "+fileErr(err)+".")
		return
	}
	text, err := a.voice.transcribe(ctx, data)
	if err != nil {
		var own said
		if !errors.As(err, &own) {
			a.log.Warn("transcribir", "err", err)
			own = "no he podido transcribir la nota"
		}
		tg.send(ctx, chat, own.Error()+".")
		return
	}
	tg.send(ctx, chat, "🎙 «"+text+"»")
	e := entrada{Texto: text, Dicho: m.dicho(a.ahora()), Via: viaTelegram, IDCliente: m.idCliente(), Voz: true}
	if len(m.ForwardOrigin) > 0 { // la grabó otra persona
		e.Etiqueta = etiquetaReenviado
	}
	a.atiende(ctx, tg, c, chat, e)
}
