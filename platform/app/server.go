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
)

// newServer es el servidor HTTP común. No lleva ReadTimeout ni WriteTimeout:
// los plazos de cada petición los pone la pasarela, que sabe qué apps suben y
// bajan ficheros grandes.
func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

// recoverPanics responde 500 si un handler entra en pánico. Va por dentro de
// guard para ver el patrón de la ruta, que el mux apunta en la petición.
func recoverPanics(log *slog.Logger, next http.Handler) http.Handler {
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
			http.Error(w, "error interno", http.StatusInternalServerError)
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
