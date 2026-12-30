package entreno

import (
	"errors"

	"homeserver/platform/app"
)

// Lo escrito para la persona es un app.Bad; lo demás (base de datos, disco, red) se
// registra y no se cuenta. Un app.Bad puede repetir lo que se escribió (un alimento, un
// ejercicio), así que su texto no va al log.

const errInternal = app.Bad("Algo ha fallado. Prueba otra vez.")

// publicMsg es el texto de un error que se puede enseñar; false si es interno.
func publicMsg(err error) (string, bool) {
	var bad app.Bad
	if errors.As(err, &bad) {
		return string(bad), true
	}
	return "", false
}

// private es err para el log.
func private(err error) error {
	if app.IsBad(err) {
		return errors.New("dato no válido")
	}
	return err
}

// logErr registra un error interno (op dice dónde).
// try es la comprobación de un solo campo de un formulario.
type try struct {
	field string
	err   error
}

// badField es el primer campo que no pasa la suya («» si es cosa de varios).
func badField(tries ...try) string {
	for _, t := range tries {
		if t.err != nil {
			return t.field
		}
	}
	return ""
}

func (s *service) logErr(op string, err error) {
	s.log.Error("entreno", "op", op, "err", app.Cause(private(err)))
}
