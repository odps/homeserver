package entreno

import (
	"strings"
	"testing"
)

// Lo que se entiende de una línea con el reconocimiento de verdad.
func TestReadLine(t *testing.T) {
	nm := newMatcher(nil)
	for line, want := range map[string]string{
		// Sin unidad, lo que mida el ejercicio; con ella, lo escrito.
		"Farmer carry 2x30 22kg":         "farmer_carry[Farmer carry] 2×30 m · 22 kg por lado",
		"Farmer carry 2x30s 22kg":        "farmer_carry[Farmer carry] 2×30 s · 22 kg por lado",
		"Farmer carry 2x30 reps 22kg":    "farmer_carry[Farmer carry] 2×30 · 22 kg por lado",
		"Plancha 3x40":                   "plank[Plancha] 3×40 s",
		"Plancha 3x1min rir 2":           "plank[Plancha] 3×60 s · RIR 2",
		"3x40 plancha":                   "plank[plancha] 3×40 s",
		"Press banca 3x12 repeticiones":  "bench_press[Press banca] 3×12",
		"Press banca 3x12 reps 60kg":     "bench_press[Press banca] 3×12 · 60 kg",
		"Plancha 3x40 por lado":          "plank[Plancha] 3×40 s",
		"Zancadas 3x10 por pierna 12 kg": "walking_lunge[Zancadas] 3×10 · 12 kg por lado",
		// El objetivo de la app, pegado tal cual; de un rango, lo de abajo.
		"Press banca 4×6–10 · 20 kg por mano · RIR 2":          "bench_press[Press banca] 4×6 · 20 kg por lado · RIR 2",
		"Press banca: 4x6-10 · 20 kg · RIR 1–2":                "bench_press[Press banca] 4×6 · 20 kg · RIR 1",
		"Plancha — 3×30–45 s; RIR 2":                           "plank[Plancha] 3×30 s · RIR 2",
		"Farmer carry · 3×20–40 m · 24 kg":                     "farmer_carry[Farmer carry] 3×20 m · 24 kg por lado",
		"Press banca 1×8 · 60 kg · RIR 2 + 1×6 · 60 kg; codos": "bench_press[Press banca] 1×8 · 60 kg · RIR 2 + 1×6 · 60 kg · RIR 2 | codos",
		"Press banca · 3x8 · 60kg · lento; con pausa | bien":   "bench_press[Press banca] 3×8 · 60 kg | lento, con pausa, bien",
		"Press banca 3x10-8-6 60kg":                            "bench_press[Press banca] 3×10 · 60 kg | 8-6",
		"Press banca 3x8-10kg":                                 "bench_press[Press banca] 3×8 · 10 kg",
		// Lo de después del nombre, si dice otro ejercicio, es del nombre.
		"3x10 20kg press banca fraccionado":              "bench_press[press banca] 3×10 · 20 kg | fraccionado",
		"3x10 20kg puente de glúteo con pausa, despacio": "[puente de glúteo con pausa] 3×10 · 20 kg | despacio",
		"3x10 20kg sentadila":                            "back_squat[sentadila] 3×10 · 20 kg",
		"Rotación interna hombro mancuerna 3x12 5kg":     "[Rotación interna hombro mancuerna] 3×12 · 5 kg",
		// Aproximación: las de antes de la marca.
		"Press banca 2x8 40kg aprox":                      "bench_press[Press banca] 2×8 · 40 kg · aproximación",
		"Press banca 1x8 40kg (aproximación)":             "bench_press[Press banca] 1×8 · 40 kg · aproximación",
		"Press banca 1x8 40kg calentamiento, 3x5 70kg":    "bench_press[Press banca] 1×8 · 40 kg · aproximación + 3×5 · 70 kg",
		"Press banca 2x8 series de aproximación":          "bench_press[Press banca] 2×8 · aproximación",
		"Press banca 1×8 · 40 kg · RIR 4 · aproximación":  "bench_press[Press banca] 1×8 · 40 kg · RIR 4 · aproximación",
		"Plancha 1x20 warm up + 3x40":                     "plank[Plancha] 1×20 s · aproximación + 3×40 s",
		"Press banca 3x8 60kg sin calentamiento":          "bench_press[Press banca] 3×8 · 60 kg | sin calentamiento",
		"Press banca 3x8 aprox 60kg":                      "bench_press[Press banca] 3×8 · 60 kg | aprox",
		"Press banca 3x8 60kg rir 2 aprox":                "bench_press[Press banca] 3×8 · 60 kg · RIR 2 | aprox",
		"Press banca 3x8 60kg tras un buen calentamiento": "bench_press[Press banca] 3×8 · 60 kg | tras un buen calentamiento",
		// Si va aparte, la marca es de las de detrás o una nota; las de trabajo siguen contando.
		"Squat 3x5 70kg, calentamiento en cinta":            "back_squat[Squat] 3×5 · 70 kg | calentamiento en cinta",
		"Squat 3x5 70kg calentamiento en cinta":             "back_squat[Squat] 3×5 · 70 kg | calentamiento en cinta",
		"Squat 3x5 70kg (+ calentamiento)":                  "back_squat[Squat] 3×5 · 70 kg | (+ calentamiento)",
		"Squat 3x5 70kg. Calentamiento: bici 10 min":        "back_squat[Squat] 3×5 · 70 kg | Calentamiento: bici 10 min",
		"Squat 3x5 70kg, calentamiento - bici 10 min":       "back_squat[Squat] 3×5 · 70 kg | calentamiento - bici 10 min",
		"Squat 3x5 70kg calentamiento 10 min":               "back_squat[Squat] 3×5 · 70 kg | calentamiento 10 min",
		"Squat 3x5 70kg, calentamiento con 40kg":            "back_squat[Squat] 3×5 · 70 kg | calentamiento con 40kg",
		"Squat 3x5 70kg, calentamiento hecho, rir 2":        "back_squat[Squat] 3×5 · 70 kg · RIR 2 | calentamiento hecho",
		"Squat 3x5 70kg, 2 series de calentamiento":         "back_squat[Squat] 3×5 · 70 kg | 2 series de calentamiento",
		"Squat 3x5 70kg, warm up on bike":                   "back_squat[Squat] 3×5 · 70 kg | warm up on bike",
		"Squat 3x5 70kg, calentamiento 1x8 40kg":            "back_squat[Squat] 3×5 · 70 kg + 1×8 · 40 kg · aproximación",
		"Squat 3x5 70kg calentamiento 1x8 40kg":             "back_squat[Squat] 3×5 · 70 kg + 1×8 · 40 kg · aproximación",
		"Squat 3x5 70kg + calentamiento 1x8 40kg":           "back_squat[Squat] 3×5 · 70 kg + 1×8 · 40 kg · aproximación",
		"Squat 3x5 70kg (aprox: 1x10 20kg, 2x8 40kg)":       "back_squat[Squat] 3×5 · 70 kg + 1×10 · 20 kg · aproximación + 2×8 · 40 kg · aproximación",
		"Squat 3x5 70kg (warmup 1x10 40kg)":                 "back_squat[Squat] 3×5 · 70 kg + 1×10 · 40 kg · aproximación",
		"Squat 3x5 70kg, 1x12 30kg calentamiento":           "back_squat[Squat] 3×5 · 70 kg + 1×12 · 30 kg · aproximación",
		"Squat 3x5 80kg, 2x10 20kg, 1x8 40kg calentamiento": "back_squat[Squat] 3×5 · 80 kg + 2×10 · 20 kg · aproximación + 1×8 · 40 kg · aproximación",
		"Squat 3x5 70kg, 1x10 aprox":                        "back_squat[Squat] 3×5 · 70 kg + 1×10 · aproximación",
		"Squat 1x8 40kg, 1x5 60kg aprox, 3x5 70kg":          "back_squat[Squat] 1×8 · 40 kg · aproximación + 1×5 · 60 kg · aproximación + 3×5 · 70 kg",
		"Squat 40kg 1x8 aprox, 70kg 3x5":                    "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 70 kg",
		"Squat 1x8 40kg (calentamiento) 3x5 70kg":           "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 70 kg",
		"Squat 1x8 40kg, aprox. 3x5 70kg":                   "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 70 kg",
		"Squat 1x3 90kg aprox, 3x8 80kg":                    "back_squat[Squat] 1×3 · 90 kg · aproximación + 3×8 · 80 kg",
		"Squat 2x8 40kg, aproximación":                      "back_squat[Squat] 2×8 · 40 kg · aproximación",
		"Squat 1x8 40kg aprox fácil rir 5":                  "back_squat[Squat] 1×8 · 40 kg · RIR 5 · aproximación | fácil",
		"Squat 1x8 40kg calentamiento, bici 10 min":         "back_squat[Squat] 1×8 · 40 kg · aproximación | bici 10 min",
		"3x5 70kg squat, calentamiento en cinta":            "back_squat[squat] 3×5 · 70 kg | calentamiento en cinta",
		"Plancha 20s aprox, 40s":                            "plank[Plancha] 1×20 s · aproximación + 1×40 s",
		"Dominadas 3x8, calentamiento 1x5":                  "pull_up[Dominadas] 3×8 + 1×5 · aproximación",
		// Cada grupo, con su carga.
		"Squat 3x5 70kg, 1x12 30kg":    "back_squat[Squat] 3×5 · 70 kg + 1×12 · 30 kg",
		"Squat 70kg 3x5 + 40kg 1x12":   "back_squat[Squat] 3×5 · 70 kg + 1×12 · 40 kg",
		"Squat 3x10 50kg, 3x10 40kg":   "back_squat[Squat] 3×10 · 50 kg + 3×10 · 40 kg",
		"Squat 1x8 3x6 40kg":           "back_squat[Squat] 1×8 · 40 kg + 3×6 · 40 kg",
		"Squat 4x6 50kg 4x6":           "back_squat[Squat] 4×6 · 50 kg",
		"Squat 1x8 1x6 1x4 50/60/70kg": "back_squat[Squat] 1×8 · 50 kg + 1×6 · 60 kg + 1×4 · 70 kg",
		// Detrás del guion, con kilos, es la carga y no un rango.
		"Squat 3x10-20 kg":       "back_squat[Squat] 3×10 · 20 kg",
		"Squat 4x8–60 kg":        "back_squat[Squat] 4×8 · 60 kg",
		"Squat 3x10-45 kg rir 2": "back_squat[Squat] 3×10 · 45 kg · RIR 2",
		"Squat 3x8-10/12 kg":     "back_squat[Squat] 3×8 · 12 kg",
		"Squat 3x10-50kg":        "back_squat[Squat] 3×10 · 50 kg",
		"Squat 3x10-12,5 kg":     "back_squat[Squat] 3×10 · 12,5 kg",
		"Squat 4x6-10 · 20 kg":   "back_squat[Squat] 4×6 · 20 kg",
		"Squat 3x8-12 60kg":      "back_squat[Squat] 3×8 · 60 kg",
		"Squat 3x8-10 12 kg":     "back_squat[Squat] 3×8 · 12 kg",
		"Squat 3x8-12, 20 kg":    "back_squat[Squat] 3×8 · 20 kg",
		// Un paréntesis suelto no es una nota.
		"Squat 3x10 50kg (rir 2)":        "back_squat[Squat] 3×10 · 50 kg · RIR 2",
		"Squat 3x10 50kg (rir 2) lento":  "back_squat[Squat] 3×10 · 50 kg · RIR 2 | lento",
		"Squat 3x10 50kg (rir 2, lento)": "back_squat[Squat] 3×10 · 50 kg · RIR 2 | lento",
		"Squat 3x10 50kg (lento, rir 2)": "back_squat[Squat] 3×10 · 50 kg · RIR 2 | lento",
		"Squat 3x10 50kg (lento)":        "back_squat[Squat] 3×10 · 50 kg | (lento)",
		"Squat 3x10 50kg bien (creo)":    "back_squat[Squat] 3×10 · 50 kg | bien (creo)",
	} {
		p := parseLine(line, nm)
		if got := show(p.Ex); p.Kind != lineExercise || got != want {
			t.Errorf("%q (%d)\n  da     %s\n  quiero %s", line, p.Kind, got, want)
		}
	}
	// Lo que escribe la app se vuelve a leer igual.
	for _, line := range []string{"Press banca 2x8 40kg aprox, 3x5 70kg rir 1", "Plancha 3x40", "Farmer carry 2x30 22kg", "Press banca 5/5/3 x"} {
		p := parseLine(line, nm)
		if p.Kind != lineExercise {
			continue
		}
		if got := summarize(parseLine(p.Ex.Name+" "+summarize(p.Ex), nm).Ex); got != summarize(p.Ex) {
			t.Errorf("%q: %q y luego %q", line, summarize(p.Ex), got)
		}
	}
	for _, line := range []string{"Squat 50x50 calentamiento 10 s", "Squat 0x5 aprox, 3x5", "50x50 aprox 10 min"} { // sin series que marcar
		parseLine(line, nm)
	}
	if p := parseLine("20 min de calentamiento", nm); len(p.Ex.Sets) > 0 && p.Kind == lineExercise {
		t.Errorf("calentar no es una serie: %+v", p)
	}
}

// Con los números delante, lo que se parece a un ejercicio se pregunta; una nota sigue siendo del
// anterior, aunque también se parezca a alguno.
func TestReadNumbersFirst(t *testing.T) {
	m := newMatcher(nil)
	for _, name := range []string{"press hombros", "press plano", "maquina hombro", "máquina de pecho", "jalon cerrado", "curl en polea baja", "fondos con goma",
		"peso muerto una pierna", "sentadilla profunda", "squat with pause", "machine row wide", "press francés barra z"} {
		exs, _ := assemble([]string{"Hip thrust 3x5 70kg", "3x10 20kg " + name + ", lento"}, m)
		if len(exs) != 2 || exs[1].Key != "" || exs[1].Name != name || exs[1].Note != "lento" || len(m.likely([]string{name})) != 1 {
			t.Errorf("%q tenía que preguntarse: %+v", name, exs)
		}
	}
	for _, note := range []string{"agarre ancho", "agarre neutro", "una pierna", "peso corporal", "dolor lumbar", "hombro cargado", "rodilla molesta", "pausa arriba", "duele el codo",
		"máquina rota", "máquina nueva", "extensión completa", "press suave", "con goma", "banco inclinado", "barra z", "espalda recta", "codos pegados", "cada pierna"} {
		exs, _ := assemble([]string{"Hip thrust 3x5 70kg", "3x10 20kg " + note}, m)
		if len(exs) != 1 || len(exs[0].Sets) != 6 || exs[0].Note != note {
			t.Errorf("%q es una nota: %+v", note, exs)
		}
	}
}

// Las series que siguen a un ejercicio se miden como él, también si no se ha reconocido y se dice
// luego cuál es.
func TestReadMore(t *testing.T) {
	m := newMatcher(nil)
	read := func(text string) []string {
		exs, _ := assemble(strings.Split(text, "\n"), m)
		var out []string
		for _, e := range exs {
			out = append(out, show(e))
		}
		return out
	}
	for text, want := range map[string]string{
		"Farmer carry 2x30 20kg\n1x40 24kg":       "farmer_carry[Farmer carry] 2×30 m · 20 kg por lado + 1×40 m · 24 kg por lado",
		"Press banca 3x5 70kg\n1x8 40kg aprox":    "bench_press[Press banca] 3×5 · 70 kg + 1×8 · 40 kg · aproximación",
		"Glorbix 3x8 10kg\nRir glorbix 2":         "[Glorbix] 3×8 · 10 kg · RIR 2",
		"Press banca 3x5 70kg\n1x8 50kg por mano": "bench_press[Press banca] 3×5 · 70 kg por lado + 1×8 · 50 kg por lado",
	} {
		if got := strings.Join(read(text), "\n"); got != want {
			t.Errorf("%q\n  da     %s\n  quiero %s", text, got, want)
		}
	}
	exs, _ := assemble([]string{"Glorbix 2x30", "1x45"}, m)
	exs[0].measure("time")
	exs[0].measure("time") // una vez y no más
	if got := summarize(exs[0]); got != "2×30 s + 1×45 s" {
		t.Errorf("al decir luego cuál es: %s", got)
	}
}
