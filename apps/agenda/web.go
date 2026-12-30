package agenda

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// Páginas servidas desde el servidor, sin JavaScript: la agenda, las
// tareas, los contactos, el correo y los ajustes. El uso principal es con el
// asistente; esto es para ver y retocar.

//go:embed web
var webFS embed.FS

// pageData es lo que reciben las plantillas. Cada página usa su parte.
type pageData struct {
	ui.Page        // Tab: agenda, tareas, contactos, correo, ajustes
	User    string // usuario (para la conexión del móvil)

	// Agenda
	Days       []dayView
	From       string // AAAA-MM-DD del primer día mostrado
	Prev, Next string // AAAA-MM-DD para ir 14 días atrás o adelante
	Today      string
	Colors     map[string]string // el de cada calendario, por su slug
	// Lo que saca de ahí arrange (web_dia.go)
	Up          *nextView
	Hoy         *dayView
	Late, Loose []rowView // tareas: las vencidas, y las demás que no están en ningún día

	// Tareas (también en la agenda: las vencidas y las que no tienen fecha)
	Tasks  []entry
	Groups []taskGroup

	// Formulario de evento o tarea
	Form      formView
	Sent      url.Values // lo mandado en un formulario que vuelve con un error
	Calendars []collection

	// Contactos
	Query    string
	Contacts []contact
	Contact  contact

	// Correo
	Mails      []message
	Mail       message
	Category   string         // filtro de categoría ("" todas)
	Counts     map[string]int // por categoría, con los filtros de la página
	UnreadOnly bool
	Unread     int // sin leer en la última semana (agenda)

	// Envíos (sacados del correo)
	Shipments []shipmentView
	Delivered bool // también los entregados

	// Ajustes
	Prefs    prefs
	Extras   []extraView // secciones de otras apps en el resumen
	Accounts []accountView
	Flow     *deviceFlow
	DAVURL   string
}

type dayView struct {
	Date  string // AAAA-MM-DD
	Label string // «jueves, 5 de noviembre»
	Today bool
	Items []entry
	Rows  []rowView
	Soon  string   // «mañana»
	Free  string   // «Sáb 20 y dom 21: nada», si no hay nada en este día y los que siguen
	Dates []string // esos días: sus anclas siguen valiendo al marcar lo único que había en uno
}

// formView es el formulario de un evento o una tarea.
type formView struct {
	ID         int64
	Kind       string // evento o tarea
	Title      string
	Date       string // AAAA-MM-DD (en tareas, el vencimiento; puede ir vacío)
	Start      string // HH:MM
	EndDate    string // AAAA-MM-DD
	End        string // HH:MM
	AllDay     bool
	Location   string
	Notes      string
	Repeat     string   // "", DAILY, WEEKLY, MONTHLY, YEARLY o "keep" (una regla a medida que se conserva)
	RepeatText string   // la regla actual en palabras
	Alarm      string   // minutos de antelación, "" sin aviso o alarmNone
	Others     []string // los demás avisos, en palabras: se conservan
	Calendar   string   // slug
	Proposed   string   // en uno nuevo, el comienzo y el fin que propone el formulario
	Done       bool
	Maps       string
	Route      string
	Source     string // papeles: solo se enseña, y se cambia en SourceAt
	SourceAt   string
}

// alarmNone es la opción «Quitar todos los avisos»: también los que el
// formulario no puede cambiar.
const alarmNone = "ninguno"

type accountView struct {
	ID      int64
	Kind    string // gmail, outlook, imap
	Address string
	Synced  string // «hace 3 min» o ""
	Error   string
	Drafts  string
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "ahora"
	case d < time.Hour:
		return fmt.Sprintf("hace %d min", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("hace %d h", int(d.Hours()))
	case d < 6*24*time.Hour:
		return fmtes.WeekdayShort(t.In(madrid)) + " " + t.In(madrid).Format("15:04")
	}
	return t.In(madrid).Format("02/01/06")
}

type web struct {
	*httpx.Site
	svc *service
	dav *davServer
}

// Las pestañas, con el interior de su icono, y el título de sus páginas.
var tabs = []ui.Tab{
	{Key: "agenda", Label: "Agenda", Path: "/", Icon: `<rect x="3.5" y="5" width="17" height="15" rx="2.5"/><path d="M3.5 10h17M8 3v4M16 3v4"/>`},
	{Key: "tareas", Label: "Tareas", Path: "/tareas", Icon: `<circle cx="12" cy="12" r="8.5"/><path d="m8.2 12.3 2.6 2.6 5-5.4"/>`},
	{Key: "contactos", Label: "Contactos", Path: "/contactos", Icon: `<circle cx="12" cy="8.5" r="3.8"/><path d="M4.5 20c.8-4 3.8-6 7.5-6s6.7 2 7.5 6"/>`},
	{Key: "correo", Label: "Correo", Path: "/correo", Icon: `<rect x="3" y="5.5" width="18" height="13" rx="2.5"/><path d="m3.8 7 8.2 6 8.2-6"/>`},
	{Key: "ajustes", Label: "Ajustes", Path: "/ajustes", Icon: `<path d="M4 7h10M18 7h2M4 17h2M10 17h10"/><circle cx="16" cy="7" r="2.2"/><circle cx="8" cy="17" r="2.2"/>`},
}

func newWeb(env *app.Env, svc *service, dav *davServer) (*web, error) {
	site, err := httpx.New(env, ui.App{
		Title: "Agenda", Accent: ui.Accent{Light: "#ad411d", Dark: "#fb7a3c"}, Tabs: tabs,
		Foot: "Tu agenda, tus contactos y tu correo, en tu servidor. Talia solo deja borradores: nunca envía nada.",
		Web:  webFS, Flashes: flashes,
		Funcs: template.FuncMap{
			"ago":      ago,
			"catName":  categoryName,
			"cats":     func() []string { return allCategories },
			"hm":       func(t *time.Time) string { return t.In(madrid).Format("15:04") },
			"clock":    func(t time.Time) string { return t.In(madrid).Format("15:04") },
			"day":      func(t time.Time) string { return dayLabel(t) },
			"longDate": longDate,
			"longDay":  longDay,
			"birthday": birthdayText,
			"fila":     fila,
		},
	})
	if err != nil {
		return nil, err
	}
	w := &web{site, svc, dav}
	env.Mux.Handle("/dav/", dav) // fuera de Site: sus errores son del protocolo, no páginas
	w.HandleFunc("POST /interno/entreno/rutinas", w.gymSyncPost)
	w.HandleFunc("POST /interno/papeles/vencimientos", w.deadlinesPost)
	w.HandleFunc("GET /{$}", w.user(w.home))
	w.HandleFunc("GET /evento/nuevo", w.user(w.newEntry))
	w.HandleFunc("POST /evento", w.user(w.createEntry))
	w.HandleFunc("GET /evento/{id}", w.user(w.editEntry))
	w.HandleFunc("POST /evento/{id}", w.user(w.saveEntry))
	w.HandleFunc("POST /evento/{id}/borrar", w.user(w.deleteEntry))
	w.HandleFunc("GET /tareas", w.user(w.tasksPage))
	w.HandleFunc("GET /rutinas", w.user(w.routinesPage))
	w.HandleFunc("POST /rutinas", w.user(w.createRoutine))
	w.HandleFunc("POST /tareas/{id}/hecha", w.user(w.toggleTask))
	w.HandleFunc("GET /contactos", w.user(w.contactsPage))
	w.HandleFunc("GET /contactos/nuevo", w.user(w.newContact))
	w.HandleFunc("POST /contactos", w.user(w.saveContact))
	w.HandleFunc("GET /contactos/{id}", w.user(w.contactPage))
	w.HandleFunc("POST /contactos/{id}", w.user(w.saveContact))
	w.HandleFunc("POST /contactos/{id}/borrar", w.user(w.deleteContact))
	w.HandleFunc("GET /correo", w.user(w.mailPage))
	w.HandleFunc("GET /correo/{id}", w.user(w.mailMessage))
	w.HandleFunc("POST /correo/{id}/borrador", w.user(w.mailDraft))
	w.HandleFunc("POST /correo/{id}/remitente", w.user(w.mailSender))
	w.HandleFunc("POST /ajustes/correo", w.user(w.saveMailRules))
	w.HandleFunc("POST /correo/sincronizar", w.user(w.mailSync))
	w.HandleFunc("GET /envios", w.user(w.shipmentsPage))
	w.HandleFunc("POST /envios/{id}/quitar", w.user(w.hideShipment))
	w.HandleFunc("GET /ajustes", w.user(w.settings))
	w.HandleFunc("POST /ajustes", w.user(w.savePrefs))
	w.HandleFunc("POST /cuentas", w.user(w.addAccount))
	w.HandleFunc("POST /cuentas/outlook", w.user(w.startOutlook))
	w.HandleFunc("POST /cuentas/{id}/borrar", w.user(w.deleteAccount))
	w.HandleFunc("POST /api/avisos", w.user(w.notices)) // los da por entregados: con GET, 405
	w.HandleFunc("POST /api/avisos/hecho", w.user(w.noticeDone))
	w.HandleFunc("GET /api/resumen/texto", w.user(w.summaryText))
	return w, nil
}

// user exige la identidad que pone la pasarela y da de alta la cuenta la primera vez.
func (w *web) user(h func(http.ResponseWriter, *http.Request, app.Identity)) http.HandlerFunc {
	return w.User(func(rw http.ResponseWriter, r *http.Request, who app.Identity) {
		if err := w.svc.store.ensureUser(r.Context(), who.User); err != nil {
			w.fail(rw, "dar de alta la cuenta", err)
			return
		}
		h(rw, r, who)
	})
}

func (w *web) render(rw http.ResponseWriter, r *http.Request, name string, d pageData) {
	now := w.svc.now()
	d.Today = now.In(madrid).Format("2006-01-02")
	switch name {
	case "agenda.html":
		d.arrange(now)
	case "tareas.html":
		d.group(now)
	}
	for _, t := range tabs[1:] { // en la primera, el título es el de la app
		if t.Key == d.Tab {
			d.Title = t.Label
		}
	}
	if err := w.Render(rw, r, name, &d); err != nil {
		w.fail(rw, "pintar la página", err)
	}
}

var flashes = map[string]string{
	"evento": "Evento guardado.", "tarea": "Tarea guardada.", "borrado": "Borrado.", "contacto": "Contacto guardado.",
	"ajustes": "Ajustes guardados.", "cuenta": "Cuenta conectada: el correo llegará en unos minutos.",
	"borrador": "Borrador guardado en tu correo. No se ha enviado.", "sincronizado": "Correo al día.",
	"hecha": "Tarea marcada.", "rutina": "Rutina creada.", "clasificacion": "Clasificación guardada: el correo ya se ha reordenado.",
	"envio": "Envío quitado de la lista.",
}

// explain es lo que se le dice a la persona de un error; lo interno queda en el log,
// sin sus datos.
func (w *web) explain(what string, err error) error { return app.Bad(explain(w.svc.log, what, err)) }

// fail responde a un error interno. No es el Fail de Site, que apunta el texto del
// error: aquí puede llevar una dirección o un asunto (errores.go).
func (w *web) fail(rw http.ResponseWriter, what string, err error) {
	http.Error(rw, w.explain(what, err).Error(), http.StatusInternalServerError)
}

func notFound(err error) bool { return errors.Is(err, errNotFound) }

// ---- Agenda ----

func (w *web) home(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx := r.Context()
	from := dayStart(w.svc.now())
	if t, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("desde"), madrid); err == nil && inYears(t) {
		from = t
	}
	to := from.AddDate(0, 0, 14)
	data := pageData{Page: ui.Page{Tab: "agenda", Class: "portada"}, From: from.Format("2006-01-02"),
		Prev: from.AddDate(0, 0, -14).Format("2006-01-02"), Next: to.Format("2006-01-02")}
	items, err := w.svc.agenda(ctx, who.User, from, to)
	if err != nil {
		data.Error = w.explain("leer la agenda", err)
	}
	data.Days = byDay(items, from, to, w.svc.now())
	data.Colors = w.colors(ctx, who.User)
	if tasks, err := w.svc.tasks(ctx, who.User); err == nil {
		for _, t := range tasks {
			if t.Overdue || t.Start == nil {
				data.Tasks = append(data.Tasks, t)
			}
		}
	}
	w.svc.mailOpened()
	// Cuántos hay lo cuenta la base; se descifran solo los que se enseñan.
	unread := mailQuery{UnreadOnly: true, Since: time.Now().AddDate(0, 0, -7), Limit: 5}
	if counts, err := w.svc.store.countMessages(ctx, who.User, unread); err == nil {
		for _, n := range counts {
			data.Unread += n
		}
	}
	if data.Unread > 0 {
		if data.Mails, err = w.svc.store.searchMessages(ctx, who.User, unread); err != nil {
			data.Unread = 0
		}
	}
	w.render(rw, r, "agenda.html", data)
}

// byDay reparte items en los días de from a to (sin incluirlo). Un evento de varios días sale
// en todos; una tarea, solo en el suyo.
func byDay(items []entry, from, to, now time.Time) []dayView {
	var out []dayView
	today := now.In(madrid).Format("2006-01-02")
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		day := dayView{Date: d.Format("2006-01-02"), Label: longDate(d)}
		day.Today = day.Date == today
		next := d.AddDate(0, 0, 1)
		for _, e := range items {
			if e.Start != nil && e.Start.Before(next) && (e.End != nil && e.End.After(d) || !e.Start.Before(d)) {
				if e.Kind == "tarea" && e.Start.Before(d) {
					continue
				}
				day.Items = append(day.Items, e)
			}
		}
		out = append(out, day)
	}
	return out
}

// formPage enseña el formulario; con err, lo que hay que corregir y en qué campo.
func (w *web) formPage(rw http.ResponseWriter, r *http.Request, who app.Identity, f formView, what string, err error) {
	cals, _ := w.svc.store.collections(r.Context(), who.User, "cal")
	tab := "agenda"
	if f.Kind == "tarea" {
		tab = "tareas"
	}
	p := ui.Page{Tab: tab}
	if err != nil {
		p.Error, p.Field = w.explain(what, err), fieldOf(err)
	}
	w.render(rw, r, "evento.html", pageData{Page: p, Form: f, Calendars: cals})
}

func (w *web) newEntry(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	q := r.URL.Query()
	f := formView{Kind: "evento", Date: q.Get("fecha"), Start: "10:00", End: "11:00"}
	if q.Get("tipo") == "tarea" {
		f = formView{Kind: "tarea", Date: q.Get("fecha"), Alarm: "0"} // avisa al vencer, si tiene hora
	}
	if f.Kind == "evento" {
		if f.Date == "" {
			f.Date = w.svc.now().In(madrid).Format("2006-01-02")
		}
		f.EndDate = f.Date
		if p, err := w.svc.store.prefs(r.Context(), who.User); err == nil && p.DefaultMin > 0 {
			f.Alarm = strconv.Itoa(p.DefaultMin)
		}
		f.Proposed = f.Date + " " + f.Start + "/" + f.EndDate + " " + f.End
	}
	w.formPage(rw, r, who, f, "", nil)
}

func formOf(e entry) formView {
	f := formView{ID: e.ID, Kind: e.Kind, Title: e.Title, Location: e.Location, Notes: e.Notes, AllDay: e.AllDay,
		Calendar: e.Calendar, Done: e.Done, Maps: e.Maps, Route: e.Route, RepeatText: e.Repeat, Source: e.Source, SourceAt: e.SourceAt}
	if e.Start != nil {
		f.Date = e.Start.Format("2006-01-02")
		if !e.AllDay {
			f.Start = e.Start.Format("15:04")
		}
	}
	if e.End != nil {
		end := *e.End
		if e.AllDay {
			end = end.AddDate(0, 0, -1)
		}
		f.EndDate, f.End = end.Format("2006-01-02"), end.Format("15:04")
	}
	if e.RRule != "" {
		f.Repeat = "keep"
		for _, fr := range []string{"DAILY", "WEEKLY", "MONTHLY", "YEARLY"} {
			if strings.EqualFold(e.RRule, "FREQ="+fr) {
				f.Repeat = fr
			}
		}
	}
	if len(e.Alarms) > 0 {
		rest := e.Alarms
		if f.Source == "" { // solo se enseña: todos en palabras
			f.Alarm, rest = strconv.Itoa(rest[0]), rest[1:]
		}
		for _, n := range rest {
			if n == 0 {
				f.Others = append(f.Others, "a la hora")
			} else {
				f.Others = append(f.Others, spanText(time.Duration(n)*time.Minute)+" antes")
			}
		}
	}
	f.Others = append(f.Others, e.Others...)
	return f
}

func (w *web) editEntry(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	e, err := w.svc.entry(r.Context(), who.User, httpx.ID(r))
	if notFound(err) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.fail(rw, "leer un evento", err)
		return
	}
	w.formPage(rw, r, who, formOf(e), "", nil)
}

// notHere enseña la ficha de lo que solo se cambia en otra app, y lo dice.
func (w *web) notHere(rw http.ResponseWriter, r *http.Request, who app.Identity, e entry) {
	w.formPage(rw, r, who, formOf(e), "cambiar un vencimiento", errPapeles)
}

// readForm convierte el formulario en los datos de un evento o tarea nuevos.
// Al guardar uno que ya existe, onlyChanges deja solo lo que se ha tocado.
func readForm(r *http.Request) (formView, eventInput, error) {
	f := formView{Kind: r.FormValue("tipo"), Title: r.FormValue("titulo"), Date: r.FormValue("fecha"), Start: r.FormValue("hora"),
		EndDate: r.FormValue("fecha_fin"), End: r.FormValue("hora_fin"), AllDay: r.FormValue("todo_el_dia") != "",
		Location: r.FormValue("lugar"), Notes: r.FormValue("notas"), Repeat: r.FormValue("repetir"), Alarm: r.FormValue("aviso"),
		Calendar: r.FormValue("calendario")}
	if f.Kind != "tarea" {
		f.Kind = "evento"
	}
	f.Notes = cleanText(f.Notes) // el navegador manda \r\n
	in := eventInput{Title: &f.Title, Location: &f.Location, Notes: &f.Notes}
	alarms := []int{}
	if n, err := strconv.Atoi(f.Alarm); err == nil && n >= 0 && f.Alarm != "" {
		alarms = []int{n}
	}
	in.Alarms = &alarms
	switch f.Repeat {
	case "keep":
	case "DAILY", "WEEKLY", "MONTHLY", "YEARLY":
		rule := "FREQ=" + f.Repeat
		in.Repeat = &rule
	default:
		empty := ""
		in.Repeat = &empty
	}
	at := func(date, hm string) (time.Time, error) {
		if f.AllDay || hm == "" {
			return time.ParseInLocation("2006-01-02", date, madrid)
		}
		return time.ParseInLocation("2006-01-02 15:04", date+" "+hm, madrid)
	}
	if f.Kind == "tarea" {
		if f.Date == "" {
			in.NoDue = true
			return f, in, nil
		}
		due, err := at(f.Date, f.Start)
		if err != nil {
			return f, in, inField("fecha", userErr("fecha no válida"))
		}
		allDay := f.AllDay || f.Start == ""
		in.Due, in.AllDay = &due, &allDay
		return f, in, nil
	}
	start, err := at(f.Date, f.Start)
	if err != nil {
		return f, in, inField("fecha", userErr("fecha u hora de comienzo no válida"))
	}
	if f.EndDate == "" {
		f.EndDate = f.Date
	}
	end, err := at(f.EndDate, f.End)
	if err != nil || (!f.AllDay && f.End == "") {
		end = start.Add(time.Hour)
	}
	if f.AllDay {
		end = end.AddDate(0, 0, 1)
	}
	in.Start, in.End, in.AllDay = &start, &end, &f.AllDay
	return f, in, nil
}

var oneLine = strings.NewReplacer("\r", "", "\n", "")

// onlyChanges quita del cambio lo que el formulario trae igual que estaba. Lo
// que no se ha tocado no se escribe: el formulario enseña una versión reducida
// (un solo aviso, horas de Madrid sin segundos, el texto en una línea) y al
// reescribirla se perdería el resto.
func onlyChanges(cur entry, f formView, in eventInput) eventInput {
	old := formOf(cur)
	if strings.TrimSpace(f.Title) == strings.TrimSpace(oneLine.Replace(old.Title)) {
		in.Title = nil
	}
	if strings.TrimSpace(f.Location) == strings.TrimSpace(oneLine.Replace(old.Location)) {
		in.Location = nil
	}
	if f.Notes == cleanText(old.Notes) {
		in.Notes = nil
	}
	if f.Repeat == old.Repeat {
		in.Repeat = nil
	}
	same := f.Date == old.Date
	switch {
	case cur.Kind == "tarea":
		same = same && f.Start == old.Start
	case f.AllDay && old.AllDay:
		same = same && f.EndDate == old.EndDate
	default:
		same = same && f.AllDay == old.AllDay && f.Start == old.Start && f.EndDate == old.EndDate && f.End == old.End
	}
	if same {
		in.Start, in.End, in.AllDay, in.Due, in.NoDue = nil, nil, nil, nil, false
	}
	// El desplegable enseña el primer aviso: se cambia ese y los demás siguen.
	switch chosen := in.Alarms; {
	case f.Alarm == alarmNone:
		in.Alarms, in.NoAlarms = nil, true
	case f.Alarm == old.Alarm:
		in.Alarms = nil
	default:
		var rest []int
		if len(cur.Alarms) > 0 {
			rest = cur.Alarms[1:]
		}
		list := slices.Clone(rest)
		if len(*chosen) > 0 && !slices.Contains(rest, (*chosen)[0]) {
			list = append(slices.Clone(*chosen), rest...)
		}
		in.Alarms = &list
	}
	return in
}

// endFollowsStart mueve el fin con el comienzo si solo se ha tocado el
// comienzo: quien pone las 18:00 y deja el fin propuesto (las 11:00) quiere una
// hora, no un evento que acaba antes de empezar.
func endFollowsStart(r *http.Request) {
	const layout = "2006-01-02 15:04"
	from, to, _ := strings.Cut(r.FormValue("propuesto"), "/")
	was, err1 := time.ParseInLocation(layout, from, madrid)
	wasEnd, err2 := time.ParseInLocation(layout, to, madrid)
	hour := r.FormValue("hora")
	if hour == "" { // sin hora de comienzo, solo acompaña el día
		hour = was.Format("15:04")
	}
	start, err3 := time.ParseInLocation(layout, r.FormValue("fecha")+" "+hour, madrid)
	if err1 != nil || err2 != nil || err3 != nil || r.FormValue("fecha_fin")+" "+r.FormValue("hora_fin") != to {
		return
	}
	end := start.Add(wasEnd.Sub(was))
	if r.FormValue("todo_el_dia") != "" {
		end = start
	}
	r.Form.Set("fecha_fin", end.Format("2006-01-02"))
	r.Form.Set("hora_fin", end.Format("15:04"))
}

func (w *web) createEntry(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	endFollowsStart(r)
	f, in, err := readForm(r)
	if err != nil {
		w.formPage(rw, r, who, f, "crear un evento", err)
		return
	}
	comp := ical.CompEvent
	if f.Kind == "tarea" {
		comp = ical.CompToDo
	}
	e, err := w.svc.create(r.Context(), who.User, f.Calendar, comp, in)
	if err != nil {
		w.formPage(rw, r, who, f, "crear un evento", err)
		return
	}
	if e.Kind == "tarea" {
		httpx.Back(rw, r, "/tareas", "tarea")
		return
	}
	httpx.Back(rw, r, "/?desde="+dayStart(*e.Start).Format("2006-01-02"), "evento")
}

func (w *web) saveEntry(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	cur, err := w.svc.entry(r.Context(), who.User, httpx.ID(r))
	if notFound(err) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.fail(rw, "guardar un evento", err)
		return
	}
	if cur.Source != "" {
		w.notHere(rw, r, who, cur)
		return
	}
	r.ParseForm()
	r.Form.Set("tipo", cur.Kind)
	f, in, err := readForm(r)
	f.ID, f.RepeatText, f.Others = cur.ID, cur.Repeat, formOf(cur).Others
	if err == nil {
		if in = onlyChanges(cur, f, in); in != (eventInput{}) {
			_, err = w.svc.update(r.Context(), who.User, cur.ID, in)
		}
	}
	if err != nil {
		w.formPage(rw, r, who, f, "guardar un evento", err)
		return
	}
	if cur.Kind == "tarea" {
		httpx.Back(rw, r, "/tareas", "tarea")
		return
	}
	httpx.Back(rw, r, fmt.Sprintf("/evento/%d", cur.ID), "evento")
}

// mustAsk manda preguntar antes de borrar, si aún no se ha confirmado (la pieza «confirm»). Quien
// llama ya ha comprobado que eso existe y es suyo.
func mustAsk(rw http.ResponseWriter, r *http.Request) bool {
	if r.FormValue("confirmar") == "1" {
		return false
	}
	http.Redirect(rw, r, strings.TrimSuffix(r.URL.Path, "/borrar")+"?borrar=1#borrar", http.StatusSeeOther)
	return true
}

func (w *web) deleteEntry(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if e, err := w.svc.entry(r.Context(), who.User, httpx.ID(r)); err == nil && e.Source != "" {
		w.notHere(rw, r, who, e)
		return
	} else if err == nil && mustAsk(rw, r) {
		return
	}
	e, err := w.svc.remove(r.Context(), who.User, httpx.ID(r))
	if notFound(err) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.fail(rw, "borrar un evento", err)
		return
	}
	if e.Kind == "tarea" {
		httpx.Back(rw, r, "/tareas", "borrado")
		return
	}
	httpx.Back(rw, r, "/", "borrado")
}

// colors es el color de cada calendario; sin ellos la página sale igual, con las rayas grises.
func (w *web) colors(ctx context.Context, owner string) map[string]string {
	out := map[string]string{}
	cals, _ := w.svc.store.collections(ctx, owner, "cal")
	for _, c := range cals {
		out[c.Slug] = c.Color
	}
	return out
}

func (w *web) tasksPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	tasks, err := w.svc.tasks(r.Context(), who.User)
	data := pageData{Page: ui.Page{Tab: "tareas"}, Tasks: tasks, Colors: w.colors(r.Context(), who.User)}
	if err != nil {
		data.Error = w.explain("leer las tareas", err)
	}
	w.render(rw, r, "tareas.html", data)
}

func (w *web) routinesPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.routinesWith(rw, r, who, nil, "")
}

func (w *web) routinesWith(rw http.ResponseWriter, r *http.Request, who app.Identity, errMsg error, field string) {
	list, err := w.svc.routines(r.Context(), who.User)
	data := pageData{Page: ui.Page{Tab: "agenda", Error: errMsg, Field: field}, Tasks: list, Sent: r.PostForm,
		From: w.svc.now().In(madrid).Format("2006-01-02")}
	if err != nil && errMsg == nil {
		data.Error = w.explain("leer las rutinas", err)
	}
	w.render(rw, r, "rutinas.html", data)
}

func (w *web) createRoutine(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	r.ParseForm()
	in := routineInput{Title: strings.TrimSpace(r.FormValue("titulo")), Days: r.Form["dias"], Start: r.FormValue("inicio"),
		End: r.FormValue("fin"), Location: strings.TrimSpace(r.FormValue("lugar"))}
	if t, err := time.ParseInLocation("2006-01-02", r.FormValue("desde"), madrid); err == nil {
		in.From = t
	}
	if t, err := time.ParseInLocation("2006-01-02", r.FormValue("hasta"), madrid); err == nil {
		in.Until = &t
	}
	if in.Title == "" {
		w.routinesWith(rw, r, who, app.Bad("Falta qué es."), "titulo")
		return
	}
	if _, err := w.svc.createRoutine(r.Context(), who.User, in); err != nil {
		w.routinesWith(rw, r, who, w.explain("crear una rutina", err), "")
		return
	}
	httpx.Back(rw, r, "/rutinas", "rutina")
}

func (w *web) toggleTask(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	done := r.FormValue("hecha") != "0"
	if _, err := w.svc.update(r.Context(), who.User, httpx.ID(r), eventInput{Done: &done}); err != nil && !notFound(err) {
		w.fail(rw, "marcar una tarea", err)
		return
	}
	httpx.Back(rw, r, backTo(r), "hecha")
}

// ---- Contactos ----

func (w *web) contactsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	list, err := w.svc.contacts(r.Context(), who.User, q, 500)
	data := pageData{Page: ui.Page{Tab: "contactos"}, Query: q, Contacts: list}
	if err != nil {
		data.Error = w.explain("leer los contactos", err)
	}
	w.render(rw, r, "contactos.html", data)
}

func (w *web) newContact(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.render(rw, r, "contacto.html", pageData{Page: ui.Page{Tab: "contactos"}})
}

func (w *web) contactPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	c, err := w.svc.contact(r.Context(), who.User, httpx.ID(r))
	if notFound(err) {
		w.NotFound(rw, r)
		return
	}
	data := pageData{Page: ui.Page{Tab: "contactos"}, Contact: c}
	if err != nil {
		data.Error = w.explain("leer un contacto", err)
	}
	if mails, err := w.svc.store.searchMessages(r.Context(), who.User, mailQuery{From: firstOr(c.Emails), Limit: 5}); err == nil && len(c.Emails) > 0 {
		data.Mails = mails
	}
	w.render(rw, r, "contacto.html", data)
}

func firstOr(l []labeled) string {
	if len(l) == 0 {
		return ""
	}
	return l[0].Value
}

// lines separa un campo de varias líneas (correos, teléfonos, direcciones).
func lines(s string) []string {
	out := []string{}
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func (w *web) saveContact(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	in := contactInput{Emails: lines(r.FormValue("correos")), Phones: lines(r.FormValue("telefonos")), Addresses: lines(r.FormValue("direcciones"))}
	for field, dst := range map[string]**string{"nombre": &in.Name, "empresa": &in.Org, "cargo": &in.Role, "cumpleanos": &in.Birthday, "notas": &in.Notes} {
		v := r.FormValue(field)
		*dst = &v
	}
	id := httpx.ID(r)
	c, err := w.svc.saveContact(r.Context(), who.User, id, in)
	if err != nil {
		cur := contact{ID: id, Name: *in.Name, Org: *in.Org, Role: *in.Role, Birthday: *in.Birthday, Notes: *in.Notes}
		for _, v := range in.Emails {
			cur.Emails = append(cur.Emails, labeled{Value: v})
		}
		for _, v := range in.Phones {
			cur.Phones = append(cur.Phones, labeled{Value: v})
		}
		for _, v := range in.Addresses {
			cur.Addresses = append(cur.Addresses, labeled{Value: v})
		}
		p := ui.Page{Tab: "contactos", Error: w.explain("guardar un contacto", err)}
		if strings.TrimSpace(*in.Name) == "" {
			p.Field = "nombre"
		} else if *in.Birthday != "" && normalBirthday(*in.Birthday) == "" {
			p.Field = "cumpleanos"
		}
		w.render(rw, r, "contacto.html", pageData{Page: p, Contact: cur})
		return
	}
	httpx.Back(rw, r, fmt.Sprintf("/contactos/%d", c.ID), "contacto")
}

func (w *web) deleteContact(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if _, err := w.svc.contact(r.Context(), who.User, httpx.ID(r)); err == nil && mustAsk(rw, r) {
		return
	}
	if _, err := w.svc.removeContact(r.Context(), who.User, httpx.ID(r)); err != nil && !notFound(err) {
		w.fail(rw, "borrar un contacto", err)
		return
	}
	httpx.Back(rw, r, "/contactos", "borrado")
}

// ---- Correo ----

func (w *web) mailPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.svc.mailOpened()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	unread := r.URL.Query().Get("no_leidos") != ""
	cat := r.URL.Query().Get("cat")
	if !slices.Contains(allCategories, cat) {
		cat = ""
	}
	mq := mailQuery{Text: q, UnreadOnly: unread, Limit: 100}
	counts, _ := w.svc.store.countMessages(r.Context(), who.User, mq)
	if cat != "" {
		mq.Categories = []string{cat}
	}
	list, err := w.svc.store.searchMessages(r.Context(), who.User, mq)
	accts, _ := w.accounts(r.Context(), who.User)
	data := pageData{Page: ui.Page{Tab: "correo"}, Query: q, UnreadOnly: unread, Category: cat, Counts: counts,
		Mails: list, Accounts: accts}
	if err != nil {
		data.Error = w.explain("leer el correo", err)
	}
	data.Shipments, _ = w.svc.shipments(r.Context(), who.User, false)
	w.render(rw, r, "correo.html", data)
}

// ---- Envíos ----

func (w *web) shipmentsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	all := r.URL.Query().Get("entregados") != ""
	list, err := w.svc.shipments(r.Context(), who.User, all)
	data := pageData{Page: ui.Page{Tab: "correo"}, Shipments: list, Delivered: all}
	if err != nil {
		data.Error = w.explain("leer los envíos", err)
	}
	w.render(rw, r, "envios.html", data)
}

func (w *web) hideShipment(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if _, err := w.svc.hideShipment(r.Context(), who.User, httpx.ID(r)); err != nil && !notFound(err) {
		w.fail(rw, "quitar un envío", err)
		return
	}
	httpx.Back(rw, r, "/envios", "envio")
}

func (w *web) mailMessage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	m, err := w.svc.store.messageByID(r.Context(), who.User, httpx.ID(r))
	if notFound(err) {
		w.NotFound(rw, r)
		return
	}
	data := pageData{Page: ui.Page{Tab: "correo"}, Mail: m}
	if err != nil {
		data.Error = w.explain("leer un correo", err)
	}
	w.render(rw, r, "mensaje.html", data)
}

// mailSender fija el remitente de un correo como importante o a ignorar (o lo
// quita de ambas listas).
func (w *web) mailSender(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	m, err := w.svc.store.messageByID(r.Context(), who.User, httpx.ID(r))
	if notFound(err) {
		w.NotFound(rw, r)
		return
	}
	if err == nil {
		err = w.svc.markSender(r.Context(), who.User, m.FromAddr, r.FormValue("como"))
	}
	if err != nil {
		w.fail(rw, "clasificar un remitente", err)
		return
	}
	httpx.Back(rw, r, fmt.Sprintf("/correo/%d", m.ID), "clasificacion")
}

func (w *web) saveMailRules(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if err := w.svc.setMailRules(r.Context(), who.User, senderList(r.FormValue("importantes")), senderList(r.FormValue("ignorar"))); err != nil {
		w.settingsPage(rw, r, who, w.explain("guardar la clasificación", err))
		return
	}
	httpx.Back(rw, r, "/ajustes#clasificacion", "clasificacion")
}

func senderList(s string) []string {
	var out []string
	for _, l := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == ',' || r == ';' }) {
		if l = strings.ToLower(strings.TrimSpace(l)); l != "" && !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

func (w *web) mailDraft(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	m, err := w.svc.store.messageByID(ctx, who.User, httpx.ID(r))
	if notFound(err) {
		w.NotFound(rw, r)
		return
	}
	if err == nil {
		var a mailAccount
		a, err = w.svc.pickAccount(ctx, who.User, m.Account)
		if err == nil {
			to := m.FromAddr
			if m.FromName != "" {
				to = fmt.Sprintf("%q <%s>", m.FromName, m.FromAddr)
			}
			if strings.TrimSpace(r.FormValue("texto")) == "" {
				err = userErr("escribe el texto de la respuesta")
			} else {
				_, err = w.svc.mail.saveDraft(ctx, a, draftInput{FromName: who.Name, To: to, Body: r.FormValue("texto"), ReplyTo: &m})
			}
		}
	}
	if err != nil {
		w.render(rw, r, "mensaje.html", pageData{Page: ui.Page{Tab: "correo", Error: w.explain("guardar un borrador", err)}, Mail: m, Query: r.FormValue("texto")})
		return
	}
	httpx.Back(rw, r, fmt.Sprintf("/correo/%d", m.ID), "borrador")
}

func (w *web) mailSync(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
	defer cancel()
	list, err := w.svc.store.accounts(ctx, who.User)
	var errs []string
	if err != nil {
		errs = append(errs, w.explain("leer las cuentas de correo", err).Error())
	}
	for _, a := range list {
		if _, err := w.svc.mail.syncAccount(ctx, a); err != nil {
			errs = append(errs, a.Address+": "+w.explain("sincronizar el correo", err).Error())
		}
	}
	if len(errs) > 0 {
		accts, _ := w.accounts(ctx, who.User)
		w.render(rw, r, "correo.html", pageData{Page: ui.Page{Tab: "correo", Error: app.Bad(strings.Join(errs, " · "))}, Accounts: accts})
		return
	}
	httpx.Back(rw, r, "/correo", "sincronizado")
}

// ---- Ajustes ----

func (w *web) accounts(ctx context.Context, owner string) ([]accountView, error) {
	list, err := w.svc.store.accounts(ctx, owner)
	out := []accountView{}
	for _, a := range list {
		v := accountView{ID: a.ID, Kind: a.Kind, Address: a.Address, Error: a.Error, Drafts: a.Drafts}
		if a.Port != imapPort {
			v.Error = portMessage
		}
		if t := w.svc.mail.lastSync(a); t != nil {
			v.Synced = ago(*t)
		}
		out = append(out, v)
	}
	return out, err
}

func davURL(r *http.Request) string {
	proto := r.Header.Get("X-Forwarded-Proto")
	if proto == "" {
		proto = "http"
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	return proto + "://" + host + httpx.Base(r) + "/dav/"
}

func (w *web) settingsPage(rw http.ResponseWriter, r *http.Request, who app.Identity, errMsg error) {
	p, err := w.svc.store.prefs(r.Context(), who.User)
	accts, err2 := w.accounts(r.Context(), who.User)
	data := pageData{Page: ui.Page{Tab: "ajustes", Error: errMsg}, User: who.User, Prefs: p, Extras: w.svc.extraViews(p), Accounts: accts, DAVURL: davURL(r)}
	if err := errors.Join(err, err2); err != nil && errMsg == nil {
		data.Error = w.explain("leer los ajustes", err)
	}
	if f, ok := w.svc.mail.flow(who.User); ok && time.Now().Before(f.Expires.Add(10*time.Minute)) {
		data.Flow = &f
		if !f.Done && f.Err == "" {
			data.Refresh = 5
		}
	}
	w.render(rw, r, "ajustes.html", data)
}

func (w *web) settings(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.settingsPage(rw, r, who, nil)
}

func (w *web) savePrefs(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	p, err := w.svc.store.prefs(r.Context(), who.User)
	if err != nil {
		w.settingsPage(rw, r, who, w.explain("guardar los ajustes", err))
		return
	}
	p.SummaryOn = r.FormValue("resumen") != ""
	p.SummaryAI = r.FormValue("resumen_ia") != ""
	p.RemindersOn = r.FormValue("avisos") != ""
	p.NoWallet = r.FormValue("resumen_cartera") == ""
	for _, e := range w.svc.extras {
		p.setExtra(e.Name, r.FormValue("resumen_app_"+e.Name) != "")
	}
	if at := r.FormValue("resumen_hora"); at != "" {
		if _, err := time.Parse("15:04", at); err != nil {
			w.settingsPage(rw, r, who, app.Bad("Hora del resumen no válida."))
			return
		}
		p.SummaryAt = at
	}
	if n, err := strconv.Atoi(r.FormValue("aviso_min")); err == nil && n >= 0 && n <= 7*24*60 {
		p.DefaultMin = n
	}
	p.Home = strings.TrimSpace(r.FormValue("casa"))
	p.WeatherCity = strings.TrimSpace(r.FormValue("ciudad_tiempo"))
	if err := w.svc.store.savePrefs(r.Context(), who.User, p); err != nil {
		w.settingsPage(rw, r, who, w.explain("guardar los ajustes", err))
		return
	}
	httpx.Back(rw, r, "/ajustes", "ajustes")
}

func (w *web) addAccount(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	kind := r.FormValue("tipo")
	address := strings.ToLower(strings.TrimSpace(r.FormValue("direccion")))
	password := strings.ReplaceAll(r.FormValue("clave"), " ", "") // Google la muestra en grupos de 4
	a := mailAccount{Owner: who.User, Kind: kind, Address: address, Username: address}
	if p, ok := imapPresets[kind]; ok {
		a.Host, a.Port = p.Host, p.Port
	} else {
		a.Kind = "imap"
		a.Host = strings.TrimSpace(r.FormValue("servidor"))
		a.Port = imapPort
		if u := strings.TrimSpace(r.FormValue("usuario")); u != "" {
			a.Username = u
		}
	}
	if !strings.Contains(address, "@") || password == "" || a.Host == "" {
		w.settingsPage(rw, r, who, app.Bad("Faltan la dirección, la contraseña de aplicación o el servidor."))
		return
	}
	a.Secret = w.svc.mail.seal.seal(password)
	if err := w.svc.mail.testLogin(r.Context(), a); err != nil {
		w.settingsPage(rw, r, who, w.explain("añadir una cuenta de correo", err))
		return
	}
	id, err := w.svc.store.addAccount(r.Context(), a)
	if err != nil {
		w.settingsPage(rw, r, who, w.explain("añadir una cuenta de correo", err))
		return
	}
	a.ID = id
	w.svc.once("primera lectura del correo", func(ctx context.Context) { w.svc.mail.syncAccount(ctx, a) })
	httpx.Back(rw, r, "/ajustes", "cuenta")
}

func (w *web) startOutlook(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	p, err := w.svc.store.prefs(r.Context(), who.User)
	if err != nil {
		w.settingsPage(rw, r, who, w.explain("conectar Outlook", err))
		return
	}
	if c := strings.TrimSpace(r.FormValue("app_id")); c != "" {
		p.OutlookApp = c
		w.svc.store.savePrefs(r.Context(), who.User, p)
	}
	if err := w.svc.mail.startOutlook(r.Context(), who.User, p.OutlookApp); err != nil {
		w.settingsPage(rw, r, who, w.explain("conectar Outlook", err))
		return
	}
	http.Redirect(rw, r, "/ajustes#correo", http.StatusSeeOther)
}

func (w *web) deleteAccount(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if err := w.svc.store.deleteAccount(r.Context(), who.User, httpx.ID(r)); err != nil {
		w.settingsPage(rw, r, who, w.explain("quitar una cuenta de correo", err))
		return
	}
	w.svc.mail.forget(httpx.ID(r))
	httpx.Back(rw, r, "/ajustes", "borrado")
}

// ---- Para la pasarela ----

// notices entrega a la pasarela los avisos pendientes (y prepara el resumen
// de la mañana cuando toca: llegará en la siguiente pasada).
func (w *web) notices(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.svc.dueSummary(r.Context(), who.User)
	list, err := w.svc.store.takeNotices(r.Context(), who.User, time.Now())
	if err != nil {
		w.fail(rw, "entregar los avisos", err)
		return
	}
	rw.Header().Set("Content-Type", "application/json")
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
	case notFound(err):
		http.Error(rw, "ya no existe", http.StatusNotFound)
	case err != nil:
		w.fail(rw, "dar por hecho un aviso", err)
	default:
		rw.Header().Set("Content-Type", "application/json")
		rw.Write([]byte("{}"))
	}
}

func (w *web) summaryText(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	text, err := w.svc.summary(ctx, who.User, time.Now(), r.URL.Query().Get("ia") != "")
	if err != nil {
		w.fail(rw, "hacer el resumen", err)
		return
	}
	rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(rw, text)
}
