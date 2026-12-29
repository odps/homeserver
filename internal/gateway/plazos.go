package gateway

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

// Plazos de las peticiones. Son tres cosas distintas:
//
//   - Leer el cuerpo: plazo de lectura de la conexión, y solo si hay cuerpo. En
//     una petición sin él, net/http deja una lectura pendiente para saber si el
//     cliente se va: un plazo ahí la hace fallar a mitad de la respuesta, cancela
//     la petición y deja la conexión inservible para las siguientes.
//   - Responder: un tope por contexto, que corta limpio (504) y no toca la
//     conexión. El plazo de escritura va detrás, para el cliente que no lee.
//   - Los flujos (SSE, WebSocket) no tienen tope: solo un plazo por escritura.
type plazos struct {
	cuerpo      time.Duration // leer el cuerpo en el puerto normal
	respuesta   time.Duration // responder en el puerto normal
	subida      time.Duration // las dos cosas en las rutas que suben ficheros (uploads)
	grande      time.Duration // las dos cosas en las apps con más de 32 MB de max_upload_mb
	sitioCuerpo time.Duration // leer el cuerpo en el puerto propio de una app
	sitio       time.Duration // responder en él y en su MCP (la IA tarda minutos)
	escritura   time.Duration // cada escritura de un flujo
	latido      time.Duration // entre eventos del flujo de prueba (flujo_prueba.go)
	flujo       time.Duration // lo que dura el flujo de prueba
}

var plazosNormales = plazos{
	cuerpo:      time.Minute,
	respuesta:   2 * time.Minute,
	subida:      10 * time.Minute, // 20 MB a 300 kbit/s: datos móviles con mala cobertura
	grande:      30 * time.Minute,
	sitioCuerpo: 10 * time.Minute,
	sitio:       10 * time.Minute,
	escritura:   time.Minute,
	latido:      10 * time.Second,
	flujo:       35 * time.Minute,
}

// margenEscritura deja sitio para enviar el 504 cuando vence el tope.
const margenEscritura = 10 * time.Second

func (g *gateway) limites() plazos {
	if g.plazos != nil {
		return *g.plazos
	}
	return plazosNormales
}

var (
	errPlazo  = errors.New("la petición ha pasado de su plazo")
	errParada = errors.New("la pasarela se está parando")
)

type plazoKey struct{}

// plazo son los plazos de una petición en curso. Solo lo usa la goroutine que
// la atiende, salvo lento: el cuerpo lo lee el transporte, en otra.
type plazo struct {
	rc        *http.ResponseController
	conCuerpo bool
	tope      *time.Timer
	cancelar  context.CancelCauseFunc
	escritura time.Duration
	parada    context.Context // se cierra al parar la pasarela; puede ser nil
	flujo     bool
	lento     atomic.Bool // venció el plazo de leer el cuerpo
	soltar    func() bool // deja de vigilar la parada
}

// conPlazos pone a cada petición sus plazos; elige dice cuáles son.
func (g *gateway) conPlazos(elige func(plazos) (cuerpo, respuesta time.Duration), next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l := g.limites()
		cuerpo, respuesta := elige(l)
		ctx, cancelar := context.WithCancelCause(r.Context())
		defer cancelar(nil)
		p := &plazo{
			rc:        http.NewResponseController(w),
			conCuerpo: r.Body != nil && r.Body != http.NoBody,
			tope:      time.AfterFunc(respuesta, func() { cancelar(errPlazo) }),
			cancelar:  cancelar,
			escritura: l.escritura,
			parada:    g.parada,
		}
		defer p.terminar()
		p.conexion(cuerpo, respuesta)
		if p.conCuerpo {
			r.Body = &cuerpoConPlazo{r.Body, p}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, plazoKey{}, p)))
	})
}

// plazoDe devuelve los plazos de la petición; nil si no pasó por conPlazos.
func plazoDe(r *http.Request) *plazo {
	p, _ := r.Context().Value(plazoKey{}).(*plazo)
	return p
}

// conexion fija los plazos de la conexión. El de lectura lo quita net/http al
// llegar al final del cuerpo (lo comprueba TestRespuestaLentaYConexionReutilizada).
func (p *plazo) conexion(cuerpo, respuesta time.Duration) {
	now := time.Now()
	if p.conCuerpo {
		p.rc.SetReadDeadline(now.Add(cuerpo))
	}
	p.rc.SetWriteDeadline(now.Add(respuesta + margenEscritura))
}

// cuerpoConPlazo apunta si el cuerpo no ha llegado a tiempo, para poder decirlo:
// al que reenvía solo le queda un «context canceled».
type cuerpoConPlazo struct {
	io.ReadCloser
	p *plazo
}

func (c *cuerpoConPlazo) Read(b []byte) (int, error) {
	n, err := c.ReadCloser.Read(b)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		c.p.lento.Store(true)
	}
	return n, err
}

// ampliar da más tiempo a la petición, desde ahora. Hay que llamarla antes de
// leer el cuerpo.
func (p *plazo) ampliar(d time.Duration) {
	if p == nil || !p.tope.Stop() {
		return
	}
	// El tope, algo después: si lo que falta es el cuerpo, que se diga eso.
	p.tope.Reset(d + margenEscritura)
	p.conexion(d, d+margenEscritura)
}

// abrirFlujo quita el tope: la respuesta dura lo que quieran la app y el
// cliente. Al parar la pasarela se corta en el momento, para no agotar la
// espera de los demás; el cliente vuelve a conectar solo.
func (p *plazo) abrirFlujo() {
	if p == nil || p.flujo {
		return
	}
	p.flujo = true
	p.tope.Stop()
	p.rc.SetWriteDeadline(time.Now().Add(p.escritura))
	p.noEsperar()
}

// noEsperar corta la petición en cuanto la pasarela empiece a parar. Es para lo que no pierde
// nada: los flujos, y la app que espera novedades del chat, que vuelve a preguntar sola.
func (p *plazo) noEsperar() {
	if p != nil && p.parada != nil && p.soltar == nil {
		p.soltar = context.AfterFunc(p.parada, func() { p.cancelar(errParada) })
	}
}

func (p *plazo) terminar() {
	p.tope.Stop()
	if p.soltar != nil {
		p.soltar()
	}
	if p.flujo {
		// Para el final de la respuesta, que net/http escribe después.
		p.rc.SetWriteDeadline(time.Now().Add(p.escritura))
	}
}

// escritor renueva en los flujos el plazo de escritura cada vez que se escribe:
// un flujo puede pasar mucho tiempo callado, pero un cliente que no lee no
// retiene la conexión para siempre.
type escritor struct {
	http.ResponseWriter
	p *plazo
}

func (e *escritor) Write(b []byte) (int, error) {
	if e.p != nil && e.p.flujo {
		e.p.rc.SetWriteDeadline(time.Now().Add(e.p.escritura))
	}
	return e.ResponseWriter.Write(b)
}

func (e *escritor) Unwrap() http.ResponseWriter { return e.ResponseWriter }

// esFlujo reconoce las respuestas sin final previsto: los eventos (SSE) y los
// cambios de protocolo (WebSocket).
func esFlujo(resp *http.Response) bool {
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return mt == "text/event-stream" || resp.StatusCode == http.StatusSwitchingProtocols
}

// appNoResponde contesta cuando la app falla (502), pasa del tope (504) o lo que
// se le manda pasa del límite (413) o no llega a tiempo (504; no 408, que algunos
// navegadores repiten solos). r es la petición de quien llama: la que le dan a la
// función es la que iba a la app, ya sin su prefijo.
func (g *gateway) appNoResponde(name string, r *http.Request) func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, _ *http.Request, err error) {
		envio := r.Method == http.MethodPost
		if p := plazoDe(r); p != nil && p.lento.Load() {
			g.log.Warn("subida demasiado lenta", "app", name)
			g.falla(w, r, http.StatusGatewayTimeout, "La subida ha tardado demasiado y no se ha guardado. Prueba con una conexión mejor o con menos archivos a la vez.", fallo{
				What: "La subida ha tardado demasiado", Text: "No se ha guardado. Prueba con una conexión mejor o con menos archivos a la vez."})
			return
		}
		if errors.Is(context.Cause(r.Context()), errPlazo) {
			g.log.Error("la app tarda demasiado", "app", name)
			f := fallo{What: "La app tarda demasiado", Text: "Se ha dejado de esperar su respuesta. Prueba otra vez dentro de un momento."}
			if envio {
				f.Text = "Se ha dejado de esperar su respuesta. Puede que lo que has enviado se guarde igualmente: míralo antes de repetirlo."
			}
			g.falla(w, r, http.StatusGatewayTimeout, "la app tarda demasiado", f)
			return
		}
		var grande *http.MaxBytesError
		if errors.As(err, &grande) {
			g.demasiadoGrande(w, r, grande.Limit)
			return
		}
		switch causa := context.Cause(r.Context()); {
		case errors.Is(causa, errParada):
			g.falla(w, r, http.StatusServiceUnavailable, "", fallo{What: "Se está reiniciando", Sola: true, Text: "Eso tarda unos segundos."})
			return
		case errors.Is(causa, context.Canceled): // se ha ido quien preguntaba: la app no tiene la culpa
		default:
			g.log.Error("app no responde", "app", name, "err", err)
		}
		// Sola, solo si la petición no llegó a la app. Si la aceptó y murió con ella a medias,
		// puede ser lo que la mata: repetirla cada poco tiraría una y otra vez todo su proceso.
		var red *net.OpError
		f := fallo{What: "La app no responde", Sola: errors.As(err, &red) && red.Op == "dial", Text: "Puede que se esté reiniciando, y eso tarda unos segundos."}
		switch {
		case g.apagada(name):
			f = fallo{What: "La app está apagada", Text: "La ha apagado quien lleva el servidor. No vuelve hasta que la encienda."}
		case envio:
			f.Text += " Mira si se ha guardado lo que has enviado antes de repetirlo."
		}
		g.falla(w, r, http.StatusBadGateway, "la app no responde", f)
	}
}
