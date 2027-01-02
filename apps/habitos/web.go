package habitos

import (
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"math"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/juntas"
	"homeserver/platform/ui"
)

// Páginas servidas desde el servidor con formularios POST y sin JavaScript:
// hoy (marcar lo de cada día), hábitos (con su ficha y su calendario), diario
// y datos (porcentajes y relaciones con el diario). Marcar es pulsar un botón
// de un formulario que vuelve a la misma página.

//go:embed web
var webFS embed.FS

const maxForm = 32 << 10

// pageData es lo que reciben las plantillas. Cada página usa su parte.
type pageData struct {
	ui.Page

	// Hoy y lista de hábitos
	Day      *dayNav
	Items    []habitRow
	Others   []habitRow // hoy: los que no tocan ese día
	DoneN    int        // hoy: de Items, los hechos
	Matrix   []habitRow // hoy: los últimos 30 días de cada uno
	Archived []habitRow
	Journal  *journalState

	// Ficha y formulario de un hábito
	Habit *habitRow
	Heat  *heatmap
	Edit  *dayEdit
	Form  *habitForm

	// Diario
	Entry     *entryForm
	Chart     *moodChart
	Month     *monthNav
	Entries   []entryRow
	MonthAvg  *monthAvg
	Nudge     settingsData
	NudgeTime string

	// Datos
	Stats     []habitRow
	Corrs     []corrRow
	Missing   string // de cuáles aún no se puede decir nada
	SleepCorr string
	Range     string
}

type dayNav struct {
	ISO, Label, Prev, Next string
	IsToday                bool
}

// habitRow es un hábito ya calculado para enseñarlo.
type habitRow struct {
	ID                 int64
	Label, Name, Emoji string
	Freq, Goal, Unit   string
	Amount             bool
	Done               bool   // hecho el día que se mira
	Value              string // cantidad del día que se mira
	Step               string // lo que suma el botón rápido
	StepLabel          string
	Streak, Best       string
	StreakN            int
	Week               string
	Month, Last30      string
	Remind             string
	Archived           bool
	Weekly             bool
	Scheduled          bool
	Created            string
	Base, DayISO, From string // para los formularios de marcar; From, si vuelve a la ficha
	Letter             string // la inicial, si no tiene emoji
	Squares            *squares
}

// square es un día de un hábito: si (hecho), medio, no (tocaba), hoy (aún puede) o libre.
type square struct {
	X     int
	Class string
}

type squares struct {
	W     int
	Cells []square
	Label string
}

type journalState struct {
	Written bool
	Today   bool
}

type dayEdit struct {
	ISO, Label string
	Done       bool
	Value      string
}

type dayOpt struct {
	Value      int
	Short, Day string
	On         bool
}

type habitForm struct {
	ID                      int64
	From                    string // fromAgenda, si se vuelve allí
	Name, Emoji, Kind       string
	Target, Unit            string
	FreqKind, Times, Remind string
	Days                    []dayOpt
}

type option struct {
	Value, Icon, Label string
	On                 bool
}

// scale es una escala de 1 a 5 del diario. Sin nada elegido no hay nada marcado.
type scale struct {
	Name, Legend string
	Options      []option
}

type entryForm struct {
	ISO, Label   string
	Exists       bool
	Mood, Energy scale
	Sleep        string
	Note         string
	Tags         string
	Origin       string
	Updated      string
}

type monthNav struct {
	Key, Label, Prev, Next string
}

type entryRow struct {
	ISO, Label   string
	Mood, Energy string
	MoodIcon     string
	Sleep        string
	Note         string
	Tags         []string
}

type monthAvg struct {
	Days                 int
	Mood, Energy, Sleep  string
	HasMood, HasEnergy   bool
	HasSleep             bool
	BestTag, BestTagMood string
}

type corrRow struct {
	Label         string
	Mood, Energy  string
	Sleep         string
	DoneN, OtherN int
	Up            bool
}

var moodNames = []string{"", "Muy mal", "Mal", "Normal", "Bien", "Muy bien"}
var moodLabels = []string{"", "😣 Muy mal", "🙁 Mal", "😐 Normal", "🙂 Bien", "😄 Muy bien"}
var moodIcons = []string{"", "😣", "🙁", "😐", "🙂", "😄"}
var energyLabels = []string{"", "Agotado", "Baja", "Normal", "Alta", "A tope"}

type web struct {
	*httpx.Site
	svc *service
}

func newWeb(env *app.Env, svc *service) (*web, error) {
	site, err := httpx.New(env, ui.App{
		Title:  "Hábitos",
		Accent: juntas.Agenda.Accent, Host: &juntas.Agenda,
		Tabs: []ui.Tab{
			{Key: "hoy", Label: "Hoy", Path: "/", Icon: `<circle cx="12" cy="12" r="8.5"/><path d="M8 12.3l2.8 2.8L16.2 9.5"/>`},
			{Key: "habitos", Label: "Hábitos", Path: "/habitos", Icon: `<rect x="4" y="4" width="6.5" height="6.5" rx="1.5"/><rect x="13.5" y="4" width="6.5" height="6.5" rx="1.5"/><rect x="4" y="13.5" width="6.5" height="6.5" rx="1.5"/><path d="M14 17l2 2 4-4.5"/>`},
			{Key: "diario", Label: "Diario", Path: "/diario", Icon: `<path d="M6 3.5h11a1.5 1.5 0 0 1 1.5 1.5v14a1.5 1.5 0 0 1-1.5 1.5H6z"/><path d="M6 3.5v17"/><path d="M10 8h5M10 11.5h5"/>`},
			{Key: "datos", Label: "Datos", Path: "/datos", Icon: `<path d="M4 19.5h16"/><path d="M7 16v-5M12 16V7M17 16v-8"/>`},
		},
		Foot:  "Tus hábitos y tu diario, cifrados en tu servidor.",
		Web:   webFS,
		Funcs: template.FuncMap{"dias": dayLinksOf},
		Flashes: map[string]string{
			"creado": "Hábito creado.", "guardado": "Guardado.", "borrado": "Borrado.", "archivado": "Archivado: ya no sale en Hoy.",
			"recuperado": "Vuelve a salir en Hoy.", "diario": "Apuntado en el diario.", "diario-borrado": "Día del diario borrado.",
			"ajustes": "Aviso guardado.",
		},
	})
	if err != nil {
		return nil, err
	}
	w := &web{site, svc}
	w.HandleFunc("GET /{$}", w.User(w.todayPage))
	w.HandleFunc("POST /marcar", w.User(w.markPost))
	w.HandleFunc("GET /habitos", w.User(w.habitsPage))
	w.HandleFunc("GET /habito/nuevo", w.User(w.newHabitPage))
	w.HandleFunc("POST /habito/nuevo", w.User(w.newHabitPost))
	w.HandleFunc("GET /habito/{id}", w.User(w.habitPage))
	w.HandleFunc("POST /habito/{id}", w.User(w.habitPost))
	w.HandleFunc("POST /habito/{id}/archivar", w.User(w.archivePost))
	w.HandleFunc("POST /habito/{id}/borrar", w.User(w.deletePost))
	w.HandleFunc("GET /diario", w.User(w.journalPage))
	w.HandleFunc("POST /diario", w.User(w.journalPost))
	w.HandleFunc("POST /diario/borrar", w.User(w.journalDelete))
	w.HandleFunc("POST /ajustes", w.User(w.settingsPost))
	w.HandleFunc("GET /datos", w.User(w.dataPage))
	w.HandleFunc("POST /api/avisos", w.User(w.notices))
	w.HandleFunc("POST /api/avisos/hecho", w.User(w.noticeDone))
	w.HandleFunc("POST /interno/hoy", w.internalToday)
	w.HandleFunc("POST /interno/dia", w.internalDay)
	return w, nil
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

func back(rw http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(rw, r, to, http.StatusSeeOther)
}

// problems son los errores que llegan en ?mal= tras una redirección, con su campo.
var problems = map[string]struct {
	Text  app.Bad
	Field string
}{
	"numero": {"Esa cantidad no es válida.", "cantidad"}, "dia": {"Ese día aún no ha llegado.", "dia"}, "hora": {"La hora del aviso va como 21:30.", "hora"},
}

func problemOf(r *http.Request) (field string, err error) {
	p, ok := problems[r.URL.Query().Get("mal")]
	if !ok {
		return "", nil
	}
	return p.Field, p.Text
}

// fieldOf es el campo del que habla un error, por lo que dice: así sale a su lado.
func fieldOf(err error) string {
	for _, x := range [][2]string{{"nombre", "nombre"}, {"se llama", "nombre"}, {"emoji", "emoji"}, {"objetivo", "objetivo"}, {"veces", "veces"},
		{"días de la semana", "dias"}, {"recordatorio", "recordatorio"}, {"sueño", "sueno"}, {"etiquetas", "etiquetas"}, {"nota", "nota"}} {
		if strings.Contains(err.Error(), x[0]) {
			return x[1]
		}
	}
	return ""
}

// fromAgenda es el valor de «desde» en lo que se hace sin salir de la Agenda: se vuelve a ella.
const fromAgenda = "agenda"

// origin es ese valor si la petición lo trae y la cuenta tiene la Agenda; si no, nada.
func origin(r *http.Request, v string) string {
	if v == fromAgenda && slices.Contains(httpx.Juntas(r), juntas.Agenda.App) {
		return v
	}
	return ""
}

// InAgenda dice si se está viendo dentro de la Agenda.
func (d *pageData) InAgenda() bool { return slices.Contains(d.Juntas, juntas.Agenda.App) }

func idStr(id int64) string { return strconv.FormatInt(id, 10) }

// pickDay lee ?dia= (por defecto, hoy). Nunca en el futuro.
func (w *web) pickDay(s string) time.Time {
	today := w.svc.today()
	d, err := fmtes.ParseDay(s)
	if err != nil || d.After(today) || d.Year() < firstYear {
		return today
	}
	return d
}

// capFirst pone en mayúscula la primera letra.
func capFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

// dayLinks son los enlaces al día de antes, al de después y a hoy, si no se está en él.
type dayLinks struct{ Prev, Next, Today string }

func dayLinksOf(d *pageData, path, hash string) dayLinks {
	link := func(day string) string { return d.Base + path + "?dia=" + day + hash }
	l := dayLinks{Prev: link(d.Day.Prev)}
	if d.Day.Next != "" {
		l.Next = link(d.Day.Next)
	}
	if !d.Day.IsToday {
		l.Today = d.Base + path + hash
	}
	return l
}

func navOf(d, today time.Time) *dayNav {
	n := &dayNav{ISO: fmtes.ISODay(d), Label: relDay(d, today), Prev: fmtes.ISODay(d.Add(-dayUnit)), IsToday: d.Equal(today)}
	if n.Label == "hoy" || n.Label == "ayer" {
		n.Label += ", " + fmtes.LongDate(d, today)
	}
	n.Label = capFirst(n.Label)
	if d.Before(today) {
		n.Next = fmtes.ISODay(d.Add(dayUnit))
	}
	return n
}

// quickStep es lo que suma el botón rápido de un hábito de cantidad.
func quickStep(target float64) float64 {
	switch {
	case target <= 12:
		return 1
	case target <= 60:
		return 5
	case target <= 300:
		return 10
	}
	return math.Max(math.Round(target/10), 1)
}

func pctOr(r ratio) string {
	if p, ok := r.pct(); ok {
		return fmtes.Pct(p)
	}
	return "—"
}

// rowOf calcula la fila de un hábito, con lo hecho el día day.
func rowOf(h habit, m marks, today, day time.Time) habitRow {
	st := statsOf(h, m, today)
	monday := weekStart(day)
	row := habitRow{Letter: initialOf(h.Name), Squares: squaresOf(h, m, today, monday, monday.Add(6*dayUnit), 18),
		ID: h.ID, Label: h.label(), Name: h.Name, Emoji: h.Emoji, Freq: freqText(h.Freq), Goal: h.goalText(), Unit: h.Unit,
		Amount: h.Kind == kindAmount, Done: h.done(m, day), Remind: h.Remind, Archived: h.Archived, Weekly: h.weekly(),
		StreakN: st.Current, Month: pctOr(st.Month), Last30: pctOr(st.Last30), Created: fmtes.ShortDate(h.startDay(m), today)}
	if st.Current > 0 {
		row.Streak = h.streakUnit(st.Current)
	}
	if st.Best > 0 {
		row.Best = h.streakUnit(st.Best)
	}
	if h.weekly() {
		row.Week = strconv.Itoa(st.WeekDone) + " de " + strconv.Itoa(st.WeekTotal) + " esta semana"
	} else {
		row.Week = strconv.Itoa(st.WeekDone) + " de " + strconv.Itoa(st.WeekTotal) + " días esta semana"
	}
	if day.Equal(today) {
		row.Scheduled = st.ScheduledToday
	} else {
		row.Scheduled = h.weekly() || h.scheduled(day)
	}
	if h.Kind == kindAmount {
		v := m[fmtes.ISODay(day)]
		row.Value = trimNum(v, 2)
		step := quickStep(h.target())
		row.Step = trimNum(step, 2)
		row.StepLabel = "+" + row.Step
	}
	return row
}

func initialOf(name string) string {
	for _, c := range name {
		return strings.ToUpper(string(c))
	}
	return ""
}

// squaresOf son los días de from a to, a step de distancia. En los semanales ningún día
// suelto está sin hacer: solo se ven los hechos.
func squaresOf(h habit, m marks, today, from, to time.Time, step int) *squares {
	q := &squares{}
	start := h.startDay(m)
	done, total := 0, 0
	for d := from; !d.After(to); d = d.Add(dayUnit) {
		c := square{X: len(q.Cells) * step, Class: "libre"}
		total++
		switch v := m[fmtes.ISODay(d)]; {
		case d.After(today):
			total--
		case h.done(m, d):
			c.Class = "si"
			done++
		case v > 0:
			c.Class = "medio"
		case h.weekly() || d.Before(start) || !h.scheduled(d):
		case d.Equal(today):
			c.Class = "hoy"
		default:
			c.Class = "no"
		}
		q.Cells = append(q.Cells, c)
	}
	q.W = len(q.Cells) * step
	q.Label = strconv.Itoa(done) + " de los últimos " + fmtes.Plural(total, "día", "días")
	if to.Sub(from) < 7*dayUnit {
		q.Label = "Esa semana, " + fmtes.Plural(done, "día hecho", "días hechos")
	}
	return q
}

// ---- Hoy ----

func (w *web) todayPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	v, err := w.svc.load(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "hoy", err)
		return
	}
	day := w.pickDay(r.URL.Query().Get("dia"))
	d := pageData{Page: ui.Page{Tab: "hoy"}, Day: navOf(day, v.today)}
	switch {
	case !d.Day.IsToday:
		d.Title = d.Day.Label
	case slices.Contains(httpx.Juntas(r), juntas.Agenda.App): // ahí el título de la app es «Agenda»
		d.Title = "Hábitos"
	}
	d.Field, d.Error = problemOf(r)
	for _, h := range v.active() {
		if day.Before(fmtes.Day(h.Created)) && len(v.m(h)) == 0 {
			continue
		}
		row := rowOf(h, v.m(h), v.today, day)
		row.Base, row.DayISO = httpx.Base(r), fmtes.ISODay(day)
		if row.Scheduled || row.Done {
			d.Items = append(d.Items, row)
		} else {
			d.Others = append(d.Others, row)
		}
	}
	d.count(v.habits, v.marks, v.today)
	written, err := w.svc.store.hasEntry(r.Context(), who.User, day)
	if err != nil {
		w.Fail(rw, r, "hoy", err)
		return
	}
	d.Journal = &journalState{Written: written, Today: d.Day.IsToday}
	w.render(rw, r, "hoy.html", d)
}

// count pone cuántos van hechos y el mes de cada uno, en el orden de la lista.
func (d *pageData) count(habits []habit, all map[int64]marks, today time.Time) {
	byID := map[int64]habit{}
	for _, h := range habits {
		byID[h.ID] = h
	}
	for _, row := range d.Items {
		if row.Done {
			d.DoneN++
		}
	}
	for _, row := range slices.Concat(d.Items, d.Others) {
		row.Squares = squaresOf(byID[row.ID], all[row.ID], today, today.Add(-29*dayUnit), today, 18)
		d.Matrix = append(d.Matrix, row)
	}
}

// markPost es pulsar un botón de un hábito: hecho, deshacer, sumar o fijar
// la cantidad.
func (w *web) markPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	f := r.PostForm
	id, err := strconv.ParseInt(f.Get("habito"), 10, 64)
	if err != nil || id <= 0 {
		w.NotFound(rw, r)
		return
	}
	day, err := fmtes.ParseDay(f.Get("dia"))
	if err != nil {
		http.Error(rw, "Fecha no válida.", http.StatusBadRequest)
		return
	}
	h, err := w.svc.store.habit(r.Context(), who.User, id)
	if errors.Is(err, app.ErrNotFound) {
		w.NotFound(rw, r)
		return
	} else if err != nil {
		w.Fail(rw, r, "marcar", err)
		return
	}
	var amount float64
	change := func(float64) float64 { return amount }
	switch f.Get("accion") {
	case "hecho":
		amount = h.target()
	case "deshacer":
		amount = 0
	case "sumar":
		step, err := fmtes.ParseNum(f.Get("cantidad"))
		if err != nil {
			step = 1
		}
		change = func(cur float64) float64 { return cur + step }
	case "fijar":
		v := strings.TrimSpace(f.Get("cantidad"))
		if v != "" {
			if amount, err = fmtes.ParseNum(v); err != nil {
				w.markBack(rw, r, h.ID, day, "numero")
				return
			}
		}
	default:
		http.Error(rw, "Acción no válida.", http.StatusBadRequest)
		return
	}
	if err := w.svc.changeAmount(r.Context(), who.User, h, day, "web", change); err != nil {
		if app.IsBad(err) {
			problem := "numero"
			if day.After(w.svc.today()) {
				problem = "dia"
			}
			w.markBack(rw, r, h.ID, day, problem)
			return
		}
		w.Fail(rw, r, "marcar", err)
		return
	}
	w.markBack(rw, r, h.ID, day, "")
}

// markBack vuelve a donde se pulsó: Hoy, la ficha del hábito o la portada de la Agenda. Un
// error, o un día que no es hoy (la página se quedó abierta), lo cuenta Hoy.
func (w *web) markBack(rw http.ResponseWriter, r *http.Request, id int64, day time.Time, problem string) {
	if problem == "" && day.Equal(w.svc.today()) && origin(r, r.PostForm.Get("desde")) != "" {
		httpx.BackTo(rw, r, juntas.Agenda.App, "/#h"+idStr(id), "")
		return
	}
	fromHabit := r.PostForm.Get("desde") == "ficha"
	v := url.Values{}
	if fromHabit || !day.Equal(w.svc.today()) {
		v.Set("dia", fmtes.ISODay(day))
	}
	if problem != "" {
		v.Set("mal", problem)
	}
	q := ""
	if len(v) > 0 {
		q = "?" + v.Encode()
	}
	if fromHabit {
		back(rw, r, "/habito/"+idStr(id)+q+"#dia")
		return
	}
	back(rw, r, "/"+q+"#h"+idStr(id))
}

// ---- Hábitos ----

func (w *web) habitsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	v, err := w.svc.load(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "habitos", err)
		return
	}
	d := pageData{Page: ui.Page{Tab: "habitos", Title: "Hábitos"}}
	for _, h := range v.habits {
		row := rowOf(h, v.m(h), v.today, v.today)
		if h.Archived {
			d.Archived = append(d.Archived, row)
		} else {
			d.Items = append(d.Items, row)
		}
	}
	w.render(rw, r, "habitos.html", d)
}

func dayOpts(on []int) []dayOpt {
	var out []dayOpt
	for _, wd := range weekOrder {
		out = append(out, dayOpt{Value: wd, Short: shortDays[wd], Day: weekdays[wd], On: slices.Contains(on, wd)})
	}
	return out
}

func formOf(h habit) *habitForm {
	f := &habitForm{ID: h.ID, Name: h.Name, Emoji: h.Emoji, Kind: h.Kind, Unit: h.Unit, FreqKind: h.Freq.Kind, Remind: h.Remind, Days: dayOpts(h.Freq.Days), Times: "3"}
	if h.Kind == kindAmount {
		f.Target = trimNum(h.Target, 3)
	}
	if h.weekly() {
		f.Times = strconv.Itoa(h.Freq.Times)
	}
	return f
}

// readHabit lee el formulario de un hábito.
func readHabit(r *http.Request) (*habitForm, habitInput, error) {
	p := r.PostForm
	f := &habitForm{Name: p.Get("nombre"), Emoji: p.Get("emoji"), Kind: p.Get("tipo"), Target: p.Get("objetivo"), Unit: p.Get("unidad"),
		FreqKind: p.Get("frecuencia"), Times: p.Get("veces"), Remind: p.Get("recordatorio")}
	in := habitInput{Name: f.Name, Emoji: f.Emoji, Kind: f.Kind, Unit: f.Unit, Remind: f.Remind, Freq: freq{Kind: f.FreqKind}}
	var days []int
	for _, s := range p["dias"] {
		if n, err := strconv.Atoi(s); err == nil {
			days = append(days, n)
		}
	}
	f.Days = dayOpts(days)
	in.Freq.Days = days
	if f.FreqKind == freqWeekly {
		n, err := strconv.Atoi(strings.TrimSpace(f.Times))
		if err != nil {
			return f, in, app.Bad("Las veces por semana van de 1 a 7.")
		}
		in.Freq.Times = n
	}
	if f.Kind == kindAmount {
		t, err := fmtes.ParseNum(f.Target)
		if err != nil {
			return f, in, app.Bad("Pon el objetivo de cada día: un número mayor que cero (8 vasos, 20 min…).")
		}
		in.Target = t
	}
	return f, in, nil
}

func (w *web) newHabitPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	f := &habitForm{Kind: kindYesNo, FreqKind: freqDaily, Times: "3", Days: dayOpts(nil), From: origin(r, r.URL.Query().Get("desde"))}
	w.render(rw, r, "habito-form.html", pageData{Page: ui.Page{Tab: "habitos", Title: "Nuevo hábito"}, Form: f})
}

func (w *web) newHabitPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	f, in, err := readHabit(r)
	f.From = origin(r, r.PostForm.Get("desde"))
	var h habit
	if err == nil {
		h, err = w.svc.createHabit(r.Context(), who.User, in)
	}
	if app.IsBad(err) {
		w.render(rw, r, "habito-form.html", pageData{Page: ui.Page{Tab: "habitos", Title: "Nuevo hábito", Error: err, Field: fieldOf(err)}, Form: f})
		return
	} else if err != nil {
		w.Fail(rw, r, "crear hábito", err)
		return
	}
	if f.From != "" && statsOf(h, nil, w.svc.today()).ScheduledToday { // si hoy no toca, allí no sale
		httpx.BackTo(rw, r, juntas.Agenda.App, "/#h"+idStr(h.ID), "creado")
		return
	}
	back(rw, r, "/habito/"+idStr(h.ID)+"?ok=creado")
}

func (w *web) habitPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	field, err := problemOf(r)
	w.renderHabit(rw, r, who, id, nil, err, field)
}

func (w *web) renderHabit(rw http.ResponseWriter, r *http.Request, who app.Identity, id int64, f *habitForm, problem error, field string) {
	h, err := w.svc.store.habit(r.Context(), who.User, id)
	if errors.Is(err, app.ErrNotFound) {
		w.NotFound(rw, r)
		return
	} else if err != nil {
		w.Fail(rw, r, "hábito", err)
		return
	}
	m, err := w.svc.store.habitMarks(r.Context(), who.User, id)
	if err != nil {
		w.Fail(rw, r, "hábito", err)
		return
	}
	today := w.svc.today()
	day := w.pickDay(r.URL.Query().Get("dia"))
	row := rowOf(h, m, today, day)
	row.Base, row.DayISO, row.From = httpx.Base(r), fmtes.ISODay(day), "ficha"
	if f == nil {
		f = formOf(h)
	}
	d := pageData{Page: ui.Page{Tab: "habitos", Title: h.Name, Error: problem, Field: field}, Habit: &row, Form: f,
		Heat: buildHeatmap(h, m, today, day, 26),
		Day:  navOf(day, today), Edit: &dayEdit{ISO: fmtes.ISODay(day), Label: relDay(day, today), Done: h.done(m, day), Value: trimNum(m[fmtes.ISODay(day)], 3)}}
	w.render(rw, r, "habito.html", d)
}

func (w *web) habitPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok || !httpx.Form(rw, r, maxForm) {
		if !ok {
			w.NotFound(rw, r)
		}
		return
	}
	f, in, err := readHabit(r)
	f.ID = id
	if err == nil {
		_, err = w.svc.editHabit(r.Context(), who.User, id, in)
	}
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case app.IsBad(err):
		w.renderHabit(rw, r, who, id, f, err, fieldOf(err))
	case err != nil:
		w.Fail(rw, r, "editar hábito", err)
	default:
		back(rw, r, "/habito/"+idStr(id)+"?ok=guardado")
	}
}

func (w *web) archivePost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok || !httpx.Form(rw, r, maxForm) {
		if !ok {
			w.NotFound(rw, r)
		}
		return
	}
	on := r.PostForm.Get("on") == "1"
	err := w.svc.setArchived(r.Context(), who.User, id, on)
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case err != nil:
		w.Fail(rw, r, "archivar", err)
	case on:
		back(rw, r, "/habito/"+idStr(id)+"?ok=archivado")
	default:
		back(rw, r, "/habito/"+idStr(id)+"?ok=recuperado")
	}
}

func (w *web) deletePost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok || !httpx.Form(rw, r, maxForm) {
		if !ok {
			w.NotFound(rw, r)
		}
		return
	}
	if r.PostForm.Get("confirmar") != "1" {
		if _, err := w.svc.store.habit(r.Context(), who.User, id); err != nil {
			w.NotFound(rw, r)
			return
		}
		back(rw, r, "/habito/"+idStr(id)+"?borrar=1#borrar")
		return
	}
	err := w.svc.store.deleteHabit(r.Context(), who.User, id)
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case err != nil:
		w.Fail(rw, r, "borrar hábito", err)
	default:
		back(rw, r, "/habitos?ok=borrado")
	}
}

// ---- Diario ----

func moodScale(sel int) scale { return scaleOf("animo", "Ánimo", moodIcons, moodNames, sel) }

func energyScale(sel int) scale {
	return scaleOf("energia", "Energía", []string{"", "1", "2", "3", "4", "5"}, energyLabels, sel)
}

func scaleOf(name, legend string, icons, labels []string, sel int) scale {
	c := scale{Name: name, Legend: legend}
	for i := 1; i < len(labels); i++ {
		c.Options = append(c.Options, option{Value: strconv.Itoa(i), Icon: icons[i], Label: labels[i], On: sel == i})
	}
	return c
}

func entryFormOf(e entry, exists bool, today time.Time) *entryForm {
	f := &entryForm{ISO: fmtes.ISODay(e.Day), Label: capFirst(relDay(e.Day, today)), Exists: exists,
		Mood: moodScale(e.Mood), Energy: energyScale(e.Energy), Note: e.Note, Tags: strings.Join(e.Tags, ", "), Origin: e.Origin}
	if e.Sleep != nil {
		f.Sleep = trimNum(*e.Sleep, 2)
	}
	if exists && !e.Updated.IsZero() {
		f.Updated = fmtes.ShortDate(fmtes.Day(e.Updated), today) + " a las " + e.Updated.In(madrid).Format("15:04")
	}
	return f
}

// pickMonth lee ?mes=AAAA-MM (por defecto, el del día elegido).
func pickMonth(s string, day time.Time) time.Time {
	if t, err := time.Parse("2006-01", strings.TrimSpace(s)); err == nil && t.Year() >= firstYear {
		return t
	}
	return fmtes.MonthOf(day)
}

func (w *web) journalPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	day := w.pickDay(r.URL.Query().Get("dia"))
	e, exists, err := w.svc.store.entry(r.Context(), who.User, day)
	if err != nil {
		w.Fail(rw, r, "diario", err)
		return
	}
	field, problem := problemOf(r)
	w.renderJournal(rw, r, who, entryFormOf(e, exists, w.svc.today()), problem, field)
}

func (w *web) renderJournal(rw http.ResponseWriter, r *http.Request, who app.Identity, f *entryForm, problem error, field string) {
	today := w.svc.today()
	day, _ := fmtes.ParseDay(f.ISO)
	list, nav, _, err := w.month(r, who, day, "/diario?dia="+f.ISO+"&mes=")
	if err != nil {
		w.Fail(rw, r, "diario", err)
		return
	}
	prefs, err := w.svc.store.settings(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "diario", err)
		return
	}
	d := pageData{Page: ui.Page{Tab: "diario", Title: "Diario", Error: problem, Field: field}, Day: navOf(day, today), Entry: f, Month: nav,
		Nudge: prefs, NudgeTime: prefs.nudgeTime()}
	for i := len(list) - 1; i >= 0; i-- {
		d.Entries = append(d.Entries, entryRowOf(list[i], today))
	}
	w.render(rw, r, "diario.html", d)
}

// month es lo escrito en el mes de ?mes= (por defecto, el de day; nunca uno por llegar), y
// los enlaces a los de al lado, que son path y el mes.
func (w *web) month(r *http.Request, who app.Identity, day time.Time, path string) ([]entry, *monthNav, time.Time, error) {
	last := fmtes.MonthOf(w.svc.today())
	month := pickMonth(r.URL.Query().Get("mes"), day)
	if month.After(last) {
		month = last
	}
	link := func(n int) string { return httpx.Base(r) + path + month.AddDate(0, n, 0).Format("2006-01") + "#mes" }
	nav := &monthNav{Key: month.Format("2006-01"), Label: monthName(month), Prev: link(-1)}
	if month.Before(last) {
		nav.Next = link(1)
	}
	list, err := w.svc.store.entries(r.Context(), who.User, month, month.AddDate(0, 1, -1))
	return list, nav, month, err
}

func entryRowOf(e entry, today time.Time) entryRow {
	row := entryRow{ISO: fmtes.ISODay(e.Day), Label: fmtes.LongDate(e.Day, today), Note: e.Note, Tags: e.Tags}
	if e.Mood > 0 {
		row.Mood, row.MoodIcon = moodLabels[e.Mood], moodIcons[e.Mood]
	}
	if e.Energy > 0 {
		row.Energy = "energía: " + strings.ToLower(energyLabels[e.Energy])
	}
	if e.Sleep != nil {
		row.Sleep = trimNum(*e.Sleep, 2) + " h de sueño"
	}
	return row
}

// monthAverages son las medias del mes y la etiqueta con mejor ánimo.
func monthAverages(list []entry) *monthAvg {
	if len(list) == 0 {
		return nil
	}
	var mood, energy, sleep avg
	tags := map[string]*avg{}
	for _, e := range list {
		if e.Mood > 0 {
			mood.add(float64(e.Mood))
			for _, t := range e.Tags {
				if tags[t] == nil {
					tags[t] = &avg{}
				}
				tags[t].add(float64(e.Mood))
			}
		}
		if e.Energy > 0 {
			energy.add(float64(e.Energy))
		}
		if e.Sleep != nil {
			sleep.add(*e.Sleep)
		}
	}
	a := &monthAvg{Days: len(list)}
	if v, ok := mood.value(); ok {
		a.Mood, a.HasMood = fmtes.Num(v, 1), true
	}
	if v, ok := energy.value(); ok {
		a.Energy, a.HasEnergy = fmtes.Num(v, 1), true
	}
	if v, ok := sleep.value(); ok {
		a.Sleep, a.HasSleep = fmtes.Num(v, 1)+" h", true
	}
	best, bestV := "", 0.0
	for t, x := range tags {
		if v, _ := x.value(); x.N >= 2 && (v > bestV || v == bestV && t < best) {
			best, bestV = t, v
		}
	}
	if best != "" {
		a.BestTag, a.BestTagMood = best, fmtes.Num(bestV, 1)
	}
	return a
}

// readEntry lee el formulario del diario.
func readEntry(r *http.Request) (*entryForm, entryData, error) {
	p := r.PostForm
	var d entryData
	d.Mood, _ = strconv.Atoi(p.Get("animo"))
	d.Energy, _ = strconv.Atoi(p.Get("energia"))
	d.Note = p.Get("nota")
	d.Tags = []string{p.Get("etiquetas")}
	d.Origin = "web"
	f := &entryForm{ISO: p.Get("dia"), Mood: moodScale(d.Mood), Energy: energyScale(d.Energy), Sleep: p.Get("sueno"),
		Note: d.Note, Tags: p.Get("etiquetas"), Exists: true}
	if s := strings.TrimSpace(f.Sleep); s != "" {
		v, err := fmtes.ParseNum(strings.TrimSuffix(strings.TrimSpace(strings.TrimSuffix(s, "h")), " "))
		if err != nil {
			return f, d, app.Bad("Las horas de sueño, con un número: 7 o 7,5.")
		}
		d.Sleep = &v
	}
	return f, d, nil
}

func (w *web) journalPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	day, err := fmtes.ParseDay(r.PostForm.Get("dia"))
	if err != nil {
		http.Error(rw, "Fecha no válida.", http.StatusBadRequest)
		return
	}
	f, d, err := readEntry(r)
	if err == nil {
		err = w.svc.saveEntry(r.Context(), who.User, day, d)
	}
	if app.IsBad(err) {
		f.Label = capFirst(relDay(day, w.svc.today()))
		w.renderJournal(rw, r, who, f, err, fieldOf(err))
		return
	} else if err != nil {
		w.Fail(rw, r, "diario", err)
		return
	}
	q := "?ok=diario"
	if !day.Equal(w.svc.today()) {
		q = "?dia=" + fmtes.ISODay(day) + "&ok=diario"
	}
	back(rw, r, "/diario"+q)
}

func (w *web) journalDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	day, err := fmtes.ParseDay(r.PostForm.Get("dia"))
	if err != nil {
		http.Error(rw, "Fecha no válida.", http.StatusBadRequest)
		return
	}
	if r.PostForm.Get("confirmar") != "1" {
		back(rw, r, "/diario?dia="+fmtes.ISODay(day)+"&borrar=1#borrar")
		return
	}
	if err := w.svc.store.deleteEntry(r.Context(), who.User, day); err != nil {
		w.Fail(rw, r, "borrar diario", err)
		return
	}
	back(rw, r, "/diario?dia="+fmtes.ISODay(day)+"&ok=diario-borrado")
}

func (w *web) settingsPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	d := settingsData{Nudge: r.PostForm.Get("aviso") == "1"}
	if t := strings.TrimSpace(r.PostForm.Get("hora")); t != "" {
		m, err := parseHour(t)
		if err != nil {
			back(rw, r, "/diario?mal=hora#aviso")
			return
		}
		d.NudgeTime = hourText(m)
	}
	if err := w.svc.saveSettings(r.Context(), who.User, d); err != nil {
		w.Fail(rw, r, "ajustes", err)
		return
	}
	back(rw, r, "/diario?ok=ajustes#aviso")
}

// ---- Datos ----

const corrDays = 90

func corrRowOf(c corr) corrRow {
	row := corrRow{Label: c.Habit.label(), DoneN: c.MoodDone.N, OtherN: c.MoodOther.N}
	pair := func(a, b avg, dec int, unit string) string {
		x, ok1 := a.value()
		y, ok2 := b.value()
		if !ok1 || !ok2 {
			return ""
		}
		return fmtes.Num(x, dec) + unit + " cuando lo haces y " + fmtes.Num(y, dec) + unit + " cuando no"
	}
	row.Mood = pair(c.MoodDone, c.MoodOther, 1, "")
	row.Energy = pair(c.EnergyDone, c.EnergyOther, 1, "")
	row.Sleep = pair(c.SleepDone, c.SleepOther, 1, " h")
	x, _ := c.MoodDone.value()
	y, _ := c.MoodOther.value()
	row.Up = x > y
	return row
}

func (w *web) dataPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	v, err := w.svc.load(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "datos", err)
		return
	}
	from := v.today.Add(-(corrDays - 1) * dayUnit)
	list, err := w.svc.store.entries(r.Context(), who.User, from, v.today)
	if err != nil {
		w.Fail(rw, r, "datos", err)
		return
	}
	d := pageData{Page: ui.Page{Tab: "datos", Title: "Datos"}, Range: strconv.Itoa(corrDays)}
	for _, h := range v.active() {
		d.Stats = append(d.Stats, rowOf(h, v.m(h), v.today, v.today))
	}
	d.relate(correlations(v.active(), v.marks, list, from, v.today))
	d.SleepCorr = sleepCorrText(list, from)
	month, nav, first, err := w.month(r, who, v.today, "/datos?mes=")
	if err != nil {
		w.Fail(rw, r, "datos", err)
		return
	}
	d.Month, d.MonthAvg, d.Chart = nav, monthAverages(month), buildMoodChart(month, first)
	w.render(rw, r, "datos.html", d)
}

// relate pone lo que se puede decir de cada hábito con el diario, y los demás en una frase.
func (d *pageData) relate(list []corr) {
	var few []string
	for _, c := range list {
		if c.enough() {
			d.Corrs = append(d.Corrs, corrRowOf(c))
		} else {
			few = append(few, c.Habit.Name)
		}
	}
	if len(few) > 0 {
		d.Missing = "Faltan días con el ánimo apuntado (al menos " + strconv.Itoa(minCorrDays) + " haciéndolo y " + strconv.Itoa(minCorrDays) + " sin hacerlo) para: " + strings.Join(few, ", ") + "."
	}
}

// sleepCorrText compara el ánimo de los días tras dormir 7 h o más con el
// de los que menos.
func sleepCorrText(list []entry, from time.Time) string {
	enough, little := sleepMood(list, 7, from)
	x, ok1 := enough.value()
	y, ok2 := little.value()
	if !ok1 || !ok2 || enough.N < minCorrDays || little.N < minCorrDays {
		return ""
	}
	return "Ánimo medio de " + fmtes.Num(x, 1) + " los días que duermes 7 h o más (" + fmtes.Plural(enough.N, "día", "días") + ") y de " +
		fmtes.Num(y, 1) + " los que duermes menos (" + fmtes.Plural(little.N, "día", "días") + ")."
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

// noticeDone es POST /api/avisos/hecho: la persona ha pulsado «Hecho» en un aviso. Marca, no
// alterna. Solo JSON y nunca desde otra web: un formulario de fuera no puede llamarlo.
func (w *web) noticeDone(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if site := r.Header.Get("Sec-Fetch-Site"); mt != "application/json" || site != "" && site != "same-origin" {
		http.Error(rw, "no se acepta", http.StatusForbidden)
		return
	}
	var in struct {
		Ref string `json:"ref"`
	}
	if json.NewDecoder(http.MaxBytesReader(rw, r.Body, 4<<10)).Decode(&in) != nil {
		http.Error(rw, "petición no válida", http.StatusBadRequest)
		return
	}
	switch err := w.svc.markDone(r.Context(), who.User, in.Ref); {
	case errors.Is(err, app.ErrNotFound):
		http.Error(rw, "ya no existe", http.StatusNotFound)
	case err != nil:
		w.svc.log.Warn("dar por hecho un aviso", "err", app.Cause(err))
		http.Error(rw, "error", http.StatusInternalServerError)
	default:
		rw.Header().Set("Content-Type", "application/json")
		rw.Write([]byte("{}"))
	}
}
