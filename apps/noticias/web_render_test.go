package noticias

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/ui"
)

// TestWebRender ejecuta cada plantilla con datos inventados, sin base de datos.
// Para verlas en un navegador (en /noticias/ver/<caso>):
//
//	HS_VER=127.0.0.1:8899 go test ./apps/noticias -run TestWebRender -timeout 0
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
	settings := pageData{Page: ui.Page{Tab: "ajustes"}, Prefs: defaultPrefs(), Reddit: "r/ejemplo",
		Topics: []topic{{ID: 1, Name: "Astronomía", Query: "telescopio", Feeds: []ownFeed{{ID: 2, URL: feed}}}},
		Feeds:  map[string]feedState{feed: {Title: "Blog de ejemplo", Error: "no contesta"}},
		Themes: []presetView{{Key: "ciencia", Name: "Ciencia", Hint: "Investigación y espacio", Enabled: true}, {Key: "cine", Name: "Cine", Hint: "Estrenos y series"}},
		Social: []presetView{{Key: "hn", Name: "Hacker News", Hint: "Lo más votado"}},
		General: []generalView{{generalSource: generalSource{Key: "uno", Name: "Diario Uno"}, Enabled: true, State: feedState{OKAt: &ok}},
			{generalSource: generalSource{Key: "dos", Name: "Daily Example", Group: "mundo"}, State: feedState{Error: "no contesta"}}}}
	settings.Subs = []subView{{Name: "r/ejemplo", State: feedState{OKAt: &ok}}, {Name: "r/cerrado", State: feedState{Gone: 404, Error: "respondió con un error (404)"}},
		{Name: "r/ocupado", State: feedState{Error: "respondió con un error (429)"}}, {Name: "r/nuevo"}}
	saved := settings
	saved.Flash = "Ajustes guardados."

	marked := full
	marked.Sections = slices.Clone(full.Sections)
	marked.Sections[0].Items = slices.Clone(full.Sections[0].Items)
	marked.Sections[0].Items[0].Link += "/1"
	marked.Sections[0].Items[1].Link += "/2"
	links := marked.links()
	portada := bigDigest(now)
	entera := pageData{Page: ui.Page{Tab: "hoy"}, Today: true, Digest: portada, Save: true, Read: map[string]bool{}, Saved: map[string]bool{}}
	for i, l := range portada.links() {
		entera.Read[l], entera.Saved[l] = i%7 == 2, i%5 == 3
	}
	for l, on := range entera.Read {
		if !on {
			delete(entera.Read, l)
		}
	}

	mistake := settings
	mistake.Page = ui.Page{Tab: "ajustes", Error: app.Bad("Estos subforos no tienen un nombre válido: no vale!"), Field: "reddit"}
	mistake.Reddit = "r/ejemplo no vale!"

	cases := []struct {
		file, tmpl string
		data       pageData
		want       string
	}{
		{"hoy", "digest.html", pageData{Page: ui.Page{Tab: "hoy"}, Today: true, Digest: full}, "3 medios"},
		{"hoy-leidas", "digest.html", pageData{Page: ui.Page{Tab: "hoy"}, Today: true, Digest: marked, Save: true,
			Read: map[string]bool{links[0]: true, links[1]: true}, Saved: map[string]bool{links[1]: true}}, "2 de 6 leídas"},
		{"hoy-entera", "digest.html", entera, "Vuelve la lluvia al norte"},
		{"hoy-vacio", "digest.html", pageData{Page: ui.Page{Tab: "hoy"}, Today: true}, "Aún no hay noticias."},
		{"hoy-error", "digest.html", pageData{Page: ui.Page{Tab: "hoy", Error: app.Bad("No se ha podido preparar.")}, Today: true}, `role="alert"`},
		{"dia", "digest.html", pageData{Page: ui.Page{Tab: "dias"}, Digest: old}, "como los de antes"},
		{"dias", "days.html", pageData{Page: ui.Page{Tab: "dias"}, Days: []string{"2026-11-08", "2026-11-07"}}, "/dia/2026-11-08"},
		{"ajustes", "settings.html", settings, "r/cerrado: Reddit no deja leerlo (404). Se prueba una vez al día."},
		{"ajustes-buenos-dias", "settings.html", settings, `«Buenos días» de Agenda: se ponen o se quitan en <a href="/agenda/ajustes#resumen">`},
		{"ajustes-error", "settings.html", mistake, `aria-describedby="mal-reddit"`},
		{"ajustes-guardado", "settings.html", saved, `role="status"`},
	}
	env := &app.Env{Log: slog.New(slog.DiscardHandler), Mux: http.NewServeMux()}
	w, err := newWeb(env, &service{log: env.Log})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		w.HandleFunc("GET /ver/"+c.file, func(rw http.ResponseWriter, r *http.Request) {
			if err := w.Render(rw, r, c.tmpl, &c.data); err != nil {
				t.Error(err)
			}
		})
		t.Run(c.file, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/ver/"+c.file, nil)
			r.Header.Set("X-Forwarded-Prefix", "/noticias")
			rec := httptest.NewRecorder()
			env.Mux.ServeHTTP(rec, r)
			out := rec.Body.String()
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
		})
	}
	if os.Getenv("HS_VER") != "" {
		apptest.See(t, "/noticias", "Ana", env.Mux)
	}
}

// bigDigest es un digest como los de un día normal, con noticias inventadas.
func bigDigest(now time.Time) digest {
	titles := []string{"El pleno aprueba el plan de vivienda con los votos justos y tras once horas de debate", "Vuelve la lluvia al norte",
		"El tren nocturno entre las dos capitales regresará en otoño: horarios, precios y todo lo que falta por saber",
		"La inflación baja dos décimas y se queda en el 2,3 %", "Un estudio dice que dormimos 40 minutos menos que en 1990",
		"Récord de cigüeñas en la comarca: 1.234 parejas censadas", "La biblioteca del puerto reabre con 12.000 libros nuevos y horario hasta medianoche",
		"Los sindicatos convocan huelga en los aeropuertos para el puente", "Un tribunal da la razón a los vecinos que llevaban veinte años pidiendo que se quitara la antena",
		"Muere a los 91 años la fotógrafa que retrató el puerto antiguo", "El museo de ejemplo abre gratis los domingos", "Una aldea estrena alumbrado después de tres inviernos"}
	deks := []string{"La norma limita la subida de los alquileres en las zonas tensionadas y obliga a los grandes propietarios a declarar los pisos vacíos.", "",
		"Las dos compañías han firmado el acuerdo que recupera la conexión que se perdió hace años.", "La cesta de la compra sigue por encima de la media, sobre todo el aceite y los huevos."}
	sources := []string{"Diario Uno", "La Gaceta de Ejemplo", "Daily Example", "Diario Dos"}
	section := func(title, kind string, n, from int) digestSection {
		s := digestSection{Title: title, Kind: kind}
		for i := range n {
			k := from + i
			it := digestItem{Title: titles[k%len(titles)], Link: fmt.Sprintf("https://medio.example/%s/%d", kind, k), Source: sources[k%len(sources)],
				Summary: deks[k%len(deks)], Time: now.Add(-time.Duration(1+k*23) * time.Minute)}
			if k%3 == 0 {
				it.Others = []string{"Diario Tres"}
			}
			if kind == "red" {
				it.Source, it.Summary = "r/ejemplo", "812 votos · 143 comentarios"
			}
			s.Items = append(s.Items, it)
		}
		return s
	}
	return digest{Day: "2026-12-30", Created: now.Add(-3 * time.Hour),
		Blocks: []summaryBlock{
			{Title: "España", Lines: []string{"Vivienda: el pleno aprueba el plan con los votos justos. Entra en vigor en enero.", "Precios: la inflación baja al 2,3 %, aunque la compra sigue cara.", "Tiempo: vuelve la lluvia al norte y se queda hasta el domingo."}},
			{Title: "El mundo", Lines: []string{"Clima: la cumbre se alarga un día más sin acuerdo sobre los fondos.", "Ciencia: un estudio con 40.000 personas dice que dormimos menos que en 1990."}},
			{Title: "Tus intereses", Lines: []string{"Trenes: el nocturno entre las dos capitales vuelve en otoño."}}},
		Sections: []digestSection{section("Lo más importante", "espana", 12, 0), section("En el mundo", "mundo", 8, 2), section("Trenes", "interes", 3, 2),
			section("Tecnología", "tema", 6, 4), section("Lo más votado", "red", 10, 3)}}
}

// De cada sección se ven cinco y las demás van plegadas, salvo que solo sobre una o que ahí
// esté la que no se ha podido guardar.
func TestSections(t *testing.T) {
	d := &pageData{Digest: bigDigest(time.Now())}
	var got []string
	for _, s := range d.Secs() {
		got = append(got, fmt.Sprintf("%d+%d", len(s.First), len(s.Rest)))
	}
	if s := strings.Join(got, " "); s != "5+7 5+3 3+0 6+0 5+5" {
		t.Errorf("secciones: %s", s)
	}
	red := d.Secs()[4]
	if red.Lead || red.Rest[0].Rank != 6 || red.Rest[0].ID != itemID(4, 5) {
		t.Errorf("la primera que se pliega: %+v", red.Rest[0])
	}
	if d.Failed.ID = itemID(4, 5); !d.Hides(red.Rest) || d.Hides(red.First) {
		t.Error("la que ha fallado queda plegada")
	}
}
