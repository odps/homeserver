package entreno

import (
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/apptest"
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

// «90/90» no lleva letras, pero es un ejercicio: se crea o se elige otro, y no se recuerda.
func TestImportNameWithoutLetters(t *testing.T) {
	doc := planDoc(planSes("A", planEx("90/90", "1,8")))
	for choice, want := range map[string]string{"nuevo": "u", "otro": "back_squat"} {
		e := newWebEnv(t)
		e.at("2026-11-02")
		body := e.planUpload("ana", doc, "", "")
		form := formOfPlan(body, doc)
		form.Set(regexp.MustCompile(`name="(e_\w+)" value="nuevo"`).FindStringSubmatch(body)[1], choice)
		form.Set(regexp.MustCompile(`<input name="(\w+)" value="" list="ejercicios"`).FindStringSubmatch(body)[1], "Sentadilla trasera con barra")
		_, list := e.planSaved("ana", form)
		if got := list[0].Items[0].Key; !strings.HasPrefix(got, want) {
			t.Errorf("%s: %s", choice, got)
		}
	}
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

// Los kilos nuevos de una revisión a media semana se usan, suban o bajen y parta o no el fichero el
// tramo: desde esta semana o, lo que ya se ha hecho en ella, desde la que viene. La vista previa lo dice.
func TestImportNewLoads(t *testing.T) {
	const held = "Lo que ya has hecho esta semana sigue igual hasta el domingo: "
	doc := func(from int, bench, squat float64) string {
		goals := func(kg float64) []string {
			if from > 1 {
				return []string{fmt.Sprintf(`1,%d,"kg":40`, from-1), fmt.Sprintf(`%d,8,"kg":%v`, from, kg)}
			}
			return []string{fmt.Sprintf(`1,8,"kg":%v`, kg)}
		}
		return planDoc(planSes("A", planEx("Press de banca", goals(bench)...)), planSes("B", planEx("Sentadilla", goals(squat)...)))
	}
	for name, c := range map[string]struct {
		rev          string
		bench, squat string
		week         int // la última que pide lo de antes en press
	}{
		"suben, tramo partido": {doc(3, 50, 60), "50 kg", "60 kg", 3},
		"suben, tramo entero":  {doc(1, 50, 60), "50 kg", "60 kg", 3},
		"bajan, tramo partido": {doc(3, 30, 25), "30 kg", "25 kg", 3},
		"bajan, tramo entero":  {doc(1, 30, 25), "30 kg", "25 kg", 3},
		"desde la que viene":   {doc(4, 30, 60), "30 kg", "60 kg", 3},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWebEnv(t)
			e.at("2026-11-02")
			e.importPlan("ana", doc(1, 40, 40))
			for _, day := range []string{"2026-11-02", "2026-11-09", "2026-11-16"} {
				e.did("ana", day, "Press de banca 3x8 40kg")
				if day != "2026-11-16" {
					e.did("ana", apptest.Day(day).AddDate(0, 0, 2).Format(time.DateOnly), "Sentadilla 3x8 40kg")
				}
			}
			e.at("2026-11-18") // miércoles de la tercera: A, hecha; B, no
			body, list := e.importPlan("ana", c.rev)
			next := strings.Contains(name, "viene")
			if strings.Contains(body, held+"A.") == next || strings.Contains(body, "A y B") {
				t.Error("no dice qué sigue igual")
			}
			a, b := list[0].Items[0], list[1].Items[0]
			if *a.goalAt(1).Kg != 40 || *a.goalAt(c.week).Kg != 40 || *a.goalAt(c.week + 1).Kg == 40 || *b.goalAt(2).Kg != 40 || (*b.goalAt(3).Kg == 40) != next {
				t.Errorf("%+v\n%+v", a.Goals, b.Goals)
			}
			if g := e.today("ana").Routines[1].Items[0].Goal; strings.Contains(g, c.squat) == next {
				t.Error("sentadilla, hoy:", g)
			}
			body, _ = e.importPlan("ana", c.rev)
			wants(t, body, "Nada: es igual que el que tienes")
			e.at("2026-11-23")
			d := e.today("ana")
			if g := d.Routines[0].Items[0].Goal; !strings.Contains(g, c.bench) {
				t.Error("press, el lunes:", g)
			}
			if g := d.Routines[1].Items[0].Goal; !strings.Contains(g, c.squat) {
				t.Error("sentadilla, el lunes:", g)
			}
			body, _ = e.importPlan("ana", c.rev)
			wants(t, body, "Nada: es igual que el que tienes")
		})
	}
}

// Si los kilos nuevos se quedan por debajo de lo que levanta y no son una bajada, la vista previa lo dice.
func TestImportSaysYouKeepYours(t *testing.T) {
	const press, help = "Press de banca con barra: llevas 80 kg y el plan pone %s; sigues con 80.", "llevas 15 kg de ayuda y el plan pone 25; sigues con 15."
	doc := func(goals ...string) string { return planDoc(planSes("A", planEx("Press de banca", goals...))) }
	for name, c := range map[string]struct {
		rev  string
		says string // lo que pone el plan
		goal string // el lunes
	}{
		"sube sin llegar":          {doc(`1,8,"kg":72.5`), "72,5", "80 kg"},
		"desde la que viene":       {doc(`1,3,"kg":70`, `4,8,"kg":72.5`), "72,5", "80 kg"},
		"es una bajada":            {doc(`1,8,"kg":60`), "", "60 kg"},
		"sube y luego baja":        {doc(`1,3,"kg":75`, `4,8,"kg":72.5`), "75", "72,5 kg"},
		"pide más que lo que hace": {doc(`1,8,"kg":85`), "", "85 kg"},
		"solo cambia una nota":     {strings.Replace(doc(`1,8,"kg":70`), `"objetivos"`, `"nota":"codos","objetivos"`, 1), "", "80 kg"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWebEnv(t)
			e.at("2026-11-02")
			e.importPlan("ana", doc(`1,8,"kg":70`))
			e.did("ana", "2026-11-09", "Press de banca 3x8 80kg")
			e.at("2026-11-16")
			body, _ := e.importPlan("ana", c.rev)
			if strings.Contains(body, fmt.Sprintf(press, c.says)) != (c.says != "") || strings.Count(body, "sigues con") > 1 || c.says == "" && strings.Contains(body, "sigues con") || strings.Contains(body, "Nada: es igual") {
				t.Error("en la vista previa no dice lo que toca")
			}
			if again, _ := e.importPlan("ana", c.rev); !strings.Contains(again, "Nada: es igual") || strings.Contains(again, "sigues con") {
				t.Error("al repetirlo no cambia nada")
			}
			e.at("2026-11-23")
			if g := e.today("ana").Routines[0].Items[0].Goal; !strings.Contains(g, c.goal) {
				t.Error("el lunes:", g)
			}
		})
	}
	// Con ayuda es al revés, y en dos sesiones se dice una vez.
	two := func(kg int) string {
		x := planEx("Dominadas asistidas", fmt.Sprintf(`1,8,"kg":%d`, kg))
		return planDoc(planSes("A", x), planSes("B", x))
	}
	e := newWebEnv(t)
	e.at("2026-11-02")
	e.importPlan("ana", two(30))
	e.did("ana", "2026-11-09", "Dominadas asistidas 3x8 15kg")
	e.did("ana", "2026-11-10", "Dominadas asistidas 3x8 15kg")
	e.at("2026-11-16")
	if body, _ := e.importPlan("ana", two(25)); strings.Count(body, help) != 1 {
		t.Error("con ayuda:", strings.Count(body, help))
	}
}

// Un ejercicio suelto hecho esta semana también espera, aunque su sesión no se diera por hecha.
func TestImportNewLoadsLoose(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-02")
	doc := func(kg int) string {
		with := func(name string) string { return planEx(name, fmt.Sprintf(`1,8,"kg":%d`, kg)) }
		return planDoc(planSes("A", with("Press de banca"), with("Lat machine"), with("Face pull")))
	}
	e.importPlan("ana", doc(40))
	e.did("ana", "2026-11-09", "Press de banca 3x8 40kg")
	e.at("2026-11-11")
	body, list := e.importPlan("ana", doc(50))
	wants(t, body, "sigue igual hasta el domingo: Press de banca con barra.")
	if its := list[0].Items; *its[0].goalAt(2).Kg != 40 || *its[0].goalAt(3).Kg != 50 || *its[1].goalAt(1).Kg != 40 || *its[1].goalAt(2).Kg != 50 {
		t.Errorf("%+v", its)
	}
	e.at("2026-11-16")
	if g := e.today("ana").Routines[0].Items[0].Goal; !strings.Contains(g, "50 kg") {
		t.Error(g)
	}
}

// Una sesión hecha esta semana lo sigue estando aunque la revisión le cambie casi todo.
func TestImportKeepsDoneSession(t *testing.T) {
	const held = "Lo que ya has hecho esta semana sigue igual hasta el domingo: B."
	all := func(names ...string) (out []string) {
		for _, n := range names {
			out = append(out, planEx(n, "1,8"))
		}
		return out
	}
	old := all("Sentadilla", "Peso muerto", "Hip thrust", "Face pull", "Curl con barra", "Plancha")
	alt := all("Prensa de piernas", "Peso muerto rumano", "Lat machine", "Dumbbell row", "Elevaciones laterales", "Dead bug")
	a, c := planSes("A", all("Press de banca")...), planSes("C", all("Dominadas")...)
	doc := func(b []string) string { return planDoc(a, planSes("B", b...), c) }
	for n := 3; n <= 6; n++ {
		t.Run(fmt.Sprint(n, " de 6"), func(t *testing.T) {
			e := newWebEnv(t)
			e.at("2026-11-02")
			e.importPlan("ana", doc(old))
			e.did("ana", "2026-11-09", "Press de banca 3x8 40kg")
			e.did("ana", "2026-11-10", "Sentadilla 3x8 40kg\nPeso muerto 3x8 40kg\nHip thrust 3x8 40kg\nFace pull 3x8 20kg\nCurl con barra 3x8 20kg") // le faltó una
			e.at("2026-11-11")
			const want = "C A B C A B C"
			if got := weekNames(e.today("ana")); got != want {
				t.Fatal(got)
			}
			rev := doc(append(slices.Clone(alt[:n]), old[n:]...))
			body, _ := e.importPlan("ana", rev)
			wants(t, body, held, "B: entra ")
			if got := weekNames(e.today("ana")); got != want {
				t.Error("vuelve a tocar:", got)
			}
			if b := e.today("ana").Routines[1]; len(b.Items) != 6 {
				t.Errorf("esta semana lleva %d", len(b.Items))
			}
			body, _ = e.importPlan("ana", rev)
			wants(t, body, "Nada: es igual que el que tienes", held)
			e.at("2026-11-16")
			if d := e.today("ana"); weekNames(d) != want || len(d.Routines[1].Items) != 6 || d.Routines[1].Items[0].Name != "Prensa de piernas" {
				t.Errorf("el lunes: %s %+v", weekNames(d), d.Routines[1].Items)
			}
			body, _ = e.importPlan("ana", rev)
			if wants(t, body, "Nada: es igual que el que tienes"); strings.Contains(body, "sigue igual hasta") {
				t.Error("no se ha hecho nada esta semana")
			}
		})
	}
	// Acortado antes de esta semana, se guarda igual.
	short := newWebEnv(t)
	short.at("2026-11-02")
	short.importPlan("ana", doc(old))
	short.did("ana", "2026-11-16", "Press de banca 3x8 40kg")
	short.at("2026-11-18")
	if p, _ := short.planSaved("ana", url.Values{"texto": {strings.NewReplacer(`"semanas":8`, `"semanas":2`, `[1,8]`, `[1,2]`).Replace(doc(old))}}); p.Weeks != 2 {
		t.Error(p.Weeks)
	}
	// En la última semana lo nuevo ya no llega a tocar: ni se guarda ni se dice que entra.
	e := newWebEnv(t)
	e.at("2026-11-02")
	e.importPlan("ana", doc(old))
	e.did("ana", "2026-12-22", "Sentadilla 3x8 40kg\nPeso muerto 3x8 40kg\nHip thrust 3x8 40kg")
	e.at("2026-12-23")
	body, list := e.importPlan("ana", doc(append(slices.Clone(alt[:1]), old[1:]...)))
	if wants(t, body, held, "Nada: es igual que el que tienes"); len(list[1].Items) != 6 || strings.Contains(body, "<strong>Prensa") || strings.Contains(body, "entra ") {
		t.Errorf("%+v", list[1].Items)
	}
	// Acabado, manda el fichero: se sigue con lo último que pide.
	e.at("2026-12-30")
	body, list = e.importPlan("ana", doc(append(slices.Clone(alt[:1]), old[1:]...)))
	if wants(t, body, "B: entra Prensa de piernas; sale "); strings.Contains(body, "se quedan como estaban") || list[1].Items[0].goalAt(8) == nil {
		t.Errorf("%+v", list[1].Items)
	}
	// Y alargado, las semanas de después del final son del fichero.
	_, list = e.importPlan("ana", strings.NewReplacer(`"semanas":8`, `"semanas":12`, `[1,8]`, `[1,12]`).Replace(doc(old)))
	if it := list[1].Items[1]; it.goalAt(9) == nil || it.goalAt(12) == nil {
		t.Errorf("%+v", it.Goals)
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

// Un cambio desde más adelante deja como está todo lo anterior, también la semana en curso.
func TestImportFromLaterWeek(t *testing.T) {
	plans := func(goals string) string {
		return planDoc(planSes("A", planEx("Press de banca", goals)), planSes("B", planEx("Sentadilla", goals)), planSes("C", planEx("Peso muerto", goals)))
	}
	const text = "# Revisado\n# Desde la semana 3\n## A\nPress de banca: 3×8–10\n## B\nSentadilla: 3×8–10\n## C\nPeso muerto: 3×8–10"
	for name, c := range map[string]struct{ rev, kept string }{
		"desde la que viene": {plans("3,8"), "Hasta la semana 2, se queda como estaba."},
		"en texto":           {text, "Hasta la semana 2, se queda como estaba."},
		"desde la cuarta":    {plans("4,8"), "Hasta la semana 3, se queda como estaba."},
		"desde esta":         {plans("2,8"), "Las semanas ya hechas se quedan como estaban."},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWebEnv(t)
			e.at("2026-11-02")
			_, list := e.importPlan("ana", plans("1,8"))
			e.did("ana", "2026-11-02", "Press de banca 3x8 40kg")
			e.did("ana", "2026-11-04", "Sentadilla 3x8 60kg")
			e.did("ana", "2026-11-06", "Peso muerto 3x8 80kg")
			e.did("ana", "2026-11-10", "Press de banca 3x8 40kg")
			e.at("2026-11-11")
			if got := weekNames(e.today("ana")); got != "B C A B C A B" {
				t.Fatal(got)
			}
			body := e.planUpload("ana", c.rev, "", list[0].Plan)
			wants(t, body, c.kept, "Nada: es igual que el que tienes")
			e.planSaved("ana", formOfPlan(body, c.rev))
			if got := weekNames(e.today("ana")); got != "B C A B C A B" {
				t.Error("esta semana:", got)
			}
			e.at("2026-11-16")
			if got := weekNames(e.today("ana")); got != "B C A B C A B" {
				t.Error("el lunes:", got)
			}
		})
	}
	// Una descarga en curso sigue siéndolo.
	e := newWebEnv(t)
	e.at("2026-11-02")
	e.importPlan("ana", planDoc(planSes("A", planEx("Press de banca", "1,1", `2,2,"carga_pct":60`, "3,8"))))
	e.did("ana", "2026-11-02", "Press de banca 3x8 100kg")
	e.did("ana", "2026-11-09", "Press de banca 3x8 60kg")
	e.at("2026-11-13")
	e.importPlan("ana", planDoc(planSes("A", planEx("Press de banca", "3,8"))))
	e.at("2026-11-16")
	if g := e.today("ana").Routines[0].Items[0].Goal; !strings.Contains(g, "100 kg") {
		t.Error(g)
	}
}

// Las sesiones que una revisión quita o renombra siguen hasta que empieza, y luego no se ven.
func TestImportKeepsLeftSessions(t *testing.T) {
	const same = "Nada: es igual que el que tienes"
	ses := func(name, ex, goals, days string) string {
		return strings.Replace(planSes(name, planEx(ex, goals)), `{`, `{`+days, 1)
	}
	abc := func(a, b, c string) string {
		return planDoc(ses("A", "Press de banca", "1,8", a), ses("B", "Sentadilla", "1,8", b), ses("C", "Peso muerto", "1,8", c))
	}
	const text = "# Revisado\n# Desde la semana 3: Fuerza\n## Torso\nPress de banca: 3×8–10\n## Pierna\nSentadilla: 3×8–10\n## Tirón\nPeso muerto: 3×8–10"
	a, b := planSes("A", planEx("Press de banca", "3,8")), planSes("B", planEx("Sentadilla", "3,8"), planEx("Peso muerto", "3,8"))
	a8, c8 := planSes("A", planEx("Press de banca", "3,8")), planSes("C", planEx("Peso muerto", "3,8"))
	days := abc(`"dias":[1],`, `"dias":[3],`, `"dias":[5],`)
	for name, c := range map[string]struct {
		plan, rev  string
		onlyA      bool // en la semana 2 solo se ha hecho A
		says       string
		week, next string
		names      string
	}{
		"quita la última":   {abc("", "", ""), planDoc(a, b), false, "Se quita la sesión C.", "C A B C A B A", "A B A B A B A", "A B"},
		"quita la de medio": {abc("", "", ""), planDoc(a8, c8), true, "Se quita la sesión B.", "B C A B C A C", "C A C A C A C", "A C"},
		"las renombra":      {abc("", "", ""), text, false, "Sesión nueva: Torso.", "C A B C A", "Torso Pierna Tirón Torso Pierna Tirón Torso", "Torso Pierna Tirón"},
		"y tenían días":     {days, text, false, "Sesión nueva: Torso.", "C - A - -", "Torso Pierna Tirón Torso Pierna Tirón Torso", "Torso Pierna Tirón"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWebEnv(t)
			e.at("2026-11-02")
			_, list := e.importPlan("ana", c.plan)
			e.did("ana", "2026-11-02", "Press de banca 3x8 40kg")
			e.did("ana", "2026-11-04", "Sentadilla 3x8 60kg")
			e.did("ana", "2026-11-06", "Peso muerto 3x8 80kg")
			e.did("ana", "2026-11-09", "Press de banca 3x8 40kg")
			if !c.onlyA {
				e.did("ana", "2026-11-10", "Sentadilla 3x8 60kg")
			}
			e.at("2026-11-11")
			again := func(when, text string) {
				t.Helper()
				body := e.planUpload("ana", text, "", list[0].Plan)
				wants(t, body, same)
				_, now := e.planSaved("ana", formOfPlan(body, text))
				for _, r := range now {
					if n := len(r.Items); n == 0 {
						t.Error(when, r.Name, "se queda sin nada")
					}
				}
			}
			out := func() string {
				t.Helper()
				p, _ := e.svc.store.activePlan(t.Context(), "ana")
				all, _ := e.svc.store.routines(t.Context(), "ana")
				out, err := exportPlan(*p, all, nil)
				if err != nil {
					t.Fatal(err)
				}
				return string(out)
			}
			body := e.planUpload("ana", c.rev, "", list[0].Plan)
			wants(t, body, c.says, "Hasta la semana 2, se queda como estaba.")
			e.planSaved("ana", formOfPlan(body, c.rev))
			check := func(when, want string) {
				t.Helper()
				// las de otra semana van sin nombre: esta no tocan
				if got := strings.TrimSpace(weekNames(e.today("ana"))); got != want {
					t.Errorf("%s: %s", when, got)
				}
			}
			check("esta semana", c.week)
			again("la misma", c.rev)
			again("la que da la app", out())
			check("otra vez", c.week)
			if c.onlyA {
				e.did("ana", "2026-11-11", "Sentadilla 3x8 60kg")
			} else {
				e.did("ana", "2026-11-11", "Peso muerto 3x8 80kg")
			}
			for _, day := range []string{"2026-11-16", "2027-01-04"} { // la siguiente y con el plan acabado
				e.at(day)
				if day == "2026-11-16" {
					check("el lunes", c.next)
				}
				var got []string
				for _, r := range e.today("ana").Routines {
					got = append(got, r.Name)
				}
				if s := strings.Join(got, " "); s != c.names {
					t.Errorf("%s: today.get da %s", day, s)
				}
				if _, page := e.get("/rutinas", "ana"); strings.Count(page, `Sin día fijo`)+strings.Count(page, "esta semana") != len(strings.Fields(c.names)) || strings.Contains(page, "esta semana no toca") {
					t.Error(day, "salen de más en Rutinas")
				}
				var mcp struct {
					Rutinas []struct{ Nombre string } `json:"rutinas"`
				}
				if msg := apptest.Call(t, apptest.Session(t, e.env.MCP, "ana"), "entreno_rutinas", nil, &mcp); msg != "" || len(mcp.Rutinas) != len(strings.Fields(c.names)) {
					t.Error(day, msg, mcp)
				}
				pr, err := e.svc.program(t.Context(), "ana", e.svc.now())
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range agendaRoutines(pr, e.svc.now()) {
					if !slices.Contains(strings.Fields(c.names), r.Name) {
						t.Error(day, "va a la agenda", r.Name)
					}
				}
				if n := strings.Count(out(), `"id":`); n != len(strings.Fields(c.names))+1 {
					t.Error(day, n, "ids al sacarlo")
				}
				again(day, c.rev)
			}
		})
	}
}

// Una sesión que vuelve es nueva, y deja de estar apartada.
func TestImportLeftSessionComesBack(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-02")
	a, b := planSes("A", planEx("Press de banca", "1,8")), planSes("B", planEx("Sentadilla", "1,8"))
	e.importPlan("ana", planDoc(a, b))
	e.at("2026-11-11")
	_, list := e.importPlan("ana", planDoc(planSes("A", planEx("Press de banca", "3,8"))))
	if len(list) != 2 || !list[1].Left || list[1].Items[0].goalAt(2) == nil || list[1].Items[0].goalAt(3) != nil {
		t.Fatalf("%+v", list)
	}
	body, list := e.importPlan("ana", planDoc(a, b))
	wants(t, body, "Sesión nueva: B.")
	if len(list) != 2 || list[1].Left || list[1].Items[0].goalAt(8) == nil {
		t.Fatalf("%+v", list)
	}
}

// Si no caben todas, se dice cuáles dejan de tocar ya.
func TestImportLeftSessionsLimit(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-02")
	many := func(prefix, goals string) string {
		var list []string
		for i := range 8 {
			list = append(list, planSes(fmt.Sprint(prefix, i), planEx("Press de banca", goals)))
		}
		return planDoc(list...)
	}
	e.importPlan("ana", many("v", "1,8"))
	e.at("2026-11-11")
	body, list := e.importPlan("ana", many("n", "3,8"))
	wants(t, body, "Un plan lleva 14 sesiones como mucho: ya no tocan v6 y v7.")
	if len(list) != maxPlanSessions || strings.Contains(body, "se queda como estaba") {
		t.Error(len(list))
	}
}

// Las fases de las semanas que se quedan, también.
func TestImportKeepsPastPhases(t *testing.T) {
	const same = "Nada: es igual que el que tienes"
	plan := func(weeks string) string { return "# Revisado\n" + weeks + "\n## A\nPress de banca: 3×8–10" }
	both := "# Revisado\n# Semanas 1 y 2: Vuelta\n## A\nPress de banca: 3×8–10\n# Semanas 3 a 8: Fuerza\n## A\nPress de banca: 3×8–10"
	for name, c := range map[string]struct {
		rev  string
		want []planPhase
		says string
	}{
		"otra desde la que viene": {plan("# Semanas 3 a 8: Fuerza nueva"), []planPhase{{"Vuelta", [2]int{1, 2}}, {"Fuerza nueva", [2]int{3, 8}}}, "Cambian las fases."},
		"más adelante":            {plan("# Semanas 5 a 8: Pico"), []planPhase{{"Vuelta", [2]int{1, 2}}, {"Fuerza", [2]int{3, 4}}, {"Pico", [2]int{5, 8}}}, "Cambian las fases."},
		"la misma":                {plan("# Semanas 5 a 8: Fuerza"), []planPhase{{"Vuelta", [2]int{1, 2}}, {"Fuerza", [2]int{3, 8}}}, same},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWebEnv(t)
			e.at("2026-11-02")
			_, list := e.importPlan("ana", both)
			e.at("2026-11-11")
			for _, says := range []string{c.says, same} {
				body := e.planUpload("ana", c.rev, "", list[0].Plan)
				wants(t, body, says)
				if p, _ := e.planSaved("ana", formOfPlan(body, c.rev)); !slices.Equal(p.Phases, c.want) {
					t.Errorf("%+v", p.Phases)
				}
			}
			if p := e.today("ana").Plan; p.Phase != "Vuelta" {
				t.Errorf("%+v", p)
			}
		})
	}
}

// Un hueco puesto a propósito en el fichero se respeta.
func TestImportKeepsGap(t *testing.T) {
	e := newWebEnv(t)
	e.at("2026-11-02")
	e.importPlan("ana", planDoc(planSes("A", planEx("Press de banca", "1,8"))))
	e.at("2026-11-11")
	_, list := e.importPlan("ana", planDoc(planSes("A", planEx("Press de banca", "1,1", "3,8"))))
	if it := list[0].Items[0]; it.goalAt(1) == nil || it.goalAt(2) != nil || it.goalAt(3) == nil {
		t.Errorf("%+v", it.Goals)
	}
}

// Lo que pide lo mismo no sale como cambiado, venga en los tramos que venga.
func TestImportSameGoalsOtherSpans(t *testing.T) {
	const same = "Nada: es igual que el que tienes"
	e := newWebEnv(t)
	e.at("2026-11-02")
	doc := func(goals ...string) string {
		return planDoc(planSes("A", planEx("Press de banca", goals...), planEx("Sentadilla", goals...)))
	}
	e.importPlan("ana", doc(`1,8,"kg":60,"rir":2`))
	for day, goals := range map[string]string{"2026-11-09": `2,8,"kg":60,"rir":2`, "2026-11-16": `3,8,"kg":60,"rir":2`} {
		e.at(day)
		body, list := e.importPlan("ana", doc(goals))
		wants(t, body, same)
		if g := list[0].Items[0].Goals; len(g) != 1 || g[0].Weeks != [2]int{1, 8} {
			t.Errorf("%+v", g)
		}
	}
	// Lo que sí cambia se dice, y solo eso.
	body := e.planUpload("ana", planDoc(planSes("A", planEx("Press de banca", `3,8,"kg":65,"rir":2`), planEx("Sentadilla", `3,8,"kg":60,"rir":2`))), "", "")
	wants(t, body, "A: cambia Press de banca con barra.")
	// Dos tramos iguales en el fichero, traídos otra vez.
	two := doc("1,1", "2,8")
	e.importPlan("ana", two)
	body, list := e.importPlan("ana", two)
	wants(t, body, same)
	// Uno añadido a mano, sin semanas, sacado y vuelto a traer.
	r := list[0]
	r.Items = append(r.Items, routineItem{Key: "crunch", Sets: 3, Min: 10, Max: 15, RIR: 2})
	if _, err := e.svc.store.saveRoutine(t.Context(), "ana", r); err != nil {
		t.Fatal(err)
	}
	p, _ := e.svc.store.activePlan(t.Context(), "ana")
	out, err := exportPlan(*p, []routine{r}, nil)
	if err != nil {
		t.Fatal(err)
	}
	wants(t, e.planUpload("ana", string(out), "", ""), same)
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
	e.importPlan("ana", session(names(0, 15), "1,1", `2,2,"rir":3`, "3,3", `4,20,"rir":3`))
	e.at("2026-11-23")
	var late []string // todos distintos del de al lado: no se juntan
	for w := 10; w <= 20; w++ {
		late = append(late, fmt.Sprintf(`%d,%d,"rir":%d`, w, w, w%2))
	}
	_, list := e.importPlan("ana", session(names(5, 15), late...))
	if n := len(list[0].Items); n != 20 {
		t.Error(n, "ejercicios")
	}
	if it := list[0].Items[0]; len(it.Goals) != maxGoals || it.goalAt(4) == nil || it.goalAt(9) == nil || it.goalAt(3) != nil {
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
		"Fondos: 3×8 · con 5 kg por mano menos que ayer":   {0, "con 5 kg por mano menos que ayer"},
		"Zancadas: 3×8 · con 20 kg por mano":               {20, ""},
		"Zancadas: 3×8 · con 20 kg por lado":               {20, ""},
		"Zancadas: 3×8 · con 20 kg en cada mano":           {20, ""},
		"Zancadas: 3×8 · con 20 kg en total":               {20, ""},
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
		if hand := strings.Contains(line, "con 20") && !strings.Contains(line, "total"); hand != (it.hand == loadHand) {
			t.Errorf("%s: %q", line, it.hand)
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
