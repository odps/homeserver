package telar

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"homeserver/platform/app"
	"homeserver/platform/textx"
)

// La lupa mira la lectura frase por frase, un trozo cada vez. Pedirle al modelo «lo que esté
// mal» de una lectura entera dejaba pasar cuatro de los seis errores graves que se conocían;
// obligado a decir de cada frase qué afirma y qué sabe él de eso, uno.
const (
	lupasALaVez  = 3 // el motor atiende cuatro, y a la vez va el lector
	maxSospechas = 40
	maxAviso     = 20 // las que llegan a quien reescribe sin pasar por el juez
)

type frase struct {
	Frase    string `json:"frase"`
	AlPie    string `json:"al_pie"`
	Realidad string `json:"realidad"`
	Juicio   string `json:"juicio"` // bien, falso, enganoso o sin_saber
	Importa  int    `json:"importa"`
	Busqueda string `json:"busqueda"`
	Arreglo  string `json:"arreglo"`
}

// sospecha es lo que se cuenta de una frase a quien la tiene que juzgar o arreglar.
type sospecha struct {
	N        int    `json:"n"`
	Frase    string `json:"frase"`
	Realidad string `json:"realidad"`
	Juicio   string `json:"juicio"`
	Arreglo  string `json:"arreglo"`
}

// trozos parte la lectura en apartados, cada párrafo con las citas en las que se apoya: ahí se
// ven las traducciones malas. El último lleva lo que no es el cuerpo, y de la pregunta previa
// solo la respuesta buena: las otras son falsas a propósito.
func trozos(l Lectura) []string {
	type parrafo struct {
		Texto    string    `json:"texto"`
		Citas    []string  `json:"citas"`
		Calculos []Calculo `json:"calculos,omitempty"`
	}
	type apartado struct {
		De       string    `json:"de"`
		Titulo   string    `json:"titulo"`
		Parrafos []parrafo `json:"parrafos"`
	}
	var out []string
	for _, a := range append(slices.Clone(l.Apartados), l.Objecion) {
		t := apartado{De: l.Titulo, Titulo: a.Titulo}
		for _, p := range a.Parrafos {
			q := parrafo{Texto: p.Texto, Citas: []string{}, Calculos: p.Calculos}
			for _, x := range p.Apoyos {
				q.Citas = append(q.Citas, x.Cita)
			}
			t.Parrafos = append(t.Parrafos, q)
		}
		if len(t.Parrafos) > 0 {
			out = append(out, texto(t))
		}
	}
	buena := ""
	if c := l.Previa.Correcta; c >= 0 && c < len(l.Previa.Opciones) {
		buena = l.Previa.Opciones[c]
	}
	return append(out, texto(map[string]any{
		"titulo": l.Titulo, "entradilla": l.Entradilla, "antes": l.Antes, "en_tu_vida": l.EnTuVida, "palabras": l.Palabras,
		"hilos": l.Hilos, "repaso": l.Repaso,
		"pregunta_previa": map[string]string{"pregunta": l.Previa.Pregunta, "respuesta": buena, "por_que": l.Previa.PorQue},
	}))
}

// lupa da las frases que no están claras, de peor a mejor. Cada trozo se guarda por su cuenta,
// con clave delante. Entera dice si se han podido mirar todos.
func (s *sesion) lupa(ctx context.Context, clave string, l Lectura) (fs []frase, entera bool, err error) {
	ts := trozos(l)
	hay, errs := make([][]frase, len(ts)), make([]error, len(ts))
	turno := make(chan struct{}, lupasALaVez)
	var wg sync.WaitGroup
	for i, t := range ts {
		wg.Add(1)
		errs[i] = errPanico
		go func() {
			defer wg.Done()
			turno <- struct{}{}
			defer func() { <-turno }()
			app.Safe(s.log, "mirar una lectura frase por frase", func() {
				hay[i], errs[i] = hecha(s, fmt.Sprintf("%s-%d", clave, i+1), t, func() ([]frase, error) { return s.mira(ctx, t) })
			})
		}()
	}
	wg.Wait()
	entera = true
	for i, err := range errs {
		if errors.Is(err, ErrFiltro) {
			errs[i], entera = nil, false
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, false, err
	}
	out := slices.Concat(hay...)
	slices.SortStableFunc(out, func(a, b frase) int { return cmp.Compare(b.peso(), a.peso()) })
	return out, entera, nil
}

func (f frase) peso() int {
	if f.Juicio == "falso" {
		return 10 + f.Importa
	}
	return f.Importa
}

// grave es lo que no se puede publicar.
func (f frase) grave() bool { return f.Juicio == "falso" && f.Importa >= 2 || f.Importa >= 3 }

func (s *sesion) mira(ctx context.Context, trozo string) ([]frase, error) {
	type respuesta struct {
		Frases *[]frase `json:"frases"`
	}
	var r respuesta
	err := s.pide(ctx, "lupa", trozo, en(&r, func(r *respuesta) error {
		if r.Frases == nil {
			return errors.New("faltaba «frases»")
		}
		return nil
	}))
	if err != nil {
		return nil, err
	}
	// De las que están bien no hace falta guardar nada.
	out := []frase{}
	for _, f := range *r.Frases {
		f.Juicio = textx.Fold(f.Juicio)
		if f.Juicio != "bien" && f.Importa > 0 && !vacio(f.Frase) {
			out = append(out, f)
		}
	}
	return out, nil
}

func sospechas(fs []frase) []sospecha {
	out := make([]sospecha, 0, len(fs))
	for i, f := range fs {
		out = append(out, sospecha{i + 1, f.Frase, f.Realidad, f.Juicio, f.Arreglo})
	}
	return out
}
