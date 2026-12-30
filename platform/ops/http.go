package ops

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"homeserver/platform/app"
)

const (
	apiPrefix = "/api/v1/"
	maxBody   = 64 << 10
	retryWait = "5" // Retry-After, en segundos
)

// serveAPI atiende POST /api/v1/<op>, que llega por /api/v1/<app>/<op> de la pasarela: ella
// decide quién entra y cuánto (internal/gateway/api.go). Aquí no se fía más que de la
// identidad.
//
// La respuesta se prepara entera antes de escribir nada: un pánico es un error como los
// demás, y no una página de la app ni un JSON a medias.
func (r *Registry) serveAPI(w http.ResponseWriter, req *http.Request) {
	start := time.Now()
	id := requestIDOf(req.Header)
	if id == "" {
		id = strings.ToLower(rand.Text()[:16])
	}
	op := r.find(strings.TrimPrefix(req.URL.Path, apiPrefix))
	name := "?" // lo que venga en la dirección no se registra
	if op != nil {
		name = op.id
	}
	res, err := result{}, error(&Error{Code: codeInternal, Message: "Algo ha fallado. Prueba otra vez."})
	app.Safe(r.env.Log, "la API de "+name, func() { res, err = r.api(w, req, op) })

	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Request-Id", id)
	status, body := http.StatusOK, res.body
	switch {
	case err != nil:
		e, inside := toError(err)
		if inside {
			r.logCause("api", name, id, err)
		}
		status, body = e.Status(), errorBody(e, id)
		switch status {
		case http.StatusServiceUnavailable, http.StatusTooManyRequests:
			h.Set("Retry-After", retryWait)
		case http.StatusMethodNotAllowed:
			h.Set("Allow", http.MethodPost)
		}
	case res.notModified:
		status = http.StatusNotModified
	}
	if err == nil && res.etag != "" {
		h.Set("ETag", res.etag)
	}
	if res.replayed {
		h.Set("Idempotent-Replayed", "true")
	}
	if status != http.StatusNotModified {
		h.Set("Content-Type", mediaJSON)
	}
	w.WriteHeader(status)
	if status != http.StatusNotModified {
		w.Write(body)
	}
	r.logStatus(name, API, id, start, status)
}

// Fail contesta un error como los de una operación. Es para las rutas de la API que no lo son,
// las de los ficheros; what las nombra en el registro.
func (r *Registry) Fail(w http.ResponseWriter, req *http.Request, what string, err error) {
	id := requestIDOf(req.Header)
	e, inside := toError(err)
	if inside {
		r.logCause("api", what, id, err)
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", mediaJSON)
	w.WriteHeader(e.Status())
	w.Write(errorBody(e, id))
}

// errMethod lleva su propio estado: el código es el de un cuerpo que no vale.
var errMethod = &Error{Code: codeInvalid, Message: "Las operaciones se piden con POST.", status: http.StatusMethodNotAllowed}

func (r *Registry) api(w http.ResponseWriter, req *http.Request, op *operation) (res result, err error) {
	ctx, cancel := context.WithTimeout(req.Context(), callLimit)
	defer cancel()
	who := app.User(req)
	switch {
	case !who.IsUser():
		return res, errNobody
	case op == nil:
		return res, app.ErrNotFound
	case !allowed(ctx, op.kind):
		return res, errScope
	case req.Method != http.MethodPost:
		return res, errMethod
	}
	if mt, _, err := mime.ParseMediaType(req.Header.Get("Content-Type")); err != nil || mt != mediaJSON {
		return res, Invalid("", "El cuerpo tiene que ser JSON (Content-Type: application/json).")
	}
	q := &request{op: op, who: who, via: API, in: op.newIn(), match: strings.Join(req.Header.Values("If-None-Match"), ",")}
	if op.kind != Query {
		if keys := req.Header.Values("Idempotency-Key"); len(keys) != 1 || !validKey(keys[0]) {
			return res, errKey
		} else {
			q.key = keys[0]
		}
	}
	http.NewResponseController(w).SetReadDeadline(time.Now().Add(callLimit)) // con un grabador, en los tests, no se puede
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBody))
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return res, &Error{Code: codeTooLarge, Message: "Es demasiado grande: como mucho, 64 KB."}
	} else if err != nil {
		return res, Invalid("", "El cuerpo no ha llegado entero.")
	}
	if _, err = op.inShape.read(body, q.in, false); err != nil {
		return res, err
	}
	if q.raw, err = canonical(body); err != nil {
		return res, err
	}
	return r.run(ctx, q)
}

func allowed(ctx context.Context, k Kind) bool {
	need := Read
	switch k {
	case Command:
		need = WriteScope
	case Destructive:
		need = Delete
	}
	return scopesOf(ctx)&need != 0
}

// errorBody es el JSON de un error.
func errorBody(e *Error, requestID string) []byte {
	type inner struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		Field     string `json:"field,omitempty"`
		Details   any    `json:"details,omitempty"`
		RequestID string `json:"request_id"`
	}
	out := map[string]inner{"error": {e.Code, e.Message, e.Field, e.Details, requestID}}
	b, err := encode(out)
	if err != nil { // Details, que lo pone la app
		out["error"] = inner{Code: e.Code, Message: e.Message, RequestID: requestID}
		b, _ = encode(out)
	}
	return b
}
