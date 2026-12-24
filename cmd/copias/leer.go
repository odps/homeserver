package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"filippo.io/age"

	"homeserver/cmd/copias/formato"
)

// copia es lo que se sabe de una copia tras leerla entera. Lo que hace falta para
// el ensayo (claves, roles, recuentos) está solo en memoria.
type copia struct {
	ruta       string
	ficheros   map[string]formato.Suma
	pequenos   map[string][]byte
	esDump     bool                // homeserver.dump empieza como un pg_dump --format=custom
	manifiesto *formato.Manifiesto // nil en las copias de antes
	// sinEscribir son los que no se han podido extraer por su nombre (errNombreAqui).
	sinEscribir []string
}

func (c *copia) nombres() []string { return slices.Sorted(maps.Keys(c.ficheros)) }

// maxPequeno es lo que puede medir un fichero de los que se guardan en memoria.
// El manifiesto crece con los ficheros: unos 150 bytes por cada uno.
const maxPequeno = 64 << 20

// seGuarda dice qué ficheros hacen falta enteros.
func seGuarda(nombre string) bool {
	switch nombre {
	case formato.NombreManifiesto, formato.NombreRoles, recuentoAntes, recuentoDespues:
		return true
	}
	return formato.EsClave(nombre)
}

// abrirCopia descifra una copia y pasa cada fichero normal a cada, en orden. Lee
// hasta el último byte: así se nota una copia cortada, aunque el tar ya haya
// acabado.
func abrirCopia(ctx context.Context, ruta string, ids []age.Identity, cada func(h *tar.Header, r io.Reader) error) error {
	f, err := os.Open(ruta)
	if err != nil {
		return err
	}
	defer f.Close()
	dec, err := age.Decrypt(bufio.NewReaderSize(ctxReader{ctx, f}, 1<<20), ids...)
	if err != nil {
		return fmt.Errorf("no se puede descifrar (¿otra clave?): %w", err)
	}
	gz, err := gzip.NewReader(dec)
	if err != nil {
		return fmt.Errorf("copia dañada: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("copia dañada: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue // carpetas y enlaces, que solo hay en la de emergencia
		}
		h.Name = strings.TrimPrefix(h.Name, "./")
		if err := cada(h, tr); err != nil {
			return err
		}
	}
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return fmt.Errorf("copia dañada al final: %w", err)
	}
	if _, err := io.Copy(io.Discard, dec); err != nil {
		return fmt.Errorf("copia dañada al final: %w", err)
	}
	return nil
}

// leerCopia lee la copia entera y suma cada fichero. Si dir no está vacío, los
// deja allí.
func leerCopia(ctx context.Context, ruta string, ids []age.Identity, dir string) (*copia, error) {
	c := &copia{ruta: ruta, ficheros: map[string]formato.Suma{}, pequenos: map[string][]byte{}}
	err := abrirCopia(ctx, ruta, ids, func(h *tar.Header, r io.Reader) error {
		if !nombreSeguro(h.Name) {
			return fmt.Errorf("nombre no permitido en la copia: %s", h.Name)
		}
		if _, repetido := c.ficheros[h.Name]; repetido {
			return fmt.Errorf("copia dañada: %s está dos veces", h.Name)
		}
		var guardado bytes.Buffer
		cabecera := &limited{buf: &bytes.Buffer{}, n: 5}
		w := io.Writer(cabecera)
		if seGuarda(h.Name) {
			if h.Size > maxPequeno {
				return fmt.Errorf("copia dañada: %s mide %d bytes", h.Name, h.Size)
			}
			w = io.MultiWriter(w, &guardado)
		}
		suma, err := copiarA(dir, h.Name, r, w)
		if errors.Is(err, errNombreAqui) {
			// Por uno así no se pierde el resto: se dice cuál y se sigue.
			c.sinEscribir = append(c.sinEscribir, h.Name)
			suma, err = copiarA("", h.Name, r, w)
		}
		if err != nil {
			return fmt.Errorf("copia dañada en %s: %w", h.Name, err)
		}
		c.ficheros[h.Name] = suma
		if seGuarda(h.Name) {
			c.pequenos[h.Name] = guardado.Bytes()
		}
		if h.Name == formato.NombreDump {
			c.esDump = cabecera.buf.String() == "PGDMP" // cabecera de pg_dump --format=custom
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if b, ok := c.pequenos[formato.NombreManifiesto]; ok {
		c.manifiesto = &formato.Manifiesto{}
		if err := json.Unmarshal(b, c.manifiesto); err != nil {
			return nil, fmt.Errorf("manifiesto dañado: %w", err)
		}
		if c.manifiesto.Formato != formato.Formato {
			return nil, fmt.Errorf("copia de formato %d: esta versión entiende el %d y las de antes", c.manifiesto.Formato, formato.Formato)
		}
	}
	return c, nil
}

// errNombreAqui es un nombre que vale en el móvil y no en Windows («a:b», «con»).
var errNombreAqui = errors.New("no se puede escribir con ese nombre en este sistema")

// copiarA copia r en w y, si dir no está vacío, en dir/nombre. Devuelve su suma.
func copiarA(dir, nombre string, r io.Reader, w io.Writer) (formato.Suma, error) {
	h := sha256.New()
	w = io.MultiWriter(w, h)
	if dir == "" {
		n, err := io.Copy(w, r)
		return formato.Suma{Tamano: n, SHA256: hex.EncodeToString(h.Sum(nil))}, err
	}
	local, err := filepath.Localize(nombre)
	if err != nil {
		return formato.Suma{}, fmt.Errorf("%w: %s", errNombreAqui, nombre)
	}
	dst := filepath.Join(dir, local)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return formato.Suma{}, err
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return formato.Suma{}, err
	}
	n, err := io.Copy(io.MultiWriter(w, f), r)
	return formato.Suma{Tamano: n, SHA256: hex.EncodeToString(h.Sum(nil))}, errors.Join(err, f.Close())
}

// comprobar mira que esté todo lo que tiene que estar.
func (c *copia) comprobar() error {
	if !c.esDump {
		return errors.New("falta la base de datos (homeserver.dump) o no es un pg_dump")
	}
	if c.manifiesto == nil {
		return nil
	}
	for nombre, suma := range c.manifiesto.Ficheros {
		if c.ficheros[nombre] != suma {
			return fmt.Errorf("%s no está o no es el que se copió", nombre)
		}
	}
	for nombre := range c.ficheros {
		if _, ok := c.manifiesto.Ficheros[nombre]; !ok && nombre != formato.NombreManifiesto {
			return fmt.Errorf("%s no está en el manifiesto", nombre)
		}
	}
	for ruta, huella := range c.manifiesto.Claves {
		if formato.Huella(ruta, c.pequenos[ruta]) != huella {
			return fmt.Errorf("%s no es la clave que había en el móvil", ruta)
		}
	}
	return nil
}

// leerLibros descifra los libros de los objetos y los compara con el manifiesto.
// Si dir no está vacío, los deja allí en su sitio.
func leerLibros(ctx context.Context, c *copia, objetos string, ids []age.Identity, dir string) (int, error) {
	if c.manifiesto == nil {
		return 0, nil
	}
	faltan := 0
	for _, l := range c.manifiesto.Libros {
		if !formato.ReObjeto.MatchString(l.Objeto.Nombre) || !nombreSeguro(l.Ruta) {
			return 0, errors.New("manifiesto dañado: nombre de libro no permitido")
		}
		err := func() error {
			f, err := os.Open(filepath.Join(objetos, l.Objeto.Nombre))
			if err != nil {
				return err
			}
			defer f.Close()
			dec, err := age.Decrypt(bufio.NewReaderSize(ctxReader{ctx, f}, 1<<20), ids...)
			if err != nil {
				return fmt.Errorf("el objeto %s no se descifra: %w", l.Objeto.Nombre, err)
			}
			suma, err := copiarA(dir, l.Ruta, dec, io.Discard)
			if err == nil && suma != l.Claro {
				err = errors.New("no es el libro que se copió")
			}
			if err != nil {
				return fmt.Errorf("objeto %s: %w", l.Objeto.Nombre, err)
			}
			return nil
		}()
		switch {
		case errors.Is(err, os.ErrNotExist):
			faltan++
		case err != nil:
			return 0, err
		}
	}
	if faltan > 0 {
		return 0, fmt.Errorf("faltan %d de %d libros en %s", faltan, len(c.manifiesto.Libros), objetos)
	}
	return len(c.manifiesto.Libros), nil
}

// Los recuentos de la copia de emergencia del 24-12-2026: «schema.tabla filas» por
// línea, contadas antes y después del volcado con las apps en marcha.
const (
	recuentoAntes   = "recuento-antes.txt"
	recuentoDespues = "recuento-despues.txt"
)

// rango es entre cuántas filas puede tener una tabla.
type rango struct{ min, max int64 }

// recuentos son las filas que tiene que haber en cada tabla; nil si la copia no
// lo dice.
func (c *copia) recuentos() (map[string]rango, error) {
	if c.manifiesto != nil {
		out := map[string]rango{}
		for t, n := range c.manifiesto.Tablas {
			out[t] = rango{n, n}
		}
		return out, nil
	}
	antes, hay1 := c.pequenos[recuentoAntes]
	despues, hay2 := c.pequenos[recuentoDespues]
	if !hay1 || !hay2 {
		return nil, nil
	}
	a, err := parseRecuento(antes)
	if err != nil {
		return nil, err
	}
	d, err := parseRecuento(despues)
	if err != nil {
		return nil, err
	}
	out := map[string]rango{}
	for t, n := range a {
		m, ok := d[t]
		if !ok {
			return nil, fmt.Errorf("%s está en un recuento y no en el otro", t)
		}
		out[t] = rango{min(n, m), max(n, m)}
	}
	if len(d) != len(a) {
		return nil, errors.New("los dos recuentos no tienen las mismas tablas")
	}
	return out, nil
}

func parseRecuento(b []byte) (map[string]int64, error) {
	out := map[string]int64{}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		l = strings.TrimSpace(l)
		i := strings.LastIndexByte(l, ' ')
		if i < 0 {
			return nil, errors.New("recuento que no se entiende")
		}
		n, err := strconv.ParseInt(l[i+1:], 10, 64)
		if err != nil {
			return nil, errors.New("recuento que no se entiende")
		}
		out[l[:i]] = n
	}
	return out, nil
}

// nombreSeguro impide que un nombre del tar escriba fuera del directorio.
func nombreSeguro(nombre string) bool {
	return fs.ValidPath(nombre) && nombre != "." && !strings.Contains(nombre, `\`)
}

// limited guarda solo los primeros n bytes.
type limited struct {
	buf *bytes.Buffer
	n   int
}

func (l *limited) Write(p []byte) (int, error) {
	if rest := l.n - l.buf.Len(); rest > 0 {
		l.buf.Write(p[:min(rest, len(p))])
	}
	return len(p), nil
}

// ctxReader deja de leer cuando se cancela ctx.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
