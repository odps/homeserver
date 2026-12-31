package ops

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"homeserver/platform/app"
)

const (
	callLimit  = 15 * time.Second // una llamada entera, por la API o por la tool
	agentLimit = 10 << 10         // lo que cabe en la respuesta de una tool: el asistente corta a los 12.000
)

// request es una llamada que ya se ha leído.
type request struct {
	op  *operation
	who app.Identity
	via Via
	in  any    // *In
	raw []byte // lo leído: canónico en la API; con los nombres de la API en Agent

	key     string // Idempotency-Key
	match   string // If-None-Match
	outside bool   // la conversación ha leído algo de fuera
}

// result es lo que sale de ella.
type result struct {
	out         any    // Web
	body        []byte // API y Agent
	etag        string
	notModified bool
	replayed    bool
	confirm     *ConfirmMeta // hay que preguntar: no se ha hecho nada
}

// run hace una llamada: una transacción, y otra entera si PostgreSQL ha cortado la primera
// por un interbloqueo (el código de antes de ops toca filas sin el cerrojo).
func (r *Registry) run(ctx context.Context, q *request) (result, error) {
	if !q.who.IsUser() {
		return result{}, errNobody
	}
	if err := q.op.check(q.in); err != nil {
		return result{}, err
	}
	if r.ready != nil {
		if err := r.ready(ctx, q.who.User); err != nil {
			return result{}, err
		}
	}
	now := r.now()
	var res result
	err := retry(func() (err error) {
		res, err = r.once(ctx, q, now)
		return err
	})
	if err != nil {
		return result{}, err
	}
	return res, nil
}

func retry(do func() error) error {
	err := do()
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && (pe.Code == "40P01" || pe.Code == "40001") {
		err = do()
	}
	return err
}

// check mira lo que vale para todas las operaciones.
func (o *operation) check(in any) error {
	v := reflect.ValueOf(in).Elem()
	if o.pageIn != nil {
		if n := v.FieldByIndex(o.pageIn).Interface().(PageIn).Limit; n < 0 || n > maxPage {
			return Invalid("limit", "«limit» va de 1 a 200.")
		}
	}
	// Un id que no tiene su forma no es de ninguna fila. Preguntárselo a PostgreSQL sería
	// un error interno.
	if o.idIn != nil && !isUUID(v.FieldByIndex(o.idIn).String()) {
		return app.ErrNotFound
	}
	return nil
}

// isUUID: como los escribe PostgreSQL, en minúsculas y con guiones.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if dash := i == 8 || i == 13 || i == 18 || i == 23; dash != (c == '-') || !dash && (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// lockOwner es el cerrojo de los datos de una persona, el mismo que toma el disparador de
// sus tablas (note_change). Va lo primero de la transacción y se suelta después de
// confirmarla: así los seq se dan en el orden en que se ven, y quien lee «changes» nunca
// se salta uno que llega tarde.
func lockOwner(ctx context.Context, tx pgx.Tx, owner string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(current_schema() || '|' || $1, 0))`, owner)
	return err
}

// Write es una transacción de escritura de una tarea de fondo, con el cerrojo del dueño.
// do puede ejecutarse dos veces: lo que cambie fuera de tx, que sea al acabar bien Write.
func (r *Registry) Write(ctx context.Context, owner string, do func(ctx context.Context, tx pgx.Tx) error) error {
	return r.WriteOn(ctx, r.env.DB, owner, do)
}

// WriteOn es Write por una conexión propia. Es para lo que una tarea tiene que apuntar mientras la
// app para: app.Serve ya está cerrando env.DB.
func (r *Registry) WriteOn(ctx context.Context, db interface {
	Begin(context.Context) (pgx.Tx, error)
}, owner string, do func(ctx context.Context, tx pgx.Tx) error) error {
	return retry(func() error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			if err := lockOwner(ctx, tx, owner); err != nil {
				return err
			}
			return do(ctx, tx)
		})
	})
}

func (r *Registry) once(ctx context.Context, q *request, now time.Time) (res result, err error) {
	o := q.op
	opts := pgx.TxOptions{}
	if o.kind == Query { // una sola foto: la respuesta y su ETag dicen lo mismo
		opts = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	}
	c := &Call{Who: q.who, Via: q.via, Now: now, reg: r, op: o.id}
	err = pgx.BeginTxFunc(ctx, r.env.DB, opts, func(tx pgx.Tx) error {
		c.Tx = tx
		if o.kind != Query {
			if err := lockOwner(ctx, tx, c.Owner()); err != nil {
				return err
			}
		}
		if q.via == API && o.kind == Query && !o.live {
			at, err := r.position(ctx, tx, c.Owner())
			if err != nil {
				return err
			}
			res.etag = r.etag(q, now, at)
			if res.notModified = etagMatches(q.match, res.etag); res.notModified {
				return nil
			}
		}
		if q.via == API && o.kind != Query {
			body, err := r.replay(ctx, tx, q)
			if err != nil {
				return err
			}
			if body != nil {
				res.body, res.replayed = body, true
				return nil
			}
		}
		if q.via == Agent && (o.kind == Destructive || o.kind == Command && q.outside) {
			res.confirm, err = r.askFirst(ctx, c, q)
			return err
		}
		out, err := o.handle(ctx, c, q.in)
		if err != nil {
			return err
		}
		switch q.via {
		case Web:
			res.out = out
			return nil
		case Agent:
			res.body, err = r.fit(ctx, c, q, out)
			return err
		}
		// El JSON se hace antes de confirmar: si no se puede escribir, no se ha hecho nada.
		if res.body, err = encode(out); err != nil {
			return err
		}
		if o.kind != Query {
			return r.remember(ctx, tx, q, now, res.body)
		}
		if o.live {
			res.etag = `W/"` + r.hash("etag", q.who.User+"\n"+o.id+"\n"+string(res.body)) + `"`
			res.notModified = etagMatches(q.match, res.etag)
		}
		return nil
	})
	if err == nil {
		for _, do := range c.after {
			do()
		}
	}
	return res, err
}

// encode escribe un resultado. Lo guardado por una versión vieja puede llevar texto que no
// es UTF-8: sale con el carácter de sustitución, y no como un error.
func encode(v any) ([]byte, error) {
	return json.Marshal(v, json.Deterministic(true), jsontext.AllowInvalidUTF8(true))
}

// fit deja un resultado como lo ve el modelo, y que quepa. Una lista que no cabe se pide
// otra vez con la mitad: es la misma foto, así que su cursor sigue por donde toca, y el
// JSON sale entero en vez de cortado.
func (r *Registry) fit(ctx context.Context, c *Call, q *request, out any) ([]byte, error) {
	for limit := 0; ; {
		body, err := encode(out)
		if err == nil {
			body, err = q.op.outShape().forAgent(body)
		}
		if err != nil || len(body) <= agentLimit {
			return body, err
		}
		if q.op.pageIn == nil || limit == 1 {
			return nil, app.Bad("Es demasiado: pide menos.")
		}
		in := reflect.New(q.op.in)
		in.Elem().Set(reflect.ValueOf(q.in).Elem())
		page := in.Elem().FieldByIndex(q.op.pageIn).Addr().Interface().(*PageIn)
		if limit == 0 {
			limit = page.Size()
		}
		limit = max(limit/2, 1)
		page.Limit = limit
		if out, err = q.op.handle(ctx, c, in.Interface()); err != nil {
			return nil, err
		}
	}
}

// ---- Errores y registro ----

var (
	errNobody = &Error{Code: codeUnauth, Message: "Hay que entrar con la cuenta de una persona."}
	errScope  = &Error{Code: codeForbidden, Message: "No tienes permiso para eso."}
)

// toError traduce un error al de la API. inside dice que el motivo no se cuenta fuera.
func toError(err error) (e *Error, inside bool) {
	if own, ok := errors.AsType[*Error](err); ok {
		return own, false
	}
	switch {
	case errors.Is(err, app.ErrNotFound):
		return &Error{Code: codeNotFound, Message: "No existe."}, false
	case app.IsBad(err):
		return &Error{Code: codeInvalid, Message: badText(err)}, false
	case unavailable(err):
		return &Error{Code: codeUnavailable, Message: "Ahora mismo no responde. Prueba otra vez en un momento."}, true
	}
	return &Error{Code: codeInternal, Message: "Algo ha fallado. Prueba otra vez."}, true
}

// badText es solo lo que se le dice a la persona, aunque el error lleve más alrededor.
func badText(err error) string {
	bad, _ := errors.AsType[app.Bad](err)
	return string(bad)
}

// unavailable dice si merece la pena repetirlo tal cual dentro de un momento: la base no
// está, no queda una conexión libre o alguien tiene el cerrojo.
func unavailable(err error) bool {
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok {
		switch pe.Code {
		case "55P03", "57014", "40P01", "40001": // esperando el cerrojo, demasiado rato, interbloqueo
			return true
		}
		return strings.HasPrefix(pe.Code, "08") || strings.HasPrefix(pe.Code, "53") || strings.HasPrefix(pe.Code, "57P")
	}
	if _, ok := errors.AsType[*pgconn.ConnectError](err); ok {
		return true
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || pgconn.SafeToRetry(err)
}

// log deja una línea por llamada, sin persona, cuerpo ni resultado.
func (r *Registry) log(op string, via Via, requestID string, start time.Time, err error) {
	status := http.StatusOK
	if err != nil {
		e, _ := toError(err)
		status = e.Status()
	}
	r.logStatus(op, via, requestID, start, status)
}

func (r *Registry) logStatus(op string, via Via, requestID string, start time.Time, status int) {
	args := []any{"op", op, "cara", via.String(), "status", status, "ms", time.Since(start).Milliseconds()}
	if requestID != "" {
		args = append(args, "request_id", requestID)
	}
	r.env.Log.Info("operación", args...)
}

// logCause apunta por qué ha fallado algo que no se cuenta fuera. Que quien llamaba se
// haya ido no es un fallo.
func (r *Registry) logCause(where, op, requestID string, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	r.env.Log.Error(r.env.Name+" "+where, "op", op, "request_id", requestID, "err", app.Cause(err))
}

// requestIDOf es el que ha puesto la pasarela, si tiene su forma: sale en el registro.
func requestIDOf(h http.Header) string {
	id := h.Get("X-Request-Id")
	if len(id) < 8 || len(id) > 64 || !isKey(id) {
		return ""
	}
	return id
}

func isKey(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func letters(s string) int { return utf8.RuneCountInString(s) }
