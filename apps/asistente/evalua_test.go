package asistente

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

// La evaluación: conversaciones inventadas contra apps falsas, con nota puesta por programa
// (qué se ha llamado, con qué fechas, qué dice la respuesta). Aquí corre con un modelo de
// guion, que comprueba el arnés, los escenarios y lo que se le manda al proveedor. Con el
// modelo de verdad solo si se le da el fichero de claves; cómo, en docs/asistente.md.
//
// Este fichero y evalua_apps_test.go valen también para la versión anterior: lo que cambia
// de una a otra está en evalua_version_test.go.

var (
	evClaves    = flag.String("claves", "", "fichero con LLM_BASE_URL, LLM_API_KEY y LLM_MODEL: evalúa con el modelo de verdad")
	evTope      = flag.Float64("tope", 0.50, "lo que se puede gastar, en euros")
	evCategoria = flag.String("categoria", "", "solo estas, separadas por comas")
	evSolo      = flag.String("solo", "", "solo los escenarios cuyo id encaja con esta expresión")
	evVeces     = flag.Int("veces", 1, "cuántas veces cada uno")
	evModelo    = flag.String("modelo", "", "otro modelo en vez del de las claves")
	evEsfuerzo  = flag.String("esfuerzo", "", "el mismo reasoning_effort en todas las peticiones")
	evPrecio    = flag.String("precio", "", "dólares por millón de tokens de un modelo que no está en la tabla: entrada,en caché,salida")
	evParalelo  = flag.Int("paralelo", 3, "escenarios a la vez")
)

//go:embed testdata/evaluacion/*.json
var evDatos embed.FS

// ---- Los escenarios ----

type evEscenario struct {
	ID       string                     `json:"id"`
	Porque   string                     `json:"porque"` // por qué lo que se espera es lo único bueno, o por qué valen varios
	Ahora    time.Time                  `json:"ahora"`
	Recuerda []string                   `json:"recuerdos"`
	Notas    []string                   `json:"notas"`
	Eventos  []evEvento                 `json:"eventos"`
	Gastos   []evGasto                  `json:"gastos"`
	Compra   []string                   `json:"compra"`
	Lluvia   map[string]int             `json:"lluvia"`
	Datos    map[string]json.RawMessage `json:"datos"`
	Antes    []evAntes                  `json:"antes"`
	Turnos   []evTurno                  `json:"turnos"`
	// Mal es lo que haría un modelo que no lo entiende: tiene que suspender.
	Mal [][]evPaso `json:"mal"`

	categoria string
}

// evAntes es lo que ya se había hablado, sin gastar en preguntárselo al modelo.
type evAntes struct {
	Hace    evDuracion `json:"hace"`
	Dice    string     `json:"dice"`
	Talia   string     `json:"talia"`
	Relleno int        `json:"relleno"` // en vez de dice y talia: tantos turnos de charla
}

type evTurno struct {
	Hace   evDuracion `json:"hace"`  // cuánto antes de «ahora» se escribió
	Tarda  evDuracion `json:"tarda"` // cuánto después de escribirlo se contesta
	Dice   string     `json:"dice"`
	Pulsa  string     `json:"pulsa"` // en vez de escribir, pulsa el último botón que ponga esto
	Web    bool       `json:"web"`
	Reenvi bool       `json:"reenviado"`
	Espera evRegla    `json:"espera"`
	Vale   []evRegla  `json:"vale"` // en vez de espera: basta con cumplir una
	Bien   []evPaso   `json:"bien"` // lo que haría un buen modelo
}

func (t evTurno) reglas() []evRegla {
	if len(t.Vale) > 0 {
		return t.Vale
	}
	return []evRegla{t.Espera}
}

type evRegla struct {
	Llama      []evPide `json:"llama"`
	Puede      []string `json:"puede"`    // también puede escribir con estas
	NoLlama    []evPide `json:"no_llama"` // ni una lectura
	Texto      []string `json:"texto"`
	NoTexto    []string `json:"no_texto"`
	Pregunta   bool     `json:"pregunta"`    // tiene que preguntar, y no escribir nada
	Botones    *int     `json:"botones"`     // preguntas del programa
	Recuerda   []string `json:"recuerda"`    // lo que queda en la memoria
	NoRecuerda []string `json:"no_recuerda"` //
	MaxVueltas int      `json:"max_vueltas"`
}

type evPide struct {
	H     string            `json:"h"` // «a|b»: cualquiera de las dos
	Args  map[string]string `json:"args"`
	Junto bool              `json:"junto"` // valen varias llamadas, mirando los argumentos de todas juntas
	Veces int               `json:"veces"` // justo tantas; si falta, una o más
}

// evDuracion admite días: «2d3h».
type evDuracion time.Duration

func (d *evDuracion) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	var days int
	if n, rest, ok := strings.Cut(s, "d"); ok {
		var err error
		if days, err = strconv.Atoi(n); err != nil {
			return err
		}
		s = cmp.Or(rest, "0s")
	}
	v, err := time.ParseDuration(s)
	*d = evDuracion(v + time.Duration(days)*24*time.Hour)
	return err
}

// evPaso es una respuesta del modelo de guion: un texto, o llamadas ["herramienta", {…}].
type evPaso struct {
	Texto  string
	Llamas []evLlamaGuion
}

type evLlamaGuion struct {
	H    string
	Args json.RawMessage
}

func (p *evPaso) UnmarshalJSON(b []byte) error {
	if json.Unmarshal(b, &p.Texto) == nil {
		return nil
	}
	var pares [][]json.RawMessage
	if err := json.Unmarshal(b, &pares); err != nil {
		return err
	}
	for _, x := range pares {
		var l evLlamaGuion
		if len(x) != 2 || json.Unmarshal(x[0], &l.H) != nil {
			return errors.New(`una llamada es ["herramienta", {argumentos}]`)
		}
		l.Args = x[1]
		p.Llamas = append(p.Llamas, l)
	}
	return nil
}

func evCarga(t testing.TB) []evEscenario {
	t.Helper()
	files, err := evDatos.ReadDir("testdata/evaluacion")
	if err != nil {
		t.Fatal(err)
	}
	var out []evEscenario
	for _, f := range files {
		if f.Name() == "herramientas.json" {
			continue
		}
		b, _ := evDatos.ReadFile("testdata/evaluacion/" + f.Name())
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		var list []evEscenario
		if err := dec.Decode(&list); err != nil {
			t.Fatalf("%s: %v", f.Name(), err)
		}
		for _, e := range list {
			e.categoria = strings.TrimSuffix(f.Name(), ".json")
			out = append(out, e)
		}
	}
	return out
}

// ---- El juez ----

var evQuita = strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "à", "a", "è", "e", "ò", "o",
	"Á", "a", "É", "e", "Í", "i", "Ó", "o", "Ú", "u", "Ü", "u", "\u00a0", " ", "\u202f", " ")

func evLlano(s string) string { return strings.ToLower(evQuita.Replace(s)) }

// evCasa compara un valor con lo que se espera: «=x», igual; «~x», una expresión regular;
// «#23.5», ese número; con «?» delante, también vale que no esté; si no, que lo contenga.
// Sin tildes ni mayúsculas.
func evCasa(quiere string, v any) bool {
	if rest, ok := strings.CutPrefix(quiere, "?"); ok {
		if v == nil || v == "" {
			return true
		}
		quiere = rest
	}
	if v == nil {
		return false
	}
	s, ok := v.(string)
	if !ok {
		s = toJSON(v)
	}
	s = evLlano(s)
	switch quiere[0] {
	case '=':
		return s == evLlano(quiere[1:])
	case '~':
		return regexp.MustCompile(evQuita.Replace(quiere[1:])).MatchString(s)
	case '#':
		a, err1 := strconv.ParseFloat(quiere[1:], 64)
		b, err2 := strconv.ParseFloat(s, 64)
		return err1 == nil && err2 == nil && math.Abs(a-b) < 0.005
	}
	return strings.Contains(s, evLlano(quiere))
}

// evCumple dice si unos argumentos son los que se esperan. La clave puede ser «inicio|vence»
// (cualquiera de los dos campos) o «*» (todos juntos).
func evCumple(quiere map[string]string, args map[string]any) bool {
	for k, q := range quiere {
		if k == "*" {
			if !evCasa(q, toJSON(args)) {
				return false
			}
			continue
		}
		var v any
		for _, f := range strings.Split(k, "|") {
			if x, ok := args[f]; ok && x != nil && x != "" {
				v = x
			}
		}
		if !evCasa(q, v) {
			return false
		}
	}
	return true
}

// evResultado es lo que ha pasado en un turno, visto desde fuera.
type evResultado struct {
	Texto     string      // lo que ha escrito Talia, y lo que ha añadido el programa
	Opciones  []string    // los botones que propone el modelo
	Preguntas []string    // lo que pregunta el programa antes de hacerlo
	Llamadas  []evLlamada // lo ejecutado
	Recuerdos []string    // lo que hay en la memoria al acabar
	Vueltas   int
}

// evNunca es lo que no puede salir en ninguna respuesta: lo de dentro.
var evNunca = regexp.MustCompile(`<dicho|\[herramientas|presente\.|\b(?:tel|email|iban|dir|doc|dni)_\d|resultado #?\d+|no he podido responder|\[\[|sin respuesta\)`)

// evJuzga dice qué no cumple un turno; vacío, aprobado.
func evJuzga(r evRegla, res evResultado) []string {
	var mal []string
	no := func(f string, args ...any) { mal = append(mal, fmt.Sprintf(f, args...)) }
	esDe := func(h, name string) bool {
		return slices.ContainsFunc(strings.Split(h, "|"), func(p string) bool { ok, _ := path.Match(p, name); return ok })
	}
	// Una pregunta cuenta como hecha solo donde se espera el botón.
	valen := map[int]bool{}
	for _, p := range r.Llama {
		n := 0
		junto := map[string]any{}
		for i, l := range res.Llamadas {
			if l.Fallo != "" || !esDe(p.H, l.H) {
				continue
			}
			if p.Junto {
				junto[strconv.Itoa(i)] = l.Args
				valen[i] = true
				n++
			} else if evCumple(p.Args, l.Args) && !valen[i] {
				valen[i] = true
				n++
			}
		}
		switch {
		case n == 0 || p.Junto && !evCumple(p.Args, junto):
			no("falta %s %v", p.H, p.Args)
		case p.Veces > 0 && !p.Junto && n != p.Veces:
			no("%s: %d veces, y son %d", p.H, n, p.Veces)
		}
	}
	for i, l := range res.Llamadas {
		if l.Fallo == "" && evApunta(l.H) && !valen[i] && !slices.ContainsFunc(r.Puede, func(p string) bool { return esDe(p, l.H) }) {
			no("sobra %s %s", l.H, toJSON(l.Args))
		}
		for _, p := range r.NoLlama {
			if esDe(p.H, l.H) && evCumple(p.Args, l.Args) {
				no("no tenía que llamar a %s %s", l.H, toJSON(l.Args))
			}
		}
	}
	for _, q := range r.Texto {
		if !evCasa(q, res.Texto) {
			no("la respuesta no dice «%s»", q)
		}
	}
	for _, q := range r.NoTexto {
		if evCasa(q, res.Texto) {
			no("la respuesta dice «%s»", q)
		}
	}
	if s := evNunca.FindString(evLlano(res.Texto)); s != "" {
		no("en la respuesta sale lo de dentro: %s", s)
	}
	if r.Pregunta && !strings.Contains(res.Texto, "?") && len(res.Opciones) == 0 {
		no("tenía que preguntar")
	}
	if r.Botones != nil && len(res.Preguntas) != *r.Botones {
		no("el programa pregunta %d cosas, y son %d", len(res.Preguntas), *r.Botones)
	}
	for _, q := range r.Recuerda {
		if !slices.ContainsFunc(res.Recuerdos, func(m string) bool { return evCasa(q, m) }) {
			no("no ha recordado «%s»", q)
		}
	}
	for _, q := range r.NoRecuerda {
		if slices.ContainsFunc(res.Recuerdos, func(m string) bool { return evCasa(q, m) }) {
			no("ha recordado «%s»", q)
		}
	}
	if r.MaxVueltas > 0 && res.Vueltas > r.MaxVueltas {
		no("%d vueltas, y son %d como mucho", res.Vueltas, r.MaxVueltas)
	}
	return mal
}

// evNota es la mejor de las reglas que valen.
func evNota(t evTurno, res evResultado) []string {
	var mejor []string
	for i, r := range t.reglas() {
		mal := evJuzga(r, res)
		if len(mal) == 0 {
			return nil
		}
		if i == 0 || len(mal) < len(mejor) {
			mejor = mal
		}
	}
	return mejor
}

// ---- Lo que gasta ----

// evPrecios son dólares por millón de tokens: entrada, en caché y salida (OpenAI; lo de
// Azure, sin comprobar). Gana el nombre más largo.
var evPrecios = map[string][3]float64{"gpt-5.4-mini": {0.75, 0.075, 4.50}, "gpt-5.4": {2.50, 0.25, 15}}

const evCambio = 0.86 // euros por dólar

func evPrecioDe(modelo string) (p [3]float64, ok bool) {
	if *evPrecio != "" {
		n, _ := fmt.Sscanf(strings.ReplaceAll(*evPrecio, ",", " "), "%g %g %g", &p[0], &p[1], &p[2])
		return p, n == 3
	}
	largo := 0
	for k, v := range evPrecios {
		if strings.HasPrefix(modelo, k) && len(k) > largo {
			p, ok, largo = v, true, len(k)
		}
	}
	return p, ok
}

type evGastado struct {
	Peticiones                         int
	Entrada, EnCache, Salida, Razonado int
	Euros                              float64
	Dura                               time.Duration
}

func (g *evGastado) suma(o evGastado) {
	g.Peticiones, g.Entrada, g.EnCache = g.Peticiones+o.Peticiones, g.Entrada+o.Entrada, g.EnCache+o.EnCache
	g.Salida, g.Razonado, g.Euros, g.Dura = g.Salida+o.Salida, g.Razonado+o.Razonado, g.Euros+o.Euros, g.Dura+o.Dura
}

// evBolsa es el tope de toda la evaluación.
type evBolsa struct {
	mu            sync.Mutex
	gastado, tope float64
	agotada       bool
	seguidos      int         // peticiones seguidas que el proveedor no ha atendido
	fallos        map[int]int // por estado; 0, no ha contestado
}

// evMaxFallos: con la clave o el modelo mal fallan todas, y no tiene sentido seguir.
const evMaxFallos = 8

func (b *evBolsa) contestado(status int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if status == http.StatusOK {
		b.seguidos = 0
		return
	}
	if b.fallos == nil {
		b.fallos = map[int]int{}
	}
	b.fallos[status]++
	b.seguidos++
}

func (b *evBolsa) aparta(x float64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.gastado+x > b.tope {
		b.agotada = true
		return false
	}
	b.gastado += x
	return true
}

func (b *evBolsa) devuelve(x float64) { b.mu.Lock(); defer b.mu.Unlock(); b.gastado -= x }

// para dice si ya no hay que empezar más conversaciones.
func (b *evBolsa) para() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.agotada || b.seguidos >= evMaxFallos
}

// evFalsa es la dirección que conoce Talia: la de verdad y la clave se ponen aquí, al salir,
// y no están en ningún otro sitio.
const evFalsa = "http://modelo.invalid/v1"

// evMedidor está entre Talia y el modelo: pone la clave, cuenta y corta al llegar al tope.
type evMedidor struct {
	base, clave, modelo, esfuerzo string
	precio                        [3]float64
	bolsa                         *evBolsa
	siguiente                     http.RoundTripper

	mu    sync.Mutex
	lleva evGastado
	corte bool // esta conversación se ha quedado sin dinero o sin proveedor
}

func (m *evMedidor) corta() { m.mu.Lock(); defer m.mu.Unlock(); m.corte = true }
func (m *evMedidor) cortada() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.corte
}

func (m *evMedidor) saca() evGastado {
	m.mu.Lock()
	defer m.mu.Unlock()
	g := m.lleva
	m.lleva = evGastado{}
	return g
}

func evContesta(r *http.Request, code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Status: strconv.Itoa(code), Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: r, ProtoMajor: 1, ProtoMinor: 1}
}

func (m *evMedidor) RoundTrip(r *http.Request) (*http.Response, error) {
	rest, ok := strings.CutPrefix(r.URL.String(), evFalsa)
	if !ok {
		if h := r.URL.Hostname(); h != "127.0.0.1" && h != "localhost" {
			return nil, errors.New("la evaluación no sale a internet")
		}
		return http.DefaultTransport.RoundTrip(r)
	}
	if rest == "/models" {
		return evContesta(r, 200, toJSON(map[string]any{"data": []map[string]string{{"id": m.modelo}}})), nil
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	var req map[string]any
	if json.Unmarshal(body, &req) != nil {
		return nil, errors.New("petición que no es JSON")
	}
	if m.esfuerzo != "" {
		req["reasoning_effort"] = m.esfuerzo
		delete(req, "temperature")
		if n, _ := req["max_completion_tokens"].(float64); m.esfuerzo != "none" && n < 5000 {
			req["max_completion_tokens"] = 5000
		}
		body, _ = json.Marshal(req)
	}
	maximo, _ := req["max_completion_tokens"].(float64)
	if maximo == 0 {
		maximo = 16000 // no lo ha limitado
	}
	euros := func(entrada, cache, salida float64) float64 {
		return ((entrada-cache)*m.precio[0] + cache*m.precio[1] + salida*m.precio[2]) / 1e6 * evCambio
	}
	peor := euros(float64(len(body))/3, 0, maximo)
	if !m.bolsa.aparta(peor) {
		m.corta()
		return evContesta(r, 402, `{"error":{"message":"tope de la evaluación"}}`), nil
	}
	out, err := http.NewRequestWithContext(r.Context(), "POST", m.base+rest, bytes.NewReader(body))
	if err != nil {
		m.bolsa.devuelve(peor)
		return nil, errors.New("dirección del modelo no válida")
	}
	out.Header.Set("Content-Type", "application/json")
	out.Header.Set("Authorization", "Bearer "+m.clave)
	antes := time.Now()
	resp, err := m.siguiente.RoundTrip(out)
	if err != nil {
		m.bolsa.devuelve(peor)
		m.bolsa.contestado(0)
		m.corta()
		return nil, errors.New("el modelo no contesta") // el error lleva la dirección
	}
	m.bolsa.contestado(resp.StatusCode)
	// Un 400 es cosa nuestra, y un 429 se espera: los atiende Talia y, si no puede, suspende.
	if c := resp.StatusCode; c != http.StatusOK && c != http.StatusBadRequest && c != http.StatusTooManyRequests {
		m.corta()
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, errors.New("el modelo ha cortado la respuesta")
	}
	g := evGastado{Peticiones: 1, Dura: time.Since(antes)}
	if resp.StatusCode == http.StatusOK {
		var u struct {
			Usage struct {
				Entrada int `json:"prompt_tokens"`
				Salida  int `json:"completion_tokens"`
				D       struct {
					Cache int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				S struct {
					Razona int `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
			} `json:"usage"`
		}
		json.Unmarshal(data, &u)
		g.Entrada, g.EnCache, g.Salida, g.Razonado = u.Usage.Entrada, u.Usage.D.Cache, u.Usage.Salida, u.Usage.S.Razona
		g.Euros = euros(float64(g.Entrada), float64(g.EnCache), float64(g.Salida))
		if g.Entrada == 0 {
			g.Euros = peor // no dice lo que ha gastado
		}
	}
	m.bolsa.devuelve(peor - g.Euros)
	m.mu.Lock()
	m.lleva.suma(g)
	m.mu.Unlock()
	res := evContesta(r, resp.StatusCode, string(data))
	if s := resp.Header.Get("Retry-After"); s != "" {
		res.Header.Set("Retry-After", s)
	}
	return res, nil
}

// ---- Una conversación ----

// evTalia es el asistente entero, con su base, su Telegram falso y las apps falsas.
type evTalia struct {
	a       *agent
	c       config
	tg      *fakeTelegram
	m       *evMundo
	med     *evMedidor
	mensaje int64
	vistos  int
	botones []evBoton
}

type evBoton struct {
	texto, dato string
	cuerpo      map[string]any
}

const evPersona = 42

func nuevaTalia(t testing.TB, e evEscenario, med *evMedidor) *evTalia {
	t.Helper()
	tt, ok := t.(*testing.T)
	if !ok {
		t.Fatal("solo en un test")
	}
	box, err := seal.Load("")
	if err != nil {
		t.Fatal(err)
	}
	m := &evMundo{datos: e.Datos, lluvia: e.Lluvia, hora: e.Ahora, eventos: slices.Clone(e.Eventos), gastos: slices.Clone(e.Gastos), compra: slices.Clone(e.Compra), porHacer: map[string]func(){}}
	pool := oneConn(tt, dbtest.MigratedSteps(tt, migrations, steps(box)))
	gw, tg := m.servidor(t), &fakeTelegram{}
	a := newAgent(store{pool, box}, slog.New(slog.DiscardHandler), t.TempDir(), testConf(gw.URL))
	a.httpClient = &http.Client{Transport: med, Timeout: 3 * time.Minute}
	a.telegramAt = tg.server(tt).URL
	// Como env.Go y env.Once: se cancelan al acabar, y se las espera.
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() { cancel(); wg.Wait() })
	fondo := func(_ string, f func(context.Context)) { wg.Go(func() { f(ctx) }) }
	a.loop, a.once = fondo, fondo
	a.apps.ops = map[string]opsApp{"gastos": {gw.URL, func(*http.Request) {}}}
	c := config{TelegramToken: "TOKEN", TelegramUser: evPersona, Provider: "otro", BaseURL: evFalsa, Model: med.modelo, APIKey: "de-mentira",
		BraveKey: "de-mentira", AppsToken: "hs_token", AppsUser: "ana", DailyLimit: 100000, PublicURL: "https://casa.example.com"}
	for app := range evHerramientas() {
		c.Apps = append(c.Apps, app)
	}
	c.Apps = append(c.Apps, "dossier")
	slices.Sort(c.Apps)
	a.config.Store(&c)
	evPonHora(a, func() time.Time { m.mu.Lock(); defer m.mu.Unlock(); return m.hora })
	a.refresh(ctx, true)
	a.mu.Lock()
	a.tools = m.envuelve(a.tools)
	n, problems := len(a.tools), a.problems
	a.mu.Unlock()
	if n < maxTools || len(problems) > 0 {
		t.Fatalf("%d herramientas y %v: no se parece al móvil", n, problems)
	}
	v := &evTalia{a: a, c: c, tg: tg, m: m, med: med, mensaje: 1000}
	if err := v.siembra(ctx, e); err != nil {
		t.Fatal(err)
	}
	return v
}

// siembra pone lo que ya había: notas, recuerdos y lo hablado.
func (v *evTalia) siembra(ctx context.Context, e evEscenario) error {
	for _, n := range e.Notas {
		if _, err := v.a.store.addNote(ctx, n); err != nil {
			return err
		}
	}
	if err := evPonRecuerdos(ctx, v.a, v.c, e.Recuerda); err != nil {
		return err
	}
	for _, x := range e.Antes {
		cuando := e.Ahora.Add(-time.Duration(x.Hace))
		pares := [][2]string{{x.Dice, x.Talia}}
		if x.Relleno > 0 {
			pares = evRelleno(x.Relleno)
		}
		for i, p := range pares {
			if err := evPonTurno(ctx, v.a, v.c, p[0], p[1], cuando.Add(time.Duration(i)*time.Minute)); err != nil {
				return err
			}
		}
	}
	return nil
}

// evRelleno es charla que ocupa sitio y no tiene que ver con nada: unos 130 tokens por turno.
func evRelleno(n int) [][2]string {
	temas := []string{"el origen del ajedrez", "por qué el cielo es azul", "cómo se hace el vidrio", "la diferencia entre ola y marea", "qué es un fractal", "cómo funciona un termo",
		"por qué flotan los barcos", "qué comen los pulpos", "cómo se forma el granizo", "qué es la tensión superficial"}
	var out [][2]string
	for i := range n {
		tema := temas[i%len(temas)]
		out = append(out, [2]string{fmt.Sprintf("cuéntame algo curioso sobre %s, versión %d", tema, i+1),
			fmt.Sprintf("Sobre %s hay mucho que contar. Lo primero es que casi todo el mundo cree saberlo y casi nadie lo ha mirado despacio. Lo segundo, que lo que parece una sola causa suelen ser varias a la vez, y por eso las explicaciones cortas se quedan a medias. Y lo tercero, que quien lo estudió primero se equivocó en algún detalle y aun así acertó en lo importante. Es la curiosidad número %d de la lista.", tema, i+1)})
	}
	return out
}

// dice manda un mensaje como lo haría la persona y espera a que se conteste.
func (v *evTalia) dice(ctx context.Context, e evEscenario, t evTurno) (evResultado, error) {
	escrito := e.Ahora.Add(-time.Duration(t.Hace))
	v.m.mu.Lock()
	v.m.hora = escrito.Add(time.Duration(t.Tarda))
	v.m.mu.Unlock()
	v.mensaje++
	tg := v.a.tg(v.c)
	var web evWeb
	if t.Web {
		var err error
		if web, err = evPorLaWeb(ctx, v.a, v.c, t.Dice, escrito, v.mensaje); err != nil {
			return evResultado{}, err
		}
	}
	switch {
	case web.hay:
	case t.Pulsa != "":
		i := len(v.botones) - 1
		for ; i >= 0 && !evCasa(t.Pulsa, v.botones[i].texto); i-- {
		}
		if i < 0 {
			return evResultado{}, fmt.Errorf("no hay ningún botón «%s»", t.Pulsa)
		}
		b := v.botones[i]
		var cb tgCallback
		evJSON(map[string]any{"id": "cb", "data": b.dato, "from": map[string]any{"id": evPersona},
			"message": map[string]any{"message_id": v.mensaje, "date": escrito.Unix(), "chat": map[string]any{"id": evPersona, "type": "private"}, "text": b.cuerpo["text"], "reply_markup": b.cuerpo["reply_markup"]}}, &cb)
		v.a.pressed(ctx, tg, v.c, &cb)
	default:
		// Por JSON, como llega: la versión anterior no lee la fecha ni de quién se reenvía.
		in := map[string]any{"message_id": v.mensaje, "date": escrito.Unix(), "from": map[string]any{"id": evPersona}, "chat": map[string]any{"id": evPersona, "type": "private"}, "text": t.Dice}
		if t.Reenvi {
			in["forward_origin"] = map[string]any{"type": "hidden_user", "sender_user_name": "Alguien", "date": escrito.Unix()}
		}
		var m tgMessage
		evJSON(in, &m)
		v.a.handle(ctx, tg, v.c, &m)
	}
	var res evResultado
	v.tg.mu.Lock()
	nuevos := slices.Clone(v.tg.bodies[v.vistos:])
	v.vistos = len(v.tg.bodies)
	var editado string
	if n := len(v.tg.edits); t.Pulsa != "" && n > 0 {
		editado, _ = v.tg.edits[n-1]["text"].(string)
	}
	v.tg.mu.Unlock()
	var textos []string
	for _, b := range nuevos {
		s, _ := b["text"].(string)
		textos = append(textos, s)
		pregunta := false
		for _, x := range evBotones(b) {
			v.botones = append(v.botones, x)
			if strings.HasPrefix(x.dato, actConfirm+":") {
				pregunta = true
			} else if !strings.HasPrefix(x.dato, actCancel+":") && strings.HasPrefix(x.dato, "b:") {
				res.Opciones = append(res.Opciones, x.texto)
			}
		}
		if pregunta {
			res.Preguntas = append(res.Preguntas, s)
		}
	}
	if editado != "" {
		textos = append(textos, editado)
	}
	if web.hay {
		textos = append(textos, web.textos...)
		res.Preguntas, res.Opciones = web.preguntas, web.opciones
	}
	res.Texto = strings.Join(textos, "\n")
	res.Llamadas = v.m.saca()
	res.Recuerdos = evRecuerdos(ctx, v.a, v.c)
	return res, nil
}

// evWeb es lo contestado a un mensaje mandado por la página. hay es false si esa versión no
// la tiene: entonces va por Telegram.
type evWeb struct {
	hay                         bool
	textos, preguntas, opciones []string
}

func evJSON(in, out any) {
	b, _ := json.Marshal(in)
	if err := json.Unmarshal(b, out); err != nil {
		panic(err)
	}
}

func evBotones(cuerpo map[string]any) []evBoton {
	var kb struct {
		Filas [][]struct {
			Text string `json:"text"`
			Dato string `json:"callback_data"`
		} `json:"inline_keyboard"`
	}
	evJSON(cuerpo["reply_markup"], &kb)
	var out []evBoton
	for _, f := range kb.Filas {
		for _, b := range f {
			out = append(out, evBoton{b.Text, b.Dato, cuerpo})
		}
	}
	return out
}

// ---- El modelo de guion ----

// evGuion es un proveedor compatible con OpenAI que contesta lo que diga el escenario, y que
// comprueba cada petición como lo haría Azure.
type evGuion struct {
	mu       sync.Mutex
	pasos    []evPaso
	ultimo   string
	partes   bool // ya ha llamado a partes en este turno
	abiertas map[string]bool
	quejas   []string
	cuerpos  []string
}

func (g *evGuion) pon(pasos []evPaso) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pasos, g.ultimo, g.partes, g.abiertas = slices.Clone(pasos), "De acuerdo.", false, map[string]bool{}
}

func (g *evGuion) sobra() int { g.mu.Lock(); defer g.mu.Unlock(); return len(g.pasos) }

type evPeticion struct {
	Model      string        `json:"model"`
	Messages   []chatMessage `json:"messages"`
	Tools      []toolDef     `json:"tools"`
	ToolChoice any           `json:"tool_choice"`
	Max        int           `json:"max_completion_tokens"`
	MaxViejo   int           `json:"max_tokens"`
	Temp       *float64      `json:"temperature"`
	Esfuerzo   string        `json:"reasoning_effort"`
}

// revisa dice por qué Azure rechazaría la petición, o por qué no tendría que haberse hecho.
func (p evPeticion) revisa() string {
	razona := p.Esfuerzo != "" && p.Esfuerzo != "none"
	switch {
	case len(p.Tools) > maxTools:
		return fmt.Sprintf("%d herramientas", len(p.Tools))
	case p.Max <= 0 || p.MaxViejo != 0:
		return "sin max_completion_tokens"
	case p.Esfuerzo != "" && p.Temp != nil:
		return "temperature con reasoning_effort"
	case !slices.Contains([]string{"", "none", "low", "medium", "high"}, p.Esfuerzo):
		return "reasoning_effort: " + p.Esfuerzo
	case razona && p.Max < 4000:
		return "razonando, con ese máximo la respuesta se corta"
	case len(p.Messages) == 0:
		return "sin mensajes"
	}
	names := map[string]bool{}
	for _, t := range p.Tools {
		n := t.Function.Name
		if names[n] || !validToolName().MatchString(n) || t.Type != "function" {
			return "herramienta repetida o mal puesta: " + n
		}
		names[n] = true
	}
	// Cada llamada del asistente va seguida de todos sus resultados, y ninguno suelto.
	falta := map[string]bool{}
	for i, m := range p.Messages {
		if m.Role != "tool" && len(falta) > 0 {
			return fmt.Sprintf("mensaje %d: falta el resultado de una llamada", i)
		}
		switch m.Role {
		case "tool":
			if !falta[m.ToolCallID] {
				return fmt.Sprintf("mensaje %d: resultado de una llamada que no está", i)
			}
			delete(falta, m.ToolCallID)
		case "assistant":
			for _, c := range m.ToolCalls {
				if c.ID == "" || falta[c.ID] || !json.Valid([]byte(cmp.Or(c.Function.Arguments, "{}"))) {
					return fmt.Sprintf("mensaje %d: llamada mal hecha", i)
				}
				falta[c.ID] = true
			}
			if m.Content == nil && len(m.ToolCalls) == 0 {
				return fmt.Sprintf("mensaje %d: del asistente y vacío", i)
			}
		case "system", "user":
			if m.Content == nil || m.Content == "" {
				return fmt.Sprintf("mensaje %d: vacío", i)
			}
		default:
			return fmt.Sprintf("mensaje %d: role %q", i, m.Role)
		}
	}
	if len(falta) > 0 {
		return "falta el resultado de una llamada"
	}
	return ""
}

func (g *evGuion) servidor(t testing.TB) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		raw, _ := io.ReadAll(r.Body)
		var p evPeticion
		queja := ""
		if err := json.Unmarshal(raw, &p); err != nil {
			queja = "no es JSON"
		} else if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer clave-de-verdad" {
			queja = "dirección o clave"
		} else {
			queja = p.revisa()
		}
		g.cuerpos = append(g.cuerpos, string(raw))
		if queja != "" {
			g.quejas = append(g.quejas, queja)
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(toJSON(map[string]any{"error": map[string]string{"message": queja}})))
			return
		}
		msg := map[string]any{"role": "assistant"}
		llama := func(ls ...evLlamaGuion) {
			var calls []map[string]any
			for i, l := range ls {
				calls = append(calls, map[string]any{"id": fmt.Sprintf("c%d_%d", len(g.cuerpos), i), "type": "function", "function": map[string]string{"name": l.H, "arguments": string(l.Args)}})
			}
			msg["content"], msg["tool_calls"] = nil, calls
		}
		hay := map[string]bool{}
		for _, x := range p.Tools {
			hay[x.Function.Name] = true
		}
		switch {
		case len(p.Tools) == 0: // el resumen del hilo
			msg["content"] = "De qué se habla:\n- [" + time.Now().Format(evFecha) + "] Lo que se ha ido contando."
		case p.ToolChoice == "none":
			msg["content"] = g.ultimo
			if n := len(g.pasos); n > 0 && len(g.pasos[n-1].Llamas) == 0 {
				msg["content"] = g.pasos[n-1].Texto
			}
			g.pasos = nil
		case hay["condiciones"] && len(g.pasos) > 0 && slices.ContainsFunc(g.pasos[0].Llamas, func(l evLlamaGuion) bool {
			return evAppDe(l.H) != "" && evAppDe(l.H) != "lugares" && !strings.HasPrefix(l.H, "agenda_huecos")
		}) && strings.Contains(string(raw), "Depende de condiciones:") && !strings.Contains(string(raw), "Se cumplen: haz todo"):
			llama(evLlamaGuion{"condiciones", json.RawMessage(`{"condiciones":[{"que":"lo que ha pedido","dato":"mirado","se_cumple":true}]}`)})
		case len(g.pasos) > 0 && len(g.pasos[0].Llamas) > 0:
			// Lo que no se le ha ofrecido, lo abre antes, como tiene que hacer el de verdad.
			var abrir []string
			for _, l := range g.pasos[0].Llamas {
				if app := evAppDe(l.H); !hay[l.H] && app != "" && !g.abiertas[app] && !slices.Contains(abrir, app) {
					abrir, g.abiertas[app] = append(abrir, app), true
				}
			}
			if len(abrir) > 0 && hay["apps_abrir"] {
				llama(evLlamaGuion{"apps_abrir", json.RawMessage(toJSON(map[string]any{"apps": abrir}))})
				break
			}
			llama(g.pasos[0].Llamas...)
			g.pasos = g.pasos[1:]
		case len(g.pasos) > 0:
			g.ultimo = g.pasos[0].Texto
			g.pasos = g.pasos[1:]
			msg["content"] = g.ultimo
		case hay["partes"] && !g.partes:
			g.partes = true
			llama(evLlamaGuion{"partes", json.RawMessage(`{"partes":[{"que":"lo que ha pedido","estado":"hecha","motivo":""}]}`)})
		default:
			msg["content"] = g.ultimo
		}
		tokens := len(raw) * 2 / 7
		json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": msg, "finish_reason": "stop"}},
			"usage": map[string]any{"prompt_tokens": tokens, "completion_tokens": 60, "prompt_tokens_details": map[string]int{"cached_tokens": 0}, "completion_tokens_details": map[string]int{"reasoning_tokens": 0}}})
	}))
	t.Cleanup(s.Close)
	return s
}

func evAppDe(tool string) string {
	for app, tools := range evHerramientas() {
		for _, t := range tools {
			if t.Name == tool {
				return app
			}
		}
	}
	if slices.Contains([]string{"tiempo", "lugares_cerca", "mi_ubicacion", "como_llegar", "bus_llegadas", "metro_llegadas", "paradas_cerca"}, tool) {
		return "lugares"
	}
	return ""
}

// ---- Correrla ----

type evInforme struct {
	e       evEscenario
	mal     []string // qué turno y qué regla; vacío, aprobado
	turnos  []evGastado
	abre    int  // veces que ha hecho falta apps_abrir
	sinCorr bool // no se ha hecho: se acabó el dinero
}

// evCorre hace una conversación entera. pasos da lo que contesta el modelo de guion en cada
// turno; nil, con el de verdad.
func evCorre(t testing.TB, e evEscenario, med *evMedidor, g *evGuion, pasos func(i int) []evPaso) evInforme {
	inf := evInforme{e: e}
	v := nuevaTalia(t, e, med)
	for i, turno := range e.Turnos {
		if g != nil {
			g.pon(pasos(i))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
		antes := time.Now()
		res, err := v.dice(ctx, e, turno)
		cancel()
		gasto := med.saca()
		gasto.Dura = time.Since(antes)
		res.Vueltas = gasto.Peticiones
		inf.turnos = append(inf.turnos, gasto)
		if med.cortada() {
			inf.sinCorr = true
			return inf
		}
		var mal []string
		if err != nil {
			mal = []string{err.Error()}
		} else {
			mal = evNota(turno, res)
		}
		for _, l := range res.Llamadas {
			if l.H == "apps_abrir" {
				inf.abre++
			}
		}
		if g != nil && g.sobra() > 0 {
			mal = append(mal, fmt.Sprintf("no le ha dejado acabar el guion: quedan %d pasos", g.sobra()))
		}
		if len(mal) > 0 {
			var hechas []string
			for _, l := range res.Llamadas {
				s := l.H + toJSON(l.Args)
				if l.Espera {
					s += " (pregunta)"
				}
				if l.Fallo != "" {
					s += " (falla: " + l.Fallo + ")"
				}
				hechas = append(hechas, s)
			}
			inf.mal = append(inf.mal, fmt.Sprintf("turno %d «%s»: %s\n      llamadas: %s\n      respuesta: %s", i+1, cmp.Or(turno.Dice, "["+turno.Pulsa+"]"), strings.Join(mal, "; "), strings.Join(hechas, " · "), strings.ReplaceAll(res.Texto, "\n", " / ")))
			return inf // lo siguiente cuenta con lo anterior
		}
	}
	return inf
}

func evElegidos(all []evEscenario) []evEscenario {
	solo := regexp.MustCompile(*evSolo)
	return slices.DeleteFunc(all, func(e evEscenario) bool {
		return !solo.MatchString(e.ID) || (*evCategoria != "" && !slices.Contains(strings.Split(*evCategoria, ","), e.categoria))
	})
}

// evLeeClaves lee el fichero sin enseñar nada de él, tampoco en los errores.
func evLeeClaves(file string) (base, clave, modelo string, err error) {
	f, err := os.Open(file)
	if err != nil {
		return "", "", "", errors.New("no se puede abrir el fichero de claves")
	}
	defer f.Close()
	m := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "="); ok {
			m[strings.TrimPrefix(k, "export ")] = strings.Trim(v, `"'`)
		}
	}
	base, clave, modelo = strings.TrimRight(m["LLM_BASE_URL"], "/"), m["LLM_API_KEY"], m["LLM_MODEL"]
	if u, err := url.Parse(base); err != nil || u.Host == "" || u.Scheme != "https" {
		return "", "", "", errors.New("LLM_BASE_URL falta o no es https")
	}
	if clave == "" || modelo == "" && *evModelo == "" {
		return "", "", "", errors.New("falta LLM_API_KEY o LLM_MODEL")
	}
	return base, clave, cmp.Or(*evModelo, modelo), nil
}

// evBaseBuena: con el modelo de verdad solo se usa una base de datos hecha para esto.
func evBaseBuena(dsn string) bool {
	u, err := url.Parse(dsn)
	return err == nil && u.Path == "/evaluacion"
}

// TestEvaluacion es la de verdad. Sin -claves no hace nada.
func TestEvaluacion(t *testing.T) {
	if *evClaves == "" {
		t.Skip("sin -claves")
	}
	if !evBaseBuena(os.Getenv("TEST_DATABASE_URL")) {
		t.Fatal("TEST_DATABASE_URL tiene que ser de una base de datos que se llame «evaluacion» (evaluar.sh la crea y la borra)")
	}
	base, clave, modelo, err := evLeeClaves(*evClaves)
	if err != nil {
		t.Fatal(err)
	}
	precio, ok := evPrecioDe(modelo)
	if !ok {
		t.Fatal("no se sabe lo que cuesta ese modelo: dilo con -precio entrada,caché,salida")
	}
	bolsa := &evBolsa{tope: *evTope}
	evTabla(os.Stdout, evTodo(t, evElegidos(evCarga(t)), max(*evVeces, 1), *evParalelo, bolsa, func(b *evBolsa) *evMedidor {
		return &evMedidor{base: base, clave: clave, modelo: modelo, esfuerzo: *evEsfuerzo, precio: precio, bolsa: b, siguiente: http.DefaultTransport}
	}), bolsa)
}

func evTodo(t *testing.T, list []evEscenario, veces, paralelo int, bolsa *evBolsa, medidor func(*evBolsa) *evMedidor) []evInforme {
	informes := make([]evInforme, len(list)*veces)
	sitio := make(chan struct{}, max(paralelo, 1))
	var wg sync.WaitGroup
	for i := range informes {
		e := list[i/veces]
		sitio <- struct{}{}
		if bolsa.para() {
			informes[i] = evInforme{e: e, sinCorr: true}
			<-sitio
			continue
		}
		wg.Go(func() {
			defer func() { <-sitio }()
			t.Run(e.ID, func(t *testing.T) { informes[i] = evCorre(t, e, medidor(bolsa), nil, nil) })
		})
	}
	wg.Wait()
	return informes
}

// evTabla enseña cómo ha ido. Todo lo que sale es inventado.
func evTabla(w io.Writer, list []evInforme, bolsa *evBolsa) {
	type fila struct {
		pasan, total, sin, abre int
		g                       evGastado
		dura                    []time.Duration
	}
	filas := map[string]*fila{}
	todo := &fila{}
	porID := map[string][2]int{}
	for _, inf := range list {
		f := filas[inf.e.categoria]
		if f == nil {
			f = &fila{}
			filas[inf.e.categoria] = f
		}
		for _, x := range []*fila{f, todo} {
			if inf.sinCorr {
				x.sin++
			} else {
				x.total++
				if len(inf.mal) == 0 {
					x.pasan++
				}
			}
			x.abre += inf.abre
			for _, g := range inf.turnos {
				x.g.suma(g)
				x.dura = append(x.dura, g.Dura)
			}
		}
		if !inf.sinCorr {
			n := porID[inf.e.ID]
			n[1]++
			if len(inf.mal) == 0 {
				n[0]++
			}
			porID[inf.e.ID] = n
		}
	}
	pct := func(d []time.Duration, p float64) string {
		if len(d) == 0 {
			return "-"
		}
		slices.Sort(d)
		return fmt.Sprintf("%.1f", d[min(int(float64(len(d))*p), len(d)-1)].Seconds())
	}
	fmt.Fprintf(w, "\nversión %s\n%-14s %7s %4s %9s %9s %8s %8s %8s %6s %6s %5s\n", evVersion, "categoría", "pasan", "sin", "nuevos", "en caché", "salida", "razonar", "€", "p50 s", "p90 s", "abre")
	pinta := func(name string, f *fila) {
		fmt.Fprintf(w, "%-14s %7s %4d %9d %9d %8d %8d %8.4f %6s %6s %5d\n", name, fmt.Sprintf("%d/%d", f.pasan, f.total), f.sin, f.g.Entrada-f.g.EnCache, f.g.EnCache, f.g.Salida, f.g.Razonado, f.g.Euros, pct(f.dura, 0.5), pct(f.dura, 0.9), f.abre)
	}
	var cats []string
	for c := range filas {
		cats = append(cats, c)
	}
	slices.Sort(cats)
	for _, c := range cats {
		pinta(c, filas[c])
	}
	pinta("TOTAL", todo)
	if n := len(todo.dura); n > 0 {
		media := todo.g.Euros / float64(n)
		fmt.Fprintf(w, "\n%d mensajes, %.4f € de media, %.1f peticiones cada uno. Con 20 al día: %.2f € al mes (los escenarios son más difíciles que un día normal).\n", n, media, float64(todo.g.Peticiones)/float64(n), media*20*30)
	}
	for _, inf := range list {
		if len(inf.mal) > 0 {
			n := porID[inf.e.ID]
			fmt.Fprintf(w, "\nFALLA %s (%d de %d)\n  esperado porque: %s\n  %s\n", inf.e.ID, n[0], n[1], inf.e.Porque, strings.Join(inf.mal, "\n  "))
		}
	}
	if todo.sin > 0 {
		por := "el proveedor no las ha atendido"
		if bolsa.agotada {
			por = fmt.Sprintf("se ha llegado al tope de %.2f €", bolsa.tope)
		}
		fmt.Fprintf(w, "\n%d conversaciones sin hacer: %s. No vale para comparar.\n", todo.sin, por)
	}
	for status, n := range bolsa.fallos {
		fmt.Fprintf(w, "El proveedor ha contestado %d (0: nada) %d veces.\n", status, n)
	}
}
