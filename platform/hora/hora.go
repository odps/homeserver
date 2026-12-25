// Package hora tiene la hora de Madrid, que es la de las personas que usan el
// homeserver: la del móvil puede ser otra. Está aquí, y no en cada app, porque
// cargarla lee ficheros y todas las apps van en el mismo binario: así se hace una
// vez por proceso y no quince.
package hora

import (
	"time"
	_ "time/tzdata" // aunque el sistema no tenga zonas
)

// Madrid no cambia nunca. En una app: var madrid = hora.Madrid.
var Madrid = func() *time.Location {
	if l, err := time.LoadLocation("Europe/Madrid"); err == nil {
		return l
	}
	return time.FixedZone("CET", 3600)
}()
