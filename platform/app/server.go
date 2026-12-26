package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// idleTimeout cierra las conexiones sin uso, que si no se quedan abiertas
	// para siempre. Tiene que ser mayor que lo que guarda las suyas la pasarela
	// (90 s, http.DefaultTransport): si la app cerrase antes, la pasarela
	// podría mandar un POST por una conexión recién cerrada y dar un 502.
	idleTimeout = 2 * time.Minute
	// maxHeaderBytes: la pasarela admite 32 KB y añade las suyas.
	maxHeaderBytes = 64 << 10

	// Al parar, runit mata a los 7 s a la app que siga viva (sv restart y
	// force-restart, internal/updater): entre las dos esperas tiene que dar tiempo a
	// salir por su pie.
	drainTime = 6 * time.Second        // acabar las peticiones a medias
	poolClose = 500 * time.Millisecond // cerrar las conexiones a la base
)

// newServer es el servidor HTTP común. No lleva ReadTimeout ni WriteTimeout:
// los plazos de cada petición los pone la pasarela, que sabe qué apps suben y
// bajan ficheros grandes.
func newServer(h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           h,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

// drain deja de aceptar y espera a las peticiones a medias. Las que no acaben a
// tiempo se cortan, y con ello se cancela su contexto: así sueltan la base.
func drain(srv *http.Server, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	err := srv.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		srv.Close()
		return errors.New("había peticiones sin acabar al parar: se han cortado")
	}
	return err
}

// closePool cierra las conexiones a la base, pero no espera más de limit:
// pgxpool aguarda a que se devuelvan todas, y una tarea de fondo puede tener la
// suya mucho rato. Las tareas no se cancelan antes, durante la espera de drain,
// para que puedan acabar lo que tienen a medias; lo que quede lo corta la salida
// del proceso, y PostgreSQL deshace la transacción.
func closePool(closeAll func(), limit time.Duration) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		closeAll()
	}()
	select {
	case <-done:
	case <-time.After(limit):
	}
}

// recoverPanics responde 500 si un handler entra en pánico. Va por dentro de
// guard para ver el patrón de la ruta, que el mux apunta en la petición. show pinta la
// respuesta; nil, una línea de texto.
func recoverPanics(log *slog.Logger, next http.Handler, show http.HandlerFunc) http.Handler {
	if show == nil {
		show = func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "error interno", http.StatusInternalServerError)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tw := &trackedWriter{ResponseWriter: w}
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler {
				panic(v) // cortar la conexión a propósito, no es un fallo
			}
			// El patrón («GET /libros/{id}»), nunca la URL.
			logPanic(log, "pánico en un handler", v, "ruta", r.Pattern)
			if tw.started {
				// La respuesta va a medias: cortar la conexión para que no
				// parezca completa.
				panic(http.ErrAbortHandler)
			}
			h := w.Header()
			for _, k := range []string{"Cache-Control", "Content-Disposition", "Content-Encoding", "Etag", "Last-Modified", "Location", "Set-Cookie"} {
				h.Del(k)
			}
			h.Set("Cache-Control", "no-store")
			show(w, r)
		}()
		next.ServeHTTP(tw, r)
	})
}

// recoverMCP hace lo mismo con las tools: el SDK las ejecuta en otra goroutine,
// donde recoverPanics no llega y un pánico pararía el proceso entero.
func recoverMCP(log *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (res mcp.Result, err error) {
			defer func() {
				if v := recover(); v != nil {
					logPanic(log, "pánico en MCP", v)
					res, err = nil, errors.New("error interno")
				}
			}()
			return next(ctx, method, req)
		}
	}
}

// Safe ejecuta fn y dice si ha acabado bien. Si entra en pánico, lo registra como los
// demás y devuelve false: es para lo que se hace en otra goroutine, donde un pánico se
// lleva el proceso entero, con todas las apps que tenga.
//
//	go func() {
//		defer wg.Done()
//		if !app.Safe(log, "leer un feed", func() { … }) {
//			// lo que haya que apuntar como fallido
//		}
//	}()
func Safe(log *slog.Logger, name string, fn func()) (ok bool) {
	defer func() {
		if v := recover(); v != nil {
			logPanic(log, "pánico en una tarea", v, "tarea", name)
		}
	}()
	fn()
	return true
}

// logPanic registra dónde ha sido el pánico, sin datos de la petición: el
// valor puede llevarlos (un error de la base, un panic(fmt.Sprintf(…))), así
// que solo sale su tipo, salvo en los fallos del propio Go (índice fuera de
// rango, puntero nil), que no los llevan.
func logPanic(log *slog.Logger, msg string, v any, args ...any) {
	what := fmt.Sprintf("%T", v)
	if re, ok := v.(runtime.Error); ok {
		what = re.Error()
	}
	log.Error(msg, append(args, "tipo", what, "pila", panicStack())...)
}

// panicStack son las funciones (sin argumentos) que llevaron al pánico, de
// dentro a fuera. Se llama desde el defer que lo recoge.
func panicStack() string {
	pcs := make([]uintptr, 64)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(1, pcs)])
	var out []string
	inside := false
	for more := true; more && len(out) < 12; {
		var f runtime.Frame
		f, more = frames.Next()
		if f.Function == "runtime.gopanic" {
			// Lo anterior es este propio registro.
			inside, out = true, nil
			continue
		}
		if inside && !strings.HasPrefix(f.Function, "runtime.") {
			out = append(out, fmt.Sprintf("%s (%s:%d)", f.Function, path.Base(f.File), f.Line))
		}
	}
	return strings.Join(out, " < ")
}

// trackedWriter apunta si la respuesta ya ha empezado a salir.
type trackedWriter struct {
	http.ResponseWriter
	started bool
}

func (w *trackedWriter) WriteHeader(code int) {
	if code >= 200 { // los 1xx no son la respuesta
		w.started = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *trackedWriter) Write(b []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(b)
}

// ReadFrom conserva el sendfile del servidor de Go: sin él, cada libro o
// imagen que se sirve pasaría por memoria.
func (w *trackedWriter) ReadFrom(r io.Reader) (int64, error) {
	w.started = true
	return io.Copy(w.ResponseWriter, r)
}

func (w *trackedWriter) Flush() {
	w.started = true
	http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap es para http.ResponseController.
func (w *trackedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
