// Package firma define release.json, la lista de lo que lleva una release, y su
// firma. La firma es la aprobación del despliegue: CI solo deja borradores, la
// persona los comprueba y firma en su PC (cmd/release) y el updater no instala
// nada que no lleve su firma. Así, quien entre en GitHub no puede desplegar.
//
// La firma es ed25519 sobre «homeserver-release-v1\n» y, detrás, los bytes exactos
// de release.json; release.json.sig son sus 64 bytes, sin codificar. Sin Go se
// comprueba con OpenSSL 3 (la clave pública en PEM es «MCowBQYDK2VwAyEA» seguido
// del base64 de claves.go):
//
//	{ printf 'homeserver-release-v1\n'; cat release.json; } > mensaje
//	openssl pkeyutl -verify -pubin -inkey clave.pem -rawin -in mensaje -sigfile release.json.sig
package firma

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	ManifestName = "release.json"
	SigName      = "release.json.sig"

	// Format es la versión de release.json que se escribe y la única que se
	// admite. Los campos desconocidos se rechazan, así que para añadir uno hay
	// que desplegar primero un updater que lo entienda.
	Format = 1

	// MaxManifest es lo que puede medir release.json. Quien lo descarga corta ahí.
	MaxManifest = 1 << 20

	// context separa esta firma de cualquier otra que se haga con la misma clave
	// (la de prueba de «release ensayo-claves», por ejemplo).
	context = "homeserver-release-v1\n"
)

var (
	ErrUnsigned     = errors.New("la release no está firmada")
	ErrBadSignature = errors.New("la firma de la release no es válida")
	ErrBadManifest  = errors.New("release.json no es válido")
)

// Artifact es un fichero con su contenido.
type Artifact struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	// Size en bytes. 0 solo en los de Vendor: apps.json no lo dice.
	Size int64 `json:"size"`
}

// Migration es una migración de la base de datos de una app.
type Migration struct {
	File string `json:"file"`
	// Class: «expand» añade y la versión anterior sigue funcionando; «data»
	// reescribe datos; «contract» borra o restringe; vacía si no se sabe.
	Class  string `json:"class"`
	SHA256 string `json:"sha256"`
}

// Manifest es release.json.
type Manifest struct {
	Format  int       `json:"format"`
	Tag     string    `json:"tag"`
	Commit  string    `json:"commit"`
	Created time.Time `json:"created"`
	// MinFrom es la versión más antigua desde la que se puede pasar a esta; vacío,
	// desde cualquiera.
	MinFrom   string     `json:"min_from"`
	Artifacts []Artifact `json:"artifacts"`
	// Units: nombre del binario → SHA-256 del de android/arm64.
	Units map[string]string `json:"units"`
	// Migrations: app → sus migraciones, por orden de fichero.
	Migrations map[string][]Migration `json:"migrations"`
	// Vendor son los paquetes de otros repositorios que instala esta release, con
	// «repo/tag/fichero» como nombre (VendorName).
	Vendor []Artifact `json:"vendor"`
}

var (
	validTag    = patron(`^v([0-9]{8}\.[0-9]{6})-([0-9a-f]{7,40})$`)
	validCommit = patron(`^[0-9a-f]{40}$`)
	validSHA    = patron(`^[0-9a-f]{64}$`)
	validFile   = patron(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	validVendor = patron(`^[A-Za-z0-9-]{1,39}(/[A-Za-z0-9][A-Za-z0-9._-]{0,99}){3}$`)
)

// patron compila una expresión regular la primera vez que se usa: este paquete va en hs,
// que se inicializa entero en cada proceso del móvil, y solo el updater las necesita.
func patron(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}

// VendorName es el nombre en Vendor del paquete asset de la release tag de repo.
func VendorName(repo, tag, asset string) string { return repo + "/" + tag + "/" + asset }

// Verify comprueba la firma de release.json con cualquiera de las claves y, solo
// si vale, lo lee. Sin claves no hay firma que valga: durante la transición es
// quien llama el que decide, con len(PublicKeys()) == 0, usar Parse.
func Verify(manifest, sig []byte, keys []PublicKey) (*Manifest, error) {
	if len(sig) == 0 {
		return nil, ErrUnsigned
	}
	if len(manifest) > MaxManifest {
		return nil, fmt.Errorf("%w: mide %d bytes", ErrBadManifest, len(manifest))
	}
	for _, k := range keys {
		if len(k.Key) == ed25519.PublicKeySize && ed25519.Verify(k.Key, message(manifest), sig) {
			return Parse(manifest)
		}
	}
	return nil, ErrBadSignature
}

// Sign firma los bytes exactos de release.json. Lo usan cmd/release y los tests.
func Sign(manifest []byte, key ed25519.PrivateKey) []byte {
	return ed25519.Sign(key, message(manifest))
}

func message(manifest []byte) []byte { return append([]byte(context), manifest...) }

// Parse lee release.json sin mirar la firma. Rechaza lo que no entiende: campos de
// más, otro formato, algo detrás o nombres que no sean de fichero.
func Parse(b []byte) (*Manifest, error) {
	if len(b) > MaxManifest {
		return nil, fmt.Errorf("%w: mide %d bytes", ErrBadManifest, len(b))
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadManifest, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%w: hay algo detrás", ErrBadManifest)
	}
	if err := m.valid(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadManifest, err)
	}
	return &m, nil
}

// Encode escribe release.json, si es válido.
func (m *Manifest) Encode() ([]byte, error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	if _, err := Parse(b); err != nil {
		return nil, err
	}
	return b, nil
}

func (m *Manifest) valid() error {
	if m.Format != Format {
		return fmt.Errorf("formato %d, esperaba %d", m.Format, Format)
	}
	if _, ok := TagTime(m.Tag); !ok {
		return fmt.Errorf("tag %q", m.Tag)
	}
	// El tag acaba en el commit: que no digan cosas distintas.
	if !validCommit().MatchString(m.Commit) || !strings.HasPrefix(m.Commit, m.Tag[strings.LastIndexByte(m.Tag, '-')+1:]) {
		return fmt.Errorf("el commit %q no es el del tag %s", m.Commit, m.Tag)
	}
	if m.Created.IsZero() {
		return errors.New("sin fecha")
	}
	if _, ok := TagTime(m.MinFrom); m.MinFrom != "" && !ok {
		return fmt.Errorf("min_from %q", m.MinFrom)
	}
	if len(m.Artifacts) == 0 {
		return errors.New("sin ficheros")
	}
	seen := map[string]bool{}
	for _, a := range m.Artifacts {
		if !validFile().MatchString(a.Name) || !validSHA().MatchString(a.SHA256) || a.Size <= 0 || seen[a.Name] {
			return fmt.Errorf("fichero %q", a.Name)
		}
		seen[a.Name] = true
	}
	for name, sum := range m.Units {
		if !validFile().MatchString(name) || !validSHA().MatchString(sum) {
			return fmt.Errorf("binario %q", name)
		}
	}
	for app, list := range m.Migrations {
		if !validFile().MatchString(app) {
			return fmt.Errorf("migraciones de %q", app)
		}
		for _, mg := range list {
			if !validFile().MatchString(mg.File) || !validSHA().MatchString(mg.SHA256) || !ValidClass(mg.Class) {
				return fmt.Errorf("migración %q de %s", mg.File, app)
			}
		}
	}
	for _, a := range m.Vendor {
		if !validVendor().MatchString(a.Name) || !validSHA().MatchString(a.SHA256) || a.Size < 0 || seen[a.Name] {
			return fmt.Errorf("paquete %q", a.Name)
		}
		seen[a.Name] = true
	}
	return nil
}

// ValidClass indica si c es una clase de migración, incluida la vacía («no se sabe»).
func ValidClass(c string) bool { return c == "" || c == "expand" || c == "data" || c == "contract" }

// Check comprueba un fichero descargado, de Artifacts o (con su VendorName) de
// Vendor, contra lo que dice release.json.
func (m *Manifest) Check(name string, size int64, sha256 string) error {
	for _, list := range [][]Artifact{m.Artifacts, m.Vendor} {
		for _, a := range list {
			if a.Name != name {
				continue
			}
			if a.Size != 0 && a.Size != size {
				return fmt.Errorf("%s mide %d bytes y release.json dice %d", name, size, a.Size)
			}
			if a.SHA256 != sha256 {
				return fmt.Errorf("SHA-256 de %s: %s, y release.json dice %s", name, sha256, a.SHA256)
			}
			return nil
		}
	}
	return fmt.Errorf("release.json no incluye %s", name)
}

// TagTime es la fecha de un tag de CI, vAAAAMMDD.HHMMSS-commit, en UTC. ok es
// falso si no tiene esa forma.
func TagTime(tag string) (t time.Time, ok bool) {
	p := validTag().FindStringSubmatch(tag)
	if p == nil {
		return t, false
	}
	t, err := time.Parse("20060102.150405", p[1])
	return t, err == nil
}

// CompareTags dice cuál de dos releases es más nueva por la fecha de su tag: -1 si
// a es anterior a b, 1 si es posterior. Un tag con otra forma es anterior a
// cualquiera que la tenga: nunca cuenta como más nuevo. Da 0 si ninguno la tiene o
// si son del mismo segundo, aunque sean de commits distintos: ninguno es más nuevo.
func CompareTags(a, b string) int {
	ta, oka := TagTime(a)
	tb, okb := TagTime(b)
	switch {
	case oka && okb:
		return ta.Compare(tb)
	case oka:
		return 1
	case okb:
		return -1
	}
	return 0
}
