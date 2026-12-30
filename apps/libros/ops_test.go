package libros

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
)

type obj = map[string]any

const (
	uidA = "019b5a60-7c1e-7d44-9f0a-3b1c5e7a9d21"
	uidB = "019b5a60-7c1e-7d44-9f0a-3b1c5e7a9d22"
	uidC = "019b5a60-7c1e-7d44-9f0a-3b1c5e7a9d23"
	cfi  = "epubcfi(/6/8!/4/2/6,/1:0,/3:120)"
)

var nowAPI = time.Date(2026, 11, 9, 20, 0, 0, 0, time.UTC)

// opsHarness es la app con su API y el reloj parado en nowAPI.
type opsHarness struct {
	*harness
	env    *app.Env
	clock  *apptest.Clock
	series seriesStore
}

func newOpsHarness(t *testing.T) *opsHarness {
	t.Helper()
	env, logs := apptest.NewEnv(t, Spec())
	f, err := newFiles(env.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	a := &api{store: store{env.DB}, files: f, log: env.Log}
	h := &opsHarness{&harness{files: f, api: a, user: "ana", role: "usuario"}, env, apptest.NewClock(nowAPI), newSeriesStore(env.DB)}
	a.routes(env.Mux)
	reg := newOps(env, a.store, h.series, h.clock.Now)
	reg.Mount()
	addFiles(env.Mux, reg, a)
	h.srv = httptest.NewServer(env.Mux)
	t.Cleanup(h.srv.Close)
	t.Cleanup(func() {
		for _, s := range []string{"quijote", "Quijote", "epubcfi"} {
			if strings.Contains(logs.String(), s) {
				t.Errorf("el log cuenta qué se lee: %s", s)
			}
		}
	})
	return h
}

func (h *opsHarness) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := h.env.DB.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// add sube un libro y le pone un id y unas fechas que no cambian.
func (h *opsHarness) add(t *testing.T, uid, name string, meta obj) Book {
	t.Helper()
	b := uploadBook(t, h.harness, name, meta)
	h.exec(t, `UPDATE books SET uid = $2, added_at = $3, updated_at = $3 WHERE id = $1`, b.ID, uid, nowAPI.AddDate(0, -1, 0))
	b.UID = uid
	return b
}

func (h *opsHarness) call(t *testing.T, user, op string, in any, want int, header ...string) (string, http.Header) {
	t.Helper()
	code, head, body := apptest.API(t, h.srv.URL, user, op, in, header...)
	if code != want {
		t.Fatalf("%s: %d, y no %d: %s", op, code, want, body)
	}
	return body, head
}

// book es el libro de una respuesta; nil, si no viene.
func bookIn(t *testing.T, body string) *bookDTO {
	t.Helper()
	var out bookOut
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	return out.Book
}

func at(ago time.Duration) time.Time { return nowAPI.Add(-ago) }

func reading(uid, device string, fraction float32, at time.Time) obj {
	return obj{"id": uid, "location": cfi, "fraction": fraction, "label": "Capítulo 3", "device_id": device, "device": "El " + device, "at": at}
}

// Gana la lectura más reciente, llegue cuando llegue, y la web y la app ven el mismo sitio.
func TestProgressOp(t *testing.T) {
	h := newOpsHarness(t)
	b := h.add(t, uidA, "quijote.epub", obj{"title": "Don Quijote", "visibility": "compartido"})
	save := func(user, device string, fraction float32, at time.Time) *bookDTO {
		t.Helper()
		body, _ := h.call(t, user, "progress.save", reading(uidA, device, fraction, at), 200)
		return bookIn(t, body)
	}
	if d := save("ana", "movil", 0.4, at(time.Hour)); d.Status != "reading" || d.Progress.Fraction != 0.4 || d.Progress.Location != cfi || !d.Progress.At.Equal(at(time.Hour)) {
		t.Fatalf("la primera: %+v", d.Progress)
	}
	// Lo viejo que llega tarde, del mismo móvil o de otro, no la mueve; lo nuevo sí, aunque sea
	// para atrás.
	for _, device := range []string{"movil", "tableta"} {
		if d := save("ana", device, 0.9, at(2*time.Hour)); d.Progress.Fraction != 0.4 || d.Progress.DeviceID != "movil" {
			t.Fatalf("una lectura de antes gana: %+v", d.Progress)
		}
	}
	if d := save("ana", "tableta", 0.1, at(time.Minute)); d.Progress.Fraction != 0.1 || d.Progress.Device != "El tableta" {
		t.Fatalf("la de después no gana: %+v", d.Progress)
	}
	// Un reloj adelantado se acerca a ahora: no gana a lo que se lea después.
	if d := save("ana", "movil", 0.5, nowAPI.AddDate(1, 0, 0)); !d.Progress.At.Equal(nowAPI) {
		t.Fatalf("hora futura: %v", d.Progress.At)
	}
	// La web guarda y la app lo ve, y al revés.
	h.exec(t, `UPDATE progress SET updated_at = updated_at - interval '1 day'`)
	h.do(t, "PUT", "/api/books/"+itoa(b.ID)+"/progress", obj{"device_id": "pc", "device_name": "PC", "location": "epubcfi(/6/20)", "fraction": 0.7, "updated_at": nowAPI})
	body, _ := h.call(t, "ana", "book.get", obj{"id": uidA}, 200)
	if d := bookIn(t, body); d.Progress.Location != "epubcfi(/6/20)" || d.Progress.DeviceID != "pc" {
		t.Fatalf("lo de la web: %+v", d.Progress)
	}
	h.clock.Add(time.Hour)
	save("ana", "movil", 0.75, h.clock.Now())
	if web := decode[struct{ Book Book }](t, h.do(t, "GET", "/api/books/"+itoa(b.ID), nil)); web.Book.Last.Location != cfi || web.Book.Last.Fraction != 0.75 {
		t.Fatalf("la web no ve lo de la app: %+v", web.Book.Last)
	}

	// Es de cada persona, aunque el libro sea de las dos.
	body, _ = h.call(t, "luis", "book.get", obj{"id": uidA}, 200)
	if d := bookIn(t, body); d.Progress != nil || d.Status != "pending" {
		t.Fatalf("luis ve por dónde va ana: %+v", d)
	}
	save("luis", "movil", 0.2, h.clock.Now())
	body, _ = h.call(t, "ana", "book.get", obj{"id": uidA}, 200)
	if d := bookIn(t, body); d.Progress.Fraction != 0.75 {
		t.Fatalf("luis mueve a ana: %+v", d.Progress)
	}

	for name, change := range map[string]obj{
		"sin CFI, que en la web se abriría por el principio": {"location": "página 40"},
		"sin sitio":       {"location": ""},
		"larguísimo":      {"location": "epubcfi(/" + strings.Repeat("6", 2000) + ")"},
		"pasa de 1":       {"fraction": 1.1},
		"sin dispositivo": {"device_id": " "},
	} {
		in := reading(uidA, "movil", 0.5, nowAPI)
		for k, v := range change {
			in[k] = v
		}
		if body, _ := h.call(t, "ana", "progress.save", in, 400); !strings.Contains(body, "invalid_input") {
			t.Errorf("%s: %s", name, body)
		}
	}
	// Un cero dentro de un texto no lo guarda PostgreSQL: la app lo repetiría sin fin.
	in := reading(uidA, "movil", 0.8, h.clock.Now().Add(time.Second))
	in["label"] = "Cap\x00ítulo"
	h.call(t, "ana", "progress.save", in, 200)
}

func TestMarkOp(t *testing.T) {
	h := newOpsHarness(t)
	b := h.add(t, uidA, "quijote.epub", obj{"title": "Don Quijote"})
	mark := func(status string, at time.Time) string {
		t.Helper()
		body, _ := h.call(t, "ana", "book.mark", obj{"id": uidA, "status": status, "at": at}, 200)
		return bookIn(t, body).Status
	}
	// Todo llega horas después de hacerlo sin red, con un favorito puesto en medio, que no dice
	// nada del estado.
	h.do(t, "PUT", "/api/books/"+itoa(b.ID)+"/favorito", obj{"favorite": true})
	if got := mark("read", at(9*time.Hour)); got != "read" {
		t.Fatalf("el favorito cuenta como estado: %s", got)
	}
	mark("pending", at(8*time.Hour))
	body, _ := h.call(t, "ana", "progress.save", reading(uidA, "tableta", 0.2, at(10*time.Hour)), 200)
	if got := bookIn(t, body).Status; got != "pending" {
		t.Fatalf("leer antes de dejarlo pendiente lo cambia: %s", got)
	}
	h.call(t, "ana", "progress.save", reading(uidA, "movil", 1, at(6*time.Hour)), 200)
	if got := mark("read", at(5*time.Hour)); got != "read" {
		t.Fatalf("acabado sin red: %s", got)
	}
	var finished time.Time
	if err := h.env.DB.QueryRow(t.Context(), `SELECT finished_at FROM reading`).Scan(&finished); err != nil || !finished.Equal(at(5*time.Hour)) {
		t.Fatalf("acabado a las %v (%v)", finished, err)
	}
	if got := mark("pending", at(7*time.Hour)); got != "read" {
		t.Fatalf("lo de antes gana: %s", got)
	}
	if got := mark("reading", at(time.Hour)); got != "reading" {
		t.Fatalf("lo de después no gana: %s", got)
	}
	// En el orden que llegue, queda lo mismo: leer después de dejarlo pendiente es leer, y leer
	// después de acabarlo no quita el «leído».
	for _, c := range [][3]string{{"reading", "pending", "reading"}, {"pending", "pending", "reading"}, {"pending", "read", "read"}, {"reading", "read", "read"}} {
		for _, late := range []bool{false, true} {
			h.exec(t, `DELETE FROM reading`)
			h.exec(t, `DELETE FROM progress`)
			mark(c[0], at(4*time.Hour))
			if !late {
				mark(c[1], at(3*time.Hour))
			}
			h.call(t, "ana", "progress.save", reading(uidA, "tableta", 0.3, at(2*time.Hour)), 200)
			if late {
				mark(c[1], at(3*time.Hour))
			}
			body, _ := h.call(t, "ana", "book.get", obj{"id": uidA}, 200)
			if got := bookIn(t, body).Status; got != c[2] {
				t.Errorf("de %s a %s y luego leer (la marca llega tarde: %v): %s", c[0], c[1], late, got)
			}
		}
	}
	// La web es ahora: gana siempre.
	mark("read", nowAPI)
	h.exec(t, `UPDATE reading SET updated_at = now() + interval '4 minutes'`)
	if got := decode[Book](t, h.do(t, "PUT", "/api/books/"+itoa(b.ID)+"/status", obj{"status": "pendiente"})); got.Status != "pendiente" {
		t.Fatalf("la web no puede: %s", got.Status)
	}
	h.call(t, "ana", "book.mark", obj{"id": uidA, "status": "leido", "at": nowAPI}, 400)
}

// Lo que se escribe se puede repetir, lo que ya no está no es un error, y lo de otra persona no
// existe.
func TestRepeatGoneAndOthers(t *testing.T) {
	h := newOpsHarness(t)
	b := h.add(t, uidA, "quijote.epub", obj{"title": "Don Quijote", "authors": []string{"Cervantes"}})
	key := []string{"Idempotency-Key", "la-misma-clave-0001"}
	in := reading(uidA, "movil", 0.4, at(time.Hour))
	first, _ := h.call(t, "ana", "progress.save", in, 200, key...)
	h.call(t, "ana", "progress.save", reading(uidA, "movil", 0.6, at(time.Minute)), 200)
	again, head := h.call(t, "ana", "progress.save", in, 200, key...)
	if again != first || head.Get("Idempotent-Replayed") != "true" {
		t.Errorf("repetida: %s", again)
	}
	h.call(t, "ana", "progress.save", reading(uidA, "movil", 0.7, at(time.Hour)), 422, key...)
	// Lo contestado se guarda cifrado.
	apptest.NoPlain(t, h.env.DB, "idempotency", "Quijote", "Cervantes", "epubcfi", "Capítulo", "movil")

	mark := obj{"id": uidA, "status": "read", "at": nowAPI}
	for _, op := range []string{"library.get", "book.list"} {
		if body, _ := h.call(t, "luis", op, obj{}, 200); strings.Contains(body, "Quijote") {
			t.Errorf("%s: luis ve lo de ana", op)
		}
		h.call(t, "", op, obj{}, 401)
	}
	h.call(t, "luis", "book.get", obj{"id": uidA}, 404)
	for op, in := range map[string]obj{"progress.save": in, "book.mark": mark} {
		if body, _ := h.call(t, "luis", op, in, 200); body != `{}` {
			t.Errorf("%s de luis en un libro de ana: %s", op, body)
		}
	}
	var n int
	h.env.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM progress WHERE username = 'luis') + (SELECT count(*) FROM reading WHERE username = 'luis')`).Scan(&n)
	if n != 0 {
		t.Error("ha guardado algo de luis en un libro que no ve")
	}
	h.do(t, "DELETE", "/api/books/"+itoa(b.ID), nil)
	for op, in := range map[string]obj{"progress.save": in, "book.mark": mark} {
		if body, _ := h.call(t, "ana", op, in, 200); body != `{}` {
			t.Errorf("%s de un libro borrado: %s", op, body)
		}
	}
}

func TestListPages(t *testing.T) {
	h := newOpsHarness(t)
	h.add(t, uidA, "a.epub", obj{"title": "Uno"})
	h.add(t, uidB, "b.epub", obj{"title": "Dos"})
	h.as("luis", "usuario")
	h.add(t, uidC, "c.epub", obj{"title": "Tres", "visibility": "compartido"})
	var got []string
	cursor := ""
	for range 5 {
		in := obj{"limit": 2, "cursor": cursor}
		body, head := h.call(t, "ana", "book.list", in, 200)
		// Sin cambios no viaja otra vez, tampoco la página que trae cursor.
		h.call(t, "ana", "book.list", in, 304, "If-None-Match", head.Get("ETag"))
		var page struct {
			Items []bookDTO `json:"items"`
			Next  string    `json:"next_cursor"`
		}
		json.Unmarshal([]byte(body), &page)
		for _, b := range page.Items {
			got = append(got, b.Title)
		}
		if cursor = page.Next; cursor == "" {
			break
		}
		// Con el cursor de otra persona, cada una sigue viendo solo lo suyo.
		if body, _ := h.call(t, "luis", "book.list", obj{"cursor": cursor}, 200); body != `{"items":[]}` {
			t.Errorf("luis, con el cursor de ana: %s", body)
		}
	}
	for _, bad := range []string{"0", "-1", "x", "99999999999999999999"} {
		h.call(t, "ana", "book.list", obj{"cursor": bad}, 400)
	}
	if s := strings.Join(got, " "); s != "Tres Dos Uno" {
		t.Errorf("la lista: %s", s)
	}
	// Lo que hace otra persona en un libro compartido se nota.
	_, head := h.call(t, "ana", "book.list", obj{}, 200)
	h.exec(t, `UPDATE books SET title = 'Cuatro' WHERE uid = $1`, uidC)
	h.call(t, "ana", "book.list", obj{}, 200, "If-None-Match", head.Get("ETag"))
}

func TestFileRoutes(t *testing.T) {
	h := newOpsHarness(t)
	b := h.add(t, uidA, "quijote.epub", obj{"title": "Don Quijote"})
	get := func(user, path string, header ...string) (int, http.Header, string) {
		t.Helper()
		return apptest.Do(t, "GET", h.srv.URL+"/api/v1/file/"+path, user, nil, header...)
	}
	code, head, whole := get("ana", "book/"+uidA)
	if code != 200 || int64(len(whole)) != b.Size || contentHashOf(whole) != b.SHA256 || head.Get("ETag") != `"`+b.SHA256+`"` || !strings.HasPrefix(head.Get("Cache-Control"), "private") {
		t.Fatalf("el libro: %d, %d bytes, %v", code, len(whole), head)
	}
	// Una descarga que se corta sigue por donde iba.
	code, head, rest := get("ana", "book/"+uidA, "Range", "bytes=10-", "If-Range", `"`+b.SHA256+`"`)
	if code != 206 || rest != whole[10:] || !strings.HasPrefix(head.Get("Content-Range"), "bytes 10-") {
		t.Errorf("un trozo: %d, %d bytes, %v", code, len(rest), head)
	}
	code, head, cover := get("ana", "cover/"+uidA)
	if code != 200 || cover != string(pngPixel) || head.Get("Cache-Control") != "private, no-cache" {
		t.Errorf("la portada: %d %v", code, head)
	}
	if code, _, _ = get("ana", "cover/"+uidA, "If-None-Match", head.Get("ETag")); code != 304 {
		t.Errorf("la misma portada: %d", code)
	}
	h.exec(t, `UPDATE books SET has_cover = false`)
	for _, k := range [][2]string{{"luis", "book/" + uidA}, {"luis", "cover/" + uidA}, {"", "book/" + uidA}, {"ana", "book/" + uidB}, {"ana", "book/" + itoa(b.ID)}, {"ana", "cover/" + uidA}} {
		if code, head, body := get(k[0], k[1]); code != 404 || !strings.Contains(body, `"code":"not_found"`) || head.Get("Cache-Control") != "no-store" {
			t.Errorf("%s pide %s: %d %s", k[0], k[1], code, body)
		}
	}
}

// Los ejemplos que leen también los tests de la app de Android.
func TestFixtures(t *testing.T) {
	h := newOpsHarness(t)
	fixture := func(name, op string, in any) {
		t.Helper()
		body, _ := h.call(t, "ana", op, in, 200)
		apptest.Fixture(t, "libros", name, []byte(body))
	}
	fixture("library.get-vacia", "library.get", obj{})
	fixture("book.list-vacia", "book.list", obj{})

	h.add(t, uidA, "molinos.epub", obj{"title": "El molino de las nubes", "authors": []string{"Autora Inventada"}, "genres": []string{"Novela", "Aventuras"},
		"series": "Los molinos", "series_index": 2, "language": "es", "publisher": "Editorial Ejemplo", "published": "2019",
		"description": "Una molinera descubre que el viento le habla, y no siempre dice la verdad.", "visibility": "compartido"})
	h.add(t, uidB, "largo.epub", obj{"title": "Relación verdadera de los sucesos que acontecieron en la muy noble villa de Ejemplo, con un apéndice sobre sus fuentes, sus puentes y la costumbre de discutir por ambos",
		"authors": []string{"Primera Autora de Apellidos Larguísimos", "Segundo Autor", "Tercera Autora"}})
	h.add(t, uidC, "sin nada.epub", obj{})
	h.exec(t, `UPDATE books SET has_cover = false WHERE uid = $1`, uidC)
	h.exec(t, `UPDATE books SET sha256 = md5(title) || md5(uid::text), size = 345678 * id`) // el zip de prueba cambia cada vez
	fixture("progress.save", "progress.save", reading(uidA, "movil", 0.42, at(time.Hour)))
	fixture("progress.save-sin-libro", "progress.save", reading("019b5a60-7c1e-7d44-9f0a-3b1c5e7a9dff", "movil", 0.42, at(time.Hour)))
	h.call(t, "ana", "progress.save", obj{"id": uidB, "location": "epubcfi(/6/14)", "fraction": 0.08, "device_id": "pc", "device": "PC Windows", "at": at(48 * time.Hour)}, 200)
	fixture("book.mark", "book.mark", obj{"id": uidC, "status": "read", "at": at(24 * time.Hour)})

	who := app.Identity{User: "ana"}
	for i, title := range []string{"El faro de papel", "La torre sin puertas", "Al día"} {
		d := testComic(12)
		d.Title = title
		id, _, err := h.series.save(t.Context(), "asura", "serie-"+itoa(int64(i)), d)
		if err != nil {
			t.Fatal(err)
		}
		h.exec(t, `INSERT INTO comic_follows (username, series_id, last_read) VALUES ('ana', $1, $2)`, id, []any{10.1, nil, 12.1}[i])
		h.exec(t, `UPDATE comic_series SET latest_at = latest_at - make_interval(days => $2) WHERE id = $1`, id, i)
	}
	if list, err := h.series.followed(t.Context(), who); err != nil || len(list) != 3 {
		t.Fatal(len(list), err)
	}
	fixture("library.get", "library.get", obj{})
	fixture("book.list", "book.list", obj{})
	fixture("book.list-sigue", "book.list", obj{"limit": 1})
	fixture("book.get", "book.get", obj{"id": uidA})
	fixture("book.get-sin-datos", "book.get", obj{"id": uidC})
}

// La migración, con lo que ya había, y la versión anterior escribiendo encima.
func TestMigrationOperaciones(t *testing.T) {
	ctx := context.Background()
	schema, pool := dbtest.Schema(t)
	before := fstest.MapFS{}
	all, _ := fs.Glob(migrations, "migrations/*.sql")
	for _, p := range all {
		if p < "migrations/011" {
			b, _ := fs.ReadFile(migrations, p)
			before[p] = &fstest.MapFile{Data: b}
		}
	}
	if err := db.Migrate(ctx, pool, schema, before, "migrations"); err != nil {
		t.Fatal(err)
	}
	// Como escribe la versión anterior, que no conoce uid.
	write := func(sha, title string, at time.Time) {
		t.Helper()
		for _, q := range []string{
			`INSERT INTO books (sha256, format, file_name, size, title, authors, genres, owner, visibility) VALUES ($1, 'epub', 'a.epub', 3, $2, '{}', '{}', 'ana', 'privado')`,
			`INSERT INTO progress (book_id, username, device_id, device_name, location, fraction, updated_at)
				SELECT id, 'ana', 'pc', 'PC', 'epubcfi(/6/4)', 0.3, $3::timestamptz FROM books WHERE sha256 = $1 AND title = $2`,
			`INSERT INTO reading (book_id, username, status, updated_at) SELECT id, 'ana', 'leyendo', $3::timestamptz FROM books WHERE sha256 = $1 AND title = $2`,
		} {
			args := []any{sha, title, at}
			if strings.HasPrefix(q, "INSERT INTO books") {
				args = args[:2]
			}
			if _, err := pool.Exec(ctx, q, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("aa", "Uno", at(time.Hour))
	write("bb", "Dos", at(2*time.Hour))
	dump := func() (s string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT (SELECT string_agg((to_jsonb(b) - 'uid')::text, '|' ORDER BY id) FROM books b)
			|| (SELECT string_agg(p::text, '|' ORDER BY book_id) FROM progress p) || (SELECT string_agg(r::text, '|' ORDER BY book_id) FROM reading r)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	was := dump()
	if err := db.Migrate(ctx, pool, schema, migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	if got := dump(); got != was {
		t.Errorf("la migración cambia datos:\n%s\n%s", was, got)
	}
	write("cc", "Tres", at(0))
	st := store{pool}
	who := app.Identity{User: "ana"}
	books, err := st.page(ctx, who, 0, 10)
	if err != nil || len(books) != 3 {
		t.Fatalf("%d libros: %v", len(books), err)
	}
	seen := map[string]bool{}
	for _, b := range books {
		seen[b.UID] = true
		if same, err := st.getUID(ctx, who, b.UID); err != nil || same.ID != b.ID || same.Last.Location != "epubcfi(/6/4)" {
			t.Errorf("%s por su id: %+v %v", b.Title, same.Last, err)
		}
	}
	if len(seen) != 3 || seen[""] {
		t.Errorf("ids repetidos: %v", seen)
	}
}

func contentHashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
