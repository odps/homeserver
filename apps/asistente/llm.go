package asistente

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Cliente de la API de chat compatible con la de OpenAI (/chat/completions),
// que ofrecen Groq, Gemini, OpenRouter y otros. Así se cambia de proveedor
// desde el panel sin tocar código.

type chatMessage struct {
	Role       string     `json:"role"`
	Content    any        `json:"content"` // texto, o nil junto a tool_calls
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type toolDef struct {
	Type     string `json:"type"`
	Function struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Parameters  any    `json:"parameters"`
	} `json:"function"`
}

type llmUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"` // con las de razonar
	PromptDetails    struct {
		Cached int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionDetails struct {
		Reasoning int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

type llm struct {
	base, key, model string
	http             *http.Client
	rechaza          *rechazos // nil, no se recuerda nada
	json             bool      // contesta con un objeto JSON
}

// peticion es cómo se le pide una respuesta.
type peticion struct {
	eleccion string // «auto» o «none» (contestar ya, sin más herramientas)
	esfuerzo string // cuánto razona: none, low, medium; vacío, no se le dice nada
	salida   int    // tokens de salida como mucho, con los de razonar
}

// rechazos son los esfuerzos que un modelo no admite, para no volver a pedírselos.
type rechazos struct {
	mu sync.Mutex
	no map[string]bool
}

func (r *rechazos) tiene(k string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.no[k]
}

func (r *rechazos) apunta(k string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.no == nil {
		r.no = map[string]bool{}
	}
	r.no[k] = true
}

// precios, en dólares por millón de tokens: entrada, entrada en caché y salida. De un modelo
// que no esté aquí no se sabe lo que cuesta: se cuenta a precioCauto.
var (
	precios = map[string][3]float64{"gpt-5.4-mini": {0.75, 0.075, 4.50}, "gpt-5.4": {2.50, 0.25, 15}}
	// cuatro veces el de gpt-5.4-mini, y sin rebaja por lo repetido
	precioCauto = [3]float64{3, 3, 18}
)

const eurosPorDolar = 0.86

// sinPrecio lo cuenta donde se enseña el gasto; vacío, si se sabe lo que cuesta.
func sinPrecio(model string) string {
	if _, ok := precios[model]; ok || model == "" {
		return ""
	}
	return fmt.Sprintf("No sé lo que cuesta el modelo «%s»: lo cuento caro, a %g $ por millón de tokens de entrada y %g $ de salida.", model, precioCauto[0], precioCauto[2])
}

// micros es lo que ha costado una petición, en millonésimas de euro; ok es false si el
// modelo no está en la tabla.
func micros(model string, u llmUsage) (n int64, ok bool) {
	p, ok := precios[model]
	if !ok {
		p = precioCauto
	}
	cached := min(u.PromptDetails.Cached, u.PromptTokens)
	usd := float64(u.PromptTokens-cached)*p[0] + float64(cached)*p[1] + float64(u.CompletionTokens)*p[2]
	return int64(math.Ceil(usd * eurosPorDolar)), ok
}

// perdida dice si una petición se envió y no se sabe qué pasó con ella: se paró, o se cortó. El
// proveedor puede cobrarla igual.
func perdida(err error) bool {
	var ue *url.Error
	var op *net.OpError
	return errors.As(err, &ue) && !(errors.As(err, &op) && op.Op == "dial")
}

// pesaPeticion estima los tokens de entrada de una petición.
func pesaPeticion(msgs []chatMessage, tools []toolDef) int {
	n := 0
	if len(tools) > 0 {
		n = pesa(toJSON(tools))
	}
	for _, m := range msgs {
		switch c := m.Content.(type) {
		case string:
			n += pesa(c)
		case []map[string]any: // con una foto o un PDF, que no van por letras
			n += 3000 * len(c)
		}
		if len(m.ToolCalls) > 0 {
			n += pesa(toJSON(m.ToolCalls))
		}
	}
	return n
}

type badToolCall struct{ msg string }

func (e badToolCall) Error() string { return "llamada a herramienta no válida: " + e.msg }

// providerError es una respuesta de error del proveedor del modelo.
type providerError struct{ status, msg string }

func (e providerError) Error() string {
	return "el proveedor del modelo respondió " + e.status + ": " + e.msg
}

// errFiltro: el filtro de contenido del proveedor no ha dejado pasar la petición. Se equivoca:
// Azure ha visto «violencia» en un recordatorio de sacar la basura escrito con erratas.
var errFiltro error = said("el filtro de contenido del proveedor del modelo ha bloqueado este mensaje; a veces se equivoca con frases normales. Prueba a escribirlo de otra forma")

var errRateLimited error = said("el proveedor del modelo está limitando las peticiones; prueba en un rato")

func (l llm) text(m chatMessage) string {
	s, _ := m.Content.(string)
	return s
}

// chat pide la siguiente respuesta sin razonar. choice es «auto» o «none».
func (l llm) chat(ctx context.Context, msgs []chatMessage, tools []toolDef, choice string) (chatMessage, llmUsage, error) {
	m, _, u, err := l.pide(ctx, msgs, tools, peticion{eleccion: choice, salida: 2048})
	return m, u, err
}

// pide pide la siguiente respuesta. fin es por qué ha acabado («length», si no le cabía). Lo
// que haya razonado no se lee: de ello solo se sabe cuántos tokens son.
func (l llm) pide(ctx context.Context, msgs []chatMessage, tools []toolDef, q peticion) (m chatMessage, fin string, u llmUsage, err error) {
	req := map[string]any{"model": l.model, "messages": msgs, "max_completion_tokens": q.salida}
	refused := l.base + "|" + l.model + "|" + q.esfuerzo
	if q.esfuerzo == "" || l.rechaza.tiene(refused) {
		req["temperature"] = 0.3
	} else {
		req["reasoning_effort"] = q.esfuerzo // con él no se admite temperature
	}
	if l.json {
		req["response_format"] = map[string]string{"type": "json_object"}
	}
	if len(tools) > 0 {
		req["tools"], req["tool_choice"] = tools, q.eleccion
	}
	var out struct {
		Choices []struct {
			Message      chatMessage `json:"message"`
			FinishReason string      `json:"finish_reason"`
		} `json:"choices"`
		Usage llmUsage `json:"usage"`
	}
	for attempt := 0; ; {
		err := l.post(ctx, "/chat/completions", req, &out)
		// Cada proveedor admite unos parámetros: el que nombre al rechazar la petición se
		// quita, una vez cada uno.
		if err != nil && l.without(req, err) {
			if _, still := req["reasoning_effort"]; !still && q.esfuerzo != "" {
				l.rechaza.apunta(refused)
			}
			continue
		}
		var rl rateLimit
		// Los límites por minuto de las capas gratuitas se pasan esperando un poco
		// (Telegram sigue mostrando «escribiendo…»); los diarios, no.
		if errors.As(err, &rl) && attempt < 2 && rl.wait <= time.Minute {
			attempt++
			select {
			case <-time.After(rl.wait):
				continue
			case <-ctx.Done():
				return m, "", u, ctx.Err()
			}
		}
		if errors.As(err, &rl) {
			return m, "", u, limitado{rl}
		}
		if err != nil {
			return m, "", u, err
		}
		break
	}
	if out.Usage.PromptTokens == 0 { // no lo dice: si contara cero, el tope no llegaría nunca
		out.Usage.PromptTokens = pesaPeticion(msgs, tools)
		if out.Usage.CompletionTokens == 0 && len(out.Choices) > 0 {
			out.Usage.CompletionTokens = pesaPeticion([]chatMessage{out.Choices[0].Message}, nil)
		}
	}
	if len(out.Choices) == 0 {
		return m, "", out.Usage, said("el modelo no ha devuelto respuesta")
	}
	if fin = out.Choices[0].FinishReason; fin == "content_filter" { // ha cortado la respuesta
		return m, fin, out.Usage, errFiltro
	}
	return out.Choices[0].Message, fin, out.Usage, nil
}

// without quita de la petición el parámetro que el proveedor dice que no admite. false, si
// no es eso.
func (l llm) without(req map[string]any, err error) bool {
	var pe providerError
	var bad badToolCall
	if !errors.As(err, &bad) && (!errors.As(err, &pe) || !strings.HasPrefix(pe.status, "400") && !strings.HasPrefix(pe.status, "422")) {
		return false
	}
	msg := err.Error()
	if _, ok := req["reasoning_effort"]; ok && strings.Contains(msg, "reasoning") {
		delete(req, "reasoning_effort")
		req["temperature"] = 0.3
		return true
	}
	// Los modelos de razonamiento de OpenAI (gpt-5…, Azure incluido) solo aceptan
	// max_completion_tokens; si un proveedor solo conoce max_tokens, se repite con ese.
	if n, ok := req["max_completion_tokens"]; ok && strings.Contains(msg, "max_completion_tokens") {
		delete(req, "max_completion_tokens")
		req["max_tokens"] = n
		return true
	}
	if _, ok := req["temperature"]; ok && strings.Contains(msg, "temperature") {
		delete(req, "temperature")
		return true
	}
	if _, ok := req["response_format"]; ok && strings.Contains(msg, "response_format") {
		delete(req, "response_format")
		return true
	}
	return false
}

type rateLimit struct{ wait time.Duration }

func (r rateLimit) Error() string { return "429" }

// limitado es errRateLimited con lo que ha pedido esperar el proveedor.
type limitado struct{ rateLimit }

func (limitado) Error() string { return errRateLimited.Error() }
func (limitado) Unwrap() error { return errRateLimited }

func (l llm) post(ctx context.Context, path string, body, out any) error {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, "POST", l.base+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+l.key)
	return l.do(req, out)
}

func (l llm) do(req *http.Request, out any) error {
	resp, err := l.http.Do(req)
	if err != nil {
		return fmt.Errorf("el proveedor del modelo no responde: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("el proveedor del modelo no responde: %w", &url.Error{Op: "leer", Err: err})
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		wait, _ := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64)
		return rateLimit{time.Duration(math.Ceil(max(wait, 1))) * time.Second}
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
				Code    string `json:"code"`
			} `json:"error"`
		}
		json.Unmarshal(data, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		msg = cutClean(msg, 600)
		if e.Error.Code == "content_filter" {
			return errFiltro
		}
		// El proveedor rechaza una llamada a herramienta mal formada (Groq la
		// valida contra el esquema): el modelo puede corregirla.
		if resp.StatusCode == http.StatusBadRequest && (e.Error.Code == "tool_use_failed" || strings.Contains(strings.ToLower(msg), "tool call")) {
			return badToolCall{msg}
		}
		return providerError{strings.TrimSpace(strconv.Itoa(resp.StatusCode) + " " + http.StatusText(resp.StatusCode)), msg}
	}
	return json.Unmarshal(data, out)
}

// models lista los modelos que ofrece el proveedor.
func (l llm) models(ctx context.Context) ([]string, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", l.base+"/models", nil)
	req.Header.Set("Authorization", "Bearer "+l.key)
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := l.do(req, &out); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		ids = append(ids, strings.TrimPrefix(m.ID, "models/"))
	}
	sort.Strings(ids)
	return ids, nil
}

// Modelos preferidos por proveedor cuando el panel no fija uno: abiertos o
// gratuitos, buenos usando herramientas. Se elige el primero que exista.
var preferredModels = map[string][]string{
	"groq":       {"gpt-oss-120b", "llama-3.3-70b", "llama-4-maverick", "llama-4-scout", "gpt-oss-20b"},
	"gemini":     {"flash"},
	"openrouter": {"gpt-oss-120b:free", "llama-3.3-70b-instruct:free"},
}

// Familias que no sirven para chatear (voz, imagen, moderación, embeddings…).
var notChat = []string{"whisper", "tts", "guard", "embed", "image", "audio", "live", "vision", "moderation", "lite", "native", "preview-tts"}

func pickModel(provider string, available []string) string {
	usable := func(id string) bool {
		for _, bad := range notChat {
			if strings.Contains(strings.ToLower(id), bad) {
				return false
			}
		}
		return true
	}
	for _, want := range preferredModels[provider] {
		// Entre varios que coinciden (p. ej. versiones de Gemini Flash), el de
		// nombre mayor: suele ser la versión más nueva.
		best := ""
		for _, id := range available {
			if usable(id) && strings.Contains(id, want) && id > best {
				best = id
			}
		}
		if best != "" {
			return best
		}
	}
	return ""
}
