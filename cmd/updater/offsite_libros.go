package main

import (
	"context"
	"crypto/rand"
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
	"regexp"
	"slices"
	"strings"

	"filippo.io/age"

	"homeserver/cmd/copias/formato"
)

// Los libros son casi todo lo que pesa una copia y no cambian nunca: se llaman
// como su SHA-256 (apps/libros/files.go). Cada uno se cifra una sola vez en un
// objeto con nombre al azar, y las copias lo comparten.
//
// backups/copias/objetos.json recuerda qué objeto es cada libro. Si se pierde, se
// cifran todos otra vez y los objetos viejos se van con sus copias.

const booksDir = "data/libros/books"

var bookName = regexp.MustCompile(`^([0-9a-f]{64})\.[a-z0-9]{1,8}$`)

// sealedBook es una línea de objetos.json.
type sealedBook struct {
	formato.Libro
	For string `json:"para"` // huella de las claves públicas con las que se cifró
}

func (u *updater) bookIndexPath() string { return u.path("backups", "copias", "objetos.json") }

// bookIndex son los libros ya cifrados, por su ruta.
func (u *updater) bookIndex() map[string]sealedBook {
	var list []sealedBook
	if b, err := os.ReadFile(u.bookIndexPath()); err == nil {
		if err := json.Unmarshal(b, &list); err != nil {
			u.log.Error("objetos.json; se cifran otra vez todos los libros", "err", err)
		}
	}
	out := map[string]sealedBook{}
	for _, b := range list {
		if formato.ReObjeto.MatchString(b.Objeto.Nombre) {
			out[b.Ruta] = b
		}
	}
	return out
}

// recipientsPrint resume las claves con las que se cifra de verdad, no las de la
// configuración: con una que esta versión no entendiera, la siguiente daría por
// buenos unos libros que esa clave no abre.
func recipientsPrint(rcpts []age.Recipient) string {
	keys := make([]string, len(rcpts))
	for i, r := range rcpts {
		keys[i] = fmt.Sprint(r)
	}
	h := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	return hex.EncodeToString(h[:8])
}

// sealBooks cifra los libros que aún no tienen objeto y devuelve todos.
func (u *updater) sealBooks(ctx context.Context, rcpts []age.Recipient) (books []formato.Libro, warnings []string, err error) {
	entries, err := os.ReadDir(u.path(filepath.FromSlash(booksDir)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	keys := recipientsPrint(rcpts)
	index := u.bookIndex()
	// También si se corta a medias: lo ya cifrado vale para la próxima vez.
	defer func() { err = errors.Join(err, u.saveBookIndex(index)) }()
	books = []formato.Libro{}
	current := map[string]bool{}
	damaged, wrong := 0, 0
	for _, e := range entries {
		name := bookName.FindStringSubmatch(e.Name())
		if name == nil || !e.Type().IsRegular() {
			continue // lo que no sea un libro va en la copia, como todo
		}
		route := booksDir + "/" + e.Name()
		if b, ok := index[route]; ok && b.For == keys {
			// El objeto se relee entero: en 400 MB son un par de segundos, y uno
			// estropeado aquí no lo podría recoger nunca el PC.
			good, err := matches(ctx, u.objectPath(b.Objeto.Nombre), b.Objeto.Suma)
			if err != nil {
				return nil, nil, err
			}
			if good {
				books, current[route] = append(books, b.Libro), true
				continue
			}
			damaged++
		}
		b, err := u.sealBook(ctx, route, rcpts)
		if errors.Is(err, fs.ErrNotExist) {
			continue // borrado mientras se copiaba
		}
		if err != nil {
			return nil, nil, err
		}
		if b.Claro.SHA256 != name[1] {
			wrong++
		}
		index[route] = sealedBook{Libro: b, For: keys}
		books, current[route] = append(books, b), true
	}
	maps.DeleteFunc(index, func(route string, _ sealedBook) bool { return !current[route] })
	if damaged > 0 {
		warnings = append(warnings, fmt.Sprintf("Libros mal guardados en las copias: %d. Se han vuelto a cifrar.", damaged))
	}
	if wrong > 0 {
		warnings = append(warnings, fmt.Sprintf("Libros dañados en el móvil: %d. Su contenido no es el que se subió.", wrong))
	}
	return books, warnings, nil
}

func (u *updater) saveBookIndex(index map[string]sealedBook) error {
	list := make([]sealedBook, 0, len(index))
	for _, route := range slices.Sorted(maps.Keys(index)) {
		list = append(list, index[route])
	}
	return writeJSON(u.bookIndexPath(), list)
}

func (u *updater) objectPath(name string) string {
	return u.path("backups", "copias", formato.DirObjetos, name)
}

func (u *updater) sealBook(ctx context.Context, route string, rcpts []age.Recipient) (formato.Libro, error) {
	b := formato.Libro{Ruta: route}
	f, err := os.Open(u.path(filepath.FromSlash(route)))
	if err != nil {
		return b, err
	}
	defer f.Close()
	id := make([]byte, 32)
	rand.Read(id)
	b.Objeto.Nombre = hex.EncodeToString(id) + ".age"
	final := u.objectPath(b.Objeto.Nombre)
	plain := newSummer()
	b.Objeto.Suma, err = sealFile(final+".tmp", rcpts, func(w io.Writer) error {
		_, err := io.Copy(io.MultiWriter(w, plain), ctxReader{ctx, f})
		return err
	})
	if err != nil {
		return b, err
	}
	b.Claro = plain.sum()
	return b, os.Rename(final+".tmp", final)
}

// matches dice si un fichero está y es el que dice la suma.
func matches(ctx context.Context, path string, want formato.Suma) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	sum := newSummer()
	if _, err := io.Copy(sum, ctxReader{ctx, f}); err != nil {
		return false, err
	}
	return sum.sum() == want, nil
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
