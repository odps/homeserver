package agenda

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"homeserver/platform/fmtes"
	"homeserver/platform/ui"
)

// Cómo se reparte la portada: lo siguiente, lo que se ha pasado, el carril de horas de hoy con
// la raya de «ahora», y los demás días. Las mismas cuentas que en la app del móvil.

// rowView es una fila del carril o de una lista de tareas.
type rowView struct {
	entry
	Hour   string // «08:15», o en palabras si no la tiene: «Todo el día», «ayer»
	Words  bool
	Until  string
	Color  string // el de su calendario
	Past   bool
	Now    string // delante va la raya de «ahora», con esta hora
	Detail string // «Día 1 de 3»
	Go     bool   // hoy y mañana, con «Cómo llegar»
	Back   string // adónde se vuelve al marcarla: el ancla de lo que tiene encima
}

// nextView es la frase que manda: qué pasa ahora o qué es lo siguiente.
type nextView struct {
	ID                 int64 // 0: no hay nada que abrir
	Title, When, After string
	Place, Route       string
}

type taskGroup struct {
	ID, Name string
	Late     bool
	Rows     []rowView
}

var reColor = lazyRe(`^#[0-9a-fA-F]{6}`)

// arrange prepara la portada a la hora now.
func (d *pageData) arrange(now time.Time) {
	now = now.In(madrid)
	live := d.From == d.Today
	for _, t := range d.Tasks {
		r := rowView{entry: t, Back: "pendiente", Color: d.color(t)}
		if t.Overdue {
			r.Hour, r.Until = lateText(t, now)
			r.Words = true
		}
		if t.Overdue && live {
			r.Back = "hoy"
			d.Late = append(d.Late, r)
		} else {
			d.Loose = append(d.Loose, r)
		}
	}
	if live {
		d.Up = nextUp(d.Days, now)
	}
	tomorrow := dayStart(now).AddDate(0, 0, 1).Format(time.DateOnly)
	days, free := []dayView{}, []dayView{}
	flush := func() {
		if len(free) > 0 {
			f := free[0]
			f.Free = freeText(free)
			for _, day := range free {
				f.Dates = append(f.Dates, day.Date)
			}
			days, free = append(days, f), nil
		}
	}
	for _, day := range d.Days {
		if day.Date == tomorrow {
			day.Soon = "mañana"
		}
		day.Rows = d.rows(day, now, live)
		switch {
		case day.Today && live:
			for i, r := range day.Rows { // dónde es lo siguiente ya lo dice el titular
				if d.Up != nil && r.ID != 0 && r.ID == d.Up.ID {
					day.Rows[i].Location, day.Rows[i].Go = "", false
				}
			}
			d.Hoy = &day
		case len(day.Rows) == 0:
			free = append(free, day)
		default:
			flush()
			days = append(days, day)
		}
	}
	flush()
	d.Days = days
}

func (d *pageData) rows(day dayView, now time.Time, live bool) []rowView {
	start, err := time.ParseInLocation(time.DateOnly, day.Date, madrid)
	if err != nil {
		return nil
	}
	end := start.AddDate(0, 0, 1)
	var out []rowView
	line, timed := -1, false
	for _, e := range day.Items {
		if live && day.Today && e.Overdue {
			continue // ya está arriba
		}
		r := rowView{entry: e, Color: d.color(e), Back: "d" + day.Date, Go: e.Route != "" && !e.Routine && (day.Today || day.Soon != "")}
		if day.Today && live {
			r.Back = "hoy"
		}
		switch {
		case e.AllDay || e.Start == nil:
			r.Hour, r.Words = "Todo el día", true
			if e.Kind == "tarea" {
				r.Hour = "Tarea"
			}
			if e.Start != nil && e.End != nil {
				if n := daysBetween(*e.Start, *e.End); n > 1 {
					r.Detail = fmt.Sprintf("Día %d de %d", daysBetween(*e.Start, start)+1, n)
				}
			}
		default:
			if timed = true; e.Start.Before(start) {
				r.Hour, r.Words = "Sigue", true
			} else if r.Hour = clockText(*e.Start); day.Today && line < 0 && e.Start.After(now) {
				line = len(out)
			}
			if e.End != nil && e.End.After(*e.Start) && (!r.Words || !e.End.After(end)) {
				r.Until = clockText(*e.End)
			}
			r.Past = day.Today && e.End != nil && !e.End.After(now)
		}
		out = append(out, r)
	}
	if day.Today && timed {
		if line < 0 {
			out = append(out, rowView{Now: clockText(now)})
		} else {
			out[line].Now = clockText(now)
		}
	}
	return out
}

// color es el del calendario de e, si es un color: lo puede poner el móvil por CalDAV.
func (d *pageData) color(e entry) string { return reColor().FindString(d.Colors[e.Calendar]) }

func clockText(t time.Time) string { return t.In(madrid).Format("15:04") }

// daysBetween cuenta días de calendario: uno con cambio de hora no dura 24 h.
func daysBetween(a, b time.Time) int {
	return int((dayStart(b).Sub(dayStart(a)) + 12*time.Hour) / (24 * time.Hour))
}

// lateText dice cuándo era una tarea vencida: «ayer» y, si la tenía, la hora.
func lateText(e entry, now time.Time) (day, hour string) {
	if e.Start == nil {
		return "", ""
	}
	if !e.AllDay {
		hour = clockText(*e.Start)
	}
	switch n := daysBetween(*e.Start, now); {
	case n == 0:
		return "hoy", hour
	case n == 1:
		return "ayer", hour
	case n < 7:
		return shortDay(*e.Start), hour
	}
	t := e.Start.In(madrid)
	return fmt.Sprintf("%d %s", t.Day(), fmtes.MonthShort(t)), hour
}

// longDay es una fecha guardada en palabras: «martes, 13 de enero».
func longDay(date string) string {
	t, err := time.ParseInLocation(time.DateOnly, date, madrid)
	if err != nil {
		return date
	}
	return longDate(t)
}

// birthdayText es un cumpleaños de los contactos, que puede no llevar año.
func birthdayText(v string) string {
	if t, err := time.Parse(time.DateOnly, v); err == nil {
		return fmt.Sprintf("%d de %s de %d", t.Day(), fmtes.Month(t), t.Year())
	}
	if t, err := time.Parse("--01-02", v); err == nil {
		return fmt.Sprintf("%d de %s", t.Day(), fmtes.Month(t))
	}
	return v
}

func shortDay(t time.Time) string {
	t = t.In(madrid)
	return fmt.Sprintf("%s %d", fmtes.WeekdayShort(t), t.Day())
}

// freeText junta los días seguidos sin nada: «Sáb 20 y dom 21: nada».
func freeText(days []dayView) string {
	name := func(d dayView) string {
		t, _ := time.ParseInLocation(time.DateOnly, d.Date, madrid)
		return shortDay(t)
	}
	first, last := name(days[0]), name(days[len(days)-1])
	switch len(days) {
	case 1:
		return first + ": nada"
	case 2:
		return first + " y " + last + ": nada"
	}
	return "del " + first + " al " + last + ": nada"
}

// atText es «a las 8:15», o «a la 1:15».
func atText(t time.Time) string {
	h := strings.TrimPrefix(clockText(t), "0")
	if strings.HasPrefix(h, "1:") {
		return "a la " + h
	}
	return "a las " + h
}

// leftText es lo que falta, por arriba: a las 9:59 y pico falta un minuto, no cero.
func leftText(now, at time.Time) string {
	m := int((at.Sub(now) + time.Minute - 1) / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("en %d min", m)
	case m%60 == 0:
		return fmt.Sprintf("en %d h", m/60)
	}
	return fmt.Sprintf("en %d h %d min", m/60, m%60)
}

// onDay es el día en palabras, visto desde now: «mañana», «el viernes 1 de enero».
func onDay(t, now time.Time) string {
	switch daysBetween(now, t) {
	case 0:
		return "hoy"
	case 1:
		return "mañana"
	}
	t = t.In(madrid)
	return fmt.Sprintf("el %s %d de %s", fmtes.Weekday(t), t.Day(), fmtes.Month(t))
}

// nextUp busca lo que pasa ahora y lo siguiente con hora. Las rutinas no cuentan: el trabajo
// de cada día no es noticia.
func nextUp(days []dayView, now time.Time) *nextView {
	var on, next *entry
	hours, routine := false, false
	for _, day := range days {
		for i, e := range day.Items {
			if e.Start == nil || e.AllDay || e.Done {
				continue
			}
			hours = hours || day.Today && !e.Routine
			routine = routine || day.Today && e.Routine
			switch {
			case e.Routine:
			case e.Start.After(now):
				if next == nil {
					next = &day.Items[i]
				}
			case e.Kind == "evento" && e.End != nil && e.End.After(now):
				on = &day.Items[i]
			}
		}
	}
	when := func(e *entry) string {
		if daysBetween(now, *e.Start) == 0 {
			return atText(*e.Start) + ", " + leftText(now, *e.Start)
		}
		return onDay(*e.Start, now) + " " + atText(*e.Start)
	}
	switch {
	case on != nil:
		v := &nextView{ID: on.ID, Title: on.Title, Place: on.Location, Route: on.Route}
		v.When = "Ahora, hasta "
		if daysBetween(now, *on.End) > 0 {
			v.When += onDay(*on.End, now) + " " + atText(*on.End)
		} else {
			v.When += strings.TrimPrefix(atText(*on.End), "a ")
		}
		if next != nil {
			v.After = "Después: " + next.Title + ", " + when(next)
		}
		return v
	case next != nil && daysBetween(now, *next.Start) == 0:
		return &nextView{ID: next.ID, Title: next.Title, When: when(next), Place: next.Location, Route: next.Route}
	}
	v := &nextView{Title: "Hoy, sin horarios"}
	switch {
	case hours:
		v.Title = "Hoy no queda nada con hora"
	case routine:
		v.Title = "Hoy, solo la rutina"
	}
	if v.When = "Y nada con hora en los próximos días."; next != nil {
		v.When = "Lo próximo: " + next.Title + ", " + when(next)
	}
	return v
}

// TodayLabel es hoy, para la cabecera.
func (d *pageData) TodayLabel() string { return longDay(d.Today) }

// Span son las dos semanas que se ven: «del 13 al 26 de enero».
func (d *pageData) Span() string {
	from, err := time.ParseInLocation(time.DateOnly, d.From, madrid)
	if err != nil {
		return d.From
	}
	to := from.AddDate(0, 0, 13)
	first := fmt.Sprint(from.Day())
	if from.Month() != to.Month() {
		first += " de " + fmtes.Month(from)
	}
	if from.Year() != to.Year() {
		first += " de " + fmt.Sprint(from.Year())
	}
	return fmt.Sprintf("del %s al %d de %s", first, to.Day(), fmtes.Month(to))
}

// Typed es lo que se había escrito en un campo de un formulario que vuelve con un error.
func (d *pageData) Typed(name string) string { return d.Sent.Get(name) }

// Picked dice si estaba marcada una casilla.
func (d *pageData) Picked(name, value string) bool { return slices.Contains(d.Sent[name], value) }

// group reparte las tareas de su página.
func (d *pageData) group(now time.Time) {
	groups := []taskGroup{{ID: "vencidas", Name: "Vencidas", Late: true}, {ID: "con-fecha", Name: "Con fecha"}, {ID: "sin-fecha", Name: "Sin fecha"}}
	for _, t := range d.Tasks {
		r, g := rowView{entry: t, Color: d.color(t)}, &groups[2]
		switch {
		case t.Overdue:
			g = &groups[0]
			r.Hour, r.Until = lateText(t, now)
		case t.Start != nil:
			g = &groups[1]
			if r.Hour = shortDay(*t.Start); daysBetween(now, *t.Start) == 0 {
				r.Hour = "hoy"
			} else if daysBetween(now, *t.Start) > 6 {
				r.Hour = fmt.Sprintf("%d %s", t.Start.Day(), fmtes.MonthShort(*t.Start))
			}
			if !t.AllDay {
				r.Until = clockText(*t.Start)
			}
		}
		r.Words, r.Back = true, g.ID
		if n := len(g.Rows); n > 0 {
			r.Back = fmt.Sprintf("t%d", g.Rows[n-1].ID)
		}
		g.Rows = append(g.Rows, r)
	}
	d.Groups = slices.DeleteFunc(groups, func(g taskGroup) bool { return len(g.Rows) == 0 })
}

// filaView es una fila lista para su plantilla. Volver es la página y el sitio en que está:
// marcar una tarea no manda arriba del todo.
type filaView struct {
	rowView
	Base, Volver string
	Full         bool // en su página: con las notas y cada cuánto se repite
}

func fila(d ui.Data, r rowView) filaView {
	p := d.(*pageData)
	v := filaView{rowView: r, Base: p.Base, Volver: "/tareas#" + r.Back, Full: p.Tab == "tareas"}
	if !v.Full {
		if v.Volver = "/"; p.From != p.Today {
			v.Volver += "?desde=" + p.From
		}
		v.Volver += "#" + r.Back
	}
	return v
}

var reAnchor = lazyRe(`^[a-z][a-z0-9-]{0,30}$`)

// backTo es la página de la que salió una tarea marcada, en su mismo sitio. Solo las de aquí.
func backTo(r *http.Request) string {
	u, err := url.Parse(r.FormValue("volver"))
	if err != nil || u.Path != "/" {
		u = &url.URL{Path: "/tareas", Fragment: strings.TrimPrefix(r.FormValue("volver"), "/tareas#")}
	}
	to := u.Path
	if day, err := time.Parse(time.DateOnly, u.Query().Get("desde")); err == nil && to == "/" {
		to += "?desde=" + day.Format(time.DateOnly)
	}
	if reAnchor().MatchString(u.Fragment) {
		to += "#" + u.Fragment
	}
	return to
}
