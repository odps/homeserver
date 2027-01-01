package hilo

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"homeserver/platform/apptest"
)

var uuids = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f-]{21}`)

// TestFixtures guarda lo que contesta la API en api/fixtures/hilo, que es lo que leen los tests de
// la app de Android.
func TestFixtures(t *testing.T) {
	e := newTestApp(t)
	scenes(e)
	base := apptest.Serve(t, e.env)
	// Los ids salen al azar: en los ejemplos, por el orden en que aparecen, y siempre el mismo.
	var seen []string
	fix := func(name, user, op string, in any, want int) {
		t.Helper()
		code, _, body := apptest.API(t, base, user, op, in)
		if code != want {
			t.Fatalf("%s: %d %s", name, code, body)
		}
		body = uuids.ReplaceAllStringFunc(body, func(id string) string {
			if !slices.Contains(seen, id) {
				seen = append(seen, id)
			}
			return fmt.Sprintf("019b5a60-0000-7000-8000-%012d", slices.Index(seen, id)+1)
		})
		body = regexp.MustCompile(`"request_id":"[^"]*"`).ReplaceAllString(body, `"request_id":"ejemplo-1234"`)
		apptest.Fixture(t, "hilo", name, []byte(body))
	}
	type obj = map[string]any
	none := obj{}
	// step es el id del paso n de la primera madriguera abierta.
	step := func(user string, n int) obj {
		t.Helper()
		b := e.burrow(user, e.today(user).Reading.Burrow.ID)
		return obj{"id": b.Steps[n-1].ID}
	}

	fix("today.get", "ana", "today.get", none, 200)
	for _, user := range []string{"nueva", "leyendo", "escribiendo", "tope", "fallo", "pedir", "camino", "sincamino", "puerta", "elegir", "buscando", "sinpuertas", "nada"} {
		fix("today.get-"+user, user, "today.get", none, 200)
	}
	fix("step.get", "ana", "step.get", step("ana", 2), 200)
	fix("step.get-leida", "ana", "step.get", step("ana", 1), 200)
	fix("step.get-cerrada", "ana", "step.get", step("ana", 3), 200)
	fix("step.get-escribiendo", "escribiendo", "step.get", step("escribiendo", 2), 200)
	fix("step.get-ultima", "ultima", "step.get", step("ultima", 6), 200)
	fix("burrow.list", "ana", "burrow.list", none, 200)
	fix("settings.get", "ana", "settings.get", none, 200)

	// Y lo que contesta a lo que se hace, por orden.
	fix("review.answer", "ana", "review.answer", obj{"id": e.today("ana").Review.ID, "remembered": true}, 200)
	second, burrow := step("ana", 2), obj{"id": e.today("ana").Reading.Burrow.ID}
	closed := obj{"id": step("ana", 3)["id"], "opinion": "liked"}
	fix("step.finish-cerrada", "ana", "step.finish", closed, 409)
	fix("step.open", "ana", "step.open", second, 200)
	fix("step.finish", "ana", "step.finish", obj{"id": second["id"], "opinion": "liked"}, 200)
	fix("step.write", "pedir", "step.write", step("pedir", 2), 200)
	fix("burrow.pause", "ana", "burrow.pause", burrow, 200)
	fix("burrow.resume", "ana", "burrow.resume", burrow, 200)
	fix("door.choose", "ana", "door.choose", obj{"id": e.today("ana").Doors.Items[0].ID}, 200)
	fix("door.refresh", "ana", "door.refresh", obj{"day": "2026-11-09"}, 200)
	fix("door.refresh-ayer", "nada", "door.refresh", obj{"day": "2026-11-08"}, 409)
	fix("burrow.delete", "ana", "burrow.delete", burrow, 200)
	fix("settings.update", "ana", "settings.update", obj{"id": settingsID(e, "ana"), "monthly_cap_cents": 2500}, 200)
	fix("hilo.start", "nueva", "hilo.start", obj{"monthly_cap_cents": 4000}, 200)
}

func settingsID(e *testApp, user string) string {
	e.t.Helper()
	out, err := e.ops.settingsGet.Do(e.t.Context(), who(user), struct{}{})
	if err != nil {
		e.t.Fatal(err)
	}
	return out.Settings.ID
}
