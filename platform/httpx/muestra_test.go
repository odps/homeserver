package httpx

import (
	"embed"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"testing"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/ui"
)

// Una app entera de ejemplo, con lo que pone una de verdad: su nombre, su acento, sus
// pestañas y sus páginas. La página de inicio es la hoja de componentes. Para verla:
//
//	HS_VER=127.0.0.1:8899 go test ./platform/httpx -run TestMuestra -timeout 0

//go:embed testdata/web
var testFS embed.FS

type pageData struct {
	ui.Page
	ID      int64
	Text    string
	Month   ui.Months
	Options []ui.Option
	Chart   *ui.BarChart
}

func testApp() ui.App {
	web, _ := fs.Sub(testFS, "testdata")
	return ui.App{
		Title:  "Notas",
		Accent: ui.Accent{Light: "#1f6a66", Dark: "#72d1c8"},
		Tabs: []ui.Tab{
			{Key: "movimientos", Label: "Movimientos", Path: "/", Icon: `<path d="M9 6.5h11M9 12h11M9 17.5h11"/><path d="M4.5 6.5h.01M4.5 12h.01M4.5 17.5h.01"/>`},
			{Key: "presupuesto", Label: "Presupuesto", Path: "/vacia", Icon: `<path d="M4 19.5h16"/><path d="M6.5 16V11M11 16V6.5M15.5 16v-4M20 16V9"/>`},
			{Key: "suscripciones", Label: "Suscripciones", Path: "/suscripciones", Icon: `<path d="M4.5 11a7.5 7.5 0 0 1 13-4.5l2 2"/><path d="M19.5 4v4.5H15"/><path d="M19.5 13a7.5 7.5 0 0 1-13 4.5l-2-2"/><path d="M4.5 20v-4.5H9"/>`},
			{Key: "categorias", Label: "Categorías", Path: "/categorias", Icon: `<path d="M3.5 12.2V4.5a1 1 0 0 1 1-1h7.7l8.3 8.3-8.7 8.7z"/><circle cx="8.3" cy="8.3" r="1.6"/>`},
		},
		Foot:    "Tus notas, cifradas en tu servidor.",
		Web:     web,
		Flashes: map[string]string{"guardado": "Guardado.", "borrado": "Borrado."},
	}
}

type testWeb struct {
	site  *Site
	saved string // lo último guardado
}

func euros(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) + " €" }

func (w *testWeb) list(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	chart := ui.Bars{Label: "Gastos e ingresos de los últimos meses, en euros", Note: "−8 % en gastos frente a octubre",
		Series: []ui.Series{{Name: "Gastos", Class: "out"}, {Name: "Ingresos", Class: "in"}},
		Tick:   func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }, Value: euros,
		Groups: []ui.BarGroup{
			{Label: "jun", Title: "junio de 2026", Values: []float64{1520, 2100}}, {Label: "jul", Title: "julio de 2026", Values: []float64{1890, 2100}},
			{Label: "ago", Title: "agosto de 2026", Values: []float64{2240, 0}}, {Label: "sept", Title: "septiembre de 2026", Values: []float64{1310, 2150}},
			{Label: "oct", Title: "octubre de 2026", Values: []float64{1396, 2150}}, {Label: "nov", Title: "noviembre de 2026", Now: true, Values: []float64{1284.5, 2150}},
		}}
	d := &pageData{Page: ui.Page{Tab: "movimientos"}, Month: ui.Months{Label: "Noviembre", Prev: "?mes=2026-10", Next: "?mes=2026-12"},
		Options: []ui.Option{{Key: "1", Label: "Comida", Selected: true}, {Key: "2", Label: "Casa"}}, Chart: chart.Chart()}
	if r.URL.Query().Get("mal") != "" {
		d.Error, d.Field, d.Status = app.Bad("El importe no es un número."), "importe", http.StatusUnprocessableEntity
	}
	return w.site.Render(rw, r, "muestra.html", d)
}

func (w *testWeb) note(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	if ID(r) > 100 {
		return app.ErrNotFound
	}
	return w.site.Render(rw, r, "nota.html", &pageData{Tab: "movimientos", Title: "Editar", ID: ID(r), Text: "Regar las plantas <b>de " + who.User + "</b>"})
}

func (w *testWeb) save(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	w.saved = r.PostForm.Get("texto")
	return Back(rw, r, "/?mes=2026-11#hoy", "guardado")
}

func (w *testWeb) remove(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	w.saved = "borrada " + strconv.FormatInt(ID(r), 10)
	return Back(rw, r, "/", "borrado")
}

// newTestWeb monta la app de ejemplo como la montaría su Setup.
func newTestWeb(t *testing.T, a ui.App, log io.Writer) (*testWeb, http.Handler) {
	t.Helper()
	env := &app.Env{Mux: http.NewServeMux(), Log: slog.New(slog.NewTextHandler(log, nil))}
	site, err := New(env, a)
	if err != nil {
		t.Fatal(err)
	}
	w := &testWeb{site: site}
	site.Get("/{$}", w.list)
	site.Get("/vacia", func(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
		return site.Render(rw, r, "vacia.html", &pageData{Tab: "presupuesto", Title: "Presupuesto"})
	})
	site.Get("/nota/{id}", w.note)
	site.Post("/nota/{id}", w.save)
	site.Delete("/nota/{id}", w.remove)
	site.Get("/rota", func(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
		return site.Render(rw, r, "rota.html", &pageData{})
	})
	site.Get("/falla", func(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
		_, err := strconv.Atoi("secreto de " + who.User)
		return errors.Join(errors.New("leer la nota"), err)
	})
	// Como las apps que aún no usan Handler.
	site.HandleFunc("GET /antigua/{que}", site.User(func(rw http.ResponseWriter, r *http.Request, who app.Identity) {
		switch r.PathValue("que") {
		case "grande":
			http.Error(rw, "La foto pesa demasiado.", http.StatusRequestEntityTooLarge)
		case "interno":
			http.Error(rw, "pq: fallo en 10.0.0.1", http.StatusInternalServerError)
		case "json":
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(http.StatusBadRequest)
			io.WriteString(rw, `{"error":"fecha"}`)
		default:
			http.Error(rw, "No existe.", http.StatusNotFound)
		}
	}))
	return w, env.Mux
}

func TestMuestra(t *testing.T) {
	a := testApp()
	a.JS = true
	_, h := newTestWeb(t, a, os.Stderr)
	apptest.See(t, "/notas", "Marta", h)
}
