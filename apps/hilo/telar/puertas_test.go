package telar

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestPrompts(t *testing.T) {
	for nombre, f := range fases {
		if f.modelo == "" || f.salida == 0 || !slices.Contains([]string{"low", "medium", "high"}, f.esfuerzo) {
			t.Errorf("fase %s: %+v", nombre, f)
		}
		for _, p := range f.sistema {
			if prompt(p) == "" {
				t.Errorf("fase %s: el prompt %s está vacío", nombre, p)
			}
		}
	}
	if prompt("arregla") == "" {
		t.Error("falta arregla.txt")
	}
}

var dosSemillas = []Semilla{{"física", "mundo", "Resonance"}, {"lógica", "pensar", "Survivorship bias"}}

const dosPuertas = `{"puertas":[{"pregunta":"¿Por qué tiembla el retrovisor?","pregunta_grande":"¿Qué es vibrar?","porque":"Solo a una velocidad.","campo":"otro","sobra":1},
{"pregunta":"¿Qué falta en una foto de ganadores?","pregunta_grande":"¿Qué no vemos?","porque":"Los que perdieron."}]}`

func TestPuertas(t *testing.T) {
	m := &motorFalso{ia: func(Peticion, int) (string, error) {
		return "Aquí van:\n```json\n" + dosPuertas + "\n```\n¿Quieres más?", nil
	}}
	ps, g, err := nuevo(m).Puertas(t.Context(), PuertasIn{Semillas: dosSemillas, Vistas: []string{"¿Ya vista?"}})
	if err != nil || len(ps) != 2 || ps[1].Semilla != dosSemillas[1] || ps[0].Campo != "física" || g != (Gasto{10, 1}) {
		t.Fatalf("%+v %+v %v", ps, g, err)
	}
	if u := m.pedidos[0].Usuario; !strings.Contains(u, "Survivorship bias") || !strings.Contains(u, "¿Ya vista?") {
		t.Errorf("no se le cuenta todo: %s", u)
	}
}

func TestPuertasQueNoValen(t *testing.T) {
	for nombre, c := range map[string]struct{ sale, motivo string }{
		"falta una":    {`{"puertas":[{"pregunta":"a","pregunta_grande":"b","porque":"c"}]}`, "tenían que ser 2"},
		"falta porque": {strings.Replace(dosPuertas, `"porque":"Los que perdieron."`, `"porque":""`, 1), "a la puerta 2 le falta"},
		"ya vista":     {strings.Replace(dosPuertas, "¿Por qué tiembla el retrovisor?", "¿por que YA?", 1), "ya la ha visto"},
		"repetida":     {strings.Replace(dosPuertas, "¿Por qué tiembla el retrovisor?", "¿Qué falta en una foto de ganadores?", 1), "ya la ha visto"},
		"cortado":      {dosPuertas[:80], "roto o cortado"},
		"sin JSON":     {"Lo siento.", "ningún objeto"},
		"otro tipo":    {`{"puertas":[{"pregunta":7}]}`, "no es del tipo"},
	} {
		t.Run(nombre, func(t *testing.T) {
			// La segunda vez, con el motivo delante, contesta bien.
			m := &motorFalso{ia: func(_ Peticion, vez int) (string, error) {
				if vez == 1 {
					return c.sale, nil
				}
				return dosPuertas, nil
			}}
			in := PuertasIn{Semillas: dosSemillas, Vistas: []string{"¿Por qué ya?"}}
			ps, g, err := nuevo(m).Puertas(t.Context(), in)
			if err != nil || len(ps) != 2 || g != (Gasto{20, 2}) {
				t.Fatalf("%+v %+v %v", ps, g, err)
			}
			if u := m.pedidos[1].Usuario; !strings.Contains(u, c.motivo) {
				t.Errorf("no se le dice por qué: %s", u)
			}
			m = &motorFalso{ia: func(Peticion, int) (string, error) { return c.sale, nil }}
			if ps, g, err := nuevo(m).Puertas(t.Context(), in); !errors.Is(err, ErrIlegible) || len(ps) != 0 || g != (Gasto{20, 2}) {
				t.Errorf("si no aprende: %+v %+v %v", ps, g, err)
			}
		})
	}
}

func TestPuertasSinSemillas(t *testing.T) {
	m := &motorFalso{}
	if ps, g, err := nuevo(m).Puertas(t.Context(), PuertasIn{}); len(ps) != 0 || g != (Gasto{}) || err != nil || len(m.pedidos) != 0 {
		t.Error(ps, g, err)
	}
}

func todos(string) int { return 9000 }

func tamanos(c Camino, n func(string) int) map[string]int {
	out := map[string]int{}
	for _, p := range c.Pasos {
		for _, a := range p.Articulos {
			out[a] = n(a)
		}
	}
	return out
}

func TestCompruebaCamino(t *testing.T) {
	for _, nombre := range []string{"ruta-tiempo", "ruta-animales"} {
		c := lee[Camino](t, nombre)
		if mal := compruebaCamino(c, tamanos(c, todos)); len(mal) > 0 {
			t.Errorf("%s: %q", nombre, mal)
		}
	}
	for nombre, c := range map[string]struct {
		rompe func(*Camino)
		fallo string
	}{
		"puerta con requisitos": {func(c *Camino) { c.Pasos[0].Necesita = []string{"algo"} }, "la puerta (paso 1) no puede necesitar"},
		"idea que nadie cuenta": {func(c *Camino) { c.Pasos[2].Necesita = append(c.Pasos[2].Necesita, "fantasma") }, "necesita «fantasma»"},
		"la explica él mismo":   {func(c *Camino) { c.Pasos[1].Necesita = []string{c.Pasos[1].Explica[0].ID} }, "el paso 2 necesita"},
		"la explica después":    {func(c *Camino) { c.Pasos[1].Necesita = []string{c.Pasos[2].Explica[0].ID} }, "el paso 2 necesita"},
		"cuatro ideas": {func(c *Camino) {
			c.Pasos[1].Explica = append(c.Pasos[1].Explica, Idea{"x", "x"}, Idea{"y", "y"}, Idea{"z", "z"})
		}, "tienen que ser de 1 a 3"},
		"ninguna idea":       {func(c *Camino) { c.Pasos[4].Explica = nil }, "explica 0 ideas"},
		"idea sin id":        {func(c *Camino) { c.Pasos[4].Explica[0].ID = "" }, "sin «id»"},
		"idea repetida":      {func(c *Camino) { c.Pasos[4].Explica[0].ID = c.Pasos[0].Explica[0].ID }, "que ya estaba explicada"},
		"cuatro pasos":       {func(c *Camino) { c.Pasos = c.Pasos[:4] }, "tiene 4 pasos"},
		"ocho pasos":         {func(c *Camino) { c.Pasos = append(c.Pasos, c.Pasos...)[:8] }, "tiene 8 pasos"},
		"sin artículos":      {func(c *Camino) { c.Pasos[3].Articulos = nil }, "el paso 4 no tiene artículos"},
		"artículo inventado": {func(c *Camino) { c.Pasos[3].Articulos[0] = "Nada" }, "no hay artículo «Nada»"},
		"sin pregunta":       {func(c *Camino) { c.Pasos[3].Pregunta = "" }, "al paso 4 le falta"},
		"sin nombre":         {func(c *Camino) { c.Madriguera = "" }, "falta «madriguera»"},
	} {
		t.Run(nombre, func(t *testing.T) {
			r := lee[Camino](t, "ruta-tiempo")
			c.rompe(&r)
			quiere(t, compruebaCamino(r, tamanos(r, func(a string) int {
				if a == "Nada" {
					return 2499
				}
				return 9000
			})), c.fallo)
		})
	}
}

func TestCamino(t *testing.T) {
	bueno := lee[Camino](t, "ruta-tiempo")
	malo := lee[Camino](t, "ruta-tiempo")
	malo.Pasos[0].Necesita = []string{"algo"}
	m := &motorFalso{ia: func(_ Peticion, vez int) (string, error) {
		if vez < 3 {
			return texto(malo), nil
		}
		return texto(bueno), nil
	}}
	in := CaminoIn{Puerta: Puerta{Pregunta: "¿La que eligió?", PreguntaGrande: "¿La grande?"}, Sabe: []Idea{{"id-del-cuaderno", "El calor se mueve."}}}
	c, g, err := nuevo(m).Camino(t.Context(), in)
	if err != nil || len(c.Pasos) != len(bueno.Pasos) || g != (Gasto{30, 3}) {
		t.Fatalf("%+v %v", g, err)
	}
	if c.Pasos[0].Pregunta != "¿La que eligió?" || c.PreguntaGrande != "¿La grande?" {
		t.Errorf("no respeta la puerta elegida: %q, %q", c.Pasos[0].Pregunta, c.PreguntaGrande)
	}
	if u := m.pedidos[0].Usuario; !strings.Contains(u, "El calor se mueve.") || strings.Contains(u, "id-del-cuaderno") {
		t.Errorf("el cuaderno va sin ids: %s", u)
	}
	if u := m.pedidos[2].Usuario; !strings.Contains(u, "la puerta (paso 1) no puede necesitar") || !strings.Contains(u, "TU CAMINO") {
		t.Errorf("no se le dicen los fallos: %s", u)
	}
}

func TestCaminoQueNoSale(t *testing.T) {
	malo := lee[Camino](t, "ruta-tiempo")
	malo.Pasos[1].Necesita = []string{"tema-secreto"}
	m := &motorFalso{ia: func(Peticion, int) (string, error) { return texto(malo), nil }}
	c, g, err := nuevo(m).Camino(t.Context(), CaminoIn{})
	var np *NoPasa
	if !errors.As(err, &np) || len(np.Fallos) != 1 || g.Fases != 3 || len(c.Pasos) != 0 {
		t.Fatalf("%+v %+v %v", c, g, err)
	}
	if strings.Contains(err.Error(), "secreto") {
		t.Errorf("el error cuenta el contenido: %v", err)
	}
}

// Tras tres intentos, un título inventado se quita si al paso le queda otro.
func TestCaminoConUnArticuloQueNoExiste(t *testing.T) {
	r := lee[Camino](t, "ruta-tiempo")
	falso := r.Pasos[1].Articulos[0]
	m := &motorFalso{ia: func(Peticion, int) (string, error) { return texto(r), nil }, existen: func(a string) int {
		if a == falso {
			return 0
		}
		return 9000
	}}
	c, g, err := nuevo(m).Camino(t.Context(), CaminoIn{})
	if err != nil || g.Fases != 3 || slices.Contains(c.Pasos[1].Articulos, falso) || len(c.Pasos[1].Articulos) == 0 {
		t.Fatalf("%+v %v %+v", g, err, c.Pasos)
	}
	m.existen = func(string) int { return 0 }
	if _, _, err := nuevo(m).Camino(t.Context(), CaminoIn{}); err == nil {
		t.Error("sin ningún artículo no hay camino")
	}
}
