package leer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"homeserver/platform/app"
	"homeserver/platform/hora"
	"homeserver/platform/jobs"
	"homeserver/platform/seal"
	"homeserver/platform/textx"
)

// service es lo común a la web y a las tools de Talia: guardar, descargar,
// marcar, etiquetar y la tarea de fondo (reintentos y aviso semanal).
type service struct {
	store store
	fetch *fetcher
	log   *slog.Logger
	now   func() time.Time
	sem   chan struct{} // descargas a la vez: el móvil no da para más

	tasks           *jobs.Loop
	retries, sunday *jobs.Job

	// Etiquetas de cada persona, ya contadas: salen en todas las listas y
	// contarlas es descifrar todos sus artículos.
	mu      sync.Mutex
	tags    map[string][]tagCount
	tagsGen int // cambia al tirar lo guardado
}

func newService(env *app.Env, f *fetcher, now func() time.Time) *service {
	s := &service{store: store{db: env.DB, box: env.Box}, fetch: f, log: env.Log, now: now, sem: make(chan struct{}, 3), tags: map[string][]tagCount{}}
	// Recién arrancada, sin prisa. Los reintentos se hacen cuando le toca al siguiente
	// (At); sin ninguno, se miran una vez por semana. El aviso solo sale en domingo.
	s.retries = &jobs.Job{Name: "reintentos", Do: s.retryFailed, Every: 7 * 24 * time.Hour, Delay: roundGap, Timeout: 9 * time.Minute}
	s.sunday = &jobs.Job{Name: "aviso semanal", Do: s.weekly, From: weeklyHour * time.Hour, Delay: roundGap}
	s.tasks = jobs.New(env.Log, now, s.retries, s.sunday)
	return s
}

// madrid es la hora de las personas que usan la app: la del móvil puede ser otra.
var madrid = hora.Madrid

// clock es la hora, siempre en Madrid: de ella salen el domingo a las 10:00 y el
// «hoy» y «ayer» de las listas.
func (s *service) clock() time.Time { return s.now().In(madrid) }

const (
	maxTags   = 10
	maxTagLen = 30
)

// cleanTags limpia las etiquetas: separadas por comas, sin «#» delante, sin
// repetir (sin contar mayúsculas ni tildes) y como mucho 10.
func cleanTags(in []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range in {
		for _, t := range strings.Split(raw, ",") {
			t = strings.Join(strings.Fields(stripControl(strings.TrimLeft(strings.TrimSpace(t), "#"))), " ")
			if t == "" {
				continue
			}
			if utf8.RuneCountInString(t) > maxTagLen {
				return nil, app.Bad(fmt.Sprintf("Las etiquetas son de como mucho %d letras.", maxTagLen))
			}
			if k := seal.Fold(t); !seen[k] {
				seen[k] = true
				out = append(out, t)
			}
		}
	}
	if len(out) > maxTags {
		return nil, app.Bad(fmt.Sprintf("Como mucho %d etiquetas por artículo.", maxTags))
	}
	return out, nil
}

// mergeTags añade a las que hay las nuevas que falten.
func mergeTags(have, add []string) ([]string, bool) {
	seen := map[string]bool{}
	for _, t := range have {
		seen[seal.Fold(t)] = true
	}
	changed := false
	for _, t := range add {
		if k := seal.Fold(t); !seen[k] && len(have) < maxTags {
			seen[k] = true
			have = append(have, t)
			changed = true
		}
	}
	return have, changed
}

// save guarda un enlace y lo descarga ya. Si ya estaba, le añade las
// etiquetas nuevas, lo saca del archivo y, si su descarga había fallado, la
// vuelve a intentar. Aunque la descarga falle, el enlace queda guardado.
func (s *service) save(ctx context.Context, owner, raw string, tags []string, origin string) (article, bool, error) {
	u, err := s.fetch.cleanURL(raw)
	if err != nil {
		return article{}, false, err
	}
	if tags, err = cleanTags(tags); err != nil {
		return article{}, false, err
	}
	a, existed, err := s.store.add(ctx, owner, meta{URL: u, Tags: tags, Origin: origin}, s.clock())
	s.forgetTags(owner)
	if err != nil {
		return article{}, false, err
	}
	if !existed {
		s.download(ctx, owner, &a, true)
		return a, false, nil
	}
	if _, changed := mergeTags(a.Tags, tags); changed {
		a, err = s.store.setTags(ctx, owner, a.ID, func(have []string) []string {
			have, _ = mergeTags(have, tags)
			return have
		})
		s.forgetTags(owner)
		if err != nil {
			return a, true, err
		}
	}
	if a.Archived {
		no := false
		if err := s.store.setFlags(ctx, owner, a.ID, flags{Archived: &no, Read: &no}, s.clock()); err != nil {
			return a, true, err
		}
	}
	if a.State != stateOK {
		s.download(ctx, owner, &a, true)
	}
	a, err = s.store.get(ctx, owner, a.ID)
	return a, true, err
}

// saveLater guarda un enlace que manda otra app, con el título que ella le da, y deja
// la descarga a la tarea: quien llama no espera. Si ya estaba, solo lo saca del archivo.
func (s *service) saveLater(ctx context.Context, owner, raw, title, origin string) (existed bool, err error) {
	if ok, err := s.store.entered(ctx, owner); err != nil {
		return false, err
	} else if !ok {
		return false, errNoReader
	}
	if existed, err = s.queue(ctx, s.store, owner, raw, title, origin); err == nil && !existed {
		s.retries.Soon(0)
	}
	return existed, err
}

// queue apunta el enlace. Si es nuevo, falta despertar a la tarea que lo descarga cuando ya
// esté guardado.
func (s *service) queue(ctx context.Context, st store, owner, raw, title, origin string) (existed bool, err error) {
	u, err := s.fetch.cleanURL(raw)
	if err != nil {
		return false, err
	}
	now := s.clock()
	a, existed, err := st.insert(ctx, owner, meta{URL: u, Title: textx.Line(title, 300), Origin: origin}, now, &now)
	if err == nil && a.Archived {
		no := false
		err = st.setFlags(ctx, owner, a.ID, flags{Archived: &no, Read: &no}, now)
	}
	return existed, err
}

// pending son, de esos enlaces, los que la persona tiene guardados y sin archivar.
func (s *service) pending(ctx context.Context, st store, owner string, urls []string) ([]string, error) {
	byToken := map[int64][]string{}
	tokens := []int64{}
	for _, raw := range urls {
		if u, err := s.fetch.cleanURL(raw); err == nil {
			t := st.urlToken(u)
			byToken[t] = append(byToken[t], raw)
			tokens = append(tokens, t)
		}
	}
	found, err := st.pendingTokens(ctx, owner, tokens)
	out := []string{}
	for _, t := range found {
		out = append(out, byToken[t]...)
	}
	return out, err
}

// download descarga el artículo y guarda lo que salga, bien o mal. manual
// es cuando lo pide la persona (al guardar o con «Reintentar»): entonces
// vuelve a contar los intentos automáticos desde cero.
func (s *service) download(ctx context.Context, owner string, a *article, manual bool) {
	failed := true
	defer func() {
		// Habrá que reintentarlo. Las de la tarea ya las cuenta ella (retryFailed).
		if manual && failed {
			s.retries.Soon(0)
		}
	}()
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-ctx.Done():
		return
	}
	fctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	now := s.clock()
	var ex extracted
	p, err := s.fetch.get(fctx, a.URL)
	if err == nil {
		if final := p.URL.String(); final != a.URL {
			a.Final = final
		}
		ex, err = extract(p, now)
	}
	if ex.Title != "" && (err == nil || a.Title == "") { // si falla, vale más el que traía
		a.Title = ex.Title
	}
	var blocks []block
	if err == nil {
		a.State, a.Attempts, a.Err = stateOK, 0, ""
		a.Site, a.Author, a.Published, a.Image, a.Excerpt, a.Lang = ex.Site, ex.Author, ex.Published, ex.Image, ex.Excerpt, ex.Lang
		a.Words, a.Minutes, a.Truncated = ex.Words, ex.Minutes, ex.Truncated
		blocks = ex.Blocks
	} else {
		fe := asFetchError(err)
		if manual {
			a.Attempts = 0
		}
		a.State, a.Err = stateError, fe.msg
		a.Attempts++
		if fe.permanent {
			a.Attempts = maxAttempts
		}
		a.Words, a.Minutes, a.Truncated = 0, 0, false
		s.log.Info("descarga fallida", "motivo", fe.msg) // sin la dirección
	}
	a.Fetched = now
	if err := s.store.saveFetch(context.WithoutCancel(ctx), owner, *a, blocks, now); err != nil && !errors.Is(err, errNotFound) {
		s.log.Error("guardar descarga", "err", app.Cause(err))
		return // se ha quedado a medias
	}
	failed = a.State != stateOK
}

// retry vuelve a descargar un artículo porque lo pide la persona.
func (s *service) retry(ctx context.Context, owner string, id int64) (article, error) {
	a, err := s.store.get(ctx, owner, id)
	if err != nil {
		return a, err
	}
	s.download(ctx, owner, &a, true)
	return s.store.get(ctx, owner, id)
}

// mark cambia leído, favorito o archivado. Archivar es darlo por leído.
func (s *service) mark(ctx context.Context, owner string, id int64, f flags) (article, error) {
	return s.markIn(ctx, s.store, owner, id, f, s.clock())
}

// markIn es mark con el store de una operación y con cuándo se tocó, que pudo ser antes.
func (s *service) markIn(ctx context.Context, st store, owner string, id int64, f flags, at time.Time) (article, error) {
	if f.Archived != nil && *f.Archived && f.Read == nil {
		yes := true
		f.Read = &yes
	}
	if err := st.setFlags(ctx, owner, id, f, at); err != nil {
		return article{}, err
	}
	return st.get(ctx, owner, id)
}

// setTags cambia todas las etiquetas de un artículo.
func (s *service) setTags(ctx context.Context, owner string, id int64, tags []string) (article, error) {
	tags, err := cleanTags(tags)
	if err != nil {
		return article{}, err
	}
	a, err := s.store.setTags(ctx, owner, id, func([]string) []string { return tags })
	s.forgetTags(owner)
	return a, err
}

// delete borra un artículo.
func (s *service) delete(ctx context.Context, owner string, id int64) error {
	err := s.store.delete(ctx, owner, id)
	s.forgetTags(owner)
	return err
}

// setPrefs guarda los ajustes; si se ha encendido el aviso semanal, puede que
// toque hoy.
func (s *service) setPrefs(ctx context.Context, owner string, p prefs) error {
	err := s.store.setPrefs(ctx, owner, p)
	s.sunday.Soon(0)
	return err
}

// tagCount es una etiqueta con cuántos artículos la llevan.
type tagCount struct {
	Name string
	N    int
}

// allTags son las etiquetas de una persona, las más usadas primero.
// El resultado se guarda: no se debe modificar.
func (s *service) allTags(ctx context.Context, owner string) ([]tagCount, error) {
	s.mu.Lock()
	known, ok := s.tags[owner]
	gen := s.tagsGen
	s.mu.Unlock()
	if ok {
		return known, nil
	}
	out, err := s.countTags(ctx, owner)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if gen == s.tagsGen { // si no, algo ha cambiado mientras se leía
		s.tags[owner] = out
	}
	s.mu.Unlock()
	return out, nil
}

// forgetTags tira las etiquetas contadas de una persona, después de cambiarlas.
func (s *service) forgetTags(owner string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tags, owner)
	s.tagsGen++
}

func (s *service) countTags(ctx context.Context, owner string) ([]tagCount, error) {
	list, _, err := s.store.list(ctx, owner, filter{List: listAll})
	if err != nil {
		return nil, err
	}
	idx := map[string]int{}
	var out []tagCount
	for _, a := range list {
		for _, t := range a.Tags {
			k := seal.Fold(t)
			if i, ok := idx[k]; ok {
				out[i].N++
				continue
			}
			idx[k] = len(out)
			out = append(out, tagCount{Name: t, N: 1})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].N != out[j].N {
			return out[i].N > out[j].N
		}
		return seal.Fold(out[i].Name) < seal.Fold(out[j].Name)
	})
	return out, nil
}

// ---- Resumen de la mañana ----

// todayLines es la línea del resumen de la mañana: cuántos quedan por leer y
// uno para hoy (de los cortos, y cada día otro).
func (s *service) todayLines(ctx context.Context, owner string) ([]string, error) {
	p, err := s.store.prefs(ctx, owner)
	if err != nil || !p.Summary {
		return nil, err
	}
	list, _, err := s.store.list(ctx, owner, filter{List: listPending})
	if err != nil {
		return nil, err
	}
	var unread, short, ok []article
	for _, a := range list {
		if a.Read {
			continue
		}
		unread = append(unread, a)
		if a.State == stateOK {
			ok = append(ok, a)
			if a.Minutes <= 15 {
				short = append(short, a)
			}
		}
	}
	if len(unread) == 0 {
		return nil, nil
	}
	line := fmt.Sprintf("%d artículos pendientes", len(unread))
	if len(unread) == 1 {
		line = "1 artículo pendiente"
	}
	pick := short
	if len(pick) == 0 {
		pick = ok
	}
	if len(pick) == 0 {
		return []string{line + "."}, nil
	}
	sort.SliceStable(pick, func(i, j int) bool { return pick[i].ID < pick[j].ID })
	day := int(s.clock().Unix() / 86400)
	a := pick[day%len(pick)]
	return []string{fmt.Sprintf("%s · sugerencia: «%s» (%d min)", line, oneLine(a.title(), 90), a.Minutes)}, nil
}

// ---- Tarea de fondo ----

// roundGap es lo que pasa como poco entre dos reintentos, aunque haya un artículo que no
// se deje guardar.
const roundGap = 10 * time.Minute

// retryFailed repite las descargas que fallaron por algo pasajero y dice cuándo toca la
// siguiente.
func (s *service) retryFailed(ctx context.Context) error {
	items, err := s.store.toRetry(ctx, s.clock(), 20)
	if err != nil {
		return err
	}
	for _, it := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a := it.article
		s.download(ctx, it.Owner, &a, false)
	}
	at, err := s.store.nextRetry(ctx)
	if err != nil || at.IsZero() {
		return err
	}
	if soon := s.clock().Add(roundGap); at.Before(soon) {
		at = soon
	}
	s.retries.At(at)
	return nil
}

// weeklyHour es desde qué hora del domingo se manda el aviso semanal.
const weeklyHour = 10

// weekly manda los domingos desde las 10:00 «tienes N pendientes» a quien
// tenga puesto el aviso (por defecto, apagado) y tenga algo sin leer. Si con
// alguien no puede, da el error: no queda apuntado y se vuelve a intentar.
func (s *service) weekly(ctx context.Context) error {
	now := s.clock()
	if now.Weekday() != time.Sunday || now.Hour() < weeklyHour {
		return nil
	}
	owners, err := s.store.weeklyOwners(ctx, now)
	if err != nil {
		return err
	}
	var failed error
	for _, o := range owners {
		c, err := s.store.counts(ctx, o)
		if err == nil {
			err = s.store.addWeekly(ctx, o, weeklyText(c.Unread), now)
		}
		if err != nil {
			failed = err
		}
	}
	return failed
}

// weeklyText es el aviso con n artículos sin leer; vacío si no hay ninguno.
func weeklyText(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "📚 Tienes 1 artículo pendiente en Leer después."
	}
	return fmt.Sprintf("📚 Tienes %d artículos pendientes en Leer después.", n)
}
