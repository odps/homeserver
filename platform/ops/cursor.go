package ops

import (
	"encoding/base64"
	"errors"
	"fmt"
)

// El cursor de una lista es la posición de la última fila, cifrada con la clave de la app.
// De quién es, la operación y el filtro van atados al cifrado: con otro no se abre.

func (c *Call) cursorContext(scope string) (string, error) {
	if c.reg == nil {
		return "", errors.New("ops: una Call que no ha hecho el motor no tiene cursores")
	}
	return fmt.Sprintf("%s/cursor %q %q %q", c.reg.env.Name, c.Owner(), c.op, scope), nil
}

// OpenCursor lee en pos la posición que guardó NextCursor. Vacío, no toca pos.
func (c *Call) OpenCursor(cursor, scope string, pos any) error {
	if cursor == "" {
		return nil
	}
	what, err := c.cursorContext(scope)
	if err != nil {
		return err
	}
	bad := Invalid("cursor", "Esa página ya no vale: empieza otra vez.")
	if !isKey(cursor) { // a base64 le dan igual los saltos de línea que haya en medio
		return bad
	}
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	if err != nil || c.reg.env.Box.OpenJSON(what, sealed, pos) != nil {
		return bad
	}
	return nil
}

// NextCursor cifra la posición por la que seguir. scope es el filtro de la lista: el
// cursor de un mes no sirve para otro.
func (c *Call) NextCursor(scope string, pos any) (string, error) {
	what, err := c.cursorContext(scope)
	if err != nil {
		return "", err
	}
	sealed, err := c.reg.env.Box.SealJSON(what, pos)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}
