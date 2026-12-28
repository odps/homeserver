package asistente

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"homeserver/platform/app"
)

// Peticiones de otras apps del propio servidor (no pasan por la pasarela):
// que noticias o agenda pidan un resumen (del día, del correo) con el modelo del
// asistente, sin tener copia de sus claves. Cuenta para el tope
// del mes y el límite del día; si se ha llegado, se les dice que no y siguen sin él.

const summarySystem = `Redactas resúmenes breves para una persona. Escribes en español de España, en texto plano (sin Markdown), con frases claras y neutrales. Usa solo la información que se te da; no inventes nada ni opines.`

func (a *agent) internalSummary(w http.ResponseWriter, r *http.Request) {
	if !app.Internal(r) {
		http.Error(w, "solo para las apps del servidor", http.StatusForbidden)
		return
	}
	var in struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil || strings.TrimSpace(in.Prompt) == "" {
		http.Error(w, "falta el texto", http.StatusBadRequest)
		return
	}
	text, err := a.summarize(r, in.Prompt)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"texto": text})
}

func (a *agent) summarize(r *http.Request, prompt string) (string, error) {
	ctx := r.Context()
	c := a.cfg()
	if c.BaseURL == "" || c.APIKey == "" {
		return "", errors.New("el asistente no tiene modelo configurado")
	}
	l := a.llm(c)
	if l.model == "" {
		return "", errors.New("el asistente no tiene modelo elegido")
	}
	peor, _ := micros(l.model, llmUsage{PromptTokens: pesa(prompt), CompletionTokens: 2048})
	parte, err := a.aparta(ctx, c, peor)
	var tope errTope
	if errors.As(err, &tope) {
		return "", tope
	}
	if err != nil {
		return "", errors.New("el asistente no puede mirar lo que lleva gastado")
	}
	defer parte.suelta()
	// Lo que se resume (correos, noticias) va con los datos personales como
	// etiquetas, que solo viven en esta petición.
	p := newPseudonyms(a.store, 0, true)
	msgs := []chatMessage{{Role: "system", Content: summarySystem + " Los datos personales vienen como etiquetas («TEL_1», «EMAIL_2»…): si los necesitas, cópialas tal cual."},
		{Role: "user", Content: p.hideText(ctx, prompt)}}
	reply, usage, err := l.chat(ctx, msgs, nil, "auto")
	parte.apunta(ctx, l, msgs, nil, usage, err)
	if err != nil {
		return "", errors.New(modelErr(err)) // la otra app lo registra
	}
	return p.reveal(ctx, plainText(l.text(reply))), nil
}
