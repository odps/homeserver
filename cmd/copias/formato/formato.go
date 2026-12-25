// Package formato es lo que comparten quien hace las copias en el móvil
// (internal/updater) y quien las comprueba en el PC (cmd/copias).
//
// Una copia son tres cosas, en backups/copias:
//
//	homeserver-AAAAMMDD-HHMM.tar.gz.age    lo que cambia: la base de datos, las
//	    claves, el estado y los ficheros de las apps, cifrado con age
//	homeserver-AAAAMMDD-HHMM.indice.json   en claro: cuánto mide y qué SHA-256
//	    tiene la copia, y qué objetos necesita
//	objetos/<nombre>.age                   los libros, que no cambian nunca: cada
//	    uno una sola vez, cifrado aparte y compartido por todas las copias
//
// El índice va en claro porque el PC recoge, comprueba y poda sin tener a mano
// la clave privada. No cuenta nada: el nombre de un objeto es al azar, no sale
// del libro (con el SHA-256 de un libro conocido se sabría si está). Qué libro es
// cada objeto lo dice el manifiesto, que va dentro de la copia cifrada.
//
// Las copias de antes (sin índice ni manifiesto, con los libros dentro) y la de
// emergencia del 24-12-2026 se siguen leyendo.
package formato

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	// Formato es la versión de Manifiesto y de Indice.
	Formato = 2

	Prefijo      = "homeserver-"
	Sufijo       = ".tar.gz.age"
	SufijoIndice = ".indice.json"
	DirObjetos   = "objetos"

	// Dentro de la copia.
	NombreManifiesto = "MANIFIESTO.json"
	NombreDump       = "homeserver.dump"
	NombreRoles      = "roles.sql"
)

// ReObjeto es el nombre de un objeto: 32 bytes al azar.
var ReObjeto = regexp.MustCompile(`^[0-9a-f]{64}\.age$`)

// ReCopia es el nombre de una copia.
var ReCopia = regexp.MustCompile(`^homeserver-\d{8}-\d{4}\.tar\.gz\.age$`)

// Suma es lo que mide un fichero y su SHA-256.
type Suma struct {
	Tamano int64  `json:"tamano"`
	SHA256 string `json:"sha256"`
}

// Objeto es un fichero cifrado aparte: su nombre en objetos/ y la suma de lo
// cifrado.
type Objeto struct {
	Nombre string `json:"nombre"`
	Suma
}

// Libro es un fichero que va en un objeto.
type Libro struct {
	Ruta   string `json:"ruta"` // como el resto de la copia: data/libros/books/…
	Claro  Suma   `json:"claro"`
	Objeto Objeto `json:"objeto"`
}

// Omitido es una carpeta que no va en la copia porque se puede volver a bajar.
type Omitido struct {
	Ruta     string `json:"ruta"`
	Ficheros int    `json:"ficheros"`
	Bytes    int64  `json:"bytes"`
}

// Manifiesto va dentro de la copia, al final: dice qué tiene que haber.
type Manifiesto struct {
	Formato int       `json:"formato"`
	Creada  time.Time `json:"creada"`
	Version string    `json:"version"`
	// Tablas son las filas de cada una («schema.tabla»), contadas en la misma
	// instantánea que vio pg_dump.
	Tablas map[string]int64 `json:"tablas"`
	// Claves son las huellas de los ficheros de clave (Huella), por su ruta.
	Claves   map[string]string `json:"claves"`
	Ficheros map[string]Suma   `json:"ficheros"` // todos los de la copia, menos este
	Libros   []Libro           `json:"libros"`
	Omitido  []Omitido         `json:"omitido"`
}

// Indice acompaña a la copia, en claro.
type Indice struct {
	Formato int       `json:"formato"`
	Archivo string    `json:"archivo"`
	Creada  time.Time `json:"creada"`
	Suma
	Objetos []Objeto `json:"objetos"`
}

// RutaIndice es el fichero del índice de una copia.
func RutaIndice(copia string) string { return strings.TrimSuffix(copia, Sufijo) + SufijoIndice }

// LeerIndice lee el índice de una copia. Si no lo tiene (es de las de antes), el
// error es os.ErrNotExist.
func LeerIndice(copia string) (Indice, error) {
	var i Indice
	b, err := os.ReadFile(RutaIndice(copia))
	if err != nil {
		return i, err
	}
	if err := json.Unmarshal(b, &i); err != nil {
		return i, fmt.Errorf("índice dañado: %w", err)
	}
	if i.Formato != Formato {
		return i, fmt.Errorf("índice de formato %d: esta versión entiende el %d", i.Formato, Formato)
	}
	for _, o := range i.Objetos {
		if !ReObjeto.MatchString(o.Nombre) {
			return i, fmt.Errorf("índice dañado: objeto %q", o.Nombre)
		}
	}
	return i, nil
}

// EsClave dice si una ruta de la copia es un fichero de clave de 32 bytes
// (platform/seal, apps/agenda/crypt.go).
func EsClave(ruta string) bool {
	return reClave.MatchString(ruta)
}

var reClave = regexp.MustCompile(`^(data/[a-z][a-z0-9_]*|env)/clave-[a-z]+$`)

// Huella identifica una clave sin revelarla: el HMAC de su ruta. La clave son 32
// bytes al azar, así que no se puede probar hasta acertar.
func Huella(ruta string, clave []byte) string {
	m := hmac.New(sha256.New, clave)
	m.Write([]byte("homeserver/copias/huella/" + ruta))
	return hex.EncodeToString(m.Sum(nil)[:8])
}

// SQLTablas da «schema», «tabla» de cada tabla con datos de las apps: las mismas
// que vuelca pg_dump. Las de las extensiones no: las rellena la extensión.
const SQLTablas = `SELECT n.nspname::text, c.relname::text
	FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
	WHERE c.relkind = 'r' AND n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
		AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')
	ORDER BY 1, 2`
