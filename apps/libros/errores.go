package libros

import (
	"errors"
	"io/fs"
	"net/url"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// Los errores de Go llevan dentro el dato que los causó: los de red, la URL
// con la búsqueda; los de disco, la ruta con la huella del libro; los de
// PostgreSQL, el valor. Ni el log ni las respuestas deben contar qué lee nadie.

// reason es lo que se escribe de un error en el log.
func reason(err error) string {
	var pg *pgconn.PgError
	var path *fs.PathError
	var link *os.LinkError
	switch {
	case errors.As(err, &pg):
		return strings.TrimSpace("postgres " + pg.Code + " " + pg.TableName + " " + pg.ConstraintName)
	case errors.As(err, &path):
		return path.Op + ": " + path.Err.Error()
	case errors.As(err, &link):
		return link.Op + ": " + link.Err.Error()
	}
	return err.Error()
}

// netReason es un error de http.Client sin la URL que se pidió.
func netReason(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := err.Error()
	if strings.Contains(msg, "Location header") { // cita la dirección de destino
		return "redirección no válida"
	}
	return msg
}

// upstreamText es lo que se cuenta a la persona cuando falla una web de
// fuera; el detalle solo va al log.
func upstreamText(err error) string {
	if errors.Is(err, errBlocked) {
		return errBlocked.Error()
	}
	return errUpstream.Error()
}
