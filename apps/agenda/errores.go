package agenda

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"

	"github.com/emersion/go-imap/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
	"homeserver/platform/netguard"
)

// Errores: a la persona le llega un texto escrito para ella, nunca el de la
// base de datos, el del servidor de correo ni el de una biblioteca. Al log va
// el tipo de fallo, sin los datos: el texto de un error puede llevar una
// dirección, un asunto o una ciudad.

// userError es un error con un texto que la persona puede leer: una
// validación o un fallo explicado. cause es lo que hay debajo (o nil).
type userError struct {
	msg    string
	format string // el texto sin los datos: es lo que va al log
	cause  error
}

func (e *userError) Error() string { return e.msg }
func (e *userError) Unwrap() error { return e.cause }

// userErr es fmt.Errorf para los textos que se enseñan (sin %w).
func userErr(format string, args ...any) error {
	return &userError{msg: fmt.Sprintf(format, args...), format: format}
}

// userCause explica un error interno con un texto fijo.
func userCause(cause error, msg string) error {
	return &userError{msg: msg, format: msg, cause: cause}
}

const genericError = "Algo ha fallado en el servidor. Inténtalo de nuevo en un momento."

// publicError es el texto de un error para la persona.
func publicError(err error) string {
	var ue *userError
	if errors.As(err, &ue) {
		return ue.msg
	}
	return genericError
}

// explain es publicError y, además, apunta en el log lo que no sea una simple
// validación. what dice qué se estaba haciendo.
func explain(log *slog.Logger, what string, err error) string {
	var ue *userError
	if !errors.As(err, &ue) || ue.cause != nil {
		log.Warn(what, "fallo", errKind(err))
	}
	return publicError(err)
}

// addTool registra una tool. Es app.AddTool con los errores de aquí: el texto escrito
// para la persona pasa tal cual y del resto solo llega al log el tipo de fallo, porque
// el texto de un error de la agenda puede llevar una dirección o un asunto.
func addTool[In, Out any](env *app.Env, t *mcp.Tool, h func(ctx context.Context, who app.Identity, in In) (Out, error)) {
	app.AddTool(env, t, func(ctx context.Context, who app.Identity, in In) (Out, error) {
		out, err := h(ctx, who, in)
		var ue *userError
		switch {
		case errors.As(err, &ue):
			err = app.Bad(explain(env.Log, "tool "+t.Name, err))
		case err != nil:
			err = errors.New(errKind(err))
		}
		return out, err
	})
}

// statusError es la respuesta de otra app del servidor cuando no es un 200.
type statusError struct {
	app  string
	code int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s: %d %s", e.app, e.code, http.StatusText(e.code))
}

var plainCode = lazyRe(`^[A-Za-z0-9_-]{1,40}$`)

// codeOnly deja pasar un código de error que viene de fuera solo si tiene
// pinta de código.
func codeOnly(s string) string {
	if plainCode().MatchString(s) {
		return s
	}
	return "?"
}

// errKind describe un error para el log sin su texto.
func errKind(err error) string {
	if err == nil {
		return "ninguno"
	}
	var (
		ue *userError
		pg *pgconn.PgError
		pc *pgconn.ConnectError
		im *imap.Error
		ms *msError
		st *statusError
		dn *net.DNSError
		ne net.Error
		oe *net.OpError
		ce *tls.CertificateVerificationError
		ua x509.UnknownAuthorityError
		hn x509.HostnameError
	)
	if errors.As(err, &ue) {
		if ue.cause == nil {
			return ue.format
		}
		return ue.format + " (" + errKind(ue.cause) + ")"
	}
	switch {
	case errors.Is(err, netguard.ErrBlocked):
		return "dirección de la red local"
	case errors.As(err, &pg):
		return "base de datos: SQLSTATE " + codeOnly(pg.Code)
	case errors.As(err, &pc):
		return "base de datos: sin conexión"
	case errors.As(err, &im):
		return "IMAP " + codeOnly(string(im.Type)) + " " + codeOnly(string(im.Code))
	case errors.As(err, &ms):
		return "Microsoft " + codeOnly(ms.Code)
	case errors.As(err, &st):
		return fmt.Sprintf("HTTP %d", st.code)
	case errors.Is(err, context.Canceled):
		return "cancelado"
	case errors.As(err, &dn):
		return "DNS"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "tiempo agotado"
	case errors.As(err, &ce), errors.As(err, &ua), errors.As(err, &hn):
		return "certificado TLS"
	case errors.As(err, &oe):
		return "red: " + codeOnly(oe.Op)
	}
	// El tipo del error de más adentro, que es el que dice algo.
	for {
		in := errors.Unwrap(err)
		if in == nil {
			return fmt.Sprintf("%T", err)
		}
		err = in
	}
}
