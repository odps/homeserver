package main

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"
)

// Cambiar de fecha un evento o tarea sin perder lo que cuelga de ella:
//
//   - Los avisos relativos («15 minutos antes») no se tocan: siguen valiendo.
//   - Los avisos a una hora fija (los de Papeles) se mueven con el evento:
//     tantos días como él y, si tiene hora, también lo que cambie la hora.
//   - Los días saltados (EXDATE), los añadidos (RDATE) y las veces cambiadas
//     (RECURRENCE-ID) se identifican por su fecha y hora de siempre: si la
//     serie cambia de hora, cambian con ella; si no, volverían los días
//     saltados y las veces cambiadas saldrían dos veces.
//
// Todo en hora de reloj, no en horas transcurridas: las 9:00 siguen siendo
// las 9:00 al otro lado de un cambio de hora.

// zone es la zona en la que se escribe una fecha: la que ya tenía (un evento
// creado de viaje se queda en la suya) o, sin zona o en UTC, Madrid.
func zone(p *ical.Prop) *time.Location {
	if p != nil {
		if tz := p.Params.Get(ical.PropTimezoneID); tz != "" {
			if l, err := time.LoadLocation(tz); err == nil {
				return l
			}
		}
	}
	return madrid
}

// writeTimes pone fechas en una propiedad y conserva sus demás parámetros.
func writeTimes(p *ical.Prop, ts []time.Time, allDay bool, loc *time.Location) {
	if p.Params == nil {
		p.Params = ical.Params{}
	}
	p.Params.Del(ical.PropTimezoneID)
	var out []string
	for _, t := range ts {
		if allDay {
			p.SetDate(t.In(madrid))
		} else {
			p.SetDateTime(t.In(loc))
		}
		out = append(out, p.Value)
	}
	p.Value = strings.Join(out, ",")
}

// setTime cambia una fecha del componente. Si no la tenía, va en la zona de
// DTSTART.
func setTime(c *ical.Component, name string, t time.Time, allDay bool) {
	p := c.Props.Get(name)
	loc := zone(p)
	if p == nil {
		loc = zone(c.Props.Get(ical.PropDateTimeStart))
		p = ical.NewProp(name)
	}
	writeTimes(p, []time.Time{t}, allDay, loc)
	c.Props.Set(p)
}

func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// civilDays son los días de calendario de a a b, según el reloj de loc.
func civilDays(a, b time.Time, loc *time.Location) int {
	return int(civil(b.In(loc)).Sub(civil(a.In(loc))) / (24 * time.Hour))
}

func clock(t time.Time) time.Duration {
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute + time.Duration(t.Second())*time.Second
}

// atClock es el día de t (más days) a la hora c.
func atClock(t time.Time, days int, c time.Duration) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day()+days, 0, 0, int(c/time.Second), 0, t.Location())
}

// move es un cambio de fecha: de from a to.
type move struct {
	from, to           time.Time
	fromAllDay, allDay bool
	loc                *time.Location // de la fecha nueva
}

func (mv move) none() bool { return mv.from.Equal(mv.to) && mv.fromAllDay == mv.allDay }

// shift mueve t lo mismo que el evento. Al pasar de día completo a con hora
// (o al revés) solo cuentan los días.
func (mv move) shift(t time.Time) time.Time {
	t = t.In(mv.loc)
	c := clock(t)
	if mv.fromAllDay == mv.allDay {
		c += clock(mv.to.In(mv.loc)) - clock(mv.from.In(mv.loc))
	}
	return atClock(t, civilDays(mv.from, mv.to, mv.loc), c)
}

// shiftFixedAlarms mueve los avisos a una hora fija con el evento.
func shiftFixedAlarms(c *ical.Component, mv move) {
	for _, a := range c.Children {
		if al, ok := alarmOf(a); ok && !al.At.IsZero() {
			p := a.Props.Get(ical.PropTrigger)
			writeTimes(p, []time.Time{mv.shift(al.At)}, false, time.UTC) // RFC 5545: siempre en UTC
		}
	}
}

var untilRe = regexp.MustCompile(`(?i)UNTIL=[0-9TZ]+`)

// moveSeries lleva a la hora nueva las excepciones de una serie. Se llama con
// el componente principal ya cambiado; newRule dice si la regla también lo es.
func moveSeries(cal *ical.Calendar, m *ical.Component, mv move, newRule bool) {
	rp := m.Props.Get(ical.PropRecurrenceRule)
	if rp == nil {
		return
	}
	opt, err := rrule.StrToROptionInLocation(rp.Value, mv.from.Location())
	if err != nil {
		return
	}
	until := opt.Until
	opt.Dtstart, opt.Until, opt.Count = mv.to.In(mv.loc), time.Time{}, 0
	rule, err := rrule.NewRRule(*opt)
	if err != nil {
		return
	}
	// Una serie semanal que pasa del lunes al martes de dos semanas después se
	// mueve un día y empieza más tarde: sus excepciones se mueven un día.
	days := civilDays(mv.from, mv.to, mv.loc)
	if opt.Freq != rrule.MONTHLY && opt.Freq != rrule.YEARLY {
		days %= 7
	}
	// moved busca la vez nueva que corresponde a la vieja x: la del mismo día
	// si la serie sigue cayendo ese día, o la que se ha movido con el
	// comienzo (del lunes al martes). Lo que no estaba a la hora de la serie
	// no era una de sus veces y se deja.
	moved := func(x time.Time, others ...int) (time.Time, bool) {
		if clock(x.In(mv.from.Location())) != clock(mv.from) {
			return x, false
		}
		day := x.In(mv.loc)
		c := clock(mv.to.In(mv.loc))
		for _, d := range append([]int{0}, others...) {
			if t := atClock(day, d, c); rule.After(t, true).Equal(t) {
				return t, true
			}
		}
		return atClock(day, 0, c), true
	}
	for _, name := range []string{ical.PropExceptionDates, ical.PropRecurrenceDates} {
		for i := range m.Props[name] {
			p := &m.Props[name][i]
			ts, _, err := propTimes(p)
			if err != nil {
				continue // un periodo (RDATE;VALUE=PERIOD): no es de esta app
			}
			touched := false
			var out []time.Time
			for _, x := range ts {
				t, ok := x, false
				if name == ical.PropRecurrenceDates {
					t, ok = moved(x) // un día añadido no sale de la regla: mismo día, hora nueva
				} else {
					t, ok = moved(x, days)
				}
				touched = touched || ok
				if name == ical.PropExceptionDates && ok && t.Equal(mv.to) && !x.Equal(mv.from) {
					continue // la serie se ha puesto a empezar un día que estaba saltado: ya no lo está
				}
				out = append(out, t)
			}
			if touched {
				p.Value = ""
				if len(out) > 0 {
					writeTimes(p, out, mv.allDay, mv.loc)
				}
			}
		}
		if left := slices.DeleteFunc(m.Props[name], func(p ical.Prop) bool { return p.Value == "" }); len(left) > 0 {
			m.Props[name] = left
		} else {
			delete(m.Props, name)
		}
	}
	// El final de la serie, si era justo una de sus veces: al retrasarla una
	// hora no se puede perder la última.
	if !newRule && !until.IsZero() {
		if t, ok := moved(until, days); ok {
			p := ical.NewProp(ical.PropExceptionDates) // solo para dar formato
			writeTimes(p, []time.Time{t}, mv.allDay, time.UTC)
			rp.Value = untilRe.ReplaceAllLiteralString(rp.Value, "UNTIL="+p.Value)
		}
	}
	for _, c := range cal.Children {
		p := c.Props.Get(ical.PropRecurrenceID)
		if c == m || c.Name != m.Name || p == nil {
			continue
		}
		ts, _, err := propTimes(p)
		if err != nil {
			continue
		}
		rid, ok := moved(ts[0], days)
		if !ok {
			continue
		}
		start, dur, allDay, hasStart := span(c)
		writeTimes(p, []time.Time{rid}, mv.allDay, mv.loc)
		// Una vez con otro título pero a la hora de la serie va con ella; la
		// que alguien puso a otra hora se queda donde la puso.
		if hasStart && start.Equal(ts[0]) && allDay == mv.fromAllDay {
			own := move{from: start, to: rid, fromAllDay: allDay, allDay: mv.allDay, loc: mv.loc}
			end := own.shift(start.Add(dur))
			if allDay != mv.allDay {
				_, d, _, _ := span(m)
				end = rid.Add(d)
			}
			setSpan(c, own, end, false)
			shiftFixedAlarms(c, own)
		}
	}
}

// setSpan escribe el comienzo y el fin de un componente (en las tareas, el
// vencimiento). Lo que no cambia no se reescribe: así un evento en otra zona,
// o con DURATION en vez de DTEND, se queda como lo mandó el móvil. Con isNew
// (un evento que se está creando) se escribe todo.
func setSpan(c *ical.Component, mv move, end time.Time, isNew bool) {
	if c.Name == ical.CompToDo {
		setDue(c, mv)
		return
	}
	if isNew || !mv.none() {
		setTime(c, ical.PropDateTimeStart, mv.to, mv.allDay)
	}
	_, dur, _, _ := span(c)
	cur := mv.to.Add(dur)
	if e, _, ok := propTime(c, ical.PropDateTimeEnd); ok {
		cur = e
	}
	if isNew || !cur.Equal(end) || mv.fromAllDay != mv.allDay {
		c.Props.Del(ical.PropDuration)
		setTime(c, ical.PropDateTimeEnd, end, mv.allDay)
	}
}

// setDue cambia el vencimiento de una tarea. Su comienzo (que ninguna
// pantalla enseña) solo se mueve si no puede quedarse: tras el vencimiento o
// con otro tipo de fecha, los calendarios del móvil rechazan la tarea.
func setDue(c *ical.Component, mv move) {
	c.Props.Del(ical.PropDuration) // no puede ir con DUE
	setTime(c, ical.PropDue, mv.to, mv.allDay)
	st, allDay, ok := propTime(c, ical.PropDateTimeStart)
	if !ok {
		return
	}
	ns := st
	if ns.After(mv.to) {
		if ns = mv.shift(st); ns.After(mv.to) {
			ns = mv.to
		}
	}
	if !ns.Equal(st) || allDay != mv.allDay {
		setTime(c, ical.PropDateTimeStart, ns, mv.allDay)
	}
}

// ensureMadridTZ añade la definición de la zona si algo del calendario la usa
// y no viene (un evento del móvil en UTC al que aquí se le cambia la hora).
func ensureMadridTZ(cal *ical.Calendar) {
	const name = "Europe/Madrid"
	uses := false
	for _, c := range cal.Children {
		if c.Name == ical.CompTimezone {
			if text(c, ical.PropTimezoneID) == name {
				return
			}
			continue
		}
		for _, props := range c.Props {
			for _, p := range props {
				uses = uses || p.Params.Get(ical.PropTimezoneID) == name
			}
		}
	}
	if uses {
		cal.Children = append([]*ical.Component{madridTZ()}, cal.Children...)
	}
}
