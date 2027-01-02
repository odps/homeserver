package entreno

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/fmtes"
)

func TestPainZones(t *testing.T) {
	for _, z := range painZones {
		if got, ok := zoneOf(z.Label); !ok || got.Key != z.Key || fold(z.Key) != z.Key {
			t.Errorf("%s: %+v", z.Label, got)
		}
		for _, m := range z.Muscles {
			if _, ok := muscleLabels[m]; !ok {
				t.Errorf("%s: no hay músculo %q", z.Key, m)
			}
		}
		for _, k := range z.Keys {
			if _, ok := lookup(k); !ok {
				t.Errorf("%s: no hay ejercicio %q", z.Key, k)
			}
		}
		// Cada una la carga algo del catálogo, menos «otra».
		n := 0
		for _, e := range catalog {
			if z.loads(e.Key, e.Name) {
				n++
			}
		}
		if (n == 0) != (z.Key == "otra") || n > len(catalog)/2 {
			t.Errorf("%s: la cargan %d de %d", z.Key, n, len(catalog))
		}
	}
	for _, c := range []struct {
		zone, key, name string
		want            bool
	}{
		{"aductor", "back_squat", "", true}, {"aductor", "leg_extension", "", false}, {"rodilla", "nordic_curl", "", true},
		{"lumbar", "romanian_deadlift", "", true}, {"hombro", "turkish_get_up", "", true}, {"cuello", "u7", "Flexión de cuello", true},
		{"cuello", "u7", "Blorpo", false}, {"muneca", "u7", "Rotación de muñeca", true}, {"otra", "turkish_get_up", "otra", false},
	} {
		if z, _ := zoneOf(c.zone); z.loads(c.key, c.name) != c.want {
			t.Errorf("%s en %s %s: %v", c.zone, c.key, c.name, !c.want)
		}
	}
}

func TestHurting(t *testing.T) {
	now := time.Date(2027, 3, 30, 0, 30, 0, 0, madrid) // de madrugada, y la hora cambió el 28
	p := func(ago int, zone, side string, level int) pain {
		return pain{Day: fmtes.Day(now).AddDate(0, 0, -ago), Zone: zone, Side: side, Level: level}
	}
	for name, c := range map[string]struct {
		list []pain
		want string
	}{
		"justo":                 {[]pain{p(6, "aductor", "", 4)}, "Apuntaste molestia en el aductor: 4 de 10, el miércoles."},
		"poca":                  {[]pain{p(0, "aductor", "", 3)}, ""},
		"hace una semana":       {[]pain{p(7, "aductor", "", 9)}, ""},
		"mejoró":                {[]pain{p(0, "rodilla", "", 1), p(2, "rodilla", "izquierdo", 6)}, ""},
		"mejoró el otro lado":   {[]pain{p(0, "rodilla", "derecho", 1), p(1, "rodilla", "izquierdo", 6)}, "Apuntaste molestia en la rodilla izquierda: 6 de 10, ayer."},
		"no dos veces la misma": {[]pain{p(0, "codo", "", 5), p(1, "codo", "", 6)}, "Apuntaste molestia en el codo: 5 de 10, hoy."},
	} {
		var got []string
		for _, x := range hurting(c.list, now, painDays) {
			got = append(got, x.text(now))
		}
		if strings.Join(got, "|") != c.want {
			t.Errorf("%s: %q, y no %q", name, got, c.want)
		}
	}
}

func TestWebPains(t *testing.T) {
	e := newWebEnv(t)
	routinesFor(t, e.svc, "ana")
	form := func(kv ...string) url.Values {
		f := url.Values{"fecha": {"2026-11-02"}, "zona": {"hombro"}, "lado": {"izquierdo"}, "nivel": {"6"}, "nota": {"Canario <b>al girar</b>"}}
		for i := 0; i < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		return f
	}
	if _, body := e.get("/molestias", "ana"); !strings.Contains(body, "No has apuntado ninguna") {
		t.Error("vacía")
	}
	// Lo que no vale vuelve con el error en su campo y lo escrito.
	for field, bad := range map[string]string{"fecha": "2026-11-04", "zona": "", "lado": "arriba", "nivel": "11", "nota": strings.Repeat("a", 301)} {
		code, _, body := e.post("/molestias", "ana", form(field, bad))
		if code != 200 || !regexp.MustCompile(`name="`+field+`"[^>]*aria-invalid="true"`).MatchString(body) {
			t.Errorf("%s: %d", field, code)
		}
	}
	if list, err := e.svc.store.pains(t.Context(), "ana", time.Time{}, 0); err != nil || len(list) != 0 {
		t.Fatalf("se ha guardado algo: %v %v", list, err)
	}
	if code, to, _ := e.post("/molestias", "ana", form()); code != 303 || !strings.Contains(to, "ok=molestia") {
		t.Fatal(code, to)
	}
	_, body := e.get("/molestias", "ana")
	for _, want := range []string{"Hombro izquierdo", "6 de 10", "lun 2 nov", "Canario &lt;b&gt;al girar"} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	// En el gimnasio, solo en lo que carga esa zona; y en el inicio.
	const note = "Apuntaste molestia en el hombro izquierdo: 6 de 10, ayer."
	_, gym := e.get("/gimnasio", "ana")
	press, hollow, _ := strings.Cut(gym, `data-key="hollow_hold"`)
	if !strings.Contains(press, note) || strings.Contains(hollow, note) {
		t.Error("el gimnasio no la recuerda donde toca")
	}
	if _, home := e.get("/", "ana"); !strings.Contains(home, note+" Hoy lo carga Press de banca con barra.") {
		t.Error("el inicio no la recuerda")
	}
	// Nadie más la ve ni la borra.
	id := regexp.MustCompile(`\?borrar=([0-9a-f-]{36})`).FindStringSubmatch(body)[1]
	for _, path := range []string{"/molestias", "/gimnasio", "/"} {
		if _, body := e.get(path, "luis"); strings.Contains(body, note) || strings.Contains(body, "Canario") {
			t.Errorf("luis la ve en %s", path)
		}
	}
	if code, _ := e.get("/molestias?borrar="+id, "luis"); code != 404 {
		t.Error("luis ve la pregunta", code)
	}
	if code, _, _ := e.post("/molestias/"+id+"/borrar", "luis", nil); code != 404 {
		t.Error("luis la borra", code)
	}
	if code, _, _ := e.post("/molestias/no-es-un-id/borrar", "ana", nil); code != 404 {
		t.Error("un id cualquiera", code)
	}
	apptest.NoPlain(t, e.env.DB, "pains", "hombro", "izquierdo", "Canario", "nivel")
	if strings.Contains(e.logs.String(), "ombro") || strings.Contains(e.logs.String(), "Canario") {
		t.Error("el log cuenta la molestia")
	}
	if _, body := e.get("/molestias?borrar="+id, "ana"); !strings.Contains(body, "¿Borrar esta molestia?") || !strings.Contains(body, "/molestias/"+id+"/borrar") {
		t.Error("no pregunta antes")
	}
	if code, to, _ := e.post("/molestias/"+id+"/borrar", "ana", nil); code != 303 || !strings.Contains(to, "molestia-borrada") {
		t.Error(code, to)
	}
	if _, body := e.get("/", "ana"); strings.Contains(body, "hombro") {
		t.Error("borrada y aún la recuerda")
	}
}

func TestPainTool(t *testing.T) {
	e := newWebEnv(t)
	sess := apptest.Session(t, e.env.MCP, "ana")
	var out painOut
	if got := apptest.Call(t, sess, "entreno_molestia", obj{"zona": "Muñecas", "lado": "Izquierda", "nivel": 5, "nota": "al apoyar", "fecha": "2026-11-01"}, &out); got != "" || out != (painOut{"2026-11-01", "muñeca", "izquierdo", 5}) {
		t.Fatalf("%q %+v", got, out)
	}
	for name, c := range map[string]struct {
		args obj
		want string
	}{
		"zona":    {obj{"zona": "pestaña", "nivel": 5}, "espalda alta"},
		"nivel":   {obj{"zona": "codo", "nivel": 11}, "de 0 a 10"},
		"falta":   {obj{"zona": "codo"}, "nivel"},
		"futura":  {obj{"zona": "codo", "nivel": 5, "fecha": "2026-11-04"}, "futura"},
		"la nota": {obj{"zona": "codo", "nivel": 5, "nota": strings.Repeat("a", 301)}, "300 caracteres"},
	} {
		if got := apptest.Call(t, sess, "entreno_molestia", c.args, nil); !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
	list, err := e.svc.store.pains(t.Context(), "ana", time.Time{}, 0)
	if err != nil || len(list) != 1 || list[0].Zone != "muneca" || list[0].Note != "al apoyar" || fmtes.ISODay(list[0].Day) != "2026-11-01" {
		t.Fatalf("%+v %v", list, err)
	}
}

// Por muchas que haya, todas se pueden ver y borrar.
func TestPainsAll(t *testing.T) {
	e := newWebEnv(t)
	s, ctx := e.svc.store, t.Context()
	for i := range painsShown + 1 {
		if err := s.addPain(ctx, "ana", pain{Day: dayOf(e.svc.now()).AddDate(0, 0, -i), Zone: "codo", Level: 1}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.pains(ctx, "ana", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	old := list[painsShown].UID
	_, body := e.get("/molestias", "ana")
	if strings.Contains(body, old) || !strings.Contains(body, `/molestias?todas=1"`) {
		t.Error("no lleva a todas")
	}
	_, body = e.get("/molestias?todas=1", "ana")
	if !strings.Contains(body, "?todas=1&amp;borrar="+old+"#borrar") || strings.Contains(body, "Ver todas") {
		t.Error("no están todas")
	}
	if code, body := e.get("/molestias?todas=1&borrar="+old, "ana"); code != 200 || !strings.Contains(body, "/molestias/"+old+"/borrar") || !strings.Contains(body, `href="/molestias?todas=1">No<`) {
		t.Error("no pregunta", code)
	}
	if code, _ := e.get("/molestias?borrar="+old, "ana"); code != 200 {
		t.Error("solo busca entre las que enseña", code)
	}
	if code, _ := e.get("/molestias?todas=1&borrar="+old, "luis"); code != 404 {
		t.Error("luis la ve", code)
	}
	if code, _, _ := e.post("/molestias/"+old+"/borrar", "ana", nil); code != 303 {
		t.Error(code)
	}
	if code, _ := e.get("/molestias?borrar="+old, "ana"); code != 404 {
		t.Error("sigue ahí", code)
	}
}
