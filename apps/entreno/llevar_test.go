package entreno

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// outPlanFor es un plan con cada cosa que puede llevar.
func outPlanFor(own string) (plan, []routine) {
	kg, none := 22.5, 0.0
	p := plan{UID: "interno", ID: "ciclo-de-prueba", Name: "Ciclo «de prueba» <1>", From: "2026-11-02", Weeks: 6, Order: orderDays,
		Phases: []planPhase{{"Base", [2]int{1, 4}}, {"Descarga", [2]int{5, 6}}}}
	return p, []routine{
		{ID: 31, UID: "interno", Plan: "interno", Slot: "a", Name: "Torso", Days: []int{1, 4}, Hour: "18:30", Minutes: 60, NoAgenda: true,
			Warmup: &[]warmLine{{"Comba", "3 min"}, {"Círculos de brazo", "2×10–12 por lado"}, {"Y, T y W", "5 de cada una"}, {Name: "Colgarse"}},
			Items: []routineItem{
				{Key: "dumbbell_bench_press", Sets: 3, Min: 8, Max: 10, RestSec: 150, Note: "sin prisa", Group: "1", Goals: []goal{
					{Weeks: [2]int{1, 4}, Sets: 3, Min: 6, Max: 10, Kg: &kg, RIR: rirP(0)}, {Weeks: [2]int{5, 6}, Sets: 2, Min: 6, Max: 10, LoadPct: 80}}},
				{Key: own, Sets: 2, Min: 30, Max: 45, NoRIR: true, EachSide: true, RestSec: 60, Group: "1"},
				{Key: own, Sets: 2, Min: 30, Max: 45, RestSec: 60, Goals: []goal{{Weeks: [2]int{2, 3}, Sets: 1, Min: 20, Max: 30, Kg: &none}}},
				{Key: "push_up", Sets: 2, Min: 10, Max: 15, RIR: 2, RestSec: 60},
			},
			Mobility: []warmLine{{"Cadera 90/90", "30 s por lado"}}},
		{Slot: "b", Name: "Pierna", Optional: true, Items: []routineItem{{Key: "back_squat", Sets: 3, Min: 5, Max: 8, RIR: 2, RestSec: 180}}},
	}
}

func TestExportPlan(t *testing.T) {
	p, list := outPlanFor("u7")
	out, err := exportPlan(p, list, map[string]customData{"u7": {"Plancha rara", "time"}})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"formato":"entreno","version":1,"tipo":"plan","id":"ciclo-de-prueba","nombre":"Ciclo «de prueba» <1>","desde":"2026-11-02","semanas":6,"orden":"dias","fases":[{"nombre":"Base","semanas":[1,4]},{"nombre":"Descarga","semanas":[5,6]}],"sesiones":[
{"id":"a","nombre":"Torso","dias":[1,4],"ejercicios":[
{"clave":null,"nombre":"Comba","tipo":"calentamiento","medida":"tiempo","objetivos":[{"semanas":[1,6],"series":1,"min":180,"max":180}]},
{"clave":null,"nombre":"Círculos de brazo","tipo":"calentamiento","medida":"repeticiones","cantidad_por_lado":true,"objetivos":[{"semanas":[1,6],"series":2,"min":10,"max":12}]},
{"clave":null,"nombre":"Y, T y W","tipo":"calentamiento","nota":"5 de cada una"},
{"clave":null,"nombre":"Colgarse","tipo":"calentamiento"},
{"clave":"dumbbell_bench_press","nombre":"Press de banca con mancuernas","tipo":"trabajo","medida":"repeticiones","carga":"por_mano","grupo":"1","descanso_s":150,"nota":"sin prisa","objetivos":[{"semanas":[1,4],"series":3,"min":6,"max":10,"kg":22.5,"rir":0},{"semanas":[5,6],"series":2,"min":6,"max":10,"carga_pct":80}]},
{"clave":null,"nombre":"Plancha rara","tipo":"trabajo","medida":"tiempo","cantidad_por_lado":true,"grupo":"1","descanso_s":60,"objetivos":[{"semanas":[1,6],"series":2,"min":30,"max":45}]},
{"clave":null,"nombre":"Plancha rara","tipo":"trabajo","medida":"tiempo","carga":"sin_carga","descanso_s":60,"objetivos":[{"semanas":[2,3],"series":1,"min":20,"max":30,"kg":0}]},
{"clave":"push_up","nombre":"Flexiones","tipo":"trabajo","medida":"repeticiones","carga":"sin_carga","descanso_s":60,"objetivos":[{"semanas":[1,6],"series":2,"min":10,"max":15,"rir":2}]},
{"clave":null,"nombre":"Cadera 90/90","tipo":"movilidad","medida":"tiempo","cantidad_por_lado":true,"objetivos":[{"semanas":[1,6],"series":1,"min":30,"max":30}]}]},
{"id":"b","nombre":"Pierna","opcional":true,"ejercicios":[
{"clave":"back_squat","nombre":"Sentadilla trasera con barra","tipo":"trabajo","medida":"repeticiones","carga":"total_con_barra","descanso_s":180,"objetivos":[{"semanas":[1,6],"series":3,"min":5,"max":8,"rir":2}]}]}]}
`
	if string(out) != want {
		t.Errorf("sale\n%s", out)
	}
	if _, err := exportPlan(p, list, nil); err == nil {
		t.Error("un ejercicio que no existe no se puede llevar")
	}
}

// El ejemplo que se enseña a la IA tiene que ser un plan que la app acepte.
func TestAIExample(t *testing.T) {
	out, err := aiExample(time.Date(2026, 11, 3, 0, 0, 0, 0, madrid))
	if err != nil {
		t.Fatal(err)
	}
	var p outPlan
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatal(err)
	}
	if err := p.plan.check(); err != nil || p.From != "2026-11-09" {
		t.Error(err, p.From)
	}
	for _, s := range p.Sessions {
		for _, it := range s.Items {
			e, known := exercise{}, false
			if it.Key != nil {
				e, known = lookup(*it.Key)
			}
			if known != (it.Key != nil) || known && e.Name != it.Name || (&routineItem{Goals: it.Goals}).checkGoals() != nil {
				t.Errorf("%+v", it)
			}
		}
	}
}

// takeEnv es la app con cosas de ana y de luis.
func takeEnv(t *testing.T) (*webEnv, string) {
	e := newWebEnv(t)
	s, ctx := e.svc.store, t.Context()
	at := func(d, h int) time.Time { return time.Date(2026, 11, d, h, 0, 0, 0, madrid) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	own, err := s.addCustom(ctx, "ana", "=Plancha rara", "time")
	must(err)
	save := func(owner string, start time.Time, notes []string, exs ...exerciseLog) {
		_, err := s.saveSession(ctx, owner, start, "web", notes, exs)
		must(err)
	}
	save("ana", at(2, 10), []string{"@dormida"}, exerciseLog{Key: "back_squat", Name: "squat", Note: "-dolor, leve", Sets: []setLog{
		{ID: "aaaaaaaaaaaaaaaa", Reps: 8, Kg: 40, Type: setRamp}, {Reps: 5, Kg: 61.25, RIR: rirP(0)}}},
		exerciseLog{Key: own, Name: "Plancha", Sets: []setLog{{Seconds: 40}}}, exerciseLog{Key: "push_up", Note: "ni una"})
	save("ana", at(3, 0), nil, exerciseLog{Key: "farmer_carry", Sets: []setLog{{Meters: 20, Kg: 22}}}, exerciseLog{Key: "w0", Name: "Uno retirado", Sets: []setLog{{Reps: 3}}})
	save("ana", at(1, 9), []string{"solo una nota"})
	save("ana", at(1, 9).AddDate(-1, 0, 0), nil, exerciseLog{Key: "deadlift", Sets: []setLog{{Reps: 1, Kg: 100}}})
	save("luis", at(2, 11), []string{"secreto de luis"}, exerciseLog{Key: "bench_press", Sets: []setLog{{Reps: 5, Kg: 99}}})
	for _, c := range []cardioLog{{Type: "correr", Seconds: 1800, Meters: 5000, RPE: 6, Note: "viento", Start: at(2, 8)}, {Type: "bici", Seconds: 3600, Start: at(3, 8)}} {
		c.Day, c.Source = dayOf(c.Start), "web"
		_, err := s.addCardio(ctx, "ana", c)
		must(err)
	}
	kg, fat := 70.5, 20.0
	_, err = s.saveBody(ctx, "ana", at(2, 8), bodyLog{Kg: &kg, Fat: &fat, Measures: map[string]float64{"cintura": 80}, Note: "en ayunas"}, false)
	must(err)
	_, err = s.saveBody(ctx, "ana", at(3, 8), bodyLog{Measures: map[string]float64{"cintura": 79}}, false)
	must(err)
	_, err = s.addMeals(ctx, "ana", at(2, 14), "web", []mealEntry{{Meal: "comida", Name: "Lentejas", Amount: 300, Unit: "g", Note: "de mamá", macros: macros{Kcal: 350, Prot: 20}}})
	must(err)
	return e, own
}

func TestTakeHistory(t *testing.T) {
	e, _ := takeEnv(t)
	get := func(user, query string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", e.url+"/llevar/fichero?"+query, nil)
		req.Header.Set("X-Auth-User", user)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res, string(b)
	}
	const days = "desde=2026-10-07&hasta=2026-11-03"
	res, body := get("ana", days+"&con=sesiones&con=cardio&formato=json")
	if h := res.Header; h.Get("Cache-Control") != "no-store" || h.Get("Content-Disposition") != `attachment; filename="entreno-historial-2026-10-07_2026-11-03.json"` || h.Get("Content-Type") != "application/json; charset=utf-8" {
		t.Error(h)
	}
	// Ni notas, ni lo que solo tiene notas, ni quién es, ni ids de la app.
	const want = `{"formato":"entreno","version":1,"tipo":"historial","desde":"2026-10-07","hasta":"2026-11-03","sesiones":[
{"id":"s1","dia":"2026-11-02","plan":null,"ejercicios":[
{"clave":"back_squat","nombre":"Sentadilla trasera con barra","tipo":"trabajo","medida":"repeticiones","carga":"total_con_barra","series":[{"reps":8,"kg":40,"tipo":"aproximacion"},{"reps":5,"kg":61.25,"rir":0}]},
{"clave":null,"nombre":"=Plancha rara","tipo":"trabajo","medida":"tiempo","series":[{"segundos":40}]}]},
{"id":"s2","dia":"2026-11-03","plan":null,"ejercicios":[
{"clave":"farmer_carry","nombre":"Paseo del granjero","tipo":"trabajo","medida":"distancia","carga":"por_mano","series":[{"metros":20,"kg":22}]},
{"clave":null,"nombre":"Uno retirado","tipo":"trabajo","series":[{"reps":3}]}]}],"cardio":[
{"dia":"2026-11-02","tipo":"correr","segundos":1800,"metros":5000,"esfuerzo":6},
{"dia":"2026-11-03","tipo":"bici","segundos":3600}]}
`
	if body != want {
		t.Errorf("sale\n%s", body)
	}

	// Cada parte, por separado, y las notas solo si se piden.
	part := func(body string) (keys []string) {
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			t.Fatal(err, body)
		}
		for k := range m {
			if !slices.Contains([]string{"formato", "version", "tipo", "desde", "hasta"}, k) {
				keys = append(keys, k)
			}
		}
		return keys
	}
	for with, want := range map[string]struct {
		keys string
		has  []string
		not  []string
	}{
		"con=peso":                          {"cuerpo", []string{`{"dia":"2026-11-02","kg":70.5,"grasa_pct":20}]`}, []string{"cintura", "ayunas", `"dia":"2026-11-03"`}},
		"con=medidas":                       {"cuerpo", []string{`"medidas_cm":{"cintura":80}`, `"cintura":79`}, []string{"70.5", "grasa", "ayunas"}},
		"con=nutricion":                     {"nutricion", []string{`{"dia":"2026-11-02","comida":"comida","nombre":"Lentejas","cantidad":300,"unidad":"g","kcal":350,"proteina":20}`}, []string{"mamá"}},
		"con=nutricion&con=notas":           {"nutricion", []string{"de mamá"}, nil},
		"con=peso&con=medidas&con=notas":    {"cuerpo", []string{"en ayunas", "70.5", "79"}, nil},
		"con=cardio&con=notas":              {"cardio", []string{"viento"}, nil},
		"con=sesiones&con=notas":            {"sesiones", []string{`{"id":"s1","dia":"2026-11-01","plan":null,"notas":["solo una nota"],"ejercicios":[]}`, "@dormida", `"nota":"ni una","series":[]`, `"id":"s3"`}, []string{"luis", "squat\",\"nombre\":\"squat", "aaaaaaaa"}},
		"con=sesiones&con=cualquiera&con=x": {"sesiones", nil, nil},
	} {
		_, body := get("ana", days+"&formato=json&"+with)
		if got := strings.Join(part(body), ","); got != want.keys {
			t.Errorf("%s: %s", with, got)
		}
		for _, s := range want.has {
			if !strings.Contains(body, s) {
				t.Errorf("%s: falta %s en\n%s", with, s, body)
			}
		}
		for _, s := range want.not {
			if strings.Contains(body, s) {
				t.Errorf("%s: sobra %s en\n%s", with, s, body)
			}
		}
	}
	if _, body := get("luis", days+"&con=sesiones&con=cardio&formato=json"); strings.Count(body, `"dia"`) != 1 || !strings.Contains(body, `"kg":99`) {
		t.Errorf("luis:\n%s", body)
	}

	// CSV: una fila por serie, y nada que la hoja tome por una fórmula.
	res, body = get("ana", days+"&con=sesiones&con=cardio&con=notas&formato=csv")
	if h := res.Header; h.Get("Cache-Control") != "no-store" || h.Get("Content-Type") != "text/csv; charset=utf-8" || !strings.HasSuffix(h.Get("Content-Disposition"), `.csv"`) {
		t.Error(h)
	}
	if !strings.HasPrefix(body, "\ufeffsesion;dia;") {
		t.Errorf("%q", body[:20])
	}
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\ufeff")))
	r.Comma = ';'
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]string{
		{"s1", "2026-11-01", "", "", "", "", "", "", "", "", "", "", "", "solo una nota"},
		{"s2", "2026-11-02", "Sentadilla trasera con barra", "back_squat", "total_con_barra", "1", "aproximacion", "8", "", "", "40", "", "'-dolor, leve", "'@dormida"},
		{"s2", "2026-11-02", "Sentadilla trasera con barra", "back_squat", "total_con_barra", "2", "", "5", "", "", "61,25", "0", "'-dolor, leve", "'@dormida"},
		{"s2", "2026-11-02", "'=Plancha rara", "", "", "1", "", "", "40", "", "", "", "", "'@dormida"},
		{"s2", "2026-11-02", "Flexiones", "push_up", "sin_carga", "", "", "", "", "", "", "", "ni una", "'@dormida"},
		{"s3", "2026-11-03", "Paseo del granjero", "farmer_carry", "por_mano", "1", "", "", "", "20", "22", "", "", ""},
		{"s3", "2026-11-03", "Uno retirado", "", "", "1", "", "3", "", "", "", "", "", ""},
	}; !reflect.DeepEqual(rows[1:], want) {
		t.Errorf("csv:\n%s", body)
	}

	// Lo que no vale vuelve al formulario, con lo que se había elegido.
	for query, want := range map[string]string{
		"desde=ayer&hasta=2026-11-03&con=sesiones&formato=json":       "«Desde» no es una fecha.",
		"desde=2026-11-03&hasta=&con=sesiones&formato=json":           "«Hasta» no es una fecha.",
		"desde=2026-11-03&hasta=2026-11-02&con=sesiones&formato=json": "«Hasta» va antes que «Desde».",
		days + "&formato=json":                                    "Marca qué quieres llevarte.",
		days + "&con=notas&formato=json":                          "Las notas van con lo demás",
		days + "&con=cardio&formato=csv":                          "El CSV solo lleva las sesiones",
		"desde=2026-10-07&hasta=2026-10-08&con=peso&formato=json": "No hay nada de lo marcado",
	} {
		res, body := get("ana", query)
		if res.Header.Get("Content-Disposition") != "" || !strings.Contains(body, want) || strings.Contains(query, "con=") == !strings.Contains(body, `value="`+url.QueryEscape(firstPick(query))+`" checked`) {
			t.Errorf("%s: %v\n%s", query, res.Header, body)
		}
	}
	if res, _ := get("", days+"&con=sesiones&formato=json"); res.StatusCode == 200 {
		t.Error("sin cuenta se descarga")
	}
}

func firstPick(query string) string {
	q, _ := url.ParseQuery(query)
	return q.Get("con")
}

func TestTakePage(t *testing.T) {
	e, _ := takeEnv(t)
	_, body := e.get("/llevar", "ana")
	noScript(t, "/llevar", body)
	for _, want := range []string{`name="desde" value="2026-10-07"`, `name="hasta" value="2026-11-03"`, `value="sesiones" checked`, `value="cardio" checked`,
		`value="peso">`, `value="medidas">`, `value="nutricion">`, `value="notas">`, `value="json" checked`, "desde=2025-11-01&amp;hasta=2026-11-03", `href="/ia"`} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %s", want)
		}
	}
	// Un atajo no pierde lo marcado.
	if _, body = e.get("/llevar?desde=2026-08-12&hasta=2026-11-03&con=peso&formato=csv", "ana"); !strings.Contains(body, "con=peso&amp;desde=2026-10-07&amp;formato=csv") ||
		!strings.Contains(body, `value="peso" checked`) || strings.Contains(body, `value="sesiones" checked`) || !strings.Contains(body, `aria-current="true">12 semanas`) {
		t.Errorf("atajos:\n%s", body)
	}
	if _, body = e.get("/llevar", "nadie"); strings.Contains(body, ">Todo<") {
		t.Error("sin nada apuntado no hay «Todo»")
	}
}

func TestAIPage(t *testing.T) {
	e, own := takeEnv(t)
	s, ctx := e.svc.store, t.Context()
	_, body := e.get("/ia", "ana")
	text := func(body string) string {
		_, in, _ := strings.Cut(body, `id="texto-ia"`)
		_, in, _ = strings.Cut(in, ">")
		in, _, _ = strings.Cut(in, "</textarea>")
		return in
	}
	in := text(body)
	for _, want := range []string{"bench_press: Press de banca con barra\n", "farmer_carry: Paseo del granjero (distancia) (kg por mano)\n", "- =Plancha rara (tiempo)\n", "ejemplo-1"} {
		if !strings.Contains(in, want) {
			t.Errorf("falta %q", want)
		}
	}
	for _, bad := range []string{"2026-11-02", "61.25", "%!", "El plan que sigo", "w142: "} {
		if strings.Contains(in, bad) {
			t.Errorf("sin pedirlo lleva %q", bad)
		}
	}
	if !strings.Contains(body, "/ia.js") || !strings.Contains(body, `id="copiar" hidden`) || !strings.Contains(body, "no sigues ningún plan") || !strings.HasSuffix(in, "## Lo que quiero\n") {
		t.Error("página")
	}

	p, list := outPlanFor(own)
	p.UID = ""
	list[1].Items = append(list[1].Items, routineItem{Key: "w142", Sets: 2, Min: 10, Max: 12, RIR: 2})
	if _, err := s.savePlan(ctx, "ana", p, list); err != nil {
		t.Fatal(err)
	}
	if _, err := s.saveRoutine(ctx, "ana", routine{Name: "Otra de las mías", Items: []routineItem{{Key: "crunch", Sets: 3, Min: 10, Max: 15}}}); err != nil {
		t.Fatal(err)
	}
	_, body = e.get("/ia?plan=1&historial=4", "ana")
	in = text(body)
	for _, want := range []string{"ciclo-de-prueba", "Plancha rara", "61.25", "correr", "w142: ", "últimas 4 semanas", "Hoy es 2026-11-03"} {
		if !strings.Contains(in, want) {
			t.Errorf("falta %q", want)
		}
	}
	for _, bad := range []string{"dormida", "dolor", "viento", "luis", "Otra de las mías", "18:30", "70.5", "aaaaaaaa"} {
		if strings.Contains(in, bad) {
			t.Errorf("lleva %q", bad)
		}
	}
	// Los dos bloques de la persona y el ejemplo se leen enteros.
	blocks := regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(strings.NewReplacer("&#34;", `"`, "&lt;", "<", "&gt;", ">", "&#39;", "'", "&amp;", "&").Replace(in), -1)
	if len(blocks) != 3 {
		t.Fatal(len(blocks))
	}
	for _, b := range blocks {
		if !json.Valid([]byte(b[1])) {
			t.Errorf("no es JSON:\n%s", b[1])
		}
	}
	// Otra cuenta no ve nada de esto, y lo raro en la dirección es no pedirlo.
	_, body = e.get("/ia?plan=1&historial=99999", "luis")
	for _, bad := range []string{"ciclo-de-prueba", "Plancha rara", "61.25", "Lo que he hecho", `name="plan"`} {
		if strings.Contains(body, bad) {
			t.Errorf("luis ve %q", bad)
		}
	}
}

// Lo que se lleva se puede volver a importar: el mismo plan, sin nada que confirmar ni que cambiar.
func TestPlanRoundTrip(t *testing.T) {
	e := newWebEnv(t)
	p, list := outPlanFor("")
	p.UID, p.ID = "", "ida-y-vuelta"
	key, err := e.svc.store.addCustom(t.Context(), "ana", "Plancha rara", "time")
	if err != nil {
		t.Fatal(err)
	}
	list[0].Items[1].Key = key
	list[0].Items = slices.Delete(list[0].Items, 2, 3) // el formato no admite dos veces el mismo
	list[0].Items[0].Hand = "total"
	for i := range list {
		list[i].ID, list[i].UID, list[i].Plan = 0, "", ""
	}
	if _, err := e.svc.store.savePlan(t.Context(), "ana", p, list); err != nil {
		t.Fatal(err)
	}
	take := func() string {
		t.Helper()
		active, err := e.svc.store.activePlan(t.Context(), "ana")
		if err != nil || active == nil {
			t.Fatal(err)
		}
		all, _ := e.svc.store.routines(t.Context(), "ana")
		custom, _ := e.svc.store.customs(t.Context(), "ana")
		out, err := exportPlan(*active, slices.DeleteFunc(all, func(r routine) bool { return r.Plan != active.UID }), custom)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	first := take()
	body := e.planUpload("ana", first, "", "")
	wants(t, body, "Cambia el plan que sigues", "reconocidos")
	if strings.Contains(body, "por confirmar") {
		t.Error("pregunta lo que ya sabe")
	}
	e.planSaved("ana", formOfPlan(body, first))
	if again := take(); again != first {
		t.Errorf("sale\n%s\nvuelve\n%s", first, again)
	}
	if list, _ := e.svc.store.plans(t.Context(), "ana"); len(list) != 1 {
		t.Error("hay dos planes")
	}
}
