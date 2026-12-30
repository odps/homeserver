package gastos

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"homeserver/platform/apptest"
)

type obj = map[string]any

// call llama a una operación por la dirección de la app y exige ese estado.
func (e *testApp) call(op string, in obj, want int, header ...string) string {
	e.t.Helper()
	code, _, body := apptest.API(e.t, e.url, "ana", op, in, header...)
	if code != want {
		e.t.Fatalf("%s: %d, quería %d: %s", op, code, want, body)
	}
	return body
}

func decode[T any](t *testing.T, body string) (v T) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

var (
	reUID    = regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`)
	reRandom = regexp.MustCompile(`"(next_cursor|request_id)":"[^"]+"`)
)

// Los ejemplos que leen también los tests de la app de Android: lo que usa su pantalla. Los
// ids salen al azar, así que cada uno se cambia por otro fijo, el mismo en todos los ficheros.
func TestFixtures(t *testing.T) {
	e := newTestApp(t)
	ids := map[string]string{}
	save := func(name, body string) {
		t.Helper()
		body = reUID.ReplaceAllStringFunc(body, func(id string) string {
			if ids[id] == "" {
				ids[id] = fmt.Sprintf("019b5a60-0000-7000-8000-%012d", len(ids)+1)
			}
			return ids[id]
		})
		apptest.Fixture(t, "gastos", name, []byte(reRandom.ReplaceAllString(body, `"$1":"de-ejemplo"`)))
	}
	reads := func(suffix string, ops ...string) {
		t.Helper()
		for _, op := range ops {
			save(op+suffix, e.call(op, obj{}, 200))
		}
	}
	reads("-vacio", "month.summary", "movement.list", "subscription.list")

	// Una categoría que se borra deja un movimiento y una suscripción sin ella.
	e.seed()
	e.call("subscription.create", obj{"name": "Una suscripción con un nombre tan largo que en el móvil no cabe", "amount_cents": 599,
		"period": "every_2_months", "next": "2026-12-31", "notice_days": -1, "category": "Ropa", "account": "Tarjeta", "note": "la familiar"}, 200)
	for _, x := range decode[struct{ Items []categoryDTO }](t, e.call("category.list", obj{}, 200)).Items {
		if x.Name == "Ropa" {
			e.call("category.delete", obj{"id": x.ID}, 200)
		}
	}
	reads("", "month.summary", "movement.list", "subscription.list", "category.list")
	save("month.summary-anterior", e.call("month.summary", obj{"month": "2026-10"}, 200))
	save("movement.list-sigue", e.call("movement.list", obj{"limit": 2}, 200))

	created := e.call("movement.create", obj{"concept": "Entradas de cine", "amount_cents": 1850, "day": "2026-11-09", "category": "Ocio",
		"account": "Tarjeta", "note": "con palomitas"}, 200)
	save("movement.create", created)
	mov := decode[movementCreated](t, created)
	if mov.Budget == nil || !mov.Budget.Over {
		t.Errorf("el ejemplo tiene que pasarse del presupuesto: %+v", mov.Budget)
	}
	save("movement.create-ingreso", e.call("movement.create", obj{"concept": "Venta de una bici", "amount_cents": 6000, "kind": "income", "day": "2026-11-08"}, 200))
	change := obj{"id": mov.Movement.ID, "if_rev": mov.Movement.Rev, "concept": "Entradas de cine", "amount_cents": 1580, "kind": "expense", "day": "2026-11-09", "category": "Ocio"}
	save("movement.update", e.call("movement.update", change, 200))
	save("movement.update-cambiado", e.call("movement.update", change, 409))
	save("movement.create-sin-importe", e.call("movement.create", obj{"concept": "Café", "amount_cents": 0}, 400))
	save("movement.delete", e.call("movement.delete", obj{"id": mov.Movement.ID}, 200))
	save("movement.delete-no-esta", e.call("movement.delete", obj{"id": mov.Movement.ID}, 404))

	created = e.call("subscription.create", obj{"name": "Periódico de ejemplo", "amount_cents": 999, "period": "monthly", "next": "2026-11-09"}, 200)
	save("subscription.create", created)
	sub := decode[subscriptionOut](t, created).Subscription
	updated := e.call("subscription.update", obj{"id": sub.ID, "if_rev": sub.Rev, "name": sub.Name, "amount_cents": 1099, "period": "monthly", "next": "2026-11-09",
		"notice_days": 3, "category": sub.CategoryID}, 200)
	save("subscription.update", updated)
	charge := obj{"id": sub.ID, "if_rev": decode[subscriptionOut](t, updated).Subscription.Rev}
	save("subscription.charge", e.call("subscription.charge", charge, 200))
	save("subscription.charge-cambiada", e.call("subscription.charge", charge, 409))
	save("subscription.delete", e.call("subscription.delete", obj{"id": sub.ID}, 200))
}

// Lo hecho sin red llega horas después: lo que promete el contrato de la pantalla.
func TestLateFromPhone(t *testing.T) {
	e := newTestApp(t)
	sub := decode[subscriptionOut](t, e.call("subscription.create", obj{"name": "Plataforma de ejemplo", "amount_cents": 1299, "period": "monthly",
		"next": "2026-11-10", "notice_days": 3}, 200)).Subscription

	// Se apuntó y se perdió la respuesta: al día siguiente se repite, y es el mismo gasto de ayer.
	key := []string{"Idempotency-Key", "gasto-apuntado-sin-red"}
	expense := obj{"concept": "Café", "amount_cents": 150, "day": "2026-11-09"}
	first := e.call("movement.create", expense, 200, key...)
	e.c.Set(at(24+10, 0))
	if again := e.call("movement.create", expense, 200, key...); again != first {
		t.Errorf("al repetir contesta otra cosa:\n%s\n%s", first, again)
	}

	// Mientras, el aviso del cobro ha cambiado el rev de la suscripción, pero no su próximo cobro:
	// por él sabe el teléfono que nadie lo ha registrado y que puede mandarlo con el rev nuevo.
	e.svc.tasks.Pass(t.Context())
	type conflict struct {
		Error struct {
			Code    string
			Details struct{ Current subscriptionDTO }
		}
	}
	now := decode[conflict](t, e.call("subscription.charge", obj{"id": sub.ID, "if_rev": sub.Rev}, 409)).Error
	if now.Code != "conflict" || now.Details.Current.Next != sub.Next || now.Details.Current.Rev <= sub.Rev {
		t.Fatalf("tras el aviso: %+v", now)
	}
	e.call("subscription.charge", obj{"id": sub.ID, "if_rev": now.Details.Current.Rev}, 200)
	// Y otro teléfono, que no lo sabía, ve que ya está en el siguiente.
	now = decode[conflict](t, e.call("subscription.charge", obj{"id": sub.ID, "if_rev": sub.Rev}, 409)).Error
	if now.Details.Current.Next != "2026-12-10" {
		t.Errorf("tras registrarlo: %+v", now)
	}
	if list := decode[movementPage](t, e.call("movement.list", obj{}, 200)); list.Total != 2 || list.ExpensesCents != 1449 {
		t.Errorf("tiene que haber un café y un cobro: %+v", list)
	}

	// La categoría elegida ya no está: dice qué campo es, y sin ella se apunta igual.
	expense["category"] = exampleID
	if body := e.call("movement.create", expense, 400); !strings.Contains(body, `"field":"category"`) {
		t.Errorf("no dice que es la categoría: %s", body)
	}
}

// La página de la web se abrió antes y el cobro ya se ha registrado desde el teléfono: su botón
// no puede apuntar también el siguiente.
func TestWebChargesOnlyWhatItShows(t *testing.T) {
	e := newTestApp(t)
	sub := decode[subscriptionOut](t, e.call("subscription.create", obj{"name": "Plataforma de ejemplo", "amount_cents": 1299, "period": "monthly",
		"next": "2026-11-09"}, 200)).Subscription
	list, err := e.svc.store.subscriptions(t.Context(), "ana")
	if err != nil {
		t.Fatal(err)
	}
	page := "/suscripcion/" + idStr(list[0].ID)
	const shown = `name="proximo" value="2026-11-09">` + "\n"
	for _, p := range []string{"/suscripciones", page} {
		_, body := e.get(p, "ana")
		if _, form, _ := strings.Cut(body, page+`/cobro"`); !strings.Contains(strings.Split(form, "</form>")[0], shown) {
			t.Errorf("%s no dice qué cobro registra", p)
		}
	}
	e.call("subscription.charge", obj{"id": sub.ID, "if_rev": sub.Rev}, 200)
	stale := url.Values{"proximo": {"2026-11-09"}}
	if code, loc, body := e.post(page+"/cobro", "ana", stale); code != 200 || loc != "" || !strings.Contains(body, "ya no es el que toca") {
		t.Errorf("con la página de antes: %d %q", code, loc)
	}
	if n := decode[movementPage](t, e.call("movement.list", obj{}, 200)).Total; n != 1 {
		t.Errorf("hay %d cobros, y era uno", n)
	}
	if _, loc, _ := e.post(page+"/cobro", "ana", url.Values{"proximo": {"2026-12-09"}}); loc != "/suscripciones?ok=cobro" {
		t.Errorf("el siguiente, visto: %q", loc)
	}
}
