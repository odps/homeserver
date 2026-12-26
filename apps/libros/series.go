package libros

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/app"
	"homeserver/platform/statefile"
)

// Seguimiento de series de cómic: buscar en las fuentes, seguir series, ver
// los capítulos nuevos y apuntar por dónde va cada persona. Los capítulos se
// leen en la web de origen; aquí solo se guarda su enlace.

type Series struct {
	ID           int64      `json:"id"`
	Source       string     `json:"source"`
	SourceID     string     `json:"source_id"`
	Title        string     `json:"title"`
	URL          string     `json:"url"`
	HasCover     bool       `json:"has_cover"`
	Status       string     `json:"status"`
	Kind         string     `json:"kind"`
	Authors      []string   `json:"authors"`
	Genres       []string   `json:"genres"`
	Description  string     `json:"description"`
	LatestNumber *float32   `json:"latest_number"`
	LatestAt     *time.Time `json:"latest_at"`
	CheckedAt    *time.Time `json:"checked_at"`
	// De quien pregunta.
	Followed bool     `json:"followed"`
	Favorite bool     `json:"favorite"`
	LastRead *float32 `json:"last_read"`
	Unread   int      `json:"unread"`
	Next     *Chapter `json:"next"` // primer capítulo sin leer
}

type Chapter struct {
	Number      float32    `json:"number"`
	Title       string     `json:"title"`
	URL         string     `json:"url"`
	PublishedAt *time.Time `json:"published_at"`
	EarlyUntil  *time.Time `json:"early_until"`
}

type seriesStore struct {
	db     *pgxpool.Pool
	checks *checkTimes
}

func newSeriesStore(db *pgxpool.Pool) seriesStore {
	return seriesStore{db: db, checks: &checkTimes{at: map[int64]time.Time{}, saved: map[int64]time.Time{}}}
}

// checkSaveEvery es cada cuánto se apunta en la base que una serie sin
// novedades se ha comprobado.
const checkSaveEvery = 6 * time.Hour

// checkTimes recuerda cuándo se comprobó cada serie. La hora exacta está en
// memoria y en un fichero pequeño, para que un reinicio no vuelva a preguntar a
// las webs de origen lo que se acaba de comprobar: apuntarla en la base en cada
// pasada reescribía la fila entera solo para eso, y desgasta la memoria del
// móvil. En la base se apunta al cambiar algo, cada checkSaveEvery y en la
// primera comprobación de cada arranque; así, si el fichero no se puede
// escribir, un proceso que se reinicia en bucle tampoco pregunta cada vez.
type checkTimes struct {
	mu      sync.Mutex
	at      map[int64]time.Time
	saved   map[int64]time.Time
	path    string    // fichero con at ("": solo en memoria)
	written time.Time // última escritura del fichero
	dirty   bool      // at tiene horas que no están en el fichero
}

// load lee las horas que dejó el proceso anterior y deja apuntado dónde
// guardarlas. Sin fichero, o si no se entiende, valen las de la base.
func (c *checkTimes) load(path string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.path = path
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var at map[int64]time.Time
	if err := json.Unmarshal(b, &at); err != nil {
		return err
	}
	now := time.Now()
	for id, t := range at {
		// Una hora futura (reloj mal puesto) dejaría la serie sin comprobar.
		if !t.After(now) {
			c.at[id] = t
		}
	}
	return nil
}

// flush guarda las horas en el fichero si hay alguna nueva y ha pasado al menos
// every desde la última vez.
func (c *checkTimes) flush(every time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.path == "" || !c.dirty || time.Since(c.written) < every {
		return nil
	}
	b, err := json.Marshal(c.at)
	if err != nil {
		return err
	}
	if err := statefile.Write(c.path, b); err != nil {
		return err
	}
	c.written, c.dirty = time.Now(), false
	return nil
}

// due dice si ya toca apuntar en la base que la serie se ha comprobado.
func (c *checkTimes) due(id int64, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	last, ok := c.saved[id]
	return !ok || now.Sub(last) >= checkSaveEvery
}

func (c *checkTimes) mark(id int64, now time.Time, saved bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at[id], c.dirty = now, true
	if saved {
		c.saved[id] = now
	}
}

// last es la última comprobación: la de la base o la de memoria, la que sea
// más reciente (nil si nunca se ha comprobado).
func (c *checkTimes) last(id int64, stored *time.Time) *time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if at, ok := c.at[id]; ok && (stored == nil || at.After(*stored)) {
		return &at
	}
	return stored
}

const seriesCols = `s.id, s.source, s.source_id, s.title, s.url, s.cover_url <> '', s.status, s.kind, s.authors, s.genres,
	s.description, s.latest_number, s.latest_at, s.checked_at, f.username IS NOT NULL, coalesce(f.favorite, false), f.last_read,
	(SELECT count(*) FROM comic_chapters c WHERE c.series_id = s.id AND f.username IS NOT NULL AND (f.last_read IS NULL OR c.number > f.last_read)),
	n.number, n.title, n.url, n.published_at, n.early_until`

// De la persona ($1): si la sigue, hasta dónde ha leído y el siguiente capítulo.
const seriesPersonal = `LEFT JOIN comic_follows f ON f.series_id = s.id AND f.username = $1
	LEFT JOIN LATERAL (SELECT * FROM comic_chapters c WHERE c.series_id = s.id AND (f.last_read IS NULL OR c.number > f.last_read)
		ORDER BY c.number LIMIT 1) n ON true`

func (st seriesStore) scan(row pgx.Row) (Series, error) {
	var s Series
	var nNum *float32
	var nTitle, nURL *string
	var nPub, nEarly *time.Time
	err := row.Scan(&s.ID, &s.Source, &s.SourceID, &s.Title, &s.URL, &s.HasCover, &s.Status, &s.Kind, &s.Authors, &s.Genres,
		&s.Description, &s.LatestNumber, &s.LatestAt, &s.CheckedAt, &s.Followed, &s.Favorite, &s.LastRead, &s.Unread,
		&nNum, &nTitle, &nURL, &nPub, &nEarly)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, errNotFound
	}
	s.CheckedAt = st.checks.last(s.ID, s.CheckedAt)
	if nNum != nil {
		s.Next = &Chapter{Number: *nNum, Title: *nTitle, URL: *nURL, PublishedAt: nPub, EarlyUntil: nEarly}
	}
	return s, err
}

// followed son las series que sigue la persona: primero las empezadas con
// capítulos sin leer y, dentro, las actualizadas hace menos.
func (s seriesStore) followed(ctx context.Context, who app.Identity) ([]Series, error) {
	rows, err := s.db.Query(ctx, `SELECT `+seriesCols+` FROM comic_series s `+seriesPersonal+`
		WHERE f.username IS NOT NULL ORDER BY (f.last_read IS NOT NULL AND n.number IS NOT NULL) DESC, s.latest_at DESC NULLS LAST`, who.User)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Series{}
	for rows.Next() {
		sr, err := s.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sr)
	}
	return out, rows.Err()
}

func (s seriesStore) get(ctx context.Context, who app.Identity, id int64) (Series, error) {
	return s.scan(s.db.QueryRow(ctx, `SELECT `+seriesCols+` FROM comic_series s `+seriesPersonal+` WHERE s.id = $2`, who.User, id))
}

func (s seriesStore) chapters(ctx context.Context, id int64) ([]Chapter, error) {
	rows, _ := s.db.Query(ctx, `SELECT number, title, url, published_at, early_until FROM comic_chapters
		WHERE series_id = $1 ORDER BY number DESC`, id)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Chapter])
}

// save guarda (o actualiza) una serie con todos sus capítulos y devuelve su
// id y cuántos capítulos son nuevos. Solo escribe lo que cambia: cada pasada
// trae todos los capítulos de cada serie, casi siempre iguales. Se compara antes
// en vez de con un WHERE en el ON CONFLICT DO UPDATE porque este bloquea la fila
// aunque luego no la cambie, y ese bloqueo también se escribe en disco.
func (s seriesStore) save(ctx context.Context, source, sourceID string, d seriesData) (int64, int, error) {
	var id int64
	var added int
	nums := make([]float32, 0, len(d.Chapters))
	titles := make([]string, 0, len(d.Chapters))
	urls := make([]string, 0, len(d.Chapters))
	pubs := make([]*time.Time, 0, len(d.Chapters))
	earlies := make([]*time.Time, 0, len(d.Chapters))
	seen := map[float32]bool{}
	var latest *float32
	var latestAt *time.Time
	for _, c := range d.Chapters {
		if seen[c.Number] || c.Number < 0 {
			continue
		}
		seen[c.Number] = true
		nums = append(nums, c.Number)
		titles = append(titles, clean(c.Title, 300))
		urls = append(urls, c.URL)
		pubs = append(pubs, c.PublishedAt)
		earlies = append(earlies, c.EarlyUntil)
		if latest == nil || c.Number > *latest {
			n := c.Number
			latest = &n
		}
		if c.PublishedAt != nil && (latestAt == nil || c.PublishedAt.After(*latestAt)) {
			latestAt = c.PublishedAt
		}
	}
	args := []any{source, sourceID, clean(d.Title, 500), d.URL, d.CoverURL, clean(d.Status, 40), clean(d.Kind, 40),
		cleanList(d.Authors, 10, 200), cleanList(d.Genres, 15, 60), optionalText(d.Description, 5000), latest, latestAt}
	// Round quita el reloj monótono, que se para con el móvil suspendido.
	now := time.Now().Round(0)
	saved := false
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Una misma serie, de una en una: la pueden comprobar a la vez la
		// pasada periódica y alguien que abre su ficha.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('libros.comic_series'), hashtext($1))`, source+":"+sourceID); err != nil {
			return err
		}
		var same bool
		err := tx.QueryRow(ctx, `SELECT id, (title, url, cover_url, status, kind, authors, genres, description, latest_number, latest_at)
				IS NOT DISTINCT FROM ($3::text, $4::text, $5::text, $6::text, $7::text, $8::text[], $9::text[], $10::text, $11::real, $12::timestamptz)
			FROM comic_series WHERE source = $1 AND source_id = $2`, args...).Scan(&id, &same)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if saved = !same || s.checks.due(id, now); saved {
			err := tx.QueryRow(ctx, `INSERT INTO comic_series (source, source_id, title, url, cover_url, status, kind, authors, genres,
					description, latest_number, latest_at, checked_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, now())
				ON CONFLICT (source, source_id) DO UPDATE SET title = excluded.title, url = excluded.url, cover_url = excluded.cover_url,
					status = excluded.status, kind = excluded.kind, authors = excluded.authors, genres = excluded.genres,
					description = excluded.description, latest_number = excluded.latest_number, latest_at = excluded.latest_at,
					checked_at = now()
				RETURNING id`, args...).Scan(&id)
			if err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM comic_chapters WHERE series_id = $1 AND NOT (number = ANY($2))`, id, nums); err != nil {
			return err
		}
		const chapters = `unnest($2::real[], $3::text[], $4::text[], $5::timestamptz[], $6::timestamptz[]) AS n(number, title, url, published_at, early_until)`
		if _, err := tx.Exec(ctx, `UPDATE comic_chapters c SET title = n.title, url = n.url, published_at = n.published_at, early_until = n.early_until
			FROM `+chapters+`
			WHERE c.series_id = $1 AND c.number = n.number
			  AND (c.title, c.url, c.published_at, c.early_until) IS DISTINCT FROM (n.title, n.url, n.published_at, n.early_until)`,
			id, nums, titles, urls, pubs, earlies); err != nil {
			return err
		}
		// Los que ya están se saltan sin tocarlos: las filas afectadas son
		// justo los capítulos nuevos.
		tag, err := tx.Exec(ctx, `INSERT INTO comic_chapters (series_id, number, title, url, published_at, early_until)
			SELECT $1, n.* FROM `+chapters+` ON CONFLICT (series_id, number) DO NOTHING`, id, nums, titles, urls, pubs, earlies)
		added = int(tag.RowsAffected())
		return err
	})
	if err != nil {
		return 0, 0, err
	}
	s.checks.mark(id, now, saved)
	return id, added, nil
}

func optionalText(s string, max int) string {
	if p := optional(s, max); p != nil {
		return *p
	}
	return ""
}

func (s seriesStore) follow(ctx context.Context, who app.Identity, id int64) error {
	_, err := s.db.Exec(ctx, `INSERT INTO comic_follows (username, series_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, who.User, id)
	return err
}

func (s seriesStore) unfollow(ctx context.Context, who app.Identity, id int64) error {
	_, err := s.db.Exec(ctx, `DELETE FROM comic_follows WHERE username = $1 AND series_id = $2`, who.User, id)
	return err
}

func (s seriesStore) setFavorite(ctx context.Context, who app.Identity, id int64, fav bool) error {
	tag, err := s.db.Exec(ctx, `UPDATE comic_follows SET favorite = $3 WHERE username = $1 AND series_id = $2`, who.User, id, fav)
	if err == nil && tag.RowsAffected() == 0 {
		return bad("sigue la serie para marcarla como favorita")
	}
	return err
}

func (s seriesStore) setRead(ctx context.Context, who app.Identity, id int64, n *float32) error {
	tag, err := s.db.Exec(ctx, `UPDATE comic_follows SET last_read = $3 WHERE username = $1 AND series_id = $2`, who.User, id, n)
	if err == nil && tag.RowsAffected() == 0 {
		return bad("sigue la serie para apuntar lo que llevas leído")
	}
	return err
}

// known dice qué resultados de búsqueda ya están en la base y si la persona
// los sigue.
func (s seriesStore) known(ctx context.Context, who app.Identity, items []seriesItem) error {
	keys := make([]string, len(items))
	for i, it := range items {
		keys[i] = it.Source + ":" + it.ID
	}
	rows, err := s.db.Query(ctx, `SELECT s.source || ':' || s.source_id, s.id, f.username IS NOT NULL FROM comic_series s
		LEFT JOIN comic_follows f ON f.series_id = s.id AND f.username = $1
		WHERE s.source || ':' || s.source_id = ANY($2)`, who.User, keys)
	if err != nil {
		return err
	}
	defer rows.Close()
	type k struct {
		id       int64
		followed bool
	}
	found := map[string]k{}
	for rows.Next() {
		var key string
		var v k
		if err := rows.Scan(&key, &v.id, &v.followed); err != nil {
			return err
		}
		found[key] = v
	}
	for i := range items {
		if v, ok := found[items[i].Source+":"+items[i].ID]; ok {
			items[i].SeriesID, items[i].Followed = v.id, v.followed
		}
	}
	return rows.Err()
}

func (s seriesStore) coverURL(ctx context.Context, id int64) (string, error) {
	var u string
	err := s.db.QueryRow(ctx, `SELECT cover_url FROM comic_series WHERE id = $1`, id).Scan(&u)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && u == "") {
		return "", errNotFound
	}
	return u, err
}

// stale son las series que alguien sigue y que no se han comprobado hace rato.
func (s seriesStore) stale(ctx context.Context, older time.Duration) ([]Series, error) {
	rows, err := s.db.Query(ctx, `SELECT s.id, s.source, s.source_id, s.title, s.checked_at FROM comic_series s
		WHERE EXISTS (SELECT 1 FROM comic_follows f WHERE f.series_id = s.id)`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Series, error) {
		var sr Series
		err := r.Scan(&sr.ID, &sr.Source, &sr.SourceID, &sr.Title, &sr.CheckedAt)
		sr.CheckedAt = s.checks.last(sr.ID, sr.CheckedAt)
		return sr, err
	})
	if err != nil {
		return nil, err
	}
	limit := time.Now().Round(0).Add(-older)
	list = slices.DeleteFunc(list, func(sr Series) bool { return sr.CheckedAt != nil && !sr.CheckedAt.Before(limit) })
	// Primero las que nunca se han comprobado y, después, las más antiguas.
	slices.SortStableFunc(list, func(a, b Series) int {
		switch {
		case a.CheckedAt == nil && b.CheckedAt == nil:
			return 0
		case a.CheckedAt == nil:
			return -1
		case b.CheckedAt == nil:
			return 1
		}
		return a.CheckedAt.Compare(*b.CheckedAt)
	})
	return list[:min(len(list), 100)], nil
}

// --- Servicio ---

type seriesService struct {
	store   seriesStore
	sources map[string]comicSource
	covers  *coverCache
	log     *slog.Logger

	mu      sync.Mutex
	results map[string]string // portada de cada resultado de búsqueda reciente (fuente:id → URL)
}

func newSeriesService(db *pgxpool.Pool, dir string, urls seriesURLs, hosts []string, allowPrivate bool, log *slog.Logger) (*seriesService, error) {
	c := newCatalog(catalogURLs{}, hosts, allowPrivate, log)
	c.userAgent = comicUserAgent
	covers, err := newCoverCache(filepath.Join(dir, "series-covers"), c)
	if err != nil {
		return nil, err
	}
	store := newSeriesStore(db)
	if err := store.checks.load(filepath.Join(dir, "series-comprobadas.json")); err != nil {
		log.Warn("horas de comprobación de las series", "err", reason(err))
	}
	return &seriesService{
		store:   store,
		sources: map[string]comicSource{"asura": asura{c: c, urls: urls}, "flame": &flame{c: c, urls: urls}},
		covers:  covers,
		log:     log,
		results: map[string]string{},
	}, nil
}

// search busca en una fuente o en todas (resultados alternados).
func (sv *seriesService) search(ctx context.Context, who app.Identity, source string, sq seriesQuery) (map[string]any, error) {
	names := []string{source}
	if source == "todas" {
		names = []string{"asura", "flame"}
	} else if sv.sources[source] == nil {
		return nil, bad("fuente no válida")
	}
	sq.Q = clean(sq.Q, 100)
	if sq.Page < 1 || sq.Page > 100 {
		sq.Page = 1
	}
	if !seriesSorts[sq.Sort] || !seriesStatuses[sq.Status] {
		return nil, bad("filtro no válido")
	}
	lists := make([][]seriesItem, len(names))
	mores := make([]bool, len(names))
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = errUpstream
			app.Safe(sv.log, "buscar series", func() { lists[i], mores[i], errs[i] = sv.sources[n].search(ctx, sq) })
		}()
	}
	wg.Wait()
	items := []seriesItem{}
	more := false
	failed := []string{}
	notice := ""
	for i := range names {
		if errs[i] != nil {
			if errors.Is(errs[i], errBlocked) {
				notice = errBlocked.Error()
			}
			failed = append(failed, names[i])
			sv.log.Warn("buscar series", "fuente", names[i], "err", reason(errs[i]))
		}
		more = more || mores[i]
	}
	if len(failed) == len(names) {
		return nil, errs[0]
	}
	for i := 0; ; i++ {
		added := false
		for _, l := range lists {
			if i < len(l) {
				items = append(items, l[i])
				added = true
			}
		}
		if !added {
			break
		}
	}
	sv.mu.Lock()
	if len(sv.results) > 2000 {
		sv.results = map[string]string{}
	}
	for _, it := range items {
		if it.coverURL != "" {
			sv.results[it.Source+":"+it.ID] = it.coverURL
		}
	}
	sv.mu.Unlock()
	if err := sv.store.known(ctx, who, items); err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "more": more, "failed": failed, "notice": notice}, nil
}

// refresh vuelve a leer una serie de su fuente y guarda los capítulos.
func (sv *seriesService) refresh(ctx context.Context, source, sourceID string) (int64, int, error) {
	src := sv.sources[source]
	if src == nil {
		return 0, 0, bad("fuente no válida")
	}
	if !src.validID(sourceID) {
		return 0, 0, bad("serie no válida")
	}
	d, err := src.fetch(ctx, sourceID)
	if err != nil {
		return 0, 0, err
	}
	return sv.store.save(ctx, source, sourceID, d)
}

// saveChecks guarda en disco cuándo se comprobó cada serie. Si falla, solo se
// pierde eso: tras un reinicio se preguntaría de más una vez.
func (sv *seriesService) saveChecks(every time.Duration) {
	if err := sv.store.checks.flush(every); err != nil {
		sv.log.Warn("guardar las horas de comprobación", "err", reason(err))
	}
}

// watch comprueba cada poco las series que alguien sigue, de una en una y
// sin prisa para no cargar las webs de origen.
func (sv *seriesService) watch(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		list, err := sv.store.stale(ctx, every)
		if err != nil {
			sv.log.Error("series pendientes de comprobar", "err", reason(err))
		}
		for _, s := range list {
			rctx, cancel := context.WithTimeout(ctx, time.Minute)
			_, added, err := sv.refresh(rctx, s.Source, s.SourceID)
			cancel()
			if err != nil {
				sv.log.Warn("comprobar serie", "id", s.ID, "fuente", s.Source, "err", reason(err))
			} else if added > 0 {
				sv.log.Info("capítulos nuevos", "id", s.ID, "fuente", s.Source, "nuevos", added)
			}
			// Un reinicio a media pasada repite como mucho el último minuto.
			sv.saveChecks(time.Minute)
			select {
			case <-ctx.Done():
				sv.saveChecks(0)
				return
			case <-time.After(3 * time.Second):
			}
		}
		sv.saveChecks(0)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// --- API ---

func (a *api) seriesRoutes(mux *http.ServeMux) {
	if a.series == nil {
		return
	}
	mux.HandleFunc("GET /api/series", a.user(a.seriesList))
	mux.HandleFunc("POST /api/series", a.user(a.seriesFollow))
	mux.HandleFunc("GET /api/series/buscar", a.user(a.seriesSearch))
	mux.HandleFunc("GET /api/series/portada", a.user(a.seriesResultCover))
	mux.HandleFunc("GET /api/series/{id}", a.user(a.seriesGet))
	mux.HandleFunc("DELETE /api/series/{id}", a.user(a.seriesUnfollow))
	mux.HandleFunc("PUT /api/series/{id}/leido", a.user(a.seriesRead))
	mux.HandleFunc("PUT /api/series/{id}/favorito", a.user(a.seriesFavorite))
	mux.HandleFunc("GET /api/series/{id}/portada", a.user(a.seriesCover))
}

func (a *api) seriesList(w http.ResponseWriter, r *http.Request, who app.Identity) {
	list, err := a.series.store.followed(r.Context(), who)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *api) seriesSearch(w http.ResponseWriter, r *http.Request, who app.Identity) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	res, err := a.series.search(r.Context(), who, q.Get("source"), seriesQuery{Q: q.Get("q"), Page: page, Sort: q.Get("sort"), Status: q.Get("status")})
	if err != nil {
		a.upstreamFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// upstreamFail distingue los errores de la web de origen de los nuestros.
func (a *api) upstreamFail(w http.ResponseWriter, err error) {
	if errors.Is(err, errUpstream) {
		a.log.Warn("web de cómics", "err", reason(err))
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": upstreamText(err)})
		return
	}
	if errors.Is(err, errNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "la serie no existe en la web de origen"})
		return
	}
	a.fail(w, err)
}

func (a *api) seriesFollow(w http.ResponseWriter, r *http.Request, who app.Identity) {
	var in struct {
		Source string `json:"source"`
		ID     string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in); err != nil {
		a.fail(w, bad("datos no válidos"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	id, _, err := a.series.refresh(ctx, in.Source, in.ID)
	if err != nil {
		a.upstreamFail(w, err)
		return
	}
	a.series.saveChecks(0)
	if err := a.series.store.follow(r.Context(), who, id); err != nil {
		a.fail(w, err)
		return
	}
	a.log.Info("serie seguida", "usuario", who.User, "fuente", in.Source, "id", id)
	a.seriesDetail(w, r, who, id)
}

func seriesID(r *http.Request) (int64, error) { return bookID(r) }

func (a *api) seriesGet(w http.ResponseWriter, r *http.Request, who app.Identity) {
	id, err := seriesID(r)
	if err != nil {
		a.fail(w, err)
		return
	}
	s, err := a.series.store.get(r.Context(), who, id)
	if err != nil {
		a.fail(w, err)
		return
	}
	// Si hace rato que no se comprueba, se mira ahora (sin esperar mucho: si
	// la web de origen no responde, se muestra lo guardado).
	if s.CheckedAt == nil || time.Since(*s.CheckedAt) > 15*time.Minute {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		if _, _, err := a.series.refresh(ctx, s.Source, s.SourceID); err != nil {
			a.log.Warn("comprobar serie", "id", s.ID, "fuente", s.Source, "err", reason(err))
		}
		cancel()
		a.series.saveChecks(0)
	}
	a.seriesDetail(w, r, who, id)
}

func (a *api) seriesDetail(w http.ResponseWriter, r *http.Request, who app.Identity, id int64) {
	s, err := a.series.store.get(r.Context(), who, id)
	if err != nil {
		a.fail(w, err)
		return
	}
	chapters, err := a.series.store.chapters(r.Context(), id)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"series": s, "chapters": chapters})
}

func (a *api) seriesUnfollow(w http.ResponseWriter, r *http.Request, who app.Identity) {
	id, err := seriesID(r)
	if err != nil {
		a.fail(w, err)
		return
	}
	if err := a.series.store.unfollow(r.Context(), who, id); err != nil {
		a.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// seriesRead apunta el último capítulo leído (null: ninguno).
func (a *api) seriesRead(w http.ResponseWriter, r *http.Request, who app.Identity) {
	id, err := seriesID(r)
	if err != nil {
		a.fail(w, err)
		return
	}
	var in struct {
		Number *float32 `json:"number"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in); err != nil || (in.Number != nil && *in.Number < 0) {
		a.fail(w, bad("capítulo no válido"))
		return
	}
	if err := a.series.store.setRead(r.Context(), who, id, in.Number); err != nil {
		a.fail(w, err)
		return
	}
	s, err := a.series.store.get(r.Context(), who, id)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func (a *api) seriesFavorite(w http.ResponseWriter, r *http.Request, who app.Identity) {
	id, err := seriesID(r)
	if err != nil {
		a.fail(w, err)
		return
	}
	var in struct {
		Favorite bool `json:"favorite"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in); err != nil {
		a.fail(w, bad("datos no válidos"))
		return
	}
	if err := a.series.store.setFavorite(r.Context(), who, id, in.Favorite); err != nil {
		a.fail(w, err)
		return
	}
	s, err := a.series.store.get(r.Context(), who, id)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func (a *api) seriesCover(w http.ResponseWriter, r *http.Request, who app.Identity) {
	id, err := seriesID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	u, err := a.series.store.coverURL(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	a.series.covers.serve(w, r, u)
}

// seriesResultCover sirve la portada de un resultado de búsqueda reciente.
// La URL la conoce el servidor por la búsqueda: el navegador solo manda la
// fuente y el id.
func (a *api) seriesResultCover(w http.ResponseWriter, r *http.Request, who app.Identity) {
	key := r.URL.Query().Get("source") + ":" + r.URL.Query().Get("id")
	a.series.mu.Lock()
	u := a.series.results[key]
	a.series.mu.Unlock()
	if u == "" {
		http.NotFound(w, r)
		return
	}
	a.series.covers.serve(w, r, u)
}

// --- Portadas ---

// coverCache descarga cada portada una vez, la reduce si es grande (las de
// Flame son PNG de 2 MB) y la guarda en disco.
type coverCache struct {
	dir  string
	c    *catalog
	sem  chan struct{} // descargas simultáneas hacia las webs de origen
	lock sync.Map      // una descarga por URL a la vez
}

func newCoverCache(dir string, c *catalog) (*coverCache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	statefile.Clean(time.Now(), dir)
	return &coverCache{dir: dir, c: c, sem: make(chan struct{}, 4)}, nil
}

func (cc *coverCache) serve(w http.ResponseWriter, r *http.Request, rawURL string) {
	sum := sha256.Sum256([]byte(rawURL))
	path := filepath.Join(cc.dir, hex.EncodeToString(sum[:16]))
	mu, _ := cc.lock.LoadOrStore(path, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	data, err := os.ReadFile(path)
	if err != nil {
		data, err = cc.fetch(r.Context(), rawURL)
		if err == nil {
			err = statefile.Write(path, data)
		}
	}
	mu.(*sync.Mutex).Unlock()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(data))
	w.Header().Set("Cache-Control", "private, max-age=604800")
	w.Write(data)
}

func (cc *coverCache) fetch(ctx context.Context, rawURL string) ([]byte, error) {
	select {
	case cc.sem <- struct{}{}:
		defer func() { <-cc.sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	data, ct, err := cc.c.fetchImage(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	if len(data) > 300<<10 && (ct == "image/png" || ct == "image/jpeg") {
		if small, err := shrinkImage(ctx, data, 360); err == nil {
			return small, nil
		}
	}
	return data, nil
}

// shrinkImage reduce una imagen a ese ancho (promediando píxeles) y la
// guarda en JPEG.
func shrinkImage(ctx context.Context, data []byte, width int) ([]byte, error) {
	var dst *image.RGBA
	if err := withImage(ctx, data, func(src image.Image) { dst = shrinkTo(src, width) }); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func shrinkTo(src image.Image, width int) *image.RGBA {
	b := src.Bounds()
	if b.Dx() <= width {
		width = b.Dx()
	}
	height := max(1, b.Dy()*width/b.Dx())
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		y0, y1 := b.Min.Y+y*b.Dy()/height, b.Min.Y+(y+1)*b.Dy()/height
		for x := 0; x < width; x++ {
			x0, x1 := b.Min.X+x*b.Dx()/width, b.Min.X+(x+1)*b.Dx()/width
			var r, g, bl, n uint64
			for sy := y0; sy < max(y1, y0+1); sy++ {
				for sx := x0; sx < max(x1, x0+1); sx++ {
					cr, cg, cb, _ := src.At(sx, sy).RGBA()
					r, g, bl, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), n+1
				}
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = uint8(r/n>>8), uint8(g/n>>8), uint8(bl/n>>8), 255
		}
	}
	return dst
}
