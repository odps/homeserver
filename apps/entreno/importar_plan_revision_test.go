package entreno

import (
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// planDoc es un plan en secuencia de 8 semanas, que empezó el lunes 2 de noviembre.
func planDoc(sessions ...string) string {
	return `{"formato":"entreno","version":1,"tipo":"plan","id":"rev","nombre":"Revisado","desde":"2026-11-02","semanas":8,"sesiones":[` + strings.Join(sessions, ",") + `]}`
}

func planSes(name string, items ...string) string {
	return fmt.Sprintf(`{"id":%q,"nombre":%q,"ejercicios":[%s]}`, name, name, strings.Join(items, ","))
}

// planEx es un ejercicio; cada objetivo, «1,8,"kg":60», con sus semanas delante.
func planEx(name string, goals ...string) string {
	var out []string
	for _, g := range goals {
		p := strings.SplitN(g, ",", 3)
		more := ""
		if len(p) == 3 {
			more = "," + p[2]
		}
		out = append(out, fmt.Sprintf(`{"semanas":[%s,%s],"series":3,"min":8,"max":10%s}`, p[0], p[1], more))
	}
	return fmt.Sprintf(`{"nombre":%q,"objetivos":[%s]}`, name, strings.Join(out, ","))
}

// importPlan pasa por la vista previa, que devuelve, y guarda sin tocar nada.
func (e *webEnv) importPlan(user, text string) (string, []routine) {
	e.t.Helper()
	body := e.planUpload(user, text, "", "")
	_, list := e.planSaved(user, formOfPlan(body, text))
	return body, list
}

// Cambiar un plan empezado no borra lo que pedían las semanas ya hechas: de ahí sale lo que toca.
func TestImportKeepsPastWeeks(t *testing.T) {
	const same, kept = "Nada: es igual que el que tienes", "Las semanas ya hechas se quedan como estaban."
	e := newWebEnv(t)
	e.at("2026-11-02")
	body, list := e.importPlan("ana", planDoc(
		planSes("A", planEx("Press de banca", "1,8"), planEx("Lat machine", "1,1", "2,8"), planEx("Dumbbell row", "1,8")),
		planSes("B", planEx("Sentadilla", "1,8")), planSes("C", planEx("Peso muerto", "1,8"))))
	if strings.Contains(body, kept) {
		t.Error("un plan nuevo no tiene semanas hechas")
	}
	e.did("ana", "2026-11-02", "Press de banca 3x8 40kg\nLat machine 3x8 40kg\nDumbbell row 3x8 20kg")
	e.did("ana", "2026-11-04", "Sentadilla 3x8 60kg")
	mine := list[2] // uno añadido a mano, sin semanas
	mine.Items = append(mine.Items, routineItem{Key: "crunch", Sets: 3, Min: 10, Max: 15})
	if _, err := e.svc.store.saveRoutine(t.Context(), "ana", mine); err != nil {
		t.Fatal(err)
	}
	e.at("2026-11-09")
	const want = "C A B C A B C"
	if got := weekNames(e.today("ana")); got != want {
		t.Fatal(got)
	}
	rev := planDoc(planSes("A", planEx("Press de banca", "2,8"), planEx("Curl con barra", "2,8")),
		planSes("B", planEx("Sentadilla", "2,8")), planSes("C", planEx("Peso muerto", "2,8")))
	body, list = e.importPlan("ana", rev)
	wants(t, body, kept, "A: entra Curl con barra; sale ")
	if got := weekNames(e.today("ana")); got != want {
		t.Error("la secuencia vuelve a empezar:", got)
	}
	if a := list[0].Items; len(a) != 4 || a[0].goalAt(1) == nil || a[0].goalAt(2) == nil || a[1].goalAt(1) != nil || a[2].goalAt(1) == nil || a[2].goalAt(2) != nil || a[3].goalAt(8) != nil {
		t.Errorf("%+v", a)
	}
	if c := list[2].Items; len(c) != 2 || c[1].goalAt(1) == nil || c[1].goalAt(2) != nil {
		t.Errorf("%+v", c)
	}
	for _, r := range e.today("ana").Routines {
		if r.Name == "A" && len(r.Items) != 2 {
			t.Errorf("salen los que ya no tocan: %+v", r.Items)
		}
	}
	// Otra vez el mismo fichero, o el que da la app, no cambia nada.
	body, _ = e.importPlan("ana", rev)
	wants(t, body, same)
	p, _ := e.svc.store.activePlan(t.Context(), "ana")
	out, err := exportPlan(*p, list, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = e.importPlan("ana", string(out))
	wants(t, body, same)
	// Con otro comienzo las semanas son otras.
	if b := e.planUpload("ana", strings.Replace(rev, "2026-11-02", "2026-10-26", 1), "", ""); strings.Contains(b, kept) {
		t.Error("guarda semanas que ya no son las mismas")
	}
}

// Una descarga ya hecha sigue siéndolo: no baja la carga.
func TestImportKeepsPastDeload(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-02")
	e.importPlan("ana", planDoc(planSes("A", planEx("Press de banca", "1,1", `2,2,"carga_pct":60`, "3,8"))))
	e.did("ana", "2026-11-02", "Press de banca 3x8 100kg")
	e.did("ana", "2026-11-09", "Press de banca 3x8 60kg")
	e.at("2026-11-16")
	e.importPlan("ana", planDoc(planSes("A", planEx("Press de banca", "3,8"))))
	if g := e.today("ana").Routines[0].Items[0].Goal; !strings.Contains(g, "100 kg") {
		t.Error(g)
	}
}

// Tampoco si la revisión pasa el ejercicio a otra sesión, diga o no el fichero lo ya hecho.
func TestImportMovesPastDeload(t *testing.T) {
	squat, press := planEx("Sentadilla", "1,8"), planEx("Press de banca", "1,1", `2,2,"carga_pct":60`)
	for name, a := range map[string]string{"solo lo que queda": planSes("A", squat), "completo": planSes("A", squat, press)} {
		t.Run(name, func(t *testing.T) {
			e := newWebEnv(t)
			e.at("2026-11-02")
			e.importPlan("ana", planDoc(planSes("A", squat, planEx("Press de banca", "1,1", `2,2,"carga_pct":60`, "3,8")), planSes("B", planEx("Peso muerto", "1,8"))))
			e.did("ana", "2026-11-02", "Sentadilla 3x8 60kg\nPress de banca 3x8 100kg")
			e.did("ana", "2026-11-09", "Sentadilla 3x8 60kg\nPress de banca 3x8 60kg")
			e.at("2026-11-16")
			e.importPlan("ana", planDoc(a, planSes("B", planEx("Peso muerto", "1,8"), planEx("Press de banca", "3,8"))))
			if b := e.today("ana").Routines[1]; b.Name != "B" || len(b.Items) != 2 || !strings.Contains(b.Items[1].Goal, "100 kg") {
				t.Errorf("%+v", b)
			}
		})
	}
}

// Los tramos pasados que no caben no impiden guardar el cambio.
func TestImportPastWeeksLimits(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-02")
	names := func(from, n int) (out []string) {
		for _, x := range catalog[from : from+n] {
			out = append(out, x.Name)
		}
		return out
	}
	session := func(list []string, goals ...string) string {
		var items []string
		for _, n := range list {
			items = append(items, planEx(n, goals...))
		}
		return strings.Replace(planDoc(planSes("A", items...)), `"semanas":8`, `"semanas":20`, 1)
	}
	e.importPlan("ana", session(names(0, 15), "1,1", "2,2", "3,3", "4,20"))
	e.at("2026-11-23")
	late := []string{"10,10", "11,11", "12,12", "13,13", "14,14", "15,15", "16,16", "17,17", "18,18", "19,19", "20,20"}
	_, list := e.importPlan("ana", session(names(5, 15), late...))
	if n := len(list[0].Items); n != 20 {
		t.Error(n, "ejercicios")
	}
	if it := list[0].Items[0]; len(it.Goals) != maxGoals || it.goalAt(3) == nil || it.goalAt(2) != nil {
		t.Errorf("%+v", it.Goals)
	}
}

func TestImportOrderChanges(t *testing.T) {
	e := newWebEnv(t)
	a := planSes("A", planEx("Press de banca", "1,8"), planEx("Sentadilla", "1,8"))
	a2 := planSes("A", planEx("Sentadilla", "1,8"), planEx("Press de banca", "1,8"))
	b, c := planSes("B", planEx("Peso muerto", "1,8")), planSes("C", planEx("Peso muerto", "1,8"))
	e.importPlan("ana", planDoc(a, b))
	for text, want := range map[string]string{
		planDoc(b, a):  "Cambia el orden de las sesiones: B, A.",
		planDoc(a2, b): "A: cambia el orden de los ejercicios.",
	} {
		wants(t, e.planUpload("ana", text, "", ""), want)
	}
	// Meter o quitar una no es cambiar el orden.
	for _, text := range []string{planDoc(c, a, b), planDoc(b)} {
		if strings.Contains(e.planUpload("ana", text, "", ""), "el orden") {
			t.Error(text)
		}
	}
}

// atOnce manda el mismo formulario dos veces a la vez, como al tocar dos veces.
func (e *webEnv) atOnce(path, user string, form url.Values) {
	e.t.Helper()
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := range codes {
		wg.Go(func() { codes[i], _, _ = e.post(path, user, form) })
	}
	wg.Wait()
	if codes[0] != http.StatusSeeOther || codes[1] != http.StatusSeeOther {
		e.t.Error(codes)
	}
}

func TestImportTwiceAtOnce(t *testing.T) {
	e := newWebEnv(t)
	s, ctx := e.svc.store, t.Context()
	state := func() string {
		t.Helper()
		plans, err := s.plans(ctx, "ana")
		if err != nil {
			t.Fatal(err)
		}
		list, _ := s.routines(ctx, "ana")
		custom, _ := s.customNames(ctx, "ana")
		var slots []string
		for _, r := range list {
			slots = append(slots, r.Slot)
		}
		return fmt.Sprint(len(plans), slots, slices.Sorted(maps.Values(custom)))
	}
	one, two := planSes("uno", planEx("Zzyzx raro", "1,8")), planSes("dos", planEx("Press de banca", "1,8"))
	text := planDoc(one, two)
	e.atOnce("/plan/importar/guardar", "ana", formOfPlan(e.planUpload("ana", text, "", ""), text))
	if got := state(); got != "1 [uno dos] [Zzyzx raro]" {
		t.Fatal(got)
	}
	text = planDoc(one, two, planSes("tres", planEx("Qwerty raro", "1,8")))
	e.atOnce("/plan/importar/guardar", "ana", formOfPlan(e.planUpload("ana", text, "", ""), text))
	if got := state(); got != "1 [uno dos tres] [Qwerty raro Zzyzx raro]" {
		t.Fatal(got)
	}
	// Una sesión que se quedó repetida de antes se va al guardar otra vez.
	list, _ := s.routines(ctx, "ana")
	twin := list[2]
	twin.ID = 0
	if _, err := s.saveRoutine(ctx, "ana", twin); err != nil {
		t.Fatal(err)
	}
	e.importPlan("ana", text)
	if got := state(); got != "1 [uno dos tres] [Qwerty raro Zzyzx raro]" {
		t.Error(got)
	}
	// Y una borrada mientras se guarda vuelve, porque el plan la trae.
	var wg sync.WaitGroup
	list, _ = s.routines(ctx, "ana")
	form := formOfPlan(e.planUpload("ana", text, "", ""), text)
	wg.Go(func() { s.deleteRoutine(ctx, "ana", list[0].ID) })
	wg.Go(func() { e.post("/plan/importar/guardar", "ana", form) })
	wg.Wait()
	list, _ = s.routines(ctx, "ana")
	if len(list) < 2 || len(list) == 2 && list[0].Slot != "dos" { // borrada después, falta justo esa
		t.Error(state())
	}
}

// El mismo nombre con otra medida es otro ejercicio; sin medida, es el mismo.
func TestImportSameNameOtherKind(t *testing.T) {
	e := newWebEnv(t)
	with := func(kind string) string {
		x := planEx("Molinillo zurdo", "1,8")
		if kind == "" {
			return x
		}
		return strings.Replace(x, `"objetivos"`, fmt.Sprintf(`"medida":%q,"objetivos"`, kind), 1)
	}
	text := planDoc(planSes("N", with("")), planSes("A", with("tiempo")), planSes("B", with("repeticiones")))
	body, list := e.importPlan("ana", text)
	wants(t, body, "Crear «Molinillo zurdo»", "Crear «Molinillo zurdo (por repeticiones)»")
	custom, _ := e.svc.store.customs(t.Context(), "ana")
	n, a, b := custom[list[0].Items[0].Key], custom[list[1].Items[0].Key], custom[list[2].Items[0].Key]
	if len(custom) != 2 || n != a || a.Kind != "time" || b != (customData{"Molinillo zurdo (por repeticiones)", "reps"}) {
		t.Errorf("%+v", custom)
	}
	body, _ = e.importPlan("ana", text)
	wants(t, body, "Nada: es igual", "reconocidos")
}

// Si el plan no se guarda, tampoco lo que iba con él; y un nombre sin letras no lo impide.
func TestImportAllOrNothing(t *testing.T) {
	e := newWebEnv(t)
	emoji := strings.NewReplacer(`"id":"💪",`, "", `"id":"🦵",`, "").Replace(planDoc(planSes("💪", planEx("Zzyzx raro", "1,8")), planSes("🦵", planEx("Sentadilla", "1,8"))))
	_, list := e.importPlan("ana", emoji)
	if len(list) != 2 || list[0].Slot != "sesion-1" || list[1].Slot != "sesion-2" {
		t.Errorf("%+v", list)
	}
	body, again := e.importPlan("ana", emoji)
	wants(t, body, "Nada: es igual")
	if again[0].ID != list[0].ID || again[1].ID != list[1].ID {
		t.Error("no las reconoce")
	}
	// Un plan que falla al guardarse no deja ejercicios creados.
	if _, err := e.env.DB.Exec(t.Context(), `ALTER TABLE plans ADD CONSTRAINT no CHECK (owner <> 'luis')`); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := e.post("/plan/importar/guardar", "luis", formOfPlan(e.planUpload("luis", emoji, "", ""), emoji)); code == http.StatusSeeOther {
		t.Fatal("se guarda")
	}
	if c, _ := e.svc.store.customNames(t.Context(), "luis"); len(c) != 0 {
		t.Error(c)
	}
}

// Un plan escrito en texto, sacado y vuelto a traer no tiene nada que cambiar.
func TestImportTextRoundTrip(t *testing.T) {
	e := newWebEnv(t)
	text := "# Mío\n## Día A\nPress de banca: 3×6–10 · 60 kg\nPlancha: 2×30 s\nRemo con mancuerna: 3×10 · 20 kg"
	_, list := e.importPlan("ana", text)
	warm := []warmLine{{"Bici, remo o cinta", "5 min"}, {"Comba", "10 por lado"}, {"Cosa", "30 s"}, {"Círculos", "10 veces"}, {"Otra", "2×10"}}
	list[0].Warmup, list[0].Mobility = &warm, warm[2:4]
	if _, err := e.svc.store.saveRoutine(t.Context(), "ana", list[0]); err != nil {
		t.Fatal(err)
	}
	p, _ := e.svc.store.activePlan(t.Context(), "ana")
	out, err := exportPlan(*p, list, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, list := e.importPlan("ana", string(out))
	wants(t, body, "Nada: es igual que el que tienes")
	if !slices.Equal(*list[0].Warmup, warm) || !slices.Equal(list[0].Mobility, warm[2:4]) {
		t.Errorf("%+v %+v", *list[0].Warmup, list[0].Mobility)
	}
}

func TestReadPlanLoad(t *testing.T) {
	for line, want := range map[string]struct {
		kg   float64
		note string
	}{
		"Dominadas: 3×6–10 · +10 kg · RIR 2":               {10, ""},
		"Dominadas: 3×6–10 · + 2,5 kg":                     {2.5, ""},
		"Fondos: 3×8 · con 5 kg":                           {5, ""},
		"Fondos: 3×8 · Lastre 5 kg":                        {5, ""},
		"Fondos: 3×8 · con 5 kg menos que la última vez":   {0, "con 5 kg menos que la última vez"},
		"Fondos: 3×8 · 20 kg · +2 kg si sobra":             {20, "+2 kg si sobra"},
		"Fondos: 3×8 · con 5 kg de sobra, para y descansa": {0, "con 5 kg de sobra, para y descansa"},
	} {
		it, msg := readPlanLine(line)
		kg := 0.0
		if msg == "" && it.Goals[0].Kg != nil {
			kg = *it.Goals[0].Kg
		}
		if msg != "" || kg != want.kg || it.Note != want.note {
			t.Errorf("%s: %v %q %s", line, kg, it.Note, msg)
		}
	}
	if _, msg := readPlanLine("Dominadas: 3×8 · +10–12 kg"); !strings.Contains(msg, "un solo número") {
		t.Error(msg)
	}
}

// Un texto raro que cabe en lo permitido no ocupa la CPU.
func TestReadPlanTextIsQuick(t *testing.T) {
	var exs, weeks strings.Builder
	exs.WriteString("## A\n")
	for i := 0; exs.Len() < maxPlanText-20; i++ {
		fmt.Fprintf(&exs, "a%d:1x1\n", i)
	}
	for weeks.Len() < maxPlanText-30 {
		weeks.WriteString("# Desde la semana 1: a\n")
	}
	for name, c := range map[string]struct{ text, want string }{
		"ejercicios": {exs.String(), "Línea 22: una sesión lleva 20 ejercicios como mucho."},
		"semanas":    {weeks.String(), "no veo ningún plan"},
	} {
		start := time.Now()
		_, err := readPlan(c.text)
		took := time.Since(start)
		t.Log(name, len(c.text), took)
		if err == nil || !strings.Contains(err.Error(), c.want) || took > time.Second {
			t.Errorf("%s: %v, %v", name, err, took)
		}
	}
}

// Lo que la app rechaza, dicho en las reglas y con su nombre en el error.
func TestPlanLimitsAreTold(t *testing.T) {
	e := newWebEnv(t)
	_, body := e.get("/ia", "ana")
	for _, want := range []string{"60 letras", "una sola vez por sesión", "semanas ya hechas"} {
		if !strings.Contains(body, want) {
			t.Errorf("falta %q", want)
		}
	}
	if !strings.Contains(body, "el nombre lleva 60 letras como mucho") || strings.Contains(body, "%!") {
		t.Error("el límite del calentamiento")
	}
	long := "Rotación torácica en cuadrupedia con mano detrás de la cabeza y apoyo"
	text := planDoc(planSes("A", fmt.Sprintf(`{"nombre":%q,"tipo":"calentamiento"}`, long), planEx("Press de banca", "1,8")))
	wants(t, e.planUpload("ana", text, "", ""), "«Rotación torácica", "60 letras el nombre")
}

// Un ejercicio repetido en una sesión sale junto: la app cuenta lo hecho por ejercicio, y dos
// veces el mismo lo contaría dos veces.
func TestExportJoinsRepeated(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-02")
	_, list := e.importPlan("ana", planDoc(planSes("A", planEx("Sentadilla", `1,4,"kg":60,"rir":1`, "5,8"))))
	r := list[0]
	r.Items = append(r.Items, routineItem{Key: "back_squat", Sets: 2, Min: 12, Max: 15, RIR: 2, RestSec: 60, Note: "suaves"})
	if _, err := e.svc.store.saveRoutine(t.Context(), "ana", r); err != nil {
		t.Fatal(err)
	}
	p, _ := e.svc.store.activePlan(t.Context(), "ana")
	out, err := exportPlan(*p, []routine{r}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, list = e.importPlan("ana", string(out))
	its := list[0].Items
	if len(its) != 1 || its[0].Note != "suaves" || len(its[0].Goals) != 2 {
		t.Fatalf("%+v", its)
	}
	if g := its[0].goalAt(4); g.Sets != 5 || g.Min != 8 || g.Max != 15 || *g.Kg != 60 || *g.RIR != 1 || its[0].goalAt(5).Kg != nil || *its[0].goalAt(8).RIR != 2 {
		t.Errorf("%+v", its[0].Goals)
	}
}

// Una sesión opcional solo se ofrece en sus días: sin ninguno, se avisa.
func TestImportOptionalWithoutDays(t *testing.T) {
	const says = "«B» es opcional y no tiene día"
	e := newWebEnv(t)
	opt := strings.Replace(planSes("B", planEx("Sentadilla", "1,8")), `{`, `{"opcional":true,`, 1)
	text := planDoc(planSes("A", planEx("Press de banca", "1,8")), opt)
	wants(t, e.planUpload("ana", text, "", ""), says)
	if b := e.planUpload("ana", strings.Replace(text, `"opcional":true`, `"opcional":true,"dias":[6]`, 1), "", ""); strings.Contains(b, says) {
		t.Error("tiene día")
	}
}
