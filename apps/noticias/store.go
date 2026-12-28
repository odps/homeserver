package noticias

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"homeserver/platform/app"
	"homeserver/platform/seal"
)

// conn es el pool o la transacción de una operación.
type conn interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// store guarda las noticias recogidas (públicas, en claro) y lo de cada
// persona. Sus intereses, feeds propios y digests van cifrados
// (platform/seal): de los nombres y direcciones solo queda una huella para no
// repetirlos.
type store struct {
	db  conn
	box *seal.Box
	mem *memory
}

func newStore(db conn, box *seal.Box) store {
	return store{db: db, box: box, mem: &memory{feeds: map[int64]*feedMem{}}}
}

const (
	errNotFound    = app.Bad("no encontrado")
	errTopicExists = app.Bad("ya tienes un interés con ese nombre")
)

type item struct {
	ID        int64     `json:"id"`
	Feed      string    `json:"-"`
	Source    string    `json:"fuente"`
	Link      string    `json:"enlace"`
	Title     string    `json:"titulo"`
	Summary   string    `json:"extracto,omitempty"`
	Published time.Time `json:"publicada"`
}

// maxLink es lo que admite el índice de PostgreSQL para un enlace (2704 bytes
// menos lo que ocupa el resto de la entrada).
const maxLink = 2600

// saveItems guarda las noticias nuevas de un feed. Las que prune borraría al
// acabar ni entran: los feeds lentos traen decenas de hace meses, que se
// insertaban y se borraban en cada recogida.
func (s store) saveItems(ctx context.Context, feed string, items []feedItem, now time.Time) error {
	fresh := make([]feedItem, 0, len(items))
	for _, it := range items {
		// Van todas en una consulta: una imposible de guardar no puede dejar
		// fuera a las demás.
		if it.Published.Before(now.Add(-keepItems)) || len(it.Link) > maxLink || strings.ContainsRune(it.Source+it.Link+it.Title+it.Summary, 0) {
			continue
		}
		fresh = append(fresh, it)
	}
	key := feedKey(s.box, feed)
	if ranked(feed) {
		return s.saveTop(ctx, key, fresh, now)
	}
	return s.insertNew(ctx, key, fresh)
}

// insertNew añade de una vez las noticias que no estaban. Las que ya están ni
// se intentan (NOT EXISTS): cada intento gastaba un número de la secuencia, que
// también se escribe.
func (s store) insertNew(ctx context.Context, key int64, items []feedItem) error {
	if len(items) == 0 {
		return nil
	}
	c := columns(items)
	_, err := s.db.Exec(ctx, `INSERT INTO items (feed_key, source, link, title, summary, published)
		SELECT $1, l.source, l.link, l.title, l.summary, l.published
		FROM unnest($2::text[], $3::text[], $4::text[], $5::text[], $6::timestamptz[]) WITH ORDINALITY AS l(source, link, title, summary, published, n)
		WHERE NOT EXISTS (SELECT 1 FROM items i WHERE i.feed_key = $1 AND i.link = l.link)
		ORDER BY l.n ON CONFLICT (feed_key, link) DO NOTHING`,
		key, c.sources, c.links, c.titles, c.summaries, c.published)
	return err
}

type feedState struct {
	Title string
	OKAt  *time.Time
	Error string
	Gone  int // 404 o 410: se prueba una vez al día
}

// feedStates es el estado de los feeds pedidos, por URL (en la base solo
// están sus huellas).
func (s store) feedStates(ctx context.Context, urls []string) (map[string]feedState, error) {
	byKey := make(map[int64]string, len(urls))
	keys := make([]int64, 0, len(urls))
	for _, u := range urls {
		k := feedKey(s.box, u)
		byKey[k] = u
		keys = append(keys, k)
	}
	rows, err := s.db.Query(ctx, `SELECT key, sealed, ok_at FROM feeds WHERE key = ANY($1)`, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]feedState{}
	for rows.Next() {
		var k int64
		var sealed []byte
		var f feedState
		if err := rows.Scan(&k, &sealed, &f.OKAt); err != nil {
			return nil, err
		}
		var d feedData
		if err := s.box.OpenJSON(sealFeedState, sealed, &d); err != nil {
			return nil, err
		}
		f.Title, f.Error, f.Gone = d.Title, d.Error, d.Gone
		if m, _ := s.mem.get(k); m.loaded { // más reciente que lo guardado
			f.Title, f.Error, f.Gone = m.Title, m.Error, m.Gone
			if !m.ok.IsZero() {
				f.OKAt = &m.ok
			}
		}
		out[byKey[k]] = f
	}
	return out, rows.Err()
}

// dropOtherFeeds borra el estado y las noticias de los feeds que ya no lee
// nadie (intereses y feeds propios quitados): no se guarda lo que no hace falta.
func (s store) dropOtherFeeds(ctx context.Context, urls []string) error {
	keys := make([]int64, 0, len(urls))
	for _, u := range urls {
		keys = append(keys, feedKey(s.box, u))
	}
	// Las dos cosas a la vez: si quedase el estado de un feed sin sus noticias,
	// su ETag haría que el servidor contestase «no ha cambiado» y no volverían.
	if _, err := s.db.Exec(ctx, `WITH gone AS (DELETE FROM feeds WHERE key <> ALL($1))
		DELETE FROM items WHERE feed_key <> ALL($1)`, keys); err != nil {
		return err
	}
	s.mem.keep(keys)
	return nil
}

func (s store) prune(ctx context.Context, now time.Time) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM items WHERE published < $1`, now.Add(-keepItems)); err != nil {
		return err
	}
	first := startOfDay(now).AddDate(0, 0, -keepDays)
	if _, err := s.db.Exec(ctx, `DELETE FROM reads WHERE read_at < $1`, first); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM digests WHERE day < $1::date`, first.Format(time.DateOnly))
	return err
}

// feedURLs son todos los feeds que hay que leer: los medios generales y los
// de los intereses y feeds propios de todas las cuentas.
func (s store) feedURLs(ctx context.Context) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	add := func(u string) {
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	for _, g := range generalSources {
		add(g.URL)
	}
	// Categorías y fuentes de redes que tenga activadas alguien, y sus subforos.
	var keys, subs []string
	if err := s.db.QueryRow(ctx, `SELECT coalesce(array_agg(DISTINCT p), '{}') FROM prefs, unnest(presets) p`).Scan(&keys); err != nil {
		return nil, err
	}
	for _, k := range keys {
		if p, ok := presetByKey(k); ok {
			for _, f := range p.Feeds() {
				add(f)
			}
		}
	}
	if err := s.db.QueryRow(ctx, `SELECT coalesce(array_agg(DISTINCT lower(r)), '{}') FROM prefs, unnest(reddit) r`).Scan(&subs); err != nil {
		return nil, err
	}
	for _, r := range subs {
		add(redditFeedURL(r))
	}
	// Búsquedas y feeds propios van cifrados: se descifran todos y add quita
	// los repetidos.
	rows, _ := s.db.Query(ctx, `SELECT sealed FROM topics ORDER BY id`)
	sealed, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return nil, err
	}
	for _, b := range sealed {
		t, err := s.openTopic(b)
		if err != nil {
			return nil, err
		}
		if t.Query != "" {
			add(topicFeedURL(t.Query))
		}
	}
	rows, _ = s.db.Query(ctx, `SELECT sealed FROM own_feeds ORDER BY id`)
	if sealed, err = pgx.CollectRows(rows, pgx.RowTo[[]byte]); err != nil {
		return nil, err
	}
	for _, b := range sealed {
		u, err := s.box.OpenString(sealFeed, b)
		if err != nil {
			return nil, err
		}
		add(u)
	}
	return out, nil
}

// itemsSince son las noticias de unos feeds desde un momento, de más a menos
// reciente. De las listas de las redes manda la última lectura (en memoria), no
// lo guardado.
func (s store) itemsSince(ctx context.Context, feeds []string, since time.Time) ([]item, error) {
	byKey := make(map[int64]string, len(feeds))
	keys := make([]int64, 0, len(feeds))
	var top itemColumns
	for _, u := range feeds {
		k := feedKey(s.box, u)
		if _, dup := byKey[k]; !dup {
			if m, ok := s.mem.get(k); ok {
				top.add(k, m.top)
			}
		}
		byKey[k] = u
		keys = append(keys, k)
	}
	rows, err := s.db.Query(ctx, `SELECT i.id, i.feed_key, i.source, i.link, coalesce(l.title, i.title), coalesce(l.summary, i.summary),
			coalesce(l.published, i.published)
		FROM items i LEFT JOIN unnest($3::bigint[], $4::text[], $5::text[], $6::text[], $7::timestamptz[]) AS l(feed_key, link, title, summary, published)
			ON l.feed_key = i.feed_key AND l.link = i.link
		WHERE i.feed_key = ANY($1) AND coalesce(l.published, i.published) >= $2
		ORDER BY coalesce(l.published, i.published) DESC, i.id LIMIT 3000`,
		keys, since, top.keys, top.links, top.titles, top.summaries, top.published)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []item
	for rows.Next() {
		var it item
		var k int64
		if err := rows.Scan(&it.ID, &k, &it.Source, &it.Link, &it.Title, &it.Summary, &it.Published); err != nil {
			return nil, err
		}
		it.Feed = byKey[k]
		out = append(out, it)
	}
	return out, rows.Err()
}

// --- Preferencias, intereses y feeds propios ---

type prefs struct {
	DigestAt   string
	AISummary  bool
	TopCount   int
	TopicCount int
	Disabled   []string // medios generales desactivados
	Presets    []string // categorías y fuentes de redes activadas
	Reddit     []string // subforos
	World      bool     // sección «En el mundo»
	WorldCount int
}

// defaultPrefs son los de una cuenta nueva. El resumen de IA va apagado: manda
// los titulares de sus intereses a un modelo, y eso lo activa cada uno.
func defaultPrefs() prefs {
	return prefs{DigestAt: "07:00", TopCount: 10, TopicCount: 5, Disabled: []string{}, Presets: []string{},
		Reddit: []string{}, World: true, WorldCount: 8}
}

func (s store) prefs(ctx context.Context, user string) (prefs, error) {
	p := defaultPrefs()
	err := s.db.QueryRow(ctx, `SELECT digest_at, ai_summary, top_count, topic_count, disabled, presets, reddit, world, world_count
		FROM prefs WHERE username = $1`, user).
		Scan(&p.DigestAt, &p.AISummary, &p.TopCount, &p.TopicCount, &p.Disabled, &p.Presets, &p.Reddit, &p.World, &p.WorldCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	return p, err
}

func (s store) savePrefs(ctx context.Context, user string, p prefs) error {
	_, err := s.db.Exec(ctx, `INSERT INTO prefs (username, digest_at, ai_summary, top_count, topic_count, disabled, presets, reddit, world, world_count)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (username) DO UPDATE SET digest_at = $2, ai_summary = $3, top_count = $4, topic_count = $5, disabled = $6,
			presets = $7, reddit = $8, world = $9, world_count = $10, updated_at = now()`,
		user, p.DigestAt, p.AISummary, p.TopCount, p.TopicCount, p.Disabled, p.Presets, p.Reddit, p.World, p.WorldCount)
	return err
}

// ensureUser da de alta a quien entra por primera vez (para preparar su
// digest). ai_summary va escrito aquí porque el valor por defecto de la columna
// sigue siendo true: cada cuenta guarda el suyo en su fila desde que se creó,
// así que las de antes se quedan como estaban y no hace falta migrar nada.
func (s store) ensureUser(ctx context.Context, user string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO prefs (username, ai_summary) VALUES ($1, $2) ON CONFLICT DO NOTHING`, user, defaultPrefs().AISummary)
	return err
}

type topic struct {
	ID    int64
	Name  string
	Query string
	Feeds []ownFeed
}

type ownFeed struct {
	ID  int64
	URL string
}

func (s store) openTopic(sealed []byte) (topicData, error) {
	var t topicData
	return t, s.box.OpenJSON(sealTopic, sealed, &t)
}

func (s store) sealTopic(name, query string) []byte {
	b, _ := s.box.SealJSON(sealTopic, topicData{Name: name, Query: query}) // dos textos: no puede fallar
	return b
}

// topics devuelve los intereses en su orden (posición, que va en claro) con
// sus feeds propios.
func (s store) topics(ctx context.Context, user string) ([]topic, error) {
	rows, err := s.db.Query(ctx, `SELECT t.id, t.sealed, coalesce(f.id, 0), f.sealed
		FROM topics t LEFT JOIN own_feeds f ON f.topic_id = t.id
		WHERE t.username = $1 ORDER BY t.position, t.id, f.id`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []topic
	for rows.Next() {
		var t topic
		var f ownFeed
		var ts, fs []byte
		if err := rows.Scan(&t.ID, &ts, &f.ID, &fs); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != t.ID {
			d, err := s.openTopic(ts)
			if err != nil {
				return nil, err
			}
			t.Name, t.Query = d.Name, d.Query
			out = append(out, t)
		}
		if f.ID != 0 {
			if f.URL, err = s.box.OpenString(sealFeed, fs); err != nil {
				return nil, err
			}
			out[len(out)-1].Feeds = append(out[len(out)-1].Feeds, f)
		}
	}
	return out, rows.Err()
}

// uniqueTopic traduce el choque de nombres (la huella ya existe) a un error
// que se puede enseñar.
func uniqueTopic(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return errTopicExists
	}
	return err
}

func (s store) addTopic(ctx context.Context, user, name, query string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `INSERT INTO topics (username, sealed, name_token, position)
		VALUES ($1, $2, $3, (SELECT coalesce(max(position), 0) + 1 FROM topics WHERE username = $1)) RETURNING id`,
		user, s.sealTopic(name, query), topicToken(s.box, name)).Scan(&id)
	return id, uniqueTopic(err)
}

func (s store) updateTopic(ctx context.Context, user string, id int64, name, query string) error {
	tag, err := s.db.Exec(ctx, `UPDATE topics SET sealed = $3, name_token = $4 WHERE id = $2 AND username = $1`,
		user, id, s.sealTopic(name, query), topicToken(s.box, name))
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}
	return uniqueTopic(err)
}

func (s store) deleteTopic(ctx context.Context, user string, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM topics WHERE id = $2 AND username = $1`, user, id)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}
	return err
}

func (s store) addOwnFeed(ctx context.Context, user string, topicID int64, url string) error {
	var ok bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM topics WHERE id = $1 AND username = $2)`, topicID, user).Scan(&ok); err != nil || !ok {
		return errNotFound
	}
	_, err := s.db.Exec(ctx, `INSERT INTO own_feeds (username, topic_id, sealed, url_token) VALUES ($1, $2, $3, $4)
		ON CONFLICT (username, url_token) DO UPDATE SET topic_id = excluded.topic_id`,
		user, topicID, s.box.SealString(sealFeed, url), feedToken(s.box, url))
	return err
}

func (s store) deleteOwnFeed(ctx context.Context, user string, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM own_feeds WHERE id = $2 AND username = $1`, user, id)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}
	return err
}

// --- Digest ---

type digestItem struct {
	Title   string    `json:"titulo"`
	Link    string    `json:"enlace"`
	Source  string    `json:"fuente"`
	Summary string    `json:"extracto,omitempty"`
	Time    time.Time `json:"publicada"`
	Others  []string  `json:"tambien,omitempty"` // otros medios que la cuentan
}

type digestSection struct {
	Title string `json:"titulo"`
	// Kind: «espana», «mundo», «tema» (categoría elegida), «interes» o «red»
	// (por orden de la red: tendencias, votos; las demás, por cobertura).
	Kind  string       `json:"tipo,omitempty"`
	Items []digestItem `json:"noticias"`
}

// summaryBlock es un bloque del resumen del día (España, el mundo, tus
// intereses), una frase por línea.
type summaryBlock struct {
	Title string   `json:"titulo"`
	Lines []string `json:"lineas"`
}

type digest struct {
	Day      string          `json:"dia"`
	Summary  string          `json:"resumen,omitempty"` // de los digest anteriores a los bloques
	Blocks   []summaryBlock  `json:"resumen_bloques,omitempty"`
	Sections []digestSection `json:"secciones"`
	Created  time.Time       `json:"preparado"`
	// AllRead es que está vacío porque lo que hay ya se leyó otro día.
	AllRead bool                `json:"-"`
	groups  map[string][]string // digestData.Groups
}

func (s store) saveDigest(ctx context.Context, user string, d digest) error {
	b, err := s.box.SealJSON(sealDigest, digestData{Summary: d.Summary, Blocks: d.Blocks, Sections: d.Sections, Groups: d.groups})
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO digests (username, day, sealed, created_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (username, day) DO UPDATE SET sealed = $3, created_at = $4`, user, d.Day, b, d.Created)
	return err
}

// digestTime dice a qué hora quiere su digest una cuenta y cuándo se preparó el
// de un día (nil: aún no).
type digestTime struct {
	User    string
	At      string
	Created *time.Time
}

// digestTimes son las horas de todas las cuentas, sin abrir ningún digest.
func (s store) digestTimes(ctx context.Context, day string) ([]digestTime, error) {
	rows, _ := s.db.Query(ctx, `SELECT p.username, p.digest_at, d.created_at
		FROM prefs p LEFT JOIN digests d ON d.username = p.username AND d.day = $1::date ORDER BY p.username`, day)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[digestTime])
}

// digestHours son las horas elegidas por alguien; empty dice que aún no se ha
// leído ningún feed.
func (s store) digestHours(ctx context.Context) (hours []string, empty bool, err error) {
	err = s.db.QueryRow(ctx, `SELECT coalesce(array_agg(DISTINCT digest_at), '{}'), NOT EXISTS (SELECT 1 FROM feeds) FROM prefs`).Scan(&hours, &empty)
	return hours, empty, err
}

func (s store) digest(ctx context.Context, user, day string) (digest, error) {
	rows, _ := s.db.Query(ctx, `SELECT day, sealed, created_at FROM digests WHERE username = $1 AND day = $2`, user, day)
	d, err := pgx.CollectExactlyOneRow(rows, s.openDigest)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNotFound
	}
	return d, err
}

// in es el mismo store dentro de una transacción.
func (s store) in(tx pgx.Tx) store {
	s.db = tx
	return s
}

// digests son los últimos de una persona, del más nuevo al más viejo.
func (s store) digests(ctx context.Context, user string, limit int) ([]digest, error) {
	rows, _ := s.db.Query(ctx, `SELECT day, sealed, created_at FROM digests WHERE username = $1 ORDER BY day DESC LIMIT $2`, user, limit)
	return pgx.CollectRows(rows, s.openDigest)
}

func (s store) openDigest(row pgx.CollectableRow) (d digest, err error) {
	var day time.Time
	var sealed []byte
	var data digestData
	if err := row.Scan(&day, &sealed, &d.Created); err != nil {
		return d, err
	}
	if err := s.box.OpenJSON(sealDigest, sealed, &data); err != nil {
		return d, err
	}
	d.Day, d.Summary, d.Blocks, d.Sections, d.groups = day.Format(time.DateOnly), data.Summary, data.Blocks, data.Sections, data.Groups
	return d, nil
}

func (s store) days(ctx context.Context, user string, limit int) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT day FROM digests WHERE username = $1 ORDER BY day DESC LIMIT $2`, user, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t time.Time
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t.Format(time.DateOnly))
	}
	return out, rows.Err()
}
