package entreno

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"homeserver/platform/apptest"
)

// planJSONTest es un plan inventado con todo lo que puede traer.
const planJSONTest = `{
 "formato": "entreno", "version": 1, "tipo": "plan",
 "id": "prueba-1", "nombre": "Bloque de prueba", "desde": "2026-11-09", "semanas": 6, "orden": "dias",
 "fases": [{"nombre": "Base", "semanas": [1, 4]}, {"nombre": "Descarga", "semanas": [5, 6]}],
 "sesiones": [
  {"id": "uno", "nombre": "Día uno", "dias": [1, 4], "ejercicios": [
   {"clave": null, "nombre": "Comba", "tipo": "calentamiento", "medida": "tiempo", "objetivos": [{"series": 2, "min": 60, "max": 60}]},
   {"clave": "bench_press", "nombre": "Press de banca con barra", "tipo": "aproximacion", "objetivos": [{"series": 2, "min": 8, "max": 8, "kg": 20}]},
   {"clave": "bench_press", "nombre": "Press de banca con barra", "tipo": "trabajo", "medida": "repeticiones", "carga": "total_con_barra", "descanso_s": 150, "nota": "codos <b>cerca</b>",
    "objetivos": [{"semanas": [5, 6], "series": 2, "min": 6, "max": 8, "carga_pct": 90}, {"semanas": [1, 4], "series": 4, "min": 6, "max": 8, "kg": 62.5, "rir": 2}]},
   {"clave": "lateral_raise", "nombre": "Elevaciones laterales con mancuernas", "carga": "por_mano", "grupo": "a", "descanso_s": 0, "objetivos": [{"series": 3, "min": 12, "max": 15, "kg": 0, "rir": 0}]},
   {"clave": "face_pull", "nombre": "", "grupo": "a", "objetivos": [{"series": 3, "min": 15, "max": 15}]},
   {"clave": null, "nombre": "Molinillo zurdo", "medida": "tiempo", "grupo": "solo", "cantidad_por_lado": true, "objetivos": [{"semanas": [1, 4], "series": 2, "min": 20, "max": 30}]},
   {"clave": "hip_90_90", "nombre": "Cadera 90/90", "tipo": "movilidad", "cantidad_por_lado": true, "nota": "sin prisa", "objetivos": [{"series": 1, "min": 8, "max": 8}]}
  ]},
  {"id": "dos", "nombre": "Día dos", "dias": [6], "opcional": true, "ejercicios": [
   {"clave": "farmer_carry", "nombre": "Paseo del granjero", "medida": "distancia", "objetivos": [{"series": 2, "min": 30, "max": 40, "kg": 20}]}
  ]}
 ]}`

const planTextTest = `# Semanas 1 y 2
## Día A
Press de banca: 3×6–10 · 60 kg · RIR 3
- **Remo con mancuerna**: 2x8-12 · 22,5 kg por mano · RIR 3 · codo pegado; sin girar

# Desde la semana 3: Acumulación
## Día A
Press de banca: 4×6–10 · 62,5 kg · RIR 2
Plancha: 2×30–45 s
Remo con mancuerna: 3×8–12 por lado · RIR 2

# Semana 8
## Día A
Press de banca: 2×6–10 · al 90 % · RIR 4
`

var goalLine = regexp.MustCompile(`<dt>([^<]*)</dt><dd>([^<]*)</dd>`)

func (e *webEnv) planUpload(user, text, file, target string) string {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("texto", text)
	fw, _ := mw.CreateFormFile("fichero", file)
	if file != "" {
		fw.Write([]byte(file))
	}
	mw.WriteField("plan", target)
	mw.Close()
	code, _, body := e.do("POST", "/plan/importar", user, &buf, mw.FormDataContentType())
	if code != http.StatusOK {
		e.t.Fatalf("%d\n%s", code, body)
	}
	return body
}

// formOfPlan es lo que mandaría el navegador al guardar la vista previa, sin tocar nada.
func formOfPlan(body, text string) url.Values {
	v := url.Values{"texto": {text}, "accion": {"guardar"}}
	for _, m := range regexp.MustCompile(`<input type="hidden" name="(plan)" value="([^"]*)"|<input (?:type="date" )?name="(nombre|desde|semanas)" value="([^"]*)"|<input type="radio" name="(e_\w+)" value="([^"]*)" required checked`).FindAllStringSubmatch(body, -1) {
		v.Set(m[1]+m[3]+m[5], m[2]+m[4]+m[6])
	}
	return v
}

func (e *webEnv) planSaved(user string, form url.Values) (plan, []routine) {
	e.t.Helper()
	code, loc, body := e.post("/plan/importar/guardar", user, form)
	if code != http.StatusSeeOther || loc != "/rutinas?ok=plan-importado" {
		e.t.Fatalf("guardar: %d %q\n%s", code, loc, body)
	}
	p, err := e.svc.store.activePlan(e.t.Context(), user)
	if err != nil || p == nil {
		e.t.Fatal(p, err)
	}
	all, err := e.svc.store.routines(e.t.Context(), user)
	if err != nil {
		e.t.Fatal(err)
	}
	return *p, slices.DeleteFunc(all, func(r routine) bool { return r.Plan != p.UID })
}

func wants(t *testing.T, body string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if !strings.Contains(body, s) {
			t.Errorf("falta %q", s)
		}
	}
}

func TestImportPlanJSON(t *testing.T) {
	e := newWebEnv(t)
	own, _ := routinesFor(t, e.svc, "ana")
	before, _ := e.svc.store.sessions(t.Context(), "ana", apptest.Day("2000-01-01"), apptest.Day("2100-01-01"), 0)
	text := "Claro, aquí {tienes} tu plan:\n```json\n" + planJSONTest + "\n```\n¡Suerte!"
	body := e.planUpload("ana", text, "", "")
	wants(t, body, "Bloque de prueba", "Empieza el lunes 9 de noviembre", "6 semanas", "1 por confirmar", "«Press de banca con barra», en «Día uno»: las series de aproximación las pone la app",
		"Comba, 2×60 s", "codos &lt;b&gt;cerca&lt;/b&gt;", "Crear «Molinillo zurdo»", "opcional", "descanso 15 s", "alternando con Face pull", "se quedan como están", "Cadera 90/90, 1×8 por lado")
	if strings.Contains(body, `name="desde"`) || strings.Contains(body, "Lo que el plan no dice") {
		t.Error("pregunta lo que el plan ya dice")
	}
	if list, _ := e.svc.store.plans(t.Context(), "ana"); len(list) != 0 {
		t.Fatal("la vista previa guarda")
	}
	p, got := e.planSaved("ana", formOfPlan(body, text))
	if p.ID != "prueba-1" || p.Order != orderDays || p.Weeks != 6 || p.phase(5) != "Descarga" || len(got) != 2 {
		t.Fatalf("%+v", p)
	}
	r := got[0]
	if r.Slot != "uno" || !slices.Equal(r.Days, []int{1, 4}) || len(r.Items) != 4 || r.Warmup == nil || (*r.Warmup)[0] != (warmLine{"Comba", "2×60 s"}) ||
		!slices.Equal(r.Mobility, []warmLine{{"Cadera 90/90", "1×8 por lado"}}) || !got[1].Optional {
		t.Fatalf("%+v", r)
	}
	bench, side, face, mill := r.Items[0], r.Items[1], r.Items[2], r.Items[3]
	if g := bench.goalAt(1); *g.Kg != 62.5 || *g.RIR != 2 || g.Sets != 4 || bench.goalAt(5).LoadPct != 90 || bench.goalAt(5).RIR != nil || bench.Sets != 4 || bench.NoRIR || bench.RestSec != 150 || bench.Note != "codos <b>cerca</b>" {
		t.Errorf("%+v", bench)
	}
	if g := side.goalAt(6); *g.Kg != 0 || *g.RIR != 0 || side.Group != "a" || side.RestSec != 15 || face.Group != "a" || !face.NoRIR || face.RestSec != 90 {
		t.Errorf("%+v %+v", side, face)
	}
	custom, _ := e.svc.store.customNames(t.Context(), "ana")
	if custom[mill.Key] != "Molinillo zurdo" || !mill.EachSide || mill.Group != "" || mill.goalAt(5) != nil {
		t.Errorf("%+v", mill)
	}
	if was, err := e.svc.store.routine(t.Context(), "ana", own); err != nil || was.Plan != "" {
		t.Error("toca las rutinas de antes")
	}
	if now, _ := e.svc.store.sessions(t.Context(), "ana", apptest.Day("2000-01-01"), apptest.Day("2100-01-01"), 0); len(now) != len(before) {
		t.Error("apunta series")
	}
	apptest.NoPlain(t, e.env.DB, "plans", "Bloque", "Descarga", "prueba-1")
	apptest.NoPlain(t, e.env.DB, "routines", "Día uno", "Comba", "codos")
	apptest.NoPlain(t, e.env.DB, "custom_exercises", "Molinillo")
	if strings.Contains(e.logs.String(), "Molinillo") {
		t.Error("el plan sale en el log")
	}

	// Otra vez el mismo: nada que confirmar, nada repetido.
	body = e.planUpload("ana", text, "", "")
	wants(t, body, "Nada: es igual que el que tienes", "Cambia el plan que sigues", "reconocidos")
	again, same := e.planSaved("ana", formOfPlan(body, text))
	if list, _ := e.svc.store.plans(t.Context(), "ana"); len(list) != 1 || again.UID != p.UID || same[0].ID != r.ID {
		t.Error("se repite")
	}
	if c, _ := e.svc.store.customNames(t.Context(), "ana"); len(c) != len(custom) {
		t.Error("repite el ejercicio propio")
	}
	// Una revisión dice qué cambia, y de otra persona es un plan nuevo.
	rev := strings.NewReplacer(`"kg": 62.5`, `"kg": 65`, `"id": "dos"`, `"id": "tres"`, `"semanas": 6`, `"semanas": 8`).Replace(planJSONTest)
	wants(t, e.planUpload("ana", rev, "", ""), "Dura 8 semanas, y no 6.", "Día uno: cambia Press de banca con barra,", "Sesión nueva: Día dos.", "Se quita la sesión Día dos.")
	if b := e.planUpload("luis", rev, "", ""); strings.Contains(b, "Qué cambia") {
		t.Error("luis ve el plan de ana")
	}
	// Un fichero manda sobre lo pegado.
	wants(t, e.planUpload("luis", "otra cosa", "\ufeff"+planJSONTest, ""), "Bloque de prueba")
	form := formOfPlan(body, text)
	if code, _, b := e.post("/plan/importar/guardar", "luis", form); code != http.StatusOK || !strings.Contains(b, "Ese plan ya no está") {
		t.Errorf("luis guarda sobre el de ana: %d", code)
	}
}

func TestImportPlanText(t *testing.T) {
	e := newWebEnv(t)
	body := e.planUpload("ana", planTextTest, "", "")
	wants(t, body, "Lo que el plan no dice", `name="desde" value="2026-11-09"`, `name="semanas" value="8"`, "Semanas 3 a 7", "Acumulación")
	form := formOfPlan(body, planTextTest)
	code, _, b := e.post("/plan/importar/guardar", "ana", form)
	if code != http.StatusOK || !strings.Contains(b, "Ponle un nombre al plan") {
		t.Fatalf("sin nombre: %d", code)
	}
	form.Set("nombre", "Mío")
	for field, v := range map[string]string{"desde": "9/11/2026", "semanas": "7"} { // el texto llega a la 8
		bad := url.Values{}
		for k, x := range form {
			bad[k] = x
		}
		bad.Set(field, v)
		if code, _, b := e.post("/plan/importar/guardar", "ana", bad); code != http.StatusOK || !strings.Contains(b, `id="mal-`+field) {
			t.Errorf("%s = %q: %d", field, v, code)
		}
	}
	form.Set("semanas", "10")
	p, got := e.planSaved("ana", form)
	if p.Weeks != 10 || p.Order != orderSequence || p.phase(3) != "Acumulación" || p.phase(8) != "" || len(got) != 1 || len(got[0].Items) != 3 {
		t.Fatalf("%+v %+v", p, got)
	}
	bench, plank, row := got[0].Items[0], got[0].Items[1], got[0].Items[2]
	if *bench.goalAt(7).Kg != 62.5 || bench.goalAt(8).LoadPct != 90 || bench.goalAt(9) != nil || plank.Key != "plank" || plank.goalAt(1) != nil || plank.goalAt(3).Max != 45 ||
		*row.goalAt(2).Kg != 22.5 || row.goalAt(4).Kg != nil || !row.EachSide || row.Note != "codo pegado; sin girar" {
		t.Fatalf("%+v", got[0].Items)
	}

	// Un cambio en texto de un plan que ya se tiene conserva lo que el texto no dice.
	r := got[0]
	r.Days, r.Hour, r.Mobility = []int{2}, "18:00", []warmLine{{Name: "Comba"}}
	r.Items[0].RestSec, r.Items[0].Group, r.Items[2].Group = 200, "x", "x"
	if _, err := e.svc.store.saveRoutine(t.Context(), "ana", r); err != nil {
		t.Fatal(err)
	}
	text := "## Día A\nPress de banca: 5×5 · 70 kg\nRemo con mancuerna: 3×10\n## Día B\nSentadilla: 3×5"
	body = e.planUpload("ana", text, "", p.UID)
	wants(t, body, "Sesión nueva: Día B.", "sale Plancha", "Mío")
	q, got := e.planSaved("ana", formOfPlan(body, text))
	a := got[0]
	if q.UID != p.UID || q.Name != "Mío" || q.Weeks != 10 || q.From != p.From || a.ID != r.ID || a.Hour != "18:00" || !slices.Equal(a.Days, []int{2}) || len(a.Mobility) != 1 ||
		a.Items[0].RestSec != 200 || a.Items[0].Group != "x" || a.Items[1].Group != "x" || a.Items[0].goalAt(10).Sets != 5 || a.Items[0].goalAt(3).RIR != nil {
		t.Errorf("%+v %+v", q, got)
	}
	// Pegarlo otra vez es el mismo plan.
	if b := e.planUpload("ana", text, "", ""); !strings.Contains(b, "Nada: es igual") {
		t.Error("el mismo texto sale como otro plan")
	}
	// «Cambiar el texto» lo devuelve tal cual, sin guardar.
	form = formOfPlan(body, text)
	form.Set("accion", "texto")
	if _, _, b := e.post("/plan/importar/guardar", "ana", form); !strings.Contains(b, "Press de banca: 5×5 · 70 kg") || !strings.Contains(b, `value="`+p.UID+`" selected`) {
		t.Error("no vuelve el texto")
	}
}

// Lo que no es seguro lo decide la persona, y se recuerda.
func TestImportPlanPicks(t *testing.T) {
	e := newWebEnv(t)
	item := func(key, name, kind string) string {
		k, _ := json.Marshal(key)
		if key == "" {
			k = []byte("null")
		}
		return fmt.Sprintf(`{"clave": %s, "nombre": %q, "medida": %q, "objetivos": [{"series": 3, "min": 10, "max": 12}]}`, k, name, kind)
	}
	doc := func(items ...string) string {
		return `{"formato":"entreno","version":1,"tipo":"plan","id":"p","nombre":"P","desde":"2026-11-09","semanas":4,"sesiones":[{"id":"a","nombre":"A","ejercicios":[` + strings.Join(items, ",") + `]}]}`
	}
	draft := func(text string, pick map[string][2]string) (*planDraft, error) {
		t.Helper()
		d, err := e.svc.draftPlan(t.Context(), "ana", text, planForm{sent: pick != nil, pick: func(id string) (string, string) { return pick[id][0], pick[id][1] }})
		if d == nil {
			t.Fatal(err)
		}
		return d, err
	}
	for _, c := range []struct{ key, name, kind, state, sel string }{
		{"bench_press", "Press de banca con barra", "repeticiones", stateExact, ""},
		{"bench_press", "Bench", "", stateExact, ""},
		{"back_squat", "Press de banca con barra", "repeticiones", stateLikely, ""},
		{"back_squat", "Sentadila honda", "repeticiones", stateLikely, ""},
		{"no_existe", "Press de banca con barra", "repeticiones", stateExact, ""},
		{"", "Press de banca con barra", "repeticiones", stateExact, ""},
		{"", "Sentadila honda", "repeticiones", stateLikely, pickNew}, // dice que no está en el catálogo
		{"no_existe", "Sentadila honda", "repeticiones", stateLikely, ""},
		{"", "Zzyzx", "distancia", stateUnknown, pickNew},
		{"plank", "Plancha", "repeticiones", stateLikely, pickNew},
	} {
		d, err := draft(doc(item(c.key, c.name, c.kind)), nil)
		if p := d.picks[0]; err != nil || p.State != c.state || p.Sel != c.sel {
			t.Errorf("%s/%s: %s %q %v", c.key, c.name, p.State, p.Sel, err)
		}
	}
	// Un nombre que es de otro no se puede crear: lo apuntado con él iría al nuevo.
	if d, _ := draft(doc(item("back_squat", "Press de banca con barra", "")), nil); d.picks[0].New != "" || len(d.picks[0].Options) != 2 {
		t.Errorf("%+v", d.picks[0])
	}
	if d, _ := draft(doc(item("plank", "Plancha", "repeticiones")), nil); d.picks[0].New != "Plancha (por repeticiones)" {
		t.Errorf("%+v", d.picks[0])
	}

	text := doc(item("", "Sentadila honda", "repeticiones"), item("", "Zzyzx", "tiempo"))
	d, _ := draft(text, nil)
	squat, odd := d.picks[0].ID, d.picks[1].ID
	for name, pick := range map[string]map[string][2]string{
		"sin elegir":   {squat: {"back_squat"}},
		"no está":      {squat: {pickOther, "Qwerty"}, odd: {pickNew}},
		"otra medida":  {squat: {"back_squat"}, odd: {pickOther, "Press de banca con barra"}},
		"inventado":    {squat: {"bench_press"}, odd: {pickNew}},
		"el mismo dos": {squat: {pickOther, "Prensa de piernas"}, odd: {pickOther, "Prensa de piernas"}},
	} {
		if _, err := draft(text, pick); err == nil {
			t.Error(name)
		}
	}
	d, err := draft(text, map[string][2]string{squat: {pickOther, "Prensa de piernas"}, odd: {pickNew}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.savePlanDraft(t.Context(), "ana", d); err != nil {
		t.Fatal(err)
	}
	d, err = draft(text, nil)
	if err != nil || d.picks[0].State != stateExact || d.picks[0].key != "leg_press" || d.picks[1].State != stateExact {
		t.Errorf("no lo recuerda: %+v %+v %v", d.picks[0], d.picks[1], err)
	}
	if k, ok := newMatcher(nil).exact("Sentadila honda"); ok {
		t.Error("para todos", k)
	}
}

func TestReadPlanErrors(t *testing.T) {
	sub := func(old, new string) string {
		if !strings.Contains(planJSONTest, old) {
			t.Fatal(old)
		}
		return strings.Replace(planJSONTest, old, new, 1)
	}
	for name, c := range map[string]struct{ text, want string }{
		"vacío":           {" \n", "Pega el plan"},
		"charla":          {"Hola, ¿qué tal?", "no veo ningún plan"},
		"binario":         {"\xff\xfe{\x00", "UTF-8"},
		"grande":          {strings.Repeat("a", maxPlanText+1), "256 KB"},
		"versión":         {sub(`"version": 1`, `"version": 2, "nuevo": {}`), "versión 2"},
		"sin versión":     {sub(`"version": 1,`, ``), "falta \"version\""},
		"historial":       {sub(`"tipo": "plan"`, `"tipo": "historial"`), "historial, no un plan"},
		"otra cosa":       {`{"a": 1}`, "no es un plan de Entreno"},
		"cortado":         {planJSONTest[:400], "cortado"},
		"coma":            {sub(`"semanas": 6,`, `"semanas": 6`), "Línea 3"},
		"comillas":        {"{“formato”: 1}", "Línea 1"},
		"campo de más":    {sub(`"descanso_s": 150`, `"descanso": 150`), "Sesión 1 («Día uno»), ejercicio 3: el formato no tiene el campo «descanso»"},
		"tipo de dato":    {sub(`"series": 4`, `"series": "4"`), "ejercicio 3 («Press de banca con barra»), objetivo 2: en «series» va un número entero"},
		"decimales":       {sub(`"min": 6, "max": 8, "kg"`, `"min": 6.5, "max": 8, "kg"`), "en «min» va un número entero"},
		"sin series":      {sub(`"series": 4, `, ``), "las series van de 1 a 10"},
		"al revés":        {sub(`"min": 20, "max": 30`, `"min": 30, "max": 20`), "el máximo no puede ser menor"},
		"semanas de una":  {sub(`[5, 6], "series"`, `[5], "series"`), "objetivo 1: «semanas» son dos números"},
		"fuera del plan":  {sub(`[5, 6], "series"`, `[5, 7], "series"`), "de 1 a 6"},
		"fase fuera":      {sub(`[5, 6]}]`, `[5, 9]}]`), "Fase 2"},
		"día":             {sub(`"dias": [6]`, `"dias": [7]`), "Sesión 2 («Día dos»): los días"},
		"medida":          {sub(`"medida": "distancia"`, `"medida": "metros"`), "«medida» es"},
		"tipo de trabajo": {sub(`"tipo": "movilidad"`, `"tipo": "estirar"`), "«tipo» es"},
		"porcentaje cero": {sub(`"carga_pct": 90`, `"carga_pct": 0`), "de 30 a 120"},
		"sin ejercicios":  {`{"formato":"entreno","version":1,"tipo":"plan","nombre":"x","sesiones":[{"nombre":"A"}]}`, "de 1 a 20"},
		"sin nada":        {`{"formato":"entreno","version":1,"tipo":"plan","nombre":"x","sesiones":[{"nombre":"A","ejercicios":[{}]}]}`, "la clave o el nombre"},
		"semanas raras":   {"# Semanas 1 y 3\n## A\nRemo: 3×8", "Línea 1: no entiendo estas semanas"},
		"sin sesión":      {"# Semana 1\nRemo: 3×8", "Línea 2: antes de los ejercicios"},
		"línea":           {"## A\nRemo: 3×8\n¡Suerte!", "Línea 3: no lo entiendo"},
		"dos kilos":       {"## A\nRemo: 3×8 · 10–12 kg", "Los kilos son un solo número"},
		"dos RIR":         {"## A\nRemo: 3×8 · RIR 1–2", "El RIR es un solo número"},
		"con comas":       {"## A\nRemo: 3×8, 20 kg", "Separa cada cosa"},
		"repetido":        {"## A\nRemo: 3×8\nRemo: 2×12", "Línea 3: este ejercicio ya está"},
		"sesión vacía":    {"## A\n## B\nRemo: 3×8", "«A»: lleva de 1 a 20"},
		"muchas series":   {"## A\nRemo: 30×8", "Línea 2: las series"},
	} {
		_, err := readPlan(c.text)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Lo que se escribe de otra forma se entiende igual.
func TestReadPlanText(t *testing.T) {
	f, err := readPlan("Aquí va:\r\n# Mi bloque\r\n### Día A\r\n1. Remo: 3 x 8 a 12 reps · 20 kg / mano · RIR 2\r\n* Plancha: 2×1–2 min\r\nPress Pallof: 2×10–15 · repeticiones por lado\r\n---\r\nCurl femoral: 3X10 · 30 kg barra incluida · baja 2 kg si molesta\r\n")
	if err != nil || f.plan.Name != "Mi bloque" || len(f.sessions) != 1 || len(f.sessions[0].items) != 4 {
		t.Fatal(f, err)
	}
	row, plank, pallof, curl := f.sessions[0].items[0], f.sessions[0].items[1], f.sessions[0].items[2], f.sessions[0].items[3]
	if row.name != "Remo" || row.hand != loadHand || row.Goals[0].Max != 12 || plank.Goals[0].Min != 60 || plank.Goals[0].Max != 120 || plank.kind != "time" ||
		!pallof.EachSide || pallof.Note != "" || *curl.Goals[0].Kg != 30 || curl.Note != "baja 2 kg si molesta" {
		t.Errorf("%+v", f.sessions[0].items)
	}
	// Lo que se enseña de un objetivo se vuelve a leer igual.
	kg, rir := 22.5, 0
	g := goal{Sets: 3, Min: 8, Max: 12, Kg: &kg, RIR: &rir, LoadPct: 90}
	it, msg := readPlanLine("X: " + goalText(g, "distance", true, true))
	if it.Goals[0].Weeks = g.Weeks; msg != "" || !sameItem(routineItem{Goals: it.Goals}, routineItem{Goals: []goal{g}}) || !it.EachSide || it.kind != "distance" || it.hand != loadHand {
		t.Errorf("%+v %s", it, msg)
	}
}

// TestSeePlan lo enseña en un navegador (HS_VER); con PLAN_PRUEBA, además lee ese fichero.
func TestSeePlan(t *testing.T) {
	if os.Getenv("HS_VER") == "" && os.Getenv("PLAN_PRUEBA") == "" {
		t.Skip("sin HS_VER")
	}
	e := newWebEnv(t)
	routinesFor(t, e.svc, "ana")
	if b, err := os.ReadFile(os.Getenv("PLAN_PRUEBA")); err == nil {
		d, err := e.svc.draftPlan(t.Context(), "ana", string(b), planForm{})
		if d == nil || err != nil {
			t.Fatal(err)
		}
		for _, p := range d.picks {
			fmt.Println(p.State, p.Name, p.Sel, p.key)
		}
		for _, m := range goalLine.FindAllStringSubmatch(e.planUpload("ana", string(b), "", ""), 200) {
			fmt.Println(m[1], m[2])
		}
	}
	apptest.See(t, "/entreno", "ana", e.env.Mux)
}
