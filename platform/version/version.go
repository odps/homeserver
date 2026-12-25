// Package version dice qué versión se está ejecutando y cómo se presenta el
// homeserver fuera.
package version

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Version es el tag de la release desde la que corre el proceso, o "dev". No va
// dentro del binario, para que dos releases con el mismo código tengan el mismo:
// se lee del fichero VERSION de la carpeta de la release (<release>/bin/hs →
// <release>/VERSION).
//
// Se lee al cargar el paquete, y no la primera vez que se pide, porque un proceso
// puede seguir en marcha cuando su release ya se ha borrado. Es de las pocas cosas
// que leen un fichero en la inicialización; si no se puede, no pasa nada: "dev".
var Version = current()

const dev = "dev"

func current() string {
	exe, err := os.Executable()
	if err != nil {
		return dev
	}
	return ofRelease(exe)
}

// ofRelease es la versión de la release a la que pertenece un ejecutable, siguiendo
// los enlaces: current → releases/<tag>, y bin/<app> → hs.
func ofRelease(exe string) string {
	exe, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return dev
	}
	bin := filepath.Dir(exe)
	if filepath.Base(bin) != "bin" {
		return dev // un VERSION que ande por ahí no es el de una release
	}
	f, err := os.Open(filepath.Join(filepath.Dir(bin), "VERSION"))
	if err != nil {
		return dev
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxTag+2))
	tag := strings.TrimSpace(string(b))
	if err != nil || !validTag(tag) {
		return dev
	}
	return tag
}

const maxTag = 100

// validTag: es lo que sale en /health, en el log y en las páginas, y lo que el
// updater compara con el tag. Un fichero roto o a medias no es una versión.
func validTag(tag string) bool {
	if tag == "" || len(tag) > maxTag {
		return false
	}
	for _, r := range tag {
		if r <= ' ' || r > '~' {
			return false
		}
	}
	return true
}

// UserAgent es como se presentan las apps ante los servicios de fuera: dice lo
// que es (un cliente automático personal) sin decir de quién. Es el mismo para
// todas, sin URL, nombre ni dominio, y nunca imita a un navegador. En ASCII,
// porque va en una cabecera HTTP.
const UserAgent = "homeserver-personal/1.0 (cliente automatico personal)"
