package noticias

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// Páginas servidas desde el servidor: el digest de hoy, los días anteriores y los
// ajustes (intereses, feeds propios y medios). Las del digest cargan noticias.js, para
// marcar y guardar sin recargar; sin él, todo va con sus formularios.

//go:embed web
var webFS embed.FS

type pageData struct {
	ui.Page
	Digest  digest
	Days    []string
	Today   bool
	Prefs   prefs
	Topics  []topic
	General []generalView
	Feeds   map[string]feedState
	Themes  []presetView // categorías
	Social  []presetView // redes y tendencias
	Reddit  string
	Subs    []subView
	Read    map[string]bool // enlaces del digest ya leídos
	Saved   map[string]bool // y los que están en Leer después
	Save    bool            // se puede guardar en Leer después
	Failed  saveFailure     // lo que no se ha podido guardar

	// En Ajustes: el interés que sale abierto, el que se pregunta si borrar y lo escrito en
	// el formulario que está mal.
	Open, Deleting int64
	typed          url.Values
}

// secView es una sección. Tras la quinta noticia, las demás van detrás de «y 7 más».
type secView struct {
	digestSection
	ID          string
	Lead        bool // la primera, con la noticia principal
	First, Rest []itemView
}

// shown son las que se ven de cada sección: en tres columnas, la principal y cuatro al lado.
const shown = 5

// Secs son las secciones del digest con lo que necesitan sus plantillas.
func (d *pageData) Secs() []secView {
	out := make([]secView, 0, len(d.Digest.Sections))
	for i, s := range d.Digest.Sections {
		items := make([]itemView, len(s.Items))
		for n, it := range s.Items {
			items[n] = itemView{digestItem: it, ID: itemID(i, n), Read: d.Read[it.Link], Saved: d.Saved[it.Link], Page: d}
			if s.Kind == "red" {
				items[n].Rank = n + 1
			}
		}
		v := secView{digestSection: s, ID: fmt.Sprintf("s%d", i), Lead: i == 0 && s.Kind != "red", First: items}
		if len(items) > shown+1 { // por una sola no se pliega
			v.First, v.Rest = items[:shown], items[shown:]
		}
		out = append(out, v)
	}
	return out
}

// Hides dice si entre estas está la que no se ha podido guardar: entonces no se pliegan.
func (d *pageData) Hides(items []itemView) bool {
	return slices.ContainsFunc(items, func(it itemView) bool { return it.ID == d.Failed.ID })
}

// Typed es lo que se había escrito en ese campo, si su formulario es el que está mal; si
// no, lo guardado.
func (d *pageData) Typed(form, name, saved string) string {
	if d.Error != nil && d.Field == form {
		return d.typed.Get(name)
	}
	return saved
}

type itemView struct {
	digestItem
	ID          string
	Rank        int // su puesto, en las listas de una red; 0 en las demás
	Read, Saved bool
	Page        *pageData
}

// saveFailure es la noticia que no se ha podido guardar, y por qué.
type saveFailure struct {
	ID, Title string
	Err       error
}

// itemID es el ancla de una noticia, para volver a ella.
func itemID(sec, n int) string { return fmt.Sprintf("n%d-%d", sec, n) }

// Total son las noticias del digest.
func (d *pageData) Total() int { return len(d.Digest.links()) }

// subView es un subforo en Ajustes.
type subView struct {
	Name  string
	State feedState
}

type generalView struct {
	generalSource
	Enabled bool
	State   feedState
}

type presetView struct {
	Key, Name, Hint string
	Enabled         bool
}

// ago es corto: va junto a cada titular.
func ago(t time.Time) string {
	if d := time.Since(t); d < time.Hour {
		return fmt.Sprintf("hace %d min", max(1, int(d.Minutes())))
	} else if d < 24*time.Hour {
		return fmt.Sprintf("hace %d h", int(d.Hours()))
	}
	return t.In(madrid).Format("02/01")
}

func longDay(day string) string {
	t, err := fmtes.ParseDay(day)
	if err != nil {
		return day
	}
	return fmt.Sprintf("%s, %d de %s", fmtes.Weekday(t), t.Day(), fmtes.Month(t))
}

type web struct {
	*httpx.Site
	svc *service
}

func newWeb(env *app.Env, svc *service) (*web, error) {
	site, err := httpx.New(env, ui.App{
		Title:  "Noticias",
		Accent: ui.Accent{Light: "#48443a", Dark: "#c6c1b5"},
		Tabs: []ui.Tab{
			{Key: "hoy", Label: "Hoy", Path: "/", Icon: `<path d="M4 5h13v13a2 2 0 0 0 2 2H6a2 2 0 0 1-2-2zM17 9h3v9a1.9 1.9 0 0 1-1 2M7.5 9h6M7.5 12.5h6M7.5 16h3.5"/>`},
			{Key: "dias", Label: "Archivo", Path: "/dias", Icon: `<path d="M4 5.5h16v4H4z"/><path d="M5.5 9.5v9h13v-9"/><path d="M10 13h4"/>`},
			{Key: "ajustes", Label: "Ajustes", Path: "/ajustes", Icon: `<path d="M4 7h9"/><path d="M17 7h3"/><circle cx="15" cy="7" r="2"/><path d="M4 17h3"/><path d="M11 17h9"/><circle cx="9" cy="17" r="2"/>`},
		},
		Foot: "Cada titular enlaza al medio que lo publica. Selección automática por cobertura, sin algoritmos de enganche.",
		Web:  webFS,
		Funcs: template.FuncMap{
			"ago":     ago,
			"longDay": longDay,
			"plus":    func(n int) string { return fmt.Sprintf("y %d más", n) },
			"join":    strings.Join,
			"inc":     func(n int) int { return n + 1 },
		},
		Flashes: map[string]string{
			"ajustes":  "Ajustes guardados.",
			"tema":     "Interés guardado.",
			"feed":     "Feed añadido.",
			"borrado":  "Borrado.",
			"rehecho":  "Preparado de nuevo con lo último.",
			"guardada": "Guardada en Leer después.",
			"ya":       "Ya la tenías en Leer después.",
		},
	})
	if err != nil {
		return nil, err
	}
	w := &web{site, svc}
	w.Get("/{$}", w.known(w.home))
	w.Get("/dia/{dia}", w.known(w.day))
	w.Get("/dias", w.known(w.daysPage))
	w.Get("/ajustes", w.known(w.settings))
	w.Post("/ajustes", w.known(w.savePrefs))
	w.Post("/temas", w.known(w.addTopic))
	w.Post("/temas/{id}", w.known(w.editTopic))
	w.Post("/temas/{id}/feeds", w.known(w.addFeed))
	w.Post("/feeds/{id}/borrar", w.known(w.deleteFeed))
	w.Post("/rehacer", w.known(w.rebuild))
	w.Post("/leida", w.known(w.markRead))
	w.Post("/guardar", w.known(w.save))
	w.HandleFunc("POST /interno/hoy", w.internalToday)
	return w, nil
}

// known da de alta a quien entra por primera vez: sin su fila no se le prepara digest.
func (w *web) known(h httpx.Handler) httpx.Handler {
	return func(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
		if err := w.svc.store.ensureUser(r.Context(), who.User); err != nil {
			return err
		}
		return h(rw, r, who)
	}
}

func (w *web) home(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	d, err := w.svc.today(ctx, who.User, time.Now())
	data := pageData{Page: ui.Page{Tab: "hoy"}, Digest: d, Today: true}
	if err != nil {
		if len(d.Sections) == 0 {
			return err
		}
		// Se ha preparado, aunque sea en parte o sin poder guardarlo: se enseña.
		w.svc.log.Error("digest de hoy", "err", app.Cause(err))
		data.Error = errPartial
	}
	return w.renderDigest(rw, r, who, data)
}

// renderDigest pinta un digest con lo leído y lo guardado. Si no se puede saber lo
// guardado, la página sale igual.
func (w *web) renderDigest(rw http.ResponseWriter, r *http.Request, who app.Identity, data pageData) error {
	data.Script = "noticias.js"
	var err error
	if data.Read, err = w.svc.store.readLinks(r.Context(), who.User, data.Digest); err != nil {
		return err
	}
	if links := data.Digest.links(); w.svc.leer != nil && len(links) > 0 {
		data.Save = true
		if data.Saved, err = w.svc.leer.saved(r.Context(), who.User, links); err != nil {
			w.svc.log.Warn("lo guardado en Leer", "err", app.Cause(err))
		}
	}
	return w.Render(rw, r, "digest.html", &data)
}

const errPartial = app.Bad("Algo ha fallado. Prueba otra vez.")

func (w *web) day(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	day := r.PathValue("dia")
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return app.ErrNotFound
	}
	d, err := w.svc.store.digest(r.Context(), who.User, day)
	if errors.Is(err, errNotFound) {
		return app.ErrNotFound
	} else if err != nil {
		return err
	}
	return w.renderDigest(rw, r, who, pageData{Page: ui.Page{Tab: "dias"}, Digest: d})
}

// scripted dice si lo pide noticias.js, que no quiere una página.
func scripted(r *http.Request) bool { return r.Header.Get("Accept") == "application/json" }

// isToday dice si un digest es el que se ve en la portada.
func isToday(d digest) bool { return d.Day == time.Now().In(madrid).Format(time.DateOnly) }

// backToItem vuelve a la página del digest, en esa noticia.
func backToItem(rw http.ResponseWriter, r *http.Request, d digest, sec, n int, ok string) error {
	page := "/dia/" + d.Day
	if isToday(d) {
		page = "/"
	}
	return httpx.Back(rw, r, page+"#"+itemID(sec, n), ok)
}

// formItem es la noticia de un formulario: su día y su enlace tienen que ser de un digest
// de esa persona.
func (w *web) formItem(r *http.Request, who app.Identity) (d digest, sec, n int, err error) {
	d, sec, n, err = w.svc.store.digestLink(r.Context(), who.User, r.PostForm.Get("dia"), r.PostForm.Get("enlace"))
	if errors.Is(err, errNotFound) {
		err = app.ErrNotFound
	}
	return d, sec, n, err
}

func (w *web) markRead(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	d, sec, n, err := w.formItem(r, who)
	if err != nil {
		return err
	}
	if err := w.svc.store.setRead(r.Context(), who.User, d.group(d.Sections[sec].Items[n].Link), r.PostForm.Get("leida") == "1", time.Now()); err != nil {
		return err
	}
	if scripted(r) {
		rw.WriteHeader(http.StatusNoContent)
		return nil
	}
	return backToItem(rw, r, d, sec, n, "")
}

// save manda una noticia a Leer después, con el título que tiene en el digest.
func (w *web) save(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	d, sec, n, err := w.formItem(r, who)
	if err != nil {
		return err
	}
	it := d.Sections[sec].Items[n]
	if it.Link != r.PostForm.Get("enlace") {
		return app.ErrNotFound // ahora la historia sale por otro medio: se guardaría algo distinto
	}
	already, problem := false, error(errLeerDown)
	if w.svc.leer != nil {
		already, problem = w.svc.leer.save(r.Context(), who.User, it)
	}
	status := http.StatusUnprocessableEntity
	if problem != nil && !app.IsBad(problem) {
		w.svc.log.Warn("guardar en Leer", "err", app.Cause(problem))
		problem = errLeerDown
	}
	if problem == errLeerDown {
		status = http.StatusServiceUnavailable
	}
	state := "guardada"
	if already {
		state = "ya"
	}
	switch {
	case scripted(r) && problem != nil:
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(status)
		return json.NewEncoder(rw).Encode(map[string]string{"error": problem.Error()})
	case scripted(r):
		return httpx.JSON(rw, map[string]string{"estado": state})
	case problem != nil:
		today := isToday(d)
		tab := "dias"
		if today {
			tab = "hoy"
		}
		return w.renderDigest(rw, r, who, pageData{Page: ui.Page{Tab: tab, Status: status}, Digest: d, Today: today,
			Failed: saveFailure{itemID(sec, n), it.Title, problem}})
	}
	return backToItem(rw, r, d, sec, n, state)
}

// internalToday es POST /interno/hoy, solo para la Agenda: los titulares del «Buenos
// días». El usuario va en el cuerpo, no en la URL.
func (w *web) internalToday(rw http.ResponseWriter, r *http.Request) {
	if !app.Internal(r) {
		http.Error(rw, "solo para las apps del servidor", http.StatusForbidden)
		return
	}
	var in struct {
		User string `json:"usuario"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil || in.User == "" {
		http.Error(rw, "petición no válida", http.StatusBadRequest)
		return
	}
	lines, err := w.svc.todayLines(r.Context(), in.User, time.Now())
	if err != nil {
		w.svc.log.Warn("titulares de hoy", "err", app.Cause(err))
		http.Error(rw, "error", http.StatusInternalServerError)
		return
	}
	httpx.JSON(rw, map[string]any{"lineas": lines})
}

func (w *web) daysPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	days, err := w.svc.store.days(r.Context(), who.User, 60)
	if err != nil {
		return err
	}
	return w.Render(rw, r, "days.html", &pageData{Page: ui.Page{Title: "Archivo", Tab: "dias"}, Days: days})
}

func (w *web) settings(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderSettings(rw, r, who, nil, "", nil)
}

// renderSettings pinta los ajustes. Con problem, field es el campo que está mal (o el
// formulario, en los intereses, que repiten nombres) y tried, los ajustes que se querían
// guardar: se enseña lo escrito y no lo guardado.
func (w *web) renderSettings(rw http.ResponseWriter, r *http.Request, who app.Identity, problem error, field string, tried *prefs) error {
	ctx := r.Context()
	p, err1 := w.svc.store.prefs(ctx, who.User)
	topics, err2 := w.svc.store.topics(ctx, who.User)
	feeds := knownFeeds(topics)
	for _, sub := range p.Reddit {
		feeds = append(feeds, redditFeedURL(sub))
	}
	states, err3 := w.svc.store.feedStates(ctx, feeds)
	if err := errors.Join(err1, err2, err3); err != nil {
		return err
	}
	data := pageData{Page: ui.Page{Title: "Ajustes", Tab: "ajustes", Error: problem, Field: field}, Prefs: p, Topics: topics, Feeds: states, typed: r.PostForm}
	data.Open, _ = strconv.ParseInt(r.URL.Query().Get("tema"), 10, 64)
	data.Deleting, _ = strconv.ParseInt(r.URL.Query().Get("quitar"), 10, 64)
	for _, r := range p.Reddit {
		data.Reddit += "r/" + r + " "
		data.Subs = append(data.Subs, subView{Name: "r/" + r, State: states[redditFeedURL(r)]})
	}
	data.Reddit = strings.TrimSpace(data.Reddit)
	if tried != nil {
		p, data.Prefs = *tried, *tried
	}
	if field == "reddit" {
		data.Reddit = r.FormValue("reddit")
	}
	for _, g := range generalSources {
		data.General = append(data.General, generalView{generalSource: g, Enabled: !slices.Contains(p.Disabled, g.Key), State: states[g.URL]})
	}
	for _, pr := range presets {
		v := presetView{Key: pr.Key, Name: pr.Name, Hint: pr.Hint, Enabled: slices.Contains(p.Presets, pr.Key)}
		if pr.Group == "redes" {
			data.Social = append(data.Social, v)
		} else {
			data.Themes = append(data.Themes, v)
		}
	}
	if problem != nil {
		data.Status = http.StatusBadRequest
	}
	return w.Render(rw, r, "settings.html", &data)
}

// topicPath son los ajustes con ese interés abierto y delante.
func topicPath(id int64) string { return fmt.Sprintf("/ajustes?tema=%d#tema-%d", id, id) }

// topicSaved vuelve al interés que se ha tocado, o enseña ahí lo que hay que corregir.
func (w *web) topicSaved(rw http.ResponseWriter, r *http.Request, who app.Identity, id int64, err error, field, ok string) error {
	if err != nil {
		return w.renderSettings(rw, r, who, err, field, nil)
	}
	return httpx.Back(rw, r, topicPath(id), ok)
}

func (w *web) savePrefs(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	p, err := w.svc.store.prefs(r.Context(), who.User)
	if err != nil {
		return err
	}
	// El formulario de ajustes va por partes (secciones, medios, digest):
	// cada una manda solo sus campos y «part» dice cuál es.
	switch r.FormValue("part") {
	case "secciones":
		p.World = r.FormValue("world") != ""
		p.Presets = []string{}
		for _, pr := range presets {
			if r.FormValue("preset_"+pr.Key) != "" {
				p.Presets = append(p.Presets, pr.Key)
			}
		}
		subs, bad := subreddits(strings.FieldsFunc(r.FormValue("reddit"), func(c rune) bool { return c == ',' || unicode.IsSpace(c) }))
		if len(bad) > 0 {
			return w.renderSettings(rw, r, who, app.Bad("Estos subforos no tienen un nombre válido: "+strings.Join(bad, ", ")), "reddit", &p)
		}
		if len(subs) > maxSubreddits {
			return w.renderSettings(rw, r, who, app.Bad(fmt.Sprintf("Son %d subforos, y caben %d.", len(subs), maxSubreddits)), "reddit", &p)
		}
		p.Reddit = subs
	case "medios":
		p.Disabled = []string{}
		for _, g := range generalSources {
			if r.FormValue("src_"+g.Key) == "" {
				p.Disabled = append(p.Disabled, g.Key)
			}
		}
	default:
		p.DigestAt = r.FormValue("digest_at")
		p.AISummary = r.FormValue("ai_summary") != ""
		if _, err := time.Parse("15:04", strings.TrimSpace(p.DigestAt)); err != nil {
			return w.renderSettings(rw, r, who, app.Bad("La hora va como 07:00."), "digest_at", &p)
		}
		for _, c := range []struct {
			field, label string
			n            *int
			least, most  int
		}{{"top_count", "Lo más importante", &p.TopCount, 3, 30}, {"world_count", "En el mundo", &p.WorldCount, 3, 30}, {"topic_count", "Por sección", &p.TopicCount, 1, 15}} {
			if *c.n, err = strconv.Atoi(strings.TrimSpace(r.FormValue(c.field))); err != nil || *c.n < c.least || *c.n > c.most {
				return w.renderSettings(rw, r, who, app.Bad(fmt.Sprintf("«%s» va de %d a %d noticias.", c.label, c.least, c.most)), c.field, &p)
			}
		}
	}
	if err = p.check(); err == nil {
		err = w.svc.store.savePrefs(r.Context(), who.User, p)
	}
	if err != nil {
		return w.renderSettings(rw, r, who, err, "", &p)
	}
	return httpx.Back(rw, r, "/ajustes", "ajustes")
}

func (w *web) addTopic(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	id, err := w.svc.addTopic(r.Context(), who.User, r.FormValue("name"), r.FormValue("query"))
	return w.topicSaved(rw, r, who, id, err, "nuevo", "tema")
}

func (w *web) editTopic(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	id := httpx.ID(r)
	if r.FormValue("action") == "delete" {
		if err := w.svc.store.deleteTopic(r.Context(), who.User, id); err != nil && !errors.Is(err, errNotFound) {
			return err
		}
		return httpx.Back(rw, r, "/ajustes", "borrado")
	}
	err := w.svc.updateTopic(r.Context(), who.User, id, r.FormValue("name"), r.FormValue("query"))
	return w.topicSaved(rw, r, who, id, err, fmt.Sprintf("tema-%d", id), "tema")
}

func (w *web) addFeed(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	id := httpx.ID(r)
	_, err := w.svc.addFeed(r.Context(), who.User, id, r.FormValue("url"))
	return w.topicSaved(rw, r, who, id, err, fmt.Sprintf("feed-%d", id), "feed")
}

func (w *web) deleteFeed(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	id := httpx.ID(r)
	if err := w.svc.store.deleteOwnFeed(r.Context(), who.User, id); err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	if topic, err := strconv.ParseInt(r.PostForm.Get("tema"), 10, 64); err == nil {
		return httpx.Back(rw, r, topicPath(topic), "borrado")
	}
	return httpx.Back(rw, r, "/ajustes", "borrado")
}

func (w *web) rebuild(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	w.svc.collect(ctx, readAll)
	if _, err := w.svc.prepare(ctx, who.User, time.Now()); err != nil {
		return err
	}
	return httpx.Back(rw, r, "/", "rehecho")
}
