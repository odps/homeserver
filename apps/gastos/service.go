package gastos

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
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
	store store
	log   *slog.Logger
	now   func() time.Time

	known   *sync.Map     // cuentas ya dadas de alta en esta ejecución; nil dentro de una operación
	reg     *ops.Registry // para lo que escriben las tareas; lo pone newOps
	tasks   *jobs.Loop
	charges *jobs.Job // la de los avisos de los cobros que llegan
}

func newService(env *app.Env, now func() time.Time) *service {
	s := &service{store: store{env.DB, env.Box}, log: env.Log, now: now, known: &sync.Map{}}
	s.charges = &jobs.Job{Name: "avisos de cobros", Do: s.chargeNotices, From: 9 * time.Hour} // no de madrugada
	s.tasks = jobs.New(env.Log, now, &jobs.Job{Name: "presupuestos y lo antiguo", Do: s.daily}, s.charges)
	return s
}

func (s *service) today() time.Time { return fmtes.Day(s.now()) }

// in es el servicio dentro de una transacción: todo lo que lee y escribe va por ella, y es
// siempre la hora en que empezó.
func (s *service) in(tx pgx.Tx, now time.Time) *service {
	c := *s
	c.store.db, c.now, c.known = tx, func() time.Time { return now }, nil
	return &c
}

// ready da de alta la cuenta (con lo de serie) la primera vez que se usa. Dentro de una
// operación no hace falta: el motor lo llama antes.
func (s *service) ready(ctx context.Context, owner string) error {
	if s.known == nil {
		return nil
	}
	if _, ok := s.known.Load(owner); ok {
		return nil
	}
	if err := s.store.ensure(ctx, owner); err != nil {
		return err
	}
	s.known.Store(owner, true)
	return nil
}

// ---- Categorías y reglas ----

// cats es la lista de categorías con acceso por id y por clave de serie.
type cats struct {
	list  []category
	byID  map[int64]category
	byKey map[string]category
}

func newCats(list []category) cats {
	c := cats{list: list, byID: map[int64]category{}, byKey: map[string]category{}}
	for _, x := range list {
		c.byID[x.ID] = x
		if x.Key != "" {
			c.byKey[x.Key] = x
		}
	}
	return c
}

// name es el nombre de una categoría, o «Sin categoría».
func (c cats) name(id int64) string {
	if x, ok := c.byID[id]; ok {
		return x.Name
	}
	return "Sin categoría"
}

// find busca una categoría por su nombre (sin mayúsculas ni tildes): el
// nombre entero o, si solo hay una, la que empiece así.
func (c cats) find(name string) (category, bool) {
	q := plain(name)
	if q == "" {
		return category{}, false
	}
	var partial []category
	for _, x := range c.list {
		n := plain(x.Name)
		switch {
		case n == q || x.Key == q:
			return x, true
		case strings.HasPrefix(n, q):
			partial = append(partial, x)
		}
	}
	if len(partial) == 1 {
		return partial[0], true
	}
	return category{}, false
}

func (c cats) names() string {
	var out []string
	for _, x := range c.list {
		out = append(out, x.Name)
	}
	return strings.Join(out, ", ")
}

// ruleMatch dice si el concepto contiene el texto de la regla: sus palabras,
// seguidas y sin mayúsculas ni tildes, la última también como comienzo de
// palabra («farmacia» encaja en «Farmacias Gómez»).
func ruleMatch(text, concept string) bool {
	rw, cw := textx.Words(text), textx.Words(concept)
	if len(rw) == 0 {
		return false
	}
	for i := 0; i+len(rw) <= len(cw); i++ {
		ok := true
		for j, w := range rw {
			c := cw[i+j]
			if (j < len(rw)-1 && c != w) || (j == len(rw)-1 && !strings.HasPrefix(c, w)) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// classify elige la categoría de un concepto por las reglas: si encajan
// varias, la del texto más largo (la más concreta). 0 si ninguna.
func classify(rules []rule, concept string) int64 {
	best, bestLen := int64(0), 0
	for _, r := range rules {
		if n := len([]rune(textx.Fold(r.Text))); n > bestLen && ruleMatch(r.Text, concept) {
			best, bestLen = r.CatID, n
		}
	}
	return best
}

// fallback es la categoría de lo que no encaja en ninguna regla: Otros para
// los gastos e Ingresos para los ingresos (si existen).
func (c cats) fallback(kind string) int64 {
	key := keyOther
	if kind == kindIncome {
		key = keyIncome
	}
	return c.byKey[key].ID
}

func (s *service) loadCats(ctx context.Context, owner string) (cats, error) {
	if err := s.ready(ctx, owner); err != nil {
		return cats{}, err
	}
	list, err := s.store.categories(ctx, owner)
	return newCats(list), err
}

func checkBudget(v int64) error {
	if v < 0 || v > maxAmount {
		return ops.Invalid("budget_cents", "El presupuesto no es válido.")
	}
	return nil
}

// Lo que dicen dos sitios cada uno.
var (
	errNoName = ops.Invalid("name", "Ponle un nombre a la categoría.")
	errNoCat  = ops.Invalid("category", "Elige una categoría de la lista.")
)

func (s *service) addCategory(ctx context.Context, owner, name string, budget int64) (int64, error) {
	name = textx.Line(name, 40)
	if plain(name) == "" {
		return 0, errNoName
	}
	if err := checkBudget(budget); err != nil {
		return 0, err
	}
	if err := s.ready(ctx, owner); err != nil {
		return 0, err
	}
	id, err := s.store.addCategory(ctx, owner, catData{Name: name, Budget: budget})
	if err == nil && budget > 0 {
		s.checkBudgets(ctx, owner)
	}
	return id, err
}

// updateCategory cambia el nombre y el presupuesto. Si cambia el
// presupuesto, puede volver a avisar este mes.
func (s *service) updateCategory(ctx context.Context, owner string, id int64, name string, budget int64) error {
	c, err := s.loadCats(ctx, owner)
	if err != nil {
		return err
	}
	x, ok := c.byID[id]
	if !ok {
		return app.ErrNotFound
	}
	name = textx.Line(name, 40)
	if plain(name) == "" {
		return errNoName
	}
	if err := checkBudget(budget); err != nil {
		return err
	}
	x.Name = name
	if budget != x.Budget {
		x.Budget, x.Warned = budget, ""
	}
	if err := s.store.updateCategory(ctx, owner, x); err != nil {
		return err
	}
	s.checkBudgets(ctx, owner)
	return nil
}

// setBudgets guarda de una vez los presupuestos de varias categorías.
func (s *service) setBudgets(ctx context.Context, owner string, budgets map[int64]int64) error {
	c, err := s.loadCats(ctx, owner)
	if err != nil {
		return err
	}
	for id, v := range budgets {
		if err := checkBudget(v); err != nil {
			return err
		}
		if _, ok := c.byID[id]; !ok {
			return app.ErrNotFound
		}
	}
	for _, x := range c.list {
		v, ok := budgets[x.ID]
		if !ok || v == x.Budget {
			continue
		}
		x.Budget, x.Warned = v, ""
		if err := s.store.updateCategory(ctx, owner, x); err != nil {
			return err
		}
	}
	s.checkBudgets(ctx, owner)
	return nil
}

// addRule guarda una regla y, si se pide, la aplica a lo ya apuntado que
// esté en Otros, en Ingresos o sin categoría. Devuelve su id y cuántos ha cambiado.
func (s *service) addRule(ctx context.Context, owner, text string, catID int64, apply bool) (id int64, changed int, err error) {
	text = textx.Line(text, 60)
	if plain(text) == "" {
		return 0, 0, ops.Invalid("text", "Escribe qué tiene que contener el concepto.")
	}
	c, err := s.loadCats(ctx, owner)
	if err != nil {
		return 0, 0, err
	}
	if _, ok := c.byID[catID]; !ok {
		return 0, 0, errNoCat
	}
	rules, err := s.store.rules(ctx, owner)
	if err != nil {
		return 0, 0, err
	}
	key := plain(text)
	for _, r := range rules {
		if plain(r.Text) == key {
			return 0, 0, ops.Invalid("text", "Ya hay una regla con ese texto (para "+c.name(r.CatID)+").")
		}
	}
	if id, err = s.store.addRule(ctx, owner, rule{CatID: catID, ruleData: ruleData{Text: text}}); err != nil || !apply {
		return id, 0, err
	}
	all, err := s.store.movements(ctx, owner, time.Time{}, time.Time{})
	if err != nil {
		return 0, 0, err
	}
	loose := map[int64]bool{0: true, c.byKey[keyOther].ID: true, c.byKey[keyIncome].ID: true}
	var ids []int64
	for _, m := range all {
		if _, known := c.byID[m.CatID]; (loose[m.CatID] || !known) && m.CatID != catID && ruleMatch(text, m.Concept) {
			ids = append(ids, m.ID)
		}
	}
	if err := s.store.setCategory(ctx, owner, ids, catID); err != nil {
		return 0, 0, err
	}
	if len(ids) > 0 {
		s.checkBudgets(ctx, owner)
	}
	return id, len(ids), nil
}

// ---- Movimientos ----

// movInput es un movimiento tal como llega de la web o de Talia.
type movInput struct {
	Kind    string
	Day     time.Time
	Until   time.Time // el último día que vale; cero, hoy
	Cents   int64
	Concept string
	CatID   int64 // 0: la decide una regla
	Account string
	Note    string
	Origin  string
}

// buildMov valida un movimiento y le pone categoría si no la trae.
func (s *service) buildMov(c cats, rules []rule, in movInput) (movement, error) {
	m := movement{Day: in.Day, CatID: in.CatID, movData: movData{Kind: strings.ToLower(strings.TrimSpace(in.Kind)), Concept: textx.Line(in.Concept, 120),
		Account: textx.Line(in.Account, 40), Note: textx.Line(in.Note, 300), Origin: in.Origin}}
	if m.Kind == "" {
		m.Kind = kindExpense
	}
	until := in.Until
	if until.IsZero() {
		until = s.today()
	}
	switch {
	case m.Kind != kindExpense && m.Kind != kindIncome:
		return m, ops.Invalid("kind", "El tipo es gasto o ingreso.")
	case m.Day.IsZero():
		return m, ops.Invalid("day", "Falta la fecha.")
	case m.Day.After(until):
		return m, ops.Invalid("day", "La fecha no puede ser futura.")
	case m.Day.Year() < 2000:
		return m, ops.Invalid("day", "Esa fecha es demasiado antigua.")
	case in.Cents < 0:
		return m, ops.Invalid("amount_cents", "El importe va en positivo: si es un gasto o un ingreso lo dice el tipo.")
	case in.Cents == 0:
		return m, ops.Invalid("amount_cents", "Falta el importe.")
	case in.Cents > maxAmount:
		return m, ops.Invalid("amount_cents", "Ese importe es demasiado grande.")
	case m.Concept == "":
		return m, ops.Invalid("concept", "Falta el concepto.")
	}
	m.Cents = in.Cents
	if m.CatID != 0 {
		if _, ok := c.byID[m.CatID]; !ok {
			return m, errNoCat
		}
	} else if m.CatID = classify(rules, m.Concept); m.CatID == 0 {
		m.CatID = c.fallback(m.Kind)
	}
	return m, nil
}

func (s *service) addMovement(ctx context.Context, owner string, in movInput) (movement, error) {
	c, err := s.loadCats(ctx, owner)
	if err != nil {
		return movement{}, err
	}
	rules, err := s.store.rules(ctx, owner)
	if err != nil {
		return movement{}, err
	}
	m, err := s.buildMov(c, rules, in)
	if err != nil {
		return m, err
	}
	if m.ID, err = s.store.addMovement(ctx, owner, m); err != nil {
		return m, err
	}
	if m.Kind == kindExpense {
		s.checkBudgets(ctx, owner)
	}
	return m, nil
}

func (s *service) updateMovement(ctx context.Context, owner string, id int64, in movInput) (movement, error) {
	c, err := s.loadCats(ctx, owner)
	if err != nil {
		return movement{}, err
	}
	old, err := s.store.movement(ctx, owner, id)
	if err != nil {
		return old, err
	}
	rules, err := s.store.rules(ctx, owner)
	if err != nil {
		return old, err
	}
	in.Origin = old.Origin
	m, err := s.buildMov(c, rules, in)
	if err != nil {
		return m, err
	}
	m.ID, m.SubID, m.SubUID = id, old.SubID, old.SubUID
	if err := s.store.updateMovement(ctx, owner, m); err != nil {
		return m, err
	}
	s.checkBudgets(ctx, owner)
	return m, nil
}

// ---- Suscripciones ----

type subInput struct {
	Name    string
	Cents   int64
	Period  string
	Next    time.Time
	Notice  int // días de antelación; -1 sin aviso
	CatID   int64
	Account string
	Note    string
}

func (s *service) buildSub(c cats, in subInput) (subscription, error) {
	x := subscription{CatID: in.CatID, subData: subData{Name: textx.Line(in.Name, 60), Period: strings.ToLower(strings.TrimSpace(in.Period)), Next: in.Next,
		Notice: in.Notice, Account: textx.Line(in.Account, 40), Note: textx.Line(in.Note, 300)}}
	_, valid := periodOf(x.Period)
	switch {
	case x.Name == "":
		return x, ops.Invalid("name", "Ponle un nombre (Netflix, el gimnasio, el seguro del coche…).")
	case in.Cents <= 0:
		return x, ops.Invalid("amount_cents", "Falta el importe de cada cobro.")
	case in.Cents > maxSubAmount:
		return x, ops.Invalid("amount_cents", "Ese importe es demasiado grande.")
	case !valid:
		return x, ops.Invalid("period", "Elige cada cuánto se cobra.")
	case x.Next.IsZero():
		return x, ops.Invalid("next", "Falta la fecha del próximo cobro.")
	case x.Next.Year() < 2000 || x.Next.After(s.today().AddDate(3, 0, 0)):
		return x, ops.Invalid("next", "La fecha del próximo cobro no es válida.")
	case x.Notice < -1 || x.Notice > 60:
		return x, ops.Invalid("notice_days", "El aviso va de 0 a 60 días antes.")
	}
	x.Cents = in.Cents
	x.Anchor = x.Next.Day()
	if x.CatID == 0 {
		x.CatID = c.byKey[keySubs].ID
	} else if _, ok := c.byID[x.CatID]; !ok {
		return x, errNoCat
	}
	return x, nil
}

func (s *service) addSub(ctx context.Context, owner string, in subInput) (subscription, error) {
	c, err := s.loadCats(ctx, owner)
	if err != nil {
		return subscription{}, err
	}
	x, err := s.buildSub(c, in)
	if err != nil {
		return x, err
	}
	x.ID, err = s.store.addSub(ctx, owner, x)
	s.charges.Soon(noticeDelay)
	return x, err
}

func (s *service) updateSub(ctx context.Context, owner string, id int64, in subInput) (subscription, error) {
	c, err := s.loadCats(ctx, owner)
	if err != nil {
		return subscription{}, err
	}
	old, err := s.store.subscription(ctx, owner, id)
	if err != nil {
		return old, err
	}
	x, err := s.buildSub(c, in)
	if err != nil {
		return x, err
	}
	x.ID = id
	if x.Next.Equal(old.Next) {
		x.Notified = old.Notified
		if old.Period == x.Period && old.Anchor > 0 {
			x.Anchor = old.Anchor // el día de cobro de siempre, aunque este mes sea más corto
		}
	}
	err = s.store.updateSub(ctx, owner, x)
	s.charges.Soon(noticeDelay)
	return x, err
}

// chargeSub registra un cobro: apunta el gasto (con la fecha del cobro, o la
// de hoy si se registra antes) y pasa al siguiente.
func (s *service) chargeSub(ctx context.Context, owner string, id int64) (movement, subscription, error) {
	c, err := s.loadCats(ctx, owner)
	if err != nil {
		return movement{}, subscription{}, err
	}
	x, err := s.store.subscription(ctx, owner, id)
	if err != nil {
		return movement{}, x, err
	}
	m, x := s.chargeOf(c, x)
	if m.ID, err = s.store.charge(ctx, owner, x, m); err != nil {
		return m, x, err
	}
	s.checkBudgets(ctx, owner)
	s.charges.Soon(noticeDelay)
	return m, x, nil
}

// chargeOf es el gasto de un cobro y cómo queda la suscripción.
func (s *service) chargeOf(c cats, x subscription) (movement, subscription) {
	day := x.Next
	if today := s.today(); day.After(today) {
		day = today
	}
	m := movement{Day: day, CatID: x.CatID, movData: movData{Kind: kindExpense, Cents: x.Cents, Concept: x.Name, Account: x.Account,
		Origin: originSub, SubID: x.ID, SubUID: x.UID}}
	if _, ok := c.byID[m.CatID]; !ok {
		m.CatID = c.fallback(kindExpense)
	}
	x.Next, x.Notified = x.after(x.Next), time.Time{}
	return m, x
}

// subsCost es lo que cuestan al mes y al año todas las suscripciones, en céntimos sin
// redondear: se redondea al enseñarlo.
func subsCost(list []subscription) (month, year float64) {
	for _, x := range list {
		month += x.Monthly()
	}
	return month, month * 12
}

// ---- Resúmenes ----

// catSpend es lo de una categoría en un mes.
type catSpend struct {
	ID     int64
	Name   string
	Spent  int64 // gastos
	Income int64 // ingresos
	Budget int64
	Prev   int64 // gastos del mes anterior
	Count  int
}

// Over dice si se ha pasado del presupuesto.
func (c catSpend) Over() bool { return c.Budget > 0 && c.Spent > c.Budget }

func (c catSpend) Left() int64       { return c.Budget - c.Spent } // negativo, lo que se ha pasado
func (c catSpend) Used() float64     { return percent(c.Spent, c.Budget) }
func (c catSpend) Diff() int64       { return c.Spent - c.Prev }
func (c catSpend) DiffPct() float64  { return percent(c.Diff(), c.Prev) }
func (c catSpend) DiffClass() string { return spendClass(float64(c.Diff()), 1) }

func percent(part, of int64) float64 { return float64(part) / float64(of) * 100 }

type monthTotal struct {
	Month            time.Time
	Expenses, Income int64
}

type summary struct {
	Month                     time.Time
	Expenses, Income, Balance int64
	PrevExpenses, PrevIncome  int64
	Budget, BudgetSpent       int64 // la suma de los presupuestos y lo gastado en esas categorías
	ByCat                     []catSpend
	History                   []monthTotal // los últimos 6 meses, del más antiguo a este
	Movs                      []movement   // los del mes
}

func (s *summary) Used() float64 { return percent(s.BudgetSpent, s.Budget) }

const historyMonths = 6

// summarize hace las cuentas de un mes con los movimientos de los meses de
// alrededor.
func summarize(c cats, movs []movement, month time.Time) *summary {
	month = fmtes.MonthOf(month)
	prev := month.AddDate(0, -1, 0)
	sum := &summary{Month: month}
	by := map[int64]*catSpend{}
	get := func(id int64) *catSpend {
		if _, ok := c.byID[id]; !ok {
			id = 0
		}
		if by[id] == nil {
			by[id] = &catSpend{ID: id, Name: c.name(id), Budget: c.byID[id].Budget}
		}
		return by[id]
	}
	for _, x := range c.list {
		if x.Budget > 0 {
			get(x.ID)
		}
	}
	for i := historyMonths - 1; i >= 0; i-- {
		sum.History = append(sum.History, monthTotal{Month: month.AddDate(0, -i, 0)})
	}
	for _, m := range movs {
		mm := fmtes.MonthOf(m.Day)
		for i := range sum.History {
			if h := &sum.History[i]; !h.Month.Equal(mm) {
				continue
			} else if m.Kind == kindIncome {
				h.Income += m.Cents
			} else {
				h.Expenses += m.Cents
			}
		}
		switch {
		case mm.Equal(month):
			sum.Movs = append(sum.Movs, m)
			cs := get(m.CatID)
			cs.Count++
			if m.Kind == kindIncome {
				cs.Income += m.Cents
				sum.Income += m.Cents
			} else {
				cs.Spent += m.Cents
				sum.Expenses += m.Cents
			}
		case mm.Equal(prev):
			if m.Kind == kindIncome {
				sum.PrevIncome += m.Cents
			} else {
				sum.PrevExpenses += m.Cents
				get(m.CatID).Prev += m.Cents
			}
		}
	}
	sum.Balance = sum.Income - sum.Expenses
	for _, cs := range by {
		if cs.Budget > 0 {
			sum.Budget += cs.Budget
			sum.BudgetSpent += cs.Spent
		}
		sum.ByCat = append(sum.ByCat, *cs)
	}
	// Primero lo que más se ha gastado; luego lo que solo tiene presupuesto o ingresos.
	slices.SortStableFunc(sum.ByCat, func(a, b catSpend) int {
		return cmp.Or(cmp.Compare(b.Spent, a.Spent), cmp.Compare(b.Budget, a.Budget), cmp.Compare(b.Income, a.Income),
			cmp.Compare(textx.Fold(a.Name), textx.Fold(b.Name)))
	})
	return sum
}

// monthSummary son las cuentas de un mes de una persona.
func (s *service) monthSummary(ctx context.Context, owner string, month time.Time) (*summary, cats, error) {
	c, err := s.loadCats(ctx, owner)
	if err != nil {
		return nil, c, err
	}
	month = fmtes.MonthOf(month)
	movs, err := s.store.movements(ctx, owner, month.AddDate(0, -(historyMonths-1), 0), month.AddDate(0, 1, 0))
	if err != nil {
		return nil, c, err
	}
	return summarize(c, movs, month), c, nil
}

// ---- Avisos ----

// checkBudgets es budgetNotices después de guardar algo: si falla, lo guardado sigue
// guardado (en una operación, porque va en un punto aparte de su transacción), y se repite
// con lo de cada día.
func (s *service) checkBudgets(ctx context.Context, owner string) {
	err := pgx.BeginFunc(ctx, s.store.db, func(tx pgx.Tx) error { return s.in(tx, s.now()).budgetNotices(ctx, owner) })
	if err != nil {
		s.log.Warn("gastos: presupuestos", "err", app.Cause(err))
	}
}

// budgetNotices avisa de las categorías que han pasado su presupuesto este mes (una vez
// al mes por categoría).
func (s *service) budgetNotices(ctx context.Context, owner string) error {
	list, err := s.store.categories(ctx, owner)
	if err != nil {
		return err
	}
	c := newCats(list)
	if !slices.ContainsFunc(list, func(x category) bool { return x.Budget > 0 }) {
		return nil
	}
	now := s.now()
	month := fmtes.MonthOf(fmtes.Day(now))
	movs, err := s.store.movements(ctx, owner, month, month.AddDate(0, 1, 0))
	if err != nil {
		return err
	}
	sum := summarize(c, movs, month)
	for _, cs := range sum.ByCat {
		x, ok := c.byID[cs.ID]
		if !ok || !cs.Over() || x.Warned == isoMonth(month) {
			continue
		}
		text := "⚠️ Has pasado el presupuesto de " + x.Name + " de " + fmtes.Month(month) + ": llevas " + euros(cs.Spent) + " de " +
			euros(cs.Budget) + " (" + fmtes.Pct(cs.Used()) + ")."
		x.Warned = isoMonth(month)
		if err := s.store.updateCategory(ctx, owner, x); err != nil {
			return err
		}
		if err := s.store.addNotice(ctx, owner, text, now); err != nil {
			return err
		}
	}
	return nil
}

// subNotices avisa de los cobros que llegan en los días de aviso de cada
// suscripción (una vez por cobro).
func (s *service) subNotices(ctx context.Context, owner string) error {
	list, err := s.store.subscriptions(ctx, owner)
	if err != nil {
		return err
	}
	now := s.now()
	today := fmtes.Day(now)
	for _, x := range list {
		if x.Notice < 0 || x.Next.Before(today) || x.Next.After(today.AddDate(0, 0, x.Notice)) || x.Notified.Equal(x.Next) {
			continue
		}
		when := whenDay(x.Next, today)
		if when == "hoy" || when == "mañana" {
			when += " (" + fmtes.ShortDate(x.Next, today) + ")"
		}
		text := "🔔 " + x.Name + ": cobro de " + euros(x.Cents) + " " + when + "."
		x.Notified = x.Next
		if err := s.store.updateSub(ctx, owner, x); err != nil {
			return err
		}
		if err := s.store.addNotice(ctx, owner, text, now); err != nil {
			return err
		}
	}
	return nil
}

// ---- Resumen de la mañana ----

// todayLines son las líneas de Gastos para el resumen de la mañana de la
// Agenda: los cobros de hoy y de los próximos días (y los que quedaron sin
// registrar) y, si se ha pasado alguno, el estado de los presupuestos. Sin
// nada que contar, ninguna. No da de alta la cuenta.
func (s *service) todayLines(ctx context.Context, owner string) ([]string, error) {
	today := s.today()
	subs, err := s.store.subscriptions(ctx, owner)
	if err != nil {
		return nil, err
	}
	var lines []string
	byDay := map[time.Time][]string{}
	var days []time.Time
	var late []string
	for _, x := range subs {
		item := x.Name + " " + euros(x.Cents)
		switch {
		case x.Next.Before(today) && !x.Next.Before(today.AddDate(0, 0, -14)):
			late = append(late, item+" (era "+whenDay(x.Next, today)+")")
		case !x.Next.Before(today) && !x.Next.After(today.AddDate(0, 0, 3)):
			if byDay[x.Next] == nil {
				days = append(days, x.Next)
			}
			byDay[x.Next] = append(byDay[x.Next], item)
		}
	}
	slices.SortFunc(days, time.Time.Compare)
	for _, d := range days {
		w := whenDay(d, today)
		lines = append(lines, "Cobro "+w+": "+strings.Join(byDay[d], " · ")+".")
	}
	if len(late) > 0 {
		lines = append(lines, "Sin registrar: "+strings.Join(late, " · ")+".")
	}

	list, err := s.store.categories(ctx, owner)
	if err != nil {
		return nil, err
	}
	month := fmtes.MonthOf(today)
	movs, err := s.store.movements(ctx, owner, month, month.AddDate(0, 1, 0))
	if err != nil {
		return nil, err
	}
	sum := summarize(newCats(list), movs, month)
	var over []string
	for _, cs := range sum.ByCat {
		if cs.Over() {
			over = append(over, cs.Name+" "+roundEuros(cs.Spent)+" de "+roundEuros(cs.Budget))
		}
	}
	if len(over) > 0 {
		if len(over) > 3 {
			over = append(over[:3], "y "+strconv.Itoa(len(over)-3)+" más")
		}
		lines = append(lines, "Presupuesto pasado en "+fmtes.Month(month)+": "+strings.Join(over, " · ")+".")
		if sum.Budget > 0 {
			lines = append(lines, "Este mes llevas "+roundEuros(sum.Expenses)+" en gastos ("+roundEuros(sum.BudgetSpent)+" de "+roundEuros(sum.Budget)+" presupuestados).")
		}
	}
	return lines, nil
}

// ---- Tareas ----

// noticeDelay es lo que se tarda en mirar los cobros de una suscripción recién apuntada o
// cambiada. Si no cambia nada, basta una vez al día: solo dependen de la fecha.
const noticeDelay = 10 * time.Minute

// daily es lo de cada día: borrar lo antiguo y mirar los presupuestos.
func (s *service) daily(ctx context.Context) error {
	return errors.Join(s.store.purgeNotices(ctx, s.now()), s.eachOwner(ctx, (*service).purgeOld), s.reg.Purge(ctx),
		s.eachOwner(ctx, (*service).budgetNotices))
}

func (s *service) purgeOld(ctx context.Context, owner string) error {
	n, err := s.store.purgeMovements(ctx, owner, s.now())
	if n > 0 {
		s.log.Info("gastos: borrados movimientos antiguos", "n", n)
	}
	return err
}

func (s *service) chargeNotices(ctx context.Context) error {
	return s.eachOwner(ctx, (*service).subNotices)
}

// eachOwner hace algo con cada cuenta, en su transacción y con su candado cogido (en el mismo
// orden que las operaciones: si no, podrían esperarse la una a la otra). Que falle una no
// deja a las demás sin lo suyo.
func (s *service) eachOwner(ctx context.Context, do func(in *service, ctx context.Context, owner string) error) error {
	owners, err := s.store.owners(ctx)
	for _, owner := range owners {
		err = errors.Join(err, s.reg.Write(ctx, owner, func(ctx context.Context, tx pgx.Tx) error {
			return do(s.in(tx, s.now()), ctx, owner)
		}))
	}
	return err
}

// ---- Textos y fechas ----

// plain es un texto como se compara: en minúsculas, sin tildes ni signos.
func plain(s string) string { return strings.Join(textx.Words(s), " ") }

func isoMonth(m time.Time) string { return m.Format("2006-01") }

// parseMonth lee «2026-11».
func parseMonth(s string) (time.Time, error) {
	m, err := time.Parse("2006-01", strings.TrimSpace(s))
	if err != nil || m.Year() < 2000 || m.Year() > 2100 {
		return time.Time{}, errors.New("mes no válido")
	}
	return m, nil
}

// daysLeft son los días que quedan del mes después de hoy.
func daysLeft(today time.Time) int {
	return fmtes.DaysBetween(today, fmtes.MonthOf(today).AddDate(0, 1, -1))
}

// whenDay dice un día cercano en palabras: «hoy», «mañana», «el jueves 12», o «el 3 dic».
func whenDay(d, today time.Time) string {
	switch n := fmtes.DaysBetween(today, d); {
	case n == 0 || n == 1:
		return fmtes.InDays(n)
	case n > 1 && n < 7:
		return "el " + fmtes.Weekday(d) + " " + strconv.Itoa(d.Day())
	}
	return "el " + fmtes.ShortDate(d, today)
}
