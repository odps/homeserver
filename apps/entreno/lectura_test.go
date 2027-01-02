package entreno

import (
	"fmt"
	"regexp"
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
		"Squat 3x5 80kg, 2x10 20kg, 1x8 40kg calentamiento": "back_squat[Squat] 3×5 · 80 kg + 2×10 · 20 kg + 1×8 · 40 kg · aproximación",
		"Squat 3x5 70kg, 1x10 aprox":                        "back_squat[Squat] 3×5 · 70 kg + 1×10 · aproximación",
		"Squat 1x8 40kg, 1x5 60kg aprox, 3x5 70kg":          "back_squat[Squat] 1×8 · 40 kg + 1×5 · 60 kg · aproximación + 3×5 · 70 kg",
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
		"Squat 3x5 70kg, 1x3 90kg aprox":                    "back_squat[Squat] 3×5 · 70 kg + 1×3 · 90 kg · aproximación",
		"Squat 3x5 70kg 40kg 1x8 aprox":                     "back_squat[Squat] 3×5 · 70 kg + 1×8 · 40 kg · aproximación",
		"Squat 1x5 40kg aprox, 1x5 60kg aprox":              "back_squat[Squat] 1×5 · 40 kg · aproximación + 1×5 · 60 kg · aproximación",
		"Squat 1x8 40kg, aprox 3x5 70kg":                    "back_squat[Squat] 1×8 · 40 kg + 3×5 · 70 kg | aprox", // no está claro
		"1x8 40kg aprox, squat 3x5 70kg":                    "back_squat[squat] 1×8 · 40 kg · aproximación + 3×5 · 70 kg",
		// Los kilos con los que se calentó, sin sus series, son una nota.
		"Squat calentamiento 40kg, 3x5 70kg":               "back_squat[Squat] 3×5 · 70 kg | calentamiento 40kg",
		"Squat (calentamiento 40kg) 3x5 70kg":              "back_squat[Squat] 3×5 · 70 kg | calentamiento 40kg",
		"Squat warm up 20kg, 3x5 70kg":                     "back_squat[Squat] 3×5 · 70 kg | warm up 20kg",
		"Squat, aprox 40kg, 3x5 70kg rir 2":                "back_squat[Squat] 3×5 · 70 kg · RIR 2 | aprox 40kg",
		"Squat aproximación 40kg, 3x5 70kg":                "back_squat[Squat] 3×5 · 70 kg | aproximación 40kg",
		"Peso muerto aprox 60kg 100kg, 1x5 140kg":          "deadlift[Peso muerto] 1×5 · 140 kg | aprox 60kg 100kg",
		"Press banca (calentamiento 20kg x 10) 3x5 70kg":   "bench_press[Press banca] 3×5 · 70 kg | calentamiento 20kg x 10",
		"Squat aprox 40kg, 60kg, 3x5 80kg":                 "back_squat[Squat] 3×5 · 80 kg | aprox 40kg, 60kg",
		"Squat calentamiento 40kg, 70kg 3x5":               "back_squat[Squat] 3×5 · 70 kg | calentamiento 40kg",
		"Squat calentamiento 40kg 1x8, 3x5 70kg":           "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 70 kg",
		"Squat 3x5 70kg (40kg calentamiento)":              "back_squat[Squat] 3×5 · 70 kg | 40kg calentamiento",
		"Squat 3x5 70kg, 20kg calentamiento":               "back_squat[Squat] 3×5 · 70 kg | 20kg calentamiento",
		"Squat 3x5 70kg, 40kg de calentamiento":            "back_squat[Squat] 3×5 · 70 kg | 40kg de calentamiento",
		"Squat 3x5 70kg, barra 20kg de calentamiento":      "back_squat[Squat] 3×5 · 70 kg | barra 20kg de calentamiento",
		"Squat 3x5 70kg (40kg y 50kg de calentamiento)":    "back_squat[Squat] 3×5 · 70 kg | 40kg y 50kg de calentamiento",
		"Squat 3x5 70kg, 40kg x 8 calentamiento":           "back_squat[Squat] 3×5 · 70 kg | 40kg x 8 calentamiento",
		"Squat 3x5, 70kg, 40kg calentamiento":              "back_squat[Squat] 3×5 · 70 kg | 40kg calentamiento",
		"Squat 3x5 70kg (40kg calentamiento) rir 0":        "back_squat[Squat] 3×5 · 70 kg · RIR 0 | 40kg calentamiento",
		"Squat 3x5 70kg (40kg calentamiento, rir 5) rir 0": "back_squat[Squat] 3×5 · 70 kg · RIR 0 | 40kg calentamiento, rir 5",
		"Squat 60kg (40kg calentamiento)":                  "back_squat[Squat] 60 kg | 40kg calentamiento",
		"Squat 3x5, 70kg aprox":                            "back_squat[Squat] 3×5 · 70 kg | aprox", // unos 70
		"Squat 3x5 a 70kg aprox":                           "back_squat[Squat] 3×5 · 70 kg | aprox",
		// Y con lo que se calentó, o si no está pegada, también.
		"Squat calentamiento, 3x5 70kg":        "back_squat[Squat] 3×5 · 70 kg | calentamiento",
		"Squat (calentamiento) 3x5 70kg":       "back_squat[Squat] 3×5 · 70 kg | calentamiento",
		"Squat 3x5 70kg, calentamiento, rir 0": "back_squat[Squat] 3×5 · 70 kg · RIR 0 | calentamiento",
		"Squat 60kg descanso 90s aprox":        "back_squat[Squat] 1×90 s · 60 kg | descanso, aprox",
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
		// Lo que no es de la serie (el descanso, el tempo, cuánto se calentó) no la acaba, y el
		// esfuerzo también puede ser aproximado.
		"Squat 3x5 70kg, 10 min de calentamiento":   "back_squat[Squat] 3×5 · 70 kg | 10 min de calentamiento",
		"Squat 3x5 70kg (10 min calentamiento)":     "back_squat[Squat] 3×5 · 70 kg | (10 min calentamiento)",
		"Squat 3x5 70kg + 10 min de calentamiento":  "back_squat[Squat] 3×5 · 70 kg | 10 min de calentamiento",
		"Squat 3x5 70kg, 5 min warm up":             "back_squat[Squat] 3×5 · 70 kg | 5 min warm up",
		"Squat 3x5 70kg, bici 10 min calentamiento": "back_squat[Squat] 3×5 · 70 kg | bici 10 min calentamiento",
		"Squat 3x5 70kg descanso 2 min aprox":       "back_squat[Squat] 3×5 · 70 kg | descanso 2 min aprox",
		"Squat 3x5 70kg rir 1, descanso 90s aprox":  "back_squat[Squat] 3×5 · 70 kg · RIR 1 | descanso 90s aprox",
		"Squat 3x5 70kg pausa 2s aprox":             "back_squat[Squat] 3×5 · 70 kg | pausa 2s aprox",
		"Squat 3x5 70kg tempo 3-1-1 aprox":          "back_squat[Squat] 3×5 · 70 kg | tempo 3-1-1 aprox",
		"Squat 3x5 70kg rir 1-2 aprox":              "back_squat[Squat] 3×5 · 70 kg · RIR 1 | aprox",
		"Squat 3x5 70kg (rir 2 aprox)":              "back_squat[Squat] 3×5 · 70 kg · RIR 2 | aprox",
		"Squat 3x5 70kg rpe 8 aprox":                "back_squat[Squat] 3×5 · 70 kg · RIR 2 | aprox",
		"Squat 1x8 40kg por mano aprox":             "back_squat[Squat] 1×8 · 40 kg por lado · aproximación",
		"Plancha 1x20s aprox":                       "plank[Plancha] 1×20 s · aproximación",
		// El RIR de detrás del calentamiento es de las series de trabajo.
		"Squat 3x5 70kg (calentamiento con 40kg) rir 0":          "back_squat[Squat] 3×5 · 70 kg · RIR 0 | calentamiento con 40kg",
		"Squat 3x5 70kg (calentamiento con 40kg) rir 0 lento":    "back_squat[Squat] 3×5 · 70 kg · RIR 0 | calentamiento con 40kg, lento",
		"Squat 3x5 70kg, calentamiento con 40kg, rir 0":          "back_squat[Squat] 3×5 · 70 kg · RIR 0 | calentamiento con 40kg",
		"Squat 3x5 70kg, calentamiento con 40kg rpe 9":           "back_squat[Squat] 3×5 · 70 kg · RIR 1 | calentamiento con 40kg",
		"Squat 3x5 70kg (calentamiento 1x8 40kg) rir 0":          "back_squat[Squat] 3×5 · 70 kg · RIR 0 + 1×8 · 40 kg · aproximación",
		"Squat 3x5 70kg (1x8 40kg calentamiento) rir 0":          "back_squat[Squat] 3×5 · 70 kg · RIR 0 + 1×8 · 40 kg · aproximación",
		"Squat 3x5 70kg (calentamiento 1x8 40kg rir 5) rir 0":    "back_squat[Squat] 3×5 · 70 kg · RIR 0 + 1×8 · 40 kg · RIR 5 · aproximación",
		"Squat 3x5 70kg, calentamiento 1x8 40kg, rir 0":          "back_squat[Squat] 3×5 · 70 kg · RIR 0 + 1×8 · 40 kg · aproximación",
		"Squat 3x5 70kg, calentamiento 1x8 40kg rir 5":           "back_squat[Squat] 3×5 · 70 kg + 1×8 · 40 kg · RIR 5 · aproximación",
		"Squat 3x5 70kg rir 1, calentamiento 1x8 40kg, rir 5":    "back_squat[Squat] 3×5 · 70 kg · RIR 1 + 1×8 · 40 kg · RIR 5 · aproximación",
		"Squat 1x8 40kg (calentamiento) rir 5":                   "back_squat[Squat] 1×8 · 40 kg · RIR 5 · aproximación",
		"Squat 1x8 40kg (calentamiento), 3x5 70kg, rir 1, lento": "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 70 kg · RIR 1 | lento",
		// La palabra que une el nombre con los kilos no es del nombre.
		"Press banca a 60kg 4x8": "bench_press[Press banca] 4×8 · 60 kg",
		"Squat a 70 kg: 3x5":     "back_squat[Squat] 3×5 · 70 kg",
		"Squat x 70kg 3x5":       "back_squat[Squat] 3×5 · 70 kg",
		"Bench at 60kg 3x8":      "bench_press[Bench] 3×8 · 60 kg",
		// Ni lo es la marca de la superserie, ni cómo se hizo, que queda de nota.
		"A1 Remo con barra 4x8 60kg":                                  "barbell_row[Remo con barra] 4×8 · 60 kg",
		"B) Prensa 4x8 60kg":                                          "leg_press[Prensa] 4×8 · 60 kg",
		"V squat 4x8 60kg":                                            "[V squat] 4×8 · 60 kg",
		"Press banca a una mano 3x8 20kg":                             "[Press banca a una mano] 3×8 · 20 kg",
		"Dips tempo 3-1-1 4x8 60kg":                                   "dip[Dips] 4×8 · 60 kg | tempo 3-1-1",
		"Squat top set 1x5 100kg, lento":                              "back_squat[Squat] 1×5 · 100 kg | top set, lento",
		"Squat (sin cinturón) 3x8 60kg":                               "back_squat[Squat] 3×8 · 60 kg | sin cinturón",
		"Hip thrust descanso 2 min 3x8 60kg":                          "hip_thrust[Hip thrust] 3×8 · 60 kg | descanso 2 min",
		"Squat (tras calentamiento) 3x5 70kg":                         "back_squat[Squat] 3×5 · 70 kg | tras calentamiento",
		"Squat calentamiento 1x10 20kg, 3x5 70kg":                     "back_squat[Squat] 1×10 · 20 kg · aproximación + 3×5 · 70 kg",
		"Squat (calentamiento 1x10 20kg) 3x5 70kg":                    "back_squat[Squat] 1×10 · 20 kg · aproximación + 3×5 · 70 kg",
		"Bench warmup: 2x10 20kg. Work sets: 3x5 80kg":                "bench_press[Bench] 2×10 · 20 kg · aproximación + 3×5 · 80 kg | Work sets",
		"Plancha calentamiento 20s":                                   "plank[Plancha] 1×20 s · aproximación",
		"Leg press 4x8x60kg":                                          "leg_press[Leg press] 4×8 · 60 kg",
		"Dominadas 4 series de 8 con 10kg":                            "pull_up[Dominadas] 4×8 · 10 kg",
		"Press banca 1 serie de 8 con 60kg":                           "bench_press[Press banca] 1×8 · 60 kg",
		"Press banca 1 set of 8 at 60kg":                              "bench_press[Press banca] 1×8 · 60 kg",
		"Press banca 3 series de 8 con 60kg y 1 serie de 12 con 40kg": "bench_press[Press banca] 3×8 · 60 kg + 1×12 · 40 kg",
		"Press banca 1 serie de 8 con 60kg y 3 series de 5 con 70kg":  "bench_press[Press banca] 1×8 · 60 kg + 3×5 · 70 kg",
		"3x8 press banca a 60kg":                                      "bench_press[press banca] 3×8 · 60 kg",
		"3x8 press banca con 60kg":                                    "bench_press[press banca] 3×8 · 60 kg",
		"Extensión de tríceps en polea 3x12 20kg":                     "triceps_pushdown[Extensión de tríceps en polea] 3×12 · 20 kg",
		"Squat 3x5 70kg rpe 7-8":                                      "back_squat[Squat] 3×5 · 70 kg · RIR 3",
		"Squat 3x5 70kg, aprox 10x20kg":                               "back_squat[Squat] 3×5 · 70 kg | aprox 10x20kg",
		"Squat 3x5 unos 70kg aprox":                                   "back_squat[Squat] 3×5 · 70 kg | unos, aprox",
		"Squat 3x5 70kg rir 2 aprox, 1x12 40kg":                       "back_squat[Squat] 3×5 · 70 kg · RIR 2 + 1×12 · 40 kg · RIR 2 | aprox",
		// Sin kilos, o con los mismos, la aproximación es solo la de la marca.
		"Dominadas 3x8, 1x5 calentamiento":               "pull_up[Dominadas] 3×8 + 1×5 · aproximación",
		"Dominadas 3x8 · aprox 1x5":                      "pull_up[Dominadas] 3×8 + 1×5 · aproximación",
		"Dominadas 1x5 1x6 aprox, 3x8":                   "pull_up[Dominadas] 1×5 + 1×6 · aproximación + 3×8",
		"Plancha 3x40s, calentamiento 5 min bici, rir 2": "plank[Plancha] 3×40 s · RIR 2 | calentamiento 5 min bici",
		"Plancha 60s, 10 min de calentamiento":           "plank[Plancha] 1×60 s | 10 min de calentamiento",
		// Dos marcas, cada una con lo suyo.
		"Squat 3x5 70kg, 10 min calentamiento, 1x10 20kg aprox":      "back_squat[Squat] 3×5 · 70 kg + 1×10 · 20 kg · aproximación | 10 min calentamiento",
		"Squat 1x10 20kg aprox, 3x5 70kg, descanso 2 min aprox":      "back_squat[Squat] 1×10 · 20 kg · aproximación + 3×5 · 70 kg | descanso 2 min aprox",
		"Squat 1x12 30kg aprox, rir 5, 3x5 70kg, rir 1":              "back_squat[Squat] 1×12 · 30 kg · RIR 5 · aproximación + 3×5 · 70 kg · RIR 1",
		"Squat 3x5 70kg, 1x12 30kg calentamiento, rir 1":             "back_squat[Squat] 3×5 · 70 kg · RIR 1 + 1×12 · 30 kg · aproximación",
		"Squat 3x5 70kg rir 2 (calentamiento con barra 20kg) rpe 9":  "back_squat[Squat] 3×5 · 70 kg · RIR 2 | calentamiento con barra 20kg, rpe 9",
		"Squat 3x5 70kg, calentamiento con 20kg y 40kg, rir 1, bien": "back_squat[Squat] 3×5 · 70 kg · RIR 1 | calentamiento con 20kg y 40kg, bien",
		"Squat 3x5 70kg (calentamiento con 40kg, rir 5)":             "back_squat[Squat] 3×5 · 70 kg | calentamiento con 40kg, rir 5",
		// Los kilos de trabajo son de su serie aunque no vayan pegados y se hable del calentamiento.
		"Press banca 3x8 rir 2 60kg (calentamiento en bici)":     "bench_press[Press banca] 3×8 · 60 kg · RIR 2 | (calentamiento en bici)",
		"Press banca 3x8, 60kg calentamiento en bici":            "bench_press[Press banca] 3×8 · 60 kg | calentamiento en bici",
		"Press banca 3x8 rir 2 60kg calentamiento en bici":       "bench_press[Press banca] 3×8 · 60 kg · RIR 2 | calentamiento en bici",
		"Press banca 3x8 lento con 60kg (calentamiento en bici)": "bench_press[Press banca] 3×8 · 60 kg | lento con, (calentamiento en bici)",
		"Press banca 3x8 rir 2 60kg (calentamiento 40kg)":        "bench_press[Press banca] 3×8 · 60 kg · RIR 2 | calentamiento 40kg",
		"Press banca 3x8 rir 2 60 kg, 40kg calentamiento":        "bench_press[Press banca] 3×8 · 60 kg · RIR 2 | 40kg calentamiento",
		"Press banca 60kg, 3x8 (calentamiento con 40kg)":         "bench_press[Press banca] 3×8 · 60 kg | calentamiento con 40kg",
		"Press banca 60kg, 3x8 aprox":                            "bench_press[Press banca] 3×8 · 60 kg · aproximación",
		"Squat calentamiento 40kg, 3x8":                          "back_squat[Squat] 3×8 · 40 kg | calentamiento", // no está claro: cuentan
		"Squat 60kg (calentamiento con 40kg) 3x8":                "back_squat[Squat] 3×8 · 60 kg | calentamiento con",
		"Squat 3x8, calentamiento con 40kg, 60kg":                "back_squat[Squat] 3×8 · 60 kg | calentamiento con",
		"Squat 3x8 50kg 55kg 60kg, calentamiento en bici":        "back_squat[Squat] 1×8 · 50 kg + 1×8 · 55 kg + 1×8 · 60 kg | calentamiento en bici",
		"Squat 1x8 1x6 50/60kg, calentamiento 20, 40kg":          "back_squat[Squat] 1×8 · 50 kg + 1×6 · 60 kg | calentamiento 20, 40kg",
		"Dominadas 3x8 (calentamiento con 20kg)":                 "pull_up[Dominadas] 3×8 | calentamiento con 20kg",
		"Dominadas 3x8, 20kg de calentamiento":                   "pull_up[Dominadas] 3×8 | 20kg de calentamiento",
		"Dominadas calentamiento con 20kg, 3x8":                  "pull_up[Dominadas] 3×8 | calentamiento con 20kg",
		"Dominadas 3x8 calentamiento 20kg":                       "pull_up[Dominadas] 3×8 · 20 kg | calentamiento", // no está claro
		"Squat 1x8 40kg de calentamiento":                        "back_squat[Squat] 1×8 · 40 kg · aproximación",
		// Una lista de kilos, con el «kg» solo al final.
		"Press banca 3x8 60kg, calentamiento 20 y 40kg":         "bench_press[Press banca] 3×8 · 60 kg | calentamiento 20 y 40kg",
		"Press banca 3x8 60kg, calentamiento 20, 40 y 50kg":     "bench_press[Press banca] 3×8 · 60 kg | calentamiento 20, 40 y 50kg",
		"Press banca 3x8 60kg rir 1, calentamiento 20-40 kg":    "bench_press[Press banca] 3×8 · 60 kg · RIR 1 | calentamiento 20-40 kg",
		"Press banca 3x8 60kg (calentamiento 20 y 40 kg)":       "bench_press[Press banca] 3×8 · 60 kg | calentamiento 20 y 40 kg",
		"Press banca 3x8 60kg, aproximaciones 20, 40kg":         "bench_press[Press banca] 3×8 · 60 kg | aproximaciones 20, 40kg",
		"Press banca 3x8 60kg (20, 40 y 50kg de calentamiento)": "bench_press[Press banca] 3×8 · 60 kg | 20, 40 y 50kg de calentamiento",
		// Las series que dice la marca son otras.
		"Press banca 2 series de aproximación 3x8 60kg rir 1":      "bench_press[Press banca] 3×8 · 60 kg · RIR 1 | 2 series de aproximación",
		"Press banca con 2 series de aproximación 3x8 60kg":        "bench_press[Press banca] 3×8 · 60 kg | con 2 series de aproximación",
		"Press banca 2 aproximaciones 3x8 60kg":                    "bench_press[Press banca] 3×8 · 60 kg | 2 aproximaciones",
		"Press banca 3 series calentamiento 3x8 60kg":              "bench_press[Press banca] 3×8 · 60 kg | 3 series calentamiento",
		"Press banca 2 series de calentamiento 3x5 70kg, 1x3 80kg": "bench_press[Press banca] 3×5 · 70 kg + 1×3 · 80 kg | 2 series de calentamiento",
		"Press banca 2 series de calentamiento: 2x8 40kg":          "bench_press[Press banca] 2×8 · 40 kg · aproximación",
		"Press banca 2 series de calentamiento 2x8 40kg, 3x8 60kg": "bench_press[Press banca] 2×8 · 40 kg · aproximación + 3×8 · 60 kg",
		// Lo que une el calentamiento con lo demás no es del nombre.
		"Press banca calentamiento con 40kg y luego 3x8 con 60kg": "bench_press[Press banca] 3×8 · 60 kg | calentamiento con 40kg",
		"Press banca calentamiento 40kg y 3x8 60kg":               "bench_press[Press banca] 3×8 · 60 kg | calentamiento 40kg",
		"Press banca calentamiento 40kg luego 60kg 3x8":           "bench_press[Press banca] 3×8 · 60 kg | calentamiento 40kg",
		"Press banca calentamiento con 40kg y 60kg 3x8":           "bench_press[Press banca] 3×8 · 60 kg | calentamiento con 40kg",
		"Press banca calentamiento 1x10 20kg y 3x8 60kg":          "bench_press[Press banca] 1×10 · 20 kg · aproximación + 3×8 · 60 kg",
		"Press banca calentamiento 1x10 20kg y luego 3x8 60kg":    "bench_press[Press banca] 1×10 · 20 kg · aproximación + 3×8 · 60 kg",
		"Press banca 3x8 60kg, calentamiento con 1x10 20kg":       "bench_press[Press banca] 3×8 · 60 kg + 1×10 · 20 kg · aproximación",
		// Una serie con sus kilos delante.
		"Press banca 60kg x 10":                "bench_press[Press banca] 1×10 · 60 kg",
		"Press banca 60kgx10 rir 2":            "bench_press[Press banca] 1×10 · 60 kg · RIR 2",
		"Press banca 22,5 kg × 10 reps":        "bench_press[Press banca] 1×10 · 22,5 kg",
		"Press banca 60kg 10 reps":             "bench_press[Press banca] 1×10 · 60 kg",
		"Press banca 10 reps con 60kg":         "bench_press[Press banca] 1×10 · 60 kg",
		"60kg x 10 press banca lento":          "bench_press[press banca] 1×10 · 60 kg | lento",
		"Press banca 60kg x 10, 70kg x 8":      "bench_press[Press banca] 1×10 · 60 kg + 1×8 · 70 kg",
		"Press banca 60kg x 10, 60kg x 10":     "bench_press[Press banca] 2×10 · 60 kg",
		"Press banca 60kg x 10 70kg x 8/7":     "bench_press[Press banca] 1×10 · 60 kg + 1×8 · 70 kg + 1×7 · 70 kg",
		"Press banca 8/8/7 60kg, 50kg x 10":    "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg + 1×10 · 50 kg",
		"Press banca 60kg 8/8/7 50kg 10/8":     "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg + 1×10 · 50 kg + 1×8 · 50 kg",
		"Press banca 60kg (8/8/7)":             "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 40kg x 10 calentamiento":  "bench_press[Press banca] 1×10 · 40 kg · aproximación",
		"Squat 60kg (40kg x 8 calentamiento)":  "back_squat[Squat] 60 kg | 40kg x 8 calentamiento",
		"Squat 8/8/7 70kg, 40kg x 8 de aprox":  "back_squat[Squat] 2×8 · 70 kg + 1×7 · 70 kg + 1×8 · 40 kg · aproximación",
		"Press banca 50kg, 8/8/7 60kg":         "[Press banca 8/8/7] 60 kg | 8/8/7",
		"Squat calentamiento 40kg, 8/8/7 70kg": "back_squat[Squat] 2×8 · 70 kg + 1×7 · 70 kg | calentamiento 40kg",
		"Press banca 60kg x 3 series":          "[Press banca 3] 60 kg | x 3 series",
		"Press banca 20kg x 10, 8,8,7 60kg":    "[Press banca 10, 8,8,7] 60 kg | x 10, 8,8,7",
		"Squat 1x10 20kg, 3x5 60kg x 2":        "back_squat[Squat] 1×10 · 20 kg + 3×5 · 60 kg | x 2",
		"Press banca 12/10: 60kg x 10":         "bench_press[Press banca 12/10] 1×10 · 60 kg",
		// El RIR de cada serie no son series.
		"Press banca 8/8/7 rpe 7, 8/8 x 60kg":  "bench_press[Press banca] 2×8 · 60 kg · RIR 3 + 1×7 · 60 kg · RIR 3 | 8/8",
		"Press banca 8/8/7 60kg rir 3, 2, 1":   "bench_press[Press banca] 2×8 · 60 kg · RIR 3 + 1×7 · 60 kg · RIR 3 | 2, 1",
		"Press banca 8/8/7 60kg, rir 3, 2 y 2": "bench_press[Press banca] 2×8 · 60 kg · RIR 3 + 1×7 · 60 kg · RIR 3 | 2 y 2",
		"Press banca 8/8/7 60kg rpe 7, 8, 8":   "bench_press[Press banca] 2×8 · 60 kg · RIR 3 + 1×7 · 60 kg · RIR 3 | 8, 8",
		"Press banca 8/8/7 60kg rpe 7 / 8 / 8": "bench_press[Press banca] 2×8 · 60 kg · RIR 3 + 1×7 · 60 kg · RIR 3 | 8 / 8",
		"Press banca 8/8/7 rpe 7, 8, 8 60kg":   "bench_press[Press banca] 2×8 · 60 kg · RIR 3 + 1×7 · 60 kg · RIR 3 | 8, 8",
		"Press banca 60kg rir 2, 8/8/7":        "bench_press[Press banca] 2×8 · 60 kg · RIR 2 + 1×7 · 60 kg · RIR 2",
		"Press banca 3x8 rir 3, 2, 1 60kg":     "bench_press[Press banca] 3×8 · 60 kg · RIR 3 | 2, 1",
		"Press banca 3x8 a 60kg rir 3, 2, 1":   "bench_press[Press banca] 3×8 · 60 kg · RIR 3 | 2, 1",
		// Si la línea tiene un «AxB», lo demás es una nota.
		"Press banca 1x10 40kg, 3x8 60kg (8/8/7)":                 "bench_press[Press banca] 1×10 · 40 kg + 3×8 · 60 kg | (8/8/7)",
		"Press banca 3x8 con 60kg (8/8/7)":                        "bench_press[Press banca] 3×8 · 60 kg | (8/8/7)",
		"Press banca 3x8 a 60kg 8/8/7":                            "bench_press[Press banca] 3×8 · 60 kg | 8/8/7",
		"Press banca 4x6-8 a 60kg, 8/8/7/6":                       "bench_press[Press banca] 4×6 · 60 kg | 8/8/7/6",
		"Dominadas 3x8 +5kg (8/7/6)":                              "pull_up[Dominadas] 3×8 · 5 kg | (8/7/6)",
		"Press banca 3x8 pausa 60kg (8/8/7)":                      "bench_press[Press banca] 3×8 · 60 kg | pausa, (8/8/7)",
		"Press banca 3x8 - 60kg - 8/8/7":                          "bench_press[Press banca] 3×8 · 60 kg | 8/8/7",
		"Press banca 2x8 60kg, 2x8 55kg (8/7)":                    "bench_press[Press banca] 2×8 · 60 kg + 2×8 · 55 kg | (8/7)",
		"Press banca 1x10 40kg calentamiento, 3x8 a 60kg (8/8/7)": "bench_press[Press banca] 1×10 · 40 kg · aproximación + 3×8 · 60 kg | (8/8/7)",
		"Press banca 1x10 40kg, 3x8 60kg 12/10":                   "bench_press[Press banca] 1×10 · 40 kg + 3×8 · 60 kg | 12/10",
		"Press banca 5x5 - 5/5/5/4/3 - 100kg":                     "bench_press[Press banca] 5×5 · 100 kg | 5/5/5/4/3",
		"Press banca 3x8 60kg, 10/8 40kg":                         "bench_press[Press banca] 3×8 · 40 kg | 10/8",
		"Press banca 1x10 20kg aprox, 8/8/7 60kg":                 "bench_press[Press banca] 1×10 · 20 kg | aprox, 8/8/7",
		// Lo que se comenta detrás del calentamiento es una nota, y no del nombre.
		"Squat calentamiento 1x8 40kg dolor ingle, 3x5 60kg rir 2":    "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 60 kg · RIR 2 | dolor ingle",
		"Squat 1x8 40kg calentamiento, dolor ingle, 3x5 60kg":         "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 60 kg | dolor ingle",
		"Squat 1x10 20kg aprox fácil, 3x5 60kg":                       "back_squat[Squat] 1×10 · 20 kg · aproximación + 3×5 · 60 kg | fácil",
		"Bench press aprox 1x10 10kg fraccionado, 3x8 16kg":           "bench_press[Bench press] 1×10 · 10 kg · aproximación + 3×8 · 16 kg | fraccionado",
		"Bench press aprox 1x10 10kg partido, 3x8 16kg":               "bench_press[Bench press] 1×10 · 10 kg · aproximación + 3×8 · 16 kg | partido",
		"Bench press aprox 1x10 10kg buena técnica, 3x8 16kg":         "bench_press[Bench press] 1×10 · 10 kg · aproximación + 3×8 · 16 kg | buena técnica",
		"Leg press calentamiento 1x15 40kg rodilla rara, 4x10 90kg":   "leg_press[Leg press] 1×15 · 40 kg · aproximación + 4×10 · 90 kg | rodilla rara",
		"Squat calentamiento con 40kg dolor ingle, 3x5 60kg":          "back_squat[Squat] 3×5 · 60 kg | calentamiento con 40kg, dolor ingle",
		"Squat calentamiento 1x8 40kg rodilla bien, 3x5 60kg rir 2":   "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 60 kg · RIR 2 | rodilla bien",
		"Squat calentamiento 1x8 40kg molestia ingle hoy, 3x5 60kg":   "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 60 kg | molestia ingle hoy",
		"Squat calentamiento 1x8 40kg rodilla mal otra vez, 3x5 60kg": "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 60 kg | rodilla mal otra vez",
		"Squat calentamiento 1x8 40kg me noto bien, 3x5 60kg":         "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 60 kg | me noto bien",
		"Squat 1x8 40kg calentamiento, rodilla bien, 3x5 60kg":        "back_squat[Squat] 1×8 · 40 kg · aproximación + 3×5 · 60 kg | rodilla bien",
		// Calentar con la barra sola o sin peso: esa serie no toma los kilos de las de trabajo.
		"Squat calentamiento 1x10 sin peso, 3x5 60kg":                "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | sin peso",
		"Squat calentamiento 1x10 barra sola, 3x5 60kg":              "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | barra sola",
		"Squat 1x10 barra calentamiento, 3x5 60kg":                   "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | barra",
		"Squat 1x10 barra sola calentamiento, 3x5 60kg":              "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | barra sola",
		"Squat 1x10 con la barra de calentamiento, 3x5 60kg":         "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | con la barra",
		"Squat 1x10 calentamiento con barra, 3x5 60kg":               "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | con barra",
		"Squat 1x10 calentamiento sin peso, 3x5 60kg":                "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | sin peso",
		"Squat 1x10 sin peso calentamiento, 3x5 60kg":                "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | sin peso",
		"Squat 1x10 sin carga aprox, 3x5 60kg":                       "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | sin carga",
		"Squat calentamiento barra 1x10, 3x5 60kg":                   "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | barra",
		"Squat 1x10 barra calentamiento, 3x5 60kg rir 2":             "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg · RIR 2 | barra",
		"Squat 3x5 60kg rir 2, 1x10 barra calentamiento":             "back_squat[Squat] 3×5 · 60 kg · RIR 2 + 1×10 · aproximación | barra",
		"Bulgarian 1x8 sin peso calentamiento, 3x8 12kg/ea":          "bulgarian_split_squat[Bulgarian] 1×8 · aproximación + 3×8 · 12 kg por lado | sin peso",
		"Remo con barra 1x10 calentamiento, 3x5 60kg":                "barbell_row[Remo con barra] 1×10 · aproximación + 3×5 · 60 kg",
		"Squat 3x5 barra 60kg, calentamiento 1x8 40kg":               "back_squat[Squat] 3×5 · 60 kg + 1×8 · 40 kg · aproximación | barra",
		"Squat 1x10 barra 20kg calentamiento, 3x5 60kg":              "back_squat[Squat] 1×10 · 20 kg · aproximación + 3×5 · 60 kg | barra",
		"Squat 3x8 sin peso, 1x10 calentamiento":                     "back_squat[Squat] 3×8 + 1×10 · aproximación | sin peso",
		"Squat 1x10 calentamiento solo con la barra, 3x5 60kg rir 2": "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg · RIR 2 | solo con la barra",
		"Squat calentamiento solo barra 1x10, 3x5 60kg":              "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | solo barra",
		"Squat 1x10 sólo barra calentamiento, 3x5 60kg":              "back_squat[Squat] 1×10 · aproximación + 3×5 · 60 kg | solo barra",
		"Squat 1x10 barra calentamiento":                             "back_squat[Squat] 1×10 · aproximación | barra",
		"Dominadas 3x8 calentamiento sin peso":                       "pull_up[Dominadas] 3×8 | calentamiento sin peso",
		// Las repeticiones de cada serie, con los kilos al lado.
		"Press banca 8/8/7 60kg":                          "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8,8,7 60kg":                          "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8-8-7 60kg":                          "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8–8–7 60 kg":                         "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8, 8, 7 60kg":                        "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8 / 8 / 7 60kg":                      "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8, 8 y 7 con 60kg":                   "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 60kg 8/8/7":                          "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 60kg x 8/8/7":                        "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 60kg: 8,8,7":                         "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 60kg 8-8-7":                          "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8/8/7 con 60kg":                      "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8/8/7 x 60kg":                        "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8/8/7, 60kg":                         "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8,8,7, 60kg":                         "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8/8/7 (60kg)":                        "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8/8/7 reps 60kg":                     "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8/8/7 a 60kg":                        "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"8/8/7 60kg press banca":                          "bench_press[press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 8/8/7 60kg rir 2":                    "bench_press[Press banca] 2×8 · 60 kg · RIR 2 + 1×7 · 60 kg · RIR 2",
		"Press banca 8,8,7 60kg rpe 8":                    "bench_press[Press banca] 2×8 · 60 kg · RIR 2 + 1×7 · 60 kg · RIR 2",
		"Press banca 8-8-7 rir 2 60kg":                    "bench_press[Press banca] 2×8 · 60 kg · RIR 2 + 1×7 · 60 kg · RIR 2",
		"Press banca 60kg rir 2 8/8/7":                    "bench_press[Press banca] 2×8 · 60 kg · RIR 2 + 1×7 · 60 kg · RIR 2",
		"Press banca 8/8/7 60kg rir 2-3":                  "bench_press[Press banca] 2×8 · 60 kg · RIR 2 + 1×7 · 60 kg · RIR 2",
		"Press banca 8/8/7 22,5kg":                        "bench_press[Press banca] 2×8 · 22,5 kg + 1×7 · 22,5 kg",
		"Press banca 8,8,7 22,5kg":                        "bench_press[Press banca] 2×8 · 22,5 kg + 1×7 · 22,5 kg",
		"Press banca 22,5kg 8,8,7":                        "bench_press[Press banca] 2×8 · 22,5 kg + 1×7 · 22,5 kg",
		"Press banca 8/7 60kg":                            "bench_press[Press banca] 1×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 5-5-5-5-5 80kg":                      "bench_press[Press banca] 5×5 · 80 kg",
		"Press banca 12/10/8 50/55/60kg":                  "bench_press[Press banca] 1×12 · 50 kg + 1×10 · 55 kg + 1×8 · 60 kg",
		"Press banca 8/8/7 60kg, 12/10 40kg":              "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg + 1×12 · 40 kg + 1×10 · 40 kg",
		"Farmer carry 30/30/20 22kg":                      "farmer_carry[Farmer carry] 2×30 m · 22 kg por lado + 1×20 m · 22 kg por lado",
		"Press banca 10/8 30kg calentamiento, 8/8/7 60kg": "bench_press[Press banca] 1×10 · 30 kg · aproximación + 1×8 · 30 kg · aproximación + 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca 40kg 10-8 calentamiento, 60kg 8-8-7": "bench_press[Press banca] 1×10 · 40 kg · aproximación + 1×8 · 40 kg · aproximación + 2×8 · 60 kg + 1×7 · 60 kg",
		// Un rango, un tempo, una fecha o lo que se hizo de las series ya dichas no son series.
		"Press banca 3x8 8/8/7 60kg":                  "bench_press[Press banca] 3×8 · 60 kg | 8/8/7",
		"Press banca 3x8 60kg 8/8/7":                  "bench_press[Press banca] 3×8 · 60 kg | 8/8/7",
		"Press banca 3x8 60kg (8/8/7)":                "bench_press[Press banca] 3×8 · 60 kg | (8/8/7)",
		"Press banca 3x8 60kg 3-1-1":                  "bench_press[Press banca] 3×8 · 60 kg | 3-1-1",
		"Press banca 3x8 60kg tempo 2-2-2":            "bench_press[Press banca] 3×8 · 60 kg | tempo 2-2-2",
		"Press banca 3x8 60kg 2-2-2":                  "bench_press[Press banca] 3×8 · 60 kg | 2-2-2",
		"Press banca 3x8 60kg, 8-10":                  "bench_press[Press banca] 3×8 · 60 kg | 8-10",
		"Press banca 3x8 60kg 12/10/2026":             "bench_press[Press banca] 3×8 · 60 kg | 12/10/2026",
		"Press banca 3x8 60kg el 12/10":               "bench_press[Press banca] 3×8 · 60 kg | el 12/10",
		"Press banca 3x8 22,5kg rir 1-2":              "bench_press[Press banca] 3×8 · 22,5 kg · RIR 1",
		"Press banca 60kg rir 1-2":                    "bench_press[Press banca] 60 kg · RIR 1",
		"Press banca 22,5kg":                          "bench_press[Press banca] 22,5 kg",
		"Press banca 60kg tempo 3-1-1":                "bench_press[Press banca] 60 kg | tempo 3-1-1",
		"Press banca 60kg 12/10/2026":                 "bench_press[Press banca] 60 kg | 12/10/2026",
		"Press inclinado con mancuernas 30° 18kg":     "incline_dumbbell_press[Press inclinado con mancuernas 30°] 18 kg por lado",
		"Press banca 60kg, 2 series de calentamiento": "bench_press[Press banca] 60 kg | 2 series de calentamiento",
		// Con números sin leer y sin repeticiones, se pregunta.
		"Press banca 8 8 7 60kg":        "[Press banca 8 8 7] 60 kg | 8 8 7",
		"Press banca 60kg 8 8 7, lento": "[Press banca 8 8 7] 60 kg | 8 8 7, lento",
		"Press banca 8-10 60kg":         "[Press banca 8-10] 60 kg | 8-10",
		"Press banca 3-1-1 60kg":        "[Press banca 3-1-1] 60 kg | 3-1-1",
		"Press banca 8/10 60kg":         "[Press banca 8/10] 60 kg | 8/10",
		"Press banca 12/01 60kg":        "[Press banca 12/01] 60 kg | 12/01",
		"Press banca 50-60-70kg":        "[Press banca 50-60] 70 kg | 50-60",
		"Press banca 8/8/7 lento 60kg":  "[Press banca 8/8/7 lento] 60 kg | 8/8/7",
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
	for _, line := range []string{"Squat 50x50 calentamiento 10 s", "Squat 0x5 aprox, 3x5", "50x50 aprox 10 min", // sin series que marcar
		"Squat 3x5 70kg rir 2 x 10 calentamiento", "Squat aprox con 70kg 40kg x 10 kg"} { // y lo que se pisa
		parseLine(line, nm)
	}
	if p := parseLine("20 min de calentamiento", nm); len(p.Ex.Sets) > 0 && p.Kind == lineExercise {
		t.Errorf("calentar no es una serie: %+v", p)
	}
}

// En la duda, las series cuentan: por donde se ponga el calentamiento y se diga como se diga, las de
// trabajo siguen ahí, con sus kilos. Lo único que no cuenta es la serie que lleva la marca pegada.
func TestReadWarmAnywhere(t *testing.T) {
	nm := newMatcher(nil)
	check := func(line, work string, warm bool) {
		t.Helper()
		var got, ramp []string
		for s := range strings.SplitSeq(summarize(parseLine(line, nm).Ex), " + ") {
			if strings.HasSuffix(s, rampText) {
				ramp = append(ramp, s)
			} else {
				got = append(got, strings.ReplaceAll(s, " · RIR 0", ""))
			}
		}
		if strings.Join(got, " + ") != work || len(ramp) > 1 || warm != (len(ramp) == 1) {
			t.Errorf("%q: cuentan %q, y no %q; aproximación %q", line, got, work, ramp)
		}
	}
	n := 0
	for _, w := range [][2]string{{"3x5 70kg", "3×5 · 70 kg"}, {"70kg 3x5", "3×5 · 70 kg"}, {"3x5 a 70kg", "3×5 · 70 kg"}, {"3x5x70kg", "3×5 · 70 kg"},
		{"3 series de 5 con 70kg", "3×5 · 70 kg"}, {"1 serie de 5 con 70kg", "1×5 · 70 kg"}, {"3x5 70kg, 1x3 80kg", "3×5 · 70 kg + 1×3 · 80 kg"}} {
		for _, mark := range []string{"calentamiento", "aprox", "aprox.", "aproximación", "warm up"} {
			warm := map[string]bool{} // y si tiene su serie
			for _, kg := range []string{"40kg", "40kg y 50kg", "40kg, 50kg", "40/50kg", "20kg x 10"} {
				for _, s := range []string{mark + " " + kg, mark + ": " + kg, mark + " con " + kg, kg + " " + mark, kg + " de " + mark} {
					warm[s] = false
				}
			}
			for _, set := range []string{"1x8 40kg", "40kg 1x8", "1 serie de 8 con 40kg"} {
				for _, s := range []string{mark + " " + set, mark + ": " + set, set + " " + mark, set + " de " + mark, set + " (" + mark + ")"} {
					warm[s] = true
				}
			}
			for s, own := range warm {
				for _, around := range []string{", %s, ", " (%s) ", "; %s; ", " + %s + "} {
					around = fmt.Sprintf(around, s)
					for _, rir := range []string{"", ", rir 0"} {
						check("Squat"+around+w[0]+rir, w[1], own)
						check("Squat "+w[0]+strings.TrimRight(around, " ,;+")+rir, w[1], own)
						n += 2
					}
				}
				check("Squat "+s+", "+w[0], w[1], own)
				check(w[0]+" squat, "+s, w[1], own)
				check(s+", squat "+w[0], w[1], own)
				n += 3
			}
		}
	}
	if n < 20000 {
		t.Errorf("solo %d frases", n)
	}
	// Los kilos lejos de la serie o delante, en lista, las series de aproximación contadas y todo lo que
	// une una cosa con otra. De tantas, una de cada tres.
	works := [][2]string{{"3x5 70kg", "3×5 · 70 kg"}, {"70kg 3x5", "3×5 · 70 kg"}, {"3x5x70kg", "3×5 · 70 kg"}, {"3 series de 5 con 70kg", "3×5 · 70 kg"},
		{"3x5, 70kg", "3×5 · 70 kg"}, {"3x5; 70kg", "3×5 · 70 kg"}, {"3x5: 70kg", "3×5 · 70 kg"}, {"3x5 (70kg)", "3×5 · 70 kg"}, {"70kg, 3x5", "3×5 · 70 kg"},
		{"3x5 rir 2 70kg", "3×5 · 70 kg · RIR 2"}, {"3x5 rir 2, 70kg", "3×5 · 70 kg · RIR 2"}, {"3x5, rir 2, 70kg", "3×5 · 70 kg · RIR 2"}, {"3x5 70kg rir 2", "3×5 · 70 kg · RIR 2"},
		{"70kg rir 2 3x5", "3×5 · 70 kg · RIR 2"}, {"70kg, 3x5 rir 2", "3×5 · 70 kg · RIR 2"}, {"3x5 lento 70kg", "3×5 · 70 kg"}, {"3x5 lento con 70kg", "3×5 · 70 kg"},
		{"70kg lento 3x5", "3×5 · 70 kg"}, {"3x5 70kg, 1x3 80kg", "3×5 · 70 kg + 1×3 · 80 kg"}, {"1x3 80kg, 3x5 70kg", "1×3 · 80 kg + 3×5 · 70 kg"}}
	joints := strings.Split("N P, W|N P; W|N P. W|N P + W|N (P) W|N P y W|N P y luego W|N P, luego W|N P luego W|N P W|N, P, W|N P - W|N: P, W|"+
		"N W P|N W, P|N W (P)|N W; P|N W. P|N W + P|N W y P|N W, con P|N W tras P|N W - P|N W, P, lento|N W (P) lento|W N, P|W N (P)|P, N W", "|")
	type phrase struct{ text, set string }
	var phrases []phrase
	for _, kg := range []string{"40kg", "40kg y 50kg", "40kg, 50kg", "40/50kg", "20kg x 10", "20, 40kg", "20 y 40kg", "20-40kg", "20, 40 y 50kg"} {
		for _, f := range []string{"M K", "M: K", "M con K", "K M", "K de M", "2 series de M con K", "M en barra con K"} {
			phrases = append(phrases, phrase{strings.Replace(f, "K", kg, 1), ""})
		}
	}
	for _, f := range []string{"M en bici", "M 10 min", "10 min de M", "2 series de M", "2 M", "3 series M", "con 2 series de M", "M hecho", "M: bici 10 min"} {
		phrases = append(phrases, phrase{f, "nada"})
	}
	for _, set := range []string{"1x8 40kg", "40kg 1x8", "1 serie de 8 con 40kg", "1x8 rir 5 40kg", "1x8, 40kg", "1x8 40kg rir 5"} {
		for _, f := range []string{"M S", "M: S", "M con S", "S M", "S de M"} {
			phrases = append(phrases, phrase{strings.Replace(f, "S", set, 1), "1×8 · 40 kg"})
		}
	}
	for _, bar := range []string{"barra", "sin peso", "barra sola", "con la barra", "solo barra", "solo con la barra", "sólo con la barra", "sin lastre", "barra olímpica"} {
		for _, f := range []string{"1x8 B M", "1x8 (B) M", "1x8 M B", "M 1x8 B", "M B 1x8"} {
			phrases = append(phrases, phrase{strings.Replace(f, "B", bar, 1), "1×8"})
		}
	}
	marks := []string{"calentamiento", "aprox", "aproximación", "aprox.", "warm up"}
	effort := regexp.MustCompile(` · RIR \d`)
	n = 0
	for i, p := range phrases {
		for j, w := range works {
			for k, joint := range joints {
				if (i+j+k)%3 != 0 || p.set == "nada" && joint[0] == 'P' || strings.Contains(w[0], "lento") && joint[0] == 'W' {
					continue // «3x5 lento 70kg squat» tampoco se entiende sin calentamiento
				}
				n++
				line := strings.NewReplacer("N", "Squat", "P", strings.Replace(p.text, "M", marks[n%len(marks)], 1), "W", w[0]).Replace(joint)
				ex := parseLine(line, nm).Ex
				var work, warm []string
				for s := range strings.SplitSeq(summarize(ex), " + ") {
					if set, ok := strings.CutSuffix(s, rampText); ok {
						warm = append(warm, effort.ReplaceAllString(set, ""))
					} else {
						work = append(work, s)
					}
				}
				got := strings.Join(work, " + ")
				if !strings.Contains(w[0], "rir") {
					got = effort.ReplaceAllString(got, "") // el del calentamiento, si no hay otro
				}
				if got != w[1] || strings.Join(warm, " + ") != strings.TrimSuffix(p.set, "nada") || ex.Key != "back_squat" {
					t.Errorf("%q: %s %q, y no %q; aproximación %q", line, ex.Key, got, w[1], warm)
				}
			}
		}
	}
	if n < 15000 {
		t.Errorf("solo %d frases", n)
	}
}

// Las repeticiones serie a serie, con un calentamiento en cualquier sitio, mientras no haya un «AxB».
func TestReadListWarm(t *testing.T) {
	nm := newMatcher(nil)
	const all = "2×8 · 70 kg + 1×7 · 70 kg"
	joints := strings.Split("N P, W|N P; W|N P. W|N P + W|N (P) W|N P y W|N P y luego W|N P, luego W|N P W|N, P, W|N P - W|N: P, W|"+
		"N W P|N W, P|N W (P)|N W; P|N W. P|N W + P|N W y P|N W, con P|N W - P|N W, P, lento|W N, P|W N (P)|P, N W", "|")
	n, asked := 0, 0
	for _, w := range []string{"8/8/7 70kg", "70kg 8-8-7", "8,8,7 con 70kg", "8,8,7, 70kg", "70kg x 8/8/7", "8/8/7 rir 2 70kg", "8, 8 y 7 a 70kg", "70kg: 8,8,7"} {
		for _, mark := range []string{"calentamiento", "aprox", "aprox.", "aproximación", "warm up"} {
			for p, warm := range map[string]string{"M 40kg": "", "M con 40kg": "", "40kg de M": "", "M: 40kg": "", "40kg M": "", "M en bici": "", "2 series de M": "", "M con 40kg y 50kg": "",
				"M 20kg x 10": "1×10 · 20 kg", "20kg x 10 M": "1×10 · 20 kg", "M 10/10 40kg": "2×10 · 40 kg", "10/10 40kg M": "2×10 · 40 kg"} {
				for _, joint := range joints {
					line := strings.NewReplacer("N", "Squat", "P", strings.Replace(p, "M", mark, 1), "W", w).Replace(joint)
					ex := parseLine(line, nm).Ex
					n++
					if ex.Key == "" && !strings.Contains(summarize(ex), "×") {
						asked++ // «20kg x 10, 8,8,7 70kg»: no está claro de quién es el 10
						continue
					}
					var work, ramp []string
					for s := range strings.SplitSeq(strings.ReplaceAll(summarize(ex), " · RIR 2", ""), " + ") {
						if set, ok := strings.CutSuffix(s, rampText); ok {
							ramp = append(ramp, set)
						} else {
							work = append(work, s)
						}
					}
					if strings.Join(work, " + ") != all || strings.Join(ramp, " + ") != warm {
						t.Errorf("%q: %q; aproximación %q", line, work, ramp)
					}
				}
			}
		}
	}
	if n < 10000 || asked > n/50 {
		t.Errorf("%d frases, y se preguntan %d", n, asked)
	}
}

// Una línea con kilos y números sin leer se pregunta; contestada, se apunta con ellos en la nota.
func TestReadUnread(t *testing.T) {
	m := newMatcher(nil)
	exs, _ := assemble([]string{"Squat 3x5 70kg", "Press banca 8 8 7 60kg"}, m)
	if len(exs) != 2 || exs[1].Key != "" {
		t.Fatalf("tenía que preguntarse: %+v", exs)
	}
	if l := m.likely([]string{exs[1].Name}); len(l) != 1 || l[0].Key != "bench_press" {
		t.Errorf("sugiere %+v", l)
	}
	m = newMatcher(map[string]string{exs[1].Name: "bench_press"})
	if p := parseLine("Press banca 8 8 7 60kg", m); p.Ex.Key != "bench_press" || p.Ex.Note != "8 8 7" {
		t.Errorf("contestada: %+v", p.Ex)
	}
}

// Debajo del nombre, los kilos y las repeticiones son más series de ese ejercicio: un número no es el
// nombre de otro, ni aunque alguien lo hubiera contestado así.
func TestReadNoNumberName(t *testing.T) {
	m := newMatcher(map[string]string{"10": "back_squat", "x 10": "back_squat"})
	for text, want := range map[string]string{
		"Press banca\n60kg x 10\n70kg x 8":                     "bench_press[Press banca] 1×10 · 60 kg + 1×8 · 70 kg",
		"Press banca\n60kg 10 reps":                            "bench_press[Press banca] 1×10 · 60 kg",
		"Press banca\n10 reps 60kg":                            "bench_press[Press banca] 1×10 · 60 kg",
		"Press banca 1x10 20kg\n40kg x 10":                     "bench_press[Press banca] 1×10 · 20 kg + 1×10 · 40 kg",
		"Dominadas\n5kg x 6":                                   "pull_up[Dominadas] 1×6 · 5 kg",
		"Press banca\n8/8/7 60kg":                              "bench_press[Press banca] 2×8 · 60 kg + 1×7 · 60 kg",
		"Press banca\n60kg 10":                                 "bench_press[Press banca] 60 kg | 10",
		"Press banca\n10 60kg":                                 "bench_press[Press banca] 60 kg | 10",
		"Press banca\n60kg 8 8 7":                              "bench_press[Press banca] 60 kg | 8 8 7",
		"Press banca\n1. 3x8 60kg\n2. 2x8 50kg":                "bench_press[Press banca] 3×8 · 60 kg + 2×8 · 50 kg | 1, 2",
		"Squat 3x5 70kg\n2. 3x8 20kg Remo con barra":           "back_squat[Squat] 3×5 · 70 kg; barbell_row[Remo con barra] 3×8 · 20 kg | 2",
		"1. 3x8 60kg press banca\n2) 3x10 50kg remo con barra": "bench_press[press banca] 3×8 · 60 kg | 1; barbell_row[remo con barra] 3×10 · 50 kg | 2",
		"60kg 10": "", "60kg x 10": "", "12 3x8 60kg": "",
	} {
		exs, notes := parseText(text, m)
		var got []string
		for _, e := range exs {
			got = append(got, show(e))
		}
		if strings.Join(got, "; ") != want || want == "" && len(notes) != 1 {
			t.Errorf("%q\n  da     %q, notas %q\n  quiero %q", text, got, notes, want)
		}
	}
}

// Con los números delante, lo que se parece a un ejercicio se pregunta; una nota sigue siendo del
// anterior, aunque también se parezca a alguno.
func TestReadNumbersFirst(t *testing.T) {
	m := newMatcher(nil)
	for _, name := range []string{"press hombros", "press plano", "maquina hombro", "máquina de pecho", "jalon cerrado", "curl en polea baja", "fondos con goma",
		"peso muerto una pierna", "sentadilla profunda", "squat with pause", "machine row wide", "press francés barra z",
		"single leg hip thrust", "standing cable face pull high", "wide grip lat pulldown pausa", "una pierna en prensa"} {
		exs, _ := assemble([]string{"Hip thrust 3x5 70kg", "3x10 20kg " + name + ", lento"}, m)
		if len(exs) != 2 || exs[1].Key != "" || exs[1].Name != name || exs[1].Note != "lento" || len(m.likely([]string{name})) != 1 {
			t.Errorf("%q tenía que preguntarse: %+v", name, exs)
		}
	}
	// Por el músculo y el aparato, aunque no se parezca a ninguno.
	for _, name := range []string{"glúteo en polea baja", "hombro posterior en polea", "triceps con cuerda en polea alta", "gemelo sentado a una pierna", "espalda en máquina",
		"trapecio con mancuernas", "femoral en máquina"} {
		exs, _ := assemble([]string{"Hip thrust 3x5 70kg", "3x10 20kg " + name + ", lento"}, m)
		if len(exs) != 2 || exs[1].Key != "" || exs[1].Name != name || exs[1].Note != "lento" {
			t.Errorf("%q tenía que preguntarse: %+v", name, exs)
		}
	}
	for _, note := range []string{"agarre ancho", "agarre neutro", "una pierna", "peso corporal", "dolor lumbar", "hombro cargado", "gemelo cargado", "gemelo tocado", "hombro molesto en la barra", "rodilla molesta", "pausa arriba", "duele el codo",
		"máquina rota", "máquina nueva", "extensión completa", "press suave", "con goma", "banco inclinado", "barra z", "espalda recta", "codos pegados", "cada pierna",
		"a una mano", "tempo 3-1-1", "tempo 3-0-1", "cadencia 3-1-1", "espalda baja cargada", "banco a 30 grados", "agarre ancho en barra", "one arm at a time",
		"máquina del fondo", "al fondo", "agarre martillo", "con prisa", "dos discos por lado", "polea a la altura del pecho", "10 min de calentamiento", "descanso 2 min aprox"} {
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
		"Farmer carry 2x30 20kg\n1x40 24kg":         "farmer_carry[Farmer carry] 2×30 m · 20 kg por lado + 1×40 m · 24 kg por lado",
		"Press banca 3x5 70kg\n1x8 40kg aprox":      "bench_press[Press banca] 3×5 · 70 kg + 1×8 · 40 kg · aproximación",
		"Glorbix 3x8 10kg\nRir glorbix 2":           "[Glorbix] 3×8 · 10 kg · RIR 2",
		"Press banca 3x5 70kg\nPress banca a rir 1": "bench_press[Press banca] 3×5 · 70 kg · RIR 1",
		"Press banca 3x5 70kg\n1x8 50kg por mano":   "bench_press[Press banca] 3×5 · 70 kg por lado + 1×8 · 50 kg por lado",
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
