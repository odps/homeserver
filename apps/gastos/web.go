package gastos

import (
	"cmp"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ops"
	"homeserver/platform/textx"
	"homeserver/platform/ui"
)

// Páginas hechas en el servidor, con formularios, que funcionan sin JavaScript: movimientos
// del mes, presupuesto, suscripciones y categorías (con sus reglas). En las URL solo van el mes
// y el id de una categoría: nada de lo que escribe la persona.

//go:embed web
var webFS embed.FS

type web struct {
	*httpx.Site
	svc *service    // las páginas leen con él
	ops *operations // y los formularios escriben con ellas
}

func addWeb(env *app.Env, o *operations) error {
	site, err := httpx.New(env, ui.App{
		Title:  "Gastos",
		Accent: ui.Accent{Light: "#1f6a66", Dark: "#72d1c8"},
		Tabs: []ui.Tab{
			{Key: "movimientos", Label: "Movimientos", Path: "/", Icon: `<path d="M9 6.5h11M9 12h11M9 17.5h11"/><path d="M4.5 6.5h.01M4.5 12h.01M4.5 17.5h.01"/>`},
			{Key: "presupuesto", Label: "Presupuesto", Path: "/presupuesto", Icon: `<path d="M4 19.5h16"/><path d="M6.5 16V11M11 16V6.5M15.5 16v-4M20 16V9"/>`},
			{Key: "suscripciones", Label: "Suscripciones", Path: "/suscripciones", Icon: `<path d="M4.5 11a7.5 7.5 0 0 1 13-4.5l2 2"/><path d="M19.5 4v4.5H15"/><path d="M19.5 13a7.5 7.5 0 0 1-13 4.5l-2-2"/><path d="M4.5 20v-4.5H9"/>`},
			{Key: "categorias", Label: "Categorías", Path: "/categorias", Icon: `<path d="M3.5 12.2V4.5a1 1 0 0 1 1-1h7.7l8.3 8.3-8.7 8.7z"/><circle cx="8.3" cy="8.3" r="1.6"/>`},
		},
		Foot: "Tus gastos, cifrados en tu servidor. Solo datos: ni mueve dinero ni aconseja.",
		Web:  webFS,
		Funcs: template.FuncMap{
			"euros": euros, "mean": meanEuros, "signed": signedEuros, "neg": func(c int64) int64 { return -c },
			"pct": fmtes.Pct, "signedpct": fmtes.SignedPct, "plural": fmtes.Plural, "meter": newMeter, "chips": newChips,
		},
		Flashes: map[string]string{
			"apuntado": "Apuntado.", "guardado": "Guardado.", "borrado": "Borrado.", "cobro": "Cobro registrado: apuntado como gasto.",
			"suscripcion": "Suscripción guardada.", "categoria": "Categoría creada.", "presupuestos": "Presupuestos guardados.",
			"regla": "Regla guardada.", "regla-borrada": "Regla borrada.",
		},
		JS: true,
	})
	if err != nil {
		return err
	}
	w := &web{site, o.svc, o}
	w.Get("/{$}", w.listPage)
	w.Post("/movimiento/nuevo", w.movNew)
	w.Get("/movimiento/{id}", w.movPage)
	w.Post("/movimiento/{id}", w.movPost)
	w.Delete("/movimiento/{id}", w.movDelete)
	w.Get("/presupuesto", w.budgetPage)
	w.Get("/suscripciones", w.subsPage)
	w.Post("/suscripcion/nueva", w.subNew)
	w.Get("/suscripcion/{id}", w.subPage)
	w.Post("/suscripcion/{id}", w.subPost)
	w.Post("/suscripcion/{id}/cobro", w.subCharge)
	w.Delete("/suscripcion/{id}", w.subDelete)
	w.Get("/categorias", w.catsPage)
	w.Post("/categorias/nueva", w.catNew)
	w.Post("/categorias/presupuestos", w.budgetsPost)
	w.Get("/categoria/{id}", w.catPage)
	w.Post("/categoria/{id}", w.catPost)
	w.Delete("/categoria/{id}", w.catDelete)
	w.Post("/reglas/nueva", w.ruleNew)
	w.Post("/regla/{id}/borrar", w.ruleDelete)
	w.Post("/api/avisos", w.notices)
	w.HandleFunc("POST /interno/hoy", w.internalToday)
	return nil
}

// ---- Mes ----

// monthView es el mes que se ve.
type monthView struct {
	ui.Months
	Key      string // «2026-11», para ?mes=
	Current  bool
	DaysLeft int
}

// viewMonth lee un mes de la dirección o de un formulario (por defecto, el de hoy; nunca
// uno futuro).
func viewMonth(s string, today time.Time) (time.Time, monthView) {
	cur := fmtes.MonthOf(today)
	m, err := parseMonth(s)
	if err != nil || m.After(cur) {
		m = cur
	}
	label := monthLabel(m)
	v := monthView{Months: ui.Months{Label: strings.ToUpper(label[:1]) + label[1:], Prev: monthQuery(m.AddDate(0, -1, 0))},
		Key: isoMonth(m), Current: m.Equal(cur), DaysLeft: daysLeft(today)}
	if !v.Current {
		v.Next = monthQuery(m.AddDate(0, 1, 0))
	}
	return m, v
}

func monthLabel(m time.Time) string { return fmtes.Month(m) + " " + strconv.Itoa(m.Year()) }

func monthQuery(m time.Time) string { return "?mes=" + isoMonth(m) }

// ---- Formatos y opciones ----

func idStr(id int64) string { return strconv.FormatInt(id, 10) }

func catOptions(c cats, sel int64) []ui.Option {
	var out []ui.Option
	for _, x := range c.list {
		out = append(out, ui.Option{Key: idStr(x.ID), Label: x.Name, Selected: x.ID == sel})
	}
	return out
}

// accounts son las cuentas o medios de pago ya usados, para el datalist.
func accounts(movs []movement, subs []subscription) []string {
	out := []string{"Tarjeta", "Efectivo", "Bizum", "Transferencia", "Domiciliación"}
	add := func(a string) {
		if a == "" || slices.Contains(out, a) {
			return
		}
		if !slices.ContainsFunc(out, func(b string) bool { return textx.Fold(a) == textx.Fold(b) }) {
			out = append(out, a)
		}
	}
	for _, m := range movs {
		add(m.Account)
	}
	for _, x := range subs {
		add(x.Account)
	}
	return out
}

// meter es la barra de lo gastado: W es su ancho sobre 100 y Mark, dónde cae el
// presupuesto si se ha pasado.
type meter struct {
	W, Mark     float64
	Over, Plain bool
}

// newMeter compara spent con budget; sin presupuesto, con most, lo que más se ha gastado
// en una categoría ese mes.
func newMeter(spent, budget, most int64) meter {
	width := func(part, of int64) float64 { return math.Round(10*percent(part, of)) / 10 }
	switch {
	case budget > 0 && spent > budget:
		return meter{W: 100, Mark: width(budget, spent), Over: true}
	case budget > 0:
		return meter{W: width(spent, budget)}
	}
	return meter{W: width(spent, max(most, 1)), Plain: true}
}

// monthBar es la barra de lo gastado con la marca de «hoy»: si la marca va por delante del
// relleno, se va bien. Las medidas son partes del ancho («47.5%»).
type monthBar struct {
	Fill, Today, Anchor, Label string // Today vacío: no es el mes de ahora, o ya se ha pasado
	Over                       bool
}

func newMonthBar(sum *summary, m monthView, today time.Time) *monthBar {
	if sum.Budget <= 0 {
		return nil
	}
	of100 := func(v float64) string { return strconv.FormatFloat(min(v, 100), 'f', 1, 64) + "%" }
	b := &monthBar{Fill: of100(sum.Used()), Label: "Gastado el " + fmtes.Pct(sum.Used()) + " del presupuesto", Over: sum.BudgetSpent > sum.Budget, Anchor: "middle"}
	if !m.Current || b.Over {
		return b
	}
	gone := percent(int64(today.Day()), int64(today.Day()+m.DaysLeft))
	b.Today, b.Label = of100(gone), b.Label+"; el mes va por el "+fmtes.Pct(gone)
	switch {
	case gone < 6:
		b.Anchor = "start"
	case gone > 94:
		b.Anchor = "end"
	}
	return b
}

// lead es la frase con la que abre el mes: lo que queda del presupuesto o, sin él, lo gastado.
func lead(sum *summary, m monthView) (text, sub string) {
	left := sum.Budget - sum.BudgetSpent
	switch {
	case sum.Budget <= 0 && m.Current:
		return "Llevas " + shortEuros(sum.Expenses), "este mes"
	case sum.Budget <= 0:
		return "Gastaste " + shortEuros(sum.Expenses), ""
	case left < 0 && m.Current:
		return "Te has pasado " + shortEuros(-left), "y quedan " + fmtes.Plural(m.DaysLeft, "día", "días")
	case left < 0:
		return "Te pasaste " + shortEuros(-left), ""
	case !m.Current:
		return "Sobraron " + shortEuros(left), ""
	case m.DaysLeft == 0:
		return "Quedan " + shortEuros(left), "para hoy, que acaba el mes"
	}
	return "Quedan " + shortEuros(left), "para " + fmtes.Plural(m.DaysLeft, "día", "días")
}

// shortEuros quita los céntimos desde 10 €, sin redondear hacia arriba: no quedan 283 € si
// son 282,90.
func shortEuros(c int64) string {
	if c < 1000 {
		return euros(c)
	}
	return fmtes.Num(float64(c/100), 0) + " €"
}

// ---- El campo que está mal ----

// fields son los nombres en los formularios de los campos de las operaciones.
var fields = map[string]string{"amount_cents": "importe", "day": "fecha", "concept": "concepto", "category": "categoria", "kind": "tipo", "account": "cuenta", "note": "nota",
	"name": "nombre", "period": "periodicidad", "next": "proximo", "notice_days": "aviso", "budget_cents": "presupuesto", "text": "texto"}

// fieldOf es el campo del formulario del que habla un error, si lo dice.
func fieldOf(err error) string {
	var e *ops.Error
	if !errors.As(err, &e) {
		return ""
	}
	return cmp.Or(fields[e.Field], e.Field)
}

// amountOf lee un importe; si no lo es, el error dice de qué campo.
func amountOf(field, s, bad string) (int64, error) {
	c, err := amount(s, bad)
	if err != nil {
		return 0, ops.Invalid(field, bad)
	}
	return c, nil
}

// ---- Movimientos ----

type listData struct {
	ui.Page
	Month monthView
	Sum   *summary
	Lead  string // «Quedan 282 €»
	Until string // «para 9 días»
	Bar   *monthBar
	Trend string
	Form  movForm
	Days  []dayGroup
	Cats  []ui.Option // el filtro
	Cat   string      // la categoría que se filtra; «0», lo que no tiene
	Only  string      // y su nombre, lo que suma y cuántos son
	Total int64
	Count int
}

type dayGroup struct {
	Day   time.Time
	Label string
	Spent int64
	Paid  int // cuántos gastos: con uno solo, su total ya se lee en la fila
	Rows  []movRow
}

type movRow struct {
	movement
	Cat string
}

// movForm son los campos de un movimiento, como se han escrito.
type movForm struct {
	ID                         int64
	Kind, Day, Amount, Concept string
	CatID                      int64
	Account, Note, Origin      string
	Open                       bool // el formulario de la lista, desplegado
	More                       bool // «Más datos», también
	Cats                       []ui.Option
	Accounts                   []string
	P                          *ui.Page // la página, por el campo que está mal
}

// setMore despliega «Más datos» si hay algo que ver ahí.
func (f *movForm) setMore(bad string, today time.Time) {
	f.More = f.ID != 0 || f.Kind == kindIncome || f.CatID != 0 || f.Account != "" || f.Note != "" || f.Day != fmtes.ISODay(today) ||
		slices.Contains([]string{"tipo", "fecha", "categoria", "cuenta", "nota"}, bad)
}

// trendOf es lo gastado frente al mes anterior: «+12 % en gastos frente a octubre». Con el
// mes a medias no se compara con uno entero: solo dice lo que se gastó en él. Sin color:
// gastar no es un error.
func trendOf(sum *summary, half bool) string {
	if sum.PrevExpenses <= 0 || sum.Expenses <= 0 {
		return ""
	}
	prev := fmtes.Month(sum.Month.AddDate(0, -1, 0))
	if half {
		return "En todo " + prev + ", " + euros(sum.PrevExpenses)
	}
	return fmtes.SignedPct(percent(sum.Expenses-sum.PrevExpenses, sum.PrevExpenses)) + " en gastos frente a " + prev
}

// byDay agrupa los movimientos por día (ya vienen del más reciente al más antiguo), con
// lo gastado en cada uno.
func byDay(c cats, list []movement, today time.Time) []dayGroup {
	var out []dayGroup
	for _, m := range list {
		if len(out) == 0 || !out[len(out)-1].Day.Equal(m.Day) {
			label := fmtes.Weekday(m.Day) + " " + fmtes.ShortDate(m.Day, today)
			if n := fmtes.DaysBetween(today, m.Day); n == 0 || n == -1 {
				label = fmtes.InDays(n)
			}
			out = append(out, dayGroup{Day: m.Day, Label: label})
		}
		g := &out[len(out)-1]
		if m.Kind == kindExpense {
			g.Spent += m.Cents
			g.Paid++
		}
		g.Rows = append(g.Rows, movRow{m, c.name(m.CatID)})
	}
	return out
}

func (w *web) listPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderList(rw, r, who, r.URL.Query().Get("mes"), movForm{Kind: kindExpense, Day: fmtes.ISODay(w.svc.today())}, nil)
}

// renderList pinta los movimientos de un mes, con el formulario para apuntar (con lo
// escrito y el error, si vuelve de uno).
func (w *web) renderList(rw http.ResponseWriter, r *http.Request, who app.Identity, mes string, f movForm, bad error) error {
	today := w.svc.today()
	month, view := viewMonth(mes, today)
	sum, c, err := w.svc.monthSummary(r.Context(), who.User, month)
	if err != nil {
		return err
	}
	subs, err := w.svc.store.subscriptions(r.Context(), who.User)
	if err != nil {
		return err
	}
	f.Open = bad != nil || len(sum.Movs) == 0 && view.Current
	f.Cats, f.Accounts = catOptions(c, f.CatID), accounts(sum.Movs, subs)
	f.setMore(fieldOf(bad), today)
	d := &listData{Page: ui.Page{Tab: "movimientos", Error: bad, Field: fieldOf(bad)}, Month: view, Sum: sum, Trend: trendOf(sum, view.Current && view.DaysLeft > 0), Form: f, Bar: newMonthBar(sum, view, today)}
	d.Form.P = &d.Page
	d.Lead, d.Until = lead(sum, view)
	if !view.Current {
		d.Title = monthLabel(month)
	}
	list := sum.Movs
	cat, err := strconv.ParseInt(r.URL.Query().Get("cat"), 10, 64)
	if err == nil && cat >= 0 {
		list = nil
		for _, m := range sum.Movs {
			if m.CatID == cat || cat == 0 && c.byID[m.CatID].ID == 0 {
				list = append(list, m)
				d.Total += m.Signed()
			}
		}
		d.Cat, d.Only, d.Count = idStr(cat), c.name(cat), len(list)
	}
	d.Cats, d.Days = catOptions(c, cat), byDay(c, list, today)
	return w.Render(rw, r, "movimientos.html", d)
}

// readMov lee el formulario de un movimiento.
func readMov(r *http.Request) (movForm, movementCreateIn, error) {
	f := movForm{Kind: r.PostForm.Get("tipo"), Day: r.PostForm.Get("fecha"), Amount: r.PostForm.Get("importe"), Concept: r.PostForm.Get("concepto"),
		CatID: httpx.FormID(r, "categoria"), Account: r.PostForm.Get("cuenta"), Note: r.PostForm.Get("nota")}
	in := movementCreateIn{Kind: apiName(kindNames, f.Kind), Concept: f.Concept, Account: f.Account, Note: f.Note}
	day, err := fmtes.ParseDay(f.Day)
	if err != nil {
		return f, in, ops.Invalid("day", "La fecha no es válida.")
	}
	in.Day = fmtes.ISODay(day)
	if strings.TrimSpace(f.Amount) == "" {
		return f, in, ops.Invalid("amount_cents", "Falta el importe.")
	}
	in.AmountCents, err = amountOf("importe", f.Amount, "El importe no es un número.")
	return f, in, err
}

// apiName es el nombre en las operaciones de una opción de un formulario. Lo que no es
// ninguna sigue igual, y lo rechaza la operación.
func apiName(n names, option string) string { return cmp.Or(n[option], option) }

// category es cómo se dice en las operaciones la categoría elegida en un formulario.
func (w *web) category(r *http.Request, who app.Identity, id int64) (string, error) {
	if id == 0 {
		return "", nil
	}
	uid, err := w.svc.store.uidOf(r.Context(), "categories", who.User, id)
	if errors.Is(err, app.ErrNotFound) {
		return "-", nil // no es ninguna, ni por su nombre: lo dirá la operación
	}
	return uid, err
}

// monthOf es la dirección del mes de un movimiento.
func monthOf(day string) string { return "/?mes=" + day[:len("2006-01")] }

func (w *web) movNew(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	f, in, err := readMov(r)
	if err == nil {
		in.Category, err = w.category(r, who, f.CatID)
	}
	var out movementCreated
	if err == nil {
		out, err = w.ops.movCreate.Do(r.Context(), who, in)
	}
	if err != nil {
		return w.renderList(rw, r, who, r.PostForm.Get("mes"), f, err)
	}
	return httpx.Back(rw, r, monthOf(out.Movement.Day), "apuntado")
}

func (w *web) movPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	m, err := w.svc.store.movement(r.Context(), who.User, httpx.ID(r))
	if err != nil {
		return err
	}
	return w.renderMov(rw, r, who, movForm{Kind: m.Kind, Day: fmtes.ISODay(m.Day), Amount: inputEuros(m.Cents), Concept: m.Concept, CatID: m.CatID,
		Account: m.Account, Note: m.Note, Origin: m.Origin}, nil)
}

func (w *web) renderMov(rw http.ResponseWriter, r *http.Request, who app.Identity, f movForm, bad error) error {
	c, err := w.svc.loadCats(r.Context(), who.User)
	if err != nil {
		return err
	}
	today := w.svc.today()
	movs, err := w.svc.store.movements(r.Context(), who.User, fmtes.MonthOf(today).AddDate(0, -3, 0), time.Time{})
	if err != nil {
		return err
	}
	f.ID, f.Cats, f.Accounts = httpx.ID(r), catOptions(c, f.CatID), accounts(movs, nil)
	day, _ := fmtes.ParseDay(f.Day)
	_, month := viewMonth(isoMonth(day), today)
	f.setMore("", today)
	d := &struct {
		ui.Page
		Month monthView
		Form  movForm
	}{ui.Page{Tab: "movimientos", Title: "Editar movimiento", Error: bad, Field: fieldOf(bad)}, month, f}
	d.Form.P = &d.Page
	return w.Render(rw, r, "movimiento.html", d)
}

func (w *web) movPost(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	f, in, err := readMov(r)
	var uid string
	if err == nil {
		uid, err = w.svc.store.uidOf(r.Context(), "movements", who.User, httpx.ID(r))
	}
	if err == nil {
		in.Category, err = w.category(r, who, f.CatID)
	}
	var out movementOut
	if err == nil {
		out, err = w.ops.movUpdate.Do(r.Context(), who, movementUpdateIn{ID: uid, Kind: in.Kind, AmountCents: in.AmountCents, Concept: in.Concept, Day: in.Day,
			Category: in.Category, Account: in.Account, Note: in.Note})
	}
	if err != nil {
		return w.renderMov(rw, r, who, f, err)
	}
	return httpx.Back(rw, r, monthOf(out.Movement.Day), "guardado")
}

func (w *web) movDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	m, err := w.svc.store.movement(r.Context(), who.User, httpx.ID(r))
	if err == nil {
		_, err = w.ops.movDelete.Do(r.Context(), who, rowIn{ID: m.UID})
	}
	if err != nil {
		return err
	}
	return httpx.Back(rw, r, "/"+monthQuery(m.Day), "borrado")
}

// ---- Presupuesto ----

type budgetData struct {
	ui.Page
	Month        monthView
	Sum          *summary
	Bar          *monthBar
	Left         int64  // lo que queda; negativo, lo que se ha pasado
	Loose        int64  // lo gastado en categorías sin presupuesto
	Most         int64  // lo que más se ha gastado en una categoría
	Prev         string // el nombre del mes anterior
	Rows, Versus []catSpend
	Chart        *ui.BarChart
}

func budgetOf(sum *summary, m monthView) *budgetData {
	d := &budgetData{Page: ui.Page{Tab: "presupuesto", Title: "Presupuesto"}, Sum: sum, Left: sum.Budget - sum.BudgetSpent,
		Loose: sum.Expenses - sum.BudgetSpent, Prev: fmtes.Month(sum.Month.AddDate(0, -1, 0))}
	for _, cs := range sum.ByCat {
		d.Most = max(d.Most, cs.Spent)
		if cs.Spent > 0 || cs.Budget > 0 {
			d.Rows = append(d.Rows, cs)
		}
		if cs.Spent > 0 || cs.Prev > 0 {
			d.Versus = append(d.Versus, cs)
		}
	}
	chart := ui.Bars{Label: "Gastos e ingresos de los últimos meses, en euros", Note: trendOf(sum, m.Current && m.DaysLeft > 0),
		Series: []ui.Series{{Name: "Gastos", Class: "accent"}, {Name: "Ingresos", Class: "in"}}, Tick: tickLabel, Value: fmtes.Euros}
	for _, h := range sum.History {
		chart.Groups = append(chart.Groups, ui.BarGroup{Label: fmtes.MonthShort(h.Month), Title: monthLabel(h.Month), Now: h.Month.Equal(sum.Month),
			Values: []float64{toEuros(h.Expenses), toEuros(h.Income)}})
	}
	d.Chart = chart.Chart()
	return d
}

// tickLabel escribe un valor del eje, corto: «1.500», «15 k».
func tickLabel(v float64) string {
	switch {
	case v >= 1e6:
		return fmtes.Num(v/1e6, 0) + " M"
	case v >= 10000:
		return fmtes.Num(v/1000, 0) + " k"
	}
	return fmtes.Num(v, 0)
}

func (w *web) budgetPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	today := w.svc.today()
	month, view := viewMonth(r.URL.Query().Get("mes"), today)
	sum, _, err := w.svc.monthSummary(r.Context(), who.User, month)
	if err != nil {
		return err
	}
	d := budgetOf(sum, view)
	d.Month, d.Bar = view, newMonthBar(sum, view, today)
	return w.Render(rw, r, "presupuesto.html", d)
}

// ---- Suscripciones ----

type subsData struct {
	ui.Page
	Subs        []subRow
	Month, Year float64 // lo que cuestan todas (subsCost)
	Form        subForm
}

type subRow struct {
	subscription
	Cat, Every, Short, When, Ahead string
	Due, Late                      bool // toca hoy, y quedó sin registrar
}

// subForm son los campos de una suscripción, como se han escrito.
type subForm struct {
	ID                                 int64
	Name, Amount, Period, Next, Notice string // Notice vacío: sin aviso
	CatID                              int64
	Account, Note                      string
	Monthly, After                     string // lo que cuesta al mes y el cobro de después
	Cats, Periods                      []ui.Option
	Accounts                           []string
	P                                  *ui.Page // la página, por el campo que está mal
}

// fill pone las listas de los campos.
func (f *subForm) fill(c cats, subs []subscription) {
	f.Cats, f.Accounts = catOptions(c, f.CatID), accounts(nil, subs)
	for _, p := range periods {
		f.Periods = append(f.Periods, ui.Option{Key: p.Key, Label: p.Label, Selected: p.Key == f.Period})
	}
}

func subRows(c cats, list []subscription, today time.Time) []subRow {
	var out []subRow
	for _, x := range list {
		n := fmtes.DaysBetween(today, x.Next)
		p, _ := periodOf(x.Period)
		row := subRow{subscription: x, Cat: c.name(x.CatID), Every: p.Label, Short: fmtes.ShortDate(x.Next, today), When: fmtes.InDays(n), Due: n == 0, Late: n < 0}
		switch {
		case x.Notice < 0:
			row.Ahead = "sin aviso"
		case x.Notice == 0:
			row.Ahead = "aviso el mismo día"
		default:
			row.Ahead = "aviso " + fmtes.Plural(x.Notice, "día", "días") + " antes"
		}
		out = append(out, row)
	}
	return out
}

func (w *web) subsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderSubs(rw, r, who, nil, nil)
}

func (w *web) renderSubs(rw http.ResponseWriter, r *http.Request, who app.Identity, f *subForm, bad error) error {
	c, err := w.svc.loadCats(r.Context(), who.User)
	if err != nil {
		return err
	}
	list, err := w.svc.store.subscriptions(r.Context(), who.User)
	if err != nil {
		return err
	}
	today := w.svc.today()
	if f == nil {
		f = &subForm{Period: "mensual", Next: fmtes.ISODay(today), Notice: "3", CatID: c.byKey[keySubs].ID}
	}
	f.fill(c, list)
	d := &subsData{Page: ui.Page{Tab: "suscripciones", Title: "Suscripciones", Error: bad, Field: fieldOf(bad)}, Subs: subRows(c, list, today), Form: *f}
	d.Form.P = &d.Page
	d.Month, d.Year = subsCost(list)
	return w.Render(rw, r, "suscripciones.html", d)
}

// readSub lee el formulario de una suscripción.
func readSub(r *http.Request) (*subForm, subscriptionCreateIn, error) {
	f := &subForm{Name: r.PostForm.Get("nombre"), Amount: r.PostForm.Get("importe"), Period: r.PostForm.Get("periodicidad"), Next: r.PostForm.Get("proximo"),
		Notice: strings.TrimSpace(r.PostForm.Get("aviso")), CatID: httpx.FormID(r, "categoria"), Account: r.PostForm.Get("cuenta"), Note: r.PostForm.Get("nota")}
	in := subscriptionCreateIn{Name: f.Name, Period: apiName(periodNames, f.Period), Account: f.Account, Note: f.Note, NoticeDays: new(noNotice)}
	next, err := fmtes.ParseDay(f.Next)
	if err != nil {
		return f, in, ops.Invalid("next", "La fecha del próximo cobro no es válida.")
	}
	in.Next = fmtes.ISODay(next)
	if in.AmountCents, err = amountOf("importe", f.Amount, "El importe no es un número."); err != nil {
		return f, in, err
	}
	if f.Notice != "" {
		if *in.NoticeDays, err = strconv.Atoi(f.Notice); err != nil {
			return f, in, ops.Invalid("notice_days", "Los días de aviso son un número (vacío: sin aviso).")
		}
	}
	return f, in, nil
}

func (w *web) subNew(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	f, in, err := readSub(r)
	if err == nil {
		in.Category, err = w.category(r, who, f.CatID)
	}
	if err == nil {
		_, err = w.ops.subCreate.Do(r.Context(), who, in)
	}
	if err != nil {
		return w.renderSubs(rw, r, who, f, err)
	}
	return httpx.Back(rw, r, "/suscripciones", "suscripcion")
}

func (w *web) subPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	x, err := w.svc.store.subscription(r.Context(), who.User, httpx.ID(r))
	if err != nil {
		return err
	}
	f := &subForm{Name: x.Name, Amount: inputEuros(x.Cents), Period: x.Period, Next: fmtes.ISODay(x.Next), CatID: x.CatID, Account: x.Account, Note: x.Note,
		Monthly: meanEuros(x.Monthly()), After: fmtes.ShortDate(x.after(x.Next), w.svc.today())}
	if x.Notice >= 0 {
		f.Notice = strconv.Itoa(x.Notice)
	}
	return w.renderSub(rw, r, who, f, nil)
}

func (w *web) renderSub(rw http.ResponseWriter, r *http.Request, who app.Identity, f *subForm, bad error) error {
	c, err := w.svc.loadCats(r.Context(), who.User)
	if err != nil {
		return err
	}
	list, err := w.svc.store.subscriptions(r.Context(), who.User)
	if err != nil {
		return err
	}
	f.ID = httpx.ID(r)
	f.fill(c, list)
	d := &subsData{Page: ui.Page{Tab: "suscripciones", Title: "Editar suscripción", Error: bad, Field: fieldOf(bad)}, Form: *f}
	d.Form.P = &d.Page
	return w.Render(rw, r, "suscripcion.html", d)
}

func (w *web) subPost(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	f, in, err := readSub(r)
	var uid string
	if err == nil {
		uid, err = w.svc.store.uidOf(r.Context(), "subscriptions", who.User, httpx.ID(r))
	}
	if err == nil {
		in.Category, err = w.category(r, who, f.CatID)
	}
	if err == nil {
		_, err = w.ops.subUpdate.Do(r.Context(), who, subscriptionUpdateIn{ID: uid, Name: in.Name, AmountCents: in.AmountCents, Period: in.Period, Next: in.Next,
			NoticeDays: in.NoticeDays, Category: in.Category, Account: in.Account, Note: in.Note})
	}
	if err != nil {
		return w.renderSub(rw, r, who, f, err)
	}
	return httpx.Back(rw, r, "/suscripciones", "guardado")
}

func (w *web) subCharge(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	x, err := w.svc.store.subscription(r.Context(), who.User, httpx.ID(r))
	// Si el cobro que enseñaba la página ya se registró (en el móvil, o con otro toque), el
	// siguiente no se apunta sin querer. El rev, por si llega otro a la vez.
	if seen := r.PostForm.Get("proximo"); err == nil && seen != "" && seen != fmtes.ISODay(x.Next) {
		err = app.Bad("Ese cobro ya no es el que toca: puede que ya esté registrado.")
	}
	if err == nil {
		_, err = w.ops.subCharge.Do(r.Context(), who, rowIn{ID: x.UID, IfRev: ops.IfRev{Rev: x.Rev}})
	}
	if err != nil {
		return w.renderSubs(rw, r, who, nil, err)
	}
	return httpx.Back(rw, r, "/suscripciones", "cobro")
}

func (w *web) subDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	uid, err := w.svc.store.uidOf(r.Context(), "subscriptions", who.User, httpx.ID(r))
	if err == nil {
		_, err = w.ops.subDelete.Do(r.Context(), who, rowIn{ID: uid})
	}
	if err != nil {
		return err
	}
	return httpx.Back(rw, r, "/suscripciones", "borrado")
}

// ---- Categorías y reglas ----

type catsData struct {
	ui.Page
	Cats []catRow
	Form catForm
	Rule ruleForm
}

type catRow struct {
	category
	Spent int64 // este mes
	Rules []rule
	Typed string // su presupuesto en el formulario: lo escrito, si vuelve de un error
}

type catForm struct{ Name, Budget string }

type ruleForm struct {
	Text  string
	CatID int64
	Apply bool
	Cats  []ui.Option
}

// chips son las reglas para la plantilla «rulechips»; Cat es la categoría a la que
// volver al borrar una (0: a Categorías).
type chips struct {
	Base  string
	Cat   int64
	Rules []rule
}

func newChips(base string, cat int64, rules []rule) chips { return chips{base, cat, rules} }

func (w *web) catsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderCats(rw, r, who, catForm{}, ruleForm{}, nil)
}

func (w *web) renderCats(rw http.ResponseWriter, r *http.Request, who app.Identity, cf catForm, rf ruleForm, bad error) error {
	sum, c, err := w.svc.monthSummary(r.Context(), who.User, w.svc.today())
	if err != nil {
		return err
	}
	rules, err := w.svc.store.rules(r.Context(), who.User)
	if err != nil {
		return err
	}
	if rf.CatID == 0 {
		rf.CatID = c.byKey[keyOther].ID
	}
	rf.Cats = catOptions(c, rf.CatID)
	d := &catsData{Page: ui.Page{Tab: "categorias", Title: "Categorías", Flash: ruleFlash(r), Error: bad, Field: fieldOf(bad)}, Form: cf, Rule: rf}
	for _, x := range c.list {
		row := catRow{category: x, Rules: rulesOf(rules, x.ID), Typed: inputEuros(x.Budget)}
		if k := "p" + strconv.FormatInt(x.ID, 10); r.PostForm.Has(k) {
			row.Typed = r.PostForm.Get(k)
		}
		for _, cs := range sum.ByCat {
			if cs.ID == x.ID {
				row.Spent = cs.Spent
			}
		}
		d.Cats = append(d.Cats, row)
	}
	return w.Render(rw, r, "categorias.html", d)
}

// rulesOf son las reglas de una categoría, por orden alfabético.
func rulesOf(rules []rule, cat int64) []rule {
	var out []rule
	for _, x := range rules {
		if x.CatID == cat {
			out = append(out, x)
		}
	}
	slices.SortStableFunc(out, func(a, b rule) int { return strings.Compare(textx.Fold(a.Text), textx.Fold(b.Text)) })
	return out
}

// ruleFlash es el aviso de una regla que se ha aplicado a lo ya apuntado. Vacío, el de
// siempre.
func ruleFlash(r *http.Request) string {
	n, err := strconv.Atoi(r.URL.Query().Get("cambiados"))
	if err != nil || n <= 0 || r.URL.Query().Get("ok") != "regla" {
		return ""
	}
	return "Regla guardada y aplicada a " + fmtes.Plural(n, "movimiento ya apuntado", "movimientos ya apuntados") + "."
}

func (w *web) catNew(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	f := catForm{r.PostForm.Get("nombre"), r.PostForm.Get("presupuesto")}
	budget, err := amountOf("presupuesto", f.Budget, "El presupuesto no es un número.")
	if err == nil {
		_, err = w.ops.catCreate.Do(r.Context(), who, categoryCreateIn{f.Name, budget})
	}
	if err != nil {
		return w.renderCats(rw, r, who, f, ruleForm{}, err)
	}
	return httpx.Back(rw, r, "/categorias", "categoria")
}

// budgetsPost guarda los presupuestos de todas las categorías (campos p<id>).
func (w *web) budgetsPost(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	budgets := map[int64]int64{}
	var err error
	for k := range r.PostForm {
		id, bad := strconv.ParseInt(strings.TrimPrefix(k, "p"), 10, 64)
		if !strings.HasPrefix(k, "p") || bad != nil || id <= 0 {
			continue
		}
		if budgets[id], err = amountOf(k, r.PostForm.Get(k), "Ese presupuesto no es un número."); err != nil {
			break
		}
	}
	var c cats
	if err == nil {
		c, err = w.svc.loadCats(r.Context(), who.User)
	}
	var in budgetSetIn
	for id, v := range budgets {
		x, ok := c.byID[id]
		if err == nil && !ok {
			err = app.ErrNotFound
		}
		in.Budgets = append(in.Budgets, budgetIn{x.UID, v})
	}
	if err == nil {
		_, err = w.ops.budgetSet.Do(r.Context(), who, in)
	}
	if err != nil {
		return w.renderCats(rw, r, who, catForm{}, ruleForm{}, err)
	}
	return httpx.Back(rw, r, "/categorias", "presupuestos")
}

func (w *web) catPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderCat(rw, r, who, httpx.ID(r), nil, nil)
}

func (w *web) renderCat(rw http.ResponseWriter, r *http.Request, who app.Identity, id int64, f *catForm, bad error) error {
	c, err := w.svc.loadCats(r.Context(), who.User)
	if err != nil {
		return err
	}
	x, ok := c.byID[id]
	if !ok {
		return app.ErrNotFound
	}
	if f == nil {
		f = &catForm{x.Name, inputEuros(x.Budget)}
	}
	rules, err := w.svc.store.rules(r.Context(), who.User)
	if err != nil {
		return err
	}
	movs, err := w.svc.store.movements(r.Context(), who.User, time.Time{}, time.Time{})
	if err != nil {
		return err
	}
	n := 0
	for _, m := range movs {
		if m.CatID == id {
			n++
		}
	}
	return w.Render(rw, r, "categoria.html", &struct {
		ui.Page
		catRow
		Form  catForm
		Count int
	}{ui.Page{Tab: "categorias", Title: x.Name, Flash: ruleFlash(r), Error: bad, Field: fieldOf(bad)}, catRow{category: x, Rules: rulesOf(rules, id)}, *f, n})
}

func (w *web) catPost(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	f := &catForm{r.PostForm.Get("nombre"), r.PostForm.Get("presupuesto")}
	budget, err := amountOf("presupuesto", f.Budget, "El presupuesto no es un número.")
	var uid string
	if err == nil {
		uid, err = w.svc.store.uidOf(r.Context(), "categories", who.User, httpx.ID(r))
	}
	if err == nil {
		_, err = w.ops.catUpdate.Do(r.Context(), who, categoryUpdateIn{ID: uid, Name: f.Name, BudgetCents: budget})
	}
	if err != nil {
		return w.renderCat(rw, r, who, httpx.ID(r), f, err)
	}
	return httpx.Back(rw, r, "/categorias", "guardado")
}

func (w *web) catDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	uid, err := w.svc.store.uidOf(r.Context(), "categories", who.User, httpx.ID(r))
	if err == nil {
		_, err = w.ops.catDelete.Do(r.Context(), who, rowIn{ID: uid})
	}
	if err != nil {
		return err
	}
	return httpx.Back(rw, r, "/categorias", "borrado")
}

func (w *web) ruleNew(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	f := ruleForm{Text: r.PostForm.Get("texto"), CatID: httpx.FormID(r, "categoria"), Apply: r.PostForm.Get("aplicar") == "1"}
	to, one := "/categorias", r.PostForm.Get("desde") == "categoria"
	if one {
		to = "/categoria/" + idStr(f.CatID)
	}
	cat, err := w.category(r, who, f.CatID)
	var out ruleCreated
	if err == nil {
		out, err = w.ops.ruleNew.Do(r.Context(), who, ruleCreateIn{f.Text, cat, f.Apply})
	}
	switch {
	case err != nil && one:
		return w.renderCat(rw, r, who, f.CatID, nil, err)
	case err != nil:
		return w.renderCats(rw, r, who, catForm{}, f, err)
	case out.Changed > 0:
		to += "?cambiados=" + strconv.Itoa(out.Changed)
	}
	return httpx.Back(rw, r, to+"#reglas", "regla")
}

func (w *web) ruleDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	uid, err := w.svc.store.uidOf(r.Context(), "rules", who.User, httpx.ID(r))
	if err == nil {
		_, err = w.ops.ruleDel.Do(r.Context(), who, idIn{uid})
	}
	if err != nil {
		return err
	}
	to := "/categorias#reglas"
	if cat := httpx.FormID(r, "categoria"); cat > 0 {
		to = "/categoria/" + idStr(cat) + "#reglas"
	}
	return httpx.Back(rw, r, to, "regla-borrada")
}

// ---- Para la pasarela y la Agenda ----

// notices es POST /api/avisos: entrega a la pasarela los avisos pendientes y los da por
// entregados. No es un GET porque pedirlo los gasta: un enlace o una imagen de otra
// página no deben poder hacerlo.
func (w *web) notices(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	list, err := w.svc.store.takeNotices(r.Context(), who.User, w.svc.now())
	if err != nil {
		return err
	}
	return httpx.JSON(rw, list)
}

// internalToday es POST /interno/hoy, solo para la Agenda (por 127.0.0.1, sin pasar por
// la pasarela): las líneas del resumen de la mañana. El usuario va en el cuerpo, no en la
// URL.
func (w *web) internalToday(rw http.ResponseWriter, r *http.Request) {
	if !app.Internal(r) {
		http.Error(rw, "solo para las apps del servidor", http.StatusForbidden)
		return
	}
	var in struct {
		User string `json:"usuario"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil || in.User == "" {
		http.Error(rw, "petición no válida", http.StatusBadRequest)
		return
	}
	lines, err := w.svc.todayLines(r.Context(), in.User)
	if err != nil {
		w.Fail(rw, r, "resumen de hoy", err)
		return
	}
	httpx.JSON(rw, map[string][]string{"lineas": append([]string{}, lines...)})
}
