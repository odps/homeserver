package noticias

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Lo que cambia en cada recogida sin decir nada nuevo (cuándo se leyó un feed,
// en qué puesto va cada noticia de una red) se lleva en memoria y solo baja a
// la base cada saveEvery: escribirlo cada media hora gastaba la memoria del
// móvil para nada. La web y los digests lo leen por encima de lo guardado, así
// que ven siempre lo último. Si la app se reinicia se pierde, y la recogida que
// hace al arrancar lo rehace.

const (
	// saveEvery: cada cuánto se escribe el estado de un feed que sigue igual, y
	// los puestos de una red. Tiene que ser bastante menos que las 6 h que mira
	// el digest en las redes.
	saveEvery = 3 * time.Hour
	// keepItems es lo que se guarda una noticia desde que se publicó.
	keepItems = 8 * 24 * time.Hour
)

// feedMem es lo que se sabe de un feed.
type feedMem struct {
	feedData
	loaded bool      // ya se ha mirado lo que había en la base
	ok     time.Time // última lectura buena
	saved  time.Time // cuándo se escribió en la base (cero: nunca)
	// Solo en los feeds por orden de la red (ranked): la lista de la última
	// lectura, cuándo fue y cuándo se guardó en la base.
	top      []feedItem
	topAt    time.Time
	topSaved time.Time
}

type memory struct {
	mu    sync.Mutex
	feeds map[int64]*feedMem
}

func (m *memory) get(key int64) (feedMem, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f, ok := m.feeds[key]; ok {
		return *f, true
	}
	return feedMem{}, false
}

// set cambia lo que se sabe de un feed. Las listas (top) no se modifican: se
// cambian por otra entera, porque quien leyó la anterior puede seguir con ella.
func (m *memory) set(key int64, change func(*feedMem)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.feeds[key]
	if !ok {
		f = &feedMem{}
		m.feeds[key] = f
	}
	change(f)
}

// keep olvida los feeds que no están en keys.
func (m *memory) keep(keys []int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.feeds {
		if !slices.Contains(keys, k) {
			delete(m.feeds, k)
		}
	}
}

// feedState es lo que se sabe de un feed: lo de memoria o, tras arrancar, lo
// guardado. Si no se puede leer cuenta como nuevo (se descarga entero).
func (s store) feedState(ctx context.Context, url string) feedMem {
	key := feedKey(s.box, url)
	f, _ := s.mem.get(key)
	if f.loaded {
		return f
	}
	var sealed []byte
	var checked, okAt *time.Time
	err := s.db.QueryRow(ctx, `SELECT sealed, checked_at, ok_at FROM feeds WHERE key = $1`, key).Scan(&sealed, &checked, &okAt)
	if err == nil {
		err = s.box.OpenJSON(sealFeedState, sealed, &f.feedData)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		f.feedData = feedData{}
		return f
	}
	f.loaded = true
	if checked != nil {
		f.saved = *checked
	}
	if okAt != nil {
		f.ok = *okAt
	}
	s.mem.set(key, func(m *feedMem) { m.feedData, m.loaded, m.ok, m.saved = f.feedData, true, f.ok, f.saved })
	return f
}

// feedChecked apunta cómo ha ido la lectura de un feed (d.Error vacío: bien).
// En la base se escribe si cambia algo que se enseña o si hace saveEvery de la
// última vez. Que lo demás (ETag…) quede atrás no importa: como mucho, tras
// reiniciar el servidor manda el feed entero en vez de «no ha cambiado».
func (s store) feedChecked(ctx context.Context, url string, d feedData, now time.Time) {
	key := feedKey(s.box, url)
	f := s.feedState(ctx, url)
	if d.Title == "" { // se conserva el último título conocido
		d.Title = f.Title
	}
	write := f.saved.IsZero() || d.Title != f.Title || d.Error != f.Error || now.Sub(f.saved) >= saveEvery ||
		d.Next.Sub(now) > saveEvery // una espera larga vale también tras reiniciar
	if d.Error == "" {
		f.ok = now
	}
	if write {
		var okAt *time.Time
		if !f.ok.IsZero() {
			okAt = &f.ok
		}
		sealed, _ := s.box.SealJSON(sealFeedState, d)
		_, err := s.db.Exec(ctx, `INSERT INTO feeds (key, sealed, checked_at, ok_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT (key) DO UPDATE SET sealed = excluded.sealed, checked_at = excluded.checked_at, ok_at = coalesce(excluded.ok_at, feeds.ok_at)`,
			key, sealed, now, okAt)
		if err == nil {
			f.saved = now
		}
	}
	s.mem.set(key, func(m *feedMem) { m.feedData, m.loaded, m.ok, m.saved = d, true, f.ok, f.saved })
}

// saveTop guarda la lista recién leída de una red, en la que la «fecha» de cada
// noticia es su puesto. Las que ya estaban solo se actualizan en la base cada
// saveEvery o cuando dejan la lista (con el puesto y la hora en que se vieron
// por última vez, que son los que valen para el digest); entre medias, el
// puesto está en memoria y itemsSince lo aplica.
func (s store) saveTop(ctx context.Context, key int64, items []feedItem, now time.Time) error {
	pos := make(map[string]int, len(items))
	top := make([]feedItem, 0, len(items))
	for _, it := range items { // un enlace repetido se queda con su último puesto
		if i, ok := pos[it.Link]; ok {
			top[i] = it
			continue
		}
		pos[it.Link] = len(top)
		top = append(top, it)
	}
	if err := s.insertNew(ctx, key, top); err != nil {
		return err
	}
	prev, _ := s.mem.get(key)
	var update []feedItem
	saved := prev.topSaved
	if now.Sub(saved) >= saveEvery {
		update, saved = slices.Clone(top), now
	}
	for _, it := range prev.top {
		if _, still := pos[it.Link]; !still {
			update = append(update, it)
		}
	}
	if len(update) > 0 {
		c := columns(update)
		if _, err := s.db.Exec(ctx, `UPDATE items i SET published = l.published, title = l.title, summary = l.summary
			FROM unnest($2::text[], $3::text[], $4::text[], $5::timestamptz[]) AS l(link, title, summary, published)
			WHERE i.feed_key = $1 AND i.link = l.link
				AND (i.published, i.title, i.summary) IS DISTINCT FROM (l.published, l.title, l.summary)`,
			key, c.links, c.titles, c.summaries, c.published); err != nil {
			return err
		}
	}
	s.mem.set(key, func(m *feedMem) { m.top, m.topAt, m.topSaved = top, now, saved })
	return nil
}

// sameTop es saveTop cuando la red no ha cambiado su lista: la misma, vista
// ahora.
func (s store) sameTop(ctx context.Context, url string, now time.Time) error {
	key := feedKey(s.box, url)
	f, _ := s.mem.get(key)
	items := slices.Clone(f.top)
	for i := range items {
		items[i].Published = items[i].Published.Add(now.Sub(f.topAt))
	}
	return s.saveTop(ctx, key, items, now)
}

// itemColumns son unas noticias por columnas, para mandarlas en una consulta.
type itemColumns struct {
	keys                              []int64
	sources, links, titles, summaries []string
	published                         []time.Time
}

func (c *itemColumns) add(key int64, items []feedItem) {
	for _, it := range items {
		c.keys = append(c.keys, key)
		c.sources = append(c.sources, it.Source)
		c.links = append(c.links, it.Link)
		c.titles = append(c.titles, it.Title)
		c.summaries = append(c.summaries, it.Summary)
		c.published = append(c.published, it.Published)
	}
}

func columns(items []feedItem) *itemColumns {
	c := &itemColumns{}
	c.add(0, items)
	return c
}
