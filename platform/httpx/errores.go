package httpx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"homeserver/platform/app"
	"homeserver/platform/ui"
)

// Un error es una página más de la app: dice qué ha pasado y por dónde seguir, sin
// detalles internos ni nada de lo que se pidió. La causa va al log.

type explained struct{ what, text string }

var explanations = map[int]explained{
	http.StatusBadRequest:            {"No se ha entendido", "Lo que ha llegado está incompleto o no es válido. Vuelve atrás e inténtalo otra vez."},
	http.StatusUnauthorized:          {"Hay que entrar", "Esta página es de una cuenta, y no sabemos cuál es la tuya. Entra otra vez."},
	http.StatusForbidden:             {"Esto no es para ti", "Tu cuenta no puede abrir esta página."},
	http.StatusNotFound:              {"Aquí no hay nada", "Puede que se haya borrado, o que el enlace sea antiguo."},
	http.StatusMethodNotAllowed:      {"Aquí no hay nada", "A esta dirección no se llega con un enlace: es la de un formulario."},
	http.StatusRequestEntityTooLarge: {"Es demasiado grande", "Lo que has mandado pasa del tamaño que se admite. Prueba con menos."},
	http.StatusTooManyRequests:       {"Vas muy deprisa", "Espera un momento y prueba otra vez."},
	http.StatusBadGateway:            {"No contesta", "Un servicio del que depende esta página no responde. Prueba dentro de un rato."},
	http.StatusServiceUnavailable:    {"Ahora no puede ser", "El servidor está ocupado. Prueba otra vez dentro de un momento."},
}

func explain(status int) explained {
	if e, ok := explanations[status]; ok {
		return e
	}
	if status < 500 {
		return explanations[http.StatusBadRequest]
	}
	return explained{"Algo ha fallado", "No es cosa tuya, y ha quedado anotado. Prueba otra vez."}
}

// statusError es un fallo de la petición, sin nada que registrar.
type statusError int

func (e statusError) Error() string { return http.StatusText(int(e)) }

// fail responde a lo que devuelve un Handler.
func (s *Site) fail(rw http.ResponseWriter, r *http.Request, err error) {
	var status statusError
	switch {
	case errors.Is(err, app.ErrNotFound):
		s.NotFound(rw, r)
	case app.IsBad(err): // una página que no lo enseña ella (ui.Page.Error)
		s.showError(rw, r, http.StatusBadRequest, err.Error())
	case errors.As(err, &status):
		s.showError(rw, r, int(status), "")
	default:
		s.Fail(rw, r, "", err)
	}
}

// Fail responde a un error interno: la causa, al log, y a la persona, que algo ha
// fallado. op dice qué se estaba haciendo, si la ruta no basta. En el log no van datos de
// nadie: la ruta es el patrón («GET /nota/{id}») y del error se quita lo que lo causó.
func (s *Site) Fail(rw http.ResponseWriter, r *http.Request, op string, err error) {
	if !errors.Is(err, context.Canceled) || r.Context().Err() == nil { // si no, es que se ha ido
		args := []any{"ruta", r.Pattern, "err", app.Cause(err)}
		if op != "" {
			args = append(args, "op", op)
		}
		s.log.Error("web", args...)
	}
	s.showError(rw, r, http.StatusInternalServerError, "")
}

// NotFound responde que eso no está.
func (s *Site) NotFound(rw http.ResponseWriter, r *http.Request) {
	s.showError(rw, r, http.StatusNotFound, "")
}

// showError pinta la página de un error; text es lo que dice la app, si dice algo. A
// quien no espera una página (otra app, un script), la respuesta le va en texto.
func (s *Site) showError(rw http.ResponseWriter, r *http.Request, status int, text string) {
	if ew, ok := rw.(*errorWriter); ok && ew.started {
		return // ya se había respondido: una página detrás de otra no arregla nada
	}
	e := explain(status)
	if text != "" {
		e.text = text
	}
	h := rw.Header()
	for _, k := range []string{"Content-Encoding", "Content-Disposition", "Etag", "Last-Modified", "Content-Length"} {
		h.Del(k)
	}
	h.Set("Cache-Control", "no-store")
	f := &ui.Fallo{What: e.what, Text: e.text, Again: r.Method == http.MethodGet && status >= 500,
		Cerrada: status == http.StatusForbidden && r.Method == http.MethodGet && r.URL.Path == "/"}
	f.Status, f.Title = status, e.what
	s.prepare(r, f)
	var b bytes.Buffer
	if !wantsPage(r) || s.kit.Fallo(&b, f) != nil {
		if ew, ok := rw.(*errorWriter); ok {
			ew.on = false
		}
		http.Error(rw, e.what+". "+e.text, status)
		return
	}
	s.write(rw, &f.Page, &b)
}

// wantsPage dice si quien pide es un navegador que va a enseñar la respuesta.
func wantsPage(r *http.Request) bool {
	mode := r.Header.Get("Sec-Fetch-Mode")
	return strings.Contains(r.Header.Get("Accept"), "text/html") && (mode == "" || mode == "navigate")
}

// errorWriter retiene los errores en texto plano (http.Error, los del propio ServeMux)
// de una página, para que ServeHTTP los enseñe en la carcasa. Todo lo demás pasa tal cual.
type errorWriter struct {
	http.ResponseWriter
	on      bool // quien pide espera una página
	started bool
	status  int // el del error retenido; 0 si no hay
	text    []byte
}

func (w *errorWriter) WriteHeader(status int) {
	if w.started {
		w.ResponseWriter.WriteHeader(status) // que net/http avise de que sobra
		return
	}
	w.started = status >= 200
	if w.on && status >= 400 && strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		w.status = status
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *errorWriter) Write(b []byte) (int, error) {
	if !w.started {
		w.WriteHeader(http.StatusOK)
	}
	if w.status == 0 {
		return w.ResponseWriter.Write(b)
	}
	if room := 512 - len(w.text); room > 0 {
		w.text = append(w.text, b[:min(room, len(b))]...)
	}
	return len(b), nil
}

// ReadFrom conserva el sendfile del servidor de Go (platform/app/server.go).
func (w *errorWriter) ReadFrom(r io.Reader) (int64, error) {
	if !w.started {
		w.WriteHeader(http.StatusOK)
	}
	if w.status == 0 {
		return io.Copy(w.ResponseWriter, r)
	}
	return io.Copy(struct{ io.Writer }{w}, r)
}

// Unwrap es para http.ResponseController.
func (w *errorWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// message es lo que decía el error, si está escrito para la persona: las apps lo ponen
// como una frase, con mayúscula y punto («La foto pesa demasiado.»). Lo demás («error»,
// «404 page not found») es para programas, y se dice con las palabras de aquí.
func (w *errorWriter) message() string {
	text := strings.TrimSpace(string(w.text))
	first, _ := utf8.DecodeRuneInString(text)
	if !unicode.IsUpper(first) || !strings.HasSuffix(text, ".") || !utf8.ValidString(text) || strings.Contains(text, "\n") {
		return ""
	}
	switch text { // las frases de siempre, que dicen menos que las de aquí
	case "No existe.", "Petición no válida.", "El formulario no es válido.", "Acción no válida.", "Algo ha fallado. Prueba otra vez.":
		return ""
	}
	return text
}
