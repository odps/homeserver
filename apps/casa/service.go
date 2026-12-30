package casa

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/jobs"
	"homeserver/platform/ops"
	"homeserver/platform/textx"
)

type service struct {
	store  store
	reg    *ops.Registry // nil dentro de una transacción (in)
	ree    *ree
	log    *slog.Logger
	now    func() time.Time
	once   func(name string, fn func(context.Context)) // Env.Once
	tasks  *jobs.Loop
	prices *jobs.Job // los precios y sus avisos
	maint  *jobs.Job // los avisos del mantenimiento

	mu         sync.Mutex
	known      map[time.Time]bool // días con los precios ya guardados
	lastFetch  time.Time
	wanted     wanted    // lo que se pide a REE
	misses     int       // veces seguidas que ha respondido sin ello
	unused     bool      // nadie ha apuntado nada en Casa: los precios, solo al mirarlos
	priceDone  time.Time // día cuyos avisos de precio ya se han repasado
	fetchMutex sync.Mutex
}

func newService(st store, r *ree, log *slog.Logger, now func() time.Time, once func(string, func(context.Context))) *service {
	s := &service{store: st, ree: r, log: log, now: now, once: once}
	s.prices = &jobs.Job{Name: "precios de la luz", Do: s.priceRound}
	// Basta una vez al día: lo que se apunta ya vencido no se avisa (buildTask).
	s.maint = &jobs.Job{Name: "avisos del mantenimiento", Do: s.maintRound, From: 9 * time.Hour}
	s.tasks = jobs.New(log, now, s.prices, s.maint, &jobs.Job{Name: "borrar lo antiguo", Do: s.clean})
	return s
}

func (s *service) clock() time.Time { return s.now() }

// in es lo que hace falta del servicio dentro de una transacción: lo guardado y la hora en que
// empezó. Sin REE: ahí no se pide nada a nadie.
func (s *service) in(tx pgx.Tx, now time.Time) *service {
	return &service{store: store{tx, s.store.box}, log: s.log, now: func() time.Time { return now }}
}

// change hace do en una transacción, con el cerrojo de la persona: el mismo que toman el motor
// de operaciones y los disparadores de tasks. do puede ejecutarse dos veces.
func (s *service) change(ctx context.Context, owner string, do func(ctx context.Context, s *service) error) error {
	if s.reg == nil {
		return do(ctx, s)
	}
	now := s.now()
	return s.reg.Write(ctx, owner, func(ctx context.Context, tx pgx.Tx) error { return do(ctx, s.in(tx, now)) })
}

// ---- Precio de la luz ----

// Desde qué hora se busca el precio de mañana (REE lo publica hacia las
// 20:30) y cada cuánto se insiste.
const (
	tomorrowFrom = 20*time.Hour + 15*time.Minute
	gapToday     = 5 * time.Minute
	gapTomorrow  = 10 * time.Minute
	gapMax       = time.Hour
)

// wanted es el día que falta y si ya es el de hoy.
type wanted struct {
	day   time.Time
	today bool
}

// gap es cuánto se espera para volver a pedir lo que falta: si REE responde
// varias veces sin ello, cada vez más, hasta una hora. (Cuando falla, además,
// cuenta la espera de ree.)
func (w wanted) gap(misses int) time.Duration {
	g := gapTomorrow
	if w.today {
		g = gapToday
	}
	return min(g<<min(max(misses-2, 0), 6), gapMax)
}

// sinceMidnight es la hora del día en Madrid.
func sinceMidnight(t time.Time) time.Duration {
	l := t.In(madrid)
	return time.Duration(l.Hour())*time.Hour + time.Duration(l.Minute())*time.Minute
}

// have dice si ya están guardados los precios de un día.
func (s *service) have(ctx context.Context, day time.Time) bool {
	s.mu.Lock()
	ok := s.known[day]
	s.mu.Unlock()
	if ok {
		return true
	}
	p, err := s.store.prices(ctx, day)
	if err != nil || !p.ok() {
		return false
	}
	s.setKnown(day)
	return true
}

func (s *service) setKnown(day time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.known == nil {
		s.known = map[time.Time]bool{}
	}
	for d := range s.known {
		if d.Before(day.Add(-3 * dayUnit)) {
			delete(s.known, d)
		}
	}
	s.known[day] = true
}

// refreshPrices pide a REE los precios de hoy, si faltan, y los de mañana a
// partir de las 20:15. Devuelve true si ha guardado algo.
func (s *service) refreshPrices(ctx context.Context) bool {
	s.fetchMutex.Lock()
	defer s.fetchMutex.Unlock()
	now := s.clock()
	today := fmtes.Day(now)
	tomorrow := today.Add(dayUnit)
	needToday := !s.have(ctx, today)
	needTomorrow := sinceMidnight(now) >= tomorrowFrom && !s.have(ctx, tomorrow)
	if !needToday && !needTomorrow {
		return false
	}
	want := wanted{tomorrow, false}
	if needToday {
		want = wanted{today, true}
	}
	s.mu.Lock()
	if s.wanted != want {
		s.wanted, s.misses = want, 0
	}
	due := now.Sub(s.lastFetch) >= want.gap(s.misses)
	if due {
		s.lastFetch = now
	}
	s.mu.Unlock()
	if !due || !s.ree.ready() {
		return false
	}
	days, err := s.ree.fetch(ctx, today, tomorrow)
	if err != nil {
		if !errors.Is(err, errSourceWait) && !errors.Is(err, context.Canceled) {
			s.log.Warn("casa: precios de la luz", "err", err)
		}
		return false
	}
	saved := false
	for d, hs := range days {
		if d.Before(today) || d.After(tomorrow) || (d.Equal(today) && !needToday) {
			continue
		}
		if err := s.store.savePrices(ctx, d, now, hs); err != nil {
			s.log.Warn("casa: guardar precios", "err", err)
			continue
		}
		s.setKnown(d)
		saved = true
	}
	s.mu.Lock()
	if s.known[want.day] {
		s.misses = 0
	} else {
		s.misses++
	}
	s.mu.Unlock()
	return saved
}

// askWait es lo que espera una página a que REE responda: si tarda más, sale
// sin los precios y ya estarán la próxima vez.
const askWait = 5 * time.Second

// askPrices pide los precios que falten cuando alguien los mira (la web, Talia
// o el resumen de la mañana): si nadie usa nada más de Casa, no se piden solos.
func (s *service) askPrices(ctx context.Context) {
	done := s.fetchMissing()
	if done == nil {
		return
	}
	wait := time.NewTimer(askWait)
	defer wait.Stop()
	select {
	case <-done:
	case <-ctx.Done():
	case <-wait.C:
	}
}

// fetchMissing pide los precios que falten y no espera: el canal se cierra al acabar. Es nil si
// no hay nada que pedir ahora.
func (s *service) fetchMissing() <-chan struct{} {
	now := s.clock()
	today := fmtes.Day(now)
	s.mu.Lock()
	want := wanted{today, true}
	if s.known[today] {
		want = wanted{today.Add(dayUnit), false}
	}
	need := !s.known[want.day] && (want.today || sinceMidnight(now) >= tomorrowFrom)
	misses := 0
	if s.wanted == want {
		misses = s.misses
	}
	due := now.Sub(s.lastFetch) >= want.gap(misses)
	s.mu.Unlock()
	if !need || !due || !s.ree.ready() {
		return nil
	}
	done := make(chan struct{})
	// Aunque la persona se vaya, lo pedido se aprovecha.
	s.once("precios de la luz", func(ctx context.Context) {
		defer close(done)
		fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if s.refreshPrices(fctx) {
			s.prices.Soon(0) // si son los de mañana, hay que avisar
		}
	})
	return done
}

// luzDay son los precios de un día ya con sus cuentas, para la web, Talia y
// el resumen.
type luzDay struct {
	dayPrices
	Lo, Hi, Avg       float64
	CheapMax, DearMin float64
	Cheap, Dear       []hourPrice
	Block2, Block3    block
	Has2, Has3        bool
	// Solo hoy: lo que queda desde ahora.
	Now      hourPrice
	HasNow   bool
	Rest3    block
	HasRest3 bool
}

func analyze(p dayPrices, now time.Time) *luzDay {
	if !p.ok() {
		return nil
	}
	l := &luzDay{dayPrices: p}
	l.Lo, l.Hi, l.Avg = p.stats()
	l.CheapMax, l.DearMin = levels(p.Hours)
	l.Cheap, l.Dear = ranked(p.Hours, 3, true), ranked(p.Hours, 3, false)
	l.Block2, l.Has2 = bestBlock(p.Hours, 2)
	l.Block3, l.Has3 = bestBlock(p.Hours, 3)
	if fmtes.Day(now).Equal(p.Day) {
		l.Now, l.HasNow = p.at(now)
		l.Rest3, l.HasRest3 = bestBlock(from(p.Hours, now), 3)
		if !l.HasRest3 {
			l.Rest3, l.HasRest3 = bestBlock(from(p.Hours, now), 1)
		}
	}
	return l
}

// luz son los precios de hoy y de mañana (nil si aún no están).
func (s *service) luz(ctx context.Context) (today, tomorrow *luzDay, err error) {
	now := s.clock()
	d := fmtes.Day(now)
	p, err := s.store.prices(ctx, d)
	if err != nil {
		return nil, nil, err
	}
	q, err := s.store.prices(ctx, d.Add(dayUnit))
	if err != nil {
		return nil, nil, err
	}
	return analyze(p, now), analyze(q, now), nil
}

// spans junta horas en tramos seguidos: «de 18 a 22 h y de 23 a 24 h».
func spans(hs []hourPrice) string {
	list := append([]hourPrice(nil), hs...)
	sort.Slice(list, func(i, j int) bool { return list[i].T.Before(list[j].T) })
	var parts []string
	for i := 0; i < len(list); {
		j := i
		for j+1 < len(list) && list[j+1].T.Sub(list[j].T) == time.Hour {
			j++
		}
		if i == j {
			parts = append(parts, "a las "+hourLabel(list[i].T))
		} else {
			parts = append(parts, "de "+spanLabel(list[i].T, list[j].T.Add(time.Hour)))
		}
		i = j + 1
	}
	return joinY(parts)
}

// priceNotice es el aviso de los precios de mañana según los ajustes ("" si
// no hay nada que avisar).
func priceNotice(l *luzDay, st settingsData) string {
	var low, high []hourPrice
	for _, h := range l.Hours {
		if st.PriceLow && h.P <= st.low() {
			low = append(low, h)
		}
		if st.PriceHigh && h.P >= st.high() {
			high = append(high, h)
		}
	}
	var lines []string
	if len(low) > 0 {
		line := "💡 Mañana la luz estará muy barata (" + kwh(l.Lo) + " como mínimo) " + spans(low) + "."
		if l.Has3 {
			line += " Bloque más barato de 3 h: de " + l.Block3.label() + " (" + kwh(l.Block3.Avg) + " de media)."
		}
		lines = append(lines, line)
	}
	if len(high) > 0 {
		lines = append(lines, "⚡ Mañana la luz estará muy cara (hasta "+kwh(l.Hi)+") "+spans(high)+".")
	}
	return strings.Join(lines, "\n")
}

// checkPriceNotices avisa, a quien lo tenga encendido, si los precios de
// mañana bajan o suben de sus umbrales. Una vez por día.
func (s *service) checkPriceNotices(ctx context.Context, day time.Time) error {
	p, err := s.store.prices(ctx, day)
	if err != nil || !p.ok() {
		return err
	}
	l := analyze(p, s.clock())
	watchers, err := s.store.priceWatchers(ctx, day)
	if err != nil {
		return err
	}
	for owner, st := range watchers {
		if err := s.store.notifyPrice(ctx, owner, day, priceNotice(l, st), s.clock()); err != nil {
			return err
		}
	}
	return nil
}

// ---- Mantenimiento ----

// suggestion es una tarea sugerida que se añade con un clic. Genéricas: el
// repositorio es público.
type suggestion struct {
	Key, Name string
	Every     int
	Unit      string
	Note      string
}

var suggestions = []suggestion{
	{"caldera", "Revisión de la caldera", 1, unitYears, "La hace un técnico autorizado; guarda el justificante."},
	{"gas", "Inspección de la instalación de gas", 5, unitYears, "La periódica la avisa la distribuidora con antelación: desconfía de visitas sin aviso."},
	{"aire", "Limpiar los filtros del aire acondicionado", 3, unitMonths, ""},
	{"campana", "Limpiar el filtro de la campana", 2, unitMonths, ""},
	{"lavavajillas", "Limpiar el filtro del lavavajillas", 1, unitMonths, ""},
	{"lavadora", "Limpiar el filtro y el cajetín de la lavadora", 3, unitMonths, ""},
	{"radiadores", "Purgar los radiadores", 1, unitYears, "Mejor antes de encender la calefacción."},
	{"humo", "Probar el detector de humo", 6, unitMonths, ""},
	{"frigorifico", "Limpiar el frigorífico y su rejilla trasera", 6, unitMonths, ""},
}

// EveryLabel es «cada 3 meses», para la web.
func (t suggestion) EveryLabel() string { return taskData{Every: t.Every, Unit: t.Unit}.every() }

func findSuggestion(key string) (suggestion, bool) {
	for _, t := range suggestions {
		if t.Key == key {
			return t, true
		}
	}
	return suggestion{}, false
}

// Estados de una tarea.
const (
	stLate  = "atrasada"
	stToday = "hoy"
	stSoon  = "pronto"
	stOK    = "al-dia"
)

// state es cómo va una tarea: atrasada, toca hoy, toca pronto (dentro de
// una décima parte de su periodo, de 3 a 14 días) o al día. days es cuánto
// falta (negativo: cuánto hace).
func (t task) state(today time.Time) (string, int) {
	n := fmtes.DaysBetween(today, t.Due)
	switch {
	case n < 0:
		return stLate, n
	case n == 0:
		return stToday, n
	case n <= t.soonDays():
		return stSoon, n
	}
	return stOK, n
}

// soonDays son los días que faltan, como mucho, para que toque pronto.
func (t taskData) soonDays() int { return min(max(t.periodDays()/10, 3), 14) }

// taskInput es una tarea tal como llega de la web o de Talia.
type taskInput struct {
	Name     string
	Every    int
	Unit     string
	Last     time.Time // última vez que se hizo (opcional)
	Due      time.Time // próxima (opcional: si no, la última más el periodo, u hoy)
	Note     string
	Template string
}

// buildTask valida una tarea. old es la que había (al editar).
func (s *service) buildTask(in taskInput, old *task) (task, error) {
	today := fmtes.Day(s.clock())
	t := task{taskData: taskData{Name: textx.Clip(in.Name, 80), Every: in.Every, Unit: in.Unit, Note: textx.Clip(in.Note, 300), Template: in.Template}}
	if old != nil {
		t.ID, t.Done, t.Template, t.Notified = old.ID, old.Done, old.Template, old.Notified
	}
	switch {
	case t.Name == "":
		return t, app.Bad("Ponle un nombre a la tarea.")
	case !validUnit(t.Unit):
		return t, app.Bad("Elige cada cuánto: días, semanas, meses o años.")
	case t.Every < 1 || t.periodDays() > 20*365:
		return t, app.Bad("La periodicidad va de 1 día a 20 años.")
	}
	for _, d := range []time.Time{in.Last, in.Due} {
		if !d.IsZero() && (d.Year() < 1990 || d.Year() > today.Year()+30) {
			return t, app.Bad("Esa fecha no es válida.")
		}
	}
	if in.Last.After(today) {
		return t, app.Bad("La última vez no puede ser futura.")
	}
	t.Last = in.Last
	if !t.Last.IsZero() && !containsDay(t.Done, t.Last) {
		t.Done = addDone(t.Done, t.Last)
	}
	switch {
	case !in.Due.IsZero():
		t.Due = in.Due
	case !t.Last.IsZero():
		t.Due = t.next(t.Last)
	default:
		t.Due = today // sin saber cuándo se hizo: toca ya
	}
	// Lo que la persona deja como ya pendiente no se le avisa: lo acaba de ver.
	if !t.Due.After(today) {
		t.Notified = t.Due
	}
	return t, nil
}

func containsDay(list []time.Time, d time.Time) bool {
	for _, x := range list {
		if x.Equal(d) {
			return true
		}
	}
	return false
}

// addDone añade un día al historial (de más reciente a más antiguo, sin
// repetir, las 12 últimas).
func addDone(list []time.Time, d time.Time) []time.Time {
	if containsDay(list, d) {
		return list
	}
	out := append(append([]time.Time(nil), list...), d)
	sort.Slice(out, func(i, j int) bool { return out[i].After(out[j]) })
	return out[:min(len(out), 12)]
}

func (s *service) addTask(ctx context.Context, owner string, in taskInput) (task, error) {
	t, err := s.buildTask(in, nil)
	if err != nil {
		return t, err
	}
	err = s.change(ctx, owner, func(ctx context.Context, s *service) (err error) {
		t.ID, err = s.store.addTask(ctx, owner, t)
		return err
	})
	return t, err
}

func (s *service) updateTask(ctx context.Context, owner string, id int64, in taskInput) (t task, err error) {
	err = s.change(ctx, owner, func(ctx context.Context, s *service) error {
		old, err := s.store.task(ctx, owner, id)
		if err != nil {
			return err
		}
		if t, err = s.buildTask(in, &old); err != nil {
			return err
		}
		return s.store.updateTask(ctx, owner, t)
	})
	return t, err
}

func (s *service) deleteTask(ctx context.Context, owner string, id int64) error {
	return s.change(ctx, owner, func(ctx context.Context, s *service) error { return s.store.deleteTask(ctx, owner, id) })
}

// addTemplate añade una tarea sugerida. Si ya la tenía, devuelve la suya.
func (s *service) addTemplate(ctx context.Context, owner, key string) (task, bool, error) {
	tp, ok := findSuggestion(key)
	if !ok {
		return task{}, false, app.Bad("Esa sugerencia no existe.")
	}
	list, err := s.store.tasks(ctx, owner)
	if err != nil {
		return task{}, false, err
	}
	for _, t := range list {
		if t.Template == key {
			return t, true, nil
		}
	}
	t, err := s.addTask(ctx, owner, taskInput{Name: tp.Name, Every: tp.Every, Unit: tp.Unit, Note: tp.Note, Template: tp.Key})
	return t, false, err
}

// firstDay es lo más atrás que se apunta que se hizo algo.
var firstDay = time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC)

// markDone la da por hecha el día day (hoy si es cero): la próxima es ese
// día más el periodo. Un día anterior a la última vez solo va al historial.
func (s *service) markDone(ctx context.Context, owner string, id int64, day time.Time) (t task, err error) {
	err = s.change(ctx, owner, func(ctx context.Context, s *service) (err error) {
		t, err = s.markDoneNow(ctx, owner, id, day)
		return err
	})
	return t, err
}

func (s *service) markDoneNow(ctx context.Context, owner string, id int64, day time.Time) (task, error) {
	t, err := s.store.task(ctx, owner, id)
	if err != nil {
		return t, err
	}
	today := fmtes.Day(s.clock())
	if day.IsZero() {
		day = today
	}
	if day.After(today) {
		return t, app.Bad("No se puede dar por hecha en el futuro.")
	}
	if day.Before(firstDay) {
		return t, app.Bad("Esa fecha no es válida.")
	}
	t.Done = addDone(t.Done, day)
	if t.Last.IsZero() || day.After(t.Last) {
		t.Last = day
		t.Due = t.next(day)
		if !t.Due.After(today) {
			t.Notified = t.Due
		}
	}
	return t, s.store.updateTask(ctx, owner, t)
}

// taskNotice es el aviso de las tareas que tocan.
func taskNotice(list []task, today time.Time) string {
	when := func(t task) string {
		if t.Due.Equal(today) {
			return "hoy"
		}
		return "desde " + relDay(t.Due, today)
	}
	if len(list) == 1 {
		t := list[0]
		if t.Due.Equal(today) {
			return "🧰 Casa: hoy toca «" + t.Name + "». Cuando lo hagas, márcalo como hecho."
		}
		return "🧰 Casa: «" + t.Name + "» toca " + when(t) + ". Cuando lo hagas, márcalo como hecho."
	}
	lines := []string{"🧰 Mantenimiento de casa que toca:"}
	for _, t := range list {
		lines = append(lines, "• "+t.Name+" ("+when(t)+")")
	}
	return strings.Join(lines, "\n")
}

// checkTasks avisa (una vez) de las tareas que tocan, a quien no lo tenga
// apagado. Devuelve cuántos avisos ha apuntado.
func (s *service) checkTasks(ctx context.Context) (int, error) {
	now := s.clock()
	today := fmtes.Day(now)
	owners, err := s.store.dueOwners(ctx, today)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, owner := range owners {
		st, err := s.store.settings(ctx, owner)
		if err != nil {
			return n, err
		}
		list, err := s.store.tasks(ctx, owner)
		if err != nil {
			return n, err
		}
		var due []task
		for _, t := range list {
			if !t.Due.After(today) && !t.Notified.Equal(t.Due) {
				due = append(due, t)
			}
		}
		if len(due) == 0 {
			continue
		}
		text := taskNotice(due, today)
		if st.MaintOff {
			text = "" // apagado: se marcan sin avisar, para no avisar de golpe al encenderlo
		}
		err = s.change(ctx, owner, func(ctx context.Context, s *service) error { return s.store.notifyTasks(ctx, owner, due, text, now) })
		if err != nil {
			return n, err
		}
		if text != "" {
			n++
		}
	}
	return n, nil
}

// ---- Lecturas ----

// readingInput es una lectura tal como llega de la web o de Talia.
type readingInput struct {
	Meter string
	Day   time.Time
	Value float64
	Note  string
	// KeepNote: sin nota nueva, se queda la que tuviera la de ese día (askReading).
	KeepNote bool
}

// buildReading valida una lectura.
func (s *service) buildReading(in readingInput) (reading, error) {
	today := fmtes.Day(s.clock())
	x := reading{Day: in.Day, readingData: readingData{Meter: in.Meter, Value: in.Value, Note: textx.Clip(in.Note, 200)}}
	if x.Day.IsZero() {
		x.Day = today
	}
	switch {
	case !validMeter(x.Meter):
		return x, app.Bad("Elige el contador: luz, agua o gas.")
	case x.Day.After(today):
		return x, app.Bad("La fecha no puede ser futura.")
	case x.Day.Before(today.AddDate(-keepReadings, 0, 0)):
		return x, app.Bad("Solo se guardan las lecturas de los últimos 5 años.")
	case x.Value < 0 || x.Value > 1e9 || math.IsNaN(x.Value):
		return x, app.Bad("La lectura es lo que marca el contador: un número positivo.")
	}
	return x, nil
}

// addReading la apunta sin preguntar, como la piden Talia y el móvil: si ya había una de ese
// día, la sustituye.
func (s *service) addReading(ctx context.Context, owner string, in readingInput) (reading, bool, error) {
	x, err := s.buildReading(in)
	if err != nil {
		return x, false, err
	}
	var replaced bool
	err = s.change(ctx, owner, func(ctx context.Context, s *service) (err error) {
		x.ID, replaced, err = s.store.addReading(ctx, owner, x)
		return err
	})
	return x, replaced, err
}

// doubt es por qué una lectura no se guarda sin preguntar: pisa la de ese día, o no cuadra
// con la de antes o la de después.
type doubt struct {
	New              reading
	Same, Prev, Next *reading
}

// key es lo que se ha enseñado al preguntar. Si al contestar ya no es eso (otro móvil ha
// apuntado algo entretanto), se vuelve a preguntar.
func (d *doubt) key() string {
	var parts []string
	for _, r := range []*reading{d.Same, d.Prev, d.Next} {
		if r != nil {
			parts = append(parts, strconv.FormatInt(r.ID, 10)+"="+strconv.FormatFloat(r.Value, 'f', -1, 64)+"@"+fmtes.ISODay(r.Day))
		}
	}
	return strings.Join(parts, " ")
}

// doubtOf mira x contra las que hay, de la más antigua a la más nueva.
func doubtOf(x reading, list []reading) *doubt {
	d := &doubt{New: x}
	for i, r := range list {
		switch {
		case r.Meter != x.Meter:
		case r.Day.Before(x.Day):
			d.Prev = &list[i]
		case r.Day.Equal(x.Day):
			d.Same = &list[i]
		case d.Next == nil:
			d.Next = &list[i]
		}
	}
	kept := d.Same != nil && d.Same.Value == x.Value // la cifra ya estaba: si cuadra o no, ya se contestó
	if kept && (d.Same.Note == x.Note || d.Same.Note == "") {
		return nil // no se pierde nada
	}
	if d.Prev != nil && (kept || d.Prev.Value <= x.Value) {
		d.Prev = nil
	}
	if d.Next != nil && (kept || d.Next.Value >= x.Value) {
		d.Next = nil
	}
	if d.Same == nil && d.Prev == nil && d.Next == nil {
		return nil
	}
	return d
}

// askReading apunta una lectura si no hay dudas o si agreed es la duda que ya se ha
// contestado. Si no, la devuelve sin tocar nada. Mirar y guardar van en la misma transacción.
func (s *service) askReading(ctx context.Context, owner string, in readingInput, agreed string) (d *doubt, replaced bool, err error) {
	x, err := s.buildReading(in)
	if err != nil {
		return nil, false, err
	}
	err = s.change(ctx, owner, func(ctx context.Context, s *service) error {
		list, err := s.store.readings(ctx, owner)
		if err != nil {
			return err
		}
		y := x
		if in.KeepNote && y.Note == "" {
			for _, r := range list {
				if r.Meter == y.Meter && r.Day.Equal(y.Day) {
					y.Note = r.Note
				}
			}
		}
		if d = doubtOf(y, list); d != nil && d.key() != agreed {
			return nil
		}
		d = nil
		_, replaced, err = s.store.addReading(ctx, owner, y)
		return err
	})
	return d, replaced, err
}

// usage es lo gastado entre dos lecturas seguidas de un contador.
type usage struct {
	From, To time.Time
	Days     int
	Used     float64
	PerDay   float64
	Reset    bool // la lectura baja: contador cambiado o reiniciado
}

// meterView es un contador con sus lecturas y consumos.
type meterView struct {
	Meter    string
	Unit     string
	Readings []reading // de la más antigua a la más nueva
	Periods  []usage
	AvgDay   float64 // media diaria del último año (o lo que haya)
	AvgDays  int     // días que cubre esa media
	YearUsed float64 // gastado en ese tiempo
}

func (m meterView) last() (reading, bool) {
	if len(m.Readings) == 0 {
		return reading{}, false
	}
	return m.Readings[len(m.Readings)-1], true
}

func (m meterView) lastPeriod() (usage, bool) {
	for i := len(m.Periods) - 1; i >= 0; i-- {
		if !m.Periods[i].Reset {
			return m.Periods[i], true
		}
	}
	return usage{}, false
}

// meterOf calcula los consumos de un contador.
func meterOf(all []reading, meter, unit string, today time.Time) meterView {
	m := meterView{Meter: meter, Unit: unit}
	for _, r := range all {
		if r.Meter == meter {
			m.Readings = append(m.Readings, r)
		}
	}
	yearAgo := today.AddDate(-1, 0, 0)
	for i := 1; i < len(m.Readings); i++ {
		a, b := m.Readings[i-1], m.Readings[i]
		p := usage{From: a.Day, To: b.Day, Days: fmtes.DaysBetween(a.Day, b.Day), Used: b.Value - a.Value}
		if p.Days <= 0 {
			continue
		}
		if p.Used < 0 {
			p.Reset, p.Used = true, 0
		} else {
			p.PerDay = p.Used / float64(p.Days)
		}
		m.Periods = append(m.Periods, p)
		if !p.Reset && p.To.After(yearAgo) {
			days := p.Days
			used := p.Used
			if p.From.Before(yearAgo) { // solo la parte dentro del último año
				days = fmtes.DaysBetween(yearAgo, p.To)
				used = p.PerDay * float64(days)
			}
			m.AvgDays += days
			m.YearUsed += used
		}
	}
	if m.AvgDays > 0 {
		m.AvgDay = m.YearUsed / float64(m.AvgDays)
	}
	return m
}

// meterViews son los tres contadores de una persona.
func (s *service) meterViews(ctx context.Context, owner string) ([]meterView, settingsData, error) {
	st, err := s.store.settings(ctx, owner)
	if err != nil {
		return nil, st, err
	}
	list, err := s.store.readings(ctx, owner)
	if err != nil {
		return nil, st, err
	}
	today := fmtes.Day(s.clock())
	var out []meterView
	for _, m := range meters {
		out = append(out, meterOf(list, m.Key, st.unit(m.Key), today))
	}
	return out, st, nil
}

// ---- Resumen de la mañana ----

// todayLines son las líneas de Casa para el resumen de la mañana de la
// Agenda: el precio de la luz de hoy (de cuánto a cuánto y el bloque más
// barato de lo que queda) y el mantenimiento que toca hoy o va atrasado.
func (s *service) todayLines(ctx context.Context, owner string) ([]string, error) {
	now := s.clock()
	today := fmtes.Day(now)
	var lines []string
	p, err := s.store.prices(ctx, today)
	if err != nil {
		return nil, err
	}
	if l := analyze(p, now); l != nil {
		lines = append(lines, "Luz hoy: de "+fmtes.Num(l.Lo, 3)+" a "+kwh(l.Hi)+" (media "+fmtes.Num(l.Avg, 3)+").")
		if l.HasRest3 {
			b := l.Rest3
			name := "Bloque más barato de 3 h"
			if b.N == 1 {
				name = "La hora más barata que queda"
			}
			lines = append(lines, name+": de "+b.label()+" ("+kwh(b.Avg)+" de media).")
		}
	}
	tasks, err := s.store.tasks(ctx, owner)
	if err != nil {
		return nil, err
	}
	var hoy, late []string
	for _, t := range tasks {
		switch st, _ := t.state(today); st {
		case stToday:
			hoy = append(hoy, "«"+t.Name+"»")
		case stLate:
			late = append(late, "«"+t.Name+"» (desde "+relDay(t.Due, today)+")")
		}
	}
	var parts []string
	if len(hoy) > 0 {
		parts = append(parts, "hoy toca "+joinY(hoy))
	}
	if len(late) > 0 {
		parts = append(parts, "atrasado: "+joinY(late))
	}
	if len(parts) > 0 {
		lines = append(lines, "Mantenimiento: "+strings.Join(parts, "; ")+".")
	}
	return lines, nil
}

// ---- Tareas periódicas ----

// kick repasa ya los avisos, porque han cambiado los ajustes.
func (s *service) kick() {
	s.mu.Lock()
	s.priceDone = time.Time{}
	s.mu.Unlock()
	s.prices.Soon(0)
	s.maint.Soon(0)
}

// nextPrices es cuándo hay que volver a mirar los precios, como muy tarde al cambiar
// de día.
func (s *service) nextPrices(now time.Time) time.Time {
	until := s.ree.status().Until
	s.mu.Lock()
	defer s.mu.Unlock()
	today := fmtes.Day(now)
	tomorrow := today.Add(dayUnit)
	evening := jobs.Hour(today, tomorrowFrom)
	fetch := later(s.lastFetch.Add(s.wanted.gap(s.misses)), until)
	next := midnight(tomorrow)
	switch {
	case s.unused:
		if now.Before(evening) {
			next = evening
		}
	case !s.known[today]:
		next = fetch
	case !s.known[tomorrow]:
		next = later(evening, fetch)
	}
	if m := midnight(tomorrow); next.After(m) {
		return m
	}
	return next
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// priceRound pide los precios que falten y, si ya están los de mañana, avisa.
func (s *service) priceRound(ctx context.Context) error {
	now := s.clock()
	tomorrow := fmtes.Day(now).Add(dayUnit)
	used, err := s.store.used(ctx)
	if err != nil {
		s.log.Warn("casa: cuentas", "err", app.Cause(err))
		used = true // sin saberlo, como siempre
	}
	s.mu.Lock()
	s.unused = !used
	s.mu.Unlock()
	if used {
		s.refreshPrices(ctx)
	}
	s.mu.Lock()
	// Antes de su hora solo si ya se sabe que están: no se va a la base a mirar.
	notify := used && !s.priceDone.Equal(tomorrow) && (s.known[tomorrow] || sinceMidnight(now) >= tomorrowFrom)
	s.mu.Unlock()
	if notify && s.have(ctx, tomorrow) {
		if err := s.checkPriceNotices(ctx, tomorrow); err != nil {
			return err
		}
		s.mu.Lock()
		s.priceDone = tomorrow
		s.mu.Unlock()
	}
	s.prices.At(s.nextPrices(s.clock()))
	return nil
}

func (s *service) maintRound(ctx context.Context) error {
	n, err := s.checkTasks(ctx)
	if n > 0 {
		s.log.Info("casa: mantenimiento", "avisos", n)
	}
	return err
}

func (s *service) clean(ctx context.Context) error {
	today := fmtes.Day(s.clock())
	return errors.Join(s.store.prunePrices(ctx, today.Add(-keepPrices)),
		s.store.pruneReadings(ctx, today.AddDate(-keepReadings, 0, 0)),
		s.reg.Purge(ctx))
}
