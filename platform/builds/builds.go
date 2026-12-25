// Package builds es builds.json: la huella del código de cada programa de una release.
//
// Las apps y los servicios van en un mismo binario, hs, que cambia en cuanto cambia
// cualquiera de ellos. Comparándolo no se sabe qué ha cambiado; comparando estas
// huellas, sí: dos releases con la misma huella para «gastos» llevan los mismos
// gastos, y no hace falta reiniciarlos (internal/updater/seleccion.go).
//
// El fichero va en la carpeta de la release, al lado de VERSION y de apps.json:
//
//	{"format": 1, "units": {"gastos": "<sha256 en hexadecimal>", …}}
//
// Las huellas las calcula cmd/release, en CI y otra vez en el PC antes de firmar. Aquí
// solo se lee, se comprueba y se compara. Ante la duda no hay huella, y entonces se
// reinicia.
package builds

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
)

const (
	// FileName es el nombre del fichero dentro de la release.
	FileName = "builds.json"
	// Format es la única versión del fichero que se entiende. Con otra, o con un campo
	// que no se conoce, el updater lo reinicia todo.
	Format = 1
	// maxSize es lo que puede medir; de verdad son 2 KB.
	maxSize = 1 << 20
)

var (
	validUnit = patron(`^[a-z][a-z0-9_]{0,30}$`) // como los nombres de las apps
	validID   = patron(`^[0-9a-f]{64}$`)
)

// patron compila una expresión regular la primera vez que se usa: este paquete va en hs,
// que se inicializa entero en cada proceso del móvil.
func patron(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}

// Builds son las huellas de una release. Un *Builds nil vale: no sabe ninguna.
type Builds struct {
	Format int               `json:"format"`
	Units  map[string]string `json:"units"` // app o servicio → huella
}

// New hace el de una release con esas huellas.
func New(units map[string]string) *Builds { return &Builds{Format: Format, Units: units} }

// Parse lee builds.json. Rechaza lo que no entiende.
func Parse(b []byte) (*Builds, error) {
	if len(b) > maxSize {
		return nil, fmt.Errorf("%s: mide %d bytes", FileName, len(b))
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var f Builds
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s: %w", FileName, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%s: hay algo detrás", FileName)
	}
	if err := f.valid(); err != nil {
		return nil, fmt.Errorf("%s: %w", FileName, err)
	}
	return &f, nil
}

// Read lee el de la release que está en dir.
func Read(dir string) (*Builds, error) {
	f, err := os.Open(filepath.Join(dir, FileName))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

// Encode escribe el fichero, si es válido. Los mismos datos dan siempre los mismos
// bytes.
func (b *Builds) Encode() ([]byte, error) {
	if err := b.valid(); err != nil {
		return nil, fmt.Errorf("%s: %w", FileName, err)
	}
	out, err := json.MarshalIndent(b, "", "  ") // los mapas, por orden de clave
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func (b *Builds) valid() error {
	if b.Format != Format {
		return fmt.Errorf("formato %d, y aquí se entiende el %d", b.Format, Format)
	}
	if len(b.Units) == 0 {
		return errors.New("no lleva ninguna huella")
	}
	for _, name := range slices.Sorted(maps.Keys(b.Units)) {
		if !validUnit().MatchString(name) {
			return fmt.Errorf("nombre no válido %q", name)
		}
		if !validID().MatchString(b.Units[name]) {
			return fmt.Errorf("huella no válida de %s: %q", name, b.Units[name])
		}
	}
	return nil
}

// ID es la huella de un programa, vacía si no se sabe.
func (b *Builds) ID(unit string) string {
	if b == nil {
		return ""
	}
	return b.Units[unit]
}

// Same dice si el programa es el mismo en las dos releases. Si no se sabe, no lo es.
func Same(a, b *Builds, unit string) bool {
	id := a.ID(unit)
	return id != "" && id == b.ID(unit)
}

// Changed son, por orden, los programas que no son los mismos en las dos: los que
// cambian, los nuevos y los que ya no están.
func Changed(a, b *Builds) []string {
	var out []string
	for _, f := range []*Builds{a, b} {
		if f == nil {
			continue
		}
		for name := range f.Units {
			if !Same(a, b, name) {
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
