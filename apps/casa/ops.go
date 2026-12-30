package casa

import (
	"context"
	"slices"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops): el día de un vistazo, dar por hecha una tarea y
// apuntar una lectura. Sin tools: el asistente tiene las suyas (mcp.go).

const recentReadings = 60

type (
	hourDTO struct {
		Start  string  `json:"start" jsonschema:"cuándo empieza, con su huso: el día que cambia la hora tiene 23 o 25"`
		EurKWh float64 `json:"eur_kwh" jsonschema:"puede ser cero o negativo"`
		Level  string  `json:"level" jsonschema:"cheap, mid o dear: el tercio del día en que cae"`
	}
	blockDTO struct {
		Start  string  `json:"start"`
		End    string  `json:"end"`
		EurKWh float64 `json:"eur_kwh" jsonschema:"la media"`
	}
	dayDTO struct {
		Day   string     `json:"day"`
		Hours []hourDTO  `json:"hours" jsonschema:"todas las del día, en orden"`
		Best  []blockDTO `json:"best" jsonschema:"el mejor tramo de lo que queda, según avanza el día: el que toca es el primero cuya primera hora no ha acabado. De 3 horas, o de una si ya no quedan 3"`
	}
	// taskDTO no lleva nada que dependa del día: cómo va la tarea lo dice quien la enseña.
	taskDTO struct {
		ID       string `json:"id"`
		Rev      int64  `json:"rev"`
		Name     string `json:"name"`
		Every    int    `json:"every" jsonschema:"cada cuántas unidades"`
		Unit     string `json:"unit" jsonschema:"days, weeks, months o years"`
		Last     string `json:"last,omitempty" jsonschema:"la última vez que se hizo; falta si no se sabe"`
		Due      string `json:"due" jsonschema:"cuándo toca"`
		SoonDays int    `json:"soon_days" jsonschema:"toca pronto si faltan estos días o menos"`
		Note     string `json:"note,omitempty"`
	}
	lastDTO struct {
		Day   string  `json:"day"`
		Value float64 `json:"value"`
	}
	usedDTO struct {
		From   string  `json:"from"`
		To     string  `json:"to"`
		Used   float64 `json:"used"`
		PerDay float64 `json:"per_day"`
	}
	meterDTO struct {
		Meter    string    `json:"meter" jsonschema:"electricity, water o gas"`
		Unit     string    `json:"unit" jsonschema:"kWh o m³"`
		Last     *lastDTO  `json:"last,omitempty" jsonschema:"la última lectura; falta si no hay ninguna"`
		Used     *usedDTO  `json:"used,omitempty" jsonschema:"lo gastado entre las dos últimas que se pueden comparar"`
		Readings []lastDTO `json:"readings" jsonschema:"las 60 últimas, de la más antigua a la más nueva: para preguntar antes de pisar una. Si está, reading.set admite seen"`
	}
	todayOut struct {
		Days   []dayDTO   `json:"days" jsonschema:"los precios de hoy y los de mañana, los que ya estén; si falta alguno, se está pidiendo o aún no ha salido"`
		Tasks  []taskDTO  `json:"tasks" jsonschema:"todas las de mantenimiento, por la fecha en que tocan"`
		Meters []meterDTO `json:"meters" jsonschema:"los tres contadores, tengan lecturas o no"`
	}
	taskDoneIn struct {
		ID  string `json:"id"`
		Day string `json:"day" jsonschema:"AAAA-MM-DD en que se hizo; si es futuro, cuenta como hoy"`
	}
	taskDoneOut struct {
		Task *taskDTO `json:"task,omitempty" jsonschema:"como queda; falta si ya no existe"`
	}
	readingSetIn struct {
		Meter string  `json:"meter" jsonschema:"electricity, water o gas"`
		Day   string  `json:"day" jsonschema:"AAAA-MM-DD en que se leyó; si es futuro, cuenta como hoy"`
		Value float64 `json:"value" jsonschema:"lo que marca el contador, no lo gastado"`
		// Las apps de antes no lo mandan, y siguen sustituyendo.
		Seen *[]float64 `json:"seen,omitempty" jsonschema:"las lecturas de ese día que la persona ha visto y quiere perder, o ninguna: si hay otra, no se toca y es un conflicto. Sin este campo, se sustituye"`
	}
	readingSetOut struct {
		Meter meterDTO `json:"meter"`
	}
)

// names une cada valor guardado con el de la API.
type names map[string]string

func (n names) stored(s string) string {
	for k, v := range n {
		if v == s {
			return k
		}
	}
	return "" // ninguno: quien lo valida dice qué se puede poner
}

var (
	levelNames = names{"barata": "cheap", "media": "mid", "cara": "dear"}
	unitNames  = names{unitDays: "days", unitWeeks: "weeks", unitMonths: "months", unitYears: "years"}
	meterNames = names{meterPower: "electricity", meterWater: "water", meterGas: "gas"}
)

func iso(t time.Time) string { return t.In(madrid).Format(time.RFC3339) }

func dayOf(l *luzDay) dayDTO {
	d := dayDTO{Day: fmtes.ISODay(l.Day)}
	for _, h := range l.Hours {
		d.Hours = append(d.Hours, hourDTO{iso(h.T), r3(h.P), levelNames[level(h.P, l.CheapMax, l.DearMin)]})
	}
	for _, b := range bestFrom(l.Hours) {
		d.Best = append(d.Best, blockDTO{iso(b.Start), iso(b.End), r3(b.Avg)})
	}
	return d
}

func taskOf(t task) taskDTO {
	return taskDTO{ID: t.UID, Rev: t.Rev, Name: t.Name, Every: t.Every, Unit: unitNames[t.Unit], Last: dayValue(t.Last),
		Due: fmtes.ISODay(t.Due), SoonDays: t.soonDays(), Note: t.Note}
}

func meterDTOOf(m meterView) meterDTO {
	d := meterDTO{Meter: meterNames[m.Meter], Unit: m.Unit, Readings: []lastDTO{}}
	for _, r := range m.Readings[max(0, len(m.Readings)-recentReadings):] {
		d.Readings = append(d.Readings, lastDTO{fmtes.ISODay(r.Day), r.Value})
	}
	if r, ok := m.last(); ok {
		d.Last = &lastDTO{fmtes.ISODay(r.Day), r.Value}
	}
	if p, ok := m.lastPeriod(); ok {
		d.Used = &usedDTO{fmtes.ISODay(p.From), fmtes.ISODay(p.To), r3(p.Used), r3(p.PerDay)}
	}
	return d
}

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "casa", Title: "Casa"}, &service{}).OpenAPI()
}

func newOps(env *app.Env, svc *service) *ops.Registry {
	r := ops.New(env, svc.now, nil)
	svc.reg = r
	o := &operations{svc}
	ops.AddEntity(r, "task", func(ctx context.Context, c *ops.Call, ids []string) (map[string]taskDTO, error) {
		list, err := svc.in(c.Tx, c.Now).store.tasks(ctx, c.Owner())
		out := map[string]taskDTO{}
		for _, t := range list {
			if slices.Contains(ids, t.UID) {
				out[t.UID] = taskOf(t)
			}
		}
		return out, err
	})
	// Los precios, las lecturas y los ajustes no salen en changes.
	ops.Add(r, ops.Op[ops.Empty, todayOut]{ID: "today.get", Title: "Ver la casa hoy", Kind: ops.Query, Live: true,
		Doc: "El precio de la luz de hoy y de mañana por horas, con los mejores tramos, las tareas de mantenimiento y los contadores", Handle: o.today})
	ops.Add(r, ops.Op[taskDoneIn, taskDoneOut]{ID: "task.done", Title: "Dar por hecha una tarea", Kind: ops.Command,
		Doc:     "Da por hecha una tarea un día: la próxima se calcula desde ahí. Un día anterior a la última vez solo va a su historial",
		Example: taskDoneIn{"019b5a60-3f1c-7d2a-8a51-0c9f6e2b7d14", "2026-01-15"}, Handle: o.done})
	ops.Add(r, ops.Op[readingSetIn, readingSetOut]{ID: "reading.set", Title: "Apuntar una lectura", Kind: ops.Command,
		Doc:     "Apunta lo que marca un contador un día. Si ya había una lectura de ese día, la sustituye; con seen, solo si es una de esas",
		Example: readingSetIn{Meter: "water", Day: "2026-01-15", Value: 321.5}, Handle: o.reading})
	return r
}

func (o *operations) today(ctx context.Context, c *ops.Call, _ ops.Empty) (out todayOut, err error) {
	// Red Eléctrica no se espera: lo que falte se pide después, y estará la próxima vez.
	c.After(func() { o.svc.fetchMissing() })
	s := o.svc.in(c.Tx, c.Now)
	hoy, tomorrow, err := s.luz(ctx)
	if err != nil {
		return out, err
	}
	out.Days = []dayDTO{}
	for _, l := range []*luzDay{hoy, tomorrow} {
		if l != nil {
			out.Days = append(out.Days, dayOf(l))
		}
	}
	list, err := s.store.tasks(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	out.Tasks = []taskDTO{}
	for _, t := range list {
		out.Tasks = append(out.Tasks, taskOf(t))
	}
	views, _, err := s.meterViews(ctx, c.Owner())
	for _, m := range views {
		out.Meters = append(out.Meters, meterDTOOf(m))
	}
	return out, err
}

// dayIn lee el día en que se hizo algo, que puede llegar mucho después o de un móvil con el
// reloj mal: el que no puede ser se acerca al límite, porque rechazado una vez lo sería siempre.
func dayIn(text string, first, today time.Time) (time.Time, error) {
	d, err := fmtes.ParseDay(text)
	switch {
	case err != nil:
		return d, ops.Invalid("day", "La fecha va como AAAA-MM-DD.")
	case d.Before(first):
		return first, nil
	case d.After(today):
		return today, nil
	}
	return d, nil
}

func (o *operations) done(ctx context.Context, c *ops.Call, in taskDoneIn) (out taskDoneOut, err error) {
	s := o.svc.in(c.Tx, c.Now)
	day, err := dayIn(in.Day, firstDay, fmtes.Day(c.Now))
	if err != nil {
		return out, err
	}
	list, err := s.store.tasks(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(list, func(t task) bool { return t.UID == in.ID })
	if i < 0 {
		return out, nil // la han borrado en otro sitio: ya no hay nada que hacer
	}
	if _, err = s.markDone(ctx, c.Owner(), list[i].ID, day); err != nil {
		return out, err
	}
	t, err := s.store.task(ctx, c.Owner(), list[i].ID) // otra vez, por su rev
	out.Task = new(taskOf(t))
	return out, err
}

func (o *operations) reading(ctx context.Context, c *ops.Call, in readingSetIn) (out readingSetOut, err error) {
	s := o.svc.in(c.Tx, c.Now)
	today := fmtes.Day(c.Now)
	x := readingInput{Meter: meterNames.stored(in.Meter), Value: in.Value}
	if x.Meter == "" {
		return out, ops.Invalid("meter", "Elige el contador: luz, agua o gas.")
	}
	if x.Day, err = dayIn(in.Day, today.AddDate(-keepReadings, 0, 0), today); err != nil {
		return out, err
	}
	// El móvil no enseña la nota: si corrige una lectura que la tiene, se queda.
	was, err := s.store.readings(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	for _, r := range was {
		if r.Meter != x.Meter || !r.Day.Equal(x.Day) {
			continue
		}
		if in.Seen != nil && r.Value != x.Value && !slices.Contains(*in.Seen, r.Value) {
			return out, ops.Conflict("Ya hay otra lectura de ese día.", lastDTO{fmtes.ISODay(r.Day), r.Value})
		}
		x.Note = r.Note
	}
	if _, _, err = s.addReading(ctx, c.Owner(), x); err != nil {
		return out, err
	}
	views, _, err := s.meterViews(ctx, c.Owner())
	for _, m := range views {
		if m.Meter == x.Meter {
			out.Meter = meterDTOOf(m)
		}
	}
	return out, err
}
