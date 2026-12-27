package gastos

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/ops"
	"homeserver/platform/textx"
)

// Todo lo que se puede hacer en Gastos, definido una vez (platform/ops): lo usan los
// formularios de la web, la API y el asistente. Las cuentas las hace el programa: la IA solo
// las cuenta. Solo datos: nada de consejos sobre qué hacer con el dinero.
//
// Lo que crea o cambia algo lo devuelve en un campo con el nombre de su entidad. Los campos y
// sus valores van en inglés, como en toda la API; lo guardado sigue en español.

// ---- Lo que sale ----

type movementDTO struct {
	ID             string `json:"id"`
	Rev            int64  `json:"rev"`
	Day            string `json:"day"`
	Kind           string `json:"kind" jsonschema:"expense (gasto) o income (ingreso)"`
	AmountCents    int64  `json:"amount_cents" jsonschema:"siempre positivo"`
	Concept        string `json:"concept"`
	CategoryID     string `json:"category_id,omitempty" agent:"-"`
	Category       string `json:"category,omitempty" jsonschema:"su nombre; falta si no tiene, y siempre en changes"`
	Account        string `json:"account,omitempty" jsonschema:"cuenta o medio de pago"`
	Note           string `json:"note,omitempty"`
	Origin         string `json:"origin" jsonschema:"quién lo apuntó: person, assistant o subscription (el cobro de una suscripción)"`
	SubscriptionID string `json:"subscription_id,omitempty" agent:"-" jsonschema:"la suscripción de la que salió, que puede estar ya borrada"`
}

type categoryDTO struct {
	ID          string `json:"id"`
	Rev         int64  `json:"rev"`
	Name        string `json:"name"`
	Key         string `json:"key,omitempty" agent:"-" jsonschema:"la de serie que es; falta en las suyas"`
	BudgetCents int64  `json:"budget_cents" jsonschema:"presupuesto al mes; 0, sin presupuesto"`
}

type ruleDTO struct {
	ID         string `json:"id"`
	Rev        int64  `json:"rev"`
	Text       string `json:"text"`
	CategoryID string `json:"category_id" agent:"-"`
}

type subscriptionDTO struct {
	ID           string `json:"id"`
	Rev          int64  `json:"rev"`
	Name         string `json:"name"`
	AmountCents  int64  `json:"amount_cents" jsonschema:"de cada cobro"`
	Period       string `json:"period" jsonschema:"weekly, monthly, every_2_months, quarterly, every_6_months o yearly"`
	Next         string `json:"next" jsonschema:"el próximo cobro"`
	NoticeDays   int    `json:"notice_days" jsonschema:"días antes del cobro en que avisa; -1, sin aviso"`
	CategoryID   string `json:"category_id,omitempty" agent:"-"`
	Category     string `json:"category,omitempty" jsonschema:"su nombre; falta si no tiene, y siempre en changes"`
	Account      string `json:"account,omitempty"`
	Note         string `json:"note,omitempty"`
	MonthCents   int64  `json:"month_cents" jsonschema:"lo que cuesta al mes, de media"`
	Unregistered bool   `json:"unregistered,omitzero" jsonschema:"el cobro ya ha pasado y no se ha registrado; depende del día, así que no va en changes"`
}

type budgetLine struct {
	Category    string  `json:"category"`
	SpentCents  int64   `json:"spent_cents"`
	BudgetCents int64   `json:"budget_cents"`
	LeftCents   int64   `json:"left_cents" jsonschema:"lo que queda; negativo, lo que se ha pasado"`
	UsedPct     float64 `json:"used_pct"`
	Over        bool    `json:"over"`
}

type monthDTO struct {
	Month         string `json:"month"`
	ExpensesCents int64  `json:"expenses_cents"`
	IncomeCents   int64  `json:"income_cents"`
}

type categorySummary struct {
	CategoryID     string   `json:"category_id,omitempty" agent:"-"`
	Category       string   `json:"category"`
	Movements      int      `json:"movements"`
	SpentCents     int64    `json:"spent_cents"`
	IncomeCents    int64    `json:"income_cents,omitzero"`
	PrevSpentCents int64    `json:"prev_spent_cents" jsonschema:"lo gastado el mes anterior"`
	BudgetCents    int64    `json:"budget_cents,omitzero"`
	LeftCents      *int64   `json:"left_cents,omitempty" jsonschema:"lo que queda del presupuesto; negativo, lo que se ha pasado"`
	UsedPct        *float64 `json:"used_pct,omitempty"`
	Over           bool     `json:"over,omitzero"`
}

type monthSummaryOut struct {
	Month              string            `json:"month"`
	ExpensesCents      int64             `json:"expenses_cents"`
	IncomeCents        int64             `json:"income_cents"`
	BalanceCents       int64             `json:"balance_cents" jsonschema:"ingresos menos gastos"`
	Previous           monthDTO          `json:"previous" jsonschema:"el mes anterior"`
	ExpensesChangePct  *float64          `json:"expenses_change_pct,omitempty" jsonschema:"los gastos frente al mes anterior"`
	BudgetCents        int64             `json:"budget_cents" jsonschema:"la suma de los presupuestos; 0, no hay"`
	BudgetSpentCents   int64             `json:"budget_spent_cents" jsonschema:"lo gastado en las categorías que tienen presupuesto"`
	BudgetLeftCents    int64             `json:"budget_left_cents"`
	DaysLeft           *int              `json:"days_left,omitempty" jsonschema:"días que quedan del mes; solo en el de hoy"`
	Categories         []categorySummary `json:"categories" jsonschema:"de la que más se ha gastado a la que menos"`
	Months             []monthDTO        `json:"months" jsonschema:"los últimos 6 meses, del más antiguo a este"`
	SubscriptionsCents int64             `json:"subscriptions_month_cents" jsonschema:"lo que cuestan las suscripciones al mes, de media"`
}

type (
	movementOut struct {
		Movement movementDTO `json:"movement"`
	}
	movementCreated struct {
		Movement movementDTO `json:"movement"`
		Budget   *budgetLine `json:"budget,omitempty" jsonschema:"cómo va el presupuesto de su categoría, si es un gasto de este mes y lo tiene"`
	}
	movementPage struct {
		ops.Page[movementDTO]
		Month         string `json:"month"`
		Total         int    `json:"total" jsonschema:"cuántos son en todas las páginas"`
		ExpensesCents int64  `json:"expenses_cents" jsonschema:"lo que suman los gastos de todas las páginas"`
		IncomeCents   int64  `json:"income_cents"`
	}
	categoryOut struct {
		Category categoryDTO `json:"category"`
	}
	categoriesOut struct {
		Categories []categoryDTO `json:"categories"`
	}
	ruleCreated struct {
		Rule    ruleDTO `json:"rule"`
		Changed int     `json:"changed" jsonschema:"a cuántos movimientos ya apuntados ha cambiado la categoría"`
	}
	subscriptionOut struct {
		Subscription subscriptionDTO `json:"subscription"`
	}
	subscriptionPage struct {
		ops.Page[subscriptionDTO]
		MonthCents int64 `json:"month_cents" jsonschema:"lo que cuestan todas al mes, de media"`
		YearCents  int64 `json:"year_cents"`
	}
	chargeOut struct {
		Movement     movementDTO     `json:"movement"`
		Subscription subscriptionDTO `json:"subscription"`
	}
)

// ---- Lo que entra ----

type (
	listIn struct {
		ops.PageIn
	}
	movementListIn struct {
		ops.PageIn
		Month    string `json:"month,omitempty" jsonschema:"AAAA-MM; vacío, el de hoy"`
		Category string `json:"category,omitempty" jsonschema:"solo los de esta categoría: su nombre o su id"`
		Text     string `json:"text,omitempty" jsonschema:"solo los que tengan esto en el concepto o la nota"`
	}
	movementCreateIn struct {
		Concept     string `json:"concept" jsonschema:"qué es: «gasolina», «Mercadona», «cena con amigos», «nómina»"`
		AmountCents int64  `json:"amount_cents" jsonschema:"el importe, siempre positivo"`
		Kind        string `json:"kind,omitempty" jsonschema:"expense (gasto, por defecto) o income (ingreso)"`
		Day         string `json:"day,omitempty" jsonschema:"AAAA-MM-DD; si no se dice, hoy"`
		Category    string `json:"category,omitempty" jsonschema:"nombre o id de una categoría suya, solo si la dice; vacía: la eligen sus reglas por el concepto"`
		Account     string `json:"account,omitempty" jsonschema:"cuenta o medio de pago, si lo dice (tarjeta, efectivo…)"`
		Note        string `json:"note,omitempty"`
	}
	// Al cambiar una fila va entera, y lo que no puede quedar vacío es obligatorio: una fecha que
	// falta no quiere decir «hoy».
	movementUpdateIn struct {
		ID string `json:"id"`
		ops.IfRev
		Concept     string `json:"concept"`
		AmountCents int64  `json:"amount_cents" jsonschema:"el importe, siempre positivo"`
		Kind        string `json:"kind" jsonschema:"expense (gasto) o income (ingreso)"`
		Day         string `json:"day" jsonschema:"AAAA-MM-DD"`
		Category    string `json:"category,omitempty" jsonschema:"nombre o id; vacía: la eligen sus reglas por el concepto"`
		Account     string `json:"account,omitempty"`
		Note        string `json:"note,omitempty"`
	}
	rowIn struct {
		ID string `json:"id"`
		ops.IfRev
	}
	idIn struct {
		ID string `json:"id"`
	}
	monthIn struct {
		Month string `json:"month,omitempty" jsonschema:"AAAA-MM; vacío, el de hoy"`
	}
	categoryCreateIn struct {
		Name        string `json:"name"`
		BudgetCents int64  `json:"budget_cents,omitzero" jsonschema:"presupuesto al mes; 0, sin presupuesto"`
	}
	categoryUpdateIn struct {
		ID string `json:"id"`
		ops.IfRev
		Name        string `json:"name"`
		BudgetCents int64  `json:"budget_cents,omitzero" jsonschema:"presupuesto al mes; 0, sin presupuesto"`
	}
	budgetSetIn struct {
		Budgets []budgetIn `json:"budgets" jsonschema:"las categorías que cambian, 60 como mucho; las demás se quedan como están"`
	}
	budgetIn struct {
		Category    string `json:"category" jsonschema:"nombre o id de la categoría"`
		BudgetCents int64  `json:"budget_cents" jsonschema:"su presupuesto al mes; 0 lo quita, salvo desde el asistente: eso se hace en la web"`
	}
	ruleCreateIn struct {
		Text     string `json:"text" jsonschema:"lo que tiene que contener el concepto"`
		Category string `json:"category" jsonschema:"a qué categoría va: su nombre o su id"`
		Apply    bool   `json:"apply,omitzero" jsonschema:"aplicarla también a lo ya apuntado en Otros o sin categoría"`
	}
	subscriptionCreateIn struct {
		Name        string `json:"name" jsonschema:"Netflix, gimnasio, seguro del coche…"`
		AmountCents int64  `json:"amount_cents" jsonschema:"de cada cobro"`
		Period      string `json:"period" jsonschema:"weekly, monthly, every_2_months, quarterly, every_6_months o yearly"`
		Next        string `json:"next" jsonschema:"AAAA-MM-DD del próximo cobro; si no lo sabe, pregúntalo"`
		NoticeDays  *int   `json:"notice_days,omitempty" jsonschema:"días antes del cobro para avisar por Telegram: 0, el mismo día; -1, sin aviso; si no se dice, 3"`
		Category    string `json:"category,omitempty" jsonschema:"nombre o id; vacía, Suscripciones"`
		Account     string `json:"account,omitempty"`
		Note        string `json:"note,omitempty"`
	}
	subscriptionUpdateIn struct {
		ID string `json:"id"`
		ops.IfRev
		Name        string `json:"name"`
		AmountCents int64  `json:"amount_cents" jsonschema:"de cada cobro"`
		Period      string `json:"period" jsonschema:"weekly, monthly, every_2_months, quarterly, every_6_months o yearly"`
		Next        string `json:"next" jsonschema:"AAAA-MM-DD del próximo cobro"`
		NoticeDays  *int   `json:"notice_days,omitempty" jsonschema:"días antes del cobro para avisar por Telegram: 0, el mismo día; -1 o nada, sin aviso"`
		Category    string `json:"category,omitempty" jsonschema:"nombre o id; vacía, Suscripciones"`
		Account     string `json:"account,omitempty"`
		Note        string `json:"note,omitempty"`
	}
)

// ---- Lo guardado y la API ----

// names une cada valor guardado con el de la API.
type names map[string]string

func (n names) stored(s string) string {
	for k, v := range n {
		if v == s {
			return k
		}
	}
	return "?" // ninguno: quien lo valida dice qué se puede poner
}

var (
	kindNames   = names{kindExpense: "expense", kindIncome: "income"}
	originNames = names{originWeb: "person", originAssistant: "assistant", originSub: "subscription"}
	periodNames = names{"semanal": "weekly", "mensual": "monthly", "bimestral": "every_2_months", "trimestral": "quarterly", "semestral": "every_6_months", "anual": "yearly"}
)

func categoryOf(x category) categoryDTO { return categoryDTO{x.UID, x.Rev, x.Name, x.Key, x.Budget} }

func ruleOf(c cats, x rule) ruleDTO { return ruleDTO{x.UID, x.Rev, x.Text, c.byID[x.CatID].UID} }

func subscriptionOf(c cats, x subscription, today time.Time) subscriptionDTO {
	return subscriptionDTO{ID: x.UID, Rev: x.Rev, Name: x.Name, AmountCents: x.Cents, Period: periodNames[x.Period], Next: fmtes.ISODay(x.Next),
		NoticeDays: max(x.Notice, -1), CategoryID: c.byID[x.CatID].UID, Category: c.byID[x.CatID].Name, Account: x.Account, Note: x.Note,
		MonthCents: int64(math.Round(x.Monthly())), Unregistered: x.Next.Before(today)}
}

// movementsOf pasa unos movimientos a la API.
func (s *service) movementsOf(ctx context.Context, owner string, c cats, list []movement) ([]movementDTO, error) {
	var subs map[int64]string // solo si hacen falta: el cobro que apuntó la versión anterior no lleva el uid
	out := make([]movementDTO, 0, len(list))
	for _, m := range list {
		if m.SubID != 0 && m.SubUID == "" {
			if subs == nil {
				all, err := s.store.subscriptions(ctx, owner)
				if err != nil {
					return nil, err
				}
				subs = map[int64]string{}
				for _, x := range all {
					subs[x.ID] = x.UID
				}
			}
			m.SubUID = subs[m.SubID]
		}
		out = append(out, movementDTO{ID: m.UID, Rev: m.Rev, Day: fmtes.ISODay(m.Day), Kind: kindNames[m.Kind], AmountCents: m.Cents, Concept: m.Concept,
			CategoryID: c.byID[m.CatID].UID, Category: c.byID[m.CatID].Name, Account: m.Account, Note: m.Note,
			Origin: cmp.Or(originNames[m.Origin], originNames[originWeb]), SubscriptionID: m.SubUID})
	}
	return out, nil
}

// ---- Las operaciones ----

// operations son las operaciones de la app; con cada Action llaman los formularios (web.go).
type operations struct {
	reg *ops.Registry
	svc *service

	movCreate *ops.Action[movementCreateIn, movementCreated]
	movUpdate *ops.Action[movementUpdateIn, movementOut]
	movDelete *ops.Action[rowIn, ops.Empty]
	catCreate *ops.Action[categoryCreateIn, categoryOut]
	catUpdate *ops.Action[categoryUpdateIn, categoryOut]
	catDelete *ops.Action[rowIn, ops.Empty]
	budgetSet *ops.Action[budgetSetIn, categoriesOut]
	ruleNew   *ops.Action[ruleCreateIn, ruleCreated]
	ruleDel   *ops.Action[idIn, ops.Empty]
	subCreate *ops.Action[subscriptionCreateIn, subscriptionOut]
	subUpdate *ops.Action[subscriptionUpdateIn, subscriptionOut]
	subCharge *ops.Action[rowIn, chargeOut]
	subDelete *ops.Action[rowIn, ops.Empty]
}

// describe da el OpenAPI, sin base de datos ni nada en marcha.
func describe() ([]byte, error) {
	return newOps(&app.Env{Name: "gastos", Title: "Gastos"}, &service{}).reg.OpenAPI()
}

func newOps(env *app.Env, svc *service) *operations {
	r := ops.New(env, svc.now, svc.ready)
	svc.reg = r
	o := &operations{reg: r, svc: svc}

	// Los nombres que dependen de otra fila (la categoría) y lo que depende del día no van en
	// changes: podrían cambiar sin que cambie esta.
	ops.AddEntity(r, "category", func(ctx context.Context, c *ops.Call, ids []string) (map[string]categoryDTO, error) {
		_, cs, err := o.load(ctx, c)
		return pick(cs.list, ids, categoryOf, func(d categoryDTO) string { return d.ID }), err
	})
	ops.AddEntity(r, "rule", func(ctx context.Context, c *ops.Call, ids []string) (map[string]ruleDTO, error) {
		s, cs, err := o.load(ctx, c)
		if err != nil {
			return nil, err
		}
		list, err := s.store.rules(ctx, c.Owner())
		return pick(list, ids, func(x rule) ruleDTO { return ruleOf(cs, x) }, func(d ruleDTO) string { return d.ID }), err
	})
	ops.AddEntity(r, "movement", func(ctx context.Context, c *ops.Call, ids []string) (map[string]movementDTO, error) {
		s, cs, err := o.load(ctx, c)
		if err != nil {
			return nil, err
		}
		list, err := s.store.movementsByUID(ctx, c.Owner(), ids)
		if err != nil {
			return nil, err
		}
		out, err := s.movementsOf(ctx, c.Owner(), cs, list)
		return pick(out, ids, func(d movementDTO) movementDTO { d.Category = ""; return d }, func(d movementDTO) string { return d.ID }), err
	})
	ops.AddEntity(r, "subscription", func(ctx context.Context, c *ops.Call, ids []string) (map[string]subscriptionDTO, error) {
		s, cs, err := o.load(ctx, c)
		if err != nil {
			return nil, err
		}
		list, err := s.store.subscriptions(ctx, c.Owner())
		return pick(list, ids, func(x subscription) subscriptionDTO {
			d := subscriptionOf(cs, x, time.Time{})
			d.Category = ""
			return d
		}, func(d subscriptionDTO) string { return d.ID }), err
	})

	ops.Add(r, ops.Op[movementListIn, movementPage]{ID: "movement.list", Title: "Ver los movimientos de un mes", Kind: ops.Query, Tool: "gastos_lista",
		Doc:     "Los gastos e ingresos apuntados de un mes (por defecto, este), del más reciente al más antiguo, con su id, fecha, importe, concepto y categoría; se pueden filtrar por categoría o por un texto del concepto. También da cuántos son y lo que suman",
		Example: movementListIn{Month: "2026-01"}, Handle: o.movementList})
	o.movCreate = ops.Add(r, ops.Op[movementCreateIn, movementCreated]{ID: "movement.create", Title: "Apuntar un movimiento", Kind: ops.Command, Tool: "gastos_apuntar",
		Doc:     "Apunta un gasto o un ingreso de la persona: importe, concepto y, si los dice, fecha, categoría, cuenta o nota. La categoría, si no la dice, la eligen sus reglas por el concepto. Devuelve lo apuntado y cómo va el presupuesto de esa categoría este mes. Solo anota: no mueve dinero",
		Example: movementCreateIn{Kind: "expense", AmountCents: 120, Concept: "Café de ejemplo", Day: "2026-01-15", Category: "Ocio", Account: "Tarjeta", Note: "con tostada"},
		Ask:     o.askMovementCreate, Handle: o.movementCreate})
	o.movUpdate = ops.Add(r, ops.Op[movementUpdateIn, movementOut]{ID: "movement.update", Title: "Cambiar un movimiento", Kind: ops.Command,
		Doc:     "Cambia un movimiento. Va entero: lo que no se manda, se vacía",
		Example: movementUpdateIn{ID: exampleID, Kind: "expense", AmountCents: 150, Concept: "Café de ejemplo", Day: "2026-01-15"},
		Handle:  o.movementUpdate})
	o.movDelete = ops.Add(r, ops.Op[rowIn, ops.Empty]{ID: "movement.delete", Title: "Borrar un movimiento", Kind: ops.Destructive, Tool: "gastos_borrar",
		Doc:     "Borra un movimiento por su id, que da gastos_lista. No se puede deshacer",
		Example: rowIn{ID: exampleID}, Ask: o.askMovementDelete, Handle: o.movementDelete})
	ops.Add(r, ops.Op[monthIn, monthSummaryOut]{ID: "month.summary", Title: "Ver las cuentas de un mes", Kind: ops.Query, Tool: "gastos_resumen",
		Doc:    "Las cuentas de un mes (por defecto, este): gastos, ingresos y balance; por categoría, lo gastado, su presupuesto, lo que queda, si se ha pasado y lo del mes anterior; la variación frente al mes anterior; los días que quedan; los totales de los últimos 6 meses y lo que suman las suscripciones al mes. Todo calculado por el programa",
		Handle: o.monthSummary})

	ops.Add(r, ops.Op[listIn, ops.Page[categoryDTO]]{ID: "category.list", Title: "Ver las categorías", Kind: ops.Query,
		Doc: "Las categorías, por orden alfabético, con su presupuesto al mes", Handle: o.categoryList})
	o.catCreate = ops.Add(r, ops.Op[categoryCreateIn, categoryOut]{ID: "category.create", Title: "Crear una categoría", Kind: ops.Command,
		Doc: "Crea una categoría", Example: categoryCreateIn{Name: "Mascotas de ejemplo", BudgetCents: 4000}, Handle: o.categoryCreate})
	o.catUpdate = ops.Add(r, ops.Op[categoryUpdateIn, categoryOut]{ID: "category.update", Title: "Cambiar una categoría", Kind: ops.Command,
		Doc:     "Cambia el nombre y el presupuesto de una categoría. Va entera: sin presupuesto, se le quita",
		Example: categoryUpdateIn{ID: exampleID, Name: "Plantas de ejemplo", BudgetCents: 2500}, Handle: o.categoryUpdate})
	o.catDelete = ops.Add(r, ops.Op[rowIn, ops.Empty]{ID: "category.delete", Title: "Borrar una categoría", Kind: ops.Destructive,
		Doc:     "Borra una categoría y sus reglas; sus movimientos y suscripciones se quedan sin categoría",
		Example: rowIn{ID: exampleID}, Handle: o.categoryDelete})
	o.budgetSet = ops.Add(r, ops.Op[budgetSetIn, categoriesOut]{ID: "budget.set", Title: "Cambiar presupuestos", Kind: ops.Command, Tool: "gastos_presupuesto",
		Doc:     "Pone el presupuesto al mes de una o varias categorías, solo si la persona lo pide. Cómo van lo dice gastos_resumen",
		Example: budgetSetIn{[]budgetIn{{Category: "Comida", BudgetCents: 35000}}}, Ask: o.askBudgetSet, Handle: o.budgetsSet})

	ops.Add(r, ops.Op[listIn, ops.Page[ruleDTO]]{ID: "rule.list", Title: "Ver las reglas", Kind: ops.Query,
		Doc: "Las reglas que eligen la categoría por el concepto, de la más antigua a la más nueva", Handle: o.ruleList})
	o.ruleNew = ops.Add(r, ops.Op[ruleCreateIn, ruleCreated]{ID: "rule.create", Title: "Crear una regla", Kind: ops.Command,
		Doc:     "Crea una regla: si el concepto contiene el texto, va a esa categoría. Si encajan varias, gana la más larga",
		Example: ruleCreateIn{Text: "panadería de ejemplo", Category: "Comida"}, Handle: o.ruleCreate})
	o.ruleDel = ops.Add(r, ops.Op[idIn, ops.Empty]{ID: "rule.delete", Title: "Borrar una regla", Kind: ops.Destructive,
		Doc: "Borra una regla. Lo ya apuntado se queda como está", Example: idIn{exampleID}, Handle: o.ruleDelete})

	ops.Add(r, ops.Op[listIn, subscriptionPage]{ID: "subscription.list", Title: "Ver las suscripciones", Kind: ops.Query, Tool: "gastos_suscripciones",
		Doc:    "Las suscripciones y cargos que se repiten (Netflix, gimnasio, seguros…), por la fecha del próximo cobro: importe, cada cuánto, si hay alguno sin registrar, y lo que cuestan en total al mes y al año",
		Handle: o.subscriptionList})
	o.subCreate = ops.Add(r, ops.Op[subscriptionCreateIn, subscriptionOut]{ID: "subscription.create", Title: "Apuntar una suscripción", Kind: ops.Command, Tool: "gastos_suscripcion_crear",
		Doc: "Añade una suscripción o un cargo que se repite. Avisa por Telegram antes de cada cobro",
		Example: subscriptionCreateIn{Name: "Plataforma de ejemplo", AmountCents: 1299, Period: "monthly", Next: "2026-01-20", NoticeDays: new(2),
			Category: "Ocio", Account: "Tarjeta", Note: "la familiar"},
		Ask: o.askSubscriptionCreate, Handle: o.subscriptionCreate})
	o.subUpdate = ops.Add(r, ops.Op[subscriptionUpdateIn, subscriptionOut]{ID: "subscription.update", Title: "Cambiar una suscripción", Kind: ops.Command,
		Doc:     "Cambia una suscripción. Va entera: lo que no se manda, se vacía",
		Example: subscriptionUpdateIn{ID: exampleID, Name: "Plataforma de ejemplo", AmountCents: 1499, Period: "monthly", Next: "2026-01-20"},
		Handle:  o.subscriptionUpdate})
	o.subCharge = ops.Add(r, ops.Op[rowIn, chargeOut]{ID: "subscription.charge", Title: "Registrar un cobro", Kind: ops.Command, Tool: "gastos_suscripcion_cobrar",
		Doc:     "Apunta como gasto el cobro que toca de una suscripción, por su id (de gastos_suscripciones), y pasa al siguiente. Solo si la persona dice que ya se lo han cobrado",
		Example: rowIn{ID: exampleID}, Ask: o.askSubscriptionCharge, Handle: o.subscriptionCharge})
	o.subDelete = ops.Add(r, ops.Op[rowIn, ops.Empty]{ID: "subscription.delete", Title: "Borrar una suscripción", Kind: ops.Destructive, Tool: "gastos_suscripcion_borrar",
		Doc:     "Borra una suscripción por su id, que da gastos_suscripciones. Los cobros ya apuntados se quedan. No se puede deshacer",
		Example: rowIn{ID: exampleID}, Ask: o.askSubscriptionDelete, Handle: o.subscriptionDelete})
	return o
}

const exampleID = "019b5a60-3f1c-7d2a-8a51-0c9f6e2b7d14"

// load es el servicio dentro de la transacción de la llamada, y las categorías.
func (o *operations) load(ctx context.Context, c *ops.Call) (*service, cats, error) {
	s := o.svc.in(c.Tx, c.Now)
	cs, err := s.loadCats(ctx, c.Owner())
	return s, cs, err
}

// pick pasa a la API lo que esté en ids.
func pick[T, D any](list []T, ids []string, to func(T) D, id func(D) string) map[string]D {
	out := map[string]D{}
	for _, x := range list {
		if d := to(x); slices.Contains(ids, id(d)) {
			out[id(d)] = d
		}
	}
	return out
}

// pos es el lugar de una fila en una lista: por él se ordena, y por el de la última sigue la
// página siguiente, aunque entre tanto se añadan o se borren otras.
type pos struct {
	Rank int    `json:"r,omitempty"`
	Day  string `json:"d,omitempty"`
	Name string `json:"n,omitempty"`
	ID   int64  `json:"i"`
}

func (a pos) compare(b pos) int {
	return cmp.Or(cmp.Compare(a.Rank, b.Rank), strings.Compare(a.Day, b.Day), strings.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
}

// pageOf corta la página de list que pide in y da el cursor de la siguiente. filter es lo que
// se ha filtrado, que un cursor no vale para otra cosa; order, 1 de menor a mayor y -1 al revés.
func pageOf[T any](c *ops.Call, in ops.PageIn, filter string, list []T, at func(T) pos, order int) ([]T, string, error) {
	list = slices.Clone(list)
	slices.SortFunc(list, func(a, b T) int { return order * at(a).compare(at(b)) })
	if in.Cursor != "" {
		var last pos
		if err := c.OpenCursor(in.Cursor, filter, &last); err != nil {
			return nil, "", err
		}
		i := slices.IndexFunc(list, func(x T) bool { return order*at(x).compare(last) > 0 })
		if i < 0 {
			i = len(list)
		}
		list = list[i:]
	}
	if len(list) <= in.Size() {
		return list, "", nil
	}
	list = list[:in.Size()]
	next, err := c.NextCursor(filter, at(list[len(list)-1]))
	return list, next, err
}

func (o *operations) month(s *service, text string) (time.Time, error) {
	if strings.TrimSpace(text) == "" {
		return fmtes.MonthOf(s.today()), nil
	}
	m, err := parseMonth(text)
	if err != nil {
		return m, ops.Invalid("month", "El mes va como AAAA-MM.")
	}
	return m, nil
}

// categoryRef busca una categoría por su id o por su nombre; vacía, 0. Si no está, un formulario
// sigue con unknownCat: su página lo dice cuando le toca, detrás de los demás campos.
func categoryRef(c *ops.Call, cs cats, ref string) (int64, error) {
	if strings.TrimSpace(ref) == "" {
		return 0, nil
	}
	for _, x := range cs.list {
		if x.UID == ref {
			return x.ID, nil
		}
	}
	if x, ok := cs.find(ref); ok {
		return x.ID, nil
	}
	if c.Via == ops.Web {
		return unknownCat, nil
	}
	return 0, ops.Invalid("category", "No hay ninguna categoría «"+textx.Line(ref, 40)+"»; las que hay: "+cs.names()+".")
}

const unknownCat = -1

// ---- Movimientos ----

func (o *operations) movementList(ctx context.Context, c *ops.Call, in movementListIn) (out movementPage, err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	month, err := o.month(s, in.Month)
	if err != nil {
		return out, err
	}
	only, err := categoryRef(c, cs, in.Category)
	if err != nil {
		return out, err
	}
	all, err := s.store.movements(ctx, c.Owner(), month, month.AddDate(0, 1, 0))
	if err != nil {
		return out, err
	}
	out.Month = isoMonth(month)
	text := plain(in.Text)
	var list []movement
	for _, m := range all {
		if only != 0 && m.CatID != only || !strings.Contains(plain(m.Concept+" "+m.Note), text) {
			continue
		}
		list = append(list, m)
		if m.Kind == kindIncome {
			out.IncomeCents += m.Cents
		} else {
			out.ExpensesCents += m.Cents
		}
	}
	out.Total = len(list)
	list, out.NextCursor, err = pageOf(c, in.PageIn, out.Month+"|"+strconv.FormatInt(only, 10)+"|"+text, list,
		func(m movement) pos { return pos{Day: fmtes.ISODay(m.Day), ID: m.ID} }, -1)
	if err == nil {
		out.Items, err = s.movementsOf(ctx, c.Owner(), cs, list)
	}
	return out, err
}

// movInputOf pasa lo que llega a lo que entiende el servicio.
func (o *operations) movInputOf(c *ops.Call, s *service, cs cats, in movementCreateIn) (movInput, error) {
	mi := movInput{Kind: kindExpense, Day: s.today(), Cents: in.AmountCents, Concept: in.Concept, Account: in.Account, Note: in.Note, Origin: originWeb}
	if in.Kind != "" {
		mi.Kind = kindNames.stored(in.Kind)
	}
	switch c.Via {
	case ops.Agent:
		mi.Origin = originAssistant
	case ops.API:
		// Un teléfono adelantado o en otro huso, sin cobertura, puede apuntar «hoy» y que aquí
		// aún sea ayer: rechazado una vez, lo sería siempre.
		mi.Until = s.today().AddDate(0, 0, 1)
	}
	var err error
	if in.Day != "" {
		if mi.Day, err = fmtes.ParseDay(in.Day); err != nil {
			return mi, ops.Invalid("day", "La fecha va como AAAA-MM-DD.")
		}
	}
	mi.CatID, err = categoryRef(c, cs, in.Category)
	return mi, err
}

func (o *operations) movementCreate(ctx context.Context, c *ops.Call, in movementCreateIn) (out movementCreated, err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	mi, err := o.movInputOf(c, s, cs, in)
	if err != nil {
		return out, err
	}
	m, err := s.addMovement(ctx, c.Owner(), mi)
	if err != nil {
		return out, err
	}
	if out.Movement, err = o.movementNow(ctx, c, s, cs, m.ID); err != nil {
		return out, err
	}
	if m.Kind != kindExpense || cs.byID[m.CatID].Budget == 0 || !fmtes.MonthOf(m.Day).Equal(fmtes.MonthOf(s.today())) {
		return out, nil
	}
	sum, _, err := s.monthSummary(ctx, c.Owner(), m.Day)
	if err != nil {
		return out, err
	}
	for _, x := range sum.ByCat {
		if x.ID == m.CatID {
			out.Budget = &budgetLine{x.Name, x.Spent, x.Budget, x.Left(), pct2(x.Used()), x.Over()}
		}
	}
	return out, nil
}

// movementNow es un movimiento como ha quedado, con su rev.
func (o *operations) movementNow(ctx context.Context, c *ops.Call, s *service, cs cats, id int64) (movementDTO, error) {
	m, err := s.store.movement(ctx, c.Owner(), id)
	if err != nil {
		return movementDTO{}, err
	}
	list, err := s.movementsOf(ctx, c.Owner(), cs, []movement{m})
	if err != nil {
		return movementDTO{}, err
	}
	return list[0], nil
}

// movementRow es el movimiento que se va a tocar, si no ha cambiado desde que se vio.
func (o *operations) movementRow(ctx context.Context, c *ops.Call, s *service, cs cats, uid string, rev ops.IfRev) (int64, error) {
	id, err := s.store.idOf(ctx, "movements", c.Owner(), uid)
	if err != nil {
		return 0, err
	}
	now, err := o.movementNow(ctx, c, s, cs, id)
	if err != nil {
		return 0, err
	}
	return id, rev.Check(now.Rev, now)
}

func (o *operations) movementUpdate(ctx context.Context, c *ops.Call, in movementUpdateIn) (out movementOut, err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	id, err := o.movementRow(ctx, c, s, cs, in.ID, in.IfRev)
	if err != nil {
		return out, err
	}
	if in.Day == "" {
		return out, ops.Invalid("day", "Falta la fecha.")
	}
	mi, err := o.movInputOf(c, s, cs, movementCreateIn{in.Concept, in.AmountCents, in.Kind, in.Day, in.Category, in.Account, in.Note})
	if err != nil {
		return out, err
	}
	if _, err = s.updateMovement(ctx, c.Owner(), id, mi); err != nil {
		return out, err
	}
	out.Movement, err = o.movementNow(ctx, c, s, cs, id)
	return out, err
}

func (o *operations) movementDelete(ctx context.Context, c *ops.Call, in rowIn) (out ops.Empty, err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	id, err := o.movementRow(ctx, c, s, cs, in.ID, in.IfRev)
	if err != nil {
		return out, err
	}
	return out, s.store.deleteMovement(ctx, c.Owner(), id)
}

func (o *operations) monthSummary(ctx context.Context, c *ops.Call, in monthIn) (out monthSummaryOut, err error) {
	s := o.svc.in(c.Tx, c.Now)
	month, err := o.month(s, in.Month)
	if err != nil {
		return out, err
	}
	sum, cs, err := s.monthSummary(ctx, c.Owner(), month)
	if err != nil {
		return out, err
	}
	subs, err := s.store.subscriptions(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	perMonth, _ := subsCost(subs)
	out = monthSummaryOut{Month: isoMonth(month), ExpensesCents: sum.Expenses, IncomeCents: sum.Income, BalanceCents: sum.Balance,
		Previous:    monthDTO{isoMonth(month.AddDate(0, -1, 0)), sum.PrevExpenses, sum.PrevIncome},
		BudgetCents: sum.Budget, BudgetSpentCents: sum.BudgetSpent, BudgetLeftCents: sum.Budget - sum.BudgetSpent,
		Categories: []categorySummary{}, SubscriptionsCents: int64(math.Round(perMonth))}
	if sum.PrevExpenses > 0 {
		out.ExpensesChangePct = new(pct2(percent(sum.Expenses-sum.PrevExpenses, sum.PrevExpenses)))
	}
	if today := s.today(); month.Equal(fmtes.MonthOf(today)) {
		out.DaysLeft = new(daysLeft(today))
	}
	for _, x := range sum.ByCat {
		line := categorySummary{CategoryID: cs.byID[x.ID].UID, Category: x.Name, Movements: x.Count, SpentCents: x.Spent, IncomeCents: x.Income,
			PrevSpentCents: x.Prev, BudgetCents: x.Budget, Over: x.Over()}
		if x.Budget > 0 {
			line.LeftCents, line.UsedPct = new(x.Left()), new(pct2(x.Used()))
		}
		out.Categories = append(out.Categories, line)
	}
	for _, h := range sum.History {
		out.Months = append(out.Months, monthDTO{isoMonth(h.Month), h.Expenses, h.Income})
	}
	return out, nil
}

// pct2 deja un porcentaje con dos decimales.
func pct2(v float64) float64 { return math.Round(v*100) / 100 }

// ---- Categorías y reglas ----

func (o *operations) categoryList(ctx context.Context, c *ops.Call, in listIn) (out ops.Page[categoryDTO], err error) {
	_, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	list, next, err := pageOf(c, in.PageIn, "", cs.list, func(x category) pos { return pos{Rank: x.rank(), Name: textx.Fold(x.Name), ID: x.ID} }, 1)
	return ops.Page[categoryDTO]{Items: each(list, categoryOf), NextCursor: next}, err
}

func each[T, D any](list []T, to func(T) D) []D {
	out := make([]D, 0, len(list))
	for _, x := range list {
		out = append(out, to(x))
	}
	return out
}

// categoryNow es una categoría como ha quedado: al guardarla, el aviso de su presupuesto
// puede haberla cambiado otra vez.
func (o *operations) categoryNow(ctx context.Context, c *ops.Call, id int64) (categoryDTO, error) {
	_, cs, err := o.load(ctx, c)
	if err != nil {
		return categoryDTO{}, err
	}
	x, ok := cs.byID[id]
	if !ok {
		return categoryDTO{}, app.ErrNotFound
	}
	return categoryOf(x), nil
}

func (o *operations) categoryRow(ctx context.Context, c *ops.Call, s *service, uid string, rev ops.IfRev) (int64, error) {
	id, err := s.store.idOf(ctx, "categories", c.Owner(), uid)
	if err != nil {
		return 0, err
	}
	now, err := o.categoryNow(ctx, c, id)
	if err != nil {
		return 0, err
	}
	return id, rev.Check(now.Rev, now)
}

func (o *operations) categoryCreate(ctx context.Context, c *ops.Call, in categoryCreateIn) (out categoryOut, err error) {
	id, err := o.svc.in(c.Tx, c.Now).addCategory(ctx, c.Owner(), in.Name, in.BudgetCents)
	if err == nil {
		out.Category, err = o.categoryNow(ctx, c, id)
	}
	return out, err
}

func (o *operations) categoryUpdate(ctx context.Context, c *ops.Call, in categoryUpdateIn) (out categoryOut, err error) {
	s := o.svc.in(c.Tx, c.Now)
	id, err := o.categoryRow(ctx, c, s, in.ID, in.IfRev)
	if err == nil {
		err = s.updateCategory(ctx, c.Owner(), id, in.Name, in.BudgetCents)
	}
	if err == nil {
		out.Category, err = o.categoryNow(ctx, c, id)
	}
	return out, err
}

func (o *operations) categoryDelete(ctx context.Context, c *ops.Call, in rowIn) (out ops.Empty, err error) {
	s := o.svc.in(c.Tx, c.Now)
	id, err := o.categoryRow(ctx, c, s, in.ID, in.IfRev)
	if err == nil {
		err = s.store.deleteCategory(ctx, c.Owner(), id)
	}
	return out, err
}

// budgetsOf son los presupuestos que se piden, por categoría.
func (o *operations) budgetsOf(c *ops.Call, cs cats, in budgetSetIn) (map[int64]int64, error) {
	if len(in.Budgets) > maxCategories {
		return nil, ops.Invalid("budgets", "Son demasiadas categorías: 60 como mucho.")
	}
	out := map[int64]int64{}
	for _, b := range in.Budgets {
		id, err := categoryRef(c, cs, b.Category)
		if err != nil {
			return nil, err
		}
		if id == 0 {
			return nil, ops.Invalid("category", "Di de qué categoría es el presupuesto.")
		}
		if _, twice := out[id]; twice {
			return nil, ops.Invalid("category", "La categoría "+cs.name(id)+" está dos veces.")
		}
		if c.Via == ops.Agent && b.BudgetCents == 0 {
			return nil, ops.Invalid("budget_cents", "Quitar un presupuesto se hace en la web.")
		}
		if err := checkBudget(b.BudgetCents); err != nil {
			return nil, err
		}
		out[id] = b.BudgetCents
	}
	return out, nil
}

func (o *operations) budgetsSet(ctx context.Context, c *ops.Call, in budgetSetIn) (out categoriesOut, err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	budgets, err := o.budgetsOf(c, cs, in)
	if err != nil {
		return out, err
	}
	if err := s.setBudgets(ctx, c.Owner(), budgets); err != nil {
		return out, err
	}
	if cs, err = s.loadCats(ctx, c.Owner()); err != nil {
		return out, err
	}
	out.Categories = []categoryDTO{}
	for _, x := range cs.list {
		if _, ok := budgets[x.ID]; ok {
			out.Categories = append(out.Categories, categoryOf(x))
		}
	}
	return out, nil
}

func (o *operations) ruleList(ctx context.Context, c *ops.Call, in listIn) (out ops.Page[ruleDTO], err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	list, err := s.store.rules(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	list, next, err := pageOf(c, in.PageIn, "", list, func(x rule) pos { return pos{ID: x.ID} }, 1)
	return ops.Page[ruleDTO]{Items: each(list, func(x rule) ruleDTO { return ruleOf(cs, x) }), NextCursor: next}, err
}

func (o *operations) ruleCreate(ctx context.Context, c *ops.Call, in ruleCreateIn) (out ruleCreated, err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	cat, err := categoryRef(c, cs, in.Category)
	if err != nil {
		return out, err
	}
	id, changed, err := s.addRule(ctx, c.Owner(), in.Text, cat, in.Apply)
	if err != nil {
		return out, err
	}
	list, err := s.store.rules(ctx, c.Owner())
	for _, x := range list {
		if x.ID == id {
			out = ruleCreated{ruleOf(cs, x), changed}
		}
	}
	return out, err
}

func (o *operations) ruleDelete(ctx context.Context, c *ops.Call, in idIn) (out ops.Empty, err error) {
	s := o.svc.in(c.Tx, c.Now)
	id, err := s.store.idOf(ctx, "rules", c.Owner(), in.ID)
	if err == nil {
		err = s.store.deleteRule(ctx, c.Owner(), id)
	}
	return out, err
}

// ---- Suscripciones ----

func (o *operations) subscriptionList(ctx context.Context, c *ops.Call, in listIn) (out subscriptionPage, err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	list, err := s.store.subscriptions(ctx, c.Owner())
	if err != nil {
		return out, err
	}
	month, year := subsCost(list)
	out.MonthCents, out.YearCents = int64(math.Round(month)), int64(math.Round(year))
	list, out.NextCursor, err = pageOf(c, in.PageIn, "", list,
		func(x subscription) pos { return pos{Day: fmtes.ISODay(x.Next), Name: textx.Fold(x.Name), ID: x.ID} }, 1)
	out.Items = each(list, func(x subscription) subscriptionDTO { return subscriptionOf(cs, x, s.today()) })
	return out, err
}

func subInputOf(c *ops.Call, cs cats, in subscriptionCreateIn, notice int) (subInput, error) {
	si := subInput{Name: in.Name, Cents: in.AmountCents, Period: periodNames.stored(in.Period), Notice: notice, Account: in.Account, Note: in.Note}
	if in.NoticeDays != nil {
		si.Notice = *in.NoticeDays
	}
	var err error
	if in.Next != "" {
		if si.Next, err = fmtes.ParseDay(in.Next); err != nil {
			return si, ops.Invalid("next", "La fecha del próximo cobro va como AAAA-MM-DD.")
		}
	}
	si.CatID, err = categoryRef(c, cs, in.Category)
	return si, err
}

// Los días de aviso si no se dicen: al crearla, los de siempre; al cambiarla va entera, así que
// es que no quiere aviso.
const (
	defaultNotice = 3
	noNotice      = -1
)

func (o *operations) subscriptionNow(ctx context.Context, c *ops.Call, s *service, cs cats, id int64) (subscriptionDTO, error) {
	x, err := s.store.subscription(ctx, c.Owner(), id)
	if err != nil {
		return subscriptionDTO{}, err
	}
	return subscriptionOf(cs, x, s.today()), nil
}

func (o *operations) subscriptionRow(ctx context.Context, c *ops.Call, s *service, cs cats, uid string, rev ops.IfRev) (int64, error) {
	id, err := s.store.idOf(ctx, "subscriptions", c.Owner(), uid)
	if err != nil {
		return 0, err
	}
	now, err := o.subscriptionNow(ctx, c, s, cs, id)
	if err != nil {
		return 0, err
	}
	return id, rev.Check(now.Rev, now)
}

func (o *operations) subscriptionCreate(ctx context.Context, c *ops.Call, in subscriptionCreateIn) (out subscriptionOut, err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	si, err := subInputOf(c, cs, in, defaultNotice)
	if err != nil {
		return out, err
	}
	x, err := s.addSub(ctx, c.Owner(), si)
	if err != nil {
		return out, err
	}
	out.Subscription, err = o.subscriptionNow(ctx, c, s, cs, x.ID)
	return out, err
}

func (o *operations) subscriptionUpdate(ctx context.Context, c *ops.Call, in subscriptionUpdateIn) (out subscriptionOut, err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	id, err := o.subscriptionRow(ctx, c, s, cs, in.ID, in.IfRev)
	if err != nil {
		return out, err
	}
	si, err := subInputOf(c, cs, subscriptionCreateIn{in.Name, in.AmountCents, in.Period, in.Next, in.NoticeDays, in.Category, in.Account, in.Note}, noNotice)
	if err != nil {
		return out, err
	}
	if _, err = s.updateSub(ctx, c.Owner(), id, si); err != nil {
		return out, err
	}
	out.Subscription, err = o.subscriptionNow(ctx, c, s, cs, id)
	return out, err
}

func (o *operations) subscriptionCharge(ctx context.Context, c *ops.Call, in rowIn) (out chargeOut, err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	id, err := o.subscriptionRow(ctx, c, s, cs, in.ID, in.IfRev)
	if err != nil {
		return out, err
	}
	m, _, err := s.chargeSub(ctx, c.Owner(), id)
	if err != nil {
		return out, err
	}
	if out.Movement, err = o.movementNow(ctx, c, s, cs, m.ID); err != nil {
		return out, err
	}
	out.Subscription, err = o.subscriptionNow(ctx, c, s, cs, id)
	return out, err
}

func (o *operations) subscriptionDelete(ctx context.Context, c *ops.Call, in rowIn) (out ops.Empty, err error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return out, err
	}
	id, err := o.subscriptionRow(ctx, c, s, cs, in.ID, in.IfRev)
	if err != nil {
		return out, err
	}
	return out, s.store.deleteSub(ctx, c.Owner(), id)
}
