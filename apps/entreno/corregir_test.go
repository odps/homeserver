package entreno

import (
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Corregir y quitar una serie desde la web, sin perder el sitio, y que se vea en today.get.
func TestWebSetEdit(t *testing.T) {
	e := newWebEnv(t)
	ctx, now := t.Context(), e.svc.clock()
	id, err := e.svc.store.saveRoutine(ctx, "ana", routine{Name: "Empuje", Items: []routineItem{{Key: "bench_press", Sets: 3, Min: 6, Max: 8, RIR: 2, RestSec: 90}}})
	if err != nil {
		t.Fatal(err)
	}
	const a, b = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	var sid int64
	for _, x := range []string{a, b} {
		if sid, err = e.svc.logSet(ctx, "ana", "bench_press", setLog{ID: x, Reps: 8, Kg: 60, RIR: rirP(2)}, now); err != nil {
			t.Fatal(err)
		}
	}
	rid, gym := strconv.FormatInt(id, 10), "/gimnasio?rutina="+strconv.FormatInt(id, 10)+"&ver=bench_press"
	seen := setLog{Reps: 8, Kg: 60, RIR: rirP(2)}.seen()
	form := func(reps, kg, was string, more ...string) url.Values {
		f := url.Values{"key": {"bench_press"}, "rutina": {rid}, "reps": {reps}, "kg": {kg}, "rir": {"1"}, "antes": {was}, "accion": {"guardar"}}
		for i := 0; i < len(more); i += 2 {
			f.Set(more[i], more[i+1])
		}
		return f
	}

	// Corregir: vuelve al mismo ejercicio, abierto.
	code, loc, _ := e.post("/serie/"+a, "ana", form("6", "62,5", seen))
	if code != http.StatusSeeOther || loc != gym+"&ok=serie-corregida#ex-bench_press" {
		t.Fatalf("corregir: %d %q", code, loc)
	}
	e.wantDone("ana", "bench_press: 6×62,5 8×60")
	if _, body := e.get(gym, "ana"); !strings.Contains(body, "6 × 62,5 kg · RIR 1") || !strings.Contains(body, `<details id="s-`+a+`"`) {
		t.Fatalf("gimnasio:\n%s", body)
	}

	// Lo que se veía ya no es lo que hay (la cambió el móvil): no se pisa.
	for _, f := range []url.Values{form("5", "50", seen), form("5", "50", seen, "accion", "quitar")} {
		if code, loc, _ = e.post("/serie/"+a, "ana", f); code != http.StatusSeeOther || loc != gym+"&ok=serie-cambiada" {
			t.Fatalf("cambiada antes: %d %q", code, loc)
		}
	}

	// Un número que no vale: la página otra vez, con lo escrito y el error en su campo.
	for field, f := range map[string]url.Values{"reps": form("ocho", "60", ""), "kg": form("8", "5000", ""), "rir": form("8", "60", "", "rir", "12")} {
		code, _, body := e.post("/serie/"+a, "ana", f)
		if code != 200 || strings.Count(body, `aria-describedby="mal-`+field+`"`) != 1 || strings.Count(body, `id="mal-`+field+`"`) != 1 ||
			!strings.Contains(body, `value="`+f.Get(field)+`"`) || !strings.Contains(body, `<details id="s-`+a+`" open>`) {
			t.Errorf("%s: %d\n%s", field, code, body)
		}
	}
	// Y al redibujarla sigue diciendo lo que se veía, no lo que hay: si no, el siguiente Guardar pisaría el cambio.
	if _, _, body := e.post("/serie/"+a, "ana", form("ocho", "60", seen)); !strings.Contains(body, `name="antes" value="`+template.HTMLEscapeString(seen)+`"`) {
		t.Errorf("la corrección que no vale olvida lo que se veía (%q)", seen)
	}
	// Otra persona no toca nada, ni sabe que existe.
	if code, loc, _ = e.post("/serie/"+a, "bob", form("1", "1", "")); code != http.StatusSeeOther || !strings.Contains(loc, "ok=serie-no") {
		t.Errorf("otra persona: %d %q", code, loc)
	}
	if code, _, _ = e.post("/serie/x", "ana", form("1", "1", "")); code != 404 {
		t.Errorf("id que no es: %d", code)
	}
	e.wantDone("ana", "bench_press: 6×62,5 8×60")

	// Desde la sesión: el error y la vuelta son en ella; quitar no pide que valgan los números.
	in := "/sesion/" + strconv.FormatInt(sid, 10)
	if code, _, body := e.post("/serie/"+b, "ana", form("", "60", seen, "sesion", strconv.FormatInt(sid, 10))); code != 200 || !strings.Contains(body, "Borrar la sesión") && !strings.Contains(body, "Bórrala") || !strings.Contains(body, `id="mal-reps"`) {
		t.Fatalf("error en la sesión: %d\n%s", code, body)
	}
	if code, loc, _ = e.post("/serie/"+a, "ana", form("", "", "", "sesion", strconv.FormatInt(sid, 10), "accion", "quitar")); code != http.StatusSeeOther || loc != in+"?ok=serie-quitada#ex-bench_press" {
		t.Fatalf("quitar: %d %q", code, loc)
	}
	e.wantDone("ana", "bench_press: 8×60")
	// Al quitar la última, la sesión se va con ella.
	if code, loc, _ = e.post("/serie/"+b, "ana", form("8", "60", seen, "sesion", strconv.FormatInt(sid, 10), "accion", "quitar")); code != http.StatusSeeOther || loc != "/?ok=serie-quitada" {
		t.Fatalf("quitar la última: %d %q", code, loc)
	}
	e.wantDone("ana", "nada")
}

// «Hoy toca» es la rutina con la que se empezó, aunque la rotación o el día digan otra.
func TestTodayStaysPut(t *testing.T) {
	e := newWebEnv(t)
	ctx, now := t.Context(), e.svc.clock() // martes
	add := func(name string, days []int, keys ...string) {
		t.Helper()
		r := routine{Name: name, Days: days}
		for _, k := range keys {
			r.Items = append(r.Items, routineItem{Key: k, Sets: 3, Min: 6, Max: 8, RIR: 2, RestSec: 90})
		}
		if _, err := e.svc.store.saveRoutine(ctx, "ana", r); err != nil {
			t.Fatal(err)
		}
	}
	add("A", nil, "bench_press", "overhead_press")
	add("B", nil, "back_squat", "leg_press")
	want := func(when, name string) {
		t.Helper()
		if r, _, err := e.svc.todayRoutine(ctx, "ana", now); err != nil || r.Name != name {
			t.Errorf("%s: toca %q, y no %q (%v)", when, r.Name, name, err)
		}
	}
	do := func(key string, at time.Time) {
		t.Helper()
		if _, err := e.svc.logSet(ctx, "ana", key, setLog{Reps: 8, Kg: 40}, at); err != nil {
			t.Fatal(err)
		}
	}
	do("back_squat", now.AddDate(0, 0, -2))
	do("leg_press", now.AddDate(0, 0, -2))
	want("tras hacer B", "A")
	do("bench_press", now)
	want("a media A", "A")
	do("overhead_press", now)
	want("acabada A", "A")
	add("C", []int{2}, "deadlift", "lat_pulldown")
	want("el martes toca C, pero se ha hecho A", "A")
}
