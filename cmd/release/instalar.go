package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"strings"
)

// Las herramientas que piden la frase de paso no se lanzan desde el código de la
// carpeta del repositorio: ahí puede haber un cambio de otro que se acaba de bajar,
// y se ejecutaría antes de que nadie lo mirara, con la frase y las claves a mano. Se
// guarda una copia ya compilada junto a las claves, en la carpeta que solo abre esta
// cuenta, y se cambia a propósito («release instalar»).
var herramientas = []string{"release", "copias"}

func (a *almacen) herramienta(name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return a.path(name)
}

// instalar compila las herramientas con el código de raiz y las deja con las claves.
func (a *almacen) instalar(c *consola, run ejecutor, raiz string) error {
	if _, err := a.publicas(); err != nil {
		return err
	}
	for _, h := range herramientas {
		dest := a.herramienta(h)
		tmp := dest + ".nueva"
		if _, err := run(raiz, nil, "go", "build", "-trimpath", "-o", tmp, "./cmd/"+h); err != nil {
			return fmt.Errorf("compilar %s: %w", h, err)
		}
		if err := os.Rename(tmp, dest); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	c.printf(`
Guardada en %s una copia de esta herramienta y de la de las copias de seguridad.
Desde ahora, para todo lo que pida la frase, usa esa y no «go run»:

  & "%s" aprobar

`, a.dir, a.herramienta("release"))
	return nil
}

// soloLaGuardada da un error si hay una copia guardada y self no es ella. Lo que evita
// es acostumbrarse a escribir la frase en cualquier sitio: un código malicioso, claro,
// no haría esta comprobación.
func (a *almacen) soloLaGuardada(self string, args []string) error {
	buena, err := os.Stat(a.herramienta("release"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st, err := os.Stat(self); err == nil && os.SameFile(st, buena) {
		return nil
	}
	return fmt.Errorf("la frase de paso solo se escribe en la copia guardada de esta herramienta: & \"%s\" %s", a.herramienta("release"), strings.Join(args, " "))
}
