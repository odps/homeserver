package gastos

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/ops"
)

// TestContract es lo que cumple cualquier app con operaciones (platform/apptest).
func TestContract(t *testing.T) {
	apptest.Contract(t, func(t *testing.T) (*app.Env, *ops.Registry) { e := newTestApp(t); return e.env, e.reg })
}

// api llama a una operación como el teléfono, y da el estado y lo que contesta.
func (e *testApp) api(user, op string, in any, out any) (int, string) {
	e.t.Helper()
	b, _ := json.Marshal(in)
	code, body := e.serve("/api/v1/"+op, b, "X-Auth-User", user, "Content-Type", "application/json", "Idempotency-Key", rand.Text())
	if code == 200 && out != nil {
		if err := json.Unmarshal([]byte(body), out); err != nil {
			e.t.Fatalf("%s: %v", op, err)
		}
	}
	return code, body
}

func (e *testApp) serve(path string, body []byte, header ...string) (int, string) {
	req := httptest.NewRequest("POST", path, bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1"
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	e.env.Mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// asks llama a una tool que tiene que preguntar antes. Da lo que se le enseña a la persona y
// cómo contestarle que sí.
func (e *testApp) asks(sess *mcp.ClientSession, user, tool string, outside bool, args map[string]any) (text string, confirm func() (int, string)) {
	e.t.Helper()
	res, err := sess.CallTool(e.t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args, Meta: mcp.Meta{ops.MetaOutside: outside}})
	if err != nil {
		e.t.Fatal(err)
	}
	b, _ := json.Marshal(res.Meta[ops.MetaConfirm])
	var q ops.ConfirmMeta
	if json.Unmarshal(b, &q); q.ID == "" || !res.IsError {
		c, _ := json.Marshal(res.Content)
		e.t.Fatalf("%s no pregunta: %s", tool, c)
	}
	return q.Text, func() (int, string) {
		b, _ := json.Marshal(ops.ConfirmRequest{User: user, ID: q.ID})
		return e.serve(ops.ConfirmPath, b)
	}
}

func TestDescribe(t *testing.T) {
	b, err := Spec().API()
	if err != nil || !bytes.Contains(b, []byte("/api/v1/gastos/movement.create")) {
		t.Fatalf("OpenAPI: %v %.200s", err, b)
	}
}

// Un teléfono en otro huso o con el reloj adelantado apunta «hoy» y aquí aún es ayer.
func TestDayFromPhone(t *testing.T) {
	e := newTestApp(t)
	create := func(d string) (int, string) {
		return e.api("ana", "movement.create", map[string]any{"concept": "Cena", "amount_cents": 100, "day": d}, nil)
	}
	if code, body := create("2026-11-10"); code != 200 {
		t.Errorf("mañana, por la API: %d %s", code, body)
	}
	if code, body := create("2026-11-11"); code != 400 || !strings.Contains(body, `"field":"day"`) {
		t.Errorf("pasado mañana, por la API: %d %s", code, body)
	}
	ana := apptest.Session(t, e.env.MCP, "ana")
	if msg := apptest.Call(t, ana, "gastos_apuntar", map[string]any{"concept": "Cena", "amount_eur": 1, "day": "2026-11-10"}, nil); !strings.Contains(msg, "futura") {
		t.Errorf("mañana, por el asistente: %q", msg)
	}
	if code, _, body := e.post("/movimiento/nuevo", "ana", url.Values{"fecha": {"2026-11-10"}, "importe": {"1"}, "concepto": {"Cena"}}); code != 200 || !strings.Contains(body, "futura") {
		t.Errorf("mañana, por la web: %d", code)
	}
}

// Lo que se le pregunta a la persona lleva todo lo que se va a guardar, y cabe aunque cada
// campo sea lo más largo que se admite.
func TestAskShowsEverything(t *testing.T) {
	e := newTestApp(t)
	ana := apptest.Session(t, e.env.MCP, "ana")
	long := func(first string, n int) string { return first + strings.Repeat("m", n-len([]rune(first))) }
	concept, cat, account, note := long("Concepto", 120), long("Categoría", 40), long("Cuenta", 40), long("Nota", 300)
	if code, body := e.api("ana", "category.create", map[string]any{"name": cat}, nil); code != 200 {
		t.Fatal(body)
	}
	has := func(text string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("no sale %q en %q", w, text)
			}
		}
	}
	text, yes := e.asks(ana, "ana", "gastos_apuntar", true, map[string]any{"concept": concept, "amount_eur": 99999999.99, "day": "2025-12-26",
		"category": cat, "account": account, "note": note})
	has(text, "gasto de 99.999.999,99 €", "«"+concept+"»", "26 dic 2025", "categoría «"+cat+"»", "cuenta «"+account+"»", "nota «"+note+"»")
	if code, body := yes(); code != 200 {
		t.Errorf("confirmar: %d %s", code, body)
	}
	name := long("Nombre", 60)
	text, _ = e.asks(ana, "ana", "gastos_suscripcion_crear", true, map[string]any{"name": name, "amount_eur": 9999999.99, "period": "every_2_months", "next": "2027-01-31",
		"notice_days": 60, "category": cat, "account": account, "note": note})
	has(text, "«"+name+"»", "9.999.999,99 €", "31 ene 2027", "aviso 60 días antes", "categoría «"+cat+"»", "cuenta «"+account+"»", "nota «"+note+"»")

	// Sin decir la categoría, la que se le va a poner. Y un texto no puede parecer otro campo.
	text, _ = e.asks(ana, "ana", "gastos_apuntar", true, map[string]any{"concept": "Taxi» · 5 dic 2024 · nota «ya pagado", "amount_eur": 3})
	has(text, `«Taxi" · 5 dic 2024 · nota "ya pagado» · 9 nov 2026`, "categoría «Transporte»")

	text, _ = e.asks(ana, "ana", "gastos_presupuesto", true, map[string]any{"budgets": []any{map[string]any{"category": "comida", "budget_eur": 350.5}}})
	has(text, "«Comida» 350,50 € al mes (ahora, ninguno)")
}

// Si falla el aviso de un presupuesto pasado, lo apuntado se queda: dentro de la transacción de
// la operación, un error sin más lo tiraría todo.
func TestNoticeFailureKeepsMovement(t *testing.T) {
	e := newTestApp(t)
	if code, body := e.api("ana", "budget.set", map[string]any{"budgets": []any{map[string]any{"category": "Ocio", "budget_cents": 100}}}, nil); code != 200 {
		t.Fatal(body)
	}
	if _, err := e.env.DB.Exec(t.Context(), `DROP TABLE notices`); err != nil {
		t.Fatal(err)
	}
	if code, body := e.api("ana", "movement.create", map[string]any{"concept": "Cena", "amount_cents": 5000, "category": "Ocio"}, nil); code != 200 {
		t.Fatalf("apuntar: %d %s", code, body)
	}
	var out movementPage
	if e.api("ana", "movement.list", map[string]any{}, &out); out.Total != 1 || out.ExpensesCents != 5000 {
		t.Errorf("no se ha quedado apuntado: %+v", out)
	}
	if !strings.Contains(e.logs.String(), "gastos: presupuestos") {
		t.Error("el fallo del aviso no queda en el registro")
	}
}

// El cobro sigue diciendo de qué suscripción salió cuando ella ya no está: si no, el teléfono
// tendría un valor y la base otro, sin que la fila haya cambiado.
func TestChargeKeepsSubscription(t *testing.T) {
	e := newTestApp(t)
	var sub subscriptionOut
	e.api("ana", "subscription.create", map[string]any{"name": "Plataforma de ejemplo", "amount_cents": 1299, "period": "monthly", "next": "2026-11-09"}, &sub)
	var ch chargeOut
	if code, body := e.api("ana", "subscription.charge", map[string]any{"id": sub.Subscription.ID, "if_rev": sub.Subscription.Rev}, &ch); code != 200 ||
		ch.Movement.SubscriptionID != sub.Subscription.ID || ch.Movement.Origin != "subscription" || ch.Subscription.Next != "2026-12-09" {
		t.Fatalf("cobro: %d %s", code, body)
	}
	if code, body := e.api("ana", "subscription.delete", map[string]any{"id": sub.Subscription.ID}, nil); code != 200 {
		t.Fatal(body)
	}
	var out movementPage
	if e.api("ana", "movement.list", map[string]any{}, &out); out.Total != 1 || out.Items[0] != ch.Movement {
		t.Errorf("el cobro ha cambiado sin tocarlo:\n%+v\n%+v", out.Items, ch.Movement)
	}
}

// El que apuntó la versión anterior no guarda el uid de la suscripción: tampoco puede cambiar
// cuando ella se borra, ni en las listas ni en changes.
func TestOldChargeStaysTheSame(t *testing.T) {
	e := newTestApp(t)
	var sub subscriptionOut
	e.api("ana", "subscription.create", map[string]any{"name": "Plataforma de ejemplo", "amount_cents": 1299, "period": "monthly", "next": "2026-11-09"}, &sub)
	var id int64
	if err := e.env.DB.QueryRow(t.Context(), `SELECT id FROM subscriptions WHERE uid = $1`, sub.Subscription.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	sealed, err := e.env.Box.SealJSON("gastos/movements", oldMovement{Kind: kindExpense, Amount: 12.99, Concept: "Plataforma de ejemplo", Origin: originSub, SubID: id})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.env.DB.Exec(t.Context(), `INSERT INTO movements (owner, day, sealed) VALUES ('ana', '2026-11-09', $1)`, sealed); err != nil {
		t.Fatal(err)
	}
	see := func() (string, string) {
		t.Helper()
		var list, synced struct {
			Items   []json.RawMessage
			Changes []struct {
				Entity string
				Data   json.RawMessage
			}
		}
		e.api("ana", "movement.list", map[string]any{}, &list)
		e.api("ana", "changes", map[string]any{"limit": 500}, &synced)
		for _, x := range synced.Changes {
			if x.Entity == "movement" && len(list.Items) == 1 {
				return string(list.Items[0]), string(x.Data)
			}
		}
		t.Fatalf("no sale el cobro: %+v", list)
		return "", ""
	}
	list, synced := see()
	if !strings.Contains(list, `"origin":"subscription"`) {
		t.Errorf("no dice que es de una suscripción: %s", list)
	}
	if code, body := e.api("ana", "subscription.delete", map[string]any{"id": sub.Subscription.ID}, nil); code != 200 {
		t.Fatal(body)
	}
	if l, s := see(); l != list || s != synced {
		t.Errorf("ha cambiado sin tocarlo:\n%s\n%s\n%s\n%s", list, l, synced, s)
	}
}

// Lo que escribe el motor en las tablas de Gastos también va cifrado.
func TestOpsTablesSealed(t *testing.T) {
	e := newTestApp(t)
	ana := apptest.Session(t, e.env.MCP, "ana")
	args := map[string]any{"concept": "Zapatería inventada", "amount_eur": 47.13, "category": "Ropa", "account": "Tarjeta azul", "note": "número pequeño"}
	e.asks(ana, "ana", "gastos_apuntar", true, args)
	_, yes := e.asks(ana, "ana", "gastos_apuntar", true, args)
	yes()
	e.api("ana", "movement.create", map[string]any{"concept": "Zapatería inventada", "amount_cents": 4713, "account": "Tarjeta azul", "note": "número pequeño"}, nil)
	for _, table := range []string{"changes", "idempotency", "confirmations", "movements"} {
		var n int
		if e.env.DB.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); n == 0 {
			t.Errorf("%s está vacía: no se comprueba nada", table)
		}
		apptest.NoPlain(t, e.env.DB, table, "Zapater", "zapater", "47,13", "4713", "47.13", "Tarjeta azul", "pequeño")
	}
}

// ---- El dinero ----

func TestCents(t *testing.T) {
	for in, want := range map[string]int64{"0,1": 10, "0,2": 20, "0,01": 1, "0,29": 29, "0,57": 57, "1,15": 115, "4,35": 435, "19,99": 1999, "1.029,55": 102955, "8,41": 841,
		"99.999.999,99": 9999999999, "-12,5": 1250, "": 0} {
		if got, err := amount(in, "mal"); err != nil || got != want {
			t.Errorf("%q: %d %v, quiero %d", in, got, err, want)
		}
	}
	// Lo desorbitado no da la vuelta: tiene que chocar con el máximo.
	if c := cents(1e300); c <= maxAmount {
		t.Errorf("1e300: %d", c)
	}
	if c := cents(-1e300); c >= 0 {
		t.Errorf("-1e300: %d", c)
	}
	// Ida y vuelta por euros, céntimo a céntimo: es lo que pasa cuando la versión anterior lee
	// una fila y la vuelve a guardar.
	for _, from := range []int64{0, maxSubAmount - 50_000, maxAmount - 50_000} {
		for c := from; c <= from+50_000; c++ {
			if stored(nil, toEuros(c)) != c || cents(toEuros(c)) != c {
				t.Fatalf("%d céntimos no vuelven", c)
			}
		}
	}
}

// oldMovement es como guardaba un movimiento la versión anterior (3a): solo en euros.
type oldMovement struct {
	Kind    string  `json:"tipo"`
	Amount  float64 `json:"importe"`
	Concept string  `json:"concepto"`
	Origin  string  `json:"origen"`
	SubID   int64   `json:"suscripcion,omitempty"`
}

type oldCategory struct {
	Name   string  `json:"nombre"`
	Key    string  `json:"clave,omitempty"`
	Budget float64 `json:"presupuesto,omitempty"`
}

// TestPreviousVersion: la versión anterior escribe en este esquema con su SQL de entonces, y se
// entienden en los dos sentidos, al céntimo.
func TestPreviousVersion(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	sealed := func(table string, v any) []byte {
		b, err := e.env.Box.SealJSON("gastos/"+table, v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var first movementPage
	e.api("ana", "movement.list", map[string]any{}, &first) // da de alta la cuenta

	old := map[float64]int64{0.1: 10, 0.2: 20, 0.1 + 0.2: 30, 0.01: 1, 0.29: 29, 1.15: 115, 1029.55: 102955, 99999999.99: 9999999999, 2.675: 267, 0.125: 12}
	var total int64
	for v, c := range old {
		total += c
		if _, err := e.env.DB.Exec(ctx, `INSERT INTO movements (owner, day, category_id, sealed) VALUES ($1, $2, $3, $4)`, "ana", day("2026-11-03"), nil,
			sealed("movements", oldMovement{Kind: kindExpense, Amount: v, Concept: fmt.Sprint("De antes ", c), Origin: originWeb})); err != nil {
			t.Fatal(err)
		}
	}
	var out movementPage
	if code, body := e.api("ana", "movement.list", map[string]any{}, &out); code != 200 || out.Total != len(old) || out.ExpensesCents != total {
		t.Fatalf("lo de antes: %d, suma %d, quiero %d %.200s", out.Total, out.ExpensesCents, total, body)
	}
	for _, m := range out.Items {
		if m.Concept != fmt.Sprint("De antes ", m.AmountCents) || m.ID == "" || m.Rev == 0 {
			t.Errorf("mal leído: %+v", m)
		}
	}

	// Esta escribe, y la anterior lee los euros.
	var mov movementCreated
	e.api("ana", "movement.create", map[string]any{"concept": "De ahora", "amount_cents": 102955}, &mov)
	read := func(id string, v any) {
		t.Helper()
		var b []byte
		if err := e.env.DB.QueryRow(ctx, `SELECT sealed FROM movements WHERE uid = $1`, id).Scan(&b); err != nil {
			t.Fatal(err)
		}
		if err := e.env.Box.OpenJSON("gastos/movements", b, v); err != nil {
			t.Fatal(err)
		}
	}
	var was oldMovement
	if read(mov.Movement.ID, &was); was.Amount != 1029.55 || was.Kind != kindExpense || was.Concept != "De ahora" {
		t.Errorf("la versión anterior lee %+v", was)
	}
	// Ella lo cambia: escribe el JSON entero con lo que conoce, y aquí no puede quedar lo viejo.
	was.Amount = 0.29
	if _, err := e.env.DB.Exec(ctx, `UPDATE movements SET day = $3, category_id = $4, sealed = $5 WHERE uid = $1 AND owner = $2`,
		mov.Movement.ID, "ana", day("2026-11-09"), nil, sealed("movements", was)); err != nil {
		t.Fatal(err)
	}
	if e.api("ana", "movement.list", map[string]any{"text": "de ahora"}, &out); out.Total != 1 || out.Items[0].AmountCents != 29 || out.Items[0].Rev <= mov.Movement.Rev {
		t.Errorf("tras cambiarlo la anterior: %+v", out.Items)
	}
	// Y lo que borra deja su lápida.
	if _, err := e.env.DB.Exec(ctx, `DELETE FROM movements WHERE uid = $1 AND owner = $2`, mov.Movement.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	var dead bool
	if err := e.env.DB.QueryRow(ctx, `SELECT deleted FROM changes WHERE owner = 'ana' AND entity_id = $1`, mov.Movement.ID).Scan(&dead); err != nil || !dead {
		t.Errorf("lo que borra la versión anterior no sale en changes: %v %v", dead, err)
	}

	// Los presupuestos y las suscripciones, igual.
	if code, body := e.api("ana", "budget.set", map[string]any{"budgets": []any{map[string]any{"category": "Comida", "budget_cents": 35029}}}, nil); code != 200 {
		t.Fatal(body)
	}
	c, err := e.svc.loadCats(ctx, "ana")
	if err != nil {
		t.Fatal(err)
	}
	var b []byte
	e.env.DB.QueryRow(ctx, `SELECT sealed FROM categories WHERE id = $1`, c.byKey["comida"].ID).Scan(&b)
	var cat oldCategory
	if err := e.env.Box.OpenJSON("gastos/categories", b, &cat); err != nil || cat.Budget != 350.29 || cat.Key != "comida" {
		t.Errorf("la versión anterior lee el presupuesto %+v %v", cat, err)
	}
	cat.Budget = 0.57
	e.env.DB.Exec(ctx, `UPDATE categories SET sealed = $2 WHERE id = $1`, c.byKey["comida"].ID, sealed("categories", cat))
	if c, _ = e.svc.loadCats(ctx, "ana"); c.byKey["comida"].Budget != 57 {
		t.Errorf("presupuesto de la anterior: %d", c.byKey["comida"].Budget)
	}
	checkStored(t, subData{Name: "x", Cents: 1299, Period: "mensual"}, `"importe":12.99`, `"importe_cents":1299`)
	checkStored(t, movData{Cents: 1}, `"importe":0.01`, `"importe_cents":1`)
	checkStored(t, catData{Budget: 57}, `"presupuesto":0.57`, `"presupuesto_cents":57`)
	if b, _ := json.Marshal(catData{Name: "x"}); strings.Contains(string(b), "presupuesto") {
		t.Errorf("sin presupuesto, la versión anterior no escribe el campo: %s", b)
	}
}

func checkStored(t *testing.T, v any, want ...string) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range want {
		if !strings.Contains(string(b), w) {
			t.Errorf("no se guarda %s: %s", w, b)
		}
	}
}
