package casa

import (
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// Páginas servidas desde el servidor con formularios POST y sin JavaScript:
// luz (cuándo poner la lavadora y qué toca en casa), mantenimiento (con la ficha
// de cada tarea y los avisos) y lecturas de los contadores.

//go:embed web
var webFS embed.FS

const maxForm = 16 << 10

// pageData es lo que reciben las plantillas. Cada página usa su parte.
type pageData struct {
	ui.Page // Tab: luz, mantenimiento, lecturas

	// Luz
	Today, Tomorrow *luzView
	Source          sourceView
	NoTomorrow      string // por qué no están los de mañana

	// Mantenimiento. En Luz, Tasks es solo lo que ya toca, y Next, lo siguiente.
	Tasks   []taskRow
	Next    *taskRow
	Late    int // sale también en la pestaña
	Due     int
	TForm   taskForm
	Units   []ui.Option
	Suggest []suggestion

	// Ficha de una tarea
	Task *taskView

	// Lecturas
	MeterTabs []meterTab
	Meter     *meterSummary
	RForm     readingForm
	Doubt     *doubtView
	Reading   *readingRow // la ficha de una

	// Ajustes
	Settings settingsForm
}

type sourceView struct {
	OK      bool
	Pending bool
	Last    string
	Error   string
	Retry   string
}

type hourRow struct {
	Label, Price, Level string
	Now                 bool
}

// luzView son los precios de un día: lo primero, la respuesta.
type luzView struct {
	Head, Sub   string // «Mejor, de 14 a 17 h» y lo que cuesta
	Strip       *strip
	Lo, Hi, Avg string
	LoAt, HiAt  string // «a las 14 h»
	Two         string // si bastan dos horas
	Hours       []hourRow
}

type taskRow struct {
	ID                     int64
	Name, Every, Last, Due string
	When, State, StateName string // When ya dice cómo va: «Atrasada 20 días»
	Note                   string
}

type taskForm struct {
	Name, Every, Unit, Last, Due, Note string
}

type taskView struct {
	taskRow
	Done     []string
	Template bool
}

type meterTab struct {
	Key, Label string
	On         bool
}

type readingRow struct {
	ID               int64
	Day, Value, Note string
	Used, PerDay     string
	Days             string // los que van desde la anterior
	Reset, First     bool
}

// setUse apunta lo gastado hasta ella.
func (r *readingRow) setUse(p usage) {
	r.Reset = p.Reset
	if !p.Reset {
		r.Used, r.PerDay, r.Days = "+"+value(p.Used), rate(p.PerDay), fmtes.Plural(p.Days, "día", "días")
	}
}

type meterSummary struct {
	Key, Label, Unit    string
	HasLast             bool
	Last, LastDay       string
	HasUse              bool
	LastUse, LastPerDay string
	LastSpan            string
	HasAvg              bool
	AvgDay, AvgDays     string
	YearUsed            string
	Chart               *barChart
	Rows                []readingRow
	More                int
}

type readingForm struct {
	Meter, Day, Value, Note string
	NoteSeen                bool // viene de la ficha, con la nota delante: vacía es que se quita
	Other                   bool // no es de hoy: la fecha, a la vista
}

// doubtView es lo que se pregunta antes de guardar una lectura que pisa otra o no cuadra.
type doubtView struct {
	Title, Text, Yes string
	Key              string // lo que se está contestando (doubt.key)
}

type settingsForm struct {
	Maint, Low, High             bool
	LowBelow, HighAbove, GasUnit string
}

type web struct {
	*httpx.Site
	svc *service
}

// tabs son las pestañas, con las tareas atrasadas contadas en la suya.
func tabs(late int) []ui.Tab {
	maint := "Mantenimiento"
	if late > 0 {
		maint += " (" + strconv.Itoa(late) + ")"
	}
	return []ui.Tab{
		{Key: "luz", Label: "Luz", Path: "/", Icon: `<path d="M13 2.5L5.5 13.5h6l-1 8 8-11.5h-6z"/>`},
		{Key: "mantenimiento", Label: maint, Path: "/mantenimiento", Icon: `<path d="M14.5 6.5a4 4 0 0 0 5 5l-8.5 8.5a2.1 2.1 0 0 1-3-3z"/><path d="M14.5 6.5l2.5-2.5 3 3-2.5 2.5"/>`},
		{Key: "lecturas", Label: "Lecturas", Path: "/lecturas", Icon: `<path d="M4.5 17a8 8 0 1 1 15 0"/><path d="M12 13l3.5-4"/><circle cx="12" cy="13" r="1.3"/>`},
	}
}

func newWeb(env *app.Env, svc *service) (*web, error) {
	site, err := httpx.New(env, ui.App{
		Title: "Casa", Accent: ui.Accent{Light: "#1f6b5c", Dark: "#7fd1bd"}, Tabs: tabs(0),
		Foot: "Tu casa, cifrada en tu servidor. Precios de la luz: Red Eléctrica (PVPC, sin impuestos).", Web: webFS,
		Flashes: flashes,
		Funcs: template.FuncMap{"fila": func(p *pageData, t taskRow, from string) any { return map[string]any{"P": p, "T": t, "From": from} },
			"minuscula": lowerFirst},
	})
	if err != nil {
		return nil, err
	}
	w := &web{site, svc}
	w.HandleFunc("GET /{$}", w.User(w.luzPage))
	w.HandleFunc("GET /mantenimiento", w.User(w.tasksPage))
	w.HandleFunc("POST /mantenimiento/nueva", w.User(w.taskNewPost))
	w.HandleFunc("POST /mantenimiento/sugerencia", w.User(w.templatePost))
	w.HandleFunc("GET /tarea/{id}", w.User(w.taskPage))
	w.HandleFunc("POST /tarea/{id}", w.User(w.taskPost))
	w.HandleFunc("POST /tarea/{id}/hecho", w.User(w.taskDonePost))
	w.HandleFunc("POST /tarea/{id}/borrar", w.User(w.taskDelete))
	w.HandleFunc("GET /lecturas", w.User(w.readingsPage))
	w.HandleFunc("POST /lecturas/nueva", w.User(w.readingNewPost))
	w.Get("/lectura/{id}", w.readingPage)
	w.Delete("/lectura/{id}", w.readingDelete)
	w.HandleFunc("GET /ajustes", w.User(w.settingsPage))
	w.HandleFunc("POST /ajustes", w.User(w.settingsPost))
	w.HandleFunc("POST /api/avisos", w.User(w.notices))
	w.HandleFunc("POST /interno/hoy", w.internalToday)
	return w, nil
}

// render pinta una página, o la de error si no se puede.
func (w *web) render(rw http.ResponseWriter, r *http.Request, name string, d pageData) {
	if d.Late > 0 {
		d.Tabs = tabs(d.Late)
	}
	if d.Error != nil && d.Field == "" {
		d.Field = fieldOf(d.Error.Error())
	}
	if err := w.Render(rw, r, name, &d); err != nil {
		w.Fail(rw, r, name, err)
	}
}

// errorFields es el campo del que habla cada error, por cómo empieza: el servicio no sabe
// de formularios.
var errorFields = []struct{ start, field string }{
	{"Ponle un nombre", "nombre"}, {"Cada cuánto", "cada"}, {"La periodicidad", "cada"}, {"Elige cada cuánto", "unidad"},
	{"La última vez", "ultima"}, {"La lectura es", "valor"}, {"La fecha", "fecha"}, {"Solo se guardan", "fecha"},
	{"No se puede dar por hecha", "fecha"}, {"El umbral", "barata_hasta"}, {"Elige la unidad", "unidad_gas"},
}

func fieldOf(msg string) string {
	for _, x := range errorFields {
		if strings.HasPrefix(msg, x.start) {
			return x.field
		}
	}
	return ""
}

// lateCount son las tareas atrasadas, para la pestaña. Si no se puede, la página sale igual.
func (w *web) lateCount(r *http.Request, who app.Identity) int {
	n, err := w.svc.store.lateTasks(r.Context(), who.User, w.today())
	if err != nil {
		w.svc.log.Warn("casa: tareas atrasadas", "err", app.Cause(err))
	}
	return n
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// back vuelve a una página de la app (la pasarela pone el prefijo).
func back(rw http.ResponseWriter, r *http.Request, to string) {
	http.Redirect(rw, r, to, http.StatusSeeOther)
}

var flashes = map[string]string{
	"anadida": "Tarea añadida.", "ya-estaba": "Ya la tenías: aquí está.", "guardado": "Guardado.", "borrada": "Borrada.", "lectura-borrada": "Lectura borrada.",
	"hecho": "Hecha. La próxima ya está calculada.", "apuntada": "Lectura apuntada.", "sustituida": "Lectura cambiada.",
}

func lowerFirst(s string) string { return strings.ToLower(s[:1]) + s[1:] }

func idStr(id int64) string { return strconv.FormatInt(id, 10) }

func (w *web) today() time.Time { return fmtes.Day(w.svc.clock()) }

// optDay lee una fecha que puede ir vacía.
func optDay(s string) (time.Time, error) {
	if strings.TrimSpace(s) == "" {
		return time.Time{}, nil
	}
	d, err := fmtes.ParseDay(s)
	if err != nil {
		return d, app.Bad("La fecha va como AAAA-MM-DD.")
	}
	return d, nil
}

func dayValue(d time.Time) string {
	if d.IsZero() {
		return ""
	}
	return fmtes.ISODay(d)
}

// ---- Luz ----

func (w *web) sourceView() sourceView {
	st := w.svc.ree.status()
	now := w.svc.clock()
	v := sourceView{OK: st.Err == "", Pending: st.OK.IsZero() && st.Err == "", Last: fmtes.Ago(st.OK, now), Error: st.Err}
	if st.Err != "" && st.Until.After(now) {
		v.Retry = "se vuelve a intentar en " + strconv.Itoa(int(st.Until.Sub(now).Minutes()+1)) + " min"
	}
	return v
}

// answer contesta a «¿la pongo ya?» con los precios de hoy, y debajo, lo que cuesta. El
// mismo criterio que casaVeredicto en Android.
func answer(l, tomorrow *luzDay, now time.Time) (head, sub string) {
	if !l.HasNow || !l.HasRest3 {
		return "La luz, hoy", ""
	}
	best, lv := l.Rest3, level(l.Now.P, l.CheapMax, l.DearMin)
	sub = "Ahora " + kwh(l.Now.P) + ", " + lv + " · "
	then := "entonces, " + price(best.Avg)
	switch {
	case !best.Start.After(now): // no va a bajar más: es bueno solo si alguna de sus horas es barata
		if l.hasCheap(best) {
			return "Ahora es buen momento", sub + until(best.End)
		}
		if tomorrow != nil && tomorrow.Has3 {
			return "Hoy ya no baja más", sub + "mañana, de " + tomorrow.Block3.label() + ", " + price(tomorrow.Block3.Avg)
		}
		return "Hoy ya no baja más", strings.TrimSuffix(sub, " · ")
	case lv == "barata":
		return "Ahora es buen momento", sub + "de " + best.label() + ", " + price(best.Avg)
	}
	return "Mejor, de " + best.label(), sub + then
}

// until es «hasta las 17 h».
func until(t time.Time) string {
	switch h := hourOf(t); h {
	case 0:
		return "hasta las 24 h"
	case 1:
		return "hasta la 1 h"
	default:
		return "hasta las " + strconv.Itoa(h) + " h"
	}
}

func (l *luzDay) hasCheap(b block) bool {
	for _, h := range l.Hours {
		if !h.T.Before(b.Start) && h.T.Before(b.End) && h.P <= l.CheapMax {
			return true
		}
	}
	return false
}

// luzViewOf es un día para la página: today, si es el de hoy; next, el siguiente, si está.
func luzViewOf(l, next *luzDay, now time.Time) *luzView {
	if l == nil {
		return nil
	}
	v := &luzView{Strip: stripOf(l), Lo: price(l.Lo), Hi: price(l.Hi), Avg: price(l.Avg),
		LoAt: "a las " + hourLabel(l.Cheap[0].T), HiAt: "a las " + hourLabel(l.Dear[0].T)}
	left := l.Hours
	if l.HasNow {
		v.Head, v.Sub = answer(l, next, now)
		left = from(l.Hours, now)
	} else if l.Has3 {
		v.Head, v.Sub = "Mañana, de "+l.Block3.label(), "A "+kwh(l.Block3.Avg)
	}
	if b, ok := bestBlock(left, 2); ok {
		v.Two = "Si te bastan 2 horas: de " + b.label() + ", a " + price(b.Avg) + "."
	}
	for _, h := range l.Hours {
		v.Hours = append(v.Hours, hourRow{Label: spanLabel(h.T, h.T.Add(time.Hour)), Price: price(h.P), Level: level(h.P, l.CheapMax, l.DearMin),
			Now: l.HasNow && h.T.Equal(l.Now.T)})
	}
	return v
}

// luzData es la portada: los precios y lo que ya toca hacer.
func (w *web) luzData(today, tomorrow *luzDay, tasks []task) pageData {
	now := w.svc.clock()
	d := pageData{Tab: "luz", Today: luzViewOf(today, tomorrow, now), Tomorrow: luzViewOf(tomorrow, nil, now), Source: w.sourceView(),
		NoTomorrow: "Los de mañana salen hacia las 20:30."}
	if sinceMidnight(now) >= tomorrowFrom {
		d.NoTomorrow = "Los de mañana aún no han salido."
	}
	for _, t := range tasks {
		row := taskRowOf(t, fmtes.Day(now))
		switch row.State {
		case stLate:
			d.Late++
			d.Tasks = append(d.Tasks, row)
		case stToday:
			d.Tasks = append(d.Tasks, row)
		default:
			if d.Next == nil {
				d.Next = &row
			}
		}
	}
	return d
}

func (w *web) luzPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.svc.askPrices(r.Context())
	today, tomorrow, err := w.svc.luz(r.Context())
	var tasks []task
	if err == nil {
		tasks, err = w.svc.store.tasks(r.Context(), who.User)
	}
	if err != nil {
		w.Fail(rw, r, "luz", err)
		return
	}
	w.render(rw, r, "luz.html", w.luzData(today, tomorrow, tasks))
}

// ---- Mantenimiento ----

var stateNames = map[string]string{stLate: "Atrasada", stToday: "Toca hoy", stSoon: "Pronto", stOK: "Al día"}

func taskRowOf(t task, today time.Time) taskRow {
	st, n := t.state(today)
	row := taskRow{ID: t.ID, Name: t.Name, Every: t.every(), Due: fmtes.ShortDate(t.Due, today), State: st, StateName: stateNames[st], Note: t.Note}
	if !t.Last.IsZero() {
		row.Last = fmtes.ShortDate(t.Last, today)
	}
	switch st {
	case stLate:
		row.When = "Atrasada " + fmtes.Plural(-n, "día", "días")
	case stOK:
		row.When = "Toca " + relDay(t.Due, today)
	default:
		row.When = "Toca " + fmtes.InDays(n)
	}
	return row
}

func unitOptions(sel string) []ui.Option {
	var out []ui.Option
	for _, u := range units {
		out = append(out, ui.Option{Key: u.Key, Label: u.Many, Selected: u.Key == sel})
	}
	return out
}

func (w *web) renderTasks(rw http.ResponseWriter, r *http.Request, who app.Identity, f *taskForm, msg string) {
	list, err := w.svc.store.tasks(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "mantenimiento", err)
		return
	}
	today := w.today()
	if f == nil {
		f = &taskForm{Every: "3", Unit: unitMonths}
	}
	d := pageData{Tab: "mantenimiento", Title: "Mantenimiento", TForm: *f, Units: unitOptions(f.Unit), Error: app.Bad(msg)}
	have := map[string]bool{}
	for _, t := range list {
		row := taskRowOf(t, today)
		d.Tasks = append(d.Tasks, row)
		switch row.State {
		case stLate:
			d.Late++
		case stToday:
			d.Due++
		}
		have[t.Template] = true
	}
	for _, tp := range suggestions {
		if !have[tp.Key] {
			d.Suggest = append(d.Suggest, tp)
		}
	}
	w.render(rw, r, "mantenimiento.html", d)
}

func (w *web) tasksPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.renderTasks(rw, r, who, nil, "")
}

// readTask lee el formulario de una tarea.
func readTask(r *http.Request) (*taskForm, taskInput, error) {
	f := r.PostForm
	tf := &taskForm{Name: f.Get("nombre"), Every: f.Get("cada"), Unit: f.Get("unidad"), Last: f.Get("ultima"), Due: f.Get("proxima"), Note: f.Get("nota")}
	in := taskInput{Name: tf.Name, Unit: tf.Unit, Note: tf.Note}
	n, err := strconv.Atoi(strings.TrimSpace(tf.Every))
	if err != nil {
		return tf, in, app.Bad("Cada cuánto va con un número entero: cada 3 meses.")
	}
	in.Every = n
	if in.Last, err = optDay(tf.Last); err != nil {
		return tf, in, err
	}
	if in.Due, err = optDay(tf.Due); err != nil {
		return tf, in, err
	}
	return tf, in, nil
}

func (w *web) taskNewPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	tf, in, err := readTask(r)
	if err == nil {
		_, err = w.svc.addTask(r.Context(), who.User, in)
	}
	switch {
	case errors.Is(err, errFull):
		w.renderTasks(rw, r, who, tf, "Has llegado al máximo de tareas.")
	case app.IsBad(err):
		w.renderTasks(rw, r, who, tf, err.Error())
	case err != nil:
		w.Fail(rw, r, "nueva tarea", err)
	default:
		back(rw, r, "/mantenimiento?ok=anadida")
	}
}

func (w *web) templatePost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	t, existed, err := w.svc.addTemplate(r.Context(), who.User, r.PostForm.Get("clave"))
	switch {
	case errors.Is(err, errFull):
		w.renderTasks(rw, r, who, nil, "Has llegado al máximo de tareas.")
	case app.IsBad(err):
		http.Error(rw, err.Error(), http.StatusBadRequest)
	case err != nil:
		w.Fail(rw, r, "sugerencia", err)
	case existed:
		back(rw, r, "/tarea/"+idStr(t.ID)+"?ok=ya-estaba")
	default:
		back(rw, r, "/mantenimiento?ok=anadida")
	}
}

func (w *web) renderTask(rw http.ResponseWriter, r *http.Request, who app.Identity, id int64, f *taskForm, msg string) {
	t, err := w.svc.store.task(r.Context(), who.User, id)
	if errors.Is(err, app.ErrNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.Fail(rw, r, "tarea", err)
		return
	}
	today := w.today()
	v := &taskView{taskRow: taskRowOf(t, today), Template: t.Template != ""}
	for _, d := range t.Done {
		v.Done = append(v.Done, longDate(d)+" de "+strconv.Itoa(d.Year()))
	}
	if f == nil {
		f = &taskForm{Name: t.Name, Every: strconv.Itoa(t.Every), Unit: t.Unit, Last: dayValue(t.Last), Due: dayValue(t.Due), Note: t.Note}
	}
	d := pageData{Tab: "mantenimiento", Title: t.Name, Task: v, TForm: *f, Units: unitOptions(f.Unit), Error: app.Bad(msg), Late: w.lateCount(r, who)}
	w.render(rw, r, "tarea.html", d)
}

func (w *web) taskPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	w.renderTask(rw, r, who, id, nil, "")
}

func (w *web) taskPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	tf, in, err := readTask(r)
	if err == nil {
		_, err = w.svc.updateTask(r.Context(), who.User, id, in)
	}
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case app.IsBad(err):
		w.renderTask(rw, r, who, id, tf, err.Error())
	case err != nil:
		w.Fail(rw, r, "guardar tarea", err)
	default:
		back(rw, r, "/tarea/"+idStr(id)+"?ok=guardado")
	}
}

func (w *web) taskDonePost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	day, err := optDay(r.PostForm.Get("fecha"))
	if err == nil {
		_, err = w.svc.markDone(r.Context(), who.User, id, day)
	}
	from := r.PostForm.Get("desde")
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case app.IsBad(err):
		w.renderTask(rw, r, who, id, nil, err.Error())
	case err != nil:
		w.Fail(rw, r, "hecho", err)
	case from == "lista":
		back(rw, r, "/mantenimiento?ok=hecho#tareas")
	case from == "luz":
		back(rw, r, "/?ok=hecho#toca")
	default:
		back(rw, r, "/tarea/"+idStr(id)+"?ok=hecho")
	}
}

func (w *web) taskDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	id, ok := pathID(r)
	if !ok {
		w.NotFound(rw, r)
		return
	}
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	if r.PostForm.Get("confirmar") != "1" {
		if _, err := w.svc.store.task(r.Context(), who.User, id); err != nil {
			w.NotFound(rw, r)
			return
		}
		back(rw, r, "/tarea/"+idStr(id)+"?borrar=1#borrar")
		return
	}
	err := w.svc.deleteTask(r.Context(), who.User, id)
	switch {
	case errors.Is(err, app.ErrNotFound):
		w.NotFound(rw, r)
	case err != nil:
		w.Fail(rw, r, "borrar tarea", err)
	default:
		back(rw, r, "/mantenimiento?ok=borrada")
	}
}

// ---- Lecturas ----

// value escribe una lectura o un consumo con los decimales justos.
func value(v float64) string { return fmtes.Trim(v, 3) }

// rate es una media, que no necesita los tres decimales del contador.
func rate(v float64) string {
	switch {
	case v >= 100:
		return fmtes.Num(v, 0)
	case v >= 1:
		return fmtes.Trim(v, 1)
	}
	return fmtes.Trim(v, 3)
}

func meterSummaryOf(m meterView, today time.Time) *meterSummary {
	s := &meterSummary{Key: m.Meter, Label: meterLabel(m.Meter), Unit: m.Unit}
	if r, ok := m.last(); ok {
		s.HasLast, s.Last, s.LastDay = true, value(r.Value)+" "+m.Unit, relDay(r.Day, today)
	}
	if p, ok := m.lastPeriod(); ok {
		s.HasUse, s.LastUse, s.LastPerDay = true, rate(p.Used)+" "+m.Unit, rate(p.PerDay)+" "+m.Unit
		s.LastSpan = fmtes.Plural(p.Days, "día", "días") + ", del " + fmtes.ShortDate(p.From, today) + " al " + fmtes.ShortDate(p.To, today)
	}
	if m.AvgDays > 0 {
		s.HasAvg, s.AvgDay, s.AvgDays, s.YearUsed = true, rate(m.AvgDay)+" "+m.Unit, fmtes.Plural(m.AvgDays, "día", "días"), rate(m.YearUsed)+" "+m.Unit
	}
	s.Chart = usageChart(m, today)
	// Las lecturas, de la más nueva a la más antigua, con lo gastado desde
	// la anterior.
	byTo := map[time.Time]usage{}
	for _, p := range m.Periods {
		byTo[p.To] = p
	}
	for i := len(m.Readings) - 1; i >= 0; i-- {
		r := m.Readings[i]
		row := readingRow{ID: r.ID, Day: fmtes.ShortDate(r.Day, today), Value: value(r.Value), Note: r.Note, First: i == 0}
		if p, ok := byTo[r.Day]; ok && i > 0 {
			row.setUse(p)
		}
		if len(s.Rows) == 40 {
			s.More = i + 1
			break
		}
		s.Rows = append(s.Rows, row)
	}
	return s
}

func (w *web) renderReadings(rw http.ResponseWriter, r *http.Request, who app.Identity, meter string, f *readingForm, ask *doubt, bad error) {
	views, _, err := w.svc.meterViews(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "lecturas", err)
		return
	}
	if !validMeter(meter) {
		meter = meterPower
	}
	today := w.today()
	if f == nil {
		f = &readingForm{Meter: meter, Day: fmtes.ISODay(today)}
	}
	f.Other = f.Day != fmtes.ISODay(today)
	d := pageData{Tab: "lecturas", Title: "Lecturas", RForm: *f, Error: bad, Late: w.lateCount(r, who)}
	for _, m := range meters {
		d.MeterTabs = append(d.MeterTabs, meterTab{Key: m.Key, Label: m.Label, On: m.Key == meter})
	}
	for _, v := range views {
		if v.Meter == meter {
			d.Meter = meterSummaryOf(v, today)
			if ask != nil {
				d.Doubt = doubtViewOf(ask, v.Unit, today)
			}
		}
	}
	w.render(rw, r, "lecturas.html", d)
}

func (w *web) readingsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.renderReadings(rw, r, who, r.URL.Query().Get("c"), nil, nil, nil)
}

// doubtViewOf cuenta la duda con los dos números delante.
func doubtViewOf(d *doubt, unit string, today time.Time) *doubtView {
	now := value(d.New.Value)
	v := &doubtView{Key: d.key(), Yes: "Apuntar " + now + " de todos modos"}
	var odd string
	switch {
	case d.Prev != nil:
		odd = "Es menos que la anterior: " + value(d.Prev.Value) + " " + unit + " " + relDay(d.Prev.Day, today) + "."
	case d.Next != nil:
		odd = "Es más que la siguiente: " + value(d.Next.Value) + " " + unit + " " + relDay(d.Next.Day, today) + "."
	}
	if d.Same == nil {
		v.Title, v.Text = odd, "Si has cambiado de contador, apúntala. Si no, corrígela."
		return v
	}
	was := value(d.Same.Value)
	v.Title, v.Text, v.Yes = "Ya hay una lectura "+dayOfReading(d.Same.Day, today)+": "+was+" "+unit+".", "Si la cambias, los "+was+" de ahora se pierden.", "Sustituir "+was+" por "+now
	if was == now {
		v.Title, v.Yes = "La lectura "+dayOfReading(d.Same.Day, today)+" ya tiene una nota: «"+d.Same.Note+"».", "Cambiar la nota"
	}
	if odd != "" {
		v.Text = odd + " " + v.Text
	}
	return v
}

// dayOfReading es «de hoy», «de ayer» o «del 3 nov».
func dayOfReading(d, today time.Time) string {
	if s := relDay(d, today); !strings.HasPrefix(s, "el ") {
		return "de " + s
	}
	return "del " + fmtes.ShortDate(d, today)
}

func (w *web) readingNewPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	f := r.PostForm
	rf := &readingForm{Meter: f.Get("contador"), Day: f.Get("fecha"), Value: f.Get("valor"), Note: f.Get("nota"), NoteSeen: f.Get("nota-vista") == "1"}
	in := readingInput{Meter: rf.Meter, Note: rf.Note, KeepNote: !rf.NoteSeen}
	var err error
	in.Day, err = optDay(rf.Day)
	if err == nil {
		if in.Value, err = fmtes.ParseMoney(rf.Value); err != nil {
			err = app.Bad("La lectura es un número: lo que marca el contador.")
		}
	}
	var ask *doubt
	var replaced bool
	if err == nil {
		ask, replaced, err = w.svc.askReading(r.Context(), who.User, in, f.Get("conforme"))
	}
	switch {
	case errors.Is(err, errFull):
		w.renderReadings(rw, r, who, rf.Meter, rf, nil, app.Bad("Has llegado al máximo de lecturas."))
	case app.IsBad(err), ask != nil:
		w.renderReadings(rw, r, who, rf.Meter, rf, ask, err)
	case err != nil:
		w.Fail(rw, r, "nueva lectura", err)
	case replaced:
		back(rw, r, "/lecturas?c="+rf.Meter+"&ok=sustituida")
	default:
		back(rw, r, "/lecturas?c="+rf.Meter+"&ok=apuntada")
	}
}

// oneReading es una lectura y el resumen de su contador, donde está con lo gastado.
func (w *web) oneReading(r *http.Request, who app.Identity) (x reading, m meterView, err error) {
	if x, err = w.svc.store.reading(r.Context(), who.User, httpx.ID(r)); err != nil {
		return x, m, err
	}
	views, _, err := w.svc.meterViews(r.Context(), who.User)
	for _, v := range views {
		if v.Meter == x.Meter {
			m = v
		}
	}
	return x, m, err
}

// readingPageOf es la ficha de una lectura. Se corrige con el mismo formulario que se apunta,
// que ya va conforme con cambiar la que se está viendo.
func readingPageOf(x reading, m meterView, today time.Time) pageData {
	d := pageData{Tab: "lecturas", Title: "Lectura " + dayOfReading(x.Day, today), Meter: meterSummaryOf(m, today),
		RForm: readingForm{Meter: x.Meter, Day: fmtes.ISODay(x.Day), Value: value(x.Value), Note: x.Note}, Doubt: &doubtView{Key: (&doubt{Same: &x}).key()}}
	row := readingRow{ID: x.ID, Day: fmtes.LongDate(x.Day, today), Value: value(x.Value), Note: x.Note}
	for _, p := range m.Periods {
		if p.To.Equal(x.Day) {
			row.setUse(p)
		}
	}
	d.Reading = &row
	return d
}

func (w *web) readingPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	x, m, err := w.oneReading(r, who)
	if err != nil {
		return err
	}
	d := readingPageOf(x, m, w.today())
	d.Late = w.lateCount(r, who)
	w.render(rw, r, "lectura.html", d)
	return nil
}

func (w *web) readingDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	x, err := w.svc.store.reading(r.Context(), who.User, httpx.ID(r))
	if err == nil {
		err = w.svc.store.deleteReading(r.Context(), who.User, x.ID)
	}
	if err != nil {
		return err
	}
	return httpx.Back(rw, r, "/lecturas?c="+x.Meter, "lectura-borrada")
}

// ---- Ajustes ----

func settingsFormOf(st settingsData) settingsForm {
	return settingsForm{Maint: !st.MaintOff, Low: st.PriceLow, High: st.PriceHigh,
		LowBelow: fmtes.Num(st.low(), 3), HighAbove: fmtes.Num(st.high(), 3), GasUnit: st.gasUnit()}
}

func (w *web) settingsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	st, err := w.svc.store.settings(r.Context(), who.User)
	if err != nil {
		w.Fail(rw, r, "ajustes", err)
		return
	}
	w.render(rw, r, "ajustes.html", pageData{Tab: "mantenimiento", Title: "Avisos", Late: w.lateCount(r, who), Settings: settingsFormOf(st)})
}

// gasUnits son las unidades del contador de gas que se pueden elegir.
var gasUnits = []string{"m³", "kWh"}

func (w *web) settingsPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, maxForm) {
		return
	}
	f := r.PostForm
	sf := settingsForm{Maint: f.Get("mantenimiento") == "1", Low: f.Get("barata") == "1", High: f.Get("cara") == "1",
		LowBelow: f.Get("barata_hasta"), HighAbove: f.Get("cara_desde"), GasUnit: f.Get("unidad_gas")}
	again := func(field, msg string) {
		d := pageData{Tab: "mantenimiento", Title: "Avisos", Late: w.lateCount(r, who), Settings: sf, Error: app.Bad(msg)}
		d.Field = field
		w.render(rw, r, "ajustes.html", d)
	}
	st := settingsData{MaintOff: !sf.Maint, PriceLow: sf.Low, PriceHigh: sf.High}
	lo, err1 := fmtes.ParseMoney(sf.LowBelow)
	hi, err2 := fmtes.ParseMoney(sf.HighAbove)
	const limits = "Los umbrales van en €/kWh, entre 0 y 2: por ejemplo 0,10."
	switch {
	case err1 != nil || lo <= 0 || lo > 2:
		again("barata_hasta", limits)
		return
	case err2 != nil || hi <= 0 || hi > 2:
		again("cara_desde", limits)
		return
	case lo >= hi:
		again("", "El umbral de «muy barata» tiene que ser menor que el de «muy cara».")
		return
	}
	st.LowBelow, st.HighAbove = lo, hi
	for _, u := range gasUnits {
		if u == sf.GasUnit {
			st.GasUnit = u
		}
	}
	if st.GasUnit == "" {
		again("", "Elige la unidad del gas.")
		return
	}
	if err := w.svc.store.saveSettings(r.Context(), who.User, st); err != nil {
		w.Fail(rw, r, "ajustes", err)
		return
	}
	w.svc.kick() // por si ya están los precios de mañana
	back(rw, r, "/ajustes?ok=guardado")
}

// ---- Para la pasarela y la Agenda ----

// notices es POST /api/avisos: entrega a la pasarela los avisos pendientes y
// los da por entregados. No es un GET porque pedirlo los gasta: un enlace o
// una imagen de otra página no deben poder hacerlo.
func (w *web) notices(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	list, err := w.svc.store.takeNotices(r.Context(), who.User, w.svc.clock())
	if err != nil {
		w.svc.log.Warn("avisos", "err", err)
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
	w.svc.askPrices(r.Context())
	lines, err := w.svc.todayLines(r.Context(), in.User)
	if err != nil {
		w.svc.log.Warn("resumen de hoy", "err", err)
		http.Error(rw, "error", http.StatusInternalServerError)
		return
	}
	if lines == nil {
		lines = []string{}
	}
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(map[string]any{"lineas": lines})
}
