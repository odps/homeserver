package app

import (
	"errors"
	"io/fs"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Los dos errores que una app puede enseñar. Los demás no salen de ella: la web
// (platform/httpx) y las tools (AddTool) los registran y dicen que algo ha fallado.

// ErrNotFound es que lo que se pide no está, o es de otra persona, que se dice igual.
var ErrNotFound = errors.New("no existe")

// Bad es lo que hay que corregir de lo que ha escrito la persona, dicho para ella:
//
//	return app.Bad("Falta la fecha.")
type Bad string

func (e Bad) Error() string { return string(e) }

// IsBad dice si err es de lo que ha escrito la persona.
func IsBad(err error) bool {
	var bad Bad
	return errors.As(err, &bad)
}

// Cause es el texto de un error para el registro, sin el valor que lo causó: los de
// PostgreSQL, los de red, los de ficheros y los de conversión lo llevan dentro («parsing
// "…"»), y puede ser un concepto, una búsqueda o un nombre.
func Cause(err error) string { return hide(err, err.Error()) }

func hide(err error, text string) string {
	safe := ""
	switch e := err.(type) {
	case *pgconn.PgError:
		safe = strings.Join(strings.Fields("SQLSTATE "+e.Code+" "+e.TableName+" "+e.ColumnName+" "+e.ConstraintName), " ")
	case *url.Error:
		safe = e.Op + ": " + Cause(e.Err)
	case *fs.PathError:
		safe = e.Op + ": " + Cause(e.Err)
	case *strconv.NumError:
		safe = "strconv." + e.Func + ": " + e.Err.Error()
	case *time.ParseError:
		safe = "fecha no válida"
	case interface{ Unwrap() []error }:
		for _, inner := range e.Unwrap() {
			text = hide(inner, text)
		}
		return text
	default:
		if inner := errors.Unwrap(err); inner != nil {
			return hide(inner, text)
		}
		return text
	}
	return strings.ReplaceAll(text, err.Error(), safe)
}
