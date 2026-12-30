package agenda

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // las zonas de los eventos del móvil, aunque el sistema no las tenga

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"

	"homeserver/platform/hora"
)

// Eventos y tareas en iCalendar: lo que se guarda es el texto completo (así
// el móvil recupera exactamente lo que mandó); de él se sacan los campos para
// buscar, listar, repetir y avisar.

var madrid = hora.Madrid

const badRule = "la repetición no es válida: usa una regla como FREQ=WEEKLY;BYDAY=MO"

const prodID = "-//homeserver//agenda//ES"

// derived son las columnas que se calculan del iCalendar al guardarlo.
type derived struct {
	UID, Comp                      string
	Summary, Location, Description string
	Start, End                     *time.Time // End nil: se repite sin fin
	AllDay, Recurring, Done        bool
}

func encodeCal(cal *ical.Calendar) (string, error) {
	var buf bytes.Buffer
	if err := ical.NewEncoder(&buf).Encode(cal); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func decodeCal(data string) (*ical.Calendar, error) {
	return ical.NewDecoder(strings.NewReader(data)).Decode()
}

// master es el componente principal (el que no es una excepción de una serie).
func master(cal *ical.Calendar) (*ical.Component, error) {
	var first *ical.Component
	for _, c := range cal.Children {
		if c.Name != ical.CompEvent && c.Name != ical.CompToDo {
			continue
		}
		if first == nil {
			first = c
		}
		if c.Props.Get(ical.PropRecurrenceID) == nil {
			return c, nil
		}
	}
	if first == nil {
		return nil, userErr("el calendario no tiene ningún evento ni tarea")
	}
	return first, nil
}

// text es el texto de una propiedad. Hay calendarios que no escapan las comas
// ni las barras: se enseña entero lo que mandaron, porque lo que se viera a
// medias en el formulario se perdería al retocarlo.
func text(c *ical.Component, name string) string {
	p := c.Props.Get(name)
	if p == nil {
		return ""
	}
	l, err := p.TextList()
	if err != nil {
		return strings.TrimSpace(p.Value)
	}
	return strings.TrimSpace(strings.Join(l, ","))
}

// propTimes lee una fecha (o varias, separadas por comas, como en EXDATE).
// Las horas sin zona o con una zona desconocida se toman de Madrid.
func propTimes(p *ical.Prop) ([]time.Time, bool, error) {
	loc := madrid
	if tz := p.Params.Get(ical.PropTimezoneID); tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}
	var out []time.Time
	allDay := false
	for _, v := range strings.Split(p.Value, ",") {
		v = strings.TrimSpace(v)
		var t time.Time
		var err error
		switch {
		case len(v) == 8:
			t, err = time.ParseInLocation("20060102", v, madrid)
			allDay = true
		case strings.HasSuffix(v, "Z"):
			t, err = time.ParseInLocation("20060102T150405Z", v, time.UTC)
		default:
			t, err = time.ParseInLocation("20060102T150405", v, loc)
		}
		if err != nil {
			return nil, false, userErr("fecha %q no válida", v)
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, false, userErr("fecha vacía")
	}
	return out, allDay, nil
}

func propTime(c *ical.Component, name string) (time.Time, bool, bool) {
	p := c.Props.Get(name)
	if p == nil {
		return time.Time{}, false, false
	}
	ts, allDay, err := propTimes(p)
	if err != nil {
		return time.Time{}, false, false
	}
	return ts[0], allDay, true
}

// span devuelve el comienzo, la duración y si es de día completo. En las
// tareas, el «comienzo» es el vencimiento (o DTSTART si no vence).
func span(c *ical.Component) (time.Time, time.Duration, bool, bool) {
	if c.Name == ical.CompToDo {
		if due, allDay, ok := propTime(c, ical.PropDue); ok {
			return due, 0, allDay, true
		}
	}
	start, allDay, ok := propTime(c, ical.PropDateTimeStart)
	if !ok {
		return time.Time{}, 0, false, false
	}
	var dur time.Duration
	if end, _, ok := propTime(c, ical.PropDateTimeEnd); ok && c.Name == ical.CompEvent {
		dur = end.Sub(start)
	} else if p := c.Props.Get(ical.PropDuration); p != nil {
		dur, _ = p.Duration()
	} else if allDay && c.Name == ical.CompEvent {
		dur = 24 * time.Hour
	}
	if dur < 0 {
		dur = 0
	}
	return start, dur, allDay, true
}

func derive(cal *ical.Calendar) (derived, error) {
	m, err := master(cal)
	if err != nil {
		return derived{}, err
	}
	d := derived{
		UID: text(m, ical.PropUID), Comp: m.Name,
		Summary: text(m, ical.PropSummary), Location: text(m, ical.PropLocation), Description: text(m, ical.PropDescription),
	}
	if d.UID == "" {
		return d, userErr("falta el UID")
	}
	if m.Name == ical.CompToDo {
		st := strings.ToUpper(text(m, ical.PropStatus))
		d.Done = st == "COMPLETED" || m.Props.Get(ical.PropCompleted) != nil
	}
	start, dur, allDay, ok := span(m)
	if !ok {
		return d, nil // tarea sin fecha
	}
	d.AllDay = allDay
	d.Start = &start
	end := start.Add(dur)
	d.End = &end
	if m.Props.Get(ical.PropRecurrenceRule) != nil {
		d.Recurring = true
		set, err := recurrence(m, start)
		if err != nil {
			return d, err
		}
		if r := set.GetRRule(); r != nil && r.OrigOptions.Until.IsZero() && r.OrigOptions.Count == 0 {
			d.End = nil
		} else {
			all := set.All()
			if len(all) > 0 {
				last := all[len(all)-1].Add(dur)
				d.End = &last
			}
		}
	}
	return d, nil
}

// recurrence monta la serie de un componente con RRULE (y sus EXDATE/RDATE).
func recurrence(c *ical.Component, start time.Time) (*rrule.Set, error) {
	p := c.Props.Get(ical.PropRecurrenceRule)
	opt, err := rrule.StrToROptionInLocation(p.Value, start.Location())
	if err != nil {
		return nil, userCause(err, badRule)
	}
	opt.Dtstart = start
	rule, err := rrule.NewRRule(*opt)
	if err != nil {
		return nil, userCause(err, badRule)
	}
	set := &rrule.Set{}
	set.RRule(rule)
	set.DTStart(start)
	for _, p := range c.Props[ical.PropExceptionDates] {
		if ts, _, err := propTimes(&p); err == nil {
			for _, t := range ts {
				set.ExDate(t)
			}
		}
	}
	for _, p := range c.Props[ical.PropRecurrenceDates] {
		if ts, _, err := propTimes(&p); err == nil {
			for _, t := range ts {
				set.RDate(t)
			}
		}
	}
	return set, nil
}

// occurrence es una vez concreta de un evento o tarea.
type occurrence struct {
	Start, End time.Time
	AllDay     bool
	Comp       *ical.Component
}

// occurrences devuelve las veces que caen (aunque sea en parte) entre from y
// to, ordenadas. Las excepciones de una serie (RECURRENCE-ID) sustituyen a la
// vez que cambian.
func occurrences(cal *ical.Calendar, from, to time.Time) []occurrence {
	m, err := master(cal)
	if err != nil {
		return nil
	}
	overrides := map[int64]*ical.Component{}
	for _, c := range cal.Children {
		if c == m || c.Name != m.Name {
			continue
		}
		if t, _, ok := propTime(c, ical.PropRecurrenceID); ok {
			overrides[t.Unix()] = c
		}
	}
	var out []occurrence
	add := func(c *ical.Component, start time.Time, dur time.Duration, allDay bool) {
		end := start.Add(dur)
		if end.Before(from) || !start.Before(to) || (dur > 0 && end.Equal(from)) {
			return
		}
		out = append(out, occurrence{Start: start, End: end, AllDay: allDay, Comp: c})
	}
	start, dur, allDay, ok := span(m)
	if !ok {
		return nil
	}
	if m.Props.Get(ical.PropRecurrenceRule) == nil {
		add(m, start, dur, allDay)
	} else if set, err := recurrence(m, start); err == nil {
		// La serie se recorre desde un poco antes: una vez larga que empezó
		// antes de from también cuenta.
		for _, t := range set.Between(from.Add(-dur-time.Second), to, true) {
			if _, ok := overrides[t.Unix()]; ok {
				continue
			}
			add(m, t, dur, allDay)
		}
	}
	for _, c := range overrides {
		if s, d, ad, ok := span(c); ok {
			if st := strings.ToUpper(text(c, ical.PropStatus)); st != "CANCELLED" {
				add(c, s, d, ad)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

// alarm es un VALARM: a cierta distancia del comienzo (o del fin), o a una hora fija.
type alarm struct {
	Offset  time.Duration // negativo: antes
	FromEnd bool
	At      time.Time
}

// alarmOf lee un VALARM (false si no lo es o no se entiende).
func alarmOf(a *ical.Component) (alarm, bool) {
	if a.Name != ical.CompAlarm {
		return alarm{}, false
	}
	p := a.Props.Get(ical.PropTrigger)
	if p == nil {
		return alarm{}, false
	}
	if p.ValueType() == ical.ValueDateTime || !strings.HasPrefix(strings.TrimLeft(p.Value, "+-"), "P") {
		ts, _, err := propTimes(p)
		if err != nil {
			return alarm{}, false
		}
		return alarm{At: ts[0]}, true
	}
	d, err := p.Duration()
	if err != nil {
		return alarm{}, false
	}
	return alarm{Offset: d, FromEnd: strings.EqualFold(p.Params.Get("RELATED"), "END")}, true
}

func alarms(c *ical.Component) []alarm {
	var out []alarm
	for _, ch := range c.Children {
		if a, ok := alarmOf(ch); ok {
			out = append(out, a)
		}
	}
	return out
}

// alarmYears es hasta dónde se busca el próximo aviso si no lo hay en un año: a algo que se
// apunta para más adelante, o que se repite cada varios, nadie más le pone la hora.
const alarmYears = 10

// advance es con cuánta antelación llega a avisar algo: como poco, 8 días.
func advance(cal *ical.Calendar) time.Duration {
	most := 8 * 24 * time.Hour
	for _, c := range cal.Children {
		_, dur, _, _ := span(c)
		for _, a := range alarms(c) {
			d := -a.Offset
			if a.FromEnd {
				d -= dur
			}
			most = max(most, d)
		}
	}
	return min(most, alarmYears*366*24*time.Hour) + time.Second // lo que empieza justo entonces, también
}

// nextAlarm es el próximo aviso después de after (cero si no hay).
func nextAlarm(cal *ical.Calendar, after time.Time) time.Time {
	var best time.Time
	m, err := master(cal)
	if err != nil {
		return best
	}
	if d, _ := derive(cal); d.Done {
		return best
	}
	consider := func(t time.Time) {
		if t.After(after) && (best.IsZero() || t.Before(best)) {
			best = t
		}
	}
	for _, a := range alarms(m) {
		if !a.At.IsZero() {
			consider(a.At)
		}
	}
	if !slices.ContainsFunc(cal.Children, func(c *ical.Component) bool {
		return slices.ContainsFunc(alarms(c), func(a alarm) bool { return a.At.IsZero() })
	}) {
		return best
	}
	ahead := advance(cal)
	for _, years := range []int{1, alarmYears} {
		for _, o := range occurrences(cal, after.Add(-8*24*time.Hour), after.AddDate(years, 0, 0).Add(ahead)) {
			if !best.IsZero() && o.Start.Add(-ahead).After(best) {
				break
			}
			for _, a := range occAlarms(m, o) {
				if !a.At.IsZero() {
					continue
				}
				base := o.Start
				if a.FromEnd {
					base = o.End
				}
				consider(base.Add(a.Offset))
			}
		}
		if !best.IsZero() {
			break
		}
	}
	return best
}

// occAlarms son los avisos de una vez: los suyos o, si es una excepción de
// la serie sin avisos propios, los de la serie.
func occAlarms(m *ical.Component, o occurrence) []alarm {
	if l := alarms(o.Comp); len(l) > 0 || o.Comp == m {
		return l
	}
	return alarms(m)
}

// fired es una vez a la que le ha llegado un aviso, y cuándo: el último, si han sido varios.
type fired struct {
	occurrence
	At time.Time
}

// firing devuelve las veces con algún aviso en (from, to], cada una una sola vez.
func firing(cal *ical.Calendar, from, to time.Time) []fired {
	var out []fired
	add := func(o occurrence, at time.Time) {
		if !at.After(from) || at.After(to) {
			return
		}
		for i := range out {
			if out[i].Start.Equal(o.Start) && out[i].Comp == o.Comp {
				if at.After(out[i].At) {
					out[i].At = at
				}
				return
			}
		}
		out = append(out, fired{o, at})
	}
	m, err := master(cal)
	if err != nil {
		return nil
	}
	for _, a := range alarms(m) {
		if !a.At.IsZero() {
			s, d, ad, _ := span(m)
			add(occurrence{Start: s, End: s.Add(d), AllDay: ad, Comp: m}, a.At)
		}
	}
	for _, o := range occurrences(cal, from.Add(-8*24*time.Hour), to.Add(advance(cal))) {
		for _, a := range occAlarms(m, o) {
			if !a.At.IsZero() {
				continue
			}
			base := o.Start
			if a.FromEnd {
				base = o.End
			}
			add(o, base.Add(a.Offset))
		}
	}
	return out
}

func newUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// madridTZ es la definición de la zona que acompaña a las horas que crea la
// app (los clientes CalDAV la esperan junto a cada TZID).
func madridTZ() *ical.Component {
	tz := ical.NewComponent(ical.CompTimezone)
	tz.Props.SetText(ical.PropTimezoneID, "Europe/Madrid")
	for _, r := range []struct{ name, from, to, tzname, start, rule string }{
		{ical.CompTimezoneDaylight, "+0100", "+0200", "CEST", "19700329T020000", "FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU"},
		{ical.CompTimezoneStandard, "+0200", "+0100", "CET", "19701025T030000", "FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU"},
	} {
		c := ical.NewComponent(r.name)
		c.Props.Set(&ical.Prop{Name: ical.PropTimezoneOffsetFrom, Value: r.from, Params: ical.Params{}})
		c.Props.Set(&ical.Prop{Name: ical.PropTimezoneOffsetTo, Value: r.to, Params: ical.Params{}})
		c.Props.SetText(ical.PropTimezoneName, r.tzname)
		c.Props.Set(&ical.Prop{Name: ical.PropDateTimeStart, Value: r.start, Params: ical.Params{}})
		c.Props.Set(&ical.Prop{Name: ical.PropRecurrenceRule, Value: r.rule, Params: ical.Params{}})
		tz.Children = append(tz.Children, c)
	}
	return tz
}

// eventInput son los datos de un evento o tarea que se crea o cambia desde la
// app o el asistente. En un cambio, los punteros nil dejan el valor como está.
type eventInput struct {
	Title    *string
	Start    *time.Time
	End      *time.Time
	AllDay   *bool
	Location *string
	Notes    *string
	Repeat   *string // RRULE (FREQ=WEEKLY;…) o "" para quitarla
	Alarms   *[]int  // minutos de antelación; vacío: sin aviso. Los demás avisos (a una hora fija…) se conservan
	NoAlarms bool    // quitar todos los avisos, también esos
	Due      *time.Time
	NoDue    bool // tarea: quitar el vencimiento
	NoStart  bool // tarea: y su comienzo, que sin vencimiento se enseña en su lugar
	Done     *bool
	DoneAt   time.Time // cuándo se hizo; a cero, ahora
}

// before dice si un aviso es de los que se eligen en la app («N minutos
// antes») y con cuántos minutos. Los otros (a una hora fija, contados desde
// el final de un evento o para después) solo se enseñan.
func (a alarm) before(comp string) (int, bool) {
	if !a.At.IsZero() || a.Offset > 0 || (a.FromEnd && comp == ical.CompEvent) {
		return 0, false
	}
	return int(-a.Offset / time.Minute), true
}

func setTrigger(a *ical.Component, minutes int, fromEnd bool) {
	p := ical.NewProp(ical.PropTrigger)
	p.SetDuration(-time.Duration(minutes) * time.Minute)
	if fromEnd {
		p.Params.Set("RELATED", "END")
	}
	a.Props.Set(p)
}

// setAlarms deja los avisos «N minutos antes» como dice minutes. Los que ya
// estaban no se rehacen (el móvil les pone sonido, correo o su propio
// identificador), a uno que cambia solo se le cambia la antelación, y los
// demás avisos se conservan.
func setAlarms(c *ical.Component, title string, minutes []int, fromEnd bool) {
	pending := slices.Clone(minutes)
	same := map[*ical.Component]bool{}
	for _, ch := range c.Children {
		if a, ok := alarmOf(ch); ok {
			if n, ok := a.before(c.Name); ok {
				if i := slices.Index(pending, n); i >= 0 {
					pending = slices.Delete(pending, i, i+1)
					same[ch] = true
				}
			}
		}
	}
	c.Children = slices.DeleteFunc(c.Children, func(ch *ical.Component) bool {
		a, ok := alarmOf(ch)
		if _, simple := a.before(c.Name); !ok || !simple || same[ch] {
			return false
		}
		if len(pending) == 0 {
			return true
		}
		setTrigger(ch, pending[0], fromEnd)
		pending = pending[1:]
		return false
	})
	for _, n := range pending {
		a := ical.NewComponent(ical.CompAlarm)
		a.Props.SetText(ical.PropAction, "DISPLAY")
		a.Props.SetText(ical.PropDescription, title)
		setTrigger(a, n, fromEnd)
		c.Children = append(c.Children, a)
	}
}

// newObject crea un calendario con un evento (VEVENT) o una tarea (VTODO).
func newObject(comp string, in eventInput, now time.Time) (*ical.Calendar, error) {
	cal := ical.NewCalendar()
	cal.Props.SetText(ical.PropProductID, prodID)
	cal.Props.SetText(ical.PropVersion, "2.0")
	cal.Children = append(cal.Children, madridTZ())
	c := ical.NewComponent(comp)
	c.Props.SetText(ical.PropUID, newUID())
	c.Props.SetDateTime(ical.PropCreated, now.UTC())
	cal.Children = append(cal.Children, c)
	if comp == ical.CompToDo {
		c.Props.SetText(ical.PropStatus, "NEEDS-ACTION")
	}
	if err := applyInput(cal, in, now); err != nil {
		return nil, err
	}
	return cal, nil
}

// fieldError dice además qué campo del formulario hay que corregir (ui.Page.Field).
type fieldError struct {
	error
	field string
}

func (e fieldError) Unwrap() error { return e.error }

func inField(name string, err error) error { return fieldError{err, name} }

func fieldOf(err error) string {
	var f fieldError
	errors.As(err, &f)
	return f.field
}

// applyInput cambia el componente principal con lo que traiga in, y solo eso:
// cualquier otra propiedad o componente (avisos, asistentes, excepciones de la
// serie, X-…) se queda como estaba.
func applyInput(cal *ical.Calendar, in eventInput, now time.Time) error {
	c, err := master(cal)
	if err != nil {
		return err
	}
	if in.Title != nil {
		title, old := cleanText(*in.Title), text(c, ical.PropSummary)
		if title == "" {
			return inField("titulo", userErr("falta el título"))
		}
		if title != old {
			c.Props.SetText(ical.PropSummary, title)
			// Los avisos que llevan el título copiado lo siguen.
			for _, a := range c.Children {
				if a.Name == ical.CompAlarm && old != "" && text(a, ical.PropDescription) == old {
					a.Props.SetText(ical.PropDescription, title)
				}
			}
		}
	}
	for name, v := range map[string]*string{ical.PropLocation: in.Location, ical.PropDescription: in.Notes} {
		if v == nil {
			continue
		}
		if s := cleanText(*v); s == "" {
			c.Props.Del(name)
		} else if s != text(c, name) {
			c.Props.SetText(name, s)
		}
	}
	var mv move
	var oldDue bool
	if c.Name == ical.CompEvent {
		if mv, err = applyTimes(c, in); err != nil {
			return err
		}
	} else {
		if in.NoStart {
			c.Props.Del(ical.PropDateTimeStart)
			c.Props.Del(ical.PropDuration) // no puede ir sin él
		}
		if in.NoDue {
			c.Props.Del(ical.PropDue)
		} else if in.Due != nil {
			mv.from, _, mv.fromAllDay, oldDue = span(c)
			mv.to, mv.allDay = *in.Due, in.AllDay != nil && *in.AllDay
			mv.loc = madrid
			if p := c.Props.Get(ical.PropDue); p != nil && !mv.allDay {
				mv.loc = zone(p)
			}
			if !oldDue {
				mv.from, mv.fromAllDay = mv.to, mv.allDay
			}
			if c.Props.Get(ical.PropDue) == nil || !mv.none() {
				setDue(c, mv)
			}
		}
		if in.Done != nil {
			if *in.Done {
				c.Props.SetText(ical.PropStatus, "COMPLETED")
				at := in.DoneAt
				if at.IsZero() {
					at = now
				}
				c.Props.SetDateTime(ical.PropCompleted, at.UTC())
				c.Props.Set(&ical.Prop{Name: ical.PropPercentComplete, Value: "100", Params: ical.Params{}})
			} else {
				c.Props.SetText(ical.PropStatus, "NEEDS-ACTION")
				c.Props.Del(ical.PropCompleted)
				c.Props.Del(ical.PropPercentComplete)
			}
		}
	}
	if in.Repeat != nil {
		if r := strings.TrimPrefix(strings.TrimSpace(*in.Repeat), "RRULE:"); r != "" {
			if _, err := rrule.StrToROption(r); err != nil {
				return userCause(err, badRule)
			}
			c.Props.Set(&ical.Prop{Name: ical.PropRecurrenceRule, Value: strings.ToUpper(r), Params: ical.Params{}})
		} else {
			c.Props.Del(ical.PropRecurrenceRule)
			c.Props.Del(ical.PropExceptionDates)
			c.Props.Del(ical.PropRecurrenceDates)
			dropOverrides(cal, c)
		}
	}
	if !mv.none() {
		shiftFixedAlarms(c, mv)
		moveSeries(cal, c, mv, in.Repeat != nil)
	}
	if in.NoAlarms {
		c.Children = slices.DeleteFunc(c.Children, func(a *ical.Component) bool { return a.Name == ical.CompAlarm })
	} else if in.Alarms != nil {
		setAlarms(c, text(c, ical.PropSummary), *in.Alarms, c.Name == ical.CompToDo)
	}
	if in.Start != nil || in.End != nil || in.AllDay != nil || in.Due != nil {
		ensureMadridTZ(cal)
	}
	c.Props.SetDateTime(ical.PropDateTimeStamp, now.UTC())
	c.Props.SetDateTime(ical.PropLastModified, now.UTC())
	seq := 0
	if p := c.Props.Get(ical.PropSequence); p != nil {
		seq, _ = p.Int()
	}
	c.Props.Set(&ical.Prop{Name: ical.PropSequence, Value: fmt.Sprint(seq + 1), Params: ical.Params{}})
	return nil
}

// dropOverrides quita las veces cambiadas (RECURRENCE-ID) de una serie que ha
// dejado de repetirse: sin serie serían eventos sueltos, que la agenda y el
// móvil seguirían enseñando. Lo demás (la zona horaria, otros componentes) se
// queda. Si m también es una vez cambiada, no hay serie que quitar: es una
// invitación a días sueltos de la serie de otro, y todos cuentan.
func dropOverrides(cal *ical.Calendar, m *ical.Component) {
	if m.Props.Get(ical.PropRecurrenceID) != nil {
		return
	}
	cal.Children = slices.DeleteFunc(cal.Children, func(c *ical.Component) bool {
		return c != m && c.Name == m.Name && c.Props.Get(ical.PropRecurrenceID) != nil
	})
}

// cleanText quita los espacios de los lados y los retornos de carro con que
// los navegadores mandan los textos de varias líneas (iCalendar no los admite).
func cleanText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r", ""))
}

// applyTimes cambia las fechas de un evento si in trae alguna, y devuelve lo
// que se ha movido el comienzo.
func applyTimes(c *ical.Component, in eventInput) (move, error) {
	start, dur, allDay, ok := span(c)
	if !ok && in.Start == nil {
		return move{}, inField("fecha", userErr("falta cuándo empieza"))
	}
	if in.Start == nil && in.End == nil && in.AllDay == nil {
		return move{}, nil
	}
	mv := move{from: start, to: start, fromAllDay: allDay, allDay: allDay}
	if in.AllDay != nil {
		mv.allDay = *in.AllDay
	}
	if in.Start != nil {
		mv.to = *in.Start
	}
	if mv.allDay {
		mv.to = dayStart(mv.to)
	}
	if !ok {
		mv.from, mv.fromAllDay = mv.to, mv.allDay
	}
	mv.loc = madrid
	if !mv.allDay {
		mv.loc = zone(c.Props.Get(ical.PropDateTimeStart))
	}
	var end time.Time
	switch {
	case in.End != nil:
		end = *in.End
	case !ok && !mv.allDay:
		end = mv.to.Add(time.Hour)
	case mv.fromAllDay != mv.allDay:
		end = mv.to.Add(dur)
	default:
		end = mv.shift(start.Add(dur)) // misma duración, también en días con cambio de hora
	}
	if mv.allDay {
		if end = dayStart(end); !end.After(mv.to) {
			end = mv.to.AddDate(0, 0, 1)
		}
	}
	if end.Before(mv.to) {
		return move{}, inField("fecha_fin", userErr("el evento acaba antes de empezar"))
	}
	setSpan(c, mv, end, !ok)
	return mv, nil
}

// Los años que se pueden escribir. Más allá, el fin de un día puede caer en el año 10000, que
// en iCalendar no cabe.
const (
	firstYear = 1970
	lastYear  = 2100
	badYear   = "El año tiene que estar entre 1970 y 2100."
)

func inYears(t time.Time) bool {
	y := t.In(madrid).Year()
	return y >= firstYear && y <= lastYear
}

// checkYears mira las fechas de lo que se crea o se cambia, venga de la web, del asistente o de la app.
func (in eventInput) checkYears() error {
	for _, x := range []struct {
		field string
		t     *time.Time
		off   time.Duration
	}{{"fecha", in.Start, 0}, {"fecha", in.Due, 0}, {"fecha_fin", in.End, -time.Nanosecond}} { // el de todo el día acaba al empezar el siguiente
		if x.t != nil && !inYears(x.t.Add(x.off)) {
			return inField(x.field, userErr(badYear))
		}
	}
	return nil
}

func dayStart(t time.Time) time.Time {
	t = t.In(madrid)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, madrid)
}

// alarmMinutes son las antelaciones (en minutos) de los avisos que se eligen
// en la app.
func alarmMinutes(c *ical.Component) []int {
	var out []int
	for _, a := range alarms(c) {
		if n, ok := a.before(c.Name); ok {
			out = append(out, n)
		}
	}
	return out
}

// otherAlarms son, en palabras, los demás avisos: los que la app conserva
// pero no cambia.
func otherAlarms(c *ical.Component) []string {
	var out []string
	for _, a := range alarms(c) {
		if _, ok := a.before(c.Name); ok {
			continue
		}
		switch {
		case !a.At.IsZero():
			out = append(out, a.At.In(madrid).Format("el 02/01/2006 a las 15:04"))
		case a.Offset > 0:
			s := spanText(a.Offset) + " después"
			if a.FromEnd {
				s += " del final"
			}
			out = append(out, s)
		case a.Offset == 0:
			out = append(out, "al final")
		default:
			out = append(out, spanText(-a.Offset)+" antes del final")
		}
	}
	return out
}

// spanText pone una antelación en palabras: «2 días», «1 hora», «45 minutos».
func spanText(d time.Duration) string {
	n, unit := int(d/time.Minute), "minuto"
	switch {
	case n > 0 && n%(24*60) == 0:
		n, unit = n/(24*60), "día"
	case n > 0 && n%60 == 0:
		n, unit = n/60, "hora"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// describeRule pone en palabras las repeticiones más corrientes.
func describeRule(rule string) string {
	opt, err := rrule.StrToROption(rule)
	if err != nil || rule == "" {
		return ""
	}
	every := map[rrule.Frequency][2]string{
		rrule.DAILY: {"cada día", "días"}, rrule.WEEKLY: {"cada semana", "semanas"},
		rrule.MONTHLY: {"cada mes", "meses"}, rrule.YEARLY: {"cada año", "años"},
	}[opt.Freq]
	if every[0] == "" {
		return "se repite"
	}
	s := every[0]
	if opt.Interval > 1 {
		s = fmt.Sprintf("cada %d %s", opt.Interval, every[1])
	}
	if len(opt.Byweekday) > 0 && opt.Freq == rrule.WEEKLY {
		names := map[int]string{0: "lunes", 1: "martes", 2: "miércoles", 3: "jueves", 4: "viernes", 5: "sábado", 6: "domingo"}
		var days []string
		for _, d := range opt.Byweekday {
			days = append(days, names[d.Day()])
		}
		s += " (" + strings.Join(days, ", ") + ")"
	}
	if !opt.Until.IsZero() {
		s += ", hasta el " + opt.Until.In(madrid).Format("02/01/2006")
	} else if opt.Count > 0 {
		s += fmt.Sprintf(", %d veces", opt.Count)
	}
	return s
}
