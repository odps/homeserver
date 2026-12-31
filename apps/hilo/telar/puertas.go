package telar

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"homeserver/platform/textx"
)

// maxVistas son las preguntas ya ofrecidas que se le recuerdan, las últimas.
const maxVistas = 200

// Puertas propone una por semilla, en su orden.
func (t *Telar) Puertas(ctx context.Context, in PuertasIn) ([]Puerta, Gasto, error) {
	if len(in.Semillas) == 0 {
		return nil, Gasto{}, nil
	}
	type semilla struct {
		Titulo string `json:"titulo"`
		Campo  string `json:"campo"`
		Tipo   string `json:"tipo"`
	}
	var pide struct {
		Semillas []semilla `json:"semillas"`
		Vistas   []string  `json:"ya_vistas"`
	}
	for _, s := range in.Semillas {
		pide.Semillas = append(pide.Semillas, semilla{s.Titulo, s.Campo, s.Tipo})
	}
	pide.Vistas = in.Vistas[max(0, len(in.Vistas)-maxVistas):]

	s := t.sesion()
	type respuesta struct {
		Puertas []Puerta `json:"puertas"`
	}
	var sale respuesta
	vale := func(v *respuesta) error {
		if len(v.Puertas) < len(in.Semillas) {
			return fmt.Errorf("tenían que ser %d puertas y había %d", len(in.Semillas), len(v.Puertas))
		}
		v.Puertas = v.Puertas[:len(in.Semillas)]
		vistas := map[string]bool{}
		for _, p := range in.Vistas {
			vistas[llano(p)] = true
		}
		for i, p := range v.Puertas {
			if vacio(p.Pregunta) || vacio(p.PreguntaGrande) || vacio(p.Porque) {
				return fmt.Errorf("a la puerta %d le falta «pregunta», «pregunta_grande» o «porque»", i+1)
			}
			if vistas[llano(p.Pregunta)] {
				return fmt.Errorf("la pregunta de la puerta %d ya la ha visto", i+1)
			}
			vistas[llano(p.Pregunta)] = true
			v.Puertas[i].Semilla, v.Puertas[i].Campo = in.Semillas[i], in.Semillas[i].Campo
		}
		return nil
	}
	err := s.pide(ctx, "puertas", texto(pide), en(&sale, vale))
	return sale.Puertas, s.gasto(), err
}

const (
	intentosCamino = 3
	minPasos       = 5
	maxPasos       = 7
	maxIdeas       = 3
	maxArticulos   = 4
	// Por debajo de estos bytes, un artículo no da para una lectura.
	minArticulo = 2500
)

// Camino traza la madriguera que empieza en una puerta.
func (t *Telar) Camino(ctx context.Context, in CaminoIn) (Camino, Gasto, error) {
	s := t.sesion()
	c, err := t.camino(ctx, s, in)
	if err != nil {
		c = Camino{}
	}
	return c, s.gasto(), err
}

func (t *Telar) camino(ctx context.Context, s *sesion, in CaminoIn) (Camino, error) {
	base := texto(struct {
		Puerta Puerta   `json:"puerta"`
		Sabe   []string `json:"sabe,omitempty"` // sin sus ids, para que no los pida en «necesita»
	}{in.Puerta, ideas(in.Sabe)})
	usuario := base
	tamano := map[string]int{} // de cada artículo, para no preguntar dos veces
	var fallos []string
	for intento := range intentosCamino {
		var c Camino
		err := s.pide(ctx, "camino", usuario, en(&c, func(c *Camino) error {
			if len(c.Pasos) == 0 {
				return errors.New("faltaba «pasos»")
			}
			return nil
		}))
		if err != nil {
			return c, err
		}
		ordena(&c, in.Puerta)
		if err := t.mide(ctx, c, tamano); err != nil {
			return c, err
		}
		fallos = compruebaCamino(c, tamano)
		if len(fallos) > 0 && intento == intentosCamino-1 {
			// Si lo único que falla es algún título, con los otros se puede escribir.
			quitaInexistentes(&c, tamano)
			fallos = compruebaCamino(c, tamano)
		}
		if len(fallos) == 0 {
			return c, nil
		}
		usuario = base + "\n\nTU CAMINO:\n" + texto(c) + "\n\nCorrige estos fallos sin estropear lo demás y devuelve el camino entero:\n- " + strings.Join(fallos, "\n- ")
	}
	return Camino{}, &NoPasa{"el camino", fallos}
}

// ordena pone lo que no decide el modelo: los números y la pregunta que la persona eligió.
func ordena(c *Camino, p Puerta) {
	for i := range c.Pasos {
		paso := &c.Pasos[i]
		paso.N = i + 1
		if len(paso.Articulos) > maxArticulos {
			paso.Articulos = paso.Articulos[:maxArticulos]
		}
	}
	if !vacio(p.Pregunta) {
		c.Pasos[0].Pregunta = p.Pregunta
	}
	if !vacio(p.PreguntaGrande) {
		c.PreguntaGrande = p.PreguntaGrande
	}
}

func (t *Telar) mide(ctx context.Context, c Camino, tamano map[string]int) error {
	var nuevos []string
	for _, p := range c.Pasos {
		for _, a := range p.Articulos {
			if _, ya := tamano[a]; !ya {
				tamano[a] = 0
				nuevos = append(nuevos, a)
			}
		}
	}
	if len(nuevos) == 0 {
		return nil
	}
	n, err := t.m.Existen(ctx, nuevos)
	if err != nil {
		return fmt.Errorf("telar: comprobar los artículos: %w", err)
	}
	if len(n) != len(nuevos) {
		return fmt.Errorf("telar: comprobar los artículos: %d respuestas para %d", len(n), len(nuevos))
	}
	for i, a := range nuevos {
		tamano[a] = n[i]
	}
	return nil
}

func quitaInexistentes(c *Camino, tamano map[string]int) {
	for i := range c.Pasos {
		var quedan []string
		for _, a := range c.Pasos[i].Articulos {
			if tamano[a] >= minArticulo {
				quedan = append(quedan, a)
			}
		}
		if len(quedan) > 0 { // sin ninguno, el fallo tiene que verse
			c.Pasos[i].Articulos = quedan
		}
	}
}

// compruebaCamino dice, para el modelo, por qué un camino no se puede recorrer.
func compruebaCamino(c Camino, tamano map[string]int) (mal []string) {
	di := func(f string, a ...any) { mal = append(mal, fmt.Sprintf(f, a...)) }
	if vacio(c.Madriguera) || vacio(c.PreguntaGrande) {
		di("falta «madriguera» o «pregunta_grande»")
	}
	if n := len(c.Pasos); n < minPasos || n > maxPasos {
		di("tiene %d pasos; tienen que ser de %d a %d", n, minPasos, maxPasos)
	}
	sabe, vistos := map[string]bool{}, map[string]bool{}
	for i, p := range c.Pasos {
		if vacio(p.Pregunta) || vacio(p.DeQueVa) || (i < len(c.Pasos)-1 && vacio(p.DejaAbierta)) {
			di("al paso %d le falta «pregunta», «de_que_va» o «deja_abierta»", p.N)
		}
		if i == 0 && len(p.Necesita) > 0 {
			di("la puerta (paso 1) no puede necesitar nada, y necesita %s", strings.Join(p.Necesita, ", "))
		}
		for _, id := range p.Necesita {
			if !sabe[id] {
				di("el paso %d necesita «%s», que ningún paso anterior explica", p.N, id)
			}
		}
		if n := len(p.Explica); n < 1 || n > maxIdeas {
			di("el paso %d explica %d ideas; tienen que ser de 1 a %d", p.N, n, maxIdeas)
		}
		for _, e := range p.Explica {
			switch {
			case vacio(e.ID) || vacio(e.Idea):
				di("el paso %d tiene en «explica» una idea sin «id» o sin «idea»", p.N)
			case sabe[e.ID]:
				di("el paso %d explica «%s», que ya estaba explicada", p.N, e.ID)
			}
			sabe[e.ID] = true
		}
		if len(p.Articulos) == 0 {
			di("el paso %d no tiene artículos", p.N)
		}
		for _, a := range p.Articulos {
			if tamano[a] < minArticulo && !vistos[a] {
				vistos[a] = true
				di("no hay artículo «%s» en la Wikipedia en inglés, o es muy corto", a)
			}
		}
	}
	return mal
}

func ideas(is []Idea) (out []string) {
	is = is[max(0, len(is)-maxSabe):]
	for _, i := range is {
		out = append(out, i.Idea)
	}
	return out
}

func vacio(s string) bool { return strings.TrimSpace(s) == "" }

// llano deja un texto en sus palabras, sin mayúsculas, tildes ni signos: es como se compara
// una cita con su artículo.
func llano(s string) string { return strings.Join(textx.Words(s), " ") }
