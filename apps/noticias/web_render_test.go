package noticias

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestWebRender ejecuta cada plantilla con datos inventados, sin base de datos.
// Con NOTICIAS_PREVIEW_DIR escribe las páginas y lo estático en esa carpeta
// para verlas en un navegador.
func TestWebRender(t *testing.T) {
	now := time.Now()
	item := func(title, source string, others ...string) digestItem {
		return digestItem{Title: title, Link: "https://medio.example/noticia", Source: source, Others: others, Time: now.Add(-2 * time.Hour),
			Summary: "Un extracto inventado de un par de frases para ver cómo queda debajo del titular en una pantalla estrecha."}
	}
	full := digest{Day: "2026-11-09", Created: now.Add(-3 * time.Hour),
		Blocks: []summaryBlock{
			{Title: "España", Lines: []string{"El ayuntamiento de ejemplo abre un parque nuevo.", "Vuelve la lluvia el fin de semana."}},
			{Title: "El mundo", Lines: []string{"Una feria inventada bate su marca de visitantes."}}},
		Sections: []digestSection{
			{Title: "Lo más importante", Kind: "espana", Items: []digestItem{item("Abre el parque más grande de la ciudad de ejemplo", "Diario Uno", "Diario Dos", "Diario Tres"), item("Vuelve la lluvia el fin de semana", "Diario Dos"), item("Un titular bastante más largo para comprobar cómo se parte en varias líneas", "Diario Tres")}},
			{Title: "En el mundo", Kind: "mundo", Items: []digestItem{item("Una feria inventada bate su marca", "Daily Example")}},
			{Title: "Lo más votado", Kind: "red", Items: []digestItem{item("Un proyecto de ejemplo llega a su versión 2", "r/ejemplo"), item("Otro enlace inventado", "r/ejemplo")}},
		}}
	old := full
	old.Blocks, old.Summary = nil, "Resumen en un párrafo, como los de antes de los bloques."
	const feed = "https://blog.example/rss"
	ok := now.Add(-20 * time.Minute)
	settings := pageData{Name: "Ana", Tab: "ajustes", Prefs: defaultPrefs(), Reddit: "r/ejemplo",
		Topics: []topic{{ID: 1, Name: "Astronomía", Query: "telescopio", Feeds: []ownFeed{{ID: 2, URL: feed}}}},
		Feeds:  map[string]feedState{feed: {Title: "Blog de ejemplo", Error: "no contesta"}},
		Themes: []presetView{{Key: "ciencia", Name: "Ciencia", Hint: "Investigación y espacio", Enabled: true}, {Key: "cine", Name: "Cine", Hint: "Estrenos y series"}},
		Social: []presetView{{Key: "hn", Name: "Hacker News", Hint: "Lo más votado"}},
		General: []generalView{{generalSource: generalSource{Key: "uno", Name: "Diario Uno"}, Enabled: true, State: feedState{OKAt: &ok}},
			{generalSource: generalSource{Key: "dos", Name: "Daily Example", Group: "mundo"}, State: feedState{Error: "no contesta"}}}}
	saved := settings
	saved.Flash = "Ajustes guardados."

	cases := []struct {
		file, tmpl string
		data       pageData
		want       string
	}{
		{"hoy", "digest.html", pageData{Name: "Ana", Tab: "hoy", Today: true, Digest: full}, "3 medios"},
		{"hoy-vacio", "digest.html", pageData{Name: "Ana", Tab: "hoy", Today: true}, "Aún no hay noticias."},
		{"hoy-error", "digest.html", pageData{Tab: "hoy", Today: true, Error: "No se ha podido preparar."}, `role="alert"`},
		{"dia", "digest.html", pageData{Name: "Ana", Tab: "dias", Digest: old}, "como los de antes"},
		{"dias", "days.html", pageData{Name: "Ana", Tab: "dias", Days: []string{"2026-11-08", "2026-11-07"}}, "/dia/2026-11-08"},
		{"ajustes", "settings.html", settings, "Blog de ejemplo"},
		{"ajustes-guardado", "settings.html", saved, `role="status"`},
	}
	dir, base := os.Getenv("NOTICIAS_PREVIEW_DIR"), "/noticias"
	if dir != "" {
		base = "."
		if err := os.MkdirAll(filepath.Join(dir, "static"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, n := range []string{"app.css", "icon.svg"} {
			b, _ := fs.ReadFile(webFS, "web/static/"+n)
			if err := os.WriteFile(filepath.Join(dir, "static", n), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			c.data.Version, c.data.Base = "v0.0.0-test", base
			var buf bytes.Buffer
			if err := pages().ExecuteTemplate(&buf, c.tmpl, c.data); err != nil {
				t.Fatal(err)
			}
			out := buf.String()
			for _, bad := range []string{"ZgotmplZ", "<no value>", "style=", "<script"} {
				if strings.Contains(out, bad) {
					t.Errorf("contiene %q", bad)
				}
			}
			if regexp.MustCompile(`\son[a-z]+=`).MatchString(out) {
				t.Error("tiene un manejador de eventos")
			}
			for _, want := range []string{`aria-current="page"`, c.want} {
				if !strings.Contains(out, want) {
					t.Errorf("falta %q", want)
				}
			}
			if dir != "" {
				if err := os.WriteFile(filepath.Join(dir, c.file+".html"), buf.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
