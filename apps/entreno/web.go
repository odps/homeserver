package entreno

import (
	"archive/zip"
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// Páginas servidas desde el servidor, sin JavaScript: las últimas sesiones,
// apuntar, cada sesión, el historial de cada ejercicio (con su gráfica en
// SVG), la importación del chat de WhatsApp y las rutinas. Solo llevan
// JavaScript el modo gimnasio (web_gym.go) y el botón «Copiar» de /ia, y
// funcionan igual sin él.

//go:embed web
var webFS embed.FS

const (
	maxText    = 20000   // caracteres del texto a apuntar
	maxUpload  = 5 << 20 // fichero subido
	maxUnzip   = 20 << 20
	maxUnknown = 60 // nombres sin reconocer en un formulario
	maxExName  = 120
)

const (
	errLongText = app.Bad("El texto es demasiado largo: apunta cada sesión por separado.")
	errLongName = app.Bad("El nombre del ejercicio es demasiado largo.")
)

// pageData es lo que reciben las plantillas. Cada página usa su parte.
type pageData struct {
	ui.Page
	User     string // solo en el modo gimnasio: de quién es la cola sin conexión
	Today    string // AAAA-MM-DD
	Tomorrow string // la fecha más lejana que se deja apuntar

	// Inicio: sesiones y cardio, mezclados por fecha
	Sessions []sessionCard
	Hoy      *todayCard // «Hoy toca»
	Notices  []notice
	BodyCard *bodyCard
	FoodCard *foodCard

	// Cuerpo, el formulario de un día y cada foto
	Body  *bodyView
	Day   *bodyDayForm
	Photo *photoPage

	Pains *painPage

	// Cardio
	Cardio *cardioPage

	// Progreso
	Progress *progressPage
	Analysis *analysisPage

	// Comida: el día, buscar, Open Food Facts, los habituales y los objetivos
	Nutri  *nutriPage
	Search *foodSearch
	OFF    *offPage
	Foods  *foodsPage
	Food   *foodForm
	Goals  *goalsForm

	// Sesión
	Session sessionDetail

	// Apuntar
	Text      string
	Date      string
	Unknown   []unknownRow
	Partial   bool     // lo reconocido ya está apuntado
	Saved     []string // lo apuntado, «Nombre — series»
	SessionID int64
	Groups    []optGroup

	// Ejercicios
	Stats    []statRow
	Query    string
	Results  []catalogRow
	Searched bool

	// Ejercicio
	Exercise historyView
	Move     *moveView // pasar a otro ejercicio

	// Importar
	Preview *previewView
	Done    *importDone

	// Rutinas
	Plan     *planView  // el que se sigue
	Plans    []planView // los dejados
	Routines []routineView
	Suggest  []routineView
	Form     *routineForm
	Warmups  []warmMove // los conocidos, para elegir

	// Gimnasio
	Gym *gymView

	// Llevarse el historial y el texto para una IA
	Take *takePage
	AI   *aiPage
}

type sessionCard struct {
	ID     int64
	Date   string
	Source string
	Lines  []exLine
	Sets   int
	Notes  []string
	Cardio string // si no está vacío, es una sesión de cardio: «Correr — 5.2 km en 28:30 · …»

	day string    // AAAA-MM-DD, para ordenar
	at  time.Time //
}

type exLine struct {
	Key, Name, Summary string
}

type sessionDetail struct {
	ID        int64
	Date      string // «martes, 3 de noviembre»
	Time      string
	Source    string
	Notes     []string
	Sets      int
	Exercises []exerciseDetail
}

type exerciseDetail struct {
	Key     string
	Name    string
	Summary string
	PerSide bool
	Sets    []gymSet
	Note    string
	Best    string // 1RM estimado
}

// unknownRow es un nombre sin reconocer.
type unknownRow struct {
	Index int
	Name  string
	Count int
	Like  *likeness // a cuál se parece, si se parece a alguno
}

func unknownRows(names []string, likely []likeness) (out []unknownRow) {
	for i, n := range names {
		row := unknownRow{Index: i, Name: n}
		if at := slices.IndexFunc(likely, func(l likeness) bool { return l.Name == n }); at >= 0 {
			row.Like = &likely[at]
		}
		out = append(out, row)
	}
	return out
}

type optGroup struct {
	Label   string
	Options []option
}

type option struct{ Key, Name string }

type statRow struct {
	Key, Name string
	Times     int
	Last      string
}

type historyView struct {
	Key     string
	Name    string
	Detail  *exDetail // ficha: explicación, imágenes y fuentes
	Muscles string
	Metric  string // qué enseña la gráfica
	Record  string
	Rows    []historyLine
	Chart   *chartView
}

type historyLine struct {
	SessionID int64
	Date      string
	Series    string
	E1RM      string
	Note      string
}

type previewView struct {
	ID       string
	Count    int
	From, To string
	Already  int
	Sample   []sampleRow
	More     int
	Unknown  []unknownRow
}

type sampleRow struct {
	Date  string
	Names []nameTag
}

type nameTag struct {
	Name    string
	Unknown bool
}

type importDone struct{ Saved, Skipped int }

type web struct {
	*httpx.Site
	svc    *service
	images *imageCache
}

func newWeb(env *app.Env, svc *service) (*web, error) {
	site, err := httpx.New(env, ui.App{
		Title:  "Entreno",
		Accent: ui.Accent{Light: "#a82a58", Dark: "#ee8496"},
		Tabs: []ui.Tab{
			{Key: "inicio", Label: "Inicio", Path: "/", Icon: `<path d="M4 10.5 12 4l8 6.5V20H4z"/><path d="M9.5 20v-5.5h5V20"/>`},
			{Key: "gimnasio", Label: "Gimnasio", Path: "/gimnasio", Icon: `<path d="M7 12h10"/><rect x="3.5" y="8" width="3.5" height="8" rx="1"/><rect x="17" y="8" width="3.5" height="8" rx="1"/><path d="M2 11v2M22 11v2"/>`},
			{Key: "rutinas", Label: "Rutinas", Path: "/rutinas", Icon: `<rect x="4.5" y="5.5" width="15" height="14.5" rx="2"/><path d="M8.5 3.5v4M15.5 3.5v4M4.5 10.5h15M8.5 14h3M8.5 17h6"/>`},
			{Key: "cuerpo", Label: "Cuerpo", Path: "/cuerpo", Icon: `<rect x="4" y="4" width="16" height="16" rx="3.5"/><path d="M8.25 10.5a5 5 0 0 1 7.5 0"/><path d="M12 12.5l1.6-3"/>`},
			{Key: "comida", Label: "Comida", Path: "/nutricion", Icon: `<circle cx="14.5" cy="12" r="6.5"/><circle cx="14.5" cy="12" r="3.25"/><path d="M3.5 3.5v4.75a1.75 1.75 0 0 0 3.5 0V3.5M5.25 3.5V20.5"/>`},
		},
		Foot: "Tus entrenos, cifrados en tu servidor.",
		Web:  webFS,
		Funcs: template.FuncMap{
			"muscle": func(m string) string { return strings.ToLower(muscleLabel(m)) },
			"join":   strings.Join,
			"serie":  func(p *pageData, s gymSet) setCtx { return setCtx{s, p} },
			"lista":  func(p *pageData, r []routineView) listCtx { return listCtx{r, p} },
			"plan":   func(p *pageData, v planView) planCtx { return planCtx{v, p} },
			"add":    func(a, b int) int { return a + b },
			"lines": func(s string) []string { // un párrafo por línea
				var out []string
				for _, l := range strings.Split(s, "\n") {
					if l = strings.TrimSpace(l); l != "" {
						out = append(out, l)
					}
				}
				return out
			},
		},
		Flashes: map[string]string{
			"serie-corregida": "Serie corregida.", "serie-quitada": "Serie quitada.", "serie-no": "Esa serie ya no estaba.",
			"serie-cambiada": "Esa serie se ha cambiado en otro sitio: no se ha tocado. Aquí está como ha quedado.",
			"apuntado":       "Apuntado.", "borrada": "Sesión borrada.", "nada": "No se ha apuntado nada.",
			"guardada": "Rutina guardada.", "rutina-borrada": "Rutina borrada.",
			"plan-seguido": "Sigues este plan.", "plan-dejado": "Plan dejado: sigue aquí por si vuelves.", "plan-borrado": "Plan borrado. Lo que has entrenado sigue ahí.",
			"detectadas": "Rutinas guardadas: revísalas y ajústalas a tu gusto.",
			"peso":       "Peso apuntado.", "guardado": "Guardado.", "dia-borrado": "Día borrado.",
			"foto": "Foto guardada.", "foto-borrada": "Foto borrada.", "plan-importado": "Plan guardado: ya lo sigues.",
			"molestia": "Molestia apuntada.", "molestia-borrada": "Molestia borrada.",
			"cardio": "Cardio apuntado.", "cardio-borrado": "Cardio borrado.",
			"comida-borrada": "Borrado.", "copiado": "Copiado a hoy.", "habitual": "Guardado en tus alimentos.",
			"cambiado": "Hecho: lo apuntado está ahora en este ejercicio, y lo que apuntes con esos nombres vendrá aquí.",
			"agenda":   "Rutinas al día en la Agenda.", "agenda-no": "No usas la Agenda: pide que te la asignen en Usuarios.",
			"agenda-error": "La Agenda no responde ahora; se intentará otra vez al guardar una rutina.",
			"ya-habitual":  "Ya estaba en tus alimentos.", "alimento-borrado": "Alimento borrado.", "objetivos": "Objetivos guardados.",
		},
	})
	if err != nil {
		return nil, err
	}
	w := &web{site, svc, newImageCache(env.DataDir)}
	w.HandleFunc("GET /{$}", w.User(w.home))
	w.HandleFunc("GET /progreso", w.User(w.progressPage))
	w.HandleFunc("GET /analisis", w.User(w.analysisPage))
	w.HandleFunc("GET /analisis.csv", w.User(w.analysisCSV))
	w.HandleFunc("GET /apuntar", w.User(w.recordForm))
	w.HandleFunc("POST /apuntar", w.User(w.recordPost))
	w.HandleFunc("POST /alias", w.User(w.aliasPost))
	w.HandleFunc("GET /sesion/{id}", w.User(w.sessionPage))
	w.HandleFunc("POST /sesion/{id}/borrar", w.User(w.deleteSession))
	w.HandleFunc("GET /ejercicios", w.User(w.exercisesPage))
	w.HandleFunc("GET /ejercicio/{key}", w.User(w.exercisePage))
	w.HandleFunc("GET /ejercicio/{key}/cambiar", w.User(w.movePage))
	w.HandleFunc("POST /ejercicio/{key}/cambiar", w.User(w.movePost))
	w.HandleFunc("GET /img/{key}/{n}", w.User(w.imagePage))
	w.HandleFunc("GET /importar", w.User(w.importPage))
	w.HandleFunc("POST /importar", w.User(w.importUpload))
	w.HandleFunc("POST /importar/{id}", w.User(w.importConfirm))
	w.HandleFunc("GET /plan/importar", w.User(w.planImportPage))
	w.HandleFunc("POST /plan/importar", w.User(w.planUpload))
	w.HandleFunc("POST /plan/importar/guardar", w.User(w.planSave))
	w.HandleFunc("GET /api/hoy/texto", w.User(w.todayText))
	w.HandleFunc("GET /rutinas", w.User(w.routinesPage))
	w.HandleFunc("GET /rutinas/nueva", w.User(w.routineNew))
	w.HandleFunc("GET /rutinas/detectar", w.User(w.detectPage))
	w.HandleFunc("POST /rutinas/detectar", w.User(w.detectSave))
	w.HandleFunc("GET /rutina/{id}", w.User(w.routineEdit))
	w.HandleFunc("POST /rutina/{id}", w.User(w.routineSave))
	w.HandleFunc("POST /rutina/{id}/borrar", w.User(w.routineDelete))
	w.HandleFunc("POST /rutinas/agenda", w.User(w.agendaPost))
	w.planRoutes()
	w.HandleFunc("POST /interno/hoy", w.internalToday)
	w.HandleFunc("GET /gimnasio", w.User(w.gymPage))
	w.HandleFunc("POST /gimnasio/serie", w.User(w.gymSetPost))
	w.HandleFunc("POST /api/serie", w.User(w.apiSet))
	w.HandleFunc("POST /serie/{serie}", w.User(w.setPost))
	w.HandleFunc("GET /cuerpo", w.User(w.bodyPage))
	w.HandleFunc("POST /cuerpo/peso", w.User(w.weightPost))
	w.HandleFunc("GET /cuerpo/dia", w.User(w.bodyDayPage))
	w.HandleFunc("POST /cuerpo/dia", w.User(w.bodyDayPost))
	w.HandleFunc("POST /cuerpo/dia/borrar", w.User(w.bodyDayDelete))
	w.HandleFunc("POST /fotos", w.User(w.photoUpload))
	w.HandleFunc("GET /fotos/{id}", w.User(w.photoView))
	w.HandleFunc("POST /fotos/{id}/borrar", w.User(w.photoDelete))
	w.HandleFunc("GET /foto/{id}", w.User(w.photoFile(false)))
	w.HandleFunc("GET /foto/{id}/mini", w.User(w.photoFile(true)))
	w.HandleFunc("GET /molestias", w.User(w.painsPage))
	w.HandleFunc("POST /molestias", w.User(w.painPost))
	w.HandleFunc("POST /molestias/{id}/borrar", w.User(w.painDelete))
	w.HandleFunc("GET /cardio", w.User(w.cardioPage))
	w.HandleFunc("POST /cardio", w.User(w.cardioPost))
	w.HandleFunc("POST /cardio/{id}/borrar", w.User(w.cardioDelete))
	w.HandleFunc("GET /nutricion", w.User(w.nutriPage))
	w.HandleFunc("POST /nutricion/apuntar", w.User(w.nutriLogPost))
	w.HandleFunc("POST /nutricion/rapido", w.User(w.nutriQuickPost))
	w.HandleFunc("POST /nutricion/apunte/{id}/borrar", w.User(w.nutriDelete))
	w.HandleFunc("POST /nutricion/guardar-comida", w.User(w.nutriSaveMeal))
	w.HandleFunc("POST /nutricion/copiar", w.User(w.nutriCopy))
	w.HandleFunc("GET /nutricion/buscar", w.User(w.foodSearchPage))
	w.HandleFunc("POST /nutricion/anadir", w.User(w.foodAddPost))
	w.HandleFunc("GET /nutricion/off", w.User(w.offPage))
	w.HandleFunc("POST /nutricion/off/anadir", w.User(w.offAddPost))
	w.HandleFunc("POST /nutricion/off/guardar", w.User(w.offSavePost))
	w.HandleFunc("GET /nutricion/alimentos", w.User(w.foodsPage))
	w.HandleFunc("POST /nutricion/alimentos/generico", w.User(w.genericSavePost))
	w.HandleFunc("GET /nutricion/alimento/nuevo", w.User(w.foodNew))
	w.HandleFunc("GET /nutricion/alimento/{id}", w.User(w.foodEdit))
	w.HandleFunc("POST /nutricion/alimento/{id}", w.User(w.foodSave))
	w.HandleFunc("POST /nutricion/alimento/{id}/borrar", w.User(w.foodDelete))
	w.HandleFunc("GET /nutricion/objetivos", w.User(w.goalsPage))
	w.HandleFunc("POST /nutricion/objetivos", w.User(w.goalsPost))
	w.HandleFunc("GET /llevar", w.User(w.takePage))
	w.HandleFunc("GET /llevar/fichero", w.User(w.takeFile))
	w.HandleFunc("GET /ia", w.User(w.aiPage))
	return w, nil
}

func (w *web) now() time.Time { return w.svc.clock().In(madrid) }

// tabTitles es el título de las páginas que no ponen otro.
var tabTitles = map[string]string{"apuntar": "Apuntar", "ejercicios": "Ejercicios", "importar": "Importar",
	"gimnasio": "Gimnasio", "rutinas": "Rutinas", "cuerpo": "Cuerpo", "comida": "Comida"}

func (w *web) render(rw http.ResponseWriter, r *http.Request, name string, d pageData) {
	d.Today = w.now().Format("2006-01-02")
	d.Tomorrow = w.now().AddDate(0, 0, 1).Format("2006-01-02")
	if d.Title == "" {
		d.Title = tabTitles[d.Tab]
	}
	switch d.Tab { // no tienen pestaña: cuelgan de otra
	case "apuntar", "importar":
		d.Tab = "inicio"
	case "ejercicios":
		d.Tab = "rutinas"
	}
	if err := w.Render(rw, r, name, &d); err != nil {
		w.fail(rw, r, name, err)
	}
}

// fail registra un error interno (sin datos de la persona) y lo dice.
func (w *web) fail(rw http.ResponseWriter, r *http.Request, op string, err error) {
	w.Fail(rw, r, op, private(err))
}

// ---- Fechas ----

// shortDate es «mar 3 nov» (con el año si no es el actual). Los días vienen
// de columnas date: se usan tal cual, sin cambiar de zona.
func (w *web) shortDate(t time.Time) string { return fmtes.WeekdayShort(t) + " " + w.dayMonth(t) }

// dayMonth es «3 nov» (con el año si no es el actual).
func (w *web) dayMonth(t time.Time) string { return fmtes.ShortDate(t, w.now()) }

func (w *web) longDate(t time.Time) string {
	s := fmt.Sprintf("%s, %d de %s", fmtes.Weekday(t), t.Day(), fmtes.Month(t))
	if t.Year() != w.now().Year() {
		s += fmt.Sprintf(" de %d", t.Year())
	}
	return s
}

var sources = map[string]string{"web": "Apuntada en la web", "asistente": "Apuntada con Talia", "whatsapp": "Importada de WhatsApp"}

// ---- Inicio ----

func (w *web) home(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx := r.Context()
	list, err := w.svc.store.sessions(ctx, who.User, time.Time{}, w.now().AddDate(0, 0, 1), 10)
	if err != nil {
		w.fail(rw, r, "inicio", err)
		return
	}
	// El cardio de las mismas fechas que las sesiones (si hay 10, desde la
	// más antigua; si hay menos, los 10 últimos).
	from, limit := time.Time{}, 10
	if len(list) == 10 {
		from, limit = list[9].Day, 40
	}
	cardio, err := w.svc.store.cardioList(ctx, who.User, from, w.now().AddDate(0, 0, 1), limit)
	if err != nil {
		w.fail(rw, r, "inicio", err)
		return
	}
	custom, _ := w.svc.store.customNames(ctx, who.User)
	d := pageData{Page: ui.Page{Tab: "inicio"}}
	for _, x := range list {
		c := sessionCard{ID: x.ID, Date: w.shortDate(x.Day), Source: x.Source, Notes: x.Notes, day: x.Day.Format("2006-01-02"), at: x.Started}
		for _, e := range x.Exercises {
			c.Sets += countWork(e.Sets)
			c.Lines = append(c.Lines, exLine{Key: e.Key, Name: exerciseName(e.Key, e.Name, custom), Summary: summarize(e)})
		}
		d.Sessions = append(d.Sessions, c)
	}
	d.Sessions = w.withCardio(d.Sessions, cardio)
	if card, err := w.todayCard(ctx, who.User); err != nil {
		w.svc.logErr("hoy toca", err)
	} else {
		d.Hoy = card
	}
	if d.Notices, err = w.svc.notices(ctx, who.User, w.now()); err != nil {
		w.svc.logErr("avisos", err)
	}
	today := w.now()
	logs, err := w.svc.store.bodyLogs(ctx, who.User, dayOf(today).AddDate(0, 0, -60), dayOf(today).AddDate(0, 0, 1))
	if err != nil {
		w.svc.logErr("inicio cuerpo", err)
	} else {
		d.BodyCard = w.bodyCardOf(trend(logs, today))
	}
	if card, err := w.homeFoodCard(ctx, who.User); err != nil {
		w.svc.logErr("inicio comida", err)
	} else {
		d.FoodCard = card
	}
	w.render(rw, r, "inicio.html", d)
}

// withCardio mete las sesiones de cardio entre las del gimnasio, de la más
// reciente a la más antigua.
func (w *web) withCardio(cards []sessionCard, cardio []cardioLog) []sessionCard {
	for _, c := range cardio {
		card := sessionCard{ID: c.ID, Date: w.shortDate(c.Day), Cardio: cardioText(c), day: c.Day.Format("2006-01-02"), at: c.Start}
		if c.Note != "" {
			card.Notes = []string{c.Note}
		}
		cards = append(cards, card)
	}
	sort.SliceStable(cards, func(i, j int) bool {
		if cards[i].day != cards[j].day {
			return cards[i].day > cards[j].day
		}
		return cards[i].at.After(cards[j].at)
	})
	return cards
}

// todayText es la línea para el resumen de la mañana.
func (w *web) todayText(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	list, err := w.svc.store.sessions(r.Context(), who.User, time.Time{}, w.now().AddDate(0, 0, 1), 1)
	if err != nil {
		w.fail(rw, r, "hoy", err)
		return
	}
	rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if len(list) == 0 {
		return
	}
	n := len(list[0].Exercises)
	plural := "s"
	if n == 1 {
		plural = ""
	}
	fmt.Fprintf(rw, "Última sesión: %s — %d ejercicio%s", w.shortDate(list[0].Day), n, plural)
}

// ---- Apuntar ----

func (w *web) recordForm(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	d := pageData{Page: ui.Page{Tab: "apuntar"}, Date: w.now().Format("2006-01-02")}
	if f := r.URL.Query().Get("fecha"); f != "" {
		if _, err := w.atFor(f); err == nil {
			d.Date = f
		}
	}
	w.render(rw, r, "apuntar.html", d)
}

// atFor es doneAt para los formularios.
func (w *web) atFor(date string) (time.Time, error) { return w.svc.doneAt(date) }

// doneAt es el momento de algo ya hecho (una sesión, una comida): hoy, ahora;
// otro día, a mediodía. Nada futuro. Vale para la web y para las tools.
func (s *service) doneAt(date string) (time.Time, error) {
	now := s.clock().In(madrid)
	if date == "" || date == now.Format("2006-01-02") {
		return now, nil
	}
	d, err := time.ParseInLocation("2006-01-02", date, madrid)
	if err != nil || d.Year() < 2000 {
		return time.Time{}, app.Bad("La fecha no es válida.")
	}
	if d.After(now) {
		return time.Time{}, app.Bad("La fecha no puede ser futura.")
	}
	return d.Add(12 * time.Hour), nil
}

// recordInput lee y valida el texto y la fecha del formulario.
func (w *web) recordInput(rw http.ResponseWriter, r *http.Request, d *pageData) (time.Time, bool) {
	r.Body = http.MaxBytesReader(rw, r.Body, 256<<10)
	if err := r.ParseForm(); err != nil {
		d.Error = app.Bad("El texto es demasiado largo.")
		return time.Time{}, false
	}
	d.Text = strings.TrimSpace(r.PostForm.Get("texto"))
	d.Date = r.PostForm.Get("fecha")
	at, err := w.atFor(d.Date)
	switch {
	case err != nil:
		d.Error, d.Field = app.Bad(formErr(err)), "fecha"
	case d.Text == "":
		d.Error, d.Field = app.Bad("Escribe lo que has hecho, un ejercicio por línea."), "texto"
	case utf8.RuneCountInString(d.Text) > maxText:
		d.Error, d.Field = errLongText, "texto"
	default:
		if d.Date == "" {
			d.Date = at.Format("2006-01-02")
		}
		return at, true
	}
	return time.Time{}, false
}

func (w *web) recordPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	d := pageData{Page: ui.Page{Tab: "apuntar"}}
	at, ok := w.recordInput(rw, r, &d)
	if !ok {
		w.render(rw, r, "apuntar.html", d)
		return
	}
	res, err := w.svc.record(r.Context(), who.User, d.Text, at, "web")
	unknown := dedupe(res.Unknown)
	switch {
	case err != nil && len(res.Saved) > 0: // al guardar
		w.fail(rw, r, "apuntar", err)
		return
	case len(res.Saved) > 0 && len(unknown) == 0:
		httpx.Back(rw, r, fmt.Sprintf("/sesion/%d", res.SessionID), "apuntado")
		return
	case len(unknown) > 0:
		// Lo reconocido (si lo hay) ya está apuntado; queda asignar el resto.
		custom, _ := w.svc.store.customNames(r.Context(), who.User)
		d.Partial, d.SessionID = len(res.Saved) > 0, res.SessionID
		if d.Partial {
			d.Flash = "Apuntado lo que reconozco."
		}
		for _, e := range res.Saved {
			d.Saved = append(d.Saved, exerciseName(e.Key, e.Name, custom)+" — "+summarize(e))
		}
		d.Unknown = unknownRows(unknown[:min(len(unknown), maxUnknown)], res.Likely)
		d.Groups = append(customGroup(custom), catalogGroups()...)
	default:
		msg, ok := publicMsg(err) // «no he encontrado ningún ejercicio…»
		if !ok {
			w.fail(rw, r, "apuntar", err)
			return
		}
		d.Error, d.Field = app.Bad(msg), "texto"
	}
	w.render(rw, r, "apuntar.html", d)
}

// aliasPost guarda a qué ejercicio corresponde cada nombre sin reconocer y
// apunta lo que faltaba del mismo texto: si ya se apuntó lo reconocido
// (parcial), solo esos ejercicios; si no se apuntó nada, el texto entero.
func (w *web) aliasPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx := r.Context()
	d := pageData{Page: ui.Page{Tab: "apuntar"}}
	at, ok := w.recordInput(rw, r, &d)
	if !ok {
		w.render(rw, r, "apuntar.html", d)
		return
	}
	partial := r.PostForm.Get("parcial") == "1"
	custom, err := w.svc.store.customNames(ctx, who.User)
	if err != nil {
		w.fail(rw, r, "alias", err)
		return
	}
	type pick struct{ name, to string }
	var picks []pick
	for i := 0; i < maxUnknown; i++ {
		name := strings.TrimSpace(r.PostForm.Get(fmt.Sprintf("n_%d", i)))
		to := r.PostForm.Get(fmt.Sprintf("m_%d", i))
		if name == "" || to == "" {
			continue
		}
		if utf8.RuneCountInString(name) > maxExName {
			d.Error = errLongName
			w.render(rw, r, "apuntar.html", d)
			return
		}
		if _, ok := lookup(to); !ok && to != "nuevo" && custom[to] == "" {
			d.Error = app.Bad("Ese ejercicio no existe: elige uno de la lista.")
			w.render(rw, r, "apuntar.html", d)
			return
		}
		picks = append(picks, pick{name, to})
	}
	if len(picks) == 0 {
		if partial && r.PostForm.Get("sesion") != "" {
			if id, err := strconv.ParseInt(r.PostForm.Get("sesion"), 10, 64); err == nil && id > 0 {
				httpx.Back(rw, r, fmt.Sprintf("/sesion/%d", id), "apuntado")
				return
			}
		}
		httpx.Back(rw, r, "/apuntar", "nada")
		return
	}
	// Para crear un ejercicio propio con el tipo adecuado (series por
	// tiempo o por distancia).
	nm, err := w.svc.store.matcherFor(ctx, who.User)
	if err != nil {
		w.fail(rw, r, "alias", err)
		return
	}
	parsed, _ := parseText(d.Text, nm)
	names := map[string]bool{}
	for _, p := range picks {
		key := p.to
		if key == "nuevo" {
			if key, err = w.svc.store.addCustom(ctx, who.User, p.name, kindOf(parsed, p.name)); err != nil {
				w.fail(rw, r, "alias", err)
				return
			}
		}
		if err := w.svc.store.setAlias(ctx, who.User, p.name, key); err != nil {
			w.fail(rw, r, "alias", err)
			return
		}
		names[p.name] = true
	}
	if partial {
		id, err := w.recordNames(ctx, who.User, d.Text, at, names)
		if err != nil {
			w.fail(rw, r, "alias", err)
			return
		}
		if id == 0 {
			httpx.Back(rw, r, "/apuntar", "nada")
			return
		}
		httpx.Back(rw, r, fmt.Sprintf("/sesion/%d", id), "apuntado")
		return
	}
	res, err := w.svc.record(ctx, who.User, d.Text, at, "web")
	if len(res.Saved) == 0 { // lo que queda se dejó en «No apuntar»
		if err != nil && len(res.Unknown) == 0 {
			msg, ok := publicMsg(err)
			if !ok {
				w.fail(rw, r, "alias", err)
				return
			}
			d.Error = app.Bad(msg)
			w.render(rw, r, "apuntar.html", d)
			return
		}
		httpx.Back(rw, r, "/apuntar", "nada")
		return
	}
	if err != nil {
		w.fail(rw, r, "alias", err)
		return
	}
	httpx.Back(rw, r, fmt.Sprintf("/sesion/%d", res.SessionID), "apuntado")
}

// recordNames apunta del texto solo los ejercicios escritos con esos nombres
// (lo demás ya se apuntó la primera vez, notas incluidas). Devuelve la sesión
// (0 si no había nada que apuntar).
func (w *web) recordNames(ctx context.Context, owner, text string, at time.Time, names map[string]bool) (int64, error) {
	nm, err := w.svc.store.matcherFor(ctx, owner)
	if err != nil {
		return 0, err
	}
	exs, _ := parseText(text, nm)
	var keep []exerciseLog
	for _, e := range exs {
		if e.Key != "" && names[e.Name] {
			keep = append(keep, e)
		}
	}
	if len(keep) == 0 {
		return 0, nil
	}
	if id, ok := w.svc.store.sessionOn(ctx, owner, at, ""); ok {
		return id, w.svc.store.addToSession(ctx, owner, id, nil, keep)
	}
	return w.svc.store.saveSession(ctx, owner, at, "web", nil, keep)
}

// kindOf es el tipo de un ejercicio propio según cómo se apuntó.
func kindOf(exs []exerciseLog, name string) string {
	for _, e := range exs {
		if e.Name != name {
			continue
		}
		for _, st := range e.Sets {
			switch {
			case st.Seconds > 0:
				return "time"
			case st.Meters > 0:
				return "distance"
			}
		}
	}
	return "reps"
}

func dedupe(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// ---- Catálogo para elegir ----

var muscleLabels = map[string]string{
	"pecho": "Pecho", "espalda": "Espalda", "hombro": "Hombro", "biceps": "Bíceps", "triceps": "Tríceps",
	"antebrazo": "Antebrazo", "cuadriceps": "Cuádriceps", "isquios": "Isquiotibiales", "gluteo": "Glúteo",
	"aductores": "Aductores", "gemelo": "Gemelo", "tibial": "Tibial", "abdomen": "Abdomen", "lumbar": "Lumbar",
	"trapecio": "Trapecio", "cuerpo entero": "Cuerpo entero",
}

func muscleLabel(m string) string {
	if l, ok := muscleLabels[m]; ok {
		return l
	}
	if m == "" {
		return "Otros"
	}
	return strings.ToUpper(m[:1]) + m[1:]
}

// catalogGroups es el catálogo agrupado por el primer músculo, para los
// desplegables.
var catalogGroups = sync.OnceValue(func() []optGroup {
	by := map[string][]option{}
	var order []string
	for _, e := range catalog {
		m := ""
		if len(e.Muscles) > 0 {
			m = e.Muscles[0]
		}
		if _, ok := by[m]; !ok {
			order = append(order, m)
		}
		by[m] = append(by[m], option{Key: e.Key, Name: e.Name})
	}
	rank := map[string]int{}
	for i, m := range muscleGroups {
		rank[m] = i + 1
	}
	sort.SliceStable(order, func(i, j int) bool {
		ri, rj := rank[order[i]], rank[order[j]]
		if ri == 0 {
			ri = len(muscleGroups) + 1
		}
		if rj == 0 {
			rj = len(muscleGroups) + 1
		}
		return ri < rj
	})
	out := make([]optGroup, 0, len(order))
	for _, m := range order {
		opts := by[m]
		sort.SliceStable(opts, func(i, j int) bool { return opts[i].Name < opts[j].Name })
		out = append(out, optGroup{Label: muscleLabel(m), Options: opts})
	}
	return out
})

func customGroup(custom map[string]string) []optGroup {
	if len(custom) == 0 {
		return nil
	}
	g := optGroup{Label: "Tus ejercicios"}
	for k, n := range custom {
		g.Options = append(g.Options, option{Key: k, Name: n})
	}
	sort.Slice(g.Options, func(i, j int) bool { return g.Options[i].Name < g.Options[j].Name })
	return []optGroup{g}
}

// ---- Sesión ----

func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

func (w *web) sessionPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.renderSession(rw, r, who, pathID(r), nil)
}

// renderSession es la página de una sesión; bad, la serie que no ha valido al corregirla.
func (w *web) renderSession(rw http.ResponseWriter, r *http.Request, who app.Identity, id int64, bad *badSet) {
	ctx := r.Context()
	if id <= 0 {
		w.NotFound(rw, r)
		return
	}
	x, err := w.svc.store.session(ctx, who.User, id)
	if errors.Is(err, errNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.fail(rw, r, "sesion", err)
		return
	}
	custom, _ := w.svc.store.customNames(ctx, who.User)
	d := pageData{Page: ui.Page{Tab: "inicio", Confirm: r.URL.Query().Get("borrar") == "1"},
		Session: sessionDetail{ID: x.ID, Date: w.longDate(x.Day), Time: x.Started.In(madrid).Format("15:04"), Source: sources[x.Source], Notes: x.Notes}}
	if bad != nil {
		d.Error, d.Field = bad.Err, bad.Field
	}
	old := x.Day.Before(dayOf(w.now()).AddDate(0, 0, -editDays))
	for _, e := range x.Exercises {
		ed := detail(e, custom)
		for i := range ed.Sets {
			s := &ed.Sets[i]
			s.Session, s.Fixed, s.Open = x.ID, old, s.ID == r.URL.Query().Get("serie")
			if bad != nil && s.ID == bad.ID {
				bad.paint(s)
			}
		}
		d.Session.Exercises = append(d.Session.Exercises, ed)
		d.Session.Sets += countWork(e.Sets)
	}
	w.render(rw, r, "sesion.html", d)
}

func detail(e exerciseLog, custom map[string]string) exerciseDetail {
	e.nameSets()
	ed := exerciseDetail{Key: e.Key, Name: exerciseName(e.Key, e.Name, custom), Summary: summarize(e), PerSide: e.sided(), Note: e.Note}
	for i, st := range e.Sets {
		ed.Sets = append(ed.Sets, doneSet(e.Key, countWork(e.Sets[:i+1]), st))
	}
	if _, v := best(e); v > 0 {
		ed.Best = trimNum(v) + " kg"
	}
	return ed
}

func (w *web) deleteSession(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id := pathID(r)
	if id <= 0 {
		w.NotFound(rw, r)
		return
	}
	err := w.svc.store.deleteSession(r.Context(), who.User, id)
	if errors.Is(err, errNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.fail(rw, r, "borrar", err)
		return
	}
	httpx.Back(rw, r, "/", "borrada")
}

// ---- Ejercicios ----

func (w *web) exercisesPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	stats, err := w.svc.store.exerciseStats(r.Context(), who.User)
	if err != nil {
		w.fail(rw, r, "ejercicios", err)
		return
	}
	d := pageData{Page: ui.Page{Tab: "ejercicios"}, Query: strings.TrimSpace(r.URL.Query().Get("q"))}
	for _, s := range stats {
		d.Stats = append(d.Stats, statRow{Key: s.Key, Name: s.Name, Times: s.Times, Last: w.shortDate(s.Last)})
	}
	if q := []rune(d.Query); len(q) > 80 {
		d.Query = string(q[:80])
	}
	if d.Query != "" {
		d.Searched, d.Results = true, searchCatalog(d.Query, 40)
	}
	w.render(rw, r, "ejercicios.html", d)
}

var reKey = lazyRe(`^[a-z0-9_]{1,64}$`)

func (w *web) exercisePage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx := r.Context()
	key := r.PathValue("key")
	if !reKey().MatchString(key) {
		w.NotFound(rw, r)
		return
	}
	custom, err := w.svc.store.customs(ctx, who.User)
	if err != nil {
		w.fail(rw, r, "ejercicio", err)
		return
	}
	h := historyView{Key: key}
	if e, ok := lookup(key); ok {
		h.Name = e.Name
		if d := details(e); d.Desc != "" || len(d.Images) > 0 {
			h.Detail = &d
		}
		var ms []string
		for _, m := range append(append([]string{}, e.Muscles...), e.Secondary...) {
			ms = append(ms, strings.ToLower(muscleLabel(m)))
		}
		h.Muscles = strings.Join(ms, ", ")
	} else if c, ok := custom[key]; ok {
		h.Name, h.Muscles = c.Name, "Ejercicio propio"
	} else {
		w.NotFound(rw, r)
		return
	}
	list, err := w.svc.store.history(ctx, who.User, key, 0)
	if err != nil {
		w.fail(rw, r, "ejercicio", err)
		return
	}
	kind := exerciseFor(key, custom).Kind
	for i := range list {
		list[i].Entry = list[i].Entry.inKind(kind)
	}
	w.fillHistory(&h, list)
	w.render(rw, r, "ejercicio.html", pageData{Page: ui.Page{Tab: "ejercicios"}, Exercise: h})
}

// metric es lo que enseña la gráfica de un ejercicio.
type metric struct {
	label, unit string
	value       func(exerciseLog) float64
}

func maxOf(e exerciseLog, f func(setLog) float64) float64 {
	v := 0.0
	for _, st := range e.Sets {
		if st.Type != setRamp {
			v = math.Max(v, f(st))
		}
	}
	return v
}

// pickMetric: el 1RM estimado, si lo tienen al menos la mitad de las veces con
// carga (de una serie larga no se saca, y la gráfica se quedaría en los huesos); si no,
// la carga máxima; si es sin carga, las repeticiones, los segundos o los metros de la
// mejor serie.
func pickMetric(list []done) metric {
	times := func(f func(setLog) float64) (n int) {
		for _, d := range list {
			if maxOf(d.Entry, f) > 0 {
				n++
			}
		}
		return n
	}
	has := func(f func(setLog) float64) bool { return times(f) > 0 }
	e1 := func(st setLog) float64 { return e1RM(st) }
	kg := func(st setLog) float64 { return st.Kg }
	sec := func(st setLog) float64 { return float64(st.Seconds) }
	m := func(st setLog) float64 { return st.Meters }
	reps := func(st setLog) float64 { return float64(st.Reps) }
	by := func(f func(setLog) float64) func(exerciseLog) float64 {
		return func(e exerciseLog) float64 { return maxOf(e, f) }
	}
	switch {
	case has(e1) && 2*times(e1) >= times(kg):
		return metric{"1RM estimado", "kg", by(e1)}
	case has(kg):
		return metric{"Carga máxima", "kg", by(kg)}
	case has(sec):
		return metric{"Segundos de la mejor serie", "s", by(sec)}
	case has(m):
		return metric{"Metros de la mejor serie", "m", by(m)}
	}
	return metric{"Repeticiones de la mejor serie", "reps", by(reps)}
}

func (w *web) fillHistory(h *historyView, list []done) {
	if len(list) == 0 {
		return
	}
	mt := pickMetric(list)
	h.Metric = mt.label
	type point struct {
		day time.Time
		v   float64
	}
	var pts []point // de la más antigua a la más reciente, una por sesión
	at := map[int64]int{}
	rec, recDay := 0.0, time.Time{}
	for i := len(list) - 1; i >= 0; i-- {
		d := list[i]
		v := mt.value(d.Entry)
		if v > rec {
			rec, recDay = v, d.Day
		}
		if v <= 0 {
			continue
		}
		if j, ok := at[d.SessionID]; ok {
			pts[j].v = math.Max(pts[j].v, v)
			continue
		}
		at[d.SessionID] = len(pts)
		pts = append(pts, point{d.Day, v})
	}
	for _, d := range list {
		row := historyLine{SessionID: d.SessionID, Date: w.shortDate(d.Day), Series: summarize(d.Entry), Note: d.Entry.Note}
		if _, v := best(d.Entry); v > 0 {
			row.E1RM = trimNum(v) + " kg"
		}
		h.Rows = append(h.Rows, row)
	}
	if rec > 0 {
		h.Record = fmt.Sprintf("%s %s (%s)", trimNum(rec), mt.unit, w.dayMonth(recDay))
	}
	if len(pts) == 0 {
		return
	}
	days := make([]time.Time, len(pts))
	vals := make([]float64, len(pts))
	for i, p := range pts {
		days[i], vals[i] = p.day, p.v
	}
	h.Chart = w.chart(days, vals, mt.unit)
}

// ---- Gráfica (SVG en el servidor) ----

type chartView struct {
	W, H    int
	Label   string
	Line    string // puntos de la polilínea
	Dots    []chartDot
	YTicks  []chartTick
	XTicks  []chartTick
	X0, X1  int // eje
	YBottom int
}

type chartDot struct {
	X, Y  string
	Title string
}

type chartTick struct {
	X, Y   string
	Label  string
	Anchor string
}

// perWeek es una media con un decimal, para leerla: f1, con punto, es para el SVG.
func perWeek(v float64) string { return trimNum(math.Round(v*10) / 10) }

func f1(v float64) string { return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64) }

// niceStep es un paso redondo (1, 2, 2,5 o 5 por potencia de 10).
func niceStep(raw float64) float64 {
	if raw <= 0 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if m*p >= raw {
			return m * p
		}
	}
	return 10 * p
}

func (w *web) chart(days []time.Time, vals []float64, unit string) *chartView {
	const W, H, padL, padR, padT, padB = 480, 240, 58, 16, 16, 34
	c := &chartView{W: W, H: H, X0: padL, X1: W - padR, YBottom: H - padB}
	lo, hi := vals[0], vals[0]
	for _, v := range vals {
		lo, hi = math.Min(lo, v), math.Max(hi, v)
	}
	if hi-lo < 1e-9 {
		lo, hi = lo-1, hi+1
		if lo < 0 {
			lo = 0
		}
	}
	step := niceStep((hi - lo) / 4)
	lo, hi = math.Floor(lo/step)*step, math.Ceil(hi/step)*step
	if hi == lo {
		hi = lo + step
	}
	plotW, plotH := float64(W-padL-padR), float64(H-padT-padB)
	y := func(v float64) float64 { return padT + (hi-v)/(hi-lo)*plotH }
	t0, t1 := days[0], days[len(days)-1]
	span := t1.Sub(t0).Hours()
	x := func(t time.Time) float64 {
		if span <= 0 {
			return padL + plotW/2
		}
		return padL + t.Sub(t0).Hours()/span*plotW
	}
	for v := lo; v <= hi+step/2; v += step {
		c.YTicks = append(c.YTicks, chartTick{X: strconv.Itoa(padL - 8), Y: f1(y(v)), Label: trimNum(v), Anchor: "end"})
	}
	var line []string
	for i, t := range days {
		px, py := f1(x(t)), f1(y(vals[i]))
		line = append(line, px+","+py)
		c.Dots = append(c.Dots, chartDot{X: px, Y: py, Title: fmt.Sprintf("%s: %s %s", w.dayMonth(t), trimNum(vals[i]), unit)})
	}
	c.Line = strings.Join(line, " ")
	ty := strconv.Itoa(H - 8)
	if span <= 0 {
		c.XTicks = []chartTick{{X: f1(padL + plotW/2), Y: ty, Label: w.dayMonth(t0), Anchor: "middle"}}
	} else {
		c.XTicks = []chartTick{{X: strconv.Itoa(padL), Y: ty, Label: w.dayMonth(t0), Anchor: "start"},
			{X: strconv.Itoa(W - padR), Y: ty, Label: w.dayMonth(t1), Anchor: "end"}}
	}
	c.Label = fmt.Sprintf("Evolución de %d sesiones, de %s a %s %s", len(vals), trimNum(vals[0]), trimNum(vals[len(vals)-1]), unit)
	return c
}

// ---- Importar ----

func (w *web) importPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	d := pageData{Page: ui.Page{Tab: "importar"}}
	q := r.URL.Query()
	if q.Has("hechas") {
		saved, err1 := strconv.Atoi(q.Get("hechas"))
		skipped, err2 := strconv.Atoi(q.Get("ya"))
		if err1 == nil && err2 == nil && saved >= 0 && skipped >= 0 {
			d.Done = &importDone{Saved: saved, Skipped: skipped}
		}
	}
	w.render(rw, r, "importar.html", d)
}

// importUpload lee el fichero en memoria (no se guarda ni se registra) y
// enseña la vista previa.
func (w *web) importUpload(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	d := pageData{Page: ui.Page{Tab: "importar"}}
	r.Body = http.MaxBytesReader(rw, r.Body, maxUpload+64<<10)
	text, err := readUpload(r)
	if err != nil {
		d.Error = app.Bad(formErr(err))
		w.render(rw, r, "importar.html", d)
		return
	}
	p, err := w.svc.previewImport(r.Context(), who.User, text)
	if err != nil {
		msg, ok := publicMsg(err)
		if !ok {
			w.fail(rw, r, "importar", err)
			return
		}
		d.Error = app.Bad(msg)
		w.render(rw, r, "importar.html", d)
		return
	}
	custom, _ := w.svc.store.customNames(r.Context(), who.User)
	d.Preview, d.Groups = w.previewOf(p, custom), append(customGroup(custom), catalogGroups()...)
	w.render(rw, r, "importar.html", d)
}

// readUpload saca el texto del campo «fichero»: un .txt o .md, o el .zip
// que hace el iPhone (con el .txt dentro). Todo en memoria.
func readUpload(r *http.Request) (string, error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return "", app.Bad("Elige el fichero de la exportación.")
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			return "", app.Bad("Elige el fichero de la exportación.")
		}
		if err != nil {
			return "", app.Bad("No se ha podido leer el fichero: ¿pasa de 5 MB?")
		}
		if part.FormName() != "fichero" {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(part, maxUpload+1))
		if err != nil {
			return "", app.Bad("No se ha podido leer el fichero: ¿pasa de 5 MB?")
		}
		if len(b) > maxUpload {
			return "", app.Bad("El fichero pasa de 5 MB: exporta el chat «Sin archivos».")
		}
		return chatText(b)
	}
}

func chatText(b []byte) (string, error) {
	if bytes.HasPrefix(b, []byte("PK\x03\x04")) {
		zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			return "", app.Bad("El .zip está dañado.")
		}
		var found bool
		for _, f := range zr.File {
			n := strings.ToLower(f.Name)
			if !strings.HasSuffix(n, ".txt") && !strings.HasSuffix(n, ".md") {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return "", app.Bad("El .zip está dañado.")
			}
			b, err = io.ReadAll(io.LimitReader(rc, maxUnzip+1))
			rc.Close()
			if err != nil {
				return "", app.Bad("El .zip está dañado.")
			}
			if len(b) > maxUnzip {
				return "", app.Bad("El chat del .zip es demasiado grande.")
			}
			found = true
			break
		}
		if !found {
			return "", app.Bad("El .zip no trae el chat (.txt).")
		}
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(b)) == 0 {
		return "", app.Bad("El fichero está vacío.")
	}
	if !utf8.Valid(b) {
		return "", app.Bad("El fichero no es texto: sube la exportación del chat (.txt, .md o .zip).")
	}
	return string(b), nil
}

func (w *web) previewOf(p *importPreview, custom map[string]string) *previewView {
	v := &previewView{ID: p.ID, Count: len(p.Sessions), Already: p.Already}
	if v.Count > 0 {
		v.From, v.To = w.dayMonth(p.Sessions[0].Day), w.dayMonth(p.Sessions[v.Count-1].Day)
	}
	for i := v.Count - 1; i >= 0 && len(v.Sample) < 12; i-- {
		x := p.Sessions[i]
		row := sampleRow{Date: w.shortDate(x.Day)}
		for _, e := range x.Exercises {
			if e.Key == "" {
				row.Names = append(row.Names, nameTag{Name: e.Name, Unknown: true})
			} else {
				row.Names = append(row.Names, nameTag{Name: exerciseName(e.Key, e.Name, custom)})
			}
		}
		v.Sample = append(v.Sample, row)
	}
	v.More = v.Count - len(v.Sample)
	v.Unknown = unknownRows(sortedKeys(p.Unknown), p.Likely)
	for i := range v.Unknown {
		v.Unknown[i].Count = p.Unknown[v.Unknown[i].Name]
	}
	return v
}

var reImportID = lazyRe(`^[0-9a-f]{16}$`)

func (w *web) importConfirm(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx := r.Context()
	d := pageData{Page: ui.Page{Tab: "importar"}}
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(rw, r.Body, 256<<10)
	if !reImportID().MatchString(id) || r.ParseForm() != nil {
		w.NotFound(rw, r)
		return
	}
	p, ok := w.svc.imports.get(who.User, id)
	if !ok {
		d.Error = app.Bad("La vista previa ha caducado: vuelve a subir el fichero.")
		w.render(rw, r, "importar.html", d)
		return
	}
	custom, err := w.svc.store.customNames(ctx, who.User)
	if err != nil {
		w.fail(rw, r, "importar", err)
		return
	}
	mapping := map[string]string{}
	for i, name := range sortedKeys(p.Unknown) {
		to := r.PostForm.Get(fmt.Sprintf("m_%d", i))
		if _, ok := lookup(to); !ok && to != "" && to != "nuevo" && custom[to] == "" {
			d.Error = app.Bad("Ese ejercicio no existe: elige uno de la lista.")
			d.Preview, d.Groups = w.previewOf(p, custom), append(customGroup(custom), catalogGroups()...)
			w.render(rw, r, "importar.html", d)
			return
		}
		mapping[name] = to
	}
	saved, skipped, err := w.svc.confirmImport(ctx, who.User, id, mapping)
	if err != nil {
		w.fail(rw, r, "importar", err)
		return
	}
	http.Redirect(rw, r, fmt.Sprintf("/importar?hechas=%d&ya=%d", saved, skipped), http.StatusSeeOther)
}

// FormErrs es el error de los números de una fila de la rutina, que van juntos.
func (d *pageData) FormErrs(i int) (out []template.HTML) {
	for _, p := range []string{"s", "mn", "mx", "kg", "r", "d", "n"} {
		if e := d.FieldError(fmt.Sprintf("%s_%d", p, i)); e != "" {
			out = append(out, e)
		}
	}
	return out
}
