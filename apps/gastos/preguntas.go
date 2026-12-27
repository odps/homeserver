package gastos

import (
	"context"
	"strings"
	"time"

	"homeserver/platform/fmtes"
	"homeserver/platform/ops"
	"homeserver/platform/textx"
)

// Lo que se le pregunta a la persona antes de hacer algo que ha pedido el asistente. Es lo
// único que ve, y quizá lo haya escrito otro (un correo, una web): va cada campo que se va a
// guardar, con su nombre, tal como quedará. Para borrar basta con que se sepa qué fila es.

func ask(rev int64, parts ...string) ops.Ask {
	return ops.Ask{Text: strings.Join(parts, " · "), Rev: rev}
}

// quoted es un texto de alguien, entre comillas. Las suyas se cambian, para que ninguno
// parezca acabar antes y seguir con otro campo.
func quoted(s string) string {
	return "«" + strings.NewReplacer("«", `"`, "»", `"`).Replace(textx.Line(s, 300)) + "»"
}

// optional añade un campo que puede estar vacío.
func optional(parts []string, name, value string) []string {
	if value == "" {
		return parts
	}
	return append(parts, name+" "+quoted(value))
}

// fullDate es «26 dic 2026»: siempre con el año, y nunca «hoy», que mañana es otro día.
func fullDate(d time.Time) string { return fmtes.ShortDate(d, time.Time{}) }

func movementParts(m movement) []string {
	return []string{m.Kind + " de " + euros(m.Cents), quoted(m.Concept), fullDate(m.Day)}
}

func subscriptionParts(x subscription) []string {
	p, _ := periodOf(x.Period)
	return []string{"suscripción " + quoted(x.Name), euros(x.Cents) + " " + strings.ToLower(p.Label), "próximo cobro el " + fullDate(x.Next)}
}

func (o *operations) askMovementCreate(ctx context.Context, c *ops.Call, in movementCreateIn) (ops.Ask, error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return ops.Ask{}, err
	}
	mi, err := o.movInputOf(c, s, cs, in)
	if err != nil {
		return ops.Ask{}, err
	}
	rules, err := s.store.rules(ctx, c.Owner())
	if err != nil {
		return ops.Ask{}, err
	}
	m, err := s.buildMov(cs, rules, mi)
	if err != nil {
		return ops.Ask{}, err
	}
	parts := optional(movementParts(m), "categoría", cs.byID[m.CatID].Name)
	parts = optional(parts, "cuenta", m.Account)
	return ask(0, optional(parts, "nota", m.Note)...), nil
}

func (o *operations) askMovementDelete(ctx context.Context, c *ops.Call, in rowIn) (ops.Ask, error) {
	s := o.svc.in(c.Tx, c.Now)
	id, err := s.store.idOf(ctx, "movements", c.Owner(), in.ID)
	if err != nil {
		return ops.Ask{}, err
	}
	m, err := s.store.movement(ctx, c.Owner(), id)
	return ask(m.Rev, movementParts(m)...), err
}

func (o *operations) askBudgetSet(ctx context.Context, c *ops.Call, in budgetSetIn) (ops.Ask, error) {
	_, cs, err := o.load(ctx, c)
	if err != nil {
		return ops.Ask{}, err
	}
	budgets, err := o.budgetsOf(c, cs, in)
	if err != nil {
		return ops.Ask{}, err
	}
	var parts []string
	for _, x := range cs.list {
		v, ok := budgets[x.ID]
		if !ok {
			continue
		}
		now := "ahora, ninguno"
		if x.Budget > 0 {
			now = "ahora, " + euros(x.Budget)
		}
		parts = append(parts, quoted(x.Name)+" "+euros(v)+" al mes ("+now+")")
	}
	if len(parts) == 0 {
		return ops.Ask{}, ops.Invalid("budgets", "Di de qué categoría es el presupuesto.")
	}
	return ask(0, parts...), nil
}

func (o *operations) askSubscriptionCreate(ctx context.Context, c *ops.Call, in subscriptionCreateIn) (ops.Ask, error) {
	s, cs, err := o.load(ctx, c)
	if err != nil {
		return ops.Ask{}, err
	}
	si, err := subInputOf(c, cs, in, defaultNotice)
	if err != nil {
		return ops.Ask{}, err
	}
	x, err := s.buildSub(cs, si)
	if err != nil {
		return ops.Ask{}, err
	}
	notice := "sin aviso"
	switch {
	case x.Notice == 0:
		notice = "aviso el mismo día"
	case x.Notice > 0:
		notice = "aviso " + fmtes.Plural(x.Notice, "día", "días") + " antes"
	}
	parts := optional(append(subscriptionParts(x), notice), "categoría", cs.byID[x.CatID].Name)
	parts = optional(parts, "cuenta", x.Account)
	return ask(0, optional(parts, "nota", x.Note)...), nil
}

func (o *operations) askedSubscription(ctx context.Context, c *ops.Call, uid string) (*service, subscription, error) {
	s := o.svc.in(c.Tx, c.Now)
	id, err := s.store.idOf(ctx, "subscriptions", c.Owner(), uid)
	if err != nil {
		return s, subscription{}, err
	}
	x, err := s.store.subscription(ctx, c.Owner(), id)
	return s, x, err
}

func (o *operations) askSubscriptionCharge(ctx context.Context, c *ops.Call, in rowIn) (ops.Ask, error) {
	s, x, err := o.askedSubscription(ctx, c, in.ID)
	if err != nil {
		return ops.Ask{}, err
	}
	cs, err := s.loadCats(ctx, c.Owner())
	if err != nil {
		return ops.Ask{}, err
	}
	m, next := s.chargeOf(cs, x)
	parts := optional(movementParts(m), "categoría", cs.byID[m.CatID].Name)
	return ask(x.Rev, append(optional(parts, "cuenta", m.Account), "el siguiente cobro será el "+fullDate(next.Next))...), nil
}

func (o *operations) askSubscriptionDelete(ctx context.Context, c *ops.Call, in rowIn) (ops.Ask, error) {
	_, x, err := o.askedSubscription(ctx, c, in.ID)
	if err != nil {
		return ops.Ask{}, err
	}
	return ask(x.Rev, subscriptionParts(x)...), nil
}
