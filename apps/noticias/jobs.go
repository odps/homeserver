package noticias

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"homeserver/platform/app"
)

// Tareas programadas: leer los feeds cada 30 minutos (de noche, solo si hace
// falta para el digest de alguien) y preparar el digest de cada cuenta a su
// hora (con el resumen del asistente, si lo quiere).

const (
	collectEvery = 30 * time.Minute
	// nightFrom y nightTo: entre estas horas de Madrid no se lee nada.
	nightFrom, nightTo = "00:30", "05:30"
	// nightLead: de noche se vuelve a leer desde este rato antes de la hora de
	// cada digest. Caben dos recogidas, por si en una falla algún feed.
	nightLead = time.Hour
	// staleAfter: con lo leído hace más de esto no se prepara un digest.
	staleAfter = collectEvery + 15*time.Minute
	// fullEvery: cada cuánto se descarga un feed entero aunque el servidor diga
	// que no ha cambiado, por si alguno contesta eso siempre.
	fullEvery = 24 * time.Hour
)

type service struct {
	store       store
	fetch       *fetcher
	log         *slog.Logger
	summarizer  func(ctx context.Context, prompt string) (string, error) // nil: sin resumen
	leer        *leerClient                                              // nil: sin «Guardar» (tests)
	redditPause time.Duration                                            // entre subforos
	mu          sync.Mutex                                               // una recogida a la vez
	once        func(name string, fn func(context.Context))              // Env.Once
	last        atomic.Int64                                             // cuándo acabó la última recogida completa (Unix)
}

func newService(env *app.Env, f *fetcher, summarizer func(context.Context, string) (string, error)) *service {
	return &service{store: newStore(env.DB, env.Box), fetch: f, log: env.Log, once: env.Once, summarizer: summarizer, redditPause: 8 * time.Second}
}

func (s *service) now() time.Time { return s.fetch.clock() }

// which es qué feeds lee una recogida.
type which int

const (
	readAll which = iota // todos (menos los que han pedido esperar)
	readDue              // los que, por su Cache-Control, pueden haber cambiado
	readNew              // los que aún no se han leído nunca
)

// collectSoon lee en segundo plano los feeds que trae un cambio de intereses.
func (s *service) collectSoon() {
	s.once("feeds de un interés", func(ctx context.Context) { s.collect(ctx, readNew) })
}

// collect lee los feeds (de 4 en 4) y guarda lo nuevo.
func (s *service) collect(ctx context.Context, w which) {
	s.mu.Lock()
	defer s.mu.Unlock()
	urls, err := s.store.feedURLs(ctx)
	if err != nil {
		s.log.Warn("feeds", "err", app.Cause(err))
		return
	}
	// Reddit limita mucho a quien no tiene cuenta: sus subforos van de uno en
	// uno y con pausa; lo demás, de 4 en 4.
	var reddit, rest []string
	for _, u := range urls {
		if strings.HasPrefix(u, redditRoot+"/") {
			reddit = append(reddit, u)
		} else {
			rest = append(rest, u)
		}
	}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, u := range rest {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			app.Safe(s.log, "recoger un feed", func() { s.collectOne(ctx, u, w) })
		}()
	}
	wg.Wait()
	asked := false
	for _, u := range reddit {
		if asked {
			select {
			case <-ctx.Done():
				return
			case <-time.After(s.redditPause):
			}
		}
		asked = s.collectOne(ctx, u, w)
	}
	if ctx.Err() != nil {
		return
	}
	if w != readNew {
		s.last.Store(s.now().Unix())
	}
	if err := s.store.prune(ctx, s.now()); err != nil {
		s.log.Warn("limpiar noticias", "err", app.Cause(err))
	}
	if err := s.store.dropOtherFeeds(ctx, urls); err != nil {
		s.log.Warn("limpiar feeds sin uso", "err", app.Cause(err))
	}
}

// feedLabel dice de qué clase es un feed sin decir cuál: las búsquedas, los
// feeds propios, los subforos y las categorías son los intereses de alguien.
// Los medios generales se leen para todos y sí se nombran.
func feedLabel(u string) string {
	if g, ok := generalByURL(u); ok {
		return g.Key
	}
	switch {
	case strings.HasPrefix(u, redditRoot+"/"):
		return "subforo"
	case strings.HasPrefix(u, googleNewsRoot+"/search"):
		return "búsqueda"
	}
	return "elegido por alguien"
}

// errBroken es que leer un feed ha entrado en pánico: lo que trae lo escribe cualquiera.
// Cuenta como uno que falla, y se siguen leyendo los demás.
var errBroken = errors.New("el feed trae algo que no se sabe leer")

// collectOne lee un feed si le toca y dice si ha preguntado al servidor.
func (s *service) collectOne(ctx context.Context, u string, w which) bool {
	st, now := s.store.feedState(ctx, u), s.now()
	// En una red hace falta la lista: si no está en memoria (la app acaba de
	// arrancar), se pide entera aunque no haya cambiado.
	noList := ranked(u) && st.topAt.IsZero()
	switch {
	case ctx.Err() != nil, w == readNew && !st.ok.IsZero(), st.Error != "" && now.Before(st.Next):
		return false
	case w == readDue && st.Error == "" && !noList && now.Add(5*time.Minute).Before(st.Next): // margen: las recogidas no son puntuales
		s.unchanged(ctx, u, now)
		return false
	}
	etag, modified := st.ETag, st.Modified
	if noList || now.Sub(st.Full) >= fullEvery {
		etag, modified = "", ""
	}
	fctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var f reading
	err := errBroken
	app.Safe(s.log, "leer un feed", func() { f, err = s.fetch.fetchIfChanged(fctx, u, etag, modified) })
	if err != nil && ctx.Err() != nil {
		return true // se ha ido quien lo pidió: del feed no dice nada
	}
	now = s.now()
	d := st.feedData
	d.Title, d.Error, d.Gone, d.Next = f.Title, "", f.Gone, time.Time{}
	if f.Wait > 0 {
		d.Next = now.Add(f.Wait)
	}
	switch {
	case err != nil:
		d.Error = feedProblem(err)
		s.log.Warn("leer feed", "feed", feedLabel(u), "motivo", d.Error)
	case f.Unchanged:
		s.unchanged(ctx, u, now)
	default:
		// El ETag solo vale si lo que lo acompañaba está guardado.
		if err := s.store.saveItems(ctx, u, s.label(u, f, now), now); err != nil {
			s.log.Warn("guardar noticias", "feed", feedLabel(u), "err", app.Cause(err))
		} else {
			d.ETag, d.Modified, d.Full = f.ETag, f.Modified, now
		}
	}
	s.store.feedChecked(ctx, u, d, now)
	return true
}

// unchanged apunta que un feed sigue igual: en una red, su lista vale ahora.
func (s *service) unchanged(ctx context.Context, u string, now time.Time) {
	if !ranked(u) {
		return
	}
	if err := s.store.sameTop(ctx, u, now); err != nil {
		s.log.Warn("guardar noticias", "feed", feedLabel(u), "err", app.Cause(err))
	}
}

// label pone a las noticias de un feed el medio que falte y, en las redes, el
// puesto como fecha.
func (s *service) label(u string, f reading, now time.Time) []feedItem {
	source := f.Title
	if g, ok := generalByURL(u); ok {
		source, _, _ = strings.Cut(g.Name, " · ") // «El País · Internacional» cuenta como El País
	}
	if strings.HasPrefix(u, redditRoot+"/r/") {
		source = "r/" + strings.SplitN(strings.TrimPrefix(u, redditRoot+"/r/"), "/", 2)[0]
	}
	for i := range f.Items {
		if f.Items[i].Source == "" {
			f.Items[i].Source = source
		}
		if ranked(u) { // el orden de la red manda: la «fecha» es la posición
			f.Items[i].Published = now.Add(-time.Duration(i) * time.Second)
		}
	}
	return f.Items
}

// prepare hace (o rehace) el digest de hoy de una cuenta.
func (s *service) prepare(ctx context.Context, user string, now time.Time) (digest, error) {
	d, err := s.store.buildDigest(ctx, user, now)
	if err != nil {
		return d, err
	}
	p, _ := s.store.prefs(ctx, user)
	if p.AISummary && s.summarizer != nil {
		if prompt := summaryPrompt(d); prompt != "" {
			sctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			text, err := s.summarizer(sctx, prompt)
			cancel()
			if err != nil {
				s.log.Warn("resumen del día", "err", app.Cause(err))
			} else {
				d.Blocks = parseBlocks(text)
			}
		}
	}
	return d, s.store.saveDigest(ctx, user, d)
}

// today devuelve el digest de hoy y, si aún no está (o no hay nada), lo prepara.
func (s *service) today(ctx context.Context, user string, now time.Time) (digest, error) {
	day := now.In(madrid).Format(time.DateOnly)
	if d, err := s.store.digest(ctx, user, day); err == nil && len(d.Sections) > 0 {
		return d, nil
	} else if err != nil && !errors.Is(err, errNotFound) {
		return d, err
	}
	return s.prepare(ctx, user, now)
}

// run recoge al arrancar y cada 30 minutos; cada 5 minutos mira a quién le
// toca su digest.
func (s *service) run(ctx context.Context) {
	s.scheduled(ctx)
	collectTick := time.NewTicker(collectEvery)
	digestTick := time.NewTicker(5 * time.Minute)
	defer collectTick.Stop()
	defer digestTick.Stop()
	for {
		s.dueDigests(ctx, s.now())
		select {
		case <-ctx.Done():
			return
		case <-collectTick.C:
			s.scheduled(ctx)
		case <-digestTick.C:
		}
	}
}

// scheduled es la recogida que toca cada media hora. De noche solo se hace si
// se acerca la hora del digest de alguien, y la última antes de un digest mira
// todos los feeds.
func (s *service) scheduled(ctx context.Context) {
	hm := s.now().In(madrid).Format("15:04")
	hours, empty, err := s.store.digestHours(ctx)
	if err != nil { // sin saber las horas, mejor leer de más
		s.log.Warn("horas de los digest", "err", app.Cause(err))
	}
	if hm >= nightFrom && hm < nightTo && err == nil && !empty && !soon(hours, hm, nightLead) {
		return
	}
	w := readDue
	if soon(hours, hm, collectEvery) {
		w = readAll
	}
	s.collect(ctx, w)
}

// soon dice si alguna de las horas (07:00) llega en ese plazo desde now.
func soon(hours []string, now string, within time.Duration) bool {
	from, err := time.Parse("15:04", now)
	if err != nil {
		return false
	}
	for _, h := range hours {
		t, err := time.Parse("15:04", h)
		if err != nil {
			continue
		}
		if t.Before(from) { // ya es la de mañana
			t = t.Add(24 * time.Hour)
		}
		if t.Sub(from) <= within {
			return true
		}
	}
	return false
}

// dueDigests prepara los digest a los que les ha llegado la hora. Si lo leído
// es viejo (la app acaba de arrancar, o se ha pasado la noche sin leer) lee
// antes los feeds.
func (s *service) dueDigests(ctx context.Context, now time.Time) {
	local := now.In(madrid)
	day, hm := local.Format(time.DateOnly), local.Format("15:04")
	times, err := s.store.digestTimes(ctx, day)
	if err != nil {
		s.log.Warn("horas de los digest", "err", app.Cause(err))
		return
	}
	fresh := false // ya se ha leído para esta tanda, haya ido bien o no
	for _, t := range times {
		// Si el de hoy se preparó a su hora o después, ya está.
		if hm < t.At || t.Created != nil && t.Created.In(madrid).Format("15:04") >= t.At {
			continue
		}
		if !fresh && now.Sub(time.Unix(s.last.Load(), 0)) > staleAfter {
			fresh = true
			s.collect(ctx, readAll)
		}
		if _, err := s.prepare(ctx, t.User, now); err != nil {
			s.log.Warn("preparar digest", "err", app.Cause(err))
		} else {
			s.log.Info("digest preparado", "dia", day)
		}
	}
}

// assistantSummarizer pide el resumen al asistente (que tiene el modelo y sus
// claves); responde solo a peticiones del propio servidor.
func assistantSummarizer(base string, sign func(*http.Request)) func(context.Context, string) (string, error) {
	client := &http.Client{Timeout: 100 * time.Second}
	return func(ctx context.Context, prompt string) (string, error) {
		body, _ := json.Marshal(map[string]string{"prompt": prompt})
		req, _ := http.NewRequestWithContext(ctx, "POST", base+"/interno/resumir", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		sign(req)
		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("el asistente no responde: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			// Solo el código: lo que cuente el asistente acaba en el log y
			// podría repetir parte de lo que se le mandó.
			return "", fmt.Errorf("asistente: respondió %d", resp.StatusCode)
		}
		var out struct{ Texto string }
		json.NewDecoder(resp.Body).Decode(&out)
		return strings.TrimSpace(out.Texto), nil
	}
}
