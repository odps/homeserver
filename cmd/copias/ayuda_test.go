package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"

	"homeserver/cmd/copias/formato"
)

func sumaDe(b []byte) formato.Suma {
	h := sha256.Sum256(b)
	return formato.Suma{Tamano: int64(len(b)), SHA256: hex.EncodeToString(h[:])}
}

func cifrar(t *testing.T, rcpt age.Recipient, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	enc, err := age.Encrypt(&out, rcpt)
	if err != nil {
		t.Fatal(err)
	}
	enc.Write(b)
	enc.Close()
	return out.Bytes()
}

func guardar(t *testing.T, ruta string, b []byte) string {
	t.Helper()
	os.MkdirAll(filepath.Dir(ruta), 0o700)
	if err := os.WriteFile(ruta, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return ruta
}

type entrada struct{ nombre, cuerpo string }

// tarGz es el contenido de una copia, sin cifrar.
func tarGz(entradas []entrada) []byte {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for _, e := range entradas {
		tw.WriteHeader(&tar.Header{Name: e.nombre, Mode: 0o600, Size: int64(len(e.cuerpo))})
		tw.Write([]byte(e.cuerpo))
	}
	tw.Close()
	gz.Close()
	return out.Bytes()
}

// copiaNueva deja en dir una copia con manifiesto, índice y un libro en su objeto.
// tocar puede cambiar el manifiesto antes de escribirlo.
func copiaNueva(t *testing.T, dir string, rcpt age.Recipient, tocar func(*formato.Manifiesto)) string {
	t.Helper()
	clave := strings.Repeat("k", 32)
	entradas := []entrada{{"LEEME.txt", "hola"}, {"roles.sql", "CREATE ROLE postgres;\n"}, {"homeserver.dump", "PGDMP…"}, {"data/notas/clave-datos", clave}, {"state/a.json", "{}"}}
	libro := []byte("un libro inventado")
	objeto := strings.Repeat("ab", 32) + ".age"
	cifrado := cifrar(t, rcpt, libro)
	guardar(t, filepath.Join(dir, formato.DirObjetos, objeto), cifrado)
	m := formato.Manifiesto{Formato: formato.Formato, Tablas: map[string]int64{"notas.notas": 2}, Ficheros: map[string]formato.Suma{},
		Claves: map[string]string{"data/notas/clave-datos": formato.Huella("data/notas/clave-datos", []byte(clave))},
		Libros: []formato.Libro{{Ruta: "data/libros/books/uno.epub", Claro: sumaDe(libro), Objeto: formato.Objeto{Nombre: objeto, Suma: sumaDe(cifrado)}}}}
	for _, e := range entradas {
		m.Ficheros[e.nombre] = sumaDe([]byte(e.cuerpo))
	}
	if tocar != nil {
		tocar(&m)
	}
	b, _ := json.Marshal(m)
	ruta := filepath.Join(dir, "homeserver-20261224-0400.tar.gz.age")
	datos := cifrar(t, rcpt, tarGz(append(entradas, entrada{formato.NombreManifiesto, string(b)})))
	guardar(t, ruta, datos)
	i, _ := json.Marshal(formato.Indice{Formato: formato.Formato, Archivo: filepath.Base(ruta), Suma: sumaDe(datos), Objetos: []formato.Objeto{m.Libros[0].Objeto}})
	guardar(t, formato.RutaIndice(ruta), i)
	return ruta
}

func sinFrase(string) (string, error) { return "", errors.New("no tendría que preguntar") }

func orden(args ...string) (string, error) {
	var out bytes.Buffer
	err := cli(context.Background(), args, &out, sinFrase)
	return out.String(), err
}

func quiereError(t *testing.T, err error, texto string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), texto) {
		t.Errorf("error: %v; tendría que decir %q", err, texto)
	}
}
