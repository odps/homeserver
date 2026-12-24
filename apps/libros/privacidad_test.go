package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
)

// recorder apunta las peticiones que salen hacia las webs de fuera.
type recorder struct {
	mu   sync.Mutex
	urls []string
}

func (r *recorder) add(u *url.URL) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, _ := url.QueryUnescape(u.String())
	r.urls = append(r.urls, s)
}

func (r *recorder) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.urls, "\n")
}

// syncBuffer es un log que se puede leer mientras otros escriben.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func uploadBook(t *testing.T, h *harness, name string, meta map[string]any) Book {
	t.Helper()
	status, out := h.upload(t, name, zipBytes(t, map[string]string{"mimetype": "application/epub+zip", "x": name}), meta)
	if status != http.StatusCreated {
		t.Fatalf("subida: %d %s", status, out["error"])
	}
	var b Book
	json.Unmarshal(out["book"], &b)
	return b
}

// De un libro privado no sale nada hacia Open Library ni Google Books si no
// lo pide alguien: ni al subirlo, ni en la vuelta periódica, ni si se hizo
// privado mientras esperaba.
func TestPrivateBooksAreNotLookedUp(t *testing.T) {
	src := fakeSources(t, nil)
	rec := &recorder{}
	inner := src.Config.Handler
	src.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r.URL)
		inner.ServeHTTP(w, r)
	})
	h := newHarness(t)
	h.api.catalog = testCatalog(src)
	h.api.metaQueue = make(chan int64, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	byTitle := uploadBook(t, h, "a.epub", map[string]any{"title": "Diario secreto", "authors": []string{"Autora Oculta"}})
	byISBN := uploadBook(t, h, "b.epub", map[string]any{"title": "Otro privado", "isbn": "9780306406157"})
	h.api.fillRound(ctx, 0)
	if got := rec.all(); got != "" {
		t.Fatalf("la vuelta periódica busca libros privados:\n%s", got)
	}

	// La cola va en orden: cuando el compartido está, los privados ya han pasado.
	shared := uploadBook(t, h, "c.epub", map[string]any{"title": "Don Quijote", "authors": []string{"Cervantes"}, "visibility": "compartido"})
	done := make(chan struct{})
	go func() { h.api.metaWorker(ctx); close(done) }()
	who := app.Identity{User: h.user, Role: h.role}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if b, _ := h.api.store.get(ctx, who, shared.ID); b.ISBN != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("el libro compartido no se completa solo")
		}
	}
	cancel()
	<-done
	got := rec.all()
	if !strings.Contains(got, "Don Quijote") {
		t.Fatalf("no se ha buscado el compartido:\n%s", got)
	}
	for _, s := range []string{"secreto", "Oculta", "Otro privado", "9780306406157"} {
		if strings.Contains(got, s) {
			t.Fatalf("sale %q de un libro privado:\n%s", s, got)
		}
	}

	// Se hace privado entre que se apunta y le toca.
	before := rec.all()
	h.do(t, "PATCH", "/api/books/"+itoa(shared.ID), map[string]any{"title": "Don Quijote", "visibility": "privado"})
	h.api.fillOne(context.Background(), shared.ID)
	if rec.all() != before {
		t.Fatal("se busca un libro que ya es privado")
	}

	// Al compartirlo entra en la vuelta, y pedirlo a mano sigue funcionando.
	h.do(t, "PATCH", "/api/books/"+itoa(byISBN.ID), map[string]any{"title": "Otro privado", "isbn": "9780306406157", "visibility": "compartido"})
	h.api.fillRound(context.Background(), 0)
	if got := rec.all(); !strings.Contains(got, "9780306406157") || strings.Contains(got, "secreto") {
		t.Fatalf("tras compartir uno de los dos:\n%s", got)
	}
	if resp := h.do(t, "GET", "/api/meta/buscar?"+url.Values{"title": {byTitle.Title}}.Encode(), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("búsqueda a mano: %d", resp.StatusCode)
	}
	if !strings.Contains(rec.all(), "Diario secreto") {
		t.Fatal("la búsqueda a mano no llega a la fuente")
	}
}

// Ni títulos, ni autores, ni nombres de fichero, ni ISBN en el log, tampoco
// cuando fallan las webs de fuera (los errores de red llevan la URL).
func TestLogsWithoutTitles(t *testing.T) {
	var out syncBuffer
	log := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h := newHarness(t)
	h.api.log = log
	sv, chapters := newTestSeries(t, h)
	sv.log = log
	src := fakeSources(t, zipBytes(t, map[string]string{"mimetype": "application/epub+zip"}))
	inner := src.Config.Handler
	src.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" { // el EPUB que exporta Wikisource
			w.Write(zipBytes(t, map[string]string{"mimetype": "application/epub+zip", "x": "wikisource"}))
			return
		}
		inner.ServeHTTP(w, r)
	})
	h.api.catalog = testCatalog(src)
	ctx := context.Background()

	b := uploadBook(t, h, "CANARIO-fichero.epub", map[string]any{"title": "CANARIO titulo", "authors": []string{"CANARIO autor"}, "visibility": "compartido"})
	h.api.fillOne(ctx, b.ID)
	q := uploadBook(t, h, "CANARIO2.epub", map[string]any{"title": "Don Quijote", "authors": []string{"Cervantes"}, "visibility": "compartido"})
	h.api.fillOne(ctx, q.ID)
	h.do(t, "POST", "/api/catalog/import", map[string]any{"source": "gutenberg", "id": "2000"})
	// En Wikisource el id es el título.
	if resp := h.do(t, "POST", "/api/catalog/import", map[string]any{"source": "wikisource", "id": "es:CANARIO importado"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("importar de Wikisource: %d", resp.StatusCode)
	}
	h.do(t, "POST", "/api/series", map[string]string{"source": "asura", "id": "killer-pietro"})
	*chapters = 4
	h.api.store.db.Exec(ctx, `UPDATE comic_series SET checked_at = now() - interval '1 hour'`)
	wctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { sv.watch(wctx, 30*time.Minute); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(out.String(), "capítulos nuevos"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no se registra el capítulo nuevo")
		}
	}
	stop()
	<-done

	// Todo lo de fuera caído, y el fichero del libro perdido.
	src.Close()
	h.do(t, "GET", "/api/meta/buscar?title=CANARIO+titulo&author=CANARIO", nil)
	h.do(t, "GET", "/api/catalog/search?source=gutenberg&q=CANARIO&lang=es", nil)
	h.do(t, "GET", "/api/isbn/9780306406157", nil)
	h.do(t, "POST", "/api/catalog/import", map[string]any{"source": "wikisource", "id": "es:CANARIO obra"})
	h.api.store.resetMetaChecked(ctx, b.ID)
	h.api.fillRound(ctx, 0)
	h.files.remove(b)
	h.do(t, "GET", "/api/books/"+itoa(b.ID)+"/file", nil)
	h.do(t, "DELETE", "/api/books/"+itoa(b.ID), nil)

	got := out.String()
	for _, msg := range []string{"libro añadido", "datos del libro mejorados", "libro importado", "serie seguida", "catálogo", "completar datos", "libro borrado"} {
		if !strings.Contains(got, msg) {
			t.Errorf("la prueba no pasa por «%s»", msg)
		}
	}
	for _, s := range []string{"CANARIO", "Quijote", "Cervantes", "9780306406157", "ietro", b.SHA256, "http://"} {
		if strings.Contains(got, s) {
			t.Errorf("el log lleva %q", s)
		}
	}
	if t.Failed() {
		t.Log(got)
	}
}

// Las respuestas no cuentan errores internos: ni direcciones de fuera, ni
// rutas del disco, ni lo que diga PostgreSQL.
func TestErrorsWithoutInternals(t *testing.T) {
	h := newHarness(t)
	src := fakeSources(t, nil)
	h.api.catalog = testCatalog(src)
	b := uploadBook(t, h, "a.epub", map[string]any{"title": "Don Quijote"})
	u, _ := url.Parse(src.URL)
	ref := h.api.catalog.rememberCover(src.URL + "/cover.jpg")
	src.Close()
	check := func(what, body string, internals ...string) {
		t.Helper()
		for _, s := range append(internals, u.Host, "dial", "http://", "refused", "SQLSTATE", "closed") {
			if strings.Contains(body, s) {
				t.Errorf("%s cuenta %q: %s", what, s, body)
			}
		}
	}
	body := func(resp *http.Response, want int) string {
		t.Helper()
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Errorf("estado %d, quiero %d: %s", resp.StatusCode, want, data)
		}
		return string(data)
	}
	check("ISBN", body(h.do(t, "GET", "/api/isbn/9780306406157", nil), http.StatusBadGateway))
	check("búsqueda", body(h.do(t, "GET", "/api/meta/buscar?title=x", nil), http.StatusBadGateway))
	check("portada", body(h.do(t, "PUT", "/api/books/"+itoa(b.ID)+"/cover?ref="+ref, nil), http.StatusBadGateway))

	sess, _ := mcpSession(t, h.api, seriesStore{h.api.store.db})
	tool := func(name string, args map[string]any) string {
		t.Helper()
		res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || !res.IsError {
			t.Fatalf("%s debería fallar: %v", name, err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	if got := tool("libros_catalogo_buscar", map[string]any{"texto": "x"}); got != errUpstream.Error() {
		t.Errorf("tool con la fuente caída: %q", got)
	}
	if got := tool("libros_estado", map[string]any{"id": 1, "estado": "otro"}); !strings.Contains(got, "estado no válido") {
		t.Errorf("un error de quien pregunta sí se explica: %q", got)
	}

	// Una web que contesta algo que no es JSON.
	bad := testCatalog(fakeSources(t, nil))
	bad.urls.OpenLibrary += "/cover.jpg?"
	bad.urls.GoogleBooks += "/cover.jpg?"
	h.api.catalog = bad
	check("respuesta rara", body(h.do(t, "GET", "/api/isbn/9780306406157", nil), http.StatusBadGateway), "invalid character")

	// Sin sitio donde dejar la subida: la ruta no sale.
	dir := h.files.dir
	h.api.files.dir += "-no-existe"
	status, out := h.upload(t, "b.epub", []byte("%PDF-1.7"), nil)
	if status != http.StatusInternalServerError || string(out["error"]) != `"error interno"` {
		t.Errorf("disco: %d %s", status, out["error"])
	}
	h.api.files.dir = dir

	// La base de datos caída, por la web y por MCP.
	h.api.store.db.Exec(context.Background(), `DROP TABLE books CASCADE`)
	check("web sin tabla", body(h.do(t, "GET", "/api/books", nil), http.StatusInternalServerError), "books")
	if got := tool("libros_buscar", map[string]any{"texto": "x"}); got != "error interno" {
		t.Errorf("tool sin tabla: %q", got)
	}
}
