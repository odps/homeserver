package ops

import (
	"net/http"

	"homeserver/platform/app"
)

// Los códigos de error de la API. Son parte del contrato: un cliente decide con ellos, y
// con el estado HTTP si ve uno que no conoce.
const (
	codeInvalid     = "invalid_input"
	codeUnauth      = "unauthenticated"
	codeForbidden   = "forbidden"
	codeNotFound    = "not_found"
	codeConflict    = "conflict"
	codeConfirm     = "confirmation_required"
	codeTooLarge    = "payload_too_large"
	codeKeyReused   = "idempotency_key_reused"
	codeRateLimited = "rate_limited"
	codeInternal    = "internal"
	codeUnavailable = "unavailable"
)

// statuses es el estado HTTP de cada código. De aquí salen también los de OpenAPI.
var statuses = map[string]int{
	codeInvalid:     http.StatusBadRequest,
	codeUnauth:      http.StatusUnauthorized,
	codeForbidden:   http.StatusForbidden,
	codeNotFound:    http.StatusNotFound,
	codeConflict:    http.StatusConflict,
	codeConfirm:     http.StatusConflict,
	codeTooLarge:    http.StatusRequestEntityTooLarge,
	codeKeyReused:   http.StatusUnprocessableEntity,
	codeRateLimited: http.StatusTooManyRequests,
	codeInternal:    http.StatusInternalServerError,
	codeUnavailable: http.StatusServiceUnavailable,
}

// Error es un error que la persona puede leer, con lo que un programa necesita para
// decidir: qué clase es, qué campo y, en un conflicto, lo que hay ahora.
type Error struct {
	Code, Message, Field string
	Details              any

	status int // si no es el de su código
}

func (e *Error) Error() string { return e.Message }

// Status es su estado HTTP; 500 si el código no es ninguno de los de arriba.
func (e *Error) Status() int {
	if e.status != 0 {
		return e.status
	}
	if s := statuses[e.Code]; s != 0 {
		return s
	}
	return http.StatusInternalServerError
}

// Unwrap hace que una página lo enseñe como cualquier app.Bad: sin esto, un conflicto en
// un formulario sería un «algo ha fallado».
func (e *Error) Unwrap() error { return app.Bad(e.Message) }

// Invalid es un dato que no vale; field, el campo, como se llama en la entrada.
func Invalid(field, message string) error {
	return &Error{Code: codeInvalid, Message: message, Field: field}
}

// Conflict es que la fila ha cambiado; current, cómo está ahora.
func Conflict(message string, current any) error {
	e := &Error{Code: codeConflict, Message: message}
	if current != nil {
		e.Details = map[string]any{"current": current}
	}
	return e
}
