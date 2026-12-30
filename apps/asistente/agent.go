package asistente

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/geo"
	"homeserver/platform/hora"
)

type agent struct {
	store      store
	log        *slog.Logger
	keysPath   string
	statusPath string
	web        *webClient
	geo        *geo.Client
	voice      transcriber
	speak      speaker
	apps       *appTools
	telegramAt string // https://api.telegram.org (sustituible en los tests)
	httpClient *http.Client

	loop, once func(string, func(context.Context)) // env.Go y env.Once

	config atomic.Pointer[config]

	mu        sync.Mutex
	bot       string
	model     string
	models    []string
	tools     []tool
	toolsAt   time.Time
	problems  []string
	refreshAt time.Time               // cuándo toca volver a comprobarlo todo
	fails     int                     // comprobaciones seguidas en las que algo no ha contestado
	status    string                  // lo último escrito en statusPath, sin la hora
	statusAt  time.Time               // y cuándo
	strangers map[int64]time.Time     // a quién se le dijo ya que el bot es privado
	found     map[foundKey]foundLinks // enlaces que han dado web_buscar y las apps en cada chat

	answered map[string]string    // qué se contestó al pulsar cada confirmación (confirmar.go)
	sueltas  map[int64]*askSuelta // las enseñadas sin poder guardarlas, por su askKey

	gastando apartado // de lo que queda del mes, lo de las peticiones en marcha

	nuevo piezas // el estado del hilo, la cola y las páginas abiertas (compartido.go)
}

const (
	maxRounds     = 8  // vueltas de herramientas por mensaje
	maxRoundsHard = 12 // y de un encargo con varias partes
)

// newAgent prepara el asistente. En dir están claves.env y estado.json; conf es
// env.Config.
func newAgent(s store, log *slog.Logger, dir string, conf func(key, def string) string) *agent {
	a := &agent{store: s, log: log, keysPath: filepath.Join(dir, "claves.env"), statusPath: filepath.Join(dir, "estado.json"), web: newWebClient(false), geo: geo.New(),
		voice: newTranscriber(dir, conf), speak: newSpeaker(dir, conf),
		apps: &appTools{gateway: conf("GATEWAY_URL", "http://127.0.0.1:8100"), log: log}, telegramAt: "https://api.telegram.org",
		httpClient: &http.Client{Timeout: 90 * time.Second}, strangers: map[int64]time.Time{}, found: map[foundKey]foundLinks{}}
	cleanTemp(a.voice.tmp, log)
	a.config.Store(&config{})
	return a
}

func (a *agent) cfg() config { return *a.config.Load() }

func (a *agent) tg(c config) telegram {
	return telegram{base: a.telegramAt, token: c.TelegramToken, http: a.httpClient}
}

func (a *agent) llm(c config) llm {
	a.mu.Lock()
	model := a.model
	a.mu.Unlock()
	return llm{base: c.BaseURL, key: c.APIKey, model: model, http: a.httpClient, rechaza: &a.nuevo.rechaza}
}

// run vigila el fichero de claves y atiende Telegram mientras haya token.
func (a *agent) run(ctx context.Context) {
	loaded := time.Unix(-1, 0) // distinto de cualquier fecha: la primera vuelta siempre carga
	pollCancel := context.CancelFunc(func() {})
	defer func() { pollCancel() }()
	tick := time.NewTicker(3 * time.Second) // releer las claves que guarda el panel
	defer tick.Stop()
	statusTick := time.NewTicker(time.Minute)
	defer statusTick.Stop()
	cleanTick := time.NewTicker(time.Hour)
	defer cleanTick.Stop()
	first := true
	a.store.limpia(ctx, a.log) // mientras estuvo la versión anterior, nadie borró lo caducado
	for {
		c, mod := loadConfig(a.keysPath)
		if !mod.Equal(loaded) {
			loaded = mod
			a.config.Store(&c)
			a.log.Info("configuración cargada", "telegram", c.TelegramToken != "", "proveedor", c.Provider, "apps", strings.Join(c.Apps, ","))
			pollCancel()
			if c.AppsToken != "" {
				a.waitGateway(ctx)
			}
			a.refresh(ctx, true)
			if first {
				first = false
				a.recupera(ctx, c) // lo que se quedó a medias al parar
			}
			if c.TelegramToken != "" {
				pollCancel = a.startPoll(ctx, c)
			}
			a.writeStatus(ctx, true)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-cleanTick.C:
			a.store.limpia(ctx, a.log)
			a.recoge(ctx, a.cfg(), false)
		case <-statusTick.C:
			if a.piezas().cola.sueltos.Swap(false) {
				a.recoge(ctx, a.cfg(), false)
			}
			a.refresh(ctx, false)
			a.writeStatus(ctx, false)
		}
	}
}

// Lo que se espera a la pasarela antes de atender. En un despliegue arranca la
// última, unos segundos después que las apps.
const (
	gatewayWait  = 45 * time.Second
	gatewayRetry = 500 * time.Millisecond
)

// waitGateway espera a que la pasarela conteste algo. Las herramientas de las
// apps se leen a través de ella: sin esperarla, los primeros mensajes tras un
// despliegue se contestarían sin agenda, papeles ni lo demás.
func (a *agent) waitGateway(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, gatewayWait)
	defer cancel()
	client := &http.Client{Timeout: 3 * time.Second}
	for {
		req, err := http.NewRequestWithContext(ctx, "GET", a.apps.gateway+"/healthz", nil)
		if err != nil {
			return
		}
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			return
		}
		select {
		case <-ctx.Done():
			a.log.Warn("la pasarela no responde: sin las herramientas de las apps por ahora")
			return
		case <-time.After(gatewayRetry):
		}
	}
}

// refreshEvery es cada cuánto se vuelve a mirar qué bot, modelos y herramientas
// hay. Un cambio en las claves no espera: run lo ve en segundos.
const refreshEvery = 10 * time.Minute

// nextRefresh es la espera hasta la próxima comprobación tras fails seguidas en
// las que algo no ha contestado (la pasarela reiniciándose en un despliegue):
// al minuto, a los dos, a los cuatro… Lo que solo falta por configurar no
// cuenta: hasta que cambien las claves, la respuesta sería la misma.
func nextRefresh(fails int) time.Duration {
	if fails == 0 || fails > 4 {
		return refreshEvery
	}
	return time.Minute << (fails - 1)
}

// refresh comprueba el bot, el modelo y las herramientas: siempre con all (al
// cambiar la configuración) y, si no, cuando toca.
func (a *agent) refresh(ctx context.Context, all bool) {
	c := a.cfg()
	began := time.Now()
	a.mu.Lock()
	due := all || !began.Before(a.refreshAt)
	if all {
		a.fails = 0
	}
	a.mu.Unlock()
	if !due {
		return
	}
	failed := false
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	problems := c.problems()
	bot := ""
	if c.TelegramToken != "" {
		if me, err := a.tg(c).me(ctx); err != nil {
			problems, failed = append(problems, err.Error()), true
		} else {
			bot = me.Username
		}
	}
	model, models := c.Model, []string(nil)
	if c.BaseURL != "" && c.APIKey != "" {
		var err error
		models, err = llm{base: c.BaseURL, key: c.APIKey, http: a.httpClient}.models(ctx)
		if err != nil {
			problems, failed = append(problems, "No se pudo consultar el proveedor del modelo: "+modelErr(err)), true
		} else if model == "" {
			if model = pickModel(c.Provider, models); model == "" {
				problems = append(problems, "Elige un modelo en el panel: no hay uno recomendado para este proveedor.")
			}
		} else if !contains(models, model) {
			problems = append(problems, fmt.Sprintf("El proveedor no ofrece el modelo «%s».", model))
		}
	}
	tools := a.builtinTools()
	appTools, appProblems := a.apps.tools(ctx, c.Apps, c.AppsToken)
	tools = sortTools(append(tools, appTools...))
	problems = append(problems, appProblems...)
	failed = failed || len(appProblems) > 0
	if len(models) > 60 {
		models = models[:60]
	}
	a.mu.Lock()
	a.bot, a.model, a.models, a.tools, a.toolsAt, a.problems = bot, model, models, tools, time.Now(), problems
	if a.fails++; !failed {
		a.fails = 0
	}
	// Quien llama lo hace una vez por minuto: unos segundos de margen, para no
	// saltarse una vuelta por milésimas.
	a.refreshAt = began.Add(nextRefresh(a.fails) - 5*time.Second)
	a.mu.Unlock()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// statusEvery es cada cuánto se escribe el estado aunque no haya cambiado: el
// panel da por parado al asistente si lleva más de cinco minutos sin hacerlo.
const statusEvery = 4 * time.Minute

// writeStatus publica el estado para el panel si ha cambiado o hace un rato que
// no se escribe. force, siempre: el panel espera a uno posterior a las claves.
func (a *agent) writeStatus(ctx context.Context, force bool) {
	c := a.cfg()
	u, _ := a.store.usageToday(ctx)
	month, _ := a.store.usageMonth(ctx)
	last := a.store.lastChat(ctx)
	a.mu.Lock()
	tools := a.tools
	a.mu.Unlock()
	if !c.AllowDelete {
		tools, _ = withoutDeleting(tools)
	}
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.def.Function.Name
	}
	sort.Strings(names)
	a.mu.Lock()
	s := map[string]any{"bot": a.bot, "model": a.model, "models": a.models, "tools": names,
		"problems": a.problems, "today": u.Requests, "limit": c.DailyLimit,
		"tokens_today": u.tokens(), "tokens_limit": c.DailyTokens, "allow_delete": c.AllowDelete, "last_chat": last,
		"month_micros": month.Micros, "month_limit": c.topeMes(), "price_note": sinPrecio(a.model)}
	now := time.Now()
	same, _ := json.Marshal(s)
	skip := !force && string(same) == a.status && now.Sub(a.statusAt) < statusEvery-5*time.Second
	a.mu.Unlock()
	// Con ctx cancelado la app se está parando: ni la base, ni Telegram ni las apps
	// contestan ya, y el panel enseñaría eso hasta que vuelva a arrancar.
	if skip || ctx.Err() != nil {
		return
	}
	s["updated_at"] = now.UTC()
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := a.statusPath + ".tmp"
	err := os.WriteFile(tmp, b, 0o600)
	if err == nil {
		err = os.Rename(tmp, a.statusPath)
	}
	if err == nil {
		a.mu.Lock()
		a.status, a.statusAt = string(same), now
		a.mu.Unlock()
	}
}

func (a *agent) startPoll(ctx context.Context, c config) context.CancelFunc {
	pctx, cancel := context.WithCancel(ctx)
	// Si un mensaje la hace entrar en pánico, sigue con el siguiente: el que iba por
	// contestar ya está apuntado (setOffset).
	a.loop("telegram", func(context.Context) { a.poll(pctx, c) })
	return cancel
}

// poll recibe los mensajes de Telegram uno a uno.
func (a *agent) poll(ctx context.Context, c config) {
	tg := a.tg(c)
	offset := a.store.offset(ctx)
	backoff := time.Second
	for ctx.Err() == nil {
		ups, err := tg.updates(ctx, offset, 50*time.Second)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			a.log.Warn("telegram", "err", err)
			if errors.Is(err, errUnauthorized) {
				return // token mal: espera a que cambie la configuración
			}
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			backoff = min(backoff*2, time.Minute)
			continue
		}
		backoff = time.Second
		for _, u := range ups {
			offset = u.UpdateID + 1
			seen := sync.OnceFunc(func() { a.store.setOffset(ctx, u.UpdateID+1) })
			if m := u.Message; m != nil && m.Text != "" && m.idCliente() != "" {
				// Un texto se da por recibido cuando está guardado: si se corta antes, Telegram
				// lo manda otra vez, y si se corta después, su número dice que ya está.
				func() {
					defer seen() // también si entra en pánico: que no se quede dando vueltas en él
					a.handle(context.WithValue(ctx, guardadoKey{}, seen), tg, c, m)
				}()
				continue
			}
			seen()
			if u.Message != nil {
				a.handle(ctx, tg, c, u.Message)
			}
			if u.Callback != nil {
				a.pressed(ctx, tg, c, u.Callback)
			}
			// Ubicación en tiempo real: se actualiza sin contestar.
			if e := u.Edited; e != nil && e.Location != nil && e.Chat.Type == "private" && e.From.ID == c.TelegramUser && c.TelegramUser != 0 {
				a.gotLocation(ctx, tg, e.Chat.ID, e, true)
			}
		}
	}
}

// handle atiende un mensaje.
func (a *agent) handle(ctx context.Context, tg telegram, c config, m *tgMessage) {
	if m.Chat.Type != "private" {
		return
	}
	chat := m.Chat.ID
	if c.TelegramUser == 0 || m.From.ID != c.TelegramUser {
		a.stranger(ctx, tg, c, m)
		return
	}
	switch {
	case m.Location != nil:
		a.gotLocation(ctx, tg, chat, m, false)
		return
	case len(m.Photo) > 0 || m.Document != nil:
		a.gotFile(ctx, tg, c, m)
		return
	case m.Voice != nil || m.Audio != nil:
		a.gotVoice(ctx, tg, c, m)
		return
	}
	text := strings.TrimSpace(m.Text)
	if text == "" {
		tg.send(ctx, chat, "Entiendo texto, notas de voz, fotos, PDF y la ubicación que compartas.")
		return
	}
	reenviado := len(m.ForwardOrigin) > 0 // lo escribió otro: ni es una orden ni es de fiar
	if !reenviado {
		if id := m.idCliente(); id != "" && ordenEscribe(text) {
			// Se da por recibida antes de hacerla: si se corta en medio, que no se apunte dos veces.
			if !a.primeraVez(id) {
				return
			}
			if seen, ok := ctx.Value(guardadoKey{}).(func()); ok {
				seen()
			}
		}
		if r, ok := a.orden(ctx, c, viaTelegram, text); ok {
			if err := tg.sendAviso(ctx, chat, r); err != nil {
				a.log.Warn("enviar", "err", err)
			}
			return
		}
	}
	e := entrada{Texto: text, Dicho: m.dicho(a.ahora()), Via: viaTelegram, IDCliente: m.idCliente()}
	if reenviado {
		e.Etiqueta = etiquetaReenviado
	}
	a.atiende(ctx, tg, c, chat, e)
}

// stranger responde (una vez por hora) a quien no es el dueño, con su ID para
// poder vincularlo en el panel. No se usa el modelo ni se guarda nada.
func (a *agent) stranger(ctx context.Context, tg telegram, c config, m *tgMessage) {
	a.mu.Lock()
	last, seen := a.strangers[m.From.ID]
	if seen && time.Since(last) < time.Hour {
		a.mu.Unlock()
		return
	}
	a.strangers[m.From.ID] = time.Now()
	a.mu.Unlock()
	a.log.Info("mensaje de alguien no autorizado", "telegram_id", m.From.ID)
	msg := "Este asistente es privado."
	if c.TelegramUser == 0 {
		msg = fmt.Sprintf("Este asistente aún no tiene dueño. Tu ID de Telegram es %d: ponlo en el panel del homeserver (sección Talia) para vincularlo.", m.From.ID)
	}
	tg.send(ctx, m.Chat.ID, msg)
}

var madrid = hora.Madrid

// deleteNoteCommand atiende /borrarnota N.
func (a *agent) deleteNoteCommand(ctx context.Context, arg string) string {
	id, err := strconv.ParseInt(strings.TrimPrefix(arg, "#"), 10, 64)
	if err != nil || id <= 0 {
		return "Dime el número de la nota, que sale en /notas: /borrarnota 12"
	}
	if err := a.store.deleteNote(ctx, id); err != nil {
		return "No he podido borrar esa nota: mira su número en /notas."
	}
	return fmt.Sprintf("Nota %d borrada.", id)
}

// thousands escribe un número con puntos: 1.234.567.
func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "." + s[i:]
	}
	return s
}

// errTope es que hoy ya no se puede preguntar más al modelo.
type errTope struct{ said }

func (e errTope) Unwrap() error { return e.said }

// apartado es lo que pueden llegar a costar las peticiones en marcha. Se cuenta como gastado:
// dos a la vez no pasan las dos por el mismo hueco del mes.
type apartado struct {
	mu     sync.Mutex
	micros int64
}

// reserva es la parte de una.
type reserva struct {
	a     *agent
	queda int64
}

// aparta comprueba el día y el mes y reserva cuanto para empezar a preguntar. De todo lo que se
// le pide al modelo, nada se pide sin una. Como se mira al empezar, del tope del mes se puede
// pasar lo que cueste la última, y no más.
func (a *agent) aparta(ctx context.Context, c config, cuanto int64) (*reserva, error) {
	if err := a.overBudget(ctx, c); err != nil {
		return nil, err
	}
	g := &a.gastando
	g.mu.Lock()
	defer g.mu.Unlock()
	m, err := a.store.usageMonth(ctx)
	if err != nil {
		return nil, err
	}
	if m.Micros+g.micros >= c.topeMes() {
		return nil, errTope{said(fmt.Sprintf("he llegado al tope de %s de este mes, así que no puedo usar la IA hasta el %s. Mientras, siguen funcionando las órdenes (/ayuda, /notas, /memoria…), tus apps, los avisos y todo lo que no usa IA. El tope se cambia en Administración, Talia", euros(c.topeMes()), mesQueViene()))}
	}
	g.micros += cuanto
	return &reserva{a, cuanto}, nil
}

// mesQueViene es cuándo vuelve a haber dinero.
func mesQueViene() string {
	return "1 de " + fmtes.Month(fmtes.MonthOf(time.Now().In(madrid)).AddDate(0, 1, 0))
}

// apunta suma lo que ha costado una petición y lo da en millonésimas de euro. Si no se puede
// guardar, sigue contando como apartado.
func (r *reserva) apunta(ctx context.Context, l llm, msgs []chatMessage, tools []toolDef, u llmUsage, fallo error) int64 {
	if u.PromptTokens == 0 && perdida(fallo) {
		u.PromptTokens = pesaPeticion(msgs, tools)
	}
	cost, _ := micros(l.model, u)
	err := r.a.store.apuntaUso(context.WithoutCancel(ctx), u, cost)
	if err != nil {
		r.a.log.Error("apuntar lo gastado", "err", app.Cause(err))
	}
	g := &r.a.gastando
	g.mu.Lock()
	defer g.mu.Unlock()
	usa := min(cost, r.queda)
	r.queda -= usa
	if err != nil {
		g.micros += cost - usa
	} else {
		g.micros -= usa
	}
	return cost
}

// suelta devuelve lo que no se ha usado.
func (r *reserva) suelta() {
	g := &r.a.gastando
	g.mu.Lock()
	defer g.mu.Unlock()
	g.micros -= r.queda
	r.queda = 0
}

// avisaTope es la línea que dice, una vez al mes, que queda poco; vacía, si no toca. mes es lo
// que hay que apuntar cuando se haya dicho.
func (a *agent) avisaTope(ctx context.Context, c config) (texto, mes string) {
	m, err := a.store.usageMonth(ctx)
	if err != nil || m.Micros < c.topeMes()/5*4 {
		return "", ""
	}
	if mes = hoyMadrid()[:len("2006-01")]; a.store.avisoTope(ctx) == mes {
		return "", ""
	}
	return fmt.Sprintf("Este mes llevo gastados %s de los %s que tengo para la IA. Si se acaban, hasta el %s solo atenderé las órdenes. Se cambia en Administración, Talia.", euros(m.Micros), euros(c.topeMes()), mesQueViene()), mes
}

// overBudget dice si hoy ya no se puede preguntar más al modelo. Si no se
// puede leer el contador, tampoco se pregunta.
func (a *agent) overBudget(ctx context.Context, c config) error {
	u, err := a.store.usageToday(ctx)
	switch {
	case err != nil:
		return err
	case u.Requests >= c.DailyLimit:
		return errTope{said(fmt.Sprintf("he llegado al límite de %d peticiones de hoy (se puede cambiar en Administración, Talia); mañana sigo", c.DailyLimit))}
	case c.DailyTokens > 0 && u.tokens() >= int64(c.DailyTokens):
		return errTope{said(fmt.Sprintf("he llegado al límite de %s tokens de hoy (se puede cambiar en Administración, Talia); mañana sigo", thousands(int64(c.DailyTokens))))}
	}
	return nil
}

// nudgeNoTools es el aviso cuando dice que ha hecho algo sin herramientas.
const nudgeNoTools = "En este mensaje no has llamado a ninguna herramienta: no se ha apuntado, guardado, cambiado ni consultado nada. " +
	"Si la persona te ha pedido apuntar, guardar o cambiar algo, llama ahora a la herramienta que corresponda. " +
	"Si te pregunta por sus datos, consúltalos con las herramientas en vez de fiarte de la conversación. " +
	"Si no hacía falta ninguna herramienta, responde sin decir que has hecho nada."

// reClaim encuentra frases en las que dice haber hecho algo: «apuntado»,
// «lo guardé», «añadidos», «borré»… (el \b de Go no entiende de acentos).
var reClaim = lazyRe(`(?i)(?:^|[^\p{L}])(?:(?:apunt|anot|guard|registr|tach|borr|cambi|program|quit|cre)(?:é|ad[oa]s?)|añad(?:í|id[oa]s?)|actualic[eé]|actualizad[oa]s?|marqu[eé]|marcad[oa]s?)(?:[^\p{L}]|$)`)

// claimsAction dice si la respuesta afirma haber hecho algo.
func claimsAction(s string) bool { return reClaim().MatchString(s) }

// reToolsMark es la marca de herramientas del historial, al final del texto.
var reToolsMark = lazyRe(`\s*\[Herramientas:[^\]\n]*\]\s*$`)

// toolsMark es la marca que se guarda en el historial tras la respuesta. El
// historial solo guarda texto: sin ella, el modelo ve «apuntado» en turnos
// anteriores sin llamada a herramienta y lo copia sin apuntar nada.
func toolsMark(used []string) string {
	if len(used) == 0 {
		return ""
	}
	return "\n[Herramientas: " + strings.Join(used, ", ") + "]"
}

// stripToolsMark quita la marca si el modelo la escribe él mismo.
func stripToolsMark(s string) string {
	return strings.TrimSpace(reToolsMark().ReplaceAllString(strings.TrimSpace(s), ""))
}
