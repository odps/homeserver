package asistente

import (
	"context"
	"sync"
	"time"
)

// Lo que comparten el núcleo, los transportes, la memoria y la evaluación. Quien dice algo
// (Telegram o la web) hace una entrada; de ella sale un turno, que se guarda antes de
// contestar (cola.go), se resuelve con el modelo (hilo.go) y se contesta por su destino.

// via es por dónde ha llegado un mensaje.
type via string

const (
	viaTelegram via = "telegram"
	viaWeb      via = "web"
)

// entrada es un mensaje de la persona.
type entrada struct {
	Texto     string    // tal como lo ha escrito, con sus datos reales
	Dicho     time.Time // cuándo lo escribió: de aquí salen «hoy» y «mañana»
	Via       via
	IDCliente string           // el mismo mensaje dos veces lleva el mismo; en Telegram, tg:<message_id>
	Etiqueta  string           // buttonLabel, «[foto]», «[PDF: …]»; vacía, un texto escrito
	Partes    []map[string]any // foto o PDF: van al modelo y no se guardan
	Voz       bool             // era una nota de voz
}

// turno es una entrada ya guardada.
type turno struct {
	ID    int64
	Chat  int64
	Dueno string // cuenta de las apps
	entrada
	Oculto  string // Texto como lo ve el modelo y como se guarda: con etiquetas
	Intento int    // 1, la primera vez
}

// destino es por dónde se contesta un turno. Lo que sale en la página va aparte, por los
// eventos, sea cual sea: el de la web casi no hace nada.
type destino interface {
	// empieza avisa de que se está en ello («escribiendo…») hasta que se llame a para.
	empieza(ctx context.Context, t turno) (para func())
	// contesta entrega la respuesta. Con error, la persona no la ha recibido.
	contesta(ctx context.Context, t turno, r respuesta) error
	// falla cuenta que no se ha podido; texto está escrito para la persona. avisos es lo que
	// ya se había recordado, que se queda.
	falla(ctx context.Context, t turno, texto string, avisos []aviso)
}

// respuesta es lo que se le contesta a la persona, con sus datos reales.
type respuesta struct {
	Texto     string
	Opciones  []opcion // las que propone el modelo
	Preguntas []ask    // lo que falta por confirmar (confirmar.go)
	Avisos    []aviso  // lo que dice el programa, no el modelo: «Lo recordaré…»
}

// opcion es un botón. Dato es lo que vuelve al pulsarlo, con etiquetas.
type opcion struct{ Texto, Dato string }

// aviso es una línea del programa con sus botones, cuyos Dato entiende accionMemoria.
type aviso struct {
	Texto   string
	Botones []opcion
}

// enTurno es lo que una herramienta propia puede saber del mensaje que se está contestando.
type enTurno struct {
	turno
	Fuera bool // ya se había leído texto de fuera al hacer la llamada (turnState.tainted)
	Leido bool // en este mensaje ya ha contestado alguna herramienta que no es de la memoria

	mu     sync.Mutex
	avisos []aviso
}

func (e *enTurno) avisa(a aviso) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.avisos = append(e.avisos, a)
}

type enTurnoKey struct{}

func conTurno(ctx context.Context, e *enTurno) context.Context {
	return context.WithValue(ctx, enTurnoKey{}, e)
}

// turnoDe da el turno de una llamada. Fuera de uno (un test) no se sabe qué se ha leído: se
// piensa lo peor.
func turnoDe(ctx context.Context) *enTurno {
	if e, ok := ctx.Value(enTurnoKey{}).(*enTurno); ok {
		return e
	}
	return &enTurno{Fuera: true, Leido: true}
}

// appPropia es la app de lo que pregunta el propio asistente (ask.app): guardar un recuerdo
// después de leer algo de fuera, o borrarlo.
const appPropia = "asistente"

// piezas es el estado de lo nuevo.
type piezas struct {
	ahora   func() time.Time // la evaluación pone otra hora; nil, time.Now
	cola    cola
	directo directo
	rechaza rechazos // lo que no admite el modelo (llm.go)
}

func (a *agent) piezas() *piezas { return &a.nuevo }

// ahora es la hora. Todo lo de esta parte la pide aquí y no a time.Now.
func (a *agent) ahora() time.Time {
	if f := a.nuevo.ahora; f != nil {
		return f()
	}
	return time.Now()
}

// sinTelegram es la conversación de quien aún no ha puesto su ID de Telegram.
const sinTelegram int64 = -1

// conversacion es la única que hay: la de Telegram, también desde la web.
func conversacion(c config) int64 {
	if c.TelegramUser == 0 {
		return sinTelegram
	}
	return c.TelegramUser
}
