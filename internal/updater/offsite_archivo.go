package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"homeserver/cmd/copias/formato"
	"homeserver/platform/version"
)

// Lo que entra en la copia, relativo a SRV_DIR. releases/ se baja de GitHub
// y backups/ son las propias copias.
var offsiteDirs = []string{"data", "state", "env", "tailscale"}

// offsiteSkip son las carpetas que no entran: se vuelven a bajar o solo valen
// mientras se usan. Lo que no esté aquí entra: ante la duda, se copia.
var offsiteSkip = map[string]string{
	"data/asistente/voz":         "la voz de Talia: se baja otra vez",
	"data/asistente/whisper":     "el reconocimiento de voz: se compila y se baja otra vez",
	"data/dossier/ms-playwright": "el navegador de Dossier: se baja otra vez",
	"data/entreno/imagenes":      "las imágenes de las fichas: se bajan al verlas",
	"data/libros/series-covers":  "las portadas de los cómics: se bajan al verlas",
}

// skipDir dice si una carpeta (relativa a SRV_DIR, con «/») no entra. Además de
// las de la lista, los tmp de las apps.
func skipDir(rel string) bool {
	_, listed := offsiteSkip[rel]
	return listed || path.Base(rel) == "tmp" && strings.HasPrefix(rel, "data/") && strings.Count(rel, "/") == 2
}

// smallFile es hasta dónde se lee un fichero entero antes de copiarlo.
const smallFile = 1 << 20

// archive es de lo que se hace una copia.
type archive struct {
	srv, dump, roles string
	tables           map[string]int64
	books            []formato.Libro // van en sus objetos: aquí solo se apuntan
	now              time.Time
}

// writeArchive escribe en w el tar.gz de la copia, con el manifiesto al final.
func writeArchive(ctx context.Context, w io.Writer, a archive) error {
	m := formato.Manifiesto{Formato: formato.Formato, Creada: a.now.UTC(), Version: version.Version, Tablas: a.tables,
		Claves: map[string]string{}, Ficheros: map[string]formato.Suma{}, Libros: a.books, Omitido: []formato.Omitido{}}
	inObject := map[string]bool{}
	for _, b := range a.books {
		inObject[b.Ruta] = true
	}
	// Las imágenes ya van comprimidas: compresión rápida.
	gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	t := tarWriter{tw: tar.NewWriter(gz), m: &m}
	var skipped strings.Builder
	for _, d := range offsiteDirs {
		for dir, why := range offsiteSkip {
			if strings.HasPrefix(dir, d+"/") {
				fmt.Fprintf(&skipped, "  %s: %s\n", dir, why)
			}
		}
	}
	readme := fmt.Sprintf("Copia de homeserver del %s (versión %s).\n\n"+
		"%s: toda la base de datos (pg_restore). %s: los roles.\n"+
		"data/, state/, env/, tailscale/: el contenido de ~/srv con esos nombres.\n"+
		"Los libros van aparte, en objetos/; %s dice cuál es cada uno.\n"+
		"«copias -extraer» lo junta todo y «copias ensayo» prueba a restaurarla.\n"+
		"Cómo restaurar: RUNBOOK.md, apartado «Copias de seguridad».\n\nNo va en la copia:\n%s",
		a.now.In(madrid).Format("2006-01-02 15:04"), version.Version, formato.NombreDump, formato.NombreRoles, formato.NombreManifiesto, skipped.String())
	if err := t.bytes("LEEME.txt", []byte(readme), 0o600, a.now); err != nil {
		return err
	}
	// Los roles van antes que el volcado, que es el orden en que se restauran. Los
	// dos tienen que estar: aquí un fichero que falta no es uno que se ha borrado.
	for _, f := range []struct{ path, name string }{{a.roles, formato.NombreRoles}, {a.dump, formato.NombreDump}} {
		if ok, err := t.file(f.path, f.name); err != nil || !ok {
			return errors.Join(err, fmt.Errorf("no se ha podido copiar %s", f.name))
		}
	}
	for _, d := range offsiteDirs {
		root := filepath.Join(a.srv, d)
		err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rel, _ := filepath.Rel(a.srv, p)
			rel = filepath.ToSlash(rel)
			if e.IsDir() && skipDir(rel) {
				m.Omitido = append(m.Omitido, measure(p, rel))
				return fs.SkipDir
			}
			// Solo ficheros normales: ni sockets ni enlaces; los .tmp están a medio escribir.
			if !e.Type().IsRegular() || strings.HasSuffix(p, ".tmp") || inObject[rel] {
				return nil
			}
			_, err = t.file(p, rel)
			return err
		})
		if err != nil {
			return err
		}
	}
	b, err := json.MarshalIndent(m, "", " ")
	if err != nil {
		return err
	}
	if err := t.bytes(formato.NombreManifiesto, b, 0o600, a.now); err != nil {
		return err
	}
	return errors.Join(t.tw.Close(), gz.Close())
}

// measure cuenta lo que hay en una carpeta que no entra, para que la copia lo
// diga.
func measure(dir, rel string) formato.Omitido {
	o := formato.Omitido{Ruta: rel}
	filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if i, err := e.Info(); err == nil {
				o.Ficheros++
				o.Bytes += i.Size()
			}
		}
		return nil
	})
	return o
}

// tarWriter añade ficheros al tar y los apunta en el manifiesto.
type tarWriter struct {
	tw *tar.Writer
	m  *formato.Manifiesto
}

func (t tarWriter) bytes(name string, b []byte, mode int64, mod time.Time) error {
	return t.add(name, bytes.NewReader(b), int64(len(b)), mode, mod)
}

func (t tarWriter) add(name string, r io.Reader, size, mode int64, mod time.Time) error {
	if err := t.tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: size, ModTime: mod}); err != nil {
		return err
	}
	sum := newSummer()
	if _, err := io.CopyN(io.MultiWriter(t.tw, sum), r, size); err != nil {
		return fmt.Errorf("copiar %s: %w", name, err)
	}
	if name != formato.NombreManifiesto {
		t.m.Ficheros[name] = sum.sum()
	}
	return nil
}

// file copia un fichero; false si ya no está (se ha borrado mientras tanto).
func (t tarWriter) file(p, name string) (bool, error) {
	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	mode := int64(st.Mode().Perm())
	if st.Size() > smallFile {
		// Si crece mientras se lee, se copia solo lo que medía.
		return true, t.add(name, f, st.Size(), mode, st.ModTime())
	}
	// Uno pequeño, entero y de una vez: el tar lleva el tamaño por delante, y si
	// encogiera mientras se lee (alguien lo reescribe) se perdería la copia entera.
	b, err := io.ReadAll(io.LimitReader(f, 2*smallFile))
	if err != nil {
		return false, err
	}
	if formato.EsClave(name) {
		t.m.Claves[name] = formato.Huella(name, b)
	}
	return true, t.bytes(name, b, mode, st.ModTime())
}
