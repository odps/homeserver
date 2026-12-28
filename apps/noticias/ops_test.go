package noticias

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/hora"
)

// call llama a una operación y exige ese estado.
func (h *harness) call(t *testing.T, user, op string, in any, want int, header ...string) (string, http.Header) {
	t.Helper()
	code, head, body := apptest.API(t, h.url, user, op, in, header...)
	if code != want {
		t.Fatalf("%s: %d, y no %d: %s", op, code, want, body)
	}
	return body, head
}

type obj = map[string]any

// Los ejemplos que leen también los tests de la app de Android.
func TestFixtures(t *testing.T) {
	h := newHarness(t)
	now := time.Date(2026, 11, 9, 6, 2, 0, 0, time.UTC)
	c := apptest.NewClock(now)
	h.svc.fetch.clock = c.Now
	at := func(ago time.Duration) time.Time { return now.Add(-ago) }
	save := func(d digest) {
		t.Helper()
		if err := h.svc.store.saveDigest(t.Context(), "ana", d); err != nil {
			t.Fatal(err)
		}
	}
	save(digest{Day: "2026-11-08", Created: at(24 * time.Hour), Summary: "Un resumen de los de antes.",
		Sections: []digestSection{{"Lo más importante", "espana", []digestItem{{Title: "Vuelve el tren nocturno", Link: "https://medio-a.example/tren", Source: "Medio A", Time: at(26 * time.Hour)}}}}})
	save(digest{Day: "2026-11-09", Created: now,
		Blocks: []summaryBlock{{"España", []string{"El Congreso vota el plan de vivienda.", "Lluvias fuertes en el este."}}, {"En el mundo", []string{"Acuerdo sobre el clima."}}},
		groups: map[string][]string{"https://medio-a.example/vivienda": {"https://medio-a.example/vivienda", "https://medio-b.example/vivienda", "https://medio-c.example/vivienda"}},
		Sections: []digestSection{
			{"Lo más importante", "espana", []digestItem{
				{"El Congreso vota hoy el plan de vivienda", "https://medio-a.example/vivienda", "Medio A", "El plan incluye ayudas para jóvenes.", at(time.Hour), []string{"Medio B", "Medio C"}},
				{"Lluvias fuertes en el este", "https://medio-b.example/lluvias", "Medio B", "", at(3 * time.Hour), nil}}},
			{"En el mundo", "mundo", []digestItem{{"Acuerdo sobre el clima «histórico»", "https://world.example/clima?a=1&b=2", "World", "", at(5 * time.Hour), nil}}},
			{"Tecnología", "tema", []digestItem{{"Nuevo récord de un chip", "https://tec.example/chip", "Tec", "", at(9 * time.Hour), nil}}},
			{"Programación", "interes", []digestItem{{"Sale Go 1.27", "https://news.google.com/rss/articles/ejemplo", "Blog Go", "", at(10 * time.Hour), nil}}},
			{"Hacker News", "red", []digestItem{{"Show HN: un reloj de sol", "https://hn.example/1", "Hacker News", "", now, nil}}},
		}})
	body, _ := h.call(t, "ana", "item.mark", obj{"day": "2026-11-09", "link": "https://medio-b.example/vivienda", "read": true}, 200)
	apptest.Fixture(t, "noticias", "item.mark", []byte(body))
	h.call(t, "ana", "item.mark", obj{"day": "2026-11-08", "link": "https://medio-a.example/tren", "read": true}, 200)
	body, _ = h.call(t, "ana", "digest.get", obj{}, 200)
	apptest.Fixture(t, "noticias", "digest.get", []byte(body))
	body, _ = h.call(t, "ana", "digest.list", obj{}, 200)
	apptest.Fixture(t, "noticias", "digest.list", []byte(body))

	if body, _ := h.call(t, "ana", "digest.get", obj{"day": "2026-11-08"}, 200); !strings.Contains(body, `"summary":[{"lines":["Un resumen de los de antes."],"title":""}]`) &&
		!strings.Contains(body, `"summary":[{"title":"","lines":["Un resumen de los de antes."]}]`) {
		t.Errorf("el resumen de antes de los bloques: %s", body)
	}
}

func TestDigestOps(t *testing.T) {
	h := newHarness(t)
	h.svc.collect(t.Context(), readAll)
	count := func(sql string) (n int) {
		t.Helper()
		if err := h.env.DB.QueryRow(t.Context(), sql).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	h.call(t, "", "digest.get", obj{}, 401)

	// El de hoy, sin estar guardado: compuesto en el momento, sin IA y sin guardarlo. Quien
	// entra por primera vez queda dado de alta.
	body, head := h.call(t, "luis", "digest.get", obj{}, 200)
	if !strings.Contains(body, `"day":"`+today()+`"`) || !strings.Contains(body, house) || !strings.Contains(body, `"summary":[]`) || !strings.Contains(body, `"kind":"spain"`) {
		t.Fatalf("el de hoy: %s", body)
	}
	if count(`SELECT count(*) FROM digests`) != 0 || count(`SELECT count(*) FROM prefs WHERE username = 'luis' AND NOT ai_summary`) != 1 {
		t.Fatal("se guarda, o no se da de alta")
	}

	// Lo que enseña digest.get se puede marcar aunque no esté guardado, por cualquiera de los
	// medios; repetirlo no cambia nada, y desmarcar quita el grupo entero.
	mark := func(link string, read bool) {
		h.call(t, "luis", "item.mark", obj{"day": today(), "link": link, "read": read}, 200)
	}
	mark(houseB, true)
	mark(houseB, true)
	if n := count(`SELECT count(*) FROM reads WHERE username = 'luis'`); n != 3 {
		t.Fatalf("leídos: %d, y son tres medios", n)
	}
	if body, _ := h.call(t, "luis", "digest.get", obj{"day": today()}, 200); strings.Count(body, `"read":true`) != 1 {
		t.Fatalf("no sale como leída: %s", body)
	}
	mark(house, false)
	if n := count(`SELECT count(*) FROM reads`); n != 0 {
		t.Fatalf("al desmarcar quedan %d", n)
	}

	// Lo de otra persona, ni se ve ni se marca.
	if _, err := h.svc.prepare(t.Context(), "ana", time.Now()); err != nil {
		t.Fatal(err)
	}
	h.call(t, "ana", "item.mark", obj{"day": today(), "link": rain, "read": true}, 200)
	if body, _ := h.call(t, "luis", "digest.get", obj{}, 200); strings.Contains(body, `"read":true`) {
		t.Error("luis ve lo leído por ana")
	}
	if body, _ := h.call(t, "luis", "digest.list", obj{}, 200); body != `{"days":[]}` {
		t.Errorf("luis ve los días de ana: %s", body)
	}
	if body, _ := h.call(t, "ana", "digest.list", obj{}, 200); !strings.Contains(body, `"read":1`) {
		t.Errorf("el archivo de ana: %s", body)
	}

	// El ETag sigue a la respuesta: vale mientras sea la misma, y no la de otra.
	_, head = h.call(t, "ana", "digest.get", obj{}, 200)
	tag := head.Get("ETag")
	if body, _ := h.call(t, "ana", "digest.get", obj{}, 304, "If-None-Match", tag); tag == "" || body != "" {
		t.Errorf("sin cambios: %q %q", tag, body)
	}
	h.call(t, "luis", "digest.get", obj{}, 200, "If-None-Match", tag)
	h.call(t, "ana", "item.mark", obj{"day": today(), "link": house, "read": true}, 200)
	h.call(t, "ana", "digest.get", obj{}, 200, "If-None-Match", tag)

	yesterday := time.Now().In(hora.Madrid).AddDate(0, 0, -1).Format(time.DateOnly)
	for _, x := range []struct {
		op   string
		in   obj
		want int
	}{
		{"digest.get", obj{"day": yesterday}, 404},
		{"digest.get", obj{"day": "9/11/2026"}, 400},
		{"digest.get", obj{"dia": yesterday}, 400},
		{"item.mark", obj{"day": today(), "link": "https://otro.example/", "read": true}, 404},
		{"item.mark", obj{"day": yesterday, "link": house, "read": true}, 404},
		{"item.mark", obj{"day": "", "link": house, "read": true}, 400},
	} {
		h.call(t, "ana", x.op, x.in, x.want)
	}
	h.call(t, "ana", "item.mark", obj{"day": today(), "link": house, "read": true}, 400, "Idempotency-Key", "corta")
	apptest.NoPlain(t, h.env.DB, "idempotency", "a.es", "vivienda", "lluvias")
}
