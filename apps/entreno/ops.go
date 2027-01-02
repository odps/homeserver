package entreno

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/ops"
)

// Lo que usa la app del móvil (platform/ops): lo que toca hoy, el modo gimnasio y los ejercicios
// que hay, también sin cobertura. Apunta lo que hace la persona y lo manda cuando puede, quizá días después. Sin
// tools: el asistente tiene las suyas (mcp.go).
//
// El id de una serie lo pone quien la apunta, como en el modo gimnasio de la web: mandarla
// otra vez la deja como se dice, y así corregir es la misma operación que apuntar.

const maxLate = 30 // días que puede tardar en llegar lo hecho sin cobertura

type (
	amountDTO struct {
		Reps    int     `json:"reps,omitzero"`
		Seconds int     `json:"seconds,omitzero"`
		Meters  float64 `json:"meters,omitzero"`
		Kg      float64 `json:"kg,omitzero"`
		RIR     *int    `json:"rir,omitempty" jsonschema:"repeticiones en reserva, de 0 a 10; falta si no se apuntó"`
	}
	setDTO struct {
		ID string `json:"id" jsonschema:"lo pone quien la apunta: de 8 a 32 letras de 0-9a-f"`
		amountDTO
		Type *string `json:"type,omitempty" jsonschema:"work, cuenta; ramp, es de aproximación y no cuenta. Falta si no se ha dicho. Al corregir: sin él, se queda el que tuviera; vacío, se quita"`
	}
	lastDTO struct {
		Day     string `json:"day"`
		Summary string `json:"summary" jsonschema:"«3×10 · 50 kg · RIR 2»"`
	}
	planDTO struct {
		Exercise string    `json:"exercise" jsonschema:"su clave, la que se manda al apuntar"`
		Name     string    `json:"name"`
		Kind     string    `json:"kind" jsonschema:"reps, time (seconds) o distance (meters)"`
		Sets     int       `json:"sets" jsonschema:"cuántas tocan"`
		Target   amountDTO `json:"target" jsonschema:"lo propuesto para cada una"`
		Goal     string    `json:"goal" jsonschema:"lo mismo, escrito: «4×6 · 20 kg · RIR 2»"`
		Advice   string    `json:"advice" jsonschema:"por qué"`
		Stalled  bool      `json:"stalled" jsonschema:"no progresa: lo propuesto baja la carga o las series"`
		RestS    int       `json:"rest_s" jsonschema:"descanso entre series, en segundos"`
		Note     string    `json:"note,omitempty" jsonschema:"la de la rutina"`
		Last     *lastDTO  `json:"last,omitempty" jsonschema:"la última vez antes de hoy; falta si es la primera"`
		Ramp     []rampSet `json:"ramp,omitempty" jsonschema:"series de aproximación, antes de la primera y de menos a más; no se apuntan ni cuentan"`
		Group    string    `json:"group,omitempty" jsonschema:"los de la rutina que tienen el mismo se hacen alternando: una serie de cada uno, con su descanso"`
		EachSide bool      `json:"each_side,omitzero" jsonschema:"lo de target es de cada lado"`
		Pain     string    `json:"pain,omitempty" jsonschema:"la molestia apuntada hace poco en lo que carga, para recordarla al llegar a él"`
	}
	routineDTO struct {
		ID      string     `json:"id"`
		Name    string     `json:"name"`
		Days    []int      `json:"days" jsonschema:"0 domingo … 6 sábado; vacío, sin día fijo"`
		Minutes int        `json:"minutes,omitzero" jsonschema:"lo que dura, si la persona lo ha dicho"`
		Warmup  []warmStep `json:"warmup,omitempty" jsonschema:"el calentamiento, en orden; no se apunta ni cuenta. Falta si no lleva"`
		Items   []planDTO  `json:"items"`

		InPlan   bool       `json:"in_plan,omitzero" jsonschema:"es una sesión de plan"`
		Optional bool       `json:"optional,omitzero" jsonschema:"si no se hace, no retrasa a las demás"`
		Mobility []warmStep `json:"mobility,omitempty" jsonschema:"al acabar, en orden; no se apunta ni cuenta"`
	}
	followDTO struct {
		Name   string `json:"name"`
		Week   int    `json:"week" jsonschema:"la de day: 1 también antes de empezar, y la última si se ha acabado"`
		Weeks  int    `json:"weeks"`
		Phase  string `json:"phase,omitempty"`
		Starts string `json:"starts"`
		State  string `json:"state" jsonschema:"waiting (aún no ha empezado), running o done"`
	}

	dayDTO struct {
		Day       string `json:"day"`
		RoutineID string `json:"routine_id,omitempty" jsonschema:"la que toca; falta si no toca ninguna, y hoy también si no es día del plan o aún no ha empezado"`
	}
	exerciseDTO struct {
		Exercise string   `json:"exercise"`
		Name     string   `json:"name"`
		Kind     string   `json:"kind" jsonschema:"reps, time o distance"`
		PerSide  bool     `json:"per_side" jsonschema:"la carga es de cada lado"`
		Sets     []setDTO `json:"sets"`
	}
	sessionDTO struct {
		Day        string        `json:"day"`
		StartedAt  string        `json:"started_at"`
		FinishedAt string        `json:"finished_at,omitempty"`
		Exercises  []exerciseDTO `json:"exercises" jsonschema:"en su orden; el mismo puede salir dos veces"`
	}
	weightDTO struct {
		Day         string   `json:"day"`
		Kg          float64  `json:"kg"`
		Avg7        float64  `json:"avg7,omitzero" jsonschema:"media de los 7 días hasta hoy; falta si no hay ninguno"`
		WeekChange  *float64 `json:"week_change,omitempty" jsonschema:"esa media frente a la de la semana anterior"`
		MonthChange *float64 `json:"month_change,omitempty" jsonschema:"y frente a la de hace cuatro"`
	}
	getOut struct {
		Day      string       `json:"day"`
		Week     []dayDTO     `json:"week" jsonschema:"7 días desde day"`
		Routines []routineDTO `json:"routines" jsonschema:"con lo propuesto para hoy, las del plan primero y en su orden; las suyas que esta semana no tocan, no salen"`
		Session  *sessionDTO  `json:"session,omitempty" jsonschema:"lo apuntado en day; falta si no hay nada"`
		Weight   *weightDTO   `json:"weight,omitempty" jsonschema:"el último de los 60 días anteriores"`
		Plan     *followDTO   `json:"plan,omitempty" jsonschema:"el plan en marcha; falta si no se sigue ninguno"`
		Notes    []notice     `json:"notes_for_you,omitempty" jsonschema:"avisos, 3 como mucho"`
	}
	saveSetIn struct {
		Exercise string `json:"exercise"`
		At       string `json:"at" jsonschema:"cuándo se hizo, RFC 3339: decide el día. Si es futuro o de hace más de 30 días, cuenta el límite. Al corregir no la mueve"`
		Set      setDTO `json:"set" jsonschema:"entera: lo que no se manda, se vacía"`
	}
	saveSetOut struct {
		Day string `json:"day" jsonschema:"el de la sesión en la que está"`
		Set setDTO `json:"set"`
	}
	deleteSetIn struct {
		SetID string `json:"set_id"`
	}
	finishIn struct {
		Day string `json:"day" jsonschema:"AAAA-MM-DD, el de la sesión"`
		At  string `json:"at" jsonschema:"cuándo se terminó, RFC 3339; fuera de sitio, cuenta el límite"`
	}
	finishOut struct {
		Session *sessionDTO `json:"session,omitempty" jsonschema:"falta si ese día no hay nada apuntado"`
	}
	saveWeightIn struct {
		Day string  `json:"day" jsonschema:"AAAA-MM-DD; si es futuro o de hace más de 30 días, cuenta el límite"`
		Kg  float64 `json:"kg" jsonschema:"de 20 a 400"`
	}
	saveWeightOut struct {
		Weight *weightDTO `json:"weight" jsonschema:"el último, que puede ser de otro día"`
	}
	knownDTO struct {
		Exercise string     `json:"exercise" jsonschema:"su clave, la que se manda al apuntar"`
		Name     string     `json:"name"`
		Kind     string     `json:"kind" jsonschema:"reps, time (seconds) o distance (meters)"`
		About    string     `json:"about,omitempty" jsonschema:"«Pecho · barra»"`
		Aliases  []string   `json:"aliases,omitempty" jsonschema:"otros nombres, para buscarlo"`
		Start    *amountDTO `json:"start,omitempty" jsonschema:"una serie de la última vez, para empezar por ahí"`
		Last     *lastDTO   `json:"last,omitempty" jsonschema:"la última vez antes de hoy; falta si es la primera"`
	}
	exercisesOut struct {
		Exercises []knownDTO `json:"exercises" jsonschema:"todos: los del catálogo y los de la persona"`
	}
	weekDTO struct {
		Start    string `json:"start" jsonschema:"el lunes"`
		Sessions int    `json:"sessions"`
	}
	recordDTO struct {
		Exercise string  `json:"exercise"`
		Name     string  `json:"name"`
		Day      string  `json:"day"`
		Kg       float64 `json:"kg" jsonschema:"máximo estimado a una repetición"`
		PrevKg   float64 `json:"prev_kg" jsonschema:"el mejor hasta entonces"`
	}
	progressOut struct {
		Weeks   []weekDTO   `json:"weeks" jsonschema:"12, de la más antigua a esta"`
		Records []recordDTO `json:"records" jsonschema:"los de los últimos 28 días, 8 como mucho"`
	}
)

type operations struct{ svc *service }

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "entreno", Title: "Entreno"}, &service{}).OpenAPI()
}

func newOps(env *app.Env, svc *service) *ops.Registry {
	r := ops.New(env, func() time.Time { return svc.now() }, nil) // svc.now, y no su valor: un test para el reloj
	o := &operations{svc}
	set := setDTO{"019b5a603f1c7d2a8a510c9f6e2b7d14", amountDTO{Reps: 8, Kg: 62.5, RIR: new(2)}, new("work")}
	ops.Add(r, ops.Op[ops.Empty, getOut]{ID: "today.get", Title: "Ver lo que toca hoy", Kind: ops.Query,
		Doc: "La rutina de hoy y las demás, con lo de la última vez y lo propuesto; lo apuntado hoy y el último peso", Handle: o.today})
	ops.Add(r, ops.Op[saveSetIn, saveSetOut]{ID: "set.save", Title: "Apuntar o corregir una serie", Kind: ops.Command,
		Doc:     "Deja así la serie con ese id: si no está, la apunta en la sesión de su día",
		Example: saveSetIn{"bench_press", "2026-11-03T19:30:00+01:00", set}, Handle: o.saveSet})
	ops.Add(r, ops.Op[deleteSetIn, ops.Empty]{ID: "set.delete", Title: "Quitar una serie", Kind: ops.Destructive,
		Doc: "Quita una serie. Si ya no está, no pasa nada", Example: deleteSetIn{set.ID}, Handle: o.deleteSet})
	ops.Add(r, ops.Op[finishIn, finishOut]{ID: "session.finish", Title: "Terminar la sesión", Kind: ops.Command,
		Doc:     "Pone la hora de fin a la sesión de un día. Se puede repetir, y después se puede seguir apuntando",
		Example: finishIn{"2026-11-03", "2026-11-03T20:45:00+01:00"}, Handle: o.finish})
	ops.Add(r, ops.Op[saveWeightIn, saveWeightOut]{ID: "weight.save", Title: "Apuntar el peso", Kind: ops.Command,
		Doc: "Pone el peso de un día, en lugar del que hubiera", Example: saveWeightIn{"2026-11-03", 78.4}, Handle: o.saveWeight})
	ops.Add(r, ops.Op[ops.Empty, exercisesOut]{ID: "exercises.get", Title: "Ver los ejercicios que hay", Kind: ops.Query,
		Doc: "Todos los que se pueden apuntar, con lo de la última vez: para buscarlos sin red", Handle: o.exercises})
	ops.Add(r, ops.Op[ops.Empty, progressOut]{ID: "progress.get", Title: "Ver el progreso", Kind: ops.Query,
		Doc: "Las sesiones de cada semana y los récords recientes", Handle: o.progress})
	return r
}

// in es el servicio dentro de la operación, con su transacción.
func (o *operations) in(c *ops.Call) *service {
	svc := *o.svc
	svc.store = svc.store.in(c)
	return &svc
}

func doneDTO(st setLog) amountDTO { return amountDTO{st.Reps, st.Seconds, st.Meters, st.Kg, st.RIR} }

func (st setLog) dto() setDTO {
	d := setDTO{ID: st.ID, amountDTO: doneDTO(st)}
	switch st.Type {
	case setWork:
		d.Type = new("work")
	case setRamp:
		d.Type = new("ramp")
	}
	return d
}

// loggedKind es cómo se mide lo apuntado. En un ejercicio propio lo dicen sus series: el modo
// gimnasio los trata todos por repeticiones (plan), y lo escrito a mano puede ir en segundos.
func loggedKind(e exerciseLog) string {
	if x, ok := lookup(e.Key); ok {
		return x.Kind
	}
	for _, st := range e.Sets {
		if k := measured(st); k != "reps" {
			return k
		}
	}
	return "reps"
}

func measured(st setLog) string {
	switch {
	case st.Seconds > 0:
		return "time"
	case st.Meters > 0:
		return "distance"
	}
	return "reps"
}

// ---- Leer ----

func (o *operations) today(ctx context.Context, c *ops.Call, _ ops.Empty) (out getOut, err error) {
	svc, owner, now := o.in(c), c.Owner(), c.Now.In(madrid)
	out.Day = fmtes.ISODay(now)
	pr, err := svc.program(ctx, owner, now)
	if err != nil {
		return out, err
	}
	var d due
	if t := pr.turn; t != nil {
		week := min(t.week, t.Weeks)
		out.Plan = &followDTO{t.Name, week, t.Weeks, t.phase(t.week), t.From, t.state}
		if d, err = svc.planDue(ctx, owner, pr, now); err != nil {
			return out, err
		}
	}
	for i := range 7 {
		day := now.AddDate(0, 0, i)
		if pr.turn != nil {
			w := dayDTO{Day: fmtes.ISODay(day)}
			if d.days[i] != nil && (i > 0 || !d.free) {
				w.RoutineID = d.days[i].UID
			}
			out.Week = append(out.Week, w)
			continue
		}
		pick := svc.pickToday
		if i > 0 {
			pick = func(ctx context.Context, owner string, list []routine, day time.Time) (routine, bool, error) {
				return svc.pickOn(ctx, owner, list, day, day.AddDate(0, 0, -1))
			}
		}
		r, _, err := pick(ctx, owner, pr.mine, day)
		if err != nil {
			return out, err
		}
		out.Week = append(out.Week, dayDTO{fmtes.ISODay(day), r.UID})
	}
	hurt, err := svc.recentPains(ctx, owner, now)
	if err != nil {
		return out, err
	}
	for _, r := range pr.all() {
		if len(r.Items) == 0 { // esta semana no toca
			continue
		}
		plan, err := svc.plan(ctx, owner, r, now)
		if err != nil {
			return out, err
		}
		d := routineDTO{ID: r.UID, Name: r.Name, Days: r.Days, Minutes: r.Minutes, Warmup: r.warmup(plan),
			InPlan: pr.inPlan(r), Optional: r.Optional, Mobility: r.mobility()}
		for _, p := range plan {
			it := planDTO{Exercise: p.Key, Name: p.Name, Kind: p.Kind, Sets: p.Sets, Target: doneDTO(p.Target), Goal: p.Goal,
				Advice: p.Advice, Stalled: p.Stalled, RestS: p.RestSec, Note: p.Item.Note, Ramp: p.Ramp,
				Group: p.Group, EachSide: p.Item.EachSide, Pain: painNote(hurt, p.Key, p.Name, now)}
			if p.Last != nil {
				it.Last = &lastDTO{fmtes.ISODay(p.Last.Day), summarize(p.Last.Entry)}
			}
			d.Items = append(d.Items, it)
		}
		out.Routines = append(out.Routines, d)
	}
	if out.Session, err = svc.sessionOf(ctx, owner, now); err != nil {
		return out, err
	}
	if out.Weight, err = svc.weightOf(ctx, owner, now); err != nil {
		return out, err
	}
	out.Notes, err = svc.notices(ctx, owner, now)
	return out, err
}

// sessionOf es lo apuntado un día, o nil. Si hay dos sesiones (una importada), van juntas.
func (s *service) sessionOf(ctx context.Context, owner string, day time.Time) (*sessionDTO, error) {
	list, err := s.store.sessions(ctx, owner, day, day, 0)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	custom, err := s.store.customNames(ctx, owner)
	if err != nil {
		return nil, err
	}
	stamp := func(t time.Time) string { return t.In(madrid).Format(time.RFC3339) }
	slices.Reverse(list) // venía de la más reciente a la más antigua
	out := &sessionDTO{Day: fmtes.ISODay(day), StartedAt: stamp(list[0].Started)}
	for _, x := range list {
		if x.Finished != nil {
			out.FinishedAt = stamp(*x.Finished)
		}
		for _, e := range x.Exercises {
			d := exerciseDTO{Exercise: e.Key, Name: exerciseName(e.Key, e.Name, custom), Kind: loggedKind(e), PerSide: e.sided()}
			e.nameSets()
			for _, st := range e.Sets {
				d.Sets = append(d.Sets, st.dto())
			}
			out.Exercises = append(out.Exercises, d)
		}
	}
	return out, nil
}

// weightOf es el último peso y cómo va, como en la tarjeta del inicio; nil, ninguno en 60 días.
func (s *service) weightOf(ctx context.Context, owner string, now time.Time) (*weightDTO, error) {
	today := dayOf(now)
	logs, err := s.store.bodyLogs(ctx, owner, today.AddDate(0, 0, -60), today)
	if err != nil {
		return nil, err
	}
	t := trend(logs, today)
	if t == nil {
		return nil, nil
	}
	return &weightDTO{fmtes.ISODay(t.LastDay), t.Last, t.Avg7, t.Week, t.Month}, nil
}

// exercises es el catálogo entero, para el móvil. De los de fuera (wger), sin los que se llaman
// igual que otro: en una lista no se distinguen.
func (o *operations) exercises(ctx context.Context, c *ops.Call, _ ops.Empty) (out exercisesOut, err error) {
	svc := o.in(c)
	list, err := svc.store.sessions(ctx, c.Owner(), time.Time{}, dayOf(c.Now).AddDate(0, 0, -1), 0)
	if err != nil {
		return out, err
	}
	custom, err := svc.store.customs(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	last := map[string]done{}
	for _, x := range list { // de la más reciente a la más antigua
		for _, e := range x.Exercises {
			if _, ok := last[e.Key]; !ok && len(e.Sets) > 0 {
				last[e.Key] = done{Day: x.Day, Entry: e}
			}
		}
	}
	add := func(d knownDTO) {
		if was, ok := last[d.Exercise]; ok {
			if d.Kind == "reps" { // si se creó por tiempo o distancia, una mal apuntada no lo cambia
				d.Kind = loggedKind(was.Entry)
			}
			d.Last = &lastDTO{fmtes.ISODay(was.Day), summarize(was.Entry)}
			if sets := working(was.Entry); len(sets) > 0 && measured(sets[0]) == d.Kind {
				st := sets[0]
				st.RIR = nil // cómo de dura será hoy no se sabe
				d.Start = new(doneDTO(st))
			}
		}
		out.Exercises = append(out.Exercises, d)
	}
	names := map[string]bool{}
	for _, e := range allExercises() {
		name := fold(e.Name)
		if _, his := last[e.Key]; names[name] && !his {
			continue
		}
		names[name] = true
		d := knownDTO{Exercise: e.Key, Name: e.Name, Kind: e.Kind}
		for _, a := range e.Aliases {
			if fold(a) != name {
				d.Aliases = append(d.Aliases, a)
			}
		}
		if len(e.Muscles) > 0 {
			d.About = muscleLabel(e.Muscles[0])
		}
		if gear := strings.Replace(e.Equipment, "maquina", "máquina", 1); gear != "otro" {
			d.About = strings.TrimPrefix(d.About+" · "+gear, " · ")
		}
		add(d)
	}
	for _, key := range slices.Sorted(maps.Keys(custom)) {
		add(knownDTO{Exercise: key, Name: custom[key].Name, Kind: cmp.Or(custom[key].Kind, "reps"), About: "Tuyo"})
	}
	return out, nil
}

func (o *operations) progress(ctx context.Context, c *ops.Call, _ ops.Empty) (out progressOut, err error) {
	svc, now := o.in(c), c.Now.In(madrid)
	// Todas las sesiones: los récords comparan con todo lo anterior.
	list, err := svc.store.sessions(ctx, c.Owner(), time.Time{}, now, 0)
	if err != nil {
		return out, err
	}
	custom, err := svc.store.customNames(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	first := mondayOf(now).AddDate(0, 0, -7*(progressWeeks-1))
	for i, n := range gymWeeks(list, first, progressWeeks) {
		out.Weeks = append(out.Weeks, weekDTO{fmtes.ISODay(first.AddDate(0, 0, 7*i)), n})
	}
	for _, r := range recentRecords(list, now, custom) {
		out.Records = append(out.Records, recordDTO{r.Key, r.Name, fmtes.ISODay(r.Day), r.Kg, r.Prev})
	}
	return out, nil
}

// ---- Escribir ----

// timeAt y dayAt leen cuándo se hizo algo. El reloj del móvil puede ir mal, y eso no es motivo
// para perder un entreno: lo que se sale va al límite.
func timeAt(s string, now time.Time) (time.Time, error) {
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return at, ops.Invalid("at", "La hora va como 2026-11-03T19:30:00+01:00.")
	}
	return clampTime(at, now.AddDate(0, 0, -maxLate), now), nil
}

func dayAt(s string, now time.Time) (time.Time, error) {
	day, err := time.ParseInLocation(time.DateOnly, s, madrid)
	if err != nil {
		return day, ops.Invalid("day", "La fecha va como AAAA-MM-DD.")
	}
	today := dayOf(now)
	return clampTime(day, today.AddDate(0, 0, -maxLate), today), nil
}

func clampTime(t, lo, hi time.Time) time.Time {
	if t.Before(lo) {
		return lo
	}
	if t.After(hi) {
		return hi
	}
	return t
}

func (o *operations) saveSet(ctx context.Context, c *ops.Call, in saveSetIn) (out saveSetOut, err error) {
	at, err := timeAt(in.At, c.Now)
	if err != nil {
		return out, err
	}
	if in.Set.ID == "" {
		return out, ops.Invalid("set", "La serie necesita su id.")
	}
	svc, a := o.in(c), in.Set
	st, err := svc.checkSet(ctx, c.Owner(), setInput{Key: in.Exercise, Reps: &a.Reps, Seg: &a.Seconds, M: &a.Meters, Kg: &a.Kg, RIR: a.RIR, ID: a.ID})
	if bad, ok := errors.AsType[setErr](err); ok {
		return out, ops.Invalid("set", string(bad))
	}
	if err != nil {
		return out, err
	}
	if st.sameType = a.Type == nil; !st.sameType {
		i := slices.Index([]string{"", "work", "ramp"}, *a.Type)
		if i < 0 {
			return out, ops.Invalid("set", "El tipo de la serie es work o ramp.")
		}
		st.Type = []string{"", setWork, setRamp}[i]
	}
	day, found, err := svc.store.editSet(ctx, c.Owner(), st.ID, "", &st, c.Now)
	if err == nil && !found {
		day = dayOf(at)
		_, err = svc.logSet(ctx, c.Owner(), in.Exercise, st, at)
	}
	return saveSetOut{fmtes.ISODay(day), st.dto()}, err
}

func (o *operations) deleteSet(ctx context.Context, c *ops.Call, in deleteSetIn) (ops.Empty, error) {
	_, _, err := o.in(c).store.editSet(ctx, c.Owner(), in.SetID, "", nil, c.Now)
	return ops.Empty{}, err
}

func (o *operations) finish(ctx context.Context, c *ops.Call, in finishIn) (out finishOut, err error) {
	day, err := dayAt(in.Day, c.Now)
	if err != nil {
		return out, err
	}
	at, err := timeAt(in.At, c.Now)
	if err != nil {
		return out, err
	}
	svc := o.in(c)
	if err := svc.store.finishDay(ctx, c.Owner(), day, at); err != nil {
		return out, err
	}
	out.Session, err = svc.sessionOf(ctx, c.Owner(), day)
	return out, err
}

func (o *operations) saveWeight(ctx context.Context, c *ops.Call, in saveWeightIn) (out saveWeightOut, err error) {
	day, err := dayAt(in.Day, c.Now)
	if err != nil {
		return out, err
	}
	upd := bodyLog{Kg: &in.Kg}
	if err := upd.check(); err != nil {
		return out, ops.Invalid("kg", sentence(err))
	}
	svc := o.in(c)
	if _, err := svc.store.saveBody(ctx, c.Owner(), day, upd, true); err != nil {
		return out, err
	}
	out.Weight, err = svc.weightOf(ctx, c.Owner(), c.Now)
	return out, err
}
