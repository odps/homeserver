package libros

import (
	"archive/zip"
	"errors"
	"io"
	"os"
)

// Zip de libros (EPUB, CBZ, FBZ). archive/zip carga el índice entero al
// abrirlo y no se fía del número de entradas que declara: uno de 250 MB hecho
// a propósito trae millones, que son gigas de memoria. Aquí se limita lo que
// ocupa el índice antes de leerlo y después el número de entradas.

const (
	maxZipIndex   = 4 << 20 // un EPUB muy troceado no llega a 1 MB
	maxZipEntries = 20_000
)

var errZipIndex = errors.New("el zip tiene demasiados ficheros dentro")

type bookZip struct {
	*zip.Reader
	f *os.File
}

func (z *bookZip) Close() error { return z.f.Close() }

// indexReader corta la lectura cuando el índice pasa del tope; una vez
// abierto el zip, deja leer las entradas sin más.
type indexReader struct {
	r    io.ReaderAt
	left int
	open bool
}

func (x *indexReader) ReadAt(p []byte, off int64) (int, error) {
	if !x.open {
		if x.left -= len(p); x.left < 0 {
			return 0, errZipIndex
		}
	}
	return x.r.ReadAt(p, off)
}

func openBookZip(path string) (*bookZip, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	// 128 KB más: buscar el final del índice lee hasta 65 KB por detrás.
	src := &indexReader{r: f, left: maxZipIndex + 128<<10}
	z, err := zip.NewReader(src, st.Size())
	if err == nil && len(z.File) > maxZipEntries {
		err = errZipIndex
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	src.open = true
	return &bookZip{Reader: z, f: f}, nil
}

// read devuelve una entrada, o nil si no está, no se puede leer o ocupa más
// de max descomprimida (no se descomprime más allá del tope, diga lo que diga
// la cabecera).
func (z *bookZip) read(name string, max int64) []byte {
	for _, f := range z.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, max+1))
		if err != nil || int64(len(b)) > max {
			return nil
		}
		return b
	}
	return nil
}
