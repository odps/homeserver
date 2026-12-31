// Package telar escribe las lecturas de Hilo: busca puertas, traza el camino de una
// madriguera y redacta cada paso a partir de artículos, contrastándolo antes de darlo por
// bueno. No sabe de personas ni de la base de datos: recibe ideas y temas, y devuelve textos.
package telar

import (
	"context"
	"encoding/json"
)

// Motor es lo que el telar necesita de fuera.
type Motor interface {
	// IA pide al modelo un JSON.
	IA(ctx context.Context, p Peticion) (Respuesta, error)
	// Busca busca en internet; ErrSinBuscador, si no hay con qué.
	Busca(ctx context.Context, q string) ([]Resultado, error)
	// Pagina da el título y el texto de una página.
	Pagina(ctx context.Context, url string) (titulo, texto string, err error)
	// Articulos da los artículos de Wikipedia que existen, en el orden pedido y sin repetir.
	Articulos(ctx context.Context, titulos []string) ([]Articulo, error)
	// Existen dice cuántos bytes tiene cada artículo; 0, no existe.
	Existen(ctx context.Context, titulos []string) ([]int, error)
}

// Peticion es lo que se le pide al modelo. Esfuerzo es low, medium o high.
type Peticion struct {
	Fase     string // para el registro y las cuentas: guion, escribe, contraste…
	Modelo   string
	Esfuerzo string
	Salida   int // tokens como mucho, con los de razonar
	Sistema  string
	Usuario  string
}

type Respuesta struct {
	Texto  string // JSON
	Micros int64  // millonésimas de euro
}

type Resultado struct{ Titulo, URL, Texto string }

// Articulo es uno de Wikipedia. URL lleva a la revisión que se leyó.
type Articulo struct {
	Titulo string `json:"titulo"`
	URL    string `json:"url"`
	Texto  string `json:"-"`
}

// Gasto es lo que ha costado, también cuando algo falla.
type Gasto struct {
	Micros int64
	Fases  int
}

// Semilla es un tema de partida. Tipo es mundo (algo que existe) o pensar (una forma de
// mirar).
type Semilla struct{ Campo, Tipo, Titulo string }

// Puerta es una invitación: la pregunta con la que empezaría una madriguera.
type Puerta struct {
	Pregunta       string  `json:"pregunta"`        // ¿Por qué una hora tiene 60 minutos?
	PreguntaGrande string  `json:"pregunta_grande"` // ¿Qué es el tiempo?
	Porque         string  `json:"porque"`          // una frase que da ganas
	Campo          string  `json:"campo"`
	Semilla        Semilla `json:"semilla"`
}

type PuertasIn struct {
	Semillas []Semilla // una puerta por cada una
	Vistas   []string  // preguntas ya ofrecidas o leídas, para no parecerse
}

type Idea struct {
	ID   string `json:"id"` // minusculas-con-guiones
	Idea string `json:"idea"`
}

type Paso struct {
	N           int      `json:"n"`
	Pregunta    string   `json:"pregunta"`
	DeQueVa     string   `json:"de_que_va"`
	Campo       string   `json:"campo"`
	Explica     []Idea   `json:"explica"`
	Necesita    []string `json:"necesita"`
	DaPorSabido []string `json:"da_por_sabido"`
	DejaAbierta string   `json:"deja_abierta"`
	Articulos   []string `json:"articulos"`
}

// Camino es una madriguera trazada. Los pasos van de 1 en 1.
type Camino struct {
	Madriguera     string `json:"madriguera"`
	PreguntaGrande string `json:"pregunta_grande"`
	Pasos          []Paso `json:"pasos"`
}

type CaminoIn struct {
	Puerta Puerta
	Sabe   []Idea // el cuaderno: puede apoyarse en ello, sin exigirlo
}

type Apoyo struct {
	F    int    `json:"f"` // número de la fuente, desde 1
	Cita string `json:"cita"`
}

type Calculo struct {
	Cifra  string `json:"cifra"`
	Cuenta string `json:"cuenta"`
}

type Parrafo struct {
	Texto    string    `json:"texto"`
	Apoyos   []Apoyo   `json:"apoyos"`
	Calculos []Calculo `json:"calculos"`
}

type Apartado struct {
	Titulo   string    `json:"titulo"`
	Parrafos []Parrafo `json:"parrafos"`
}

type Previa struct {
	Pregunta string   `json:"pregunta"`
	Opciones []string `json:"opciones"` // tres
	Correcta int      `json:"correcta"` // desde 0
	PorQue   string   `json:"por_que"`
}

type Hilo struct {
	Pregunta string `json:"pregunta"`
	PorQue   string `json:"por_que"`
}

type Hilos struct {
	MasAdentro  Hilo `json:"mas_adentro"`
	LaContraria Hilo `json:"la_contraria"`
	Puente      Hilo `json:"puente"`
}

type Palabra struct {
	Palabra string `json:"palabra"`
	Es      string `json:"es"`
}

type Repaso struct {
	Pregunta  string `json:"pregunta"`
	Respuesta string `json:"respuesta"`
}

// Fuente es de dónde sale una lectura. Contraste dice que se usó para comprobarla y no para
// escribirla.
type Fuente struct {
	Titulo    string `json:"titulo"`
	URL       string `json:"url"`
	Contraste bool   `json:"contraste,omitempty"`
}

// Lectura es un paso escrito.
type Lectura struct {
	Titulo     string     `json:"titulo"`
	Entradilla string     `json:"entradilla"`
	Previa     Previa     `json:"pregunta_previa"`
	Antes      string     `json:"antes"` // lo de ayer, en dos frases; vacío en una puerta
	Apartados  []Apartado `json:"apartados"`
	Objecion   Apartado   `json:"objecion"`
	EnTuVida   struct {
		Texto string `json:"texto"`
	} `json:"en_tu_vida"`
	Palabras []Palabra `json:"palabras"`
	Hilos    Hilos     `json:"hilos"`
	Repaso   Repaso    `json:"repaso"`

	Fuentes []Fuente `json:"fuentes"`
	Minutos int      `json:"minutos"`
	// Contrastada es false si no había buscador: se dice en la lectura.
	Contrastada bool `json:"contrastada"`
}

type LecturaIn struct {
	Camino     Camino
	N          int
	Sabe       []Idea   // el cuaderno entero
	OtraPuerta string   // a dónde lleva el puente
	Perdido    []string // títulos de lecturas en las que dijo «me he perdido», las últimas
	// Guardado son las fases que ya se hicieron en un intento cortado, por su nombre; Guarda
	// recibe cada una al acabar. Las dos pueden ser nil.
	Guardado map[string]json.RawMessage
	Guarda   func(fase string, datos json.RawMessage) error
}
