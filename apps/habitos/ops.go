package habitos

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops), también sin cobertura: apunta lo que hace la
// persona y lo manda cuando puede, quizá horas después. Sin tools: el asistente tiene las
// suyas (mcp.go). Los campos y sus valores van en inglés, como en toda la API.
//
// Sin entidades de changes: la app pide la pantalla entera, y el ETag ya mira las tres tablas.

// screenDays son los días que lleva la pantalla: esta semana y la anterior entera.
const screenDays = 14

type markDTO struct {
	Day    string  `json:"day"`
	Amount float64 `json:"amount" jsonschema:"en los de sí o no, 1"`
}

// habitFields es lo que se escribe de un hábito.
type habitFields struct {
	Name     string  `json:"name"`
	Emoji    string  `json:"emoji,omitempty" jsonschema:"uno solo"`
	Kind     string  `json:"kind" jsonschema:"yes_no (hecho o no) o amount (una cantidad con su objetivo)"`
	Target   float64 `json:"target,omitzero" jsonschema:"en los de amount, lo de cada día: 8, 20"`
	Unit     string  `json:"unit,omitempty" jsonschema:"en los de amount: vasos, min, páginas"`
	Freq     string  `json:"freq" jsonschema:"daily (cada día), weekdays (unos días de la semana) o weekly (unas veces por semana, cualquier día)"`
	Weekdays []int   `json:"weekdays,omitempty" jsonschema:"con freq weekdays: 1 es lunes y 7, domingo"`
	Times    int     `json:"times,omitzero" jsonschema:"con freq weekly: cuántas veces, de 1 a 7"`
	Remind   string  `json:"remind,omitempty" jsonschema:"HH:MM en Madrid; si a esa hora no está hecho, avisa"`
}

type habitDTO struct {
	ID  string `json:"id"`
	Rev int64  `json:"rev"`
	habitFields
	Step      float64   `json:"step,omitzero" jsonschema:"en los de amount, lo que suma el botón rápido"`
	Archived  bool      `json:"archived,omitzero" jsonschema:"ya no sale en la pantalla"`
	Start     string    `json:"start" jsonschema:"desde qué día cuenta"`
	Streak    int       `json:"streak" jsonschema:"la racha de ahora: días, o semanas si freq es weekly. Lo de hoy sin hacer no la corta"`
	Best      int       `json:"best" jsonschema:"la racha mejor"`
	WeekDone  int       `json:"week_done" jsonschema:"los días hechos esta semana, de lunes a hoy"`
	WeekTotal int       `json:"week_total" jsonschema:"los que tocan esta semana"`
	Marks     []markDTO `json:"marks" jsonschema:"lo apuntado en los días de la pantalla, del más antiguo al más nuevo; sin marca, nada"`
}

type entryDTO struct {
	Day        string   `json:"day"`
	Mood       int      `json:"mood,omitzero" jsonschema:"ánimo, de 1 (muy mal) a 5 (muy bien)"`
	Energy     int      `json:"energy,omitzero" jsonschema:"energía, de 1 (agotado) a 5 (a tope)"`
	SleepHours *float64 `json:"sleep_hours,omitempty" jsonschema:"horas dormidas, de 0 a 24"`
	Note       string   `json:"note,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

type (
	todayDTO struct {
		Today   string     `json:"today" jsonschema:"qué día es en Madrid"`
		From    string     `json:"from" jsonschema:"el primer día que lleva la pantalla"`
		Habits  []habitDTO `json:"habits" jsonschema:"los que no están archivados, en el orden en que se crearon"`
		Entries []entryDTO `json:"entries" jsonschema:"el diario de los días de la pantalla que tienen algo, del más antiguo al más nuevo"`
	}
	habitOneOut struct {
		Habit habitDTO `json:"habit"`
	}
	habitUpdateIn struct {
		ID string `json:"id"`
		ops.IfRev
		habitFields
	}
	markSetIn struct {
		HabitID string    `json:"habit_id"`
		Day     string    `json:"day" jsonschema:"AAAA-MM-DD, en Madrid; si es futuro, cuenta hoy"`
		Amount  float64   `json:"amount" jsonschema:"cómo queda ese día, no lo que se suma: 0 la quita; en los de sí o no, 1 es hecho"`
		At      time.Time `json:"at,omitzero" jsonschema:"cuándo se pulsó; sin él, ahora. Si la marca se ha cambiado después, no se toca"`
	}
	markSetOut struct {
		Habit *habitDTO `json:"habit,omitempty" jsonschema:"cómo queda, con su racha; falta si el hábito ya no está"`
	}
	entrySetIn struct {
		Day        string   `json:"day" jsonschema:"AAAA-MM-DD, en Madrid; si es futuro, cuenta hoy"`
		Mood       *int     `json:"mood,omitempty" jsonschema:"de 1 a 5; 0 lo quita"`
		Energy     *int     `json:"energy,omitempty" jsonschema:"de 1 a 5; 0 la quita"`
		SleepHours *float64 `json:"sleep_hours,omitempty" jsonschema:"de 0 a 24; -1 las quita"`
		Note       *string  `json:"note,omitempty" jsonschema:"entera; vacía, la quita"`
		NoteWas    string   `json:"note_was,omitempty" jsonschema:"la nota que había al empezar a escribir. Si entre tanto se ha cambiado en otro sitio, se guardan las dos, una detrás de otra"`
		Tags       []string `json:"tags,omitzero" jsonschema:"todas; ninguna, las quita"`
	}
	entrySetOut struct {
		Entry *entryDTO `json:"entry,omitempty" jsonschema:"cómo queda el día; falta si se ha quedado sin nada"`
	}
)

// Cada valor guardado con el de la API.
var (
	apiKinds = map[string]string{kindYesNo: "yes_no", kindAmount: "amount"}
	apiFreqs = map[string]string{freqDaily: "daily", freqDays: "weekdays", freqWeekly: "weekly"}
)

func stored(names map[string]string, s string) string {
	for k, v := range names {
		if v == s {
			return k
		}
	}
	return "?" // ninguno: checkHabit dice cuáles hay
}

func (f habitFields) input() habitInput {
	in := habitInput{Name: f.Name, Emoji: f.Emoji, Kind: stored(apiKinds, f.Kind), Target: f.Target, Unit: f.Unit,
		Freq: freq{Kind: stored(apiFreqs, f.Freq), Times: f.Times}, Remind: f.Remind}
	for _, d := range f.Weekdays {
		if d == 7 { // guardado, el domingo es el 0
			d = 0
		} else if d < 1 {
			d = -1
		}
		in.Freq.Days = append(in.Freq.Days, d)
	}
	return in
}

// habitView es un hábito con lo que se calcula de sus marcas.
func habitView(h habit, m marks, today time.Time) habitDTO {
	st := statsOf(h, m, today)
	d := habitDTO{ID: h.UID, Rev: h.Rev, Archived: h.Archived, Start: fmtes.ISODay(h.startDay(m)), Streak: st.Current, Best: st.Best,
		WeekDone: st.WeekDone, WeekTotal: st.WeekTotal, Marks: []markDTO{},
		habitFields: habitFields{Name: h.Name, Emoji: h.Emoji, Kind: apiKinds[h.Kind], Unit: h.Unit, Freq: apiFreqs[h.Freq.Kind], Times: h.Freq.Times, Remind: h.Remind}}
	if h.Kind == kindAmount {
		d.Target, d.Step = h.target(), quickStep(h.target())
	}
	for _, wd := range weekOrder {
		if slices.Contains(h.Freq.Days, wd) {
			d.Weekdays = append(d.Weekdays, (wd+6)%7+1)
		}
	}
	for i := range screenDays {
		day := fmtes.ISODay(today.AddDate(0, 0, i-screenDays+1))
		if v := m[day]; v > 0 {
			d.Marks = append(d.Marks, markDTO{day, v})
		}
	}
	return d
}

func entryView(e entry) entryDTO {
	return entryDTO{fmtes.ISODay(e.Day), e.Mood, e.Energy, e.Sleep, e.Note, e.Tags}
}

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "habitos", Title: "Hábitos"}, &service{}).OpenAPI()
}

func newOps(env *app.Env, svc *service) *ops.Registry {
	const id = "019b5a60-3f1c-7d2a-8a51-0c9f6e2b7d14"
	water := habitFields{Name: "Beber agua", Emoji: "💧", Kind: "amount", Target: 8, Unit: "vasos", Freq: "daily", Remind: "18:00"}
	r := ops.New(env, svc.now, nil)
	svc.reg, svc.store.write = r, r.Write
	o := &operations{svc}
	ops.Add(r, ops.Op[ops.Empty, todayDTO]{ID: "today.get", Title: "Ver los hábitos y el diario", Kind: ops.Query,
		Doc: "La pantalla entera: los hábitos con sus rachas, y sus marcas y el diario de los últimos 14 días", Handle: o.today})
	ops.Add(r, ops.Op[habitFields, habitOneOut]{ID: "habit.create", Title: "Crear un hábito", Kind: ops.Command,
		Doc: "Crea un hábito. No puede haber dos con el mismo nombre", Example: water, Handle: o.create})
	ops.Add(r, ops.Op[habitUpdateIn, habitOneOut]{ID: "habit.update", Title: "Cambiar un hábito", Kind: ops.Command,
		Doc: "Cambia un hábito. Va entero: lo que no se manda, se vacía", Example: habitUpdateIn{ID: id, habitFields: water}, Handle: o.update})
	ops.Add(r, ops.Op[markSetIn, markSetOut]{ID: "mark.set", Title: "Marcar un día", Kind: ops.Command,
		Doc:     "Deja así lo hecho un día de un hábito. Si el hábito ya no está, no hace nada",
		Example: markSetIn{id, "2026-01-15", 3, time.Date(2026, 1, 15, 17, 30, 0, 0, time.UTC)}, Handle: o.mark})
	ops.Add(r, ops.Op[entrySetIn, entrySetOut]{ID: "entry.set", Title: "Escribir en el diario", Kind: ops.Command,
		Doc:     "Cambia el diario de un día. Lo que no se manda, se queda como está",
		Example: entrySetIn{Day: "2026-01-15", Mood: new(4), Note: new("Paseo por el río")}, Handle: o.entry})
	return r
}

func (o *operations) today(ctx context.Context, c *ops.Call, _ ops.Empty) (out todayDTO, err error) {
	svc := o.svc.in(c)
	v, err := svc.load(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	from := v.today.AddDate(0, 0, 1-screenDays)
	entries, err := svc.store.entries(ctx, c.Owner(), from, v.today)
	out = todayDTO{fmtes.ISODay(v.today), fmtes.ISODay(from), []habitDTO{}, []entryDTO{}}
	for _, h := range v.active() {
		out.Habits = append(out.Habits, habitView(h, v.m(h), v.today))
	}
	for _, e := range entries {
		out.Entries = append(out.Entries, entryView(e))
	}
	return out, err
}

// habit es un hábito como está ahora.
func (o *operations) habit(ctx context.Context, c *ops.Call, id int64) (d habitDTO, err error) {
	svc := o.svc.in(c)
	h, err := svc.store.habit(ctx, c.Owner(), id)
	if err != nil {
		return d, err
	}
	m, err := svc.store.habitMarks(ctx, c.Owner(), id)
	return habitView(h, m, svc.today()), err
}

func (o *operations) create(ctx context.Context, c *ops.Call, in habitFields) (out habitOneOut, err error) {
	h, err := o.svc.in(c).createHabit(ctx, c.Owner(), in.input())
	if err != nil {
		return out, err
	}
	c.After(func() { o.svc.reminders.Soon(0) })
	out.Habit, err = o.habit(ctx, c, h.ID)
	return out, err
}

func (o *operations) update(ctx context.Context, c *ops.Call, in habitUpdateIn) (out habitOneOut, err error) {
	svc := o.svc.in(c)
	h, err := svc.store.habitByUID(ctx, c.Owner(), in.ID)
	if err != nil {
		return out, err
	}
	if out.Habit, err = o.habit(ctx, c, h.ID); err != nil {
		return out, err
	}
	if err := in.Check(h.Rev, out.Habit); err != nil {
		return out, err
	}
	if _, err := svc.editHabit(ctx, c.Owner(), h.ID, in.input()); err != nil {
		return out, err
	}
	c.After(func() { o.svc.reminders.Soon(0) })
	out.Habit, err = o.habit(ctx, c, h.ID)
	return out, err
}

// dayOf lee el día. El reloj del móvil puede ir adelantado, y eso no es motivo para perder lo
// que se ha apuntado.
func dayOf(svc *service, text string) (time.Time, error) {
	d, err := fmtes.ParseDay(text)
	if err != nil {
		return d, ops.Invalid("day", "La fecha va como AAAA-MM-DD.")
	}
	if today := svc.today(); d.After(today) {
		d = today
	}
	return d, nil
}

// mark puede llegar horas después de pulsarlo: gana lo último que hizo la persona, no lo último
// que llega. De una marca quitada no queda hora, así que ahí sí gana lo que llega.
func (o *operations) mark(ctx context.Context, c *ops.Call, in markSetIn) (out markSetOut, err error) {
	svc := o.svc.in(c)
	day, err := dayOf(svc, in.Day)
	if err != nil {
		return out, err
	}
	h, err := svc.store.habitByUID(ctx, c.Owner(), in.HabitID)
	if errors.Is(err, app.ErrNotFound) {
		return out, nil // lo ha borrado en otro sitio
	} else if err != nil {
		return out, err
	}
	at := in.At
	if first := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, madrid); at.IsZero() || at.After(c.Now) {
		at = c.Now
	} else if at.Before(first) {
		at = first
	}
	last, err := svc.store.markedAt(ctx, c.Owner(), h.ID, day)
	if err != nil {
		return out, err
	}
	if !last.After(at) {
		err = svc.changeAmountAt(ctx, c.Owner(), h, day, "web", at, func(float64) float64 { return in.Amount })
		if err != nil {
			return out, err
		}
	}
	d, err := o.habit(ctx, c, h.ID)
	return markSetOut{&d}, err
}

// joinNotes es la nota que queda al escribir note encima de was cuando la que hay es now. Un
// texto no se pierde porque otro haya llegado antes: si no es la que se vio, van las dos.
func joinNotes(now, was, note string) string {
	note = cleanNote(note)
	if now == "" || now == cleanNote(was) {
		return note
	}
	if note == "" || now == note || strings.HasSuffix(now, "\n\n"+note) { // se quitaba otra, o ya está
		return now
	}
	return now + "\n\n" + note
}

// entry solo cambia lo que se ha tocado: el ánimo que se pulsó sin cobertura no se lleva por
// delante la nota que entre tanto se escribió en otro sitio.
func (o *operations) entry(ctx context.Context, c *ops.Call, in entrySetIn) (out entrySetOut, err error) {
	svc := o.svc.in(c)
	day, err := dayOf(svc, in.Day)
	if err != nil {
		return out, err
	}
	e, _, err := svc.store.entry(ctx, c.Owner(), day)
	if err != nil {
		return out, err
	}
	d := e.entryData
	if in.Mood != nil {
		d.Mood = *in.Mood
	}
	if in.Energy != nil {
		d.Energy = *in.Energy
	}
	if in.SleepHours != nil {
		if d.Sleep = in.SleepHours; *d.Sleep == -1 {
			d.Sleep = nil
		}
	}
	if in.Note != nil {
		d.Note = joinNotes(e.Note, in.NoteWas, *in.Note)
	}
	if in.Tags != nil {
		d.Tags = in.Tags
	}
	d.Origin = "web"
	if err := svc.saveEntry(ctx, c.Owner(), day, d); err != nil {
		return out, err
	}
	e, some, err := svc.store.entry(ctx, c.Owner(), day)
	if some {
		out.Entry = new(entryView(e))
	}
	return out, err
}
