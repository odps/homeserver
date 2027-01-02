package entreno

import (
	"slices"
	"strings"
	"testing"
)

// Ningún nombre ni alias de los catálogos cambia de ejercicio, tampoco apuntado en una línea,
// en mayúsculas o pegado.
func TestMatchCatalog(t *testing.T) {
	m := newMatcher(nil)
	n := 0
	for _, e := range allExercises() {
		for _, a := range append([]string{e.Name}, e.Aliases...) {
			want, ok := m.exact(a)
			if !ok {
				t.Errorf("%q no está", a)
				continue
			}
			n++
			for _, s := range []string{a, strings.ToUpper(a), a + "."} {
				if key, how := m.match(s); key != want || how != matchExact {
					t.Errorf("%q: %s (%d), y no %s", s, key, how, want)
				}
			}
			if key, how := m.match(strings.ReplaceAll(fold(a), " ", "")); how < matchSure || key != want && len(strings.Fields(a)) > 1 && !shared(m, a, key) {
				t.Errorf("%q pegado: %s (%d), y no %s", a, key, how, want)
			}
			for _, line := range []string{a + " 3x10 20kg", "3x10 20kg " + a} {
				if key := parseLine(line, m).Ex.Key; key != want && !(strings.HasPrefix(line, "3") && strings.ContainsAny(a[:1], "0123456789(")) {
					t.Errorf("%q: %s, y no %s", line, key, want)
				}
			}
		}
	}
	for _, e := range catalog { // y los del propio, del propio
		for _, a := range append([]string{e.Name}, e.Aliases...) {
			if key, _ := m.match(a); key != e.Key {
				t.Errorf("%q es de %s, y no de %s", a, key, e.Key)
			}
		}
	}
	if n < 1000 {
		t.Errorf("solo %d nombres", n)
	}
}

// shared dice si el nombre, sin espacios, también es de key.
func shared(m *matcher, name, key string) bool {
	e, _ := lookup(key)
	return slices.ContainsFunc(append([]string{e.Name}, e.Aliases...), func(a string) bool {
		return strings.ReplaceAll(fold(a), " ", "") == strings.ReplaceAll(fold(name), " ", "")
	})
}

func TestMatchGym(t *testing.T) {
	m := newMatcher(nil)
	for name, want := range map[string]string{ // se apuntan sin preguntar
		"sentadila": "back_squat", "sentadiya": "back_squat", "squat barra": "back_squat", "barbel squat": "back_squat", "front swuat": "front_squat",
		"press de banca plano con barra": "bench_press", "press banca plano": "bench_press", "bench pres": "bench_press", "benchpress": "bench_press",
		"press banca plana mancuernas": "dumbbell_bench_press", "press pecho mancuernas": "dumbbell_bench_press", "dumbbell bench": "dumbbell_bench_press",
		"press banca inclinado mancuernas": "incline_dumbbell_press", "jalon al pecho agarre ancho": "lat_pulldown", "jalón agarre ancho": "lat_pulldown",
		"remo barra T": "t_bar_row", "remo mancuernas": "dumbbell_row", "bsrbell row": "barbell_row", "peso muerto rumana": "romanian_deadlift",
		"deadlift romanian": "romanian_deadlift", "peso muerto rumano mancuernas": "dumbbell_rdl", "hip trust": "hip_thrust", "hipthrust": "hip_thrust",
		"prensa 45º": "leg_press", "leg press machine": "leg_press", "extensiones de cuadricep": "leg_extension", "seated leg curls": "seated_leg_curl",
		"gemelo de pie": "standing_calf_raise", "aducor": "hip_adduction_machine", "abdutores": "hip_abduction_machine", "curl biceps barra": "barbell_curl",
		"curl biceps barra z": "ez_bar_curl", "dumbel curl": "dumbbell_curl", "triceps en polea con cuerda": "triceps_pushdown", "elevacion laterales": "lateral_raise",
		"face pulls con cuerda": "face_pull", "plancha copenhage": "copenhagen_plank", "farmer walks": "farmer_carry", "press palof": "pallof_press",
		"arnol press": "arnold_press", "cruces de polea": "cable_fly", "patada triceps": "triceps_kickback", "fondos lastrados": "dip", "dominadas lastradas": "pull_up",
		"curl muñeca inverso": "reverse_wrist_curl", "Flexión de rodilla": "lying_leg_curl", "flexion de rodillas": "lying_leg_curl", "flexiones de rodillas": "w1218", "Flexiones en rodillas": "w1218", "flexiones con rodillas": "w1218", "flexiones rodillas": "w1218", "flexiones apoyando las rodillas": "w1218", "flexiones en rodillas lento": "w1218", "flexion de rodillas en maquina": "lying_leg_curl", "remo en maquina del fondo": "seated_row",
		"bench press incline": "incline_dumbbell_press", "press banco inclinado": "incline_dumbbell_press", "bulgarian split squad": "bulgarian_split_squat", "Press banca (la de siempre)": "bench_press",
		"Bench press (partido)": "bench_press", "Military dumbbell (estabilidad)": "dumbbell_shoulder_press", "Press banca (fraccionado)": "bench_press",
	} {
		if key, how := m.match(name); key != want || how < matchSure {
			t.Errorf("%q: %s (%d), y no %s", name, key, how, want)
		}
	}
	for name, want := range map[string]string{ // estos ya se llaman así
		"Curl en banco predicador": "preacher_curl", "curl banco predicador": "preacher_curl", "curl en banco predicador con mancuerna": "dumbbell_preacher_curl", "curl inverso": "reverse_curl", "press plano con barra": "bench_press",
		"Rotación interna": "w1728", "Flexión de cuello con peso": "w2676", "Estiramiento de cuádriceps": "w2687", "Sentadilla profunda con apoyo": "w2696",
	} {
		if key, how := m.match(name); key != want || how < matchSure {
			t.Errorf("%q: %s (%d), y no %s", name, key, how, want)
		}
	}
	for _, name := range []string{ // pueden ser otro
		"rotacion interna de hombro con mancuerna", "flexion de cuello", "flexión de cuello con resistencia",
		"estiramiento de pecho", "sentadilla profunda", "sentadilla con salto", "sentadilla con pausa", "press militar sentado", "press inclinado en maquina",
		"press banca inclinado", "press de banca inclinado pesado", "press declinado mancuernas", "hip thrust a una pierna", "curl femoral de pie", "elevacion lateral inclinado", "curl martillo en polea", "aductores en polea", "remo polea agarre estrecho",
		"jalón al pecho cerrado", "dominadas con goma", "plancha con rotacion", "extension cuadriceps unilateral", "press frances barra z", "puente de gluteo con barra",
		"press banca (inclinado)", "press banca (inclnado)", "press banca (inclindo)", "press banca (una mano)", "press banca (bola de estabilidad)",
	} {
		if key, how := m.match(name); how != matchLikely || key == "" {
			t.Errorf("%q: %s (%d): tenía que preguntarse", name, key, how)
		}
	}
	for _, name := range []string{"", "   ", "()", "press", "comba", "correr", "hoy poca energía", "cosas raras", "¿?", "remo maquina pecho hombro brazo pierna banco polea barra cuerda disco balon goma cajon"} {
		if key, how := m.match(name); how != matchNone {
			t.Errorf("%q: %s (%d)", name, key, how)
		}
	}
}

// Los nombres de la persona mandan, también con una falta; y uno suyo corto no se queda con lo que
// otro explica mejor.
func TestMatchOwnNames(t *testing.T) {
	m := newMatcher(map[string]string{"squat": "hack_squat", "Maquinón raro": "u3", "press": "machine_chest_press", "Flexión de cuello": "u4",
		"Flexiones con rodillas": "u5", "Máquina al fondo": "u6"})
	m.customs = map[string]customData{"u3": {Name: "Maquinón raro", Kind: "time"}}
	for _, c := range []struct {
		name, key string
		how       matchKind
	}{
		{"Squat", "hack_squat", matchExact},
		{"squats", "back_squat", matchExact}, // del catálogo: eso no lo ha cambiado
		{"maquinon rraro", "u3", matchSure},
		{"maquinonraro", "u3", matchSure},
		{"maquinon raro cuello", "u3", matchLikely},
		{"flexion de cuelo", "u4", matchSure},
		{"flexiones con rodillas lento", "u5", matchSure},
		{"maquina del fondo", "u6", matchSure},
		{"press", "machine_chest_press", matchExact},
		{"press plano banca", "machine_chest_press", matchLikely},
		{"press bancs", "bench_press", matchSure},
	} {
		if key, how := m.match(c.name); key != c.key || how != c.how {
			t.Errorf("%q: %s (%d), y no %s (%d)", c.name, key, how, c.key, c.how)
		}
	}
	if m.kind("u3") != "time" || m.kind("plank") != "time" || m.kind("nada") != "" {
		t.Error("cómo se mide cada uno")
	}
	if key, err := m.ask(" bench_press "); err != nil || key != "bench_press" {
		t.Errorf("por su clave: %q %v", key, err)
	}
	if _, err := m.ask("rotacion interna con mancuerna"); err == nil || !strings.Contains(err.Error(), "Se parece a «") {
		t.Errorf("parecido: %v", err)
	}
}
