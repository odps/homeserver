package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"homeserver/platform/hora"
	"homeserver/platform/seal"
	"homeserver/platform/statefile"
)

// Avisos, sin IA: comprobaciones programadas. Cada aviso se guarda en la bandeja
// de su dueño (bandeja.go), sale a los navegadores y móviles donde los ha activado (push.go)
// y, si no lo ha apagado, también por Telegram con el bot del asistente. Nunca pasa
// por el chat: ni es un mensaje suyo ni lo lee el modelo. Cada tipo se
// activa y se ajusta en el panel (sección Avisos). Las condiciones que duran
// (batería, temperatura, disco, una app caída) avisan una vez al empezar y,
// las que importan, otra al terminar; no se repiten mientras duran.
//
// Configuración: ~/srv/state/avisos.json. Lo que ya se ha avisado:
// ~/srv/state/avisos-estado.json. Los avisos llevan datos personales (agenda,
// cartera, candidaturas): del historial solo se guarda la hora, el tipo y si
// llegó, y el texto de lo que falta por enviar va cifrado (alertsPending).

type alertsConfig struct {
	Enabled   bool   `json:"enabled"`
	QuietFrom string `json:"quiet_from"` // «23:00»; vacío: sin horas de silencio
	QuietTo   string `json:"quiet_to"`
	User      string `json:"user"`       // cuenta de las apps cuyos cómics se vigilan
	PublicURL string `json:"public_url"` // para enlazar a las apps desde el aviso

	Agenda struct {
		On bool `json:"on"` // recordatorios y resumen de la mañana de la app Agenda
	} `json:"agenda"`
	Cartera struct {
		On bool `json:"on"` // alertas de precios de la app Cartera
	} `json:"cartera"`
	// AppsOff son las apps de noticeApps con los avisos apagados: así una app
	// nueva llega encendida aunque la configuración sea anterior a ella.
	AppsOff  []string `json:"apps_off,omitempty"`
	Chapters struct {
		On        bool   `json:"on"`
		Favorites bool   `json:"favorites"` // solo series favoritas
		Daily     bool   `json:"daily"`     // resumen diario en vez de al momento
		DailyAt   string `json:"daily_at"`
	} `json:"chapters"`
	Deploys struct {
		Failed bool `json:"failed"`
		OK     bool `json:"ok"`
	} `json:"deploys"`
	Network struct {
		On         bool `json:"on"`
		MinMinutes int  `json:"min_minutes"`
	} `json:"network"`
	Battery struct {
		On        bool `json:"on"`
		Low       int  `json:"low"`
		High      int  `json:"high"` // 0: sin aviso
		Unplugged bool `json:"unplugged"`
	} `json:"battery"`
	Temp struct {
		On      bool    `json:"on"`
		Battery float64 `json:"battery"`
		CPU     float64 `json:"cpu"`
	} `json:"temp"`
	Apps struct {
		On      bool `json:"on"`
		Minutes int  `json:"minutes"`
	} `json:"apps"`
	Disk struct {
		On        bool    `json:"on"`
		MinFreeGB float64 `json:"min_free_gb"`
	} `json:"disk"`
	Backups struct {
		Failed bool `json:"failed"`
		PCDays int  `json:"pc_days"` // 0: sin aviso
	} `json:"backups"`
	// TelegramOff son los grupos (grupoApps, grupoServidor) que no se mandan también por
	// Telegram, para que no se mezclen allí con la conversación con el asistente. Se guarda
	// lo apagado: un fichero de antes, o una versión anterior, es que salen.
	TelegramOff []string `json:"telegram_off,omitempty"`
	Security    struct {
		On bool `json:"on"` // entradas nuevas, contraseñas y códigos (alerta_seguridad.go)
	} `json:"security"`
}

func defaultAlerts() alertsConfig {
	var c alertsConfig
	c.Enabled = true
	c.QuietFrom, c.QuietTo = "23:00", "08:00"
	c.Chapters.On, c.Chapters.DailyAt = true, "20:00"
	c.Agenda.On = true
	c.Cartera.On = true
	c.Deploys.Failed = true
	c.Network.On, c.Network.MinMinutes = true, 3
	c.Battery.On, c.Battery.Low, c.Battery.High, c.Battery.Unplugged = true, 25, 90, true
	c.Temp.On, c.Temp.Battery, c.Temp.CPU = true, 45, 80
	c.Apps.On, c.Apps.Minutes = true, 5
	c.Disk.On, c.Disk.MinFreeGB = true, 2
	c.Backups.Failed, c.Backups.PCDays = true, 3
	c.Security.On = true
	return c
}

// sentAlert es un aviso en el historial. Sin su texto, que no va al disco en
// claro.
type sentAlert struct {
	ID     string    `json:"id,omitempty"` // une un pendiente con su línea del historial
	Time   time.Time `json:"time"`
	Kind   string    `json:"kind"`
	Error  string    `json:"error,omitempty"`
	Silent bool      `json:"silent,omitempty"`
}

// What dice de qué era el aviso, para el historial del panel.
func (a sentAlert) What() string {
	switch {
	case strings.HasPrefix(a.Kind, "bateria"), a.Kind == "desenchufado":
		return "Batería"
	case strings.HasPrefix(a.Kind, "temp_"):
		return "Temperatura"
	case strings.HasPrefix(a.Kind, "copia"):
		return "Copias de seguridad"
	}
	if t := map[string]string{"despliegue": "Despliegue", claveUpdater: "Updater parado", "red": "Red", "disco": "Espacio libre", "app": "App caída o recuperada",
		"noticias": "Noticias", "agenda": "Agenda", "cartera": "Cartera", "capitulos": "Capítulos nuevos", "seguridad": "Seguridad"}[a.Kind]; t != "" {
		return t
	}
	for _, n := range noticeApps {
		if n.Name == a.Kind {
			return n.Title
		}
	}
	return a.Kind
}

// pendingAlert es un aviso por enviar, con su texto.
type pendingAlert struct {
	sentAlert
	Text string `json:"text"`
	// Para la bandeja, que lo guarda aparte: por Telegram no va.
	Ref      string `json:"-"`
	Posponer bool   `json:"-"`
}

// alertsPending es lo que hay que recordar con su texto entre rondas y
// reinicios: las apps ya lo dan por entregado y no lo repiten. Al disco va
// cifrado (alertsState.Sealed).
type alertsPending struct {
	Chapters []string       `json:"chapters,omitempty"` // capítulos para el resumen diario
	Outbox   []pendingAlert `json:"outbox,omitempty"`   // avisos que no se pudieron enviar
	Bandeja  []porGuardar   `json:"bandeja,omitempty"`  // los que aún no están en la bandeja
}

type alertsState struct {
	Init      bool                 `json:"init"`
	Active    map[string]bool      `json:"active"`     // condiciones avisadas que siguen activas
	Since     map[string]time.Time `json:"since"`      // desde cuándo falla (apps)
	DeploysAt time.Time            `json:"deploys_at"` // último evento de despliegue visto
	NetAt     time.Time            `json:"net_at"`
	// SecurityAt es el último evento de seguridad visto; cero, recién llegado de una
	// versión que no los miraba.
	SecurityAt time.Time          `json:"security_at"`
	Chapters   map[string]float32 `json:"chapters"` // serie → último capítulo avisado
	DailySent  string             `json:"daily_sent"`
	Log        []sentAlert        `json:"log"` // últimos avisos, para el panel
	Sealed     []byte             `json:"sealed,omitempty"`
	pend       alertsPending      // Sealed, descifrado
}

type alerter struct {
	mu          sync.Mutex
	configPath  string
	statePath   string
	keysPath    string // claves del asistente (token del bot e ID de su dueño)
	telegramAPI string // https://api.telegram.org (sustituible en los tests)
	http        *http.Client
	chaptersAt  time.Time
	sinGuardar  *alertsState                      // el último, si no se ha podido escribir (saveState)
	phone       func(context.Context) phoneStatus // nil: el del móvil (sustituible en los tests)
	caja        *cajaAvisos                       // la clave que cifra lo pendiente, la bandeja y las suscripciones
	bandeja     *bandeja
	push        *pushStore
	fecha       fechaFirme // solo en el repaso
}

func newAlerter(srvDir string) *alerter {
	env, state := filepath.Join(srvDir, "env"), filepath.Join(srvDir, "state")
	caja := &cajaAvisos{dir: env}
	return &alerter{
		caja:        caja,
		bandeja:     nuevaBandeja(filepath.Join(state, "bandeja.json"), caja),
		push:        nuevoPush(filepath.Join(state, "push.json"), env, caja),
		configPath:  filepath.Join(srvDir, "state", "avisos.json"),
		statePath:   filepath.Join(srvDir, "state", "avisos-estado.json"),
		keysPath:    filepath.Join(srvDir, "data", assistantApp, "claves.env"),
		telegramAPI: "https://api.telegram.org",
		http:        &http.Client{Timeout: 20 * time.Second},
	}
}

func (a *alerter) config() alertsConfig {
	c := defaultAlerts()
	if b, err := os.ReadFile(a.configPath); err == nil {
		json.Unmarshal(b, &c)
	}
	return c
}

func (a *alerter) saveConfig(c alertsConfig) error {
	return writeJSONFile(a.configPath, c)
}

// alertsSeal liga el cifrado de lo pendiente a su uso.
const alertsSeal = "gateway/avisos"

// state lee el estado. Un error es que lo pendiente no se puede descifrar: el
// resto vale. Con a.mu tomado.
func (a *alerter) state() (alertsState, error) {
	var s alertsState
	if a.sinGuardar != nil {
		s = *a.sinGuardar
	} else {
		s = a.readState()
	}
	if len(s.Sealed) == 0 {
		return s, nil
	}
	box, err := a.caja.abre()
	if err != nil {
		return s, err
	}
	// Si la clave no se ha podido abrir hasta ahora, a lo del fichero se le suma lo de mientras tanto.
	var antes alertsPending
	err = box.OpenJSON(alertsSeal, s.Sealed, &antes)
	s.pend = alertsPending{Chapters: slices.Concat(antes.Chapters, s.pend.Chapters), Outbox: slices.Concat(antes.Outbox, s.pend.Outbox),
		Bandeja: slices.Concat(antes.Bandeja, s.pend.Bandeja)}
	s.Sealed = nil
	return s, err
}

// saveState guarda el estado con lo pendiente cifrado. Si no se puede cifrar,
// se guarda sin ello: mejor perder un aviso que dejarlo escrito en claro. Con la clave sin
// poder abrirse, lo que ya estaba cifrado se deja como está. Lo que no se
// guarda sigue en memoria: con el disco lleno, partir en cada ronda del fichero de antes
// sería avisar cada minuto de lo mismo.
func (a *alerter) saveState(s alertsState) error {
	var errSeal error
	hay := len(s.pend.Chapters)+len(s.pend.Outbox)+len(s.pend.Bandeja) > 0
	if hay || len(s.Sealed) > 0 {
		var box *seal.Box
		if box, errSeal = a.caja.abre(); errSeal == nil {
			if s.Sealed = nil; hay {
				s.Sealed, errSeal = box.SealJSON(alertsSeal, s.pend)
			}
		}
	}
	err := errors.Join(errSeal, writeJSONFile(a.statePath, s))
	if a.sinGuardar = nil; err != nil {
		if errSeal == nil {
			s.Sealed = nil // lo mismo está en pend: state lo sumaría dos veces
		}
		a.sinGuardar = &s
	}
	return err
}

// cleanState reescribe al arrancar el fichero de una versión anterior, que
// guardaba los textos en claro: los del historial se van y los pendientes se
// cifran.
func (a *alerter) cleanState() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := os.Stat(a.statePath); err != nil {
		return nil // aún no hay nada
	}
	s, err := a.state()
	return errors.Join(err, a.saveState(s))
}

// readState lee el fichero sin descifrar lo pendiente.
func (a *alerter) readState() alertsState {
	var s alertsState
	if b, err := os.ReadFile(a.statePath); err == nil {
		json.Unmarshal(b, &s)
		// Fichero de una versión anterior: lo pendiente, en claro.
		var old struct {
			Pending []string       `json:"pending"`
			Outbox  []pendingAlert `json:"outbox"`
		}
		if json.Unmarshal(b, &old) == nil {
			s.pend = alertsPending{Chapters: old.Pending, Outbox: old.Outbox}
		}
	}
	if s.Active == nil {
		s.Active = map[string]bool{}
	}
	if s.Since == nil {
		s.Since = map[string]time.Time{}
	}
	return s
}

func (a *alerter) readPhone(ctx context.Context, g *gateway) phoneStatus {
	if a.phone != nil {
		return a.phone(ctx)
	}
	return g.phone(ctx)
}

// guardarFichero sustituye entero o nada un fichero de estado (cuentas, tokens, sesiones,
// ajustes, claves): vacío o a medias, tras un apagón no entraría nadie. Es una variable
// para que los tests hagan que falle.
var guardarFichero = statefile.Write

func writeJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// El estado de los avisos se guarda en cada ronda y casi nunca cambia.
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) {
		return nil
	}
	return guardarFichero(path, b)
}

// runAlerts hace una ronda cada tanto (cadaRonda); los cómics, cada 10 minutos
// (libros los mira cada 30).
func (g *gateway) runAlerts(ctx context.Context, cada time.Duration) {
	if g.alerts == nil {
		return
	}
	if err := g.alerts.cleanState(); err != nil {
		g.log.Warn("estado de los avisos", "err", err)
	}
	g.syncAssistantApps()
	tick := time.NewTicker(cada)
	defer tick.Stop()
	for {
		g.renewAssistantToken(g.clock())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if ctx.Err() != nil {
				return
			}
			// Una ronda empezada sigue aunque la pasarela se esté parando
			// (atender la espera un poco): con el contexto cancelado, todas las
			// apps parecerían caídas, y los avisos ya recogidos se perderían.
			g.checkAlerts(context.WithoutCancel(ctx), g.clock())
		}
	}
}

// checkAlerts hace una ronda de comprobaciones y envía lo que toque.
func (g *gateway) checkAlerts(ctx context.Context, now time.Time) {
	a := g.alerts
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.config()
	if c.User == "" {
		c.User = readEnvFile(a.keysPath)["APPS_USER"] // por defecto, la cuenta del asistente
	}
	s, err := a.state()
	if err != nil {
		g.log.Warn("avisos pendientes perdidos", "err", err)
	}
	var out []pendingAlert
	deApp := func(kind string, n appNotice) {
		out = append(out, pendingAlert{sentAlert{ID: randomToken(6), Time: now, Kind: kind, Silent: quiet(c, now), Error: errSinEnviar}, n.Text, n.Hecho, n.Posponer})
	}
	add := func(kind, text string) { deApp(kind, appNotice{Text: text}) }
	if !s.Init {
		// La primera vez solo se marca por dónde van los eventos: nada de
		// avisar de lo que pasó antes.
		s.Init, s.DeploysAt, s.NetAt = true, now, now
	}

	// Con los avisos apagados se sigue leyendo lo nuevo, para no soltar
	// avisos viejos al encenderlos.
	g.alertEvents(c, &s, add)
	g.alertSecurity(c, &s, add)
	if c.Enabled {
		g.alertPhone(ctx, c, &s, add)
		// A la que está caída no se le piden avisos: los guarda ella, y cada una
		// tendría la ronda esperando hasta 20 s.
		down := g.alertApps(ctx, c, &s, now, add)
		g.alertCopias(c, &s, now, add)
		g.alertUpdater(c, &s, now, add)
		// Sin la clave no hay dónde guardar lo de las apps, y ellas lo darían por entregado:
		// que lo guarden ellas hasta que se pueda abrir.
		if _, err := a.caja.abre(); err != nil {
			g.log.Error("clave de los avisos: no se recogen los de las apps", "err", err)
			for name := range g.apps {
				down[name] = true
			}
		}
		if !down["agenda"] {
			g.alertAgenda(ctx, c, deApp)
		}
		if !down["cartera"] {
			g.alertCartera(ctx, c, deApp)
		}
		for _, a := range noticeApps {
			if c.appOn(a.Name) && !down[a.Name] {
				text := linkTo(c, a.Name)
				if a.OwnLink {
					text = func(n appNotice) string { return n.Text }
				}
				g.alertApp(ctx, c, a.Name, text, deApp)
			}
		}
		if !down["libros"] && now.Sub(a.chaptersAt) >= 10*time.Minute {
			a.chaptersAt = now
			g.alertChapters(ctx, c, &s, add)
		}
		if c.Chapters.On && c.Chapters.Daily && len(s.pend.Chapters) > 0 {
			day := now.In(madrid).Format("2006-01-02")
			if s.DailySent != day && now.In(madrid).Format("15:04") >= c.Chapters.DailyAt {
				add("capitulos", "Capítulos nuevos de hoy:\n"+strings.Join(s.pend.Chapters, "\n"))
				s.pend.Chapters, s.DailySent = nil, day
			}
		}
	}
	guarda := func() {
		if err := a.saveState(s); err != nil {
			g.log.Warn("estado de los avisos", "err", err)
		}
	}
	if len(out) > 0 {
		// Antes de enviar nada: si la pasarela muere a mitad, los avisos que las
		// apps ya dan por entregados y los eventos ya leídos salen al volver.
		dueno, hayDueno := g.duenoAvisos(c.User)
		// Sin bot no hay Telegram al que esperar: con la bandeja ya ha llegado.
		sinTelegram := hayDueno && !a.hayBot()
		for _, p := range out {
			if !sinTelegram && c.porTelegram(grupoDe(p.Kind)) {
				s.pend.Outbox = append(s.pend.Outbox, p)
			} else {
				p.Error = "" // no falta nada por mandar
			}
			s.Log = append(s.Log, p.sentAlert)
			if hayDueno {
				s.pend.Bandeja = append(s.pend.Bandeja, porGuardar{dueno, g.paraBandeja(c, p)})
			}
		}
		if len(s.Log) > 30 {
			s.Log = s.Log[len(s.Log)-30:]
		}
		guarda()
	}
	g.vuelvenPospuestos(now)
	if hay := len(s.pend.Bandeja); hay > 0 {
		if s.pend.Bandeja = g.guardaEnBandeja(s.pend.Bandeja, now); len(s.pend.Bandeja) < hay {
			guarda()
		}
	}
	// El push y Telegram salen a la vez: ninguno espera a que el otro conteste.
	var push sync.WaitGroup
	push.Go(func() { g.mandaPush(ctx, now) })
	defer push.Wait()
	// Los que fallan (sin red, Telegram caído) se reintentan durante 2 horas.
	var retry []pendingAlert
	cola := s.pend.Outbox
	mudo := false
	for i, p := range cola {
		if now.Sub(p.Time) > maxReintento {
			continue
		}
		// Si uno se queda sin respuesta, los demás también: 20 segundos cada uno retrasarían
		// la ronda siguiente, y con ella el push de lo nuevo.
		err := errTelegramMudo
		if !c.porTelegram(grupoDe(p.Kind)) {
			err = nil // lo han apagado con este en la cola: ya no falta por mandar
		} else if !mudo {
			p := p // en la cola sigue entero
			p.Text = paraTelegram(p.Text)
			err = a.send(ctx, p.Text, quiet(c, now), headings(p)...)
			mudo = errors.Is(err, errTelegramMudo)
		}
		result := ""
		if err != nil {
			result = err.Error()
			if p.Error == errSinEnviar { // en los reintentos no se repite
				g.log.Warn("aviso", "tipo", p.Kind, "err", err)
			}
			p.Error = result
			retry = append(retry, p)
		}
		for j := range s.Log {
			if s.Log[j].ID == p.ID && s.Log[j].Time.Equal(p.Time) && s.Log[j].Kind == p.Kind {
				s.Log[j].Error = result
			}
		}
		if err == nil && i < len(cola)-1 {
			// Uno enviado se apunta ya, para que un corte no lo repita.
			s.pend.Outbox = append(slices.Clone(retry), cola[i+1:]...)
			guarda()
		}
	}
	s.pend.Outbox = retry
	guarda()
}

// errSinEnviar es lo que lleva un aviso apuntado hasta que se intenta enviar.
// Solo se llega a ver si la pasarela se para en medio.
const errSinEnviar = "la pasarela se paró antes de enviarlo"

// sinInstalar es como empieza el detalle de una versión que el updater ha rechazado
// sin llegar a ponerla en marcha (aplaza, en internal/updater/estado.go).
const sinInstalar = "No se ha llegado a instalar:"

// alertEvents lee los eventos nuevos del updater y de netwatch: todos los que
// haya desde el último leído, por orden.
func (g *gateway) alertEvents(c alertsConfig, s *alertsState, add func(kind, text string)) {
	var deploys []deployEvent
	for e := range lineasJSONL[deployEvent](g.deploysPath()) {
		if !e.Time.After(s.DeploysAt) {
			break
		}
		deploys = append(deploys, e)
	}
	for _, e := range slices.Backward(deploys) {
		s.DeploysAt = e.Time
		if !c.Enabled {
			continue
		}
		switch {
		case e.Event == "descartada" && c.Deploys.Failed && strings.HasPrefix(e.Detail, sinInstalar):
			add("despliegue", fmt.Sprintf("La versión %s no se ha instalado; sigue %s.\n%s", e.Tag, orDash(e.Prev), truncateRunes(strings.TrimSpace(strings.TrimPrefix(e.Detail, sinInstalar)), 300)))
		case e.Event == "descartada" && c.Deploys.Failed:
			add("despliegue", fmt.Sprintf("Despliegue fallido: la versión %s no arrancó bien y se ha vuelto a %s.\n%s", e.Tag, orDash(e.Prev), truncateRunes(e.Detail, 300)))
		case e.Event == eventoSeparada && c.Deploys.Failed:
			// Por qué, y si así tampoco va todo, lo dice el detalle.
			add("despliegue", fmt.Sprintf("La versión %s se queda con una app por proceso, que gasta más memoria.\n%s", e.Tag, truncateRunes(e.Detail, 300)))
		case e.Event == "desplegada" && c.Deploys.OK:
			add("despliegue", "Desplegada la versión "+e.Tag+".")
		}
	}

	// De la red, también lo ya leído del corte en curso: los reinicios de la wifi
	// se cuentan al recuperarla, que puede ser varias rondas después.
	var red []netEvent
	for e := range lineasJSONL[netEvent](g.netwatchPath()) {
		if !e.Time.After(s.NetAt) && e.Event == "recuperada" {
			break
		}
		red = append(red, e)
	}
	var restarts []time.Time
	leido := s.NetAt
	for _, e := range slices.Backward(red) {
		if e.Event == "wifi_reiniciada" {
			restarts = append(restarts, e.Time)
		}
		if !e.Time.After(leido) {
			continue
		}
		s.NetAt = e.Time
		if e.Event != "recuperada" {
			continue
		}
		// Solo los de este corte: si el móvil se reinicia sin red, netwatch olvida
		// el corte y sus reinicios se quedan sin «recuperada».
		secs, _ := e.Detail["corte_s"].(float64)
		inicio := e.Time.Add(-time.Duration(secs)*time.Second - 2*time.Second) // corte_s va redondeado
		n := 0
		for _, t := range restarts {
			if !t.Before(inicio) {
				n++
			}
		}
		restarts = nil
		if !c.Enabled || !c.Network.On || secs < float64(c.Network.MinMinutes*60) {
			continue
		}
		from := e.Time.Add(-time.Duration(secs) * time.Second).In(madrid)
		text := fmt.Sprintf("El servidor estuvo sin red %s (de %s a %s).", humanDuration(time.Duration(secs)*time.Second), from.Format("15:04"), e.Time.In(madrid).Format("15:04"))
		if n > 0 {
			text += fmt.Sprintf(" Se reinició la wifi %d %s.", n, plural(n, "vez", "veces"))
		}
		add("red", text)
	}
}

// alertPhone vigila batería, temperatura y disco, con margen para no avisar
// una y otra vez cuando el valor baila alrededor del umbral.
func (g *gateway) alertPhone(ctx context.Context, c alertsConfig, s *alertsState, add func(kind, text string)) {
	p := g.alerts.readPhone(ctx, g)
	cond := func(key string, on, enter, leave bool, start, end string) {
		s.cond(key, on, enter, leave, start, end, add)
	}
	if p.HasBattery {
		b := c.Battery
		cond("bateria_baja", b.On && b.Low > 0, p.BatteryPct <= b.Low, p.BatteryPct >= b.Low+5,
			fmt.Sprintf("Batería baja: %d %% (%s).", p.BatteryPct, strings.ToLower(p.BatteryStatus)), "")
		cond("bateria_alta", b.On && b.High > 0, p.BatteryPct >= b.High, p.BatteryPct <= b.High-5,
			fmt.Sprintf("La batería está al %d %%: revisa el límite de carga (Ajustes → Batería → Control de carga).", p.BatteryPct), "")
		cond("desenchufado", b.On && b.Unplugged, !p.Plugged, p.Plugged,
			fmt.Sprintf("El móvil no está cargando (batería al %d %%). ¿Se ha ido la luz o se ha soltado el cable?", p.BatteryPct),
			fmt.Sprintf("El móvil vuelve a cargar (batería al %d %%).", p.BatteryPct))
		t := c.Temp
		cond("temp_bateria", t.On && t.Battery > 0, p.BatteryTemp >= t.Battery, p.BatteryTemp <= t.Battery-3,
			fmt.Sprintf("La batería está a %.0f °C.", p.BatteryTemp), fmt.Sprintf("La batería ha bajado a %.0f °C.", p.BatteryTemp))
	}
	if p.CPUTemp > 0 {
		t := c.Temp
		cond("temp_cpu", t.On && t.CPU > 0, p.CPUTemp >= t.CPU, p.CPUTemp <= t.CPU-5,
			fmt.Sprintf("El procesador está a %.0f °C.", p.CPUTemp), fmt.Sprintf("El procesador ha bajado a %.0f °C.", p.CPUTemp))
	}
	if p.DiskFreeGB > 0 || p.DiskUsedPct > 0 {
		d := c.Disk
		cond("disco", d.On && d.MinFreeGB > 0, p.DiskFreeGB < d.MinFreeGB, p.DiskFreeGB >= d.MinFreeGB*1.2,
			fmt.Sprintf("Queda poco espacio: %.1f GB libres.", p.DiskFreeGB), "")
	}
}

// cond avisa al empezar una condición (start) y, si end no está vacío, al
// acabar; entre medias no repite.
func (s *alertsState) cond(key string, on, enter, leave bool, start, end string, add func(kind, text string)) {
	switch {
	case !on:
		delete(s.Active, key)
	case !s.Active[key] && enter:
		s.Active[key] = true
		add(key, start)
	case s.Active[key] && leave:
		delete(s.Active, key)
		if end != "" {
			add(key, end)
		}
	}
}

// alertAgenda recoge lo que la app Agenda tiene preparado para la cuenta
// elegida: los recordatorios de eventos y tareas y el resumen de la mañana
// (la hora y el contenido se ajustan en la propia app).
func (g *gateway) alertAgenda(ctx context.Context, c alertsConfig, add func(string, appNotice)) {
	if !c.Agenda.On {
		return
	}
	g.alertApp(ctx, c, "agenda", func(n appNotice) string {
		if n.Kind == "resumen" && c.PublicURL != "" {
			return n.Text + "\n\nTu agenda: " + c.PublicURL + "/agenda/"
		}
		return n.Text
	}, add)
}

// alertCartera recoge las alertas de precios que han saltado en la app
// Cartera (se crean en la propia app o con Talia), con el enlace a ella.
func (g *gateway) alertCartera(ctx context.Context, c alertsConfig, add func(string, appNotice)) {
	if !c.Cartera.On {
		return
	}
	g.alertApp(ctx, c, "cartera", func(n appNotice) string {
		if c.PublicURL != "" {
			return n.Text + "\n" + c.PublicURL + "/cartera/"
		}
		return n.Text
	}, add)
}

// Hasta dónde llega el texto de un aviso, en unidades UTF-16, que es como cuenta Telegram.
const (
	maxAviso    = 16000 // en la bandeja, donde se lee entero
	maxTelegram = 4000  // admite 4096 por mensaje
)

// recortaAviso deja de un texto lo que cabe, sin partir una línea ni dejar al final un
// título sin lo suyo. si dice que se ha quitado algo.
func recortaAviso(s string, cabe int) (corto string, si bool) {
	corte, n := -1, 0
	for i, r := range s {
		if n += utf16.RuneLen(r); n > cabe {
			corte = i
			break
		}
	}
	if corte < 0 {
		return s, false
	}
	linea := strings.LastIndexByte(s[:corte+1], '\n') // la que acaba justo ahí está entera
	if linea < corte/2 {
		// Una sola línea larguísima: mejor por una palabra que quedarse sin ella.
		if i := strings.LastIndexByte(s[:corte], ' '); i > corte/2 {
			corte = i
		}
		return strings.TrimSpace(s[:corte]), true
	}
	corto = s[:linea]
	if i := strings.LastIndex(corto, "\n\n"); i > 0 && !strings.HasPrefix(s[linea:], "\n\n") && !strings.Contains(corto[i+2:], "\n") {
		corto = corto[:i]
	}
	return strings.TrimSpace(corto), true
}

// paraTelegram recorta un aviso a lo que admite un mensaje. El enlace del final se queda.
func paraTelegram(texto string) string {
	cuerpo, enlace := texto, ""
	if i := strings.LastIndexByte(texto, '\n'); i > 0 && strings.Contains(texto[i:], "https://") && len(texto)-i < 500 {
		cuerpo = strings.TrimRight(texto[:i], "\n")
		enlace = texto[len(cuerpo):]
	}
	const resto = "\n… El resto, en Avisos."
	corto, si := recortaAviso(cuerpo, maxTelegram-len(enlace)-len(resto))
	if !si {
		return texto
	}
	return corto + resto + enlace
}

// noticeApp es una app cuyos avisos (/api/avisos) se reenvían tal cual,
// con el enlace a ella, y se encienden o apagan en Avisos. OwnLink: la app ya
// pone su enlace en el texto (Dossier, que va en su propio puerto).
type noticeApp struct {
	Name, Title, Desc string
	OwnLink           bool
}

var noticeApps = []noticeApp{
	{"gastos", "Gastos", "Cobros de suscripciones que se acercan y presupuestos superados", false},
	{"casa", "Casa", "Mantenimiento de la casa y, si lo activas en la app, el precio de la luz", false},
	{"coche", "Coche", "Mantenimiento del coche por fecha o por kilómetros", false},
	{"habitos", "Hábitos", "Recordatorios de los hábitos que aún no has hecho", false},
	{"leer", "Guardados", "Recordatorios de lo que has guardado en Noticias y no has leído, si los activas en sus ajustes", false},
	{"dossier", "Dossier", "Ofertas nuevas del agente, respuestas, entrevistas y seguimientos de candidaturas", true},
	{"series", "Series y pelis", "Episodios nuevos y estrenos de temporada de las series que sigues", false},
}

// appOn dice si los avisos de una app de noticeApps están encendidos.
func (c alertsConfig) appOn(name string) bool {
	for _, n := range c.AppsOff {
		if n == name {
			return false
		}
	}
	return true
}

// linkTo añade al aviso el enlace a la app.
func linkTo(c alertsConfig, name string) func(appNotice) string {
	return func(n appNotice) string {
		if c.PublicURL != "" {
			return n.Text + "\n" + c.PublicURL + "/" + name + "/"
		}
		return n.Text
	}
}

// appNotice es un aviso que una app tiene preparado en /api/avisos.
type appNotice struct {
	Kind string `json:"tipo"`
	Text string `json:"texto"`
	// Hecho es la referencia con la que la app lo da por hecho (daPorHecho); vacía, no se
	// puede.
	Hecho    string `json:"hecho,omitempty"`
	Posponer bool   `json:"posponer,omitempty"`
}

const maxRef = 100

// alertApp recoge los avisos pendientes de una app para la cuenta elegida
// (la app los da por entregados al devolverlos, y por eso se piden por POST: un
// GET no debe cambiar nada); text pone el texto final.
func (g *gateway) alertApp(ctx context.Context, c alertsConfig, name string, text func(appNotice) string, add func(string, appNotice)) {
	app, ok := g.apps[name]
	if !ok || c.User == "" {
		return
	}
	u, ok := g.users.get(c.User)
	if !ok || u.Disabled || !u.allows(name) { // desactivada no tiene bandeja: los guarda la app
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	method := http.MethodPost
	if app.Kind == "node" {
		method = http.MethodGet // Dossier, de otro repositorio, lo sirve por GET
	}
	req, _ := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://127.0.0.1:%d/api/avisos", app.Port), nil)
	g.firmar(req.Header, name, g.quienAvisa(c.User, u))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusMethodNotAllowed {
		// La app es de la versión anterior (un despliegue a medias, o una vuelta
		// atrás): no ha entregado nada, así que se le pide en la ronda siguiente.
		return
	}
	if resp.StatusCode != http.StatusOK {
		return
	}
	// Para la app ya están entregados: el tope es alto, y si aun así no se entienden, se dice.
	var list []appNotice
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&list); err != nil {
		g.log.Error("avisos de una app que no se entienden", "app", name)
		return
	}
	for _, n := range list {
		if corto, si := recortaAviso(n.Text, maxAviso); si {
			n.Text = corto + "\n…"
		}
		if len(n.Hecho) > maxRef {
			n.Hecho = ""
		}
		n.Text = text(n)
		add(name, n)
	}
}

// esperaHecho es lo que se espera a la app de un aviso: hay alguien mirando. Variable, por los
// tests.
var esperaHecho = 10 * time.Second

// daPorHecho dice a su app que lo de un aviso está hecho, y repetirlo no cambia nada. Da 200, 503
// si la app no contesta o 500 si ha dicho que no. Si para ella ya no existe, no queda nada por hacer.
func (g *gateway) daPorHecho(ctx context.Context, user string, u appUser, a avisoGuardado) (estado int) {
	name := appDeTipo(a.Tipo)
	app, hay := g.apps[name]
	if !hay || !u.allows(name) {
		return http.StatusOK // se le ha quitado: tampoco es ya suyo
	}
	ctx, cancel := context.WithTimeout(ctx, esperaHecho)
	defer cancel()
	b, _ := json.Marshal(map[string]string{"ref": a.Ref})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/avisos/hecho", app.Port), bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	g.firmar(req.Header, name, g.quienAvisa(user, u))
	// Sin seguir redirecciones: la página adonde lleven también contesta 200.
	c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		g.log.Warn("aviso hecho", "app", name, "err", err)
		return http.StatusServiceUnavailable
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNotFound:
		g.hoy.olvida(user, name)
		return http.StatusOK
	}
	g.log.Warn("aviso hecho", "app", name, "estado", resp.StatusCode)
	if resp.StatusCode == http.StatusServiceUnavailable { // está arrancando
		return resp.StatusCode
	}
	return http.StatusInternalServerError
}

const vuelveUna, vuelvenVarias = " vuelve a funcionar", " vuelven a funcionar"

// alertApps avisa de una app que lleva un rato sin responder, y cuando vuelve; las de una
// misma unidad que caen o vuelven a la vez, en un aviso. Devuelve las que ahora no
// funcionan. Pregunta siempre, sin la caché del panel: una app que acaba de volver no
// pierde esta ronda.
func (g *gateway) alertApps(ctx context.Context, c alertsConfig, s *alertsState, now time.Time, add func(kind, text string)) (down map[string]bool) {
	down = map[string]bool{}
	var caidas, vueltas []appStatus
	for _, st := range g.appStatusesSince(ctx, 0) {
		key := "app:" + st.Name
		down[st.Name] = !st.OK
		if st.OK || st.Off || !c.Apps.On {
			if s.Active[key] && st.OK && c.Apps.On {
				vueltas = append(vueltas, st)
			}
			delete(s.Active, key)
			delete(s.Since, key)
			continue
		}
		since, ok := s.Since[key]
		if !ok {
			s.Since[key] = now
			since = now
		}
		if !s.Active[key] && now.Sub(since) >= time.Duration(c.Apps.Minutes)*time.Minute {
			s.Active[key] = true
			caidas = append(caidas, st)
		}
	}
	// De una retirada no se vuelve a saber: que no quede como caída.
	for _, name := range g.retiradas {
		delete(s.Active, "app:"+name)
		delete(s.Since, "app:"+name)
	}
	for _, list := range g.porUnidad(caidas) {
		since := now
		for _, st := range list {
			if t := s.Since["app:"+st.Name]; t.Before(since) {
				since = t
			}
		}
		if len(list) == 1 {
			add("app", fmt.Sprintf("La app %s lleva %s sin funcionar: %s.", list[0].Name, humanDuration(now.Sub(since)), list[0].Error))
			continue
		}
		add("app", fmt.Sprintf("%d apps de la unidad %s llevan %s sin funcionar: %s.", len(list), g.nombreUnidad(list), humanDuration(now.Sub(since)), lista(nombres(list))))
	}
	for _, list := range g.porUnidad(vueltas) {
		if len(list) == 1 {
			add("app", fmt.Sprintf("La app %s"+vuelveUna+".", list[0].Name))
			continue
		}
		add("app", fmt.Sprintf("%d apps de la unidad %s"+vuelvenVarias+": %s.", len(list), g.nombreUnidad(list), lista(nombres(list))))
	}
	return down
}

// alertChapters pregunta a libros por las series que sigue la cuenta elegida.
// Una serie que aparece por primera vez solo se apunta.
func (g *gateway) alertChapters(ctx context.Context, c alertsConfig, s *alertsState, add func(kind, text string)) {
	app, ok := g.apps["libros"]
	if !ok || !c.Chapters.On || c.User == "" {
		return
	}
	u, ok := g.users.get(c.User)
	if !ok || u.Disabled || !u.allows("libros") {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://127.0.0.1:%d/api/series", app.Port), nil)
	g.firmar(req.Header, "libros", g.quienAvisa(c.User, u))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		g.log.Warn("avisos: series", "err", err)
		return
	}
	defer resp.Body.Close()
	var list []struct {
		ID           int64    `json:"id"`
		Title        string   `json:"title"`
		LatestNumber *float32 `json:"latest_number"`
		Favorite     bool     `json:"favorite"`
		Unread       int      `json:"unread"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&list) != nil {
		return
	}
	if s.Chapters == nil {
		s.Chapters = map[string]float32{}
	}
	for _, sr := range list {
		if sr.LatestNumber == nil {
			continue
		}
		key := fmt.Sprint(sr.ID)
		prev, seen := s.Chapters[key]
		s.Chapters[key] = *sr.LatestNumber
		if !seen || *sr.LatestNumber <= prev || (c.Chapters.Favorites && !sr.Favorite) {
			continue
		}
		line := fmt.Sprintf("%s: capítulo %s", sr.Title, chapterLabel(*sr.LatestNumber))
		if sr.Unread > 1 {
			line += fmt.Sprintf(" (%d sin leer)", sr.Unread)
		}
		if c.Chapters.Daily {
			s.pend.Chapters = append(s.pend.Chapters, "• "+line)
			continue
		}
		text := "Nuevo " + line
		if c.PublicURL != "" {
			text += "\n" + c.PublicURL + "/libros/#/comics/" + key
		}
		add("capitulos", text)
	}
}

func chapterLabel(n float32) string {
	if n == float32(math.Trunc(float64(n))) {
		return fmt.Sprint(int(n))
	}
	return fmt.Sprintf("%g", n)
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func orDash(s string) string {
	if s == "" {
		return "la anterior"
	}
	return s
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// quiet dice si ahora es hora de silencio (los avisos llegan sin sonido).
func quiet(c alertsConfig, now time.Time) bool {
	if c.QuietFrom == "" || c.QuietTo == "" || c.QuietFrom == c.QuietTo {
		return false
	}
	t := now.In(madrid).Format("15:04")
	if c.QuietFrom < c.QuietTo {
		return t >= c.QuietFrom && t < c.QuietTo
	}
	return t >= c.QuietFrom || t < c.QuietTo // cruza la medianoche
}

var madrid = hora.Madrid

var (
	errNoBot        = errors.New("el bot no está configurado (sección Talia)")
	errTelegramMudo = errors.New("Telegram no responde")
)

// maxReintento es hasta cuándo se vuelve a intentar mandar un aviso, por donde sea.
const maxReintento = 2 * time.Hour

// send manda el aviso con el bot del asistente a su dueño.
// tgEntity es un trozo con formato en un mensaje de Telegram: así no hace
// falta parse_mode ni escapar nada. Las posiciones van en unidades UTF-16.
type tgEntity struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
}

// headings pone en negrita los títulos del resumen de la mañana de la Agenda:
// la primera línea y cada una que va tras una línea en blanco. Los demás
// avisos (de un solo bloque) van sin formato.
func headings(al pendingAlert) []tgEntity {
	if al.Kind != "agenda" || !strings.Contains(al.Text, "\n\n") {
		return nil
	}
	var out []tgEntity
	pos, prevBlank := 0, true
	for _, line := range strings.Split(al.Text, "\n") {
		n := len(utf16.Encode([]rune(line)))
		if prevBlank && strings.TrimSpace(line) != "" && !strings.Contains(line, "://") { // el enlace a la app, sin negrita
			out = append(out, tgEntity{Type: "bold", Offset: pos, Length: n})
		}
		prevBlank = strings.TrimSpace(line) == ""
		pos += n + 1
	}
	return out
}

func (a *alerter) hayBot() bool {
	m := readEnvFile(a.keysPath)
	return m["TELEGRAM_TOKEN"] != "" && m["TELEGRAM_USER_ID"] != ""
}

func (a *alerter) send(ctx context.Context, text string, silent bool, entities ...tgEntity) error {
	m := readEnvFile(a.keysPath)
	token, chat := m["TELEGRAM_TOKEN"], m["TELEGRAM_USER_ID"]
	if token == "" || chat == "" {
		return errNoBot
	}
	msg := map[string]any{"chat_id": chat, "text": text, "disable_notification": silent,
		"link_preview_options": map[string]bool{"is_disabled": true}}
	if len(entities) > 0 {
		msg["entities"] = entities
	}
	body, _ := json.Marshal(msg)
	req, _ := http.NewRequestWithContext(ctx, "POST", a.telegramAPI+"/bot"+token+"/sendMessage", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		// El error de red lleva la URL, y la URL el token: no se muestra.
		return errTelegramMudo
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Description string `json:"description"`
		}
		json.NewDecoder(resp.Body).Decode(&e)
		return fmt.Errorf("Telegram respondió %d: %s", resp.StatusCode, e.Description)
	}
	return nil
}

// recentAlerts devuelve los últimos avisos, el más reciente primero.
func (a *alerter) recentAlerts(n int) []sentAlert {
	s := a.readState()
	out := append([]sentAlert(nil), s.Log...)
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	if len(out) > n {
		out = out[:n]
	}
	return out
}
