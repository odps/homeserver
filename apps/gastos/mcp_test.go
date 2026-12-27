package gastos

import (
	"encoding/json"
	"strings"
	"testing"

	"homeserver/platform/apptest"
	"homeserver/platform/ops"
)

// Lo que contestan las tools: los importes, en euros, y sin nada que el modelo no necesite.
type (
	toolMovement struct {
		ID, Day, Kind, Concept, Category, Origin string
		Amount                                   float64 `json:"amount_eur"`
	}
	toolBudget struct {
		Category string
		Spent    float64 `json:"spent_eur"`
		Left     float64 `json:"left_eur"`
		Over     bool
	}
	toolSub struct {
		ID, Name, Next, Category string
		Notice                   int     `json:"notice_days"`
		Amount                   float64 `json:"amount_eur"`
	}
)

func TestTools(t *testing.T) {
	e := newTestApp(t)
	call := apptest.Call
	ana, luis, nadie := apptest.Session(t, e.env.MCP, "ana"), apptest.Session(t, e.env.MCP, "luis"), apptest.Session(t, e.env.MCP, "")

	tools, err := ana.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]string{}
	for _, tl := range tools.Tools {
		var op ops.OpMeta
		b, _ := json.Marshal(tl.Meta[ops.MetaOp])
		json.Unmarshal(b, &op)
		have[tl.Name] = op.Kind
		if s, _ := json.Marshal(tl.InputSchema); strings.Contains(string(s), "_cents") || strings.Contains(string(s), "if_rev") {
			t.Errorf("%s le pide al modelo céntimos o versiones: %s", tl.Name, s)
		}
	}
	want := map[string]string{"gastos_lista": "query", "gastos_apuntar": "command", "gastos_borrar": "destructive", "gastos_resumen": "query", "gastos_presupuesto": "command",
		"gastos_suscripciones": "query", "gastos_suscripcion_crear": "command", "gastos_suscripcion_cobrar": "command", "gastos_suscripcion_borrar": "destructive"}
	for n, kind := range want {
		if have[n] != kind {
			t.Errorf("la tool %s es %q, quiero %q", n, have[n], kind)
		}
	}
	if len(have) != len(want) {
		t.Errorf("hay %d tools, quiero %d", len(have), len(want))
	}
	if msg := call(t, nadie, "gastos_resumen", nil, nil); !strings.Contains(msg, "no está asociado") {
		t.Fatalf("sin persona: %q", msg)
	}

	// Apuntar: la categoría la ponen las reglas, o la que diga.
	var ap struct {
		Movement toolMovement
		Budget   *toolBudget
	}
	add := func(args map[string]any) string {
		t.Helper()
		ap.Movement, ap.Budget = toolMovement{}, nil
		return call(t, ana, "gastos_apuntar", args, &ap)
	}
	if msg := add(map[string]any{"amount_eur": 23.4, "concept": "Gasolina"}); msg != "" || ap.Movement.Category != "Transporte" ||
		ap.Movement.Day != "2026-11-09" || ap.Movement.Origin != "assistant" || ap.Movement.Kind != "expense" || ap.Movement.Amount != 23.4 {
		t.Fatalf("apuntar: %+v %s", ap, msg)
	}
	if msg := add(map[string]any{"amount_eur": 30, "concept": "Cena", "category": "ocio", "day": "2026-11-07"}); msg != "" || ap.Movement.Category != "Ocio" {
		t.Fatalf("con categoría: %+v %s", ap, msg)
	}
	for want, args := range map[string]map[string]any{
		"las que hay: ":    {"amount_eur": 30, "concept": "Cena", "category": "caprichos"},
		"Falta el importe": {"amount_eur": 0, "concept": "Nada"},
		"va en positivo":   {"amount_eur": -5, "concept": "Nada"},
	} {
		if msg := add(args); !strings.Contains(msg, want) {
			t.Errorf("%v: %q, quiero %q", args, msg, want)
		}
	}
	if msg := add(map[string]any{"amount_eur": 1500, "concept": "Nómina", "kind": "income", "day": "2026-11-01"}); msg != "" || ap.Budget != nil {
		t.Fatal(msg)
	}
	if msg := add(map[string]any{"amount_eur": 40, "concept": "Supermercado", "day": "2026-10-15"}); msg != "" {
		t.Fatal(msg)
	}

	// Presupuesto: ponerlo, y al apuntar cómo va el de su categoría.
	budget := func(category string, eur float64) string {
		return call(t, ana, "gastos_presupuesto", map[string]any{"budgets": []any{map[string]any{"category": category, "budget_eur": eur}}}, nil)
	}
	if msg := budget("Transporte", 50); msg != "" {
		t.Fatal(msg)
	}
	if msg := budget("Transporte", 0); !strings.Contains(msg, "en la web") {
		t.Errorf("el asistente quita un presupuesto: %q", msg)
	}
	if msg := add(map[string]any{"amount_eur": 40, "concept": "Taxi"}); msg != "" || ap.Budget == nil || !ap.Budget.Over || ap.Budget.Left != -13.4 || ap.Budget.Spent != 63.4 {
		t.Fatalf("presupuesto al apuntar: %+v %s", ap.Budget, msg)
	}
	taxi := ap.Movement.ID

	// Lista y resumen.
	type listed struct {
		Month    string
		Total    int
		Items    []toolMovement
		Expenses float64 `json:"expenses_eur"`
		Income   float64 `json:"income_eur"`
	}
	list := func(sess string, args map[string]any) (out listed, msg string) {
		t.Helper()
		s := ana
		if sess == "luis" {
			s = luis
		}
		return out, call(t, s, "gastos_lista", args, &out)
	}
	var ls listed
	if msg := call(t, ana, "gastos_lista", nil, &ls); msg != "" || ls.Month != "2026-11" || ls.Total != 4 || ls.Expenses != 93.4 || ls.Income != 1500 {
		t.Fatalf("lista: %+v %s", ls, msg)
	}
	ls = listed{}
	if msg := call(t, ana, "gastos_lista", map[string]any{"text": "taxi"}, &ls); msg != "" || ls.Total != 1 || ls.Items[0].Concept != "Taxi" {
		t.Fatalf("lista por texto: %+v %s", ls, msg)
	}
	ls = listed{}
	if msg := call(t, ana, "gastos_lista", map[string]any{"month": "2026-10", "category": "comida"}, &ls); msg != "" || ls.Total != 1 {
		t.Fatalf("lista de octubre: %+v %s", ls, msg)
	}
	if _, msg := list("ana", map[string]any{"month": "octubre"}); !strings.Contains(msg, "AAAA-MM") {
		t.Fatalf("mes mal: %q", msg)
	}
	var sum struct {
		Expenses float64 `json:"expenses_eur"`
		Balance  float64 `json:"balance_eur"`
		Left     float64 `json:"budget_left_eur"`
		DaysLeft int     `json:"days_left"`
		Previous struct {
			Expenses float64 `json:"expenses_eur"`
		}
		Months     []any
		Categories []toolBudget
	}
	if msg := call(t, ana, "gastos_resumen", nil, &sum); msg != "" || sum.Expenses != 93.4 || sum.Balance != 1406.6 || sum.Previous.Expenses != 40 || sum.Left != -13.4 ||
		sum.DaysLeft != 21 || len(sum.Months) != 6 || sum.Categories[0].Category != "Transporte" || !sum.Categories[0].Over || sum.Categories[1].Over {
		t.Fatalf("resumen: %+v %s", sum, msg)
	}

	// Suscripciones: crear y registrar el cobro.
	if msg := call(t, ana, "gastos_suscripcion_crear", map[string]any{"name": "Plataforma de ejemplo", "amount_eur": 12.99, "period": "monthly"}, nil); !strings.Contains(msg, "next") {
		t.Fatalf("sin fecha: %q", msg)
	}
	if msg := call(t, ana, "gastos_suscripcion_crear", map[string]any{"name": "Plataforma de ejemplo", "amount_eur": 12.99, "period": "mensual", "next": "2026-11-20"}, nil); !strings.Contains(msg, "cada cuánto") {
		t.Fatalf("periodicidad que no existe: %q", msg)
	}
	var created struct{ Subscription toolSub }
	if msg := call(t, ana, "gastos_suscripcion_crear", map[string]any{"name": "Plataforma de ejemplo", "amount_eur": 12.99, "period": "monthly", "next": "2026-11-20"}, &created); msg != "" ||
		created.Subscription.Category != "Suscripciones" || created.Subscription.Notice != 3 {
		t.Fatalf("crear suscripción: %+v %s", created, msg)
	}
	sid := created.Subscription.ID
	var subs struct {
		Items []toolSub
		Month float64 `json:"month_eur"`
		Year  float64 `json:"year_eur"`
	}
	if msg := call(t, ana, "gastos_suscripciones", nil, &subs); msg != "" || len(subs.Items) != 1 || subs.Month != 12.99 || subs.Year != 155.88 {
		t.Fatalf("suscripciones: %+v %s", subs, msg)
	}
	var charged struct {
		Movement     toolMovement
		Subscription toolSub
	}
	if msg := call(t, ana, "gastos_suscripcion_cobrar", map[string]any{"id": sid}, &charged); msg != "" || charged.Movement.Amount != 12.99 || charged.Subscription.Next != "2026-12-20" {
		t.Fatalf("registrar cobro: %+v %s", charged, msg)
	}

	// Luis no ve ni toca nada de ana.
	if ls, msg := list("luis", nil); msg != "" || ls.Total != 0 {
		t.Fatalf("luis ve los movimientos de ana: %+v", ls)
	}
	subs.Items = nil
	if msg := call(t, luis, "gastos_suscripciones", nil, &subs); msg != "" || len(subs.Items) != 0 {
		t.Fatalf("luis ve las suscripciones de ana: %+v", subs)
	}
	for tool, id := range map[string]string{"gastos_suscripcion_cobrar": sid, "gastos_suscripcion_borrar": sid, "gastos_borrar": taxi} {
		if msg := call(t, luis, tool, map[string]any{"id": id}, nil); !strings.Contains(msg, "No existe") {
			t.Errorf("luis usa %s con lo de ana: %q", tool, msg)
		}
	}

	// Borrar: se pregunta con lo que es, y solo se hace cuando la persona dice que sí.
	text, yes := e.asks(ana, "ana", "gastos_borrar", false, map[string]any{"id": taxi})
	if text != "gasto de 40,00 € · «Taxi» · 9 nov 2026" {
		t.Errorf("pregunta: %q", text)
	}
	if ls = (listed{}); call(t, ana, "gastos_lista", map[string]any{"text": "taxi"}, &ls) != "" || ls.Total != 1 {
		t.Fatal("se ha borrado sin confirmar")
	}
	if code, body := yes(); code != 200 {
		t.Fatalf("confirmar: %d %s", code, body)
	}
	if ls = (listed{}); call(t, ana, "gastos_lista", map[string]any{"text": "taxi"}, &ls) != "" || ls.Total != 0 {
		t.Fatal("confirmado, y sigue")
	}
	text, yes = e.asks(ana, "ana", "gastos_suscripcion_borrar", false, map[string]any{"id": sid})
	if text != "suscripción «Plataforma de ejemplo» · 12,99 € mensual · próximo cobro el 20 dic 2026" {
		t.Errorf("pregunta: %q", text)
	}
	if code, body := yes(); code != 200 {
		t.Fatalf("confirmar: %d %s", code, body)
	}
	// Cobrar algo que ha pedido un correo también se pregunta.
	if msg := call(t, ana, "gastos_suscripcion_crear", map[string]any{"name": "Gimnasio de ejemplo", "amount_eur": 35, "period": "monthly", "next": "2026-11-05", "account": "Tarjeta"}, &created); msg != "" {
		t.Fatal(msg)
	}
	text, _ = e.asks(ana, "ana", "gastos_suscripcion_cobrar", true, map[string]any{"id": created.Subscription.ID})
	if text != "gasto de 35,00 € · «Gimnasio de ejemplo» · 5 nov 2026 · categoría «Suscripciones» · cuenta «Tarjeta» · el siguiente cobro será el 5 dic 2026" {
		t.Errorf("pregunta: %q", text)
	}
}
