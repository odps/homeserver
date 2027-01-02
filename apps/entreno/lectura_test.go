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
	if p := parseLine("20 min de calentamiento", nm); len(p.Ex.Sets) > 0 && p.Kind == lineExercise {
		t.Errorf("calentar no es una serie: %+v", p)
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
