package asistente

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"homeserver/platform/app"
)

// El modelo, el buscador y el lector de páginas para otra app (Hilo): así las claves no salen
// de aquí. No es Talia quien pregunta: ni cuenta en sus topes y límites ni los mira. Lo que
// cuesta se le dice a la app que lo pide, que lleva su propio tope, también cuando algo falla.
//
// Lo que se pide y lo que se contesta no van nunca al registro.

const (
	motorCuerpo   = 1 << 20 // de cada petición
	motorALaVez   = 4       // peticiones al modelo
	motorPlazo    = 10 * time.Minute
	motorSalida   = 128_000 // tokens: lo que admite gpt-5.4
	motorPagina   = 20_000  // letras
	motorBusqueda = 400     // letras: Brave no admite más
	// motorRitmo son los tokens por segundo que se midieron con gpt-5.4: lo que se cuenta de una
	// respuesta que se corta, que el proveedor cobra y no dice cuánto.
	motorRitmo = 115
)

type motor struct {
	a      *agent
	turno  chan struct{}
	plazo  time.Duration
	noSabe rechazos // aparte de los de Talia, para no cambiar cómo se le pregunta
}

func newMotor(a *agent) *motor {
	return &motor{a: a, turno: make(chan struct{}, motorALaVez), plazo: motorPlazo}
}

func (m *motor) rutas(mux *http.ServeMux) {
	mux.HandleFunc("POST /interno/ia", m.ia)
	mux.HandleFunc("POST /interno/buscar", m.buscar)
	mux.HandleFunc("POST /interno/pagina", m.pagina)
}

type iaIn struct {
	Model     string `json:"model"`      // vacío, el configurado
	Effort    string `json:"effort"`     // low, medium o high; vacío, no se le dice nada
	MaxOutput int    `json:"max_output"` // tokens, con los de razonar
	System    string `json:"system"`
	User      string `json:"user"`
}

type iaOut struct {
	Text   string `json:"text"`
	Micros int64  `json:"micros"` // millonésimas de euro
	In     int    `json:"in"`
	Cached int    `json:"cached"` // de los de entrada
	Out    int    `json:"out"`
	Model  string `json:"model"`  // el que ha contestado
	Finish string `json:"finish"` // «length», si no le cabía: el JSON está a medias
}

type motorError struct {
	Error  string `json:"error"`
	Micros int64  `json:"micros,omitempty"` // lo que ha costado aun así
}

var reModelo = lazyRe(`^[\w./:@-]{0,100}$`)

func (m *motor) ia(w http.ResponseWriter, r *http.Request) {
	var in iaIn
	if !motorLee(w, r, &in) {
		return
	}
	switch {
	case strings.TrimSpace(in.User) == "":
		motorFalla(w, http.StatusBadRequest, "falta user", 0)
		return
	case !reModelo().MatchString(in.Model):
		motorFalla(w, http.StatusBadRequest, "model no es el nombre de un modelo", 0)
		return
	case in.Effort != "" && in.Effort != "low" && in.Effort != "medium" && in.Effort != "high":
		motorFalla(w, http.StatusBadRequest, "effort es low, medium o high", 0)
		return
	case in.MaxOutput < 1 || in.MaxOutput > motorSalida:
		motorFalla(w, http.StatusBadRequest, "max_output va de 1 a "+strconv.Itoa(motorSalida), 0)
		return
	}
	c := m.a.cfg()
	l := m.a.llm(c)
	configurado := l.model
	if configurado == "" { // recién arrancado, aún no se ha preguntado al proveedor
		configurado = c.Model
	}
	if l.model = in.Model; l.model == "" {
		l.model = configurado
	}
	if c.BaseURL == "" || c.APIKey == "" || l.model == "" {
		motorFalla(w, http.StatusServiceUnavailable, "el asistente no tiene modelo configurado", 0)
		return
	}
	// El plazo de siempre es de 90 s, y estas respuestas tardan minutos: lo pone el contexto.
	l.http, l.rechaza, l.json = &http.Client{Transport: m.a.httpClient.Transport}, &m.noSabe, true

	ctx, cancel := context.WithTimeout(r.Context(), m.plazo)
	defer cancel()
	select {
	case m.turno <- struct{}{}:
		defer func() { <-m.turno }()
	case <-ctx.Done():
		m.iaFalla(w, r, l.model, 0, ctx.Err())
		return
	}
	empieza := time.Now()
	msgs, p := motorMensajes(ctx, m.a.store, in)
	q := peticion{esfuerzo: in.Effort, salida: in.MaxOutput}
	reply, fin, u, err := l.pide(ctx, msgs, nil, q)
	if noHayModelo(err) && configurado != "" && configurado != l.model {
		l.model = configurado
		reply, fin, u, err = l.pide(ctx, msgs, nil, q)
	}
	if u.PromptTokens == 0 && perdida(err) {
		u.PromptTokens = pesaPeticion(msgs, nil)
		u.CompletionTokens = min(in.MaxOutput, int(time.Since(empieza).Seconds()*motorRitmo))
	}
	cuesta, _ := micros(l.model, u)
	if err != nil {
		m.iaFalla(w, r, l.model, cuesta, err)
		return
	}
	m.a.log.Info("modelo para otra app", "modelo", l.model, "otro", in.Model != "" && in.Model != l.model, "entrada", u.PromptTokens,
		"cache", u.PromptDetails.Cached, "salida", u.CompletionTokens, "micros", cuesta, "fin", fin, "segundos", int(time.Since(empieza).Seconds()))
	text := l.text(reply)
	if len(p.byLabel) > 0 {
		text = p.revealJSON(ctx, text)
	}
	motorResponde(w, http.StatusOK, iaOut{Text: text, Micros: cuesta, In: u.PromptTokens, Cached: u.PromptDetails.Cached,
		Out: u.CompletionTokens, Model: l.model, Finish: fin})
}

// motorMensajes es la petición como la ve el modelo: con etiquetas en lugar de lo que parezca
// un dato personal, que solo viven en ella. Lo que pide Hilo son artículos y páginas, y nada que
// haya escrito una persona.
func motorMensajes(ctx context.Context, st store, in iaIn) ([]chatMessage, *pseudonyms) {
	p := newPseudonyms(st, 0, true)
	p.publico = true
	system, user := p.hideText(ctx, in.System), p.hideText(ctx, in.User)
	add := func(s string) { system = strings.TrimSpace(system + "\n\n" + s) }
	if len(p.byLabel) > 0 {
		add("Algunos números y direcciones vienen como etiquetas («TEL_1», «EMAIL_2»…): si los necesitas, cópialas tal cual.")
	}
	// Sin la palabra, OpenAI rechaza la petición de un JSON.
	if !strings.Contains(strings.ToLower(system+user), "json") {
		add("Responde solo con un objeto JSON.")
	}
	var msgs []chatMessage
	if system != "" {
		msgs = append(msgs, chatMessage{Role: "system", Content: system})
	}
	return append(msgs, chatMessage{Role: "user", Content: user}), p
}

// noHayModelo: el proveedor no ofrece el modelo que se le ha pedido. No vale mirar la lista de
// los que tiene: la de Azure es la de los que podría tener.
func noHayModelo(err error) bool {
	var pe providerError
	if !errors.As(err, &pe) {
		return false
	}
	if strings.HasPrefix(pe.status, "404") {
		return true
	}
	msg := strings.ToLower(pe.msg)
	if !strings.HasPrefix(pe.status, "400") || !strings.Contains(msg, "model") {
		return false
	}
	for _, s := range []string{"does not exist", "not found", "not a valid model", "invalid model", "unknown model"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

func (m *motor) iaFalla(w http.ResponseWriter, r *http.Request, model string, cuesta int64, err error) {
	var lim limitado
	code, msg := http.StatusBadGateway, modelErr(err)
	switch {
	case r.Context().Err() != nil: // quien lo pidió ya no está
		m.a.log.Info("modelo para otra app: lo ha dejado quien lo pidió", "modelo", model, "micros", cuesta)
		return
	case errors.Is(err, context.DeadlineExceeded):
		code, msg = http.StatusGatewayTimeout, "el modelo ha tardado demasiado"
	case errors.As(err, &lim):
		code = http.StatusTooManyRequests
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(lim.wait.Seconds()))))
	case errors.Is(err, errFiltro):
		code = http.StatusUnprocessableEntity
	}
	m.a.log.Warn("modelo para otra app", "modelo", model, "micros", cuesta, "err", msg)
	motorFalla(w, code, msg, cuesta)
}

type motorResultado struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Text  string `json:"text"`
}

func (m *motor) buscar(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Q    string `json:"q"`
		Lang string `json:"lang"` // en qué idioma se busca: es (vacío) o en
	}
	if !motorLee(w, r, &in) {
		return
	}
	q := strings.TrimSpace(in.Q)
	if q == "" || utf8.RuneCountInString(q) > motorBusqueda {
		motorFalla(w, http.StatusBadRequest, "q tiene que tener de 1 a "+strconv.Itoa(motorBusqueda)+" letras", 0)
		return
	}
	if in.Lang == "" {
		in.Lang = "es"
	}
	if in.Lang != "es" && in.Lang != "en" {
		motorFalla(w, http.StatusBadRequest, "lang es es o en", 0)
		return
	}
	key := m.a.cfg().BraveKey
	if key == "" { // el único 503 de esta ruta: quien pregunta sigue sin buscador
		motorFalla(w, http.StatusServiceUnavailable, "no hay clave de búsqueda web configurada", 0)
		return
	}
	found, err := m.a.web.brave(r.Context(), q, in.Lang, key)
	if se, ok := errors.AsType[estadoWeb](err); ok && se == http.StatusTooManyRequests {
		// No está caído: van demasiado seguidas, y quien pregunta puede esperar.
		motorFalla(w, http.StatusTooManyRequests, "el buscador pide ir más despacio", 0)
		return
	}
	if err != nil {
		m.a.log.Warn("buscar para otra app", "err", err)
		motorFalla(w, http.StatusBadGateway, "el buscador no responde: "+err.Error(), 0)
		return
	}
	res := make([]motorResultado, len(found))
	for i, f := range found {
		res[i] = motorResultado{f.Title, f.URL, f.Snippet}
	}
	motorResponde(w, http.StatusOK, map[string]any{"results": res})
}

func (m *motor) pagina(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if !motorLee(w, r, &in) {
		return
	}
	if u, err := url.Parse(in.URL); err != nil || !m.a.web.okScheme(u) || u.Host == "" || u.User != nil {
		motorFalla(w, http.StatusBadRequest, "url tiene que ser una página con https://", 0)
		return
	}
	title, text, err := m.a.web.texto(r.Context(), in.URL)
	if err != nil {
		motorFalla(w, http.StatusBadGateway, err.Error(), 0)
		return
	}
	motorResponde(w, http.StatusOK, map[string]string{"title": title, "text": cutClean(text, motorPagina)})
}

// motorLee comprueba quién llama y lee el cuerpo entero: hasta entonces, net/http no se entera de
// que quien llama se ha ido. Si no vale, ya ha contestado.
func motorLee(w http.ResponseWriter, r *http.Request, in any) bool {
	if !app.Internal(r) {
		motorFalla(w, http.StatusForbidden, "solo para las apps del servidor", 0)
		return false
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, motorCuerpo))
	var grande *http.MaxBytesError
	if errors.As(err, &grande) {
		motorFalla(w, http.StatusRequestEntityTooLarge, "la petición es demasiado grande", 0)
		return false
	}
	if err != nil || json.Unmarshal(b, in) != nil {
		motorFalla(w, http.StatusBadRequest, "el cuerpo no es el JSON que se espera", 0)
		return false
	}
	return true
}

func motorFalla(w http.ResponseWriter, code int, msg string, cuesta int64) {
	motorResponde(w, code, motorError{msg, cuesta})
}

func motorResponde(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
