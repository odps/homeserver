// Package servicios dice en qué servicio de runit corre cada app, mirando solo el disco.
//
// Una unidad son varias apps en un mismo proceso (units, en deploy/apps.json). Vive en la
// carpeta de runit de su primera app, la anfitriona; las demás conservan la suya, con su
// script de siempre y un fichero down con una marca del updater. Así, un updater anterior a
// las unidades, que quita esa marca y reescribe los scripts, deja otra vez una app por
// proceso sin saber nada de esto. Lo escribe internal/updater; la pasarela lo lee.
package servicios

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Mark es el contenido del down que pone el updater. Cualquier otro (vacío, el de
// sv-disable) es de una persona, y no se toca.
const Mark = "homeserver-updater\n"

// Unit es una unidad de apps.json.
type Unit struct {
	Name string `json:"name"`
	// Apps van en este orden: la primera que esté en marcha es la anfitriona.
	Apps     []string `json:"apps"`
	MemoryMB int      `json:"memory_mb,omitempty"`
}

// Down dice si un servicio tiene un fichero down, y de quién.
type Down int

const (
	Up     Down = iota // sin down: runit lo arranca
	Marked             // lo ha puesto el updater: corre dentro de otro servicio, o está retirada
	Off                // lo ha puesto una persona: apagado a propósito
)

// State mira el down de un servicio. Uno que no se puede leer cuenta como de una persona:
// runit solo mira si está.
func State(svDir, service string) Down {
	b, err := os.ReadFile(filepath.Join(svDir, service, "down"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Up
	case err == nil && string(b) == Mark:
		return Marked
	}
	return Off
}

// Of dice en qué servicio corre la app según el disco: en el suyo si no tiene down; si está
// marcada, en el del primer miembro de su unidad que no lo tenga; "" si no corre en ninguno.
// Las apps retiradas se quitan antes de units.
func Of(svDir string, units []Unit, app string) string {
	switch State(svDir, app) {
	case Up:
		return app
	case Off:
		return ""
	}
	for _, u := range units {
		mine, host := false, ""
		for _, a := range u.Apps {
			mine = mine || a == app
			if host == "" && State(svDir, a) == Up {
				host = a
			}
		}
		if mine {
			return host
		}
	}
	return ""
}
