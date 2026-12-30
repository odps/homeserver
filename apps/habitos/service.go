package habitos

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/jobs"
	"homeserver/platform/ops"
	"homeserver/platform/seal"
	"homeserver/platform/textx"
)

type service struct {
	store store
	log   *slog.Logger
	now   func() time.Time

	reg       *ops.Registry // lo pone newOps
	tasks     *jobs.Loop
	reminders *jobs.Job
}

func newService(env *app.Env, now func() time.Time) *service {
	s := &service{store: store{db: env.DB, box: env.Box}, log: env.Log, now: now}
	s.reminders = &jobs.Job{Name: "recordatorios", Do: func(ctx context.Context) error {
		n, err := s.remind(ctx)
		if n > 0 {
			s.log.Info("habitos: avisos", "avisos", n)
		}
		return err
	}, Retry: time.Minute, Timeout: 50 * time.Second}
	s.tasks = jobs.New(env.Log, now, s.reminders,
		&jobs.Job{Name: "lo caducado", Do: func(ctx context.Context) error {
			return errors.Join(s.store.purgeNotices(ctx, s.now()), s.reg.Purge(ctx))
		}})
	return s
}

// in es el servicio dentro de una operación: todo va por su transacción, y es siempre la hora
// en que empezó. Los recordatorios no se adelantan ahí, que aún no está guardado: lo hace la
// operación al acabar (c.After).
func (s *service) in(c *ops.Call) *service {
	svc := *s
	svc.reminders = nil
	svc.store = store{db: c.Tx, box: s.store.box}
	svc.now = func() time.Time { return c.Now }
	return &svc
}

func (s *service) today() time.Time { return fmtes.Day(s.now()) }

// Límites de lo que se escribe.
const (
	maxName   = 60
	maxEmoji  = 16 // bytes: un emoji con modificadores
	maxUnit   = 20
	maxTarget = 100000
	maxNote   = 4000
	maxTags   = 10
	maxTag    = 30
	firstYear = 2000
)

// ---- Lo de una persona ----

type view struct {
	habits []habit
	marks  map[int64]marks
	today  time.Time
}

func (s *service) load(ctx context.Context, owner string) (*view, error) {
	v := &view{today: s.today()}
	var err error
	if v.habits, err = s.store.habits(ctx, owner); err != nil {
		return nil, err
	}
	if v.marks, err = s.store.marks(ctx, owner); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *view) m(h habit) marks {
	if m := v.marks[h.ID]; m != nil {
		return m
	}
	return marks{}
}

func (v *view) stats(h habit) habitStats { return statsOf(h, v.m(h), v.today) }

func (v *view) active() []habit {
	return slices.DeleteFunc(slices.Clone(v.habits), func(h habit) bool { return h.Archived })
}

// ---- Crear y editar hábitos ----

// habitInput es lo que llega de la web o de Talia para crear o editar.
type habitInput struct {
	Name, Emoji, Kind string
	Target            float64
	Unit              string
	Freq              freq
	Remind            string
}

// checkHabit valida y deja limpio lo que se va a guardar.
func checkHabit(in habitInput) (habitData, error) {
	d := habitData{Name: textx.Clip(in.Name, maxName), Emoji: strings.TrimSpace(in.Emoji), Kind: in.Kind, Unit: textx.Clip(in.Unit, maxUnit)}
	if d.Name == "" || len(seal.Words(d.Name)) == 0 {
		return d, app.Bad("Ponle un nombre.")
	}
	if len(d.Emoji) > maxEmoji || strings.IndexFunc(d.Emoji, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSpace(r) }) >= 0 {
		return d, app.Bad("El emoji, uno solo y sin letras.")
	}
	switch d.Kind {
	case "", kindYesNo:
		d.Kind, d.Unit = kindYesNo, ""
	case kindAmount:
		d.Target = milesimas(in.Target)
		if d.Target <= 0 || d.Target > maxTarget || math.IsNaN(d.Target) {
			return d, app.Bad("Pon el objetivo de cada día: un número mayor que cero (8 vasos, 20 min…).")
		}
	default:
		return d, app.Bad("El tipo es «sí o no» o «cantidad».")
	}
	f := in.Freq
	switch f.Kind {
	case "", freqDaily:
		d.Freq = freq{Kind: freqDaily}
	case freqDays:
		var days []int
		for _, wd := range f.Days {
			if wd >= 0 && wd <= 6 && !slices.Contains(days, wd) {
				days = append(days, wd)
			}
		}
		sort.Ints(days)
		switch len(days) {
		case 0:
			return d, app.Bad("Elige qué días de la semana.")
		case 7:
			d.Freq = freq{Kind: freqDaily}
		default:
			d.Freq = freq{Kind: freqDays, Days: days}
		}
	case freqWeekly:
		if f.Times < 1 || f.Times > 7 {
			return d, app.Bad("Las veces por semana van de 1 a 7.")
		}
		d.Freq = freq{Kind: freqWeekly, Times: f.Times}
		if f.Times == 7 {
			d.Freq = freq{Kind: freqDaily}
		}
	default:
		return d, app.Bad("La frecuencia es diaria, unos días de la semana o unas veces por semana.")
	}
	if r := strings.TrimSpace(in.Remind); r != "" {
		m, err := parseHour(r)
		if err != nil {
			return d, app.Bad("La hora del recordatorio va como 09:30.")
		}
		d.Remind = hourText(m)
	}
	return d, nil
}

func (s *service) createHabit(ctx context.Context, owner string, in habitInput) (habit, error) {
	d, err := checkHabit(in)
	if err != nil {
		return habit{}, err
	}
	h, err := s.store.addHabit(ctx, owner, d, s.now())
	switch {
	case errors.Is(err, errDuplicate):
		return h, app.Bad("Ya tienes un hábito que se llama así.")
	case errors.Is(err, errFull):
		return h, app.Bad("Has llegado al máximo de hábitos (" + strconv.Itoa(maxHabits) + "). Borra alguno archivado.")
	}
	s.reminders.Soon(0)
	return h, err
}

func (s *service) editHabit(ctx context.Context, owner string, id int64, in habitInput) (habit, error) {
	h, err := s.store.habit(ctx, owner, id)
	if err != nil {
		return h, err
	}
	d, err := checkHabit(in)
	if err != nil {
		return h, err
	}
	h.habitData = d
	err = s.store.updateHabit(ctx, owner, h)
	if errors.Is(err, errDuplicate) {
		return h, app.Bad("Ya tienes un hábito que se llama así.")
	}
	s.reminders.Soon(0)
	return h, err
}

func (s *service) setArchived(ctx context.Context, owner string, id int64, on bool) error {
	err := s.store.setArchived(ctx, owner, id, on)
	s.reminders.Soon(0)
	return err
}

func (s *service) saveSettings(ctx context.Context, owner string, d settingsData) error {
	err := s.store.saveSettings(ctx, owner, d)
	s.reminders.Soon(0)
	return err
}

// findHabit busca un hábito por su nombre (sin tildes ni mayúsculas): el
// exacto, el que empieza así o el que lo contiene. Los archivados solo si
// se nombran enteros.
func findHabit(list []habit, q string) (habit, error) {
	want := strings.Join(seal.Words(q), " ")
	if want == "" {
		return habit{}, app.Bad("Di qué hábito (su nombre).")
	}
	var exact, prefix, partial []habit
	for _, h := range list {
		name := strings.Join(seal.Words(h.Name), " ")
		switch {
		case name == want:
			exact = append(exact, h)
		case h.Archived:
		case strings.HasPrefix(name, want):
			prefix = append(prefix, h)
		case strings.Contains(name, want):
			partial = append(partial, h)
		}
	}
	for _, l := range [][]habit{exact, prefix, partial} {
		switch len(l) {
		case 0:
			continue
		case 1:
			return l[0], nil
		}
		var names []string
		for _, h := range l {
			names = append(names, "«"+h.Name+"»")
		}
		return habit{}, app.Bad("Hay varios que encajan: " + strings.Join(names, ", ") + ". Di cuál.")
	}
	var names []string
	for _, h := range list {
		if !h.Archived {
			names = append(names, "«"+h.Name+"»")
		}
	}
	if len(names) == 0 {
		return habit{}, app.Bad("No hay ningún hábito con ese nombre (aún no tienes ninguno).")
	}
	return habit{}, app.Bad("No hay ningún hábito con ese nombre. Tienes: " + strings.Join(names, ", ") + ".")
}

// ---- Marcar ----

// checkDay valida el día de una marca o del diario: ni futuro ni de antes
// de 2000.
func (s *service) checkDay(d time.Time) error {
	switch {
	case d.After(s.today()):
		return app.Bad("Ese día aún no ha llegado.")
	case d.Year() < firstYear:
		return app.Bad("Esa fecha es demasiado antigua.")
	}
	return nil
}

// setAmount guarda la cantidad hecha un día (0 la quita).
func (s *service) setAmount(ctx context.Context, owner string, h habit, day time.Time, amount float64, origin string) error {
	return s.changeAmount(ctx, owner, h, day, origin, func(float64) float64 { return amount })
}

// changeAmount cambia la cantidad de un día según la que haya (0 la quita).
// Se lee y se guarda sin que nadie se cuele en medio: dos toques seguidos en
// «+1», o la web y Talia a la vez, suman los dos.
func (s *service) changeAmount(ctx context.Context, owner string, h habit, day time.Time, origin string, change func(cur float64) float64) error {
	return s.changeAmountAt(ctx, owner, h, day, origin, s.now(), change)
}

// changeAmountAt, además, dice cuándo se hizo: lo del móvil puede llegar horas después.
func (s *service) changeAmountAt(ctx context.Context, owner string, h habit, day time.Time, origin string, at time.Time, change func(cur float64) float64) error {
	if err := s.checkDay(day); err != nil {
		return err
	}
	return s.store.changeMark(ctx, owner, h.ID, day, origin, at, func(cur float64) (float64, error) {
		amount := change(cur)
		if math.IsNaN(amount) || amount < 0 || amount > maxTarget*10 {
			return 0, app.Bad("Esa cantidad no tiene sentido.")
		}
		if h.Kind != kindAmount && amount > 0 {
			amount = 1
		}
		return milesimas(amount), nil
	})
}

// milesimas es como se guarda una cantidad. La meta, igual: con más decimales no se llegaría.
func milesimas(v float64) float64 { return math.Round(v*1000) / 1000 }

// doneRef es la referencia con la que se da por hecho un hábito desde su aviso. Lleva el día:
// marcarlo pasada la medianoche cuenta en el del aviso.
func doneRef(id int64, day time.Time) string {
	return strconv.FormatInt(id, 10) + "/" + fmtes.ISODay(day)
}

// markDone deja hecho el hábito de una referencia en su día; repetirlo no cambia nada, y si
// ya pasa de su meta se queda como está. app.ErrNotFound es que ya no está o no es suyo.
func (s *service) markDone(ctx context.Context, owner, ref string) error {
	num, date, _ := strings.Cut(ref, "/")
	id, err := strconv.ParseInt(num, 10, 64)
	day, errDay := fmtes.ParseDay(date)
	if err != nil || errDay != nil {
		return app.ErrNotFound
	}
	h, err := s.store.habit(ctx, owner, id)
	if err != nil {
		return err
	}
	return s.changeAmount(ctx, owner, h, day, "web", func(cur float64) float64 { return max(cur, h.target()) })
}

// ---- Diario ----

// cleanTags parte las etiquetas por comas, sin repetir ni almohadillas.
func cleanTags(list []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range list {
		for _, t := range strings.Split(raw, ",") {
			t = textx.Clip(strings.TrimLeft(strings.TrimSpace(t), "#"), maxTag)
			k := seal.Fold(t)
			if t == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, t)
		}
	}
	return out
}

// cleanNote es la nota como se guarda.
func cleanNote(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }

// checkEntry valida una entrada del diario.
func checkEntry(d *entryData) error {
	if d.Mood < 0 || d.Mood > 5 {
		return app.Bad("El ánimo va de 1 a 5.")
	}
	if d.Energy < 0 || d.Energy > 5 {
		return app.Bad("La energía va de 1 a 5.")
	}
	if d.Sleep != nil && (*d.Sleep < 0 || *d.Sleep > 24 || math.IsNaN(*d.Sleep)) {
		return app.Bad("Las horas de sueño van de 0 a 24.")
	}
	if d.Sleep != nil {
		v := math.Round(*d.Sleep*100) / 100
		d.Sleep = &v
	}
	d.Note = cleanNote(d.Note)
	if len([]rune(d.Note)) > maxNote {
		return app.Bad("La nota es demasiado larga (como mucho " + strconv.Itoa(maxNote) + " letras).")
	}
	d.Tags = cleanTags(d.Tags)
	if len(d.Tags) > maxTags {
		return app.Bad("Como mucho " + strconv.Itoa(maxTags) + " etiquetas.")
	}
	return nil
}

func (s *service) saveEntry(ctx context.Context, owner string, day time.Time, d entryData) error {
	if err := s.checkDay(day); err != nil {
		return err
	}
	if err := checkEntry(&d); err != nil {
		return err
	}
	return s.store.saveEntry(ctx, owner, day, d, s.now())
}

// ---- Resumen de la mañana ----

// todayLines son las líneas de los hábitos para el resumen de la mañana de
// la Agenda: lo que toca hoy, cómo fue ayer y las rachas. Sin hábitos,
// ninguna.
func (s *service) todayLines(ctx context.Context, owner string) ([]string, error) {
	v, err := s.load(ctx, owner)
	if err != nil {
		return nil, err
	}
	type streak struct {
		label string
		n     int
	}
	var due []string
	var runs []streak
	var yDone, yTotal int
	yesterday := v.today.Add(-dayUnit)
	for _, h := range v.active() {
		st := v.stats(h)
		if !h.weekly() && h.scheduled(yesterday) && !yesterday.Before(h.startDay(v.m(h))) {
			yTotal++
			if h.done(v.m(h), yesterday) {
				yDone++
			}
		}
		if st.Current > 0 {
			runs = append(runs, streak{h.label() + " " + h.streakUnit(st.Current), st.Current})
		}
		if !st.ScheduledToday {
			continue
		}
		item := h.label()
		switch {
		case h.weekly():
			item += fmt.Sprintf(" (%d de %d esta semana)", st.WeekDone, st.WeekTotal)
		case h.Kind == kindAmount:
			item += " (" + h.goalText() + ")"
		}
		if st.DoneToday {
			item += " ✓"
		}
		due = append(due, item)
	}
	var lines []string
	if len(due) > 0 {
		if len(due) > 8 {
			due = append(due[:7], fmt.Sprintf("y %d más", len(due)-7))
		}
		lines = append(lines, "Hoy: "+strings.Join(due, " · ")+".")
	}
	if yTotal > 0 {
		lines = append(lines, fmt.Sprintf("Ayer: %d de %d hechos.", yDone, yTotal))
	}
	if len(runs) > 0 {
		sort.SliceStable(runs, func(i, j int) bool { return runs[i].n > runs[j].n })
		var parts []string
		for _, r := range runs[:min(len(runs), 4)] {
			parts = append(parts, r.label)
		}
		lines = append(lines, "Rachas: "+strings.Join(parts, " · ")+".")
	}
	return lines, nil
}

// ---- Tarea periódica: los avisos ----

// remindWindow: un recordatorio se manda desde su hora hasta dos horas
// después (si el servidor estaba parado a esa hora, no llega a medianoche).
const remindWindow = 120

func inWindow(hhmm string, minute int) bool {
	t, err := parseHour(hhmm)
	return err == nil && minute >= t && minute < t+remindWindow
}

// remindAt es la próxima vez que serán las hhmm en Madrid, después de now.
func remindAt(hhmm string, now time.Time) (time.Time, bool) {
	m, err := parseHour(hhmm)
	if err != nil {
		return time.Time{}, false
	}
	d := fmtes.Day(now)
	at := time.Date(d.Year(), d.Month(), d.Day(), 0, m, 0, 0, madrid)
	if !at.After(now) {
		at = time.Date(d.Year(), d.Month(), d.Day()+1, 0, m, 0, 0, madrid)
	}
	return at, true
}

// remind prepara los avisos que tocan ahora: el recordatorio de cada hábito
// que no está hecho (una vez al día) y, a quien lo tenga encendido, el de
// escribir el diario. Devuelve cuántos ha preparado y dice cuándo toca el
// siguiente: lo que ya ha llegado a su hora queda visto en esta pasada. Si
// cambia una hora, se adelanta (Soon). Decir que hoy ya se ha avisado y dejar
// el aviso van juntos: ni sale dos veces ni se pierde. Lo de uno que falla se
// repite, y no deja a los demás sin lo suyo.
func (s *service) remind(ctx context.Context) (int, error) {
	now := s.now()
	today, minute := fmtes.Day(now), minuteOf(now)
	sent := 0
	next, _ := remindAt("00:00", now)
	sooner := func(hhmm string) {
		if at, ok := remindAt(hhmm, now); ok && at.Before(next) {
			next = at
		}
	}

	all, err := s.store.allHabits(ctx)
	if err != nil {
		return sent, err
	}
	var fails []error
	notify := func(owner string, prepare func(st store) (text, ref string, err error)) {
		ok := false
		err := s.store.change(ctx, owner, func(st store) error {
			ok = false
			text, ref, err := prepare(st)
			if err != nil || text == "" {
				return err
			}
			ok = true
			return st.addNotice(ctx, owner, text, ref, now)
		})
		if err != nil {
			fails = append(fails, err)
		} else if ok {
			sent++
		}
	}
	for _, h := range all {
		sooner(h.Remind)
		if h.Remind == "" || !inWindow(h.Remind, minute) || h.RemindedOn.Equal(today) {
			continue
		}
		notify(h.Owner, func(st store) (text, ref string, err error) {
			claimed, err := st.claimReminder(ctx, h.Owner, h.ID, today)
			if err != nil || !claimed {
				return "", "", err
			}
			hm, err := st.habitMarks(ctx, h.Owner, h.ID)
			if err != nil {
				return "", "", err
			}
			stats := statsOf(h.habit, hm, today)
			if !stats.DueToday {
				return "", "", nil
			}
			return reminderText(h.habit, stats), doneRef(h.ID, today), nil
		})
	}

	prefs, err := s.store.allSettings(ctx)
	if err != nil {
		return sent, errors.Join(append(fails, err)...)
	}
	for _, p := range prefs {
		if p.Nudge {
			sooner(p.nudgeTime())
		}
		if !p.Nudge || !inWindow(p.nudgeTime(), minute) || p.NudgedOn.Equal(today) {
			continue
		}
		notify(p.Owner, func(st store) (text, ref string, err error) {
			claimed, err := st.claimNudge(ctx, p.Owner, today)
			if err != nil || !claimed {
				return "", "", err
			}
			if written, err := st.hasEntry(ctx, p.Owner, today); err != nil || written {
				return "", "", err
			}
			return "📓 ¿Qué tal el día? Apunta en el diario tu ánimo, tu energía y cómo has dormido.", "", nil
		})
	}
	s.reminders.At(next)
	return sent, errors.Join(fails...)
}

// reminderText es el recordatorio de un hábito sin hacer.
func reminderText(h habit, st habitStats) string {
	var b strings.Builder
	b.WriteString("⏰ " + h.label() + ": ")
	switch {
	case h.weekly():
		fmt.Fprintf(&b, "llevas %d de %d esta semana.", st.WeekDone, st.WeekTotal)
	case h.Kind == kindAmount && st.Today > 0:
		b.WriteString("llevas " + trimNum(st.Today, 2) + " de " + h.goalText() + " hoy.")
	case h.Kind == kindAmount:
		b.WriteString("hoy toca " + h.goalText() + ".")
	default:
		b.WriteString("aún no lo has marcado hoy.")
	}
	if st.Current > 0 {
		b.WriteString(" Racha: " + h.streakUnit(st.Current) + ".")
	}
	return b.String()
}
