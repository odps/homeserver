package series

import (
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/textx"
	"homeserver/platform/ui"
)

// Páginas servidas desde el servidor con formularios POST y sin JavaScript:
// Ahora (el capítulo que toca, los demás y lo que sale esta semana), Series (con su ficha y
// sus capítulos), Pelis y Juegos. La búsqueda va por POST: lo que busca la
// persona no queda en ninguna URL. Los carteles los sirve la propia app: el
// navegador no se conecta a TVmaze.

//go:embed web
var webFS embed.FS

const maxForm = 16 << 10

// pageData es lo que reciben las plantillas. Cada página usa su parte.
type pageData struct {
	ui.Page
	Source string // TVmaze no responde, si es el caso

	// Ahora
	First  *nextRow  // el capítulo que toca
	Next   []nextRow // los de las demás series
	Coming string    // si no toca nada, lo próximo que sale
	Idle   bool      // no está viendo ninguna serie
	Days   []dayGroup
	Busy   []itemRow
	Empty  bool

	// Series
	Query    string
	Searched bool
	Results  []resultRow
	Groups   []showGroup

	// Ficha de una serie
	Show    *showPage
	Seasons []seasonRow
	States  []option
	Ratings []option

	// Pelis y juegos
	Kind    string // peli o juego
	Path    string // pelis o juegos
	Items   []itemGroup
	Form    itemForm
	Editing bool
}

type option struct {
	Key, Label string
	Selected   bool
}

type nextRow struct {
	ID        int64
	Name      string
	HasPoster bool
	Code      string
	EpName    string
	EpID      int64
	Meta      string
	NewSeason bool
}

type dayGroup struct {
	Label string
	Today bool
	Rows  []airRow
}

type airRow struct {
	ID       int64
	Name     string
	Code     string
	EpName   string
	Time     string
	Premiere string
	Watched  bool
	Aired    bool
}

type resultRow struct {
	TVmazeID                    int64
	Name, Year, Status, Network string
	Genres, Language            string
	HaveID                      int64
}

type showGroup struct {
	Label string
	Rows  []showRow
}

type showRow struct {
	ID        int64
	Name      string
	HasPoster bool
	Status    string
	Progress  string
	Pct       int // lo visto de lo emitido
	Next      string
	Stars     string
}

type showPage struct {
	ID                               int64
	Name, URL, Status, Network       string
	Genres, Years, Runtime, Language string
	Summary                          string
	HasPoster                        bool
	State, StateLabel                string
	Rating                           int
	Stars                            string
	Note                             string
	Watched, Aired, Total, Pct       int
	Next                             string
	NextCode                         string
	NextEpID                         int64
	Upcoming                         string
}

type seasonRow struct {
	Number                int
	Open                  bool
	Watched, Aired, Total int
	AllWatched            bool
	Dates                 string
	Episodes              []epRow
}

type epRow struct {
	ID                   int64
	Code, Name, When     string
	Aired, Watched, Next bool
	UpTo                 bool // quedan anteriores por ver: se pueden marcar hasta este
}

type itemGroup struct {
	Label string
	Rows  []itemRow
}

type itemRow struct {
	ID                       int64
	Path                     string
	Title, Year, Platform    string
	State, StateLabel, Stars string
	Day, Note, Meta          string
	Talia                    bool
}

type itemForm struct {
	ID                                        int64
	Title, Year, Platform, State, Rating, Day string
	Note                                      string
	Talia                                     bool
}

type web struct {
	*httpx.Site
	svc *service
}

func newWeb(env *app.Env, svc *service) (*web, error) {
	site, err := httpx.New(env, ui.App{
		Title:  "Series y pelis",
		Accent: ui.Accent{Light: "#7a3b69", Dark: "#e3a6d2"},
		Tabs: []ui.Tab{
			{Key: "ahora", Label: "Ahora", Path: "/", Icon: `<circle cx="12" cy="12" r="8.5"/><path d="M10 8.5l5.5 3.5-5.5 3.5z"/>`},
			{Key: "series", Label: "Series", Path: "/series", Icon: `<rect x="3" y="6" width="18" height="12.5" rx="2"/><path d="M8.5 2.5L12 6l3.5-3.5"/><path d="M8 21h8"/>`},
			{Key: "pelis", Label: "Pelis", Path: "/pelis", Icon: `<rect x="4" y="3.5" width="16" height="17" rx="2"/><path d="M8 3.5v17M16 3.5v17M4 8h4M4 12h4M4 16h4M16 8h4M16 12h4M16 16h4"/>`},
			{Key: "juegos", Label: "Juegos", Path: "/juegos", Icon: `<path d="M7 8h10a4.5 4.5 0 0 1 4.3 5.8l-1 3.3a2.4 2.4 0 0 1-4 1L14.5 16h-5l-1.8 2.1a2.4 2.4 0 0 1-4-1l-1-3.3A4.5 4.5 0 0 1 7 8z"/><path d="M8 11v3M6.5 12.5h3"/><circle cx="15.5" cy="11.5" r=".6"/><circle cx="17" cy="13.5" r=".6"/>`},
		},
		Foot: `Lo que ves, cifrado en tu servidor. Datos de series: <a href="https://www.tvmaze.com/" rel="noopener noreferrer">TVmaze</a> (<a href="https://creativecommons.org/licenses/by-sa/4.0/" rel="noopener noreferrer">CC BY-SA</a>).`,
		Web:  webFS,
		Funcs: template.FuncMap{
			"tono": func(id int64) int64 { return id % 4 }, // el de la portada de lo que no tiene cartel
		},
		Flashes: map[string]string{
			"siguiendo": "Ya la sigues.", "ya-la-seguias": "Ya la seguías: aquí está.", "guardado": "Guardado.", "borrada": "Ya no la sigues.",
			"visto": "Marcado como visto.", "no-visto": "Desmarcado.", "anadido": "Apuntado.", "actualizado": "Ya lo tenías: puesto al día.",
			"borrado": "Borrado.",
		},
	})
	if err != nil {
		return nil, err
	}
	w := &web{site, svc}
	w.HandleFunc("GET /{$}", w.User(w.nowPage))
	w.HandleFunc("GET /series", w.User(w.showsPage))
	w.HandleFunc("POST /buscar", w.User(w.searchPost))
	w.HandleFunc("POST /seguir", w.User(w.followPost))
	w.HandleFunc("GET /serie/{id}", w.User(w.showPageGet))
	w.HandleFunc("POST /serie/{id}", w.User(w.showPost))
	w.HandleFunc("POST /serie/{id}/visto", w.User(w.watchedPost))
	w.HandleFunc("POST /serie/{id}/borrar", w.User(w.showDelete))
	w.HandleFunc("GET /cartel/{id}", w.User(w.posterGet))
	for _, k := range []string{kindFilm, kindGame} {
		kind := k
		p := "/" + kindPath(kind)
		w.HandleFunc("GET "+p, w.User(w.itemsPage(kind)))
		w.HandleFunc("POST "+p, w.User(w.itemAdd(kind)))
		w.HandleFunc("GET "+p+"/{id}", w.User(w.itemPage(kind)))
		w.HandleFunc("POST "+p+"/{id}", w.User(w.itemPost(kind)))
		w.HandleFunc("POST "+p+"/{id}/borrar", w.User(w.itemDelete(kind)))
	}
	w.HandleFunc("POST /api/avisos", w.User(w.notices))
	w.HandleFunc("POST /interno/hoy", w.internalToday)
	return w, nil
}

func kindPath(kind string) string {
	if kind == kindGame {
		return "juegos"
	}
	return "pelis"
}

func (w *web) render(rw http.ResponseWriter, r *http.Request, name string, d pageData) {
	if err := w.Render(rw, r, name, &d); err != nil {
		w.Fail(rw, r, name, err)
	}
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// back vuelve a una página de la app (la pasarela pone el prefijo).
func back(rw http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(rw, r, to, http.StatusSeeOther)
}

// sourceNote dice si TVmaze está fallando (sin detalles internos).
func (w *web) sourceNote() string {
	_, msg, until := w.svc.tv.status()
	if msg == "" {
		return ""
	}
	s := "TVmaze no responde ahora (" + msg + ")"
	if now := w.svc.now(); until.After(now) {
		s += "; se vuelve a intentar " + strings.Replace(fmtes.Ago(now.Add(-until.Sub(now)), now), "hace", "en", 1)
	}
	return s + "."
}

func stars(n int) string {
	if n <= 0 {
		return ""
	}
	n = min(n, 5)
	return strings.Repeat("★", n) + strings.Repeat("☆", 5-n)
}

func stateOptions(kind, sel string) []option {
	var out []option
	for _, s := range states {
		out = append(out, option{Key: s, Label: stateLabel(kind, s), Selected: s == sel})
	}
	return out
}

func ratingOptions(sel int) []option {
	out := []option{{Key: "0", Label: "Sin valorar", Selected: sel == 0}}
	for i := 1; i <= 5; i++ {
		out = append(out, option{Key: strconv.Itoa(i), Label: stars(i), Selected: sel == i})
	}
	return out
}

// webCode es «3×04»: en la página, con el signo de verdad.
func webCode(e episode) string { return strings.Replace(epCode(e), "x", "×", 1) }

// enEspanol son los géneros y los idiomas de TVmaze, que los da en inglés. Lo que no esté
// se queda como viene.
var enEspanol = map[string]string{
	"Action": "Acción", "Adult": "Adultos", "Adventure": "Aventuras", "Children": "Infantil", "Comedy": "Comedia", "Crime": "Policíaca",
	"DIY": "Bricolaje", "Espionage": "Espionaje", "Family": "Familiar", "Fantasy": "Fantasía", "Food": "Cocina", "History": "Historia",
	"Horror": "Terror", "Legal": "Abogados", "Medical": "Médicos", "Music": "Música", "Mystery": "Misterio", "Nature": "Naturaleza",
	"Romance": "Romance", "Science-Fiction": "Ciencia ficción", "Sports": "Deportes", "Supernatural": "Sobrenatural", "Thriller": "Suspense",
	"Travel": "Viajes", "War": "Bélica", "Western": "Del Oeste",
	"English": "Inglés", "Spanish": "Español", "French": "Francés", "German": "Alemán", "Italian": "Italiano", "Portuguese": "Portugués",
	"Japanese": "Japonés", "Korean": "Coreano", "Chinese": "Chino", "Danish": "Danés", "Swedish": "Sueco", "Norwegian": "Noruego",
	"Dutch": "Neerlandés", "Polish": "Polaco", "Turkish": "Turco", "Catalan": "Catalán", "Basque": "Euskera", "Galician": "Gallego",
}

func traducir(s string) string {
	if t, ok := enEspanol[s]; ok {
		return t
	}
	return s
}

func generos(list []string) string {
	out := make([]string, len(list))
	for i, g := range list {
		out[i] = traducir(g)
	}
	return strings.Join(out, ", ")
}

// ---- Ahora ----

// nextOf es el capítulo que toca de una serie que tiene alguno sin ver.
func nextOf(sv showView, today time.Time) nextRow {
	p := sv.Prog
	row := nextRow{ID: sv.ID, Name: sv.Show.Name, HasPoster: sv.HasPoster, Code: webCode(*p.Next), EpName: p.Next.Name, EpID: p.Next.ID,
		NewSeason: p.NextIsNew, Meta: "Quedan " + strconv.Itoa(p.Left)}
	if p.Left == 1 {
		row.Meta = "Queda 1"
	}
	if d := p.Next.day(); !d.IsZero() {
		row.Meta += " · " + dayName(d, today)
	}
	return row
}

func (w *web) nowData(v *view, busy []item) pageData {
	d := pageData{Page: ui.Page{Tab: "ahora"}, Idle: !slices.ContainsFunc(v.shows, func(sv showView) bool { return sv.State == stateWatching })}
	var next []showView
	var coming *showView // la que va al día y saca antes el siguiente
	for i, sv := range v.shows {
		switch {
		case sv.State != stateWatching:
		case sv.Prog.Next != nil:
			next = append(next, sv)
		case sv.Prog.Upcoming != nil && (coming == nil || airKey(*sv.Prog.Upcoming).Before(airKey(*coming.Prog.Upcoming))):
			coming = &v.shows[i]
		}
	}
	// Lo que acaba de salir, arriba.
	sort.SliceStable(next, func(i, j int) bool {
		a, b := next[i].Prog.Next, next[j].Prog.Next
		return airKey(*a).After(airKey(*b))
	})
	for _, sv := range next {
		d.Next = append(d.Next, nextOf(sv, v.today))
	}
	if len(d.Next) > 0 {
		d.First, d.Next = &d.Next[0], d.Next[1:]
	} else if coming != nil {
		e := *coming.Prog.Upcoming
		d.Coming = "Lo próximo: " + coming.Show.Name + " " + webCode(e) + ", " + whenText(e, v.today) + "."
	}
	var cur *dayGroup
	for _, a := range v.week(v.today, v.today.Add(6*dayUnit)) {
		day := a.Episode.day()
		label := longDay(day)
		label = strings.ToUpper(label[:1]) + label[1:]
		switch {
		case day.Equal(v.today):
			label = "Hoy · " + longDay(day)
		case day.Equal(v.today.Add(dayUnit)):
			label = "Mañana · " + longDay(day)
		}
		if cur == nil || cur.Label != label {
			d.Days = append(d.Days, dayGroup{Label: label, Today: day.Equal(v.today)})
			cur = &d.Days[len(d.Days)-1]
		}
		row := airRow{ID: a.View.ID, Name: a.View.Show.Name, Code: webCode(a.Episode), EpName: a.Episode.Name, Premiere: premiereNote(a.Episode),
			Watched: a.View.watched[a.Episode.ID], Aired: a.Episode.aired(v.now)}
		if a.Episode.hasTime() {
			row.Time = a.Episode.At.In(madrid).Format("15:04")
		}
		cur.Rows = append(cur.Rows, row)
	}
	for _, it := range busy {
		d.Busy = append(d.Busy, itemRowOf(it, v.today))
	}
	return d
}

func (w *web) nowPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	v, err := w.svc.load(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "ahora", err)
		return
	}
	var busy []item
	for _, k := range []string{kindFilm, kindGame} {
		list, err := w.svc.store.items(r.Context(), who.User, k)
		if err != nil {
			w.Fail(rw, r, "ahora", err)
			return
		}
		for _, it := range list {
			if it.State == stateWatching {
				busy = append(busy, it)
			}
		}
	}
	d := w.nowData(v, busy)
	d.Empty = len(v.shows) == 0 && len(busy) == 0
	w.render(rw, r, "ahora.html", d)
}

// ---- Series ----

func showRowOf(sv showView, today time.Time) showRow {
	p := sv.Prog
	row := showRow{ID: sv.ID, Name: sv.Show.Name, HasPoster: sv.HasPoster, Status: showStatus(sv.Show.Status), Stars: stars(sv.Rating)}
	if p.Aired > 0 {
		row.Pct = p.Watched * 100 / max(p.Aired, p.Watched)
	}
	switch {
	case p.Total == 0:
		row.Progress = "Aún sin capítulos"
	case p.Watched == 0:
		row.Progress = fmtes.Plural(p.Aired, "capítulo emitido", "capítulos emitidos")
	default:
		row.Progress = strconv.Itoa(p.Watched) + " de " + strconv.Itoa(p.Aired) + " vistos"
	}
	switch {
	case p.Next != nil && p.Watched > 0:
		row.Next = "Te toca el " + webCode(*p.Next)
	case p.Upcoming != nil:
		row.Next = "El " + webCode(*p.Upcoming) + " sale " + whenText(*p.Upcoming, today)
	}
	return row
}

func groupShows(v *view) []showGroup {
	var out []showGroup
	for _, st := range states {
		g := showGroup{Label: stateLabel(kindShow, st)}
		for _, sv := range v.shows {
			if sv.State == st {
				g.Rows = append(g.Rows, showRowOf(sv, v.today))
			}
		}
		if len(g.Rows) > 0 {
			out = append(out, g)
		}
	}
	return out
}

func (w *web) showsData(v *view) pageData {
	return pageData{Page: ui.Page{Tab: "series", Title: "Series"}, Groups: groupShows(v), Source: w.sourceNote()}
}

func (w *web) showsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	v, err := w.svc.load(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "series", err)
		return
	}
	w.render(rw, r, "series.html", w.showsData(v))
}

func (w *web) searchPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	v, err := w.svc.load(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "buscar", err)
		return
	}
	d := w.showsData(v)
	d.Query, d.Searched = textx.Clip(r.PostForm.Get("q"), 80), true
	list, err := w.svc.search(r.Context(), d.Query)
	switch {
	case sourceDown(err):
		d.Error, d.Searched = errDown, false
	case app.IsBad(err):
		d.Error, d.Field, d.Searched = err, "q", false
	case err != nil:
		w.Fail(rw, r, "buscar", err)
		return
	}
	for _, f := range list {
		row := resultRow{TVmazeID: f.TVmazeID, Name: f.Name, Year: f.Year, Status: showStatus(f.Status), Network: f.Network,
			Genres: generos(f.Genres), Language: traducir(f.Language)}
		if sv, ok := v.byTVmaze(f.TVmazeID); ok {
			row.HaveID = sv.ID
		}
		d.Results = append(d.Results, row)
	}
	w.render(rw, r, "series.html", d)
}

const errDown = app.Bad("TVmaze no responde ahora; prueba más tarde.")

func sourceDown(err error) bool {
	return errors.Is(err, errSourceWait) || errors.Is(err, errSourceBad)
}

func (w *web) followPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	tvID, _ := strconv.ParseInt(r.PostForm.Get("tvmaze"), 10, 64)
	state := r.PostForm.Get("estado")
	f, existed, err := w.svc.followShow(r.Context(), who.User, tvID, state)
	if err != nil {
		switch {
		case errors.Is(err, errFull):
			err = app.Bad("Has llegado al máximo de series.")
		case sourceDown(err):
			err = errDown
		case !app.IsBad(err):
			w.Fail(rw, r, "seguir", err)
			return
		}
		v, lerr := w.svc.load(r.Context(), who.User)
		if lerr != nil {
			w.Fail(rw, r, "seguir", lerr)
			return
		}
		d := w.showsData(v)
		d.Error = err
		w.render(rw, r, "series.html", d)
		return
	}
	ok := "siguiendo"
	if existed {
		ok = "ya-la-seguias"
	}
	back(rw, r, "/serie/"+idStr(f.ID)+"?ok="+ok)
}

// ---- Ficha de una serie ----

func (w *web) showPageData(v *view, sv showView) pageData {
	sh, p := sv.Show, sv.Prog
	sp := &showPage{ID: sv.ID, Name: sh.Name, URL: sh.URL, Status: showStatus(sh.Status), Network: sh.Network, Genres: generos(sh.Genres),
		Language: traducir(sh.Language), Summary: sh.Summary, HasPoster: sv.HasPoster, State: sv.State, StateLabel: stateLabel(kindShow, sv.State),
		Rating: sv.Rating, Stars: stars(sv.Rating), Note: sv.Note, Watched: p.Watched, Aired: p.Aired, Total: p.Total}
	if sh.Premiered != "" {
		sp.Years = sh.Premiered[:4]
		switch {
		case sh.Ended != "" && sh.Ended[:4] != sp.Years:
			sp.Years += "–" + sh.Ended[:4]
		case sh.Ended == "" && sh.Status == "Running":
			sp.Years += "–"
		}
	}
	if sh.Runtime > 0 {
		sp.Runtime = strconv.Itoa(sh.Runtime) + " min"
	}
	if p.Aired > 0 {
		sp.Pct = p.Watched * 100 / max(p.Aired, p.Watched)
	}
	if p.Next != nil {
		sp.Next, sp.NextCode, sp.NextEpID = webCode(*p.Next)+label(p.Next.Name), webCode(*p.Next), p.Next.ID
	}
	if p.Upcoming != nil {
		sp.Upcoming = "El " + webCode(*p.Upcoming) + " sale " + whenText(*p.Upcoming, v.today)
		if n := premiereNote(*p.Upcoming); n != "" {
			sp.Upcoming += " (" + n + ")"
		}
	}
	d := pageData{Page: ui.Page{Tab: "series", Title: sh.Name}, Show: sp, States: stateOptions(kindShow, sv.State), Ratings: ratingOptions(sv.Rating)}
	// Abierta: la temporada del siguiente por ver (o la última).
	openSeason := 0
	if p.Next != nil {
		openSeason = p.Next.Season
	} else if s := sh.seasons(); len(s) > 0 {
		openSeason = s[len(s)-1]
	}
	for _, e := range sh.Episodes {
		if len(d.Seasons) == 0 || d.Seasons[len(d.Seasons)-1].Number != e.Season {
			d.Seasons = append(d.Seasons, seasonRow{Number: e.Season, Open: e.Season == openSeason})
		}
		sr := &d.Seasons[len(d.Seasons)-1]
		aired, seen := e.aired(v.now), sv.watched[e.ID]
		sr.Total++
		if aired {
			sr.Aired++
		}
		if seen {
			sr.Watched++
		}
		row := epRow{ID: e.ID, Code: webCode(e), Name: e.Name, When: whenText(e, v.today), Aired: aired, Watched: seen,
			Next: p.Next != nil && p.Next.ID == e.ID}
		row.UpTo = aired && !seen && !row.Next
		if row.When == "sin fecha" {
			row.When = "sin fecha aún"
		}
		sr.Episodes = append(sr.Episodes, row)
	}
	for i := range d.Seasons {
		sr := &d.Seasons[i]
		sr.AllWatched = sr.Aired > 0 && sr.Watched >= sr.Aired
		var first, last time.Time
		for _, e := range sh.Episodes {
			if e.Season != sr.Number || e.day().IsZero() {
				continue
			}
			if first.IsZero() {
				first = e.day()
			}
			last = e.day()
		}
		if !first.IsZero() {
			sr.Dates = fmtes.ShortDate(first, time.Time{})
			if !last.Equal(first) {
				sr.Dates += " – " + fmtes.ShortDate(last, time.Time{})
			}
		}
	}
	return d
}

func label(name string) string {
	if name == "" {
		return ""
	}
	return " «" + name + "»"
}

func (w *web) renderShow(rw http.ResponseWriter, r *http.Request, who app.Identity, id int64, problem error) {
	v, err := w.svc.load(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "ficha", err)
		return
	}
	sv, ok := v.show(id)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	d := w.showPageData(v, sv)
	d.Error, d.Field = problem, itemField(problem)
	w.render(rw, r, "serie.html", d)
}

func (w *web) showPageGet(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	w.renderShow(rw, r, who, id, nil)
}

func (w *web) showPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok || !httpx.Form(rw, r, maxForm) {
		if !ok {
			w.NotFound(rw, r)
		}
		return
	}
	f := r.PostForm
	rating, _ := strconv.Atoi(f.Get("valoracion"))
	_, err := w.svc.setMeta(r.Context(), who.User, id, f.Get("estado"), rating, f.Get("nota"))
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case app.IsBad(err):
		w.renderShow(rw, r, who, id, err)
	case err != nil:
		w.Fail(rw, r, "guardar serie", err)
	default:
		back(rw, r, "/serie/"+idStr(id)+"?ok=guardado")
	}
}

// parseAction lee «uno:123», «hasta:123», «quitar:123», «temporada:3» o
// «sin-temporada:3».
func parseAction(s string) (mode string, epID int64, season int, on bool, ok bool) {
	verb, arg, found := strings.Cut(s, ":")
	n, err := strconv.ParseInt(arg, 10, 64)
	if !found || err != nil || n <= 0 {
		return "", 0, 0, false, false
	}
	switch verb {
	case "uno":
		return markOne, n, 0, true, true
	case "hasta":
		return markUpTo, n, 0, true, true
	case "quitar":
		return markOne, n, 0, false, true
	case "temporada", "sin-temporada":
		if n > 1000 {
			return "", 0, 0, false, false
		}
		return markSeason, 0, int(n), verb == "temporada", true
	}
	return "", 0, 0, false, false
}

func (w *web) watchedPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok || !httpx.Form(rw, r, maxForm) {
		if !ok {
			w.NotFound(rw, r)
		}
		return
	}
	mode, epID, season, on, ok := parseAction(r.PostForm.Get("accion"))
	if !ok {
		http.Error(rw, "Petición no válida.", http.StatusBadRequest)
		return
	}
	f, _, err := w.svc.markWatched(r.Context(), who.User, id, mode, epID, season, on)
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
		return
	case app.IsBad(err):
		w.renderShow(rw, r, who, id, err)
		return
	case err != nil:
		w.Fail(rw, r, "marcar visto", err)
		return
	}
	okKey := "visto"
	if !on {
		okKey = "no-visto"
	}
	switch r.PostForm.Get("desde") {
	case "ahora":
		back(rw, r, "/?ok="+okKey)
		return
	case "lista": // a su sitio; si ya no le queda nada, a la lista
		to := "/?ok=" + okKey + "#toca"
		if got, err := w.svc.showsFor(r.Context(), []int64{f.ShowID}); err == nil && got[f.ShowID] != nil && f.State == stateWatching &&
			progressOf(got[f.ShowID], setOf(f.Watched), w.svc.now()).Next != nil {
			to = "/?ok=" + okKey + "#s" + idStr(id)
		}
		back(rw, r, to)
		return
	}
	anchor := ""
	if season > 0 {
		anchor = "#t" + strconv.Itoa(season)
	} else if s, err := w.seasonOf(r, who, id, epID); err == nil && s > 0 {
		anchor = "#t" + strconv.Itoa(s)
	}
	back(rw, r, "/serie/"+idStr(id)+"?ok="+okKey+anchor)
}

// seasonOf es la temporada de un capítulo (para volver a ella).
func (w *web) seasonOf(r *http.Request, who app.Identity, id, epID int64) (int, error) {
	f, err := w.svc.store.follow(r.Context(), who.User, id)
	if err != nil {
		return 0, err
	}
	got, err := w.svc.showsFor(r.Context(), []int64{f.ShowID})
	if err != nil || got[f.ShowID] == nil {
		return 0, err
	}
	e, _ := got[f.ShowID].episode(epID)
	return e.Season, nil
}

func (w *web) showDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok || !httpx.Form(rw, r, maxForm) {
		if !ok {
			w.NotFound(rw, r)
		}
		return
	}
	if r.PostForm.Get("confirmar") != "1" {
		if _, err := w.svc.store.follow(r.Context(), who.User, id); err != nil {
			w.NotFound(rw, r)
			return
		}
		back(rw, r, "/serie/"+idStr(id)+"?borrar=1#borrar")
		return
	}
	err := w.svc.unfollow(r.Context(), who.User, id)
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case err != nil:
		w.Fail(rw, r, "dejar de seguir", err)
	default:
		back(rw, r, "/series?ok=borrada")
	}
}

// posterGet sirve el cartel de una serie que sigue la persona (por el id de
// su seguimiento).
func (w *web) posterGet(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	img, err := w.svc.store.poster(r.Context(), who.User, id)
	if errors.Is(err, app.ErrNotFound) {
		w.NotFound(rw, r)
		return
	} else if err != nil {
		w.Fail(rw, r, "cartel", err)
		return
	}
	rw.Header().Set("Content-Type", "image/jpeg")
	rw.Header().Set("Cache-Control", "private, no-store")
	rw.Header().Set("X-Content-Type-Options", "nosniff")
	rw.Header().Set("Content-Security-Policy", "default-src 'none'")
	rw.Write(img)
}

// ---- Pelis y juegos ----

func itemRowOf(it item, today time.Time) itemRow {
	row := itemRow{ID: it.ID, Path: kindPath(it.Kind), Title: it.Title, Platform: it.Platform, State: it.State,
		StateLabel: stateLabel(it.Kind, it.State), Stars: stars(it.Rating), Note: it.Note, Talia: it.Origin == "asistente"}
	if it.Year > 0 {
		row.Year = strconv.Itoa(it.Year)
	}
	if d, err := fmtes.ParseDay(it.Day); err == nil && it.Day != "" {
		row.Day = fmtes.ShortDate(d, today)
	}
	var meta []string
	for _, s := range []string{row.Platform, row.Day, row.Note} {
		if s != "" {
			meta = append(meta, s)
		}
	}
	if row.Talia {
		meta = append(meta, "con Talia")
	}
	row.Meta = strings.Join(meta, " · ")
	return row
}

func (w *web) itemsData(r *http.Request, who app.Identity, kind string) (pageData, error) {
	list, err := w.svc.store.items(r.Context(), who.User, kind)
	if err != nil {
		return pageData{}, err
	}
	return itemsPageData(kind, list, fmtes.Day(w.svc.now())), nil
}

// itemsPageData es la lista de pelis o juegos, por estados.
func itemsPageData(kind string, list []item, today time.Time) pageData {
	title := "Pelis"
	if kind == kindGame {
		title = "Juegos"
	}
	d := pageData{Page: ui.Page{Tab: kindPath(kind), Title: title}, Kind: kind, Path: kindPath(kind), States: stateOptions(kind, statePending),
		Ratings: ratingOptions(0), Form: itemForm{State: statePending}}
	sortItems(list)
	for _, st := range states {
		g := itemGroup{Label: stateLabel(kind, st)}
		for _, it := range list {
			if it.State == st {
				g.Rows = append(g.Rows, itemRowOf(it, today))
			}
		}
		if len(g.Rows) > 0 {
			d.Items = append(d.Items, g)
		}
	}
	return d
}

func (w *web) itemsPage(kind string) func(http.ResponseWriter, *http.Request, app.Identity) {
	return func(rw http.ResponseWriter, r *http.Request, who app.Identity) {
		d, err := w.itemsData(r, who, kind)
		if err != nil {
			w.Fail(rw, r, "lista", err)
			return
		}
		w.render(rw, r, "items.html", d)
	}
}

// readItem lee el formulario de una peli o un juego.
func readItem(r *http.Request) (itemForm, itemInput, error) {
	f := r.PostForm
	fm := itemForm{Title: f.Get("titulo"), Year: strings.TrimSpace(f.Get("anio")), Platform: f.Get("plataforma"), State: f.Get("estado"),
		Rating: f.Get("valoracion"), Day: f.Get("fecha"), Note: f.Get("nota")}
	in := itemInput{Title: fm.Title, Platform: fm.Platform, State: fm.State, Day: fm.Day, Note: fm.Note, Origin: "web"}
	if fm.Year != "" {
		y, err := strconv.Atoi(fm.Year)
		if err != nil {
			return fm, in, app.Bad("El año va con cuatro cifras.")
		}
		in.Year = y
	}
	in.Rating, _ = strconv.Atoi(fm.Rating)
	if in.State == "" {
		in.State = statePending
	}
	return fm, in, nil
}

// itemField dice de qué campo es un error de una peli o un juego.
func itemField(err error) string {
	for _, f := range [][2]string{{"año", "anio"}, {"título", "titulo"}, {"fecha", "fecha"}, {"valoración", "valoracion"}, {"estado", "estado"}} {
		if err != nil && strings.Contains(err.Error(), f[0]) {
			return f[1]
		}
	}
	return ""
}

func (w *web) itemAdd(kind string) func(http.ResponseWriter, *http.Request, app.Identity) {
	return func(rw http.ResponseWriter, r *http.Request, who app.Identity) {
		if !httpx.Form(rw, r, maxForm) {
			return
		}
		fm, in, err := readItem(r)
		if err == nil {
			_, _, err = w.svc.addItem(r.Context(), who.User, kind, in, false)
			if err == nil {
				back(rw, r, "/"+kindPath(kind)+"?ok=anadido")
				return
			}
		}
		if !app.IsBad(err) {
			w.Fail(rw, r, "apuntar", err)
			return
		}
		d, lerr := w.itemsData(r, who, kind)
		if lerr != nil {
			w.Fail(rw, r, "apuntar", lerr)
			return
		}
		d.Error, d.Field = err, itemField(err)
		if errors.Is(err, errFull) {
			d.Error = app.Bad("Has llegado al máximo.")
		}
		d.Form = fm
		rating, _ := strconv.Atoi(fm.Rating)
		d.States, d.Ratings = stateOptions(kind, fm.State), ratingOptions(rating)
		w.render(rw, r, "items.html", d)
	}
}

func (w *web) renderItem(rw http.ResponseWriter, r *http.Request, kind string, it item, fm *itemForm, problem error) {
	d := itemPageData(kind, it, fm)
	d.Error, d.Field = problem, itemField(problem)
	w.render(rw, r, "item.html", d)
}

// itemPageData es la ficha de una peli o un juego (con lo escrito, si hay
// un error).
func itemPageData(kind string, it item, fm *itemForm) pageData {
	if fm == nil {
		fm = &itemForm{ID: it.ID, Title: it.Title, Platform: it.Platform, State: it.State, Day: it.Day, Note: it.Note, Talia: it.Origin == "asistente"}
		if it.Year > 0 {
			fm.Year = strconv.Itoa(it.Year)
		}
		fm.Rating = strconv.Itoa(it.Rating)
	}
	rating, _ := strconv.Atoi(fm.Rating)
	title := it.Title
	if title == "" {
		title = fm.Title
	}
	return pageData{Page: ui.Page{Tab: kindPath(kind), Title: title}, Kind: kind, Path: kindPath(kind), Form: *fm, Editing: true,
		States: stateOptions(kind, fm.State), Ratings: ratingOptions(rating)}
}

// ownItem lee una peli o un juego de la persona, del tipo de la ruta.
func (w *web) ownItem(rw http.ResponseWriter, r *http.Request, who app.Identity, kind string) (item, bool) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return item{}, false
	}
	it, err := w.svc.store.item(r.Context(), who.User, id)
	if errors.Is(err, app.ErrNotFound) || (err == nil && it.Kind != kind) {
		w.NotFound(rw, r)
		return item{}, false
	}
	if err != nil {
		w.Fail(rw, r, "ficha", err)
		return item{}, false
	}
	return it, true
}

func (w *web) itemPage(kind string) func(http.ResponseWriter, *http.Request, app.Identity) {
	return func(rw http.ResponseWriter, r *http.Request, who app.Identity) {
		it, ok := w.ownItem(rw, r, who, kind)
		if !ok {
			return
		}
		w.renderItem(rw, r, kind, it, nil, nil)
	}
}

func (w *web) itemPost(kind string) func(http.ResponseWriter, *http.Request, app.Identity) {
	return func(rw http.ResponseWriter, r *http.Request, who app.Identity) {
		it, ok := w.ownItem(rw, r, who, kind)
		if !ok || !httpx.Form(rw, r, maxForm) {
			return
		}
		fm, in, err := readItem(r)
		if err == nil {
			_, err = w.svc.updateItem(r.Context(), who.User, it.ID, in)
			if err == nil {
				back(rw, r, "/"+kindPath(kind)+"/"+idStr(it.ID)+"?ok=guardado")
				return
			}
		}
		if errors.Is(err, app.ErrNotFound) {
			w.NotFound(rw, r)
			return
		}
		if !app.IsBad(err) {
			w.Fail(rw, r, "guardar", err)
			return
		}
		fm.ID, fm.Talia = it.ID, it.Origin == "asistente"
		w.renderItem(rw, r, kind, it, &fm, err)
	}
}

func (w *web) itemDelete(kind string) func(http.ResponseWriter, *http.Request, app.Identity) {
	return func(rw http.ResponseWriter, r *http.Request, who app.Identity) {
		it, ok := w.ownItem(rw, r, who, kind)
		if !ok || !httpx.Form(rw, r, maxForm) {
			return
		}
		p := "/" + kindPath(kind) + "/" + idStr(it.ID)
		if r.PostForm.Get("confirmar") != "1" {
			back(rw, r, p+"?borrar=1#borrar")
			return
		}
		if err := w.svc.store.deleteItem(r.Context(), who.User, it.ID); err != nil {
			w.Fail(rw, r, "borrar", err)
			return
		}
		back(rw, r, "/"+kindPath(kind)+"?ok=borrado")
	}
}

// ---- Para la pasarela y la Agenda ----

// notices es POST /api/avisos: entrega a la pasarela los avisos pendientes y
// los da por entregados. No es un GET porque pedirlo los gasta: un enlace o
// una imagen de otra página no deben poder hacerlo.
func (w *web) notices(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	list, err := w.svc.store.takeNotices(r.Context(), who.User, w.svc.now())
	if err != nil {
		w.svc.log.Warn("avisos", "err", app.Cause(err))
		http.Error(rw, "error", http.StatusInternalServerError)
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(rw).Encode(list)
}

// internalToday es POST /interno/hoy, solo para la Agenda (por 127.0.0.1,
// sin pasar por la pasarela): las líneas del resumen de la mañana. El
// usuario va en el cuerpo, no en la URL.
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
	lines, err := w.svc.todayLines(r.Context(), in.User)
	if err != nil {
		w.svc.log.Warn("resumen de hoy", "err", app.Cause(err))
		http.Error(rw, "error", http.StatusInternalServerError)
		return
	}
	if lines == nil {
		lines = []string{}
	}
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(map[string]any{"lineas": lines})
}
