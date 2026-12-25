package libros

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/version"
)

// recorded es una biblioteca con las fuentes de mentira, que apunta lo que les
// llega y con qué User-Agent.
func recorded(t *testing.T) (*harness, *recorder, func() string) {
	t.Helper()
	src := fakeSources(t, nil)
	rec := &recorder{}
	agents := &recorder{}
	inner := src.Config.Handler
	src.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r.URL)
		agents.mu.Lock()
		agents.urls = append(agents.urls, r.UserAgent())
		agents.mu.Unlock()
		inner.ServeHTTP(w, r)
	})
	h := newHarness(t)
	h.api.catalog = testCatalog(src)
	h.api.metaQueue = make(chan metaJob, 8)
	return h, rec, agents.all
}

// «Buscar datos en internet» completa un libro privado cuando lo pide su dueño,
// y nadie más puede pedirlo.
func TestLookUpPrivateBookOnRequest(t *testing.T) {
	h, rec, agents := recorded(t)
	h.as("eva", "user")
	b := uploadBook(t, h, "a.epub", map[string]any{"title": "Don Quijote", "authors": []string{"Cervantes"}})
	raro := uploadBook(t, h, "b.epub", map[string]any{"title": "Un libro que no existe", "authors": []string{"Nadie"}})
	path := "/api/books/" + itoa(b.ID) + "/datos"

	// Ni otra persona ni el administrador: para ellos el libro no existe.
	for user, role := range map[string]string{"luis": "user", "ana": "admin"} {
		h.as(user, role)
		if resp := h.do(t, "POST", path, nil); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("lo busca %s: %d", user, resp.StatusCode)
		}
	}
	if got := rec.all(); got != "" {
		t.Fatalf("ha salido algo sin pedirlo su dueño:\n%s", got)
	}

	h.as("eva", "user")
	type answer struct {
		Found bool
		Book  Book
	}
	resp := h.do(t, "POST", path, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("al pulsarlo: %d", resp.StatusCode)
	}
	got := decode[answer](t, resp)
	if !got.Found || got.Book.Description == nil || got.Book.ISBN == nil || got.Book.Visibility != "privado" {
		t.Fatalf("datos: %+v", got)
	}
	if !strings.Contains(rec.all(), "Don Quijote") || strings.Contains(rec.all(), "no existe") {
		t.Fatalf("peticiones:\n%s", rec.all())
	}
	if none := decode[answer](t, h.do(t, "POST", "/api/books/"+itoa(raro.ID)+"/datos", nil)); none.Found || none.Book.ID != raro.ID || none.Book.Description != nil {
		t.Fatalf("sin un resultado claro: %+v", none)
	}
	for _, ua := range strings.Split(agents(), "\n") {
		if ua != version.UserAgent {
			t.Fatalf("User-Agent %q", ua)
		}
	}

	// Uno compartido lo ven todos, pero solo lo cambia quien lo subió (o un admin).
	shared := uploadBook(t, h, "c.epub", map[string]any{"title": "Don Quijote", "authors": []string{"Cervantes"}, "visibility": "compartido"})
	h.as("luis", "user")
	if resp := h.do(t, "POST", "/api/books/"+itoa(shared.ID)+"/datos", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("uno compartido de otra persona: %d", resp.StatusCode)
	}
}

// Al subir, la opción marcada busca los datos de ese libro aunque sea privado; sin
// marcar no sale nada, aunque se suban a la vez.
func TestUploadAsksToLookUp(t *testing.T) {
	h, rec, _ := recorded(t)
	uploadBook(t, h, "a.epub", map[string]any{"title": "Diario secreto", "authors": []string{"Autora Oculta"}})
	asked := uploadBook(t, h, "b.epub", map[string]any{"title": "Don Quijote", "authors": []string{"Cervantes"}, "lookup": true})
	uploadBook(t, h, "c.epub", map[string]any{"title": "Otro secreto", "lookup": false})
	if asked.Visibility != "privado" {
		t.Fatalf("visibilidad: %s", asked.Visibility)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.api.metaWorker(ctx); close(done) }()
	who := app.Identity{User: h.user, Role: h.role}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if b, _ := h.api.store.get(ctx, who, asked.ID); b.ISBN != nil && len(h.api.metaQueue) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no se completa el libro para el que se ha pedido")
		}
	}
	cancel()
	<-done
	h.api.fillRound(context.Background(), 0)
	if got := rec.all(); !strings.Contains(got, "Don Quijote") || strings.Contains(got, "secreto") || strings.Contains(got, "Oculta") {
		t.Fatalf("peticiones:\n%s", got)
	}
}

// Las consultas de las series de cómic siguen presentándose como siempre: cambiar
// algo de ellas está pendiente de decidir.
func TestComicUserAgentUnchanged(t *testing.T) {
	agents := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case agents <- r.UserAgent():
		default:
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	sv, err := newSeriesService(newHarness(t).api.store.db, t.TempDir(), seriesURLs{AsuraAPI: srv.URL, AsuraSite: srv.URL, FlameSite: srv.URL, FlameCDN: srv.URL},
		[]string{u.Hostname()}, true, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for name, src := range sv.sources {
		src.search(context.Background(), seriesQuery{Q: "x", Page: 1})
		if ua := <-agents; ua != "homeserver-libros/1.0 (biblioteca personal; +https://github.com/odps/homeserver)" {
			t.Errorf("%s: User-Agent %q", name, ua)
		}
	}
}
