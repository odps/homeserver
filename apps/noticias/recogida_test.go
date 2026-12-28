package noticias

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/dbtest"
)

// simulation es un servidor de feeds con el reloj en la mano: cada test pone
// qué contesta cada uno y cuenta lo que se le pide.
type simulation struct {
	unix atomic.Int64
	mu   sync.Mutex
	feed map[string]func(w http.ResponseWriter, r *http.Request)
	full map[string]int // respuestas enteras
	same map[string]int // «no ha cambiado»
}

func (s *simulation) now() time.Time          { return time.Unix(s.unix.Load(), 0) }
func (s *simulation) set(t time.Time)         { s.unix.Store(t.Unix()) }
func (s *simulation) advance(d time.Duration) { s.unix.Add(int64(d / time.Second)) }
func (s *simulation) counts(p string) (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.full[p], s.same[p]
}

func (s *simulation) handle(path string, h func(w http.ResponseWriter, r *http.Request)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.feed[path] = h
}

func (s *simulation) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	h := s.feed[r.URL.Path]
	s.mu.Unlock()
	if h == nil {
		http.NotFound(w, r)
		return
	}
	rec := httptest.NewRecorder()
	h(rec, r)
	s.mu.Lock()
	if rec.Code == http.StatusNotModified {
		s.same[r.URL.Path]++
	} else {
		s.full[r.URL.Path]++
	}
	s.mu.Unlock()
	for k, v := range rec.Header() {
		w.Header()[k] = v
	}
	w.WriteHeader(rec.Code)
	w.Write(rec.Body.Bytes())
}

// etagged contesta 304 a quien ya tiene ese contenido.
func etagged(w http.ResponseWriter, r *http.Request, body string) {
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256([]byte(body)))
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	io.WriteString(w, body)
}

// newSimulation es newHarness con otros feeds: tres medios (a, b y c), una red
// (hn) y un subforo.
func newSimulation(t *testing.T, start time.Time) (*harness, *simulation) {
	t.Helper()
	h := newHarness(t)
	sim := &simulation{feed: map[string]func(http.ResponseWriter, *http.Request){}, full: map[string]int{}, same: map[string]int{}}
	sim.set(start)
	srv := httptest.NewServer(sim)
	t.Cleanup(srv.Close)
	// newHarness deja estas variables como estaban al terminar.
	generalSources = []generalSource{{"a", "Medio A", srv.URL + "/a", "es"}, {"b", "Medio B", srv.URL + "/b", "es"}, {"c", "Medio C", srv.URL + "/c", "es"}}
	presets = []preset{{"hackernews", "Hacker News", "redes", feeds(srv.URL + "/hn"), ""}}
	redditRoot = srv.URL + "/reddit"
	h.news = srv
	h.svc.fetch = newFetcher(srv.Listener.Addr().String())
	h.svc.fetch.clock = sim.now
	p, err := h.svc.store.prefs(context.Background(), "ana")
	if err != nil {
		t.Fatal(err)
	}
	p.Presets, p.Reddit, p.TopicCount, p.TopCount, p.AISummary = []string{"hackernews"}, []string{"golang"}, 15, 30, false
	if err := h.svc.store.savePrefs(context.Background(), "ana", p); err != nil {
		t.Fatal(err)
	}
	return h, sim
}

// countWrites cuenta las filas que se escriben en items y feeds, con triggers.
func countWrites(t *testing.T, pool *pgxpool.Pool) func(table, op string) int {
	t.Helper()
	ctx := context.Background()
	for _, q := range []string{
		`CREATE TABLE writes (tbl text, op text)`,
		`CREATE FUNCTION note_write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO writes VALUES (TG_TABLE_NAME, TG_OP); RETURN NULL; END $$`,
		`CREATE TRIGGER w AFTER INSERT OR UPDATE OR DELETE ON items FOR EACH ROW EXECUTE FUNCTION note_write()`,
		`CREATE TRIGGER w AFTER INSERT OR UPDATE OR DELETE ON feeds FOR EACH ROW EXECUTE FUNCTION note_write()`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	return func(table, op string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM writes WHERE tbl = $1 AND op = $2`, table, op).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
}

// legacyCollect es la recogida de antes de este cambio: descarga todo, inserta
// titular a titular (en las redes, reescribiendo los que ya están) y al final
// borra lo de más de 8 días.
func legacyCollect(t *testing.T, svc *service, st store, urls []string) {
	t.Helper()
	ctx := context.Background()
	for _, u := range urls {
		f, err := svc.fetch.fetch(ctx, u)
		if err != nil {
			continue
		}
		conflict := "DO NOTHING"
		if ranked(u) {
			conflict = "DO UPDATE SET published = excluded.published, title = excluded.title, summary = excluded.summary"
		}
		for _, it := range svc.label(u, f, svc.now()) {
			if _, err := st.db.Exec(ctx, `INSERT INTO items (feed_key, source, link, title, summary, published)
				VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (feed_key, link) `+conflict, feedKey(st.box, u), it.Source, it.Link, it.Title, it.Summary, it.Published); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := st.db.Exec(ctx, `DELETE FROM items WHERE published < $1`, svc.now().Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func entryAt(title, link, desc string, at time.Time) string {
	return fmt.Sprintf(`<item><title>%s</title><link>%s</link><description>%s</description><pubDate>%s</pubDate></item>`,
		title, link, desc, at.UTC().Format(time.RFC1123Z))
}

// Con los mismos feeds, el digest y lo que ve la búsqueda son idénticos (orden,
// textos y horas) a los de la recogida anterior, con muchas menos escrituras.
func TestCollectSameNewsFewerWrites(t *testing.T) {
	start := time.Date(2026, 3, 10, 6, 0, 0, 0, time.UTC)
	h, sim := newSimulation(t, start)
	ctx := context.Background()
	const passes = 30
	pass := func() int { return int(sim.now().Sub(start) / collectEvery) }

	// a: un titular nuevo en cada pasada, 40 de hace meses que nunca se van y uno
	// que cumple los 8 días a mitad de la prueba.
	sim.handle("/a", func(w http.ResponseWriter, r *http.Request) {
		var items []string
		for i := range pass() + 1 {
			items = append(items, entryAt(fmt.Sprintf("Suceso número%d en la ciudad%d", i, i), fmt.Sprintf("https://a.es/%d", i), "Texto.", start.Add(time.Duration(i)*collectEvery-7*time.Minute)))
		}
		for i := range 40 {
			items = append(items, entryAt(fmt.Sprintf("Archivo%d", i), fmt.Sprintf("https://a.es/viejo/%d", i), "", start.AddDate(0, -3, i)))
		}
		items = append(items, entryAt("Cumple ocho días", "https://a.es/limite", "", start.Add(-keepItems+5*time.Hour)))
		etagged(w, r, rss("Medio A", items...))
	})
	// b: cambia una de cada cinco pasadas (con las mismas historias que a), y en
	// una dice que está ocupado.
	sim.handle("/b", func(w http.ResponseWriter, r *http.Request) {
		if pass() == 9 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		n := pass() / 5 * 5
		at := start.Add(time.Duration(n)*collectEvery - 11*time.Minute)
		if since, err := http.ParseTime(r.Header.Get("If-Modified-Since")); err == nil && !at.After(since) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Last-Modified", at.UTC().Format(http.TimeFormat))
		io.WriteString(w, rss("Medio B", entryAt(fmt.Sprintf("Otro suceso número%d en la ciudad%d", n, n), fmt.Sprintf("https://b.es/%d", n), "Más.", at)))
	})
	// c: titulares sin fecha (valen por la hora en que se ven por primera vez).
	sim.handle("/c", func(w http.ResponseWriter, r *http.Request) {
		n := pass() / 4
		io.WriteString(w, rss("Medio C", fmt.Sprintf(`<item><title>Sin fecha%d</title><link>https://c.es/%d</link></item><item><title>Anterior%d</title><link>https://c.es/%d</link></item>`, n, n, n-1, n-1)))
	})
	// hn: cuatro puestos que cambian de orden, de puntos y de noticias; una pasada
	// falla y un enlace sale dos veces.
	sim.handle("/hn", func(w http.ResponseWriter, r *http.Request) {
		if pass() == 7 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		n := pass() / 2
		var items []string
		for _, i := range []int{n, n / 2, n + 3, 100, n / 2} {
			items = append(items, entryAt(fmt.Sprintf("Historia%d", i), fmt.Sprintf("https://hn.example/%d", i), fmt.Sprintf("%d puntos", n*10+i), start))
		}
		etagged(w, r, rss("Hacker News", items...))
	})
	// El subforo es siempre el mismo.
	sim.handle("/reddit/r/golang/top/.rss", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, rss("golang", entryAt("Uno", "https://r.example/1", "", start), entryAt("Dos", "https://r.example/2", "", start)))
	})

	st := h.svc.store
	oldPool := dbtest.MigratedSteps(t, migrations, steps(st.box))
	old := newStore(oldPool, st.box)
	p, _ := st.prefs(ctx, "ana")
	if err := old.savePrefs(ctx, "ana", p); err != nil {
		t.Fatal(err)
	}
	writes, oldWrites := countWrites(t, st.db), countWrites(t, oldPool)
	urls, err := st.feedURLs(ctx)
	if err != nil || len(urls) != 5 {
		t.Fatalf("feeds: %v %v", urls, err)
	}
	read := func(s store, now time.Time) (digest, [][]item) {
		t.Helper()
		d, err := s.buildDigest(ctx, "ana", now)
		if err != nil {
			t.Fatal(err)
		}
		var found [][]item
		for _, u := range urls {
			l, err := s.itemsSince(ctx, []string{u}, now.Add(-72*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			for i := range l {
				l[i].ID = 0 // cada base lleva su cuenta
			}
			found = append(found, l)
		}
		return d, found
	}
	for k := range passes {
		h.svc.collect(ctx, readAll)
		legacyCollect(t, h.svc, old, urls)
		for _, later := range []time.Duration{0, 20 * time.Minute} {
			now := sim.now().Add(later)
			d, l := read(st, now)
			od, ol := read(old, now)
			if len(d.Sections) != 3 || len(d.Sections[1].Items) < 3 {
				t.Fatalf("pasada %d: el digest no trae las tres secciones: %+v", k, d)
			}
			if !reflect.DeepEqual(d, od) {
				t.Fatalf("pasada %d: el digest cambia:\n%+v\nantes:\n%+v", k, d, od)
			}
			if !reflect.DeepEqual(l, ol) {
				t.Fatalf("pasada %d: la búsqueda cambia:\n%+v\nantes:\n%+v", k, l, ol)
			}
		}
		sim.advance(collectEvery)
	}

	var rows int
	st.db.QueryRow(ctx, `SELECT count(*) FROM items`).Scan(&rows)
	ins, upd, del := writes("items", "INSERT"), writes("items", "UPDATE"), writes("items", "DELETE")
	oins, oupd, odel := oldWrites("items", "INSERT"), oldWrites("items", "UPDATE"), oldWrites("items", "DELETE")
	t.Logf("items: %d+%d+%d escrituras (antes %d+%d+%d) para %d filas; feeds: %d", ins, upd, del, oins, oupd, odel, rows, writes("feeds", "UPDATE"))
	// La recogida anterior metía y sacaba los 40 viejos en cada pasada.
	if oins < 40*passes || odel < 40*passes {
		t.Fatalf("la referencia no reproduce el problema: %d altas, %d bajas", oins, odel)
	}
	// Ahora cada noticia entra una vez y solo sale la que cumple los 8 días.
	if ins != rows+1 || del != 1 {
		t.Errorf("%d altas y %d bajas para %d filas", ins, del, rows)
	}
	// Los puestos de las redes: cada 3 h, más las que dejan la lista.
	if limit := (passes/6+1)*6 + 2*passes/2; upd > limit || upd*3 > oupd {
		t.Errorf("%d actualizaciones de noticias (máximo %d; antes %d)", upd, limit, oupd)
	}
	// Estado de los feeds: cada 3 h, más los dos que fallan y se recuperan.
	if n, limit := writes("feeds", "UPDATE"), 5*passes/6+4; n > limit {
		t.Errorf("%d actualizaciones de feeds, máximo %d", n, limit)
	}
}

// Si nada cambia, no se escribe nada.
func TestQuietPassesWriteNothing(t *testing.T) {
	start := time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)
	h, sim := newSimulation(t, start)
	ctx := context.Background()
	for _, p := range []string{"/a", "/b", "/c", "/hn", "/reddit/r/golang/top/.rss"} {
		sim.handle(p, func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, rss("Medio "+p, entryAt("Una", "https://x.example/1", "", start), entryAt("Otra", "https://x.example/2", "", start.Add(-time.Hour)),
				entryAt("De hace un año", "https://x.example/3", "", start.AddDate(-1, 0, 0))))
		})
	}
	h.svc.collect(ctx, readAll)
	writes := countWrites(t, h.svc.store.db)
	total := func() (n int) {
		for _, table := range []string{"items", "feeds"} {
			for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
				n += writes(table, op)
			}
		}
		return n
	}
	for sim.now().Before(start.Add(saveEvery - collectEvery)) {
		sim.advance(collectEvery)
		h.svc.collect(ctx, readAll)
	}
	if n := total(); n != 0 {
		t.Fatalf("%d escrituras sin que cambie nada", n)
	}
	// La web enseña la última lectura aunque no esté escrita.
	u := generalSources[0].URL
	if st, err := h.svc.store.feedStates(ctx, []string{u}); err != nil || st[u].OKAt == nil || !st[u].OKAt.Equal(sim.now()) {
		t.Fatalf("última lectura: %+v %v", st, err)
	}
	sim.advance(collectEvery)
	h.svc.collect(ctx, readAll)
	if f, i := writes("feeds", "UPDATE"), writes("items", "UPDATE"); f != 5 || i != 6 {
		t.Fatalf("a las 3 h: %d feeds y %d puestos guardados", f, i)
	}
	// Tras reiniciar (sin memoria), los puestos guardados siguen sirviendo.
	hn := presets[0].Feeds()
	if l, err := newStore(h.svc.store.db, h.svc.store.box).itemsSince(ctx, hn, sim.now().Add(-6*time.Hour)); err != nil || len(l) != 3 || l[0].Title != "Una" {
		t.Fatalf("lista guardada: %+v %v", l, err)
	}
}

func TestConditionalDownloads(t *testing.T) {
	start := time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)
	h, sim := newSimulation(t, start)
	ctx := context.Background()
	var version atomic.Int64
	tagged := func(cache string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", cache)
			v := version.Load()
			etagged(w, r, rss("Medio", entryAt(fmt.Sprintf("Titular %d", v), fmt.Sprintf("https://x.example/%d", v), "", start)))
		}
	}
	sim.handle("/a", tagged(""))
	sim.handle("/b", tagged("public, max-age=86400"))
	sim.handle("/c", tagged("max-age=1800"))
	sim.handle("/hn", tagged(""))
	expect := func(when, path string, full, same int) {
		t.Helper()
		if f, s := sim.counts(path); f != full || s != same {
			t.Errorf("%s: %s, %d enteras y %d sin cambios; quiero %d y %d", when, path, f, s, full, same)
		}
	}
	titles := func(u string) string {
		l, err := h.svc.store.itemsSince(ctx, []string{u}, start.Add(-24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range l {
			out = append(out, it.Title)
		}
		return strings.Join(out, ",")
	}
	h.svc.collect(ctx, readDue)
	sim.advance(collectEvery)
	h.svc.collect(ctx, readDue)
	expect("segunda", "/a", 1, 1)
	expect("segunda", "/b", 1, 0) // el servidor dijo que valía más
	expect("segunda", "/c", 1, 1) // justo caduca
	expect("segunda", "/hn", 1, 1)
	// A un max-age de un día se le hace caso una hora.
	sim.advance(collectEvery)
	h.svc.collect(ctx, readDue)
	expect("tercera", "/b", 1, 1)
	// Al pedirlo la persona, o antes de un digest, se mira siempre.
	h.svc.collect(ctx, readAll)
	expect("a mano", "/b", 1, 2)
	expect("a mano", "/a", 1, 3)
	// Lo nuevo entra en cuanto cambia.
	version.Store(1)
	h.svc.collect(ctx, readAll)
	if got := titles(generalSources[0].URL); got != "Titular 0,Titular 1" {
		t.Errorf("tras cambiar: %s", got)
	}
	expect("con cambios", "/a", 2, 3)

	// Tras reiniciar se siguen usando los ETag guardados, menos en las redes,
	// cuya lista está en memoria.
	sim.advance(saveEvery)
	h.svc.collect(ctx, readAll)
	h.svc.store = newStore(h.svc.store.db, h.svc.store.box)
	h.svc.collect(ctx, readAll)
	expect("tras reiniciar", "/a", 2, 5)
	expect("tras reiniciar", "/hn", 3, 4)
	if got := titles(presets[0].Feeds()[0]); got != "Titular 1,Titular 0" {
		t.Errorf("red tras reiniciar: %s", got)
	}
	// Una vez al día, entero, por si el servidor se equivoca.
	sim.advance(fullEvery)
	h.svc.collect(ctx, readAll)
	expect("al día siguiente", "/a", 3, 5)

	// Un ETag solo se guarda con sus noticias: si no se pudieron escribir, se
	// vuelve a descargar.
	version.Store(2)
	if _, err := h.svc.store.db.Exec(ctx, `ALTER TABLE items RENAME TO items_rota`); err != nil {
		t.Fatal(err)
	}
	h.svc.collect(ctx, readAll)
	if _, err := h.svc.store.db.Exec(ctx, `ALTER TABLE items_rota RENAME TO items`); err != nil {
		t.Fatal(err)
	}
	h.svc.collect(ctx, readAll)
	if got := titles(generalSources[0].URL); !strings.Contains(got, "Titular 2") {
		t.Errorf("se pierde lo que no se pudo guardar: %s", got)
	}
}

func TestServerAsksToWait(t *testing.T) {
	start := time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)
	h, sim := newSimulation(t, start)
	ctx := context.Background()
	var busy atomic.Bool
	busy.Store(true)
	sim.handle("/a", func(w http.ResponseWriter, r *http.Request) {
		if busy.Load() {
			w.Header().Set("Retry-After", "7200")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		io.WriteString(w, rss("Medio A", entryAt("Ya", "https://a.es/1", "", start)))
	})
	u := generalSources[0].URL
	state := func() feedState {
		st, err := h.svc.store.feedStates(ctx, []string{u})
		if err != nil {
			t.Fatal(err)
		}
		return st[u]
	}
	h.svc.collect(ctx, readAll)
	busy.Store(false)
	for range 3 { // ni aunque se pida a mano ni tras reiniciar
		sim.advance(collectEvery)
		h.svc.store = newStore(h.svc.store.db, h.svc.store.box)
		h.svc.collect(ctx, readAll)
	}
	if n, _ := sim.counts("/a"); n != 1 || !strings.Contains(state().Error, "429") {
		t.Fatalf("no espera: %d peticiones, %+v", n, state())
	}
	sim.advance(collectEvery)
	h.svc.collect(ctx, readDue)
	if n, _ := sim.counts("/a"); n != 2 || state().Error != "" || state().OKAt == nil {
		t.Fatalf("no vuelve a su hora: %d peticiones, %+v", n, state())
	}

	// Quien pidió la recogida se ha ido: eso no es un fallo del feed.
	gone, cancel := context.WithCancel(ctx)
	sim.handle("/a", func(w http.ResponseWriter, r *http.Request) { cancel(); time.Sleep(50 * time.Millisecond) })
	h.svc.collect(gone, readAll)
	if state().Error != "" {
		t.Fatalf("una petición cortada cuenta como fallo: %+v", state())
	}
}

func TestWaitHeaders(t *testing.T) {
	now := time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		code         int
		retry, cache string
		age          string
		want         time.Duration
	}{
		{code: 200, want: 0},
		{code: 200, cache: "public, max-age=600", want: 10 * time.Minute},
		{code: 200, cache: "max-age=600", age: "500", want: 100 * time.Second},
		{code: 200, cache: "max-age=60", age: "10060", want: 0},
		{code: 200, cache: "Max-Age=99999999999999999999", want: maxFresh},
		{code: 200, cache: "no-cache, max-age=600", want: 0},
		{code: 200, cache: "s-maxage=600, max-age=x", want: 0},
		{code: 429, want: busyRetry},
		{code: 429, retry: "120", want: 2 * time.Minute},
		{code: 429, retry: "-5", want: 0},
		{code: 503, retry: "9999999", want: maxRetry},
		{code: 503, retry: now.Add(time.Hour).Format(http.TimeFormat), want: time.Hour},
		{code: 503, want: 0},
		{code: 404, retry: "120", want: 0},
	} {
		h := http.Header{}
		for k, v := range map[string]string{"Retry-After": c.retry, "Cache-Control": c.cache, "Age": c.age} {
			if v != "" {
				h.Set(k, v)
			}
		}
		got := freshFor(h)
		if c.code != 200 {
			got = retryAfter(&http.Response{StatusCode: c.code, Header: h}, now)
		}
		if got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

// Los feeds que quita y vuelve a poner alguien empiezan de cero: con el ETag de
// antes, el servidor diría que no ha cambiado y sus noticias no volverían.
func TestDroppedFeedStartsOver(t *testing.T) {
	start := time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)
	h, sim := newSimulation(t, start)
	ctx := context.Background()
	sim.handle("/hn", func(w http.ResponseWriter, r *http.Request) {
		etagged(w, r, rss("Hacker News", entryAt("Una", "https://hn.example/1", "", start)))
	})
	sim.handle("/a", func(w http.ResponseWriter, r *http.Request) {
		etagged(w, r, rss("Medio A", entryAt("Una", "https://a.es/1", "", start)))
	})
	all := generalSources
	count := func() (n int) {
		h.svc.store.db.QueryRow(ctx, `SELECT count(*) FROM items`).Scan(&n)
		return n
	}
	h.svc.collect(ctx, readAll)
	p, _ := h.svc.store.prefs(ctx, "ana")
	with, without := p, p
	without.Presets = []string{}
	for range 2 {
		h.svc.store.savePrefs(ctx, "ana", without)
		generalSources = all[1:]
		h.svc.collect(ctx, readAll)
		if n := count(); n != 0 {
			t.Fatalf("quedan %d noticias de feeds quitados", n)
		}
		h.svc.store.savePrefs(ctx, "ana", with)
		generalSources = all
		h.svc.collect(ctx, readAll)
		if n := count(); n != 2 {
			t.Fatalf("al volver hay %d noticias, quiero 2", n)
		}
	}
}

// Un titular que la base no admite no deja fuera a los demás del feed.
func TestUnstorableItemsAreSkipped(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := time.Now()
	var long strings.Builder // sin repeticiones: PostgreSQL comprime los índices
	for i := range 100 {
		fmt.Fprintf(&long, "%x", sha256.Sum256([]byte{byte(i)}))
	}
	u := h.news.URL + "/a.xml"
	err := h.svc.store.saveItems(ctx, u, []feedItem{
		{Title: "Enlace enorme", Link: "https://x.example/" + long.String(), Published: now},
		{Title: "Con un\x00nulo", Link: "https://x.example/1", Published: now},
		{Title: "Repetido", Link: "https://x.example/2", Published: now},
		{Title: "Repetido otra vez", Link: "https://x.example/2", Published: now},
		{Title: "Bueno", Link: "https://x.example/" + strings.Repeat("a", 2000), Published: now.Add(-time.Second)},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	l, err := h.svc.store.itemsSince(ctx, []string{u}, now.Add(-time.Hour))
	if err != nil || len(l) != 2 || l[0].Title != "Repetido" || l[1].Title != "Bueno" {
		t.Fatalf("guardadas: %+v %v", l, err)
	}
}

// De noche no se lee nada, salvo lo que necesita el digest de cada cuenta a la
// hora que haya elegido.
func TestNightPause(t *testing.T) {
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, madrid)
	for _, c := range []struct {
		name  string
		hours []string
		want  []string // recogidas entre las 00:00 y las 06:30
	}{
		{"de mañana", []string{"07:00"}, []string{"00:10", "05:40", "06:10"}},
		{"de madrugada", []string{"07:00", "03:30"}, []string{"00:10", "02:40", "03:10", "05:40", "06:10"}},
		{"al acabar la pausa", []string{"05:30"}, []string{"00:10", "04:40", "05:10", "05:40", "06:10"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, sim := newSimulation(t, day.Add(-20*time.Minute))
			ctx := context.Background()
			sim.handle("/a", func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, rss("Medio A", entryAt("Titular de las "+sim.now().In(madrid).Format("15:04"), fmt.Sprintf("https://a.es/%d", sim.now().Unix()), "", sim.now())))
			})
			for i, at := range c.hours {
				p := defaultPrefs()
				p.DigestAt = at
				if err := h.svc.store.savePrefs(ctx, []string{"ana", "luis"}[i], p); err != nil {
					t.Fatal(err)
				}
			}
			h.svc.scheduled(ctx) // la primera de una instalación nueva, sea la hora que sea
			var got []string
			for sim.now().Before(day.Add(6*time.Hour + 30*time.Minute)) {
				sim.advance(5 * time.Minute)
				now := sim.now().In(madrid)
				if now.Minute()%30 == 10 {
					before, _ := sim.counts("/a")
					h.svc.scheduled(ctx)
					if after, _ := sim.counts("/a"); after > before {
						got = append(got, now.Format("15:04"))
					}
				}
				h.svc.dueDigests(ctx, sim.now())
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("recogidas: %v, quiero %v", got, c.want)
			}
			// El de madrugada sale a su hora y con lo último.
			if c.name == "de madrugada" {
				d, err := h.svc.store.digest(ctx, "luis", "2026-03-10")
				if err != nil || d.Created.In(madrid).Format("15:04") != "03:30" || d.Sections[0].Items[0].Title != "Titular de las 03:10" {
					t.Errorf("digest de madrugada: %v %+v %v", d.Created, d.Sections, err)
				}
			}
		})
	}
}

// La última recogida antes de un digest mira también los feeds que, por su
// Cache-Control, podrían esperar a la siguiente.
func TestLastPassBeforeDigestReadsAll(t *testing.T) {
	h, sim := newSimulation(t, time.Date(2026, 3, 10, 6, 15, 0, 0, madrid))
	ctx := context.Background()
	sim.handle("/a", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=3600")
		io.WriteString(w, rss("Medio A", entryAt("Titular", "https://a.es/1", "", sim.now())))
	})
	for i, want := range []int{1, 2, 2, 3} { // 06:15, 06:45 (el digest es a las 07:00), 07:15 y 07:45
		h.svc.scheduled(ctx)
		if n, _ := sim.counts("/a"); n != want {
			t.Errorf("pasada %d: %d lecturas, quiero %d", i, n, want)
		}
		sim.advance(collectEvery)
	}
}

func TestNightStart(t *testing.T) {
	// Arrancar de noche (un despliegue, un reinicio) no lee nada si ya hay algo.
	h, sim := newSimulation(t, time.Date(2026, 3, 10, 2, 0, 0, 0, madrid))
	ctx := context.Background()
	// La de una instalación nueva: aún sin noticias. Con un 404 no se volvería hoy.
	sim.handle("/a", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	h.svc.scheduled(ctx)
	clear(sim.full)
	sim.handle("/a", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, rss("Medio A", entryAt("De ahora", "https://a.es/1", "", sim.now())))
	})
	h.svc.store = newStore(h.svc.store.db, h.svc.store.box)
	h.svc.last.Store(0)
	h.svc.scheduled(ctx)
	if n, _ := sim.counts("/a"); n != 0 {
		t.Fatalf("lee de noche: %d", n)
	}
	// Si vuelve a arrancar pasada la hora de un digest pendiente, lee antes de
	// prepararlo; hecho uno, no vuelve a leer.
	h.svc.store.ensureUser(ctx, "luis")
	sim.set(time.Date(2026, 3, 10, 7, 20, 0, 0, madrid))
	h.svc.dueDigests(ctx, sim.now())
	d, err := h.svc.store.digest(ctx, "luis", "2026-03-10")
	if err != nil || len(d.Sections) != 1 || d.Sections[0].Items[0].Title != "De ahora" {
		t.Fatalf("digest con lo viejo: %+v %v", d, err)
	}
	if n, _ := sim.counts("/a"); n != 1 {
		t.Fatalf("%d lecturas para dos cuentas", n)
	}
}

func TestSoon(t *testing.T) {
	for _, c := range []struct {
		hour, now string
		want      bool
	}{{"07:00", "06:30", true}, {"07:00", "06:29", false}, {"07:00", "07:00", true}, {"07:00", "07:01", false}, {"00:10", "23:45", true}, {"mal", "06:30", false}} {
		if got := soon([]string{c.hour}, c.now, 30*time.Minute); got != c.want {
			t.Errorf("%s desde las %s: %v", c.hour, c.now, got)
		}
	}
}

// Mirar a quién le toca no abre los digest: con uno ilegible, nada se rehace.
func TestDueDigestsReadsOnlyTimes(t *testing.T) {
	h, sim := newSimulation(t, time.Date(2026, 3, 10, 7, 5, 0, 0, madrid))
	ctx := context.Background()
	h.svc.collect(ctx, readAll)
	h.svc.dueDigests(ctx, sim.now())
	if _, err := h.svc.store.digest(ctx, "ana", "2026-03-10"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.store.db.Exec(ctx, `UPDATE digests SET sealed = 'roto'`); err != nil {
		t.Fatal(err)
	}
	sim.advance(5 * time.Minute)
	h.svc.dueDigests(ctx, sim.now())
	var created time.Time
	h.svc.store.db.QueryRow(ctx, `SELECT created_at FROM digests`).Scan(&created)
	if got := created.In(madrid).Format("15:04"); got != "07:05" {
		t.Fatalf("rehecho a las %s", got)
	}
}

// Cambiar un interés lee solo lo que trae de nuevo.
func TestCollectSoonReadsOnlyNewFeeds(t *testing.T) {
	h, sim := newSimulation(t, time.Now())
	ctx := context.Background()
	for _, p := range []string{"/a", "/gn/search"} {
		sim.handle(p, func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, rss("Medio", entryAt("Titular", "https://a.es/1", "", sim.now())))
		})
	}
	googleNewsRoot = h.news.URL + "/gn"
	h.svc.collect(ctx, readAll)
	if _, err := h.svc.addTopic(ctx, "ana", "Programación", "golang"); err != nil {
		t.Fatal(err)
	}
	h.bg.Wait()
	a, _ := sim.counts("/a")
	if gn, _ := sim.counts("/gn/search"); a != 1 || gn != 1 {
		t.Fatalf("lecturas: %d del medio y %d del interés", a, gn)
	}
}

// Las dos versiones de la app valen para la misma base: la anterior no conoce
// los campos nuevos del estado de un feed y, al escribirlo, los quita.
func TestFeedStateOldVersion(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	st, u := h.svc.store, h.news.URL+"/a.xml"
	st.feedChecked(ctx, u, feedData{Title: "Medio", ETag: `"x"`, Full: time.Now()}, time.Now())
	type oldData struct {
		Title string `json:"title,omitempty"`
		Error string `json:"error,omitempty"`
	}
	var sealed []byte
	var d oldData
	st.db.QueryRow(ctx, `SELECT sealed FROM feeds WHERE key = $1`, feedKey(st.box, u)).Scan(&sealed)
	if err := st.box.OpenJSON(sealFeedState, sealed, &d); err != nil || d.Title != "Medio" {
		t.Fatalf("la anterior no lo lee: %+v %v", d, err)
	}
	sealed, _ = st.box.SealJSON(sealFeedState, d)
	if _, err := st.db.Exec(ctx, `UPDATE feeds SET sealed = $1`, sealed); err != nil {
		t.Fatal(err)
	}
	if f := newStore(st.db, st.box).feedState(ctx, u); f.Title != "Medio" || f.ETag != "" || !f.Full.IsZero() || f.ok.IsZero() {
		t.Fatalf("tras volver a esta: %+v", f)
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Un feed que hace entrar en pánico al lector cuenta como fallido, y los demás se leen:
// los de otros medios, que van en goroutines, y los de Reddit. Sin app.Safe, este test no
// falla, se cae entero, y en el móvil se llevaría a todas las apps del proceso.
func TestPanickingFeedIsAFailedFeed(t *testing.T) {
	ctx := t.Context()
	start := time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)
	h, sim := newSimulation(t, start)
	for _, p := range []string{"/a", "/b", "/c", "/hn", "/reddit/r/golang/top/.rss"} {
		sim.handle(p, func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, rss("Medio", entryAt("Noticia de "+p, "https://a.example"+p, "", start)))
		})
	}
	urls, err := h.svc.store.feedURLs(ctx)
	if err != nil || len(urls) != 5 {
		t.Fatalf("feeds: %v %v", urls, err)
	}
	real := h.svc.fetch.http.Transport
	for _, bad := range []string{"/b", "/reddit/r/golang/top/.rss"} {
		h.svc.fetch.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == bad {
				panic("un feed raro")
			}
			return real.RoundTrip(r)
		})
		h.svc.collect(ctx, readAll)
		states, err := h.svc.store.feedStates(ctx, urls)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range urls {
			if failed := strings.Contains(u, bad); failed != (states[u].Error != "") {
				t.Errorf("con %s roto, %s: %q", bad, u, states[u].Error)
			}
		}
		sim.advance(collectEvery)
	}
}
