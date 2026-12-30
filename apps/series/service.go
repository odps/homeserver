package series

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/jobs"
	"homeserver/platform/ops"
	"homeserver/platform/textx"
)

type service struct {
	store store
	tv    *tvmaze
	log   *slog.Logger
	now   func() time.Time

	tasks            *jobs.Loop
	refresh, notices *jobs.Job

	reg   *ops.Registry
	cache *showCache
}

// showCache son las series ya descifradas, por id.
type showCache struct {
	mu    sync.Mutex
	shows map[int64]cachedShow
}

func newService(env *app.Env, tv *tvmaze, now func() time.Time) *service {
	s := &service{store: store{db: env.DB, box: env.Box}, tv: tv, log: env.Log, now: now, cache: &showCache{shows: map[int64]cachedShow{}}}
	s.reg = newOps(env, s)
	s.store.write = s.reg.Write
	// La puesta al día, desde las 6:00; los avisos, desde las 9:00 (o a la hora del
	// capítulo) y con lo que traiga la puesta al día.
	s.refresh = &jobs.Job{Name: "puesta al día", Do: s.daily, From: 6 * time.Hour, Timeout: 20 * time.Minute}
	s.notices = &jobs.Job{Name: "avisos", Do: func(ctx context.Context) error {
		n, err := s.checkNotices(ctx)
		if n > 0 {
			s.log.Info("series: avisos", "avisos", n)
		}
		return err
	}, From: noticeHour, Retry: noticeDelay}
	s.tasks = jobs.New(env.Log, now, s.refresh, s.notices)
	return s
}

// in es el servicio dentro de una operación: todo va por su transacción, y es siempre la hora
// en que empezó.
func (s *service) in(c *ops.Call) *service {
	svc := *s
	svc.store = store{db: c.Tx, box: s.store.box}
	svc.now = func() time.Time { return c.Now }
	return &svc
}

// wake adelanta los avisos. Dentro de una operación no hace nada, porque aún no está guardado:
// lo hace ella al acabar (c.After).
func (s *service) wake() {
	if s.store.write != nil {
		s.notices.Soon(noticeDelay)
	}
}

type cachedShow struct {
	ver int64     // versión de la fila
	d   *showData // solo lectura: la comparten todas las peticiones
}

// ---- Series descifradas, con caché ----

// showsFor da los datos de unas series, descifrando solo las que han cambiado
// desde la última vez.
func (s *service) showsFor(ctx context.Context, ids []int64) (map[int64]*showData, error) {
	out := map[int64]*showData{}
	if len(ids) == 0 {
		return out, nil
	}
	stamps, err := s.store.showStamps(ctx, ids)
	if err != nil {
		return nil, err
	}
	var stale []int64
	s.cache.mu.Lock()
	for id, st := range stamps {
		if c, ok := s.cache.shows[id]; ok && c.ver == st.Version {
			out[id] = c.d
		} else {
			stale = append(stale, id)
		}
	}
	s.cache.mu.Unlock()
	if len(stale) == 0 {
		return out, nil
	}
	got, at, err := s.store.showsData(ctx, stale)
	if err != nil {
		return nil, err
	}
	s.cache.mu.Lock()
	for id, d := range got {
		s.cache.shows[id] = cachedShow{ver: at[id], d: d}
		out[id] = d
	}
	s.cache.mu.Unlock()
	return out, nil
}

func (s *service) forget(ids []int64) {
	s.cache.mu.Lock()
	for _, id := range ids {
		delete(s.cache.shows, id)
	}
	s.cache.mu.Unlock()
}

// ---- Lo de una persona ----

// showView es una serie seguida con su progreso.
type showView struct {
	follow
	Show      *showData
	Prog      progress
	HasPoster bool
	poster    int64 // huella de la dirección del cartel: cambia con él
	watched   idSet
}

type view struct {
	shows []showView // por nombre
	now   time.Time
	today time.Time
}

func (s *service) load(ctx context.Context, owner string) (*view, error) {
	now := s.now()
	v := &view{now: now, today: fmtes.Day(now)}
	follows, err := s.store.follows(ctx, owner)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(follows))
	for _, f := range follows {
		ids = append(ids, f.ShowID)
	}
	data, err := s.showsFor(ctx, ids)
	if err != nil {
		return nil, err
	}
	posters, err := s.store.posterSources(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, f := range follows {
		d := data[f.ShowID]
		if d == nil {
			continue
		}
		w := setOf(f.Watched)
		poster, hp := posters[f.ShowID]
		v.shows = append(v.shows, showView{follow: f, Show: d, Prog: progressOf(d, w, now), HasPoster: hp, poster: poster, watched: w})
	}
	sort.SliceStable(v.shows, func(i, j int) bool {
		return strings.ToLower(v.shows[i].Show.Name) < strings.ToLower(v.shows[j].Show.Name)
	})
	return v, nil
}

func (v *view) show(id int64) (showView, bool) {
	for _, sv := range v.shows {
		if sv.ID == id {
			return sv, true
		}
	}
	return showView{}, false
}

func (v *view) byTVmaze(tvmazeID int64) (showView, bool) {
	for _, sv := range v.shows {
		if sv.Show.TVmazeID == tvmazeID {
			return sv, true
		}
	}
	return showView{}, false
}

// airing es un capítulo que sale (o ha salido) en unas fechas.
type airing struct {
	View    showView
	Episode episode
}

// week son los capítulos de las series seguidas (salvo las abandonadas) que
// salen entre from y to, en orden de emisión.
func (v *view) week(from, to time.Time) []airing {
	var out []airing
	for _, sv := range v.shows {
		if sv.State == stateAbandoned {
			continue
		}
		for _, e := range between(sv.Show, from, to) {
			out = append(out, airing{sv, e})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := airKey(out[i].Episode), airKey(out[j].Episode)
		if !a.Equal(b) {
			return a.Before(b)
		}
		return strings.ToLower(out[i].View.Show.Name) < strings.ToLower(out[j].View.Show.Name)
	})
	return out
}

// ---- Buscar y seguir ----

func (s *service) search(ctx context.Context, q string) ([]found, error) {
	q = textx.Clip(q, 80)
	if q == "" {
		return nil, app.Bad("Escribe el nombre de la serie.")
	}
	return s.tv.search(ctx, q)
}

// freshFor es lo que vale una serie guardada al seguirla (si no, se pide).
const freshFor = 12 * time.Hour

// fetchShow pide una serie a TVmaze y la guarda (con su cartel).
func (s *service) fetchShow(ctx context.Context, tvmazeID int64) (int64, *showData, error) {
	d, err := s.tv.show(ctx, tvmazeID)
	if errors.Is(err, errNoMatch) {
		return 0, nil, app.Bad("TVmaze no tiene esa serie.")
	}
	if err != nil {
		return 0, nil, err
	}
	id, err := s.store.saveShow(ctx, d, s.now())
	if err != nil {
		return 0, nil, err
	}
	s.fetchPoster(ctx, id, &d)
	return id, &d, nil
}

// fetchPoster pide el cartel si no se tiene o ha cambiado. Si falla, la
// serie sale sin él.
func (s *service) fetchPoster(ctx context.Context, showID int64, d *showData) {
	if d.Image == "" {
		return
	}
	have, err := s.store.posterSources(ctx, []int64{showID})
	if err != nil || have[showID] == s.store.posterToken(d.Image) {
		return
	}
	img, err := s.tv.poster(ctx, d.Image)
	if err != nil {
		return
	}
	if err := s.store.setPoster(ctx, showID, d.Image, img, s.now()); err != nil {
		s.log.Warn("series: guardar cartel", "err", app.Cause(err))
	}
}

// followShow sigue una serie de TVmaze (los datos se piden en el servidor, no
// se toman del navegador ni de la IA). Si ya la seguía, la devuelve (y le
// pone el estado, si se da).
func (s *service) followShow(ctx context.Context, owner string, tvmazeID int64, state string) (follow, bool, error) {
	if tvmazeID <= 0 || tvmazeID > 1e9 {
		return follow{}, false, app.Bad("Esa serie no es válida.")
	}
	if state != "" && !validState(state) {
		return follow{}, false, app.Bad("Ese estado no es válido.")
	}
	now := s.now()
	id, checked, err := s.store.showByTVmaze(ctx, tvmazeID)
	var d *showData
	switch {
	case errors.Is(err, app.ErrNotFound) || (err == nil && now.Sub(checked) > freshFor):
		id, d, err = s.fetchShow(ctx, tvmazeID)
		if err != nil {
			return follow{}, false, err
		}
	case err != nil:
		return follow{}, false, err
	default:
		got, err := s.showsFor(ctx, []int64{id})
		if err != nil {
			return follow{}, false, err
		}
		if d = got[id]; d == nil {
			return follow{}, false, app.ErrNotFound
		}
	}
	fd := followData{State: state}
	if fd.State == "" {
		fd.State = statePending
	}
	// Lo que ya se sabe al seguirla no se avisa: la vuelta ya anunciada y lo
	// que ha salido hoy antes de seguirla.
	today := fmtes.Day(now)
	for _, e := range d.Episodes {
		if e.premiere() && e.Season > 1 && e.day().After(today) {
			fd.Announced = append(fd.Announced, e.Season)
		}
		if e.day().Equal(today) && !noticeDue(e).After(now) {
			fd.Notified = append(fd.Notified, e.ID)
		}
	}
	defer s.wake()
	f, existed, err := s.store.addFollow(ctx, owner, id, fd)
	if err != nil || !existed || state == "" || f.State == state {
		return f, existed, err
	}
	f, err = s.store.updateFollow(ctx, owner, f.ID, func(f *follow) (bool, error) {
		f.State = state
		return true, nil
	})
	return f, true, err
}

// unfollow deja de seguir una serie.
func (s *service) unfollow(ctx context.Context, owner string, id int64) error {
	f, err := s.store.follow(ctx, owner, id)
	if err != nil {
		return err
	}
	if err := s.store.deleteFollow(ctx, owner, id); err != nil {
		return err
	}
	s.forget([]int64{f.ShowID})
	return nil
}

// ---- Marcar vistos y lo demás de una serie ----

// markWatched marca o desmarca capítulos (uno, hasta uno, o una temporada).
// Devuelve la serie y cuántos han cambiado.
func (s *service) markWatched(ctx context.Context, owner string, id int64, mode string, epID int64, season int, on bool) (follow, int, error) {
	return s.changeWatched(ctx, owner, id, on, func(d *showData, w idSet, now time.Time) (int, error) {
		n, ok := mark(d, w, mode, epID, season, on, now)
		if !ok {
			return 0, app.Bad("Ese capítulo no es de esta serie.")
		}
		return n, nil
	})
}

// markEpisodes deja unos capítulos como vistos o sin ver. Los que la serie no tiene no cuentan:
// TVmaze puede haberlos quitado después.
func (s *service) markEpisodes(ctx context.Context, owner string, id int64, episodes []int64, on bool) error {
	_, _, err := s.changeWatched(ctx, owner, id, on, func(d *showData, w idSet, now time.Time) (n int, _ error) {
		for _, ep := range episodes {
			changed, _ := mark(d, w, markOne, ep, 0, on, now)
			n += changed
		}
		return n, nil
	})
	return err
}

// changeWatched cambia los vistos de una serie. change dice cuántos ha cambiado.
func (s *service) changeWatched(ctx context.Context, owner string, id int64, on bool, change func(d *showData, w idSet, now time.Time) (int, error)) (follow, int, error) {
	f, err := s.store.follow(ctx, owner, id)
	if err != nil {
		return f, 0, err
	}
	got, err := s.showsFor(ctx, []int64{f.ShowID})
	if err != nil {
		return f, 0, err
	}
	d := got[f.ShowID]
	if d == nil {
		return f, 0, app.ErrNotFound
	}
	now := s.now()
	n := 0
	defer s.wake()
	f, err = s.store.updateFollow(ctx, owner, id, func(f *follow) (bool, error) {
		w := setOf(f.Watched)
		var err error
		if n, err = change(d, w, now); err != nil || n == 0 {
			return false, err
		}
		f.Watched = w.list()
		if on {
			f.State = autoState(f.State, d, w, now)
		}
		return true, nil
	})
	return f, n, err
}

// setMeta guarda el estado, la valoración y la nota de una serie.
func (s *service) setMeta(ctx context.Context, owner string, id int64, state string, rating int, note string) (follow, error) {
	if !validState(state) {
		return follow{}, app.Bad("Ese estado no es válido.")
	}
	if rating < 0 || rating > 5 {
		return follow{}, app.Bad("La valoración va de 1 a 5.")
	}
	defer s.wake()
	return s.store.updateFollow(ctx, owner, id, func(f *follow) (bool, error) {
		f.State, f.Rating, f.Note = state, rating, textx.Clip(note, 300)
		return true, nil
	})
}

// ---- Pelis y juegos ----

// itemInput es una peli o un juego tal como llega de la web o de Talia.
type itemInput struct {
	Title, Platform, State, Day, Note, Origin string
	Year, Rating                              int
}

func validKind(k string) bool { return k == kindFilm || k == kindGame }

// buildItem valida una peli o un juego.
func (s *service) buildItem(in itemInput) (itemData, error) {
	today := fmtes.Day(s.now())
	d := itemData{Title: textx.Clip(in.Title, 120), Year: in.Year, Platform: textx.Clip(in.Platform, 40), State: in.State, Rating: in.Rating,
		Note: textx.Clip(in.Note, 300), Source: "manual", Origin: in.Origin}
	switch {
	case d.Title == "":
		return d, app.Bad("Falta el título.")
	case d.Year != 0 && (d.Year < 1870 || d.Year > today.Year()+5):
		return d, app.Bad("Ese año no es válido.")
	case d.Rating < 0 || d.Rating > 5:
		return d, app.Bad("La valoración va de 1 a 5.")
	}
	if d.State == "" {
		d.State = statePending
	}
	if !validState(d.State) {
		return d, app.Bad("Ese estado no es válido.")
	}
	if t := strings.TrimSpace(in.Day); t != "" {
		day, err := fmtes.ParseDay(t)
		switch {
		case err != nil:
			return d, app.Bad("La fecha va como 2026-11-09.")
		case day.After(today):
			return d, app.Bad("La fecha no puede ser futura.")
		case day.Year() < 1900:
			return d, app.Bad("Esa fecha es demasiado antigua.")
		}
		d.Day = fmtes.ISODay(day)
	} else if d.State == stateDone {
		d.Day = fmtes.ISODay(today)
	}
	return d, nil
}

// addItem apunta una peli o un juego. Si ya estaba (mismo título y, si se
// da, año), lo pone al día con lo que venga.
func (s *service) addItem(ctx context.Context, owner, kind string, in itemInput, merge bool) (item, bool, error) {
	if !validKind(kind) {
		return item{}, false, app.Bad("Tipo no válido.")
	}
	d, err := s.buildItem(in)
	if err != nil {
		return item{}, false, err
	}
	if merge {
		list, err := s.store.items(ctx, owner, kind)
		if err != nil {
			return item{}, false, err
		}
		for _, it := range list {
			if sameTitle(it.Title, d.Title) && (in.Year == 0 || it.Year == 0 || it.Year == in.Year) {
				it.Title = d.Title
				if in.Year != 0 {
					it.Year = in.Year
				}
				if in.Platform != "" {
					it.Platform = d.Platform
				}
				if in.State != "" {
					it.State = d.State
					if d.State == stateDone && it.Day == "" {
						it.Day = d.Day
					}
				}
				if in.Rating != 0 {
					it.Rating = d.Rating
				}
				if strings.TrimSpace(in.Day) != "" {
					it.Day = d.Day
				}
				if in.Note != "" {
					it.Note = d.Note
				}
				return it, true, s.store.updateItem(ctx, owner, it)
			}
		}
	}
	id, err := s.store.addItem(ctx, owner, kind, d)
	return item{ID: id, Kind: kind, Created: s.now(), itemData: d}, false, err
}

func (s *service) updateItem(ctx context.Context, owner string, id int64, in itemInput) (item, error) {
	old, err := s.store.item(ctx, owner, id)
	if err != nil {
		return old, err
	}
	in.Origin = old.Origin
	d, err := s.buildItem(in)
	if err != nil {
		return old, err
	}
	d.Source, d.SourceID = old.Source, old.SourceID
	old.itemData = d
	return old, s.store.updateItem(ctx, owner, old)
}

// sortItems: primero lo que está en curso, luego lo pendiente, y lo
// terminado por fecha (lo último primero).
func sortItems(list []item) {
	rank := map[string]int{stateWatching: 0, statePending: 1, statePaused: 2, stateDone: 3, stateAbandoned: 4}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if rank[a.State] != rank[b.State] {
			return rank[a.State] < rank[b.State]
		}
		if a.Day != b.Day {
			return a.Day > b.Day
		}
		return a.ID > b.ID
	})
}

// ---- Resumen de la mañana ----

// todayLines son las líneas para el resumen de la mañana de la Agenda: los
// capítulos de las series seguidas que salen hoy. Sin ninguno, ninguna.
func (s *service) todayLines(ctx context.Context, owner string) ([]string, error) {
	v, err := s.load(ctx, owner)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, a := range v.week(v.today, v.today) {
		lines = append(lines, airingLine(a))
		if len(lines) == 10 {
			break
		}
	}
	return lines, nil
}

// airingLine es «Serie 3x01 «Título», 21:00 · estreno de la temporada 3».
func airingLine(a airing) string {
	e := a.Episode
	s := a.View.Show.Name + " " + epCode(e)
	if e.Name != "" {
		s += " «" + e.Name + "»"
	}
	if e.hasTime() {
		s += ", " + e.At.In(madrid).Format("15:04")
	}
	if p := premiereNote(e); p != "" {
		s += " · " + p
	}
	return s
}

func premiereNote(e episode) string {
	switch {
	case e.premiere() && e.Season == 1:
		return "estreno de la serie"
	case e.premiere():
		return "estreno de la temporada " + strconv.Itoa(e.Season)
	}
	return ""
}

// ---- Tarea de fondo ----

const (
	noticeHour   = 9 * time.Hour      // los avisos de capítulos, desde las 9:00 (o a su hora)
	noticeDelay  = 5 * time.Minute    // tras cambiar algo de una serie, o si algo falla
	recheckAfter = 6 * 24 * time.Hour // aunque TVmaze no diga que ha cambiado
	keepNotified = 200
)

// daily es la puesta al día. Si TVmaze no responde, se sigue cuando se le pueda volver a
// pedir.
func (s *service) daily(ctx context.Context) error {
	err := s.updateShows(ctx)
	s.notices.Soon(0) // puede haber fechas nuevas
	if errors.Is(err, errSourceWait) {
		at := s.now().Add(time.Minute)
		if until := s.tv.waitUntil(); until.After(at) {
			at = until
		}
		s.refresh.At(at)
		return nil
	}
	return err
}

// updateShows vuelve a pedir a TVmaze las series seguidas que han cambiado (según
// /updates/shows) o que llevan días sin mirarse, completa los carteles que
// falten y borra las que ya no sigue nadie.
func (s *service) updateShows(ctx context.Context) error {
	gone, err := s.store.gcShows(ctx)
	if err != nil {
		return err
	}
	s.forget(gone)
	stamps, err := s.store.showStamps(ctx, nil)
	if err != nil || len(stamps) == 0 {
		return err
	}
	ids := make([]int64, 0, len(stamps))
	for id := range stamps {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	data, err := s.showsFor(ctx, ids)
	if err != nil {
		return err
	}
	upd, uerr := s.tv.updates(ctx, "week")
	if errors.Is(uerr, errSourceWait) {
		return uerr
	}
	now := s.now()
	for _, id := range ids {
		d, st := data[id], stamps[id]
		if d == nil {
			continue
		}
		need := now.Sub(st.Checked) >= recheckAfter
		if uerr == nil {
			need = need || upd[d.TVmazeID] > d.Updated
		} else {
			need = need || now.Sub(st.Checked) >= 20*time.Hour
		}
		if !need {
			s.fetchPoster(ctx, id, d) // solo pide si falta o ha cambiado
			continue
		}
		nd, err := s.tv.show(ctx, d.TVmazeID)
		switch {
		case errors.Is(err, errNoMatch):
			s.store.touchShow(ctx, id, now) // TVmaze ya no la tiene: se queda lo que había
			continue
		case errors.Is(err, errSourceWait):
			return err
		case err != nil:
			continue
		}
		if _, err := s.store.saveShow(ctx, nd, now); err != nil {
			return err
		}
		s.fetchPoster(ctx, id, &nd)
	}
	return nil
}

// checkNotices prepara los avisos de todas las personas: el capítulo de hoy
// de cada serie seguida (una vez, a partir de las 9:00 o a su hora si es más
// tarde) y la vuelta de una serie cuando se anuncia la fecha de su nueva
// temporada. Al acabar dice cuándo sale el siguiente capítulo de hoy.
func (s *service) checkNotices(ctx context.Context) (int, error) {
	now := s.now()
	var next time.Time
	all, err := s.store.allFollows(ctx)
	if err != nil {
		return 0, err
	}
	ids := make([]int64, 0, len(all))
	for _, f := range all {
		ids = append(ids, f.ShowID)
	}
	data, err := s.showsFor(ctx, ids)
	if err != nil {
		return 0, err
	}
	sent := 0
	var fails []error
	for _, f := range all {
		d := data[f.ShowID]
		if d == nil {
			continue
		}
		if at := f.nextNotice(d, now); !at.IsZero() && (next.IsZero() || at.Before(next)) {
			next = at
		}
		// Casi siempre no hay nada: se mira sin bloquear la fila.
		probe := f
		probe.Notified, probe.Announced = append([]int64(nil), f.Notified...), append([]int(nil), f.Announced...)
		if len(dueNotices(&probe, d, now)) == 0 {
			continue
		}
		// Apuntar que se ha avisado y dejar los avisos, a la vez: o las dos cosas o ninguna.
		var texts []string
		err := s.store.change(ctx, f.Owner, func(st store) error {
			_, err := st.updateFollow(ctx, f.Owner, f.ID, func(f *follow) (bool, error) {
				texts = dueNotices(f, d, now)
				return len(texts) > 0, nil
			})
			for _, t := range texts {
				if err == nil {
					err = st.addNotice(ctx, f.Owner, t, now)
				}
			}
			return err
		})
		if errors.Is(err, app.ErrNotFound) {
			continue // la ha dejado de seguir mientras tanto
		}
		if err != nil {
			fails = append(fails, err) // y se repite: que no deje a los demás sin lo suyo
			continue
		}
		sent += len(texts)
	}
	s.notices.At(next)
	return sent, errors.Join(fails...)
}

// nextNotice es cuándo se avisará del siguiente capítulo de hoy; cero, ninguno.
// Lo de otros días y las vueltas anunciadas salen en la revisión de las 9:00 o
// tras la puesta al día.
func (f follow) nextNotice(d *showData, now time.Time) time.Time {
	var next time.Time
	if f.State == stateAbandoned {
		return next
	}
	today := fmtes.Day(now)
	notified, watched := setOf(f.Notified), setOf(f.Watched)
	for _, e := range d.Episodes {
		if !e.day().Equal(today) || notified[e.ID] || watched[e.ID] {
			continue
		}
		if at := noticeDue(e); at.After(now) && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	return next
}

// dueNotices son los avisos que tocan ahora de una serie seguida (y los
// apunta en f para no repetirlos): el capítulo de hoy que no ha visto y la
// vuelta anunciada de una temporada. Las abandonadas, nada.
func dueNotices(f *follow, d *showData, now time.Time) []string {
	if f.State == stateAbandoned {
		return nil
	}
	today := fmtes.Day(now)
	var texts []string
	notified, watched := setOf(f.Notified), setOf(f.Watched)
	announced := map[int]bool{}
	for _, n := range f.Announced {
		announced[n] = true
	}
	for _, e := range d.Episodes {
		day := e.day()
		switch {
		case day.Equal(today) && !notified[e.ID] && !watched[e.ID]:
			if now.Before(noticeDue(e)) {
				continue
			}
			texts = append(texts, airingNotice(d, e))
			f.Notified = append(f.Notified, e.ID)
			notified[e.ID] = true
		case e.premiere() && e.Season > 1 && day.After(today) && !announced[e.Season]:
			texts = append(texts, "📅 «"+d.Name+"» vuelve el "+longDay(day)+" con la temporada "+strconv.Itoa(e.Season)+".")
			f.Announced = append(f.Announced, e.Season)
			announced[e.Season] = true
		}
	}
	if len(f.Notified) > keepNotified {
		f.Notified = f.Notified[len(f.Notified)-keepNotified:]
	}
	return texts
}

// noticeDue es cuándo se avisa de un capítulo: a las 9:00 de su día o a su
// hora, si es más tarde.
func noticeDue(e episode) time.Time {
	due := jobs.Hour(e.day(), noticeHour)
	if e.hasTime() && e.At.After(due) {
		return e.At
	}
	return due
}

// airingNotice es el texto del aviso de un capítulo que sale hoy.
func airingNotice(d *showData, e episode) string {
	title := ""
	if e.Name != "" {
		title = " «" + e.Name + "»"
	}
	at := ""
	if e.hasTime() {
		at = " a las " + e.At.In(madrid).Format("15:04")
	}
	switch {
	case e.premiere() && e.Season == 1:
		return "🎬 Hoy se estrena «" + d.Name + "»" + at + ": " + epCode(e) + title + "."
	case e.premiere():
		return "🎬 Vuelve «" + d.Name + "»: hoy" + at + " empieza la temporada " + strconv.Itoa(e.Season) + " (" + epCode(e) + title + ")."
	case e.hasTime():
		return "📺 Ya ha salido el " + epCode(e) + " de «" + d.Name + "»" + title + " (hoy" + at + ")."
	}
	return "📺 Hoy sale el " + epCode(e) + " de «" + d.Name + "»" + title + "."
}
