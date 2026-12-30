package agenda

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"homeserver/platform/app"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops): los próximos días, un mes, las tareas y los
// eventos. Lo que se repite solo se enseña; se cambia en la web. Sin tools: el asistente tiene
// las suyas (mcp.go). Del correo no sale nada más que los envíos, y de ellos ni el número, ni
// el pedido, ni el asunto.

const (
	aheadDays = 14
	maxTasks  = 300
	maxNotes  = 1000
	lateDone  = 30 * 24 * time.Hour // lo que se guarda una Idempotency-Key: nada llega más tarde
)

// ---- Lo que sale ----

type (
	entryDTO struct {
		ID       string `json:"id" jsonschema:"el mismo en todas las veces de lo que se repite, y en todos sus días"`
		Rev      int64  `json:"rev,omitzero" jsonschema:"para event.update y event.delete; falta en lo que solo se cambia en la web: lo que se repite"`
		Kind     string `json:"kind" jsonschema:"event, o task (una vez de una tarea que se repite: solo se enseña)"`
		Title    string `json:"title"`
		Day      string `json:"day" jsonschema:"el día en que empieza; los días y las horas son los de Madrid"`
		LastDay  string `json:"last_day,omitempty" jsonschema:"el último, si no es el mismo"`
		Start    string `json:"start,omitempty" jsonschema:"HH:MM; falta si es de todo el día"`
		End      string `json:"end,omitempty" jsonschema:"HH:MM; falta si no dura nada"`
		Place    string `json:"place,omitempty"`
		Notes    string `json:"notes,omitempty" jsonschema:"1000 letras como mucho"`
		NotesCut bool   `json:"notes_cut,omitzero" jsonschema:"hay más: están en la web"`
		Repeats  string `json:"repeats,omitempty" jsonschema:"cada cuánto, en palabras; falta si no se repite"`
		Routine  bool   `json:"routine,omitzero" jsonschema:"es de su calendario de rutinas"`
		Source   string `json:"source,omitempty" jsonschema:"papeles: lo pone Papeles y se cambia allí, así que va sin rev; falta en lo demás"`
		Path     string `json:"path" jsonschema:"su página, para web.open"`
	}
	taskDTO struct {
		ID       string `json:"id"`
		Rev      int64  `json:"rev"`
		Title    string `json:"title"`
		Day      string `json:"day,omitempty" jsonschema:"cuándo vence; falta si no tiene fecha"`
		Time     string `json:"time,omitempty" jsonschema:"HH:MM; falta si es para todo el día"`
		Place    string `json:"place,omitempty"`
		Notes    string `json:"notes,omitempty" jsonschema:"1000 letras como mucho"`
		NotesCut bool   `json:"notes_cut,omitzero" jsonschema:"hay más: están en la web, y aquí no se pueden cambiar"`
		Done     bool   `json:"done"`
		Source   string `json:"source,omitempty" jsonschema:"como en un evento; con él, rev es 0"`
		Path     string `json:"path" jsonschema:"su página, para web.open"`
	}
	birthdayDTO struct {
		Name string `json:"name"`
		Age  *int   `json:"age,omitempty" jsonschema:"los que cumple; falta si no se sabe"`
	}
	dayDTO struct {
		Day       string        `json:"day"`
		Birthdays []birthdayDTO `json:"birthdays"`
		Entries   []entryDTO    `json:"entries" jsonschema:"por orden; lo que dura varios días, en todos. Las tareas que no se repiten van aparte, en tasks"`
	}
	shipmentDTO struct {
		Merchant string `json:"merchant,omitempty"`
		Carrier  string `json:"carrier,omitempty"`
		State    string `json:"state" jsonschema:"ordered, shipped, out_for_delivery, problem o pickup (para recoger)"`
		Expected string `json:"expected,omitempty" jsonschema:"el día que llega, si se sabe"`
		Link     string `json:"link,omitempty" jsonschema:"el seguimiento, en la web de un transportista conocido"`
	}
	todayOut struct {
		Day       string        `json:"day" jsonschema:"hoy"`
		Days      []dayDTO      `json:"days" jsonschema:"hoy y los siguientes, 14 en total"`
		Tasks     []taskDTO     `json:"tasks" jsonschema:"las pendientes que no se repiten: por fecha, y al final las que no tienen; 300 como mucho"`
		MoreTasks int           `json:"more_tasks" jsonschema:"las que no han cabido"`
		Shipments []shipmentDTO `json:"shipments" jsonschema:"los que están en camino, primero los que llegan antes"`
	}
	monthOut struct {
		Month string   `json:"month"`
		Days  []dayDTO `json:"days" jsonschema:"todos los del mes"`
	}
	eventOut struct {
		Event entryDTO `json:"event"`
	}
	taskOut struct {
		Task taskDTO `json:"task"`
	}
	taskDoneOut struct {
		Task *taskDTO `json:"task,omitempty" jsonschema:"falta si ya no está"`
	}
)

// ---- Lo que entra ----

type (
	monthIn struct {
		Month string `json:"month" jsonschema:"AAAA-MM"`
	}
	eventCreateIn struct {
		Title   string `json:"title"`
		Day     string `json:"day" jsonschema:"AAAA-MM-DD"`
		LastDay string `json:"last_day,omitempty" jsonschema:"AAAA-MM-DD, el último día; sin él, uno solo"`
		Start   string `json:"start,omitempty" jsonschema:"HH:MM; sin ella, todo el día"`
		End     string `json:"end,omitempty" jsonschema:"HH:MM; sin last_day y si no es posterior a start, del día siguiente; sin ella, una hora"`
		Place   string `json:"place,omitempty"`
		Notes   string `json:"notes,omitempty"`
	}
	eventUpdateIn struct {
		ID string `json:"id"`
		ops.IfRev
		Title   string  `json:"title"`
		Day     string  `json:"day" jsonschema:"AAAA-MM-DD"`
		LastDay string  `json:"last_day,omitempty" jsonschema:"AAAA-MM-DD, el último día; sin él, uno solo"`
		Start   string  `json:"start,omitempty" jsonschema:"HH:MM; sin ella, todo el día"`
		End     string  `json:"end,omitempty" jsonschema:"HH:MM; sin last_day y si no es posterior a start, del día siguiente; sin ella, no dura nada"`
		Place   string  `json:"place,omitempty" jsonschema:"sin él, se queda sin lugar"`
		Notes   *string `json:"notes,omitempty" jsonschema:"si falta, se quedan como están; vacías, se borran"`
	}
	eventDeleteIn struct {
		ID string `json:"id"`
		ops.IfRev
	}
	taskCreateIn struct {
		Title string `json:"title"`
		Day   string `json:"day,omitempty" jsonschema:"AAAA-MM-DD; sin él, no tiene fecha"`
		Time  string `json:"time,omitempty" jsonschema:"HH:MM; con ella, avisa a esa hora"`
		Notes string `json:"notes,omitempty"`
	}
	taskUpdateIn struct {
		ID string `json:"id"`
		ops.IfRev
		Title string  `json:"title"`
		Day   string  `json:"day,omitempty" jsonschema:"AAAA-MM-DD; sin él, se queda sin fecha"`
		Time  string  `json:"time,omitempty" jsonschema:"HH:MM; sin ella, todo el día"`
		Notes *string `json:"notes,omitempty" jsonschema:"si falta, se quedan como están; vacías, se borran"`
	}
	taskMoveIn struct {
		ID   string `json:"id"`
		Day  string `json:"day" jsonschema:"AAAA-MM-DD"`
		Time string `json:"time,omitempty" jsonschema:"HH:MM; sin ella, todo el día"`
	}
	taskDoneIn struct {
		ID   string    `json:"id"`
		Done bool      `json:"done" jsonschema:"false la reabre"`
		At   time.Time `json:"at,omitzero" jsonschema:"cuándo se hizo, si se manda más tarde; una hora imposible se acerca a la más próxima que valga"`
	}
	taskDeleteIn struct {
		ID string `json:"id"`
		ops.IfRev
	}
)

// ---- Lo guardado y la API ----

var stateNames = map[string]string{stOrdered: "ordered", stShipped: "shipped", stOut: "out_for_delivery", stProblem: "problem", stPickup: "pickup"}

func pathOf(e entry) string { return "/agenda/evento/" + strconv.FormatInt(e.ID, 10) }

func cutNotes(s string) (string, bool) {
	short := truncate(s, maxNotes)
	return short, short != s
}

func entryOf(e entry) entryDTO {
	d := entryDTO{ID: e.APIID, Kind: "event", Title: e.Title, Day: e.Start.Format(time.DateOnly), Place: e.Location, Routine: e.Routine, Source: e.Source, Path: pathOf(e)}
	if e.Kind == "tarea" {
		d.Kind = "task"
	} else if !e.Series && e.Source == "" {
		d.Rev = e.Rev
	}
	d.Notes, d.NotesCut = cutNotes(e.Notes)
	if e.Series {
		if d.Repeats = e.Repeat; d.Repeats == "" {
			d.Repeats = "se repite"
		}
	}
	if !e.AllDay {
		d.Start = e.Start.Format("15:04")
	}
	if e.End == nil || !e.End.After(*e.Start) {
		return d
	}
	last := e.End.Add(-time.Nanosecond) // lo que acaba a medianoche es del día anterior
	if e.AllDay {
		last = e.End.Add(-12 * time.Hour) // la duración va en horas, y hay días de 23 y de 25
	} else {
		d.End = e.End.Format("15:04")
	}
	if day := last.Format(time.DateOnly); day > d.Day {
		d.LastDay = day
	}
	return d
}

func taskOf(e entry) taskDTO {
	d := taskDTO{ID: e.APIID, Rev: e.Rev, Title: e.Title, Place: e.Location, Done: e.Done, Source: e.Source, Path: pathOf(e)}
	if d.Source != "" {
		d.Rev = 0
	}
	d.Notes, d.NotesCut = cutNotes(e.Notes)
	if e.Start != nil {
		d.Day = e.Start.Format(time.DateOnly)
		if !e.AllDay {
			d.Time = e.Start.Format("15:04")
		}
	}
	return d
}

// ---- Las operaciones ----

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "agenda", Title: "Agenda"}, &service{}).OpenAPI()
}

const exampleID = "019b5a60-3f1c-7d2a-8a51-0c9f6e2b7d14"

func newOps(env *app.Env, svc *service) *ops.Registry {
	r := ops.New(env, func() time.Time { return svc.now() }, func(ctx context.Context, owner string) error { return svc.store.ensureUser(ctx, owner) })
	o := &operations{svc}
	addOp(r, ops.Op[ops.Empty, todayOut]{ID: "today.get", Title: "Ver los próximos días", Kind: ops.Query, Live: true,
		Doc: "Hoy y los 13 días siguientes (eventos, cumpleaños y lo que se repite), las tareas pendientes y los envíos en camino", Handle: o.today})
	addOp(r, ops.Op[monthIn, monthOut]{ID: "month.get", Title: "Ver un mes", Kind: ops.Query, Live: true,
		Doc: "Los eventos, los cumpleaños y lo que se repite de un mes, día a día", Example: monthIn{"2026-01"}, Handle: o.month})
	addOp(r, ops.Op[eventCreateIn, eventOut]{ID: "event.create", Title: "Crear un evento", Kind: ops.Command,
		Doc:     "Crea un evento en su primer calendario, con el aviso de sus ajustes",
		Example: eventCreateIn{Title: "Dentista de ejemplo", Day: "2026-01-15", Start: "17:00", End: "17:45", Place: "Calle de Ejemplo 3"}, Handle: o.eventCreate})
	addOp(r, ops.Op[eventUpdateIn, eventOut]{ID: "event.update", Title: "Cambiar un evento", Kind: ops.Command,
		Doc:     "Cambia un evento que no se repite. Va entero, salvo las notas: si faltan, se quedan como están. Los avisos se conservan",
		Example: eventUpdateIn{ID: exampleID, Title: "Dentista de ejemplo", Day: "2026-01-16", Start: "09:00", End: "09:45", Notes: new("Llevar la radiografía")}, Handle: o.eventUpdate})
	addOp(r, ops.Op[eventDeleteIn, ops.Empty]{ID: "event.delete", Title: "Borrar un evento", Kind: ops.Destructive,
		Doc: "Borra un evento que no se repite. Que ya no esté no es un error", Example: eventDeleteIn{ID: exampleID}, Handle: o.eventDelete})
	addOp(r, ops.Op[taskCreateIn, taskOut]{ID: "task.create", Title: "Crear una tarea", Kind: ops.Command,
		Doc: "Crea una tarea", Example: taskCreateIn{"Llamar al taller de ejemplo", "2026-01-15", "10:00", "Preguntar por las ruedas"}, Handle: o.taskCreate})
	addOp(r, ops.Op[taskUpdateIn, taskOut]{ID: "task.update", Title: "Cambiar una tarea", Kind: ops.Command,
		Doc:     "Cambia una tarea. Va entera, salvo las notas: si faltan, se quedan como están. El lugar y los avisos se conservan",
		Example: taskUpdateIn{ID: exampleID, Title: "Llamar al otro taller", Day: "2026-01-16", Notes: new("Por la mañana")}, Handle: o.taskUpdate})
	addOp(r, ops.Op[taskMoveIn, taskOut]{ID: "task.move", Title: "Posponer una tarea", Kind: ops.Command,
		Doc: "Pone otro vencimiento a una tarea, y no toca nada más", Example: taskMoveIn{exampleID, "2026-01-17", "09:30"}, Handle: o.taskMove})
	addOp(r, ops.Op[taskDoneIn, taskDoneOut]{ID: "task.done", Title: "Dar por hecha una tarea", Kind: ops.Command,
		Doc:     "Marca una tarea como hecha, o la reabre. Repetirlo no cambia nada, y que ya no esté no es un error",
		Example: taskDoneIn{exampleID, true, time.Date(2026, 1, 15, 10, 5, 0, 0, time.UTC)}, Handle: o.taskDone})
	addOp(r, ops.Op[taskDeleteIn, ops.Empty]{ID: "task.delete", Title: "Quitar una tarea", Kind: ops.Destructive,
		Doc: "Borra una tarea. Que ya no esté no es un error", Example: taskDeleteIn{ID: exampleID}, Handle: o.taskDelete})
	return r
}

// addOp es ops.Add con los errores de aquí (errores.go), como addTool.
func addOp[In, Out any](r *ops.Registry, op ops.Op[In, Out]) {
	do := op.Handle
	op.Handle = func(ctx context.Context, c *ops.Call, in In) (Out, error) {
		out, err := do(ctx, c, in)
		return out, opError(err)
	}
	ops.Add(r, op)
}

func opError(err error) error {
	var ue *userError
	switch {
	case err == nil || app.IsBad(err) || errors.Is(err, app.ErrNotFound):
		return err
	case errors.Is(err, errNotFound):
		return app.ErrNotFound
	case errors.Is(err, errConflict):
		return ops.Conflict("Ha cambiado mientras tanto.", nil)
	case errors.As(err, &ue):
		return app.Bad(ue.msg)
	}
	return quietError{err}
}

// quietError deja que el motor sepa qué error es, y en el registro solo dice su clase.
type quietError struct{ error }

func (e quietError) Error() string { return errKind(e.error) }
func (e quietError) Unwrap() error { return e.error }

// in es el servicio dentro de la transacción de la llamada: solo lo que hace falta aquí, sin
// correo ni red.
func (o *operations) in(c *ops.Call) *service {
	return &service{store: store{c.Tx, o.svc.store.box}, log: o.svc.log, now: func() time.Time { return c.Now }}
}

// ---- Ver ----

func (o *operations) today(ctx context.Context, c *ops.Call, _ ops.Empty) (out todayOut, err error) {
	s := o.in(c)
	today := dayStart(c.Now)
	out = todayOut{Day: today.Format(time.DateOnly), Tasks: []taskDTO{}, Shipments: []shipmentDTO{}}
	if out.Days, err = s.days(ctx, c.Owner(), today, today.AddDate(0, 0, aheadDays)); err != nil {
		return out, err
	}
	tasks, err := s.tasks(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	for _, t := range tasks {
		switch {
		case t.Series: // va en days
		case len(out.Tasks) == maxTasks:
			out.MoreTasks++
		default:
			out.Tasks = append(out.Tasks, taskOf(t))
		}
	}
	ships, err := s.shipments(ctx, c.Owner(), false)
	for _, v := range ships {
		out.Shipments = append(out.Shipments, shipmentDTO{v.Merchant, v.Carrier, stateNames[v.Status], v.Expected, v.Link})
	}
	return out, err
}

func (o *operations) month(ctx context.Context, c *ops.Call, in monthIn) (out monthOut, err error) {
	first, err := time.ParseInLocation("2006-01", in.Month, madrid)
	if err != nil || first.Year() < 1970 || first.Year() > 2100 { // una serie sin fin se recorre desde el principio
		return out, ops.Invalid("month", "El mes va como AAAA-MM.")
	}
	out.Month = in.Month
	out.Days, err = o.in(c).days(ctx, c.Owner(), first, first.AddDate(0, 1, 0))
	return out, err
}

// days son los días de from a to (sin incluirlo), con lo suyo.
func (s *service) days(ctx context.Context, owner string, from, to time.Time) ([]dayDTO, error) {
	items, err := s.agenda(ctx, owner, from, to)
	if err != nil {
		return nil, err
	}
	bdays, err := s.birthdays(ctx, owner, from, to)
	if err != nil {
		return nil, err
	}
	out := []dayDTO{}
	for _, day := range byDay(items, from, to, s.now()) {
		d := dayDTO{Day: day.Date, Birthdays: []birthdayDTO{}, Entries: []entryDTO{}}
		for _, b := range bdays {
			if b.Day == d.Day {
				d.Birthdays = append(d.Birthdays, birthdayDTO{b.Name, b.Age})
			}
		}
		for _, e := range day.Items {
			// Uno de todo el día que se repite dura 24 horas: el día que tiene 23 se cuela en el siguiente.
			if x := entryOf(e); (x.Kind == "event" || e.Series) && max(x.Day, x.LastDay) >= d.Day {
				d.Entries = append(d.Entries, x)
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// ---- Escribir ----

func (o *operations) eventCreate(ctx context.Context, c *ops.Call, in eventCreateIn) (out eventOut, err error) {
	if cleanText(in.Title) == "" {
		return out, errNoTitle()
	}
	start, end, allDay, err := eventTimes(in.Day, in.LastDay, in.Start, in.End)
	if err != nil {
		return out, err
	}
	ev := eventInput{Title: &in.Title, Location: &in.Place, Notes: &in.Notes, Start: &start, End: &end, AllDay: &allDay}
	if in.Start != "" && in.End == "" {
		ev.End = nil // una hora
	}
	e, err := o.in(c).create(ctx, c.Owner(), "", ical.CompEvent, ev)
	if err != nil {
		return out, err
	}
	return eventOut{entryOf(e)}, nil
}

// eventTimes es de cuándo a cuándo va un evento, con lo que da entryOf o se escribe en una hoja.
// El de todo el día acaba al empezar el siguiente; sin end, no dura nada.
func eventTimes(day, lastDay, startHM, endHM string) (start, end time.Time, allDay bool, err error) {
	if start, allDay, err = parseDay(day, "start", startHM); err != nil {
		return
	}
	last := dayStart(start)
	if lastDay != "" {
		if last, err = time.ParseInLocation(time.DateOnly, lastDay, madrid); err != nil {
			return start, end, allDay, ops.Invalid("last_day", "La fecha va como AAAA-MM-DD.")
		}
		if !inYears(last) {
			return start, end, allDay, ops.Invalid("last_day", badYear)
		}
	}
	switch {
	case last.Before(dayStart(start)):
		err = ops.Invalid("last_day", "Acaba antes de empezar.")
	case allDay && endHM != "":
		err = ops.Invalid("start", "Falta la hora a la que empieza.")
	case allDay:
		end = last.AddDate(0, 0, 1)
	case endHM == "" && lastDay != "":
		err = ops.Invalid("end", "Falta la hora a la que acaba.")
	case endHM == "":
		end = start
	default:
		if end, _, err = parseDay(last.Format(time.DateOnly), "end", endHM); err != nil {
			return
		}
		// A las 00:00 es del día siguiente al último; sin último día, lo que no va detrás también.
		if end.Equal(dayStart(end)) || lastDay == "" && !end.After(start) {
			end = end.AddDate(0, 0, 1)
		}
		if !end.After(start) {
			err = ops.Invalid("end", "Acaba antes de empezar.")
		}
	}
	return start, end, allDay, err
}

// event es el evento que se va a tocar. El de Papeles, no: se cambia allí. El que se repite,
// tampoco: se cambiaría la serie entera. Ni el que son varios días sueltos de la serie de otro:
// van en un solo objeto, y aquí se ve uno.
func (o *operations) event(ctx context.Context, c *ops.Call, s *service, id string) (entry, error) {
	obj, err := s.store.object(ctx, `c.owner = $1 AND o.api_id = $2 AND o.comp = 'VEVENT'`, c.Owner(), id)
	if err != nil {
		return entry{}, err
	}
	if obj.source() != "" {
		return entry{}, ops.Invalid("id", errPapeles.Error())
	}
	cal, err := decodeCal(obj.Data)
	if err != nil {
		return entry{}, err
	}
	if len(cal.Events()) > 1 {
		return entry{}, errRepeats()
	}
	e, err := s.entry(ctx, c.Owner(), obj.ID)
	if err == nil && e.Series {
		err = errRepeats()
	}
	return e, err
}

func errRepeats() error { return ops.Invalid("id", "Este evento se repite: se cambia en la web.") }

// oneText es el texto de un campo de una línea: el del móvil no trae los saltos que hubiera.
func oneText(s string) string { return strings.Join(strings.Fields(s), " ") }

func (o *operations) eventUpdate(ctx context.Context, c *ops.Call, in eventUpdateIn) (out eventOut, err error) {
	s := o.in(c)
	cur, err := o.event(ctx, c, s, in.ID)
	if err != nil {
		return out, err
	}
	now := entryOf(cur)
	if err := in.Check(now.Rev, now); err != nil {
		return out, err
	}
	if cleanText(in.Title) == "" {
		return out, errNoTitle()
	}
	// Solo lo que cambia, como en la web (onlyChanges).
	var ev eventInput
	if oneText(in.Title) != oneText(now.Title) {
		ev.Title = &in.Title
	}
	if oneText(in.Place) != oneText(now.Place) {
		ev.Location = &in.Place
	}
	if in.Notes != nil && cleanText(*in.Notes) != now.Notes { // las cortadas que vuelven igual no borran el resto
		ev.Notes = in.Notes
	}
	// Las mismas fechas no se miran: a uno del móvil con un año imposible se le cambia lo demás.
	allDay, wasAllDay := in.Start == "", now.Start == ""
	if [4]string{in.Day, in.LastDay, in.Start, in.End} != [4]string{now.Day, now.LastDay, now.Start, now.End} {
		start, end, _, err := eventTimes(in.Day, in.LastDay, in.Start, in.End)
		if err != nil {
			return out, err
		}
		was, wasEnd, _, err := eventTimes(now.Day, now.LastDay, now.Start, now.End)
		if err != nil || !start.Equal(was) || !end.Equal(wasEnd) || allDay != wasAllDay {
			ev.Start, ev.End, ev.AllDay = &start, &end, &allDay
		}
	}
	if allDay != wasAllDay { // el aviso de los ajustes va con la hora: sin ella, sonaría de noche
		p, _ := s.store.prefs(ctx, c.Owner())
		switch {
		case !allDay && p.DefaultMin > 0 && len(cur.Alarms)+len(cur.Others) == 0:
			ev.Alarms = &[]int{p.DefaultMin}
		case allDay && slices.Equal(cur.Alarms, []int{p.DefaultMin}):
			ev.Alarms = &[]int{}
		}
	}
	if ev != (eventInput{}) {
		if cur, err = s.update(ctx, c.Owner(), cur.ID, ev); err != nil {
			return out, err
		}
	}
	return eventOut{entryOf(cur)}, nil
}

func (o *operations) eventDelete(ctx context.Context, c *ops.Call, in eventDeleteIn) (out ops.Empty, err error) {
	s := o.in(c)
	cur, err := o.event(ctx, c, s, in.ID)
	if errors.Is(err, errNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	now := entryOf(cur)
	if err := in.Check(now.Rev, now); err != nil {
		return out, err
	}
	_, err = s.remove(ctx, c.Owner(), cur.ID)
	return out, err
}

func errNoTitle() error { return ops.Invalid("title", "Falta el título.") }

// parseDay lee un día y, si la hay, una hora, que llega en el campo field.
func parseDay(day, field, hm string) (at time.Time, allDay bool, err error) {
	if day == "" {
		return at, false, ops.Invalid("day", "Falta el día.")
	}
	if at, err = time.ParseInLocation(time.DateOnly, day, madrid); err != nil {
		return at, false, ops.Invalid("day", "La fecha va como AAAA-MM-DD.")
	}
	if !inYears(at) {
		return at, false, ops.Invalid("day", badYear)
	}
	if hm == "" {
		return at, true, nil
	}
	if at, err = time.ParseInLocation("2006-01-02 15:04", day+" "+hm, madrid); err != nil {
		return at, false, ops.Invalid(field, "La hora va como HH:MM.")
	}
	return at, false, nil
}

// dueInput pone el vencimiento en in, si no es el que la tarea ya tiene. Al darle una hora, avisa
// a esa hora, salvo que ya tenga otro aviso; al quitársela, ese aviso se va, que si no sonaría a
// medianoche.
func dueInput(in *eventInput, cur entry, day, hm string) error {
	if now := taskOf(cur); now.Day == day && now.Time == hm {
		return nil
	}
	if hm == "" && cur.Start != nil && !cur.AllDay && slices.Equal(cur.Alarms, []int{0}) {
		in.Alarms = &[]int{}
	}
	if day == "" && hm == "" {
		in.NoDue, in.NoStart = true, true
		return nil
	}
	due, allDay, err := parseDay(day, "time", hm)
	if err != nil {
		return err
	}
	in.Due, in.AllDay = &due, &allDay
	if !allDay && (cur.Start == nil || cur.AllDay) && len(cur.Alarms)+len(cur.Others) == 0 {
		in.Alarms = &[]int{0}
	}
	return nil
}

func (o *operations) taskCreate(ctx context.Context, c *ops.Call, in taskCreateIn) (out taskOut, err error) {
	if cleanText(in.Title) == "" {
		return out, errNoTitle()
	}
	ev := eventInput{Title: &in.Title, Notes: &in.Notes}
	if err := dueInput(&ev, entry{}, in.Day, in.Time); err != nil {
		return out, err
	}
	e, err := o.in(c).create(ctx, c.Owner(), "", ical.CompToDo, ev)
	if err != nil {
		return out, err
	}
	return taskOut{taskOf(e)}, nil
}

// task es la tarea que se va a tocar. La que se repite, no: se cambiaría la serie entera.
func (o *operations) task(ctx context.Context, c *ops.Call, s *service, id string) (entry, error) {
	n, err := s.store.taskID(ctx, c.Owner(), id)
	if err != nil {
		return entry{}, err
	}
	e, err := s.entry(ctx, c.Owner(), n)
	if err == nil && e.Series {
		err = ops.Invalid("id", "Esta tarea se repite: se cambia en la web.")
	}
	return e, err
}

// change guarda en una tarea lo que traiga ev; si no trae nada, no la toca.
func (o *operations) change(ctx context.Context, c *ops.Call, s *service, cur entry, ev eventInput) (out taskOut, err error) {
	if ev != (eventInput{}) {
		cur, err = s.update(ctx, c.Owner(), cur.ID, ev)
	}
	return taskOut{taskOf(cur)}, err
}

func (o *operations) taskUpdate(ctx context.Context, c *ops.Call, in taskUpdateIn) (out taskOut, err error) {
	s := o.in(c)
	cur, err := o.task(ctx, c, s, in.ID)
	if err != nil {
		return out, err
	}
	now := taskOf(cur)
	if err := in.Check(now.Rev, now); err != nil {
		return out, err
	}
	if cleanText(in.Title) == "" {
		return out, errNoTitle()
	}
	// Solo lo que cambia, como en la web (onlyChanges): lo demás se queda como lo mandó el móvil.
	var ev eventInput
	if cleanText(in.Title) != now.Title { // el teclado deja un espacio al final, y no es un cambio
		ev.Title = &in.Title
	}
	if in.Notes != nil && cleanText(*in.Notes) != now.Notes { // las cortadas que vuelven igual no borran el resto
		ev.Notes = in.Notes
	}
	if err := dueInput(&ev, cur, in.Day, in.Time); err != nil {
		return out, err
	}
	return o.change(ctx, c, s, cur, ev)
}

func (o *operations) taskMove(ctx context.Context, c *ops.Call, in taskMoveIn) (out taskOut, err error) {
	s := o.in(c)
	cur, err := o.task(ctx, c, s, in.ID)
	if err != nil {
		return out, err
	}
	if in.Day == "" {
		return out, ops.Invalid("day", "Falta el día.")
	}
	var ev eventInput
	if err := dueInput(&ev, cur, in.Day, in.Time); err != nil {
		return out, err
	}
	return o.change(ctx, c, s, cur, ev)
}

func (o *operations) taskDone(ctx context.Context, c *ops.Call, in taskDoneIn) (out taskDoneOut, err error) {
	s := o.in(c)
	cur, err := o.task(ctx, c, s, in.ID)
	if errors.Is(err, errNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	at := in.At
	if at.IsZero() || at.After(c.Now) {
		at = c.Now
	}
	if oldest := c.Now.Add(-lateDone); at.Before(oldest) {
		at = oldest
	}
	if err := s.setDone(ctx, c.Owner(), cur.ID, in.Done, at); err != nil {
		return out, err
	}
	if cur, err = s.entry(ctx, c.Owner(), cur.ID); err != nil {
		return out, err
	}
	out.Task = new(taskOf(cur))
	return out, nil
}

func (o *operations) taskDelete(ctx context.Context, c *ops.Call, in taskDeleteIn) (out ops.Empty, err error) {
	s := o.in(c)
	cur, err := o.task(ctx, c, s, in.ID)
	if errors.Is(err, errNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	now := taskOf(cur)
	if err := in.Check(now.Rev, now); err != nil {
		return out, err
	}
	_, err = s.remove(ctx, c.Owner(), cur.ID)
	return out, err
}
