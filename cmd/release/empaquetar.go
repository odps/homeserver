package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"homeserver/platform/builds"
	"homeserver/platform/firma"
)

// Lo que puede ocupar. No es un límite del móvil: es para que una dependencia que
// engorda todo se vea en CI y se decida, en vez de descubrirse con el disco lleno. Si
// hace falta más, se sube aquí a propósito.
const (
	maxHs      = 45_000_000 // bin/hs, sin comprimir
	maxPaquete = 45_000_000 // el .tar.gz, con Tailscale
)

type opcionesPaquete struct{ tag, bin, dir, raiz string }

// empaquetar hace el paquete del móvil con los binarios de o.bin. Lo hace esto y no el
// tar de build.sh porque en Windows «ln -s» copia el fichero en vez de enlazarlo: el
// paquete llevaría hs una vez por app. Los mismos binarios y el mismo tag dan siempre
// los mismos bytes.
func empaquetar(c *consola, run ejecutor, o opcionesPaquete) error {
	ids, err := huellas(run, o.raiz)
	if err != nil {
		return err
	}
	huellasJSON, err := builds.New(ids).Encode()
	if err != nil {
		return err
	}
	enlaces, err := enlacesDe(o.raiz)
	if err != nil {
		return err
	}
	apps, err := os.ReadFile(filepath.Join(o.raiz, "deploy", "apps.json"))
	if err != nil {
		return err
	}
	file := filepath.Join(o.dir, paqueteMovil)
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, _ := gzip.NewWriterLevel(f, gzip.BestCompression)
	tw := tar.NewWriter(gz)
	fecha, ok := firma.TagTime(o.tag)
	if !ok {
		fecha = time.Unix(0, 0) // un tag de prueba
	}
	// Permisos y dueño fijos: el updater respeta los permisos del tar, y en Windows los
	// binarios no saldrían ejecutables.
	entrada := func(h tar.Header, r io.Reader) error {
		h.Mode, h.ModTime, h.Format = 0o755, fecha, tar.FormatUSTAR
		if err := tw.WriteHeader(&h); err != nil || r == nil {
			return err
		}
		_, err := io.Copy(tw, r)
		return err
	}
	texto := func(name string, b []byte) error {
		return entrada(tar.Header{Name: "./" + name, Typeflag: tar.TypeReg, Size: int64(len(b))}, bytes.NewReader(b))
	}
	// builds.json va el primero: una herramienta de aprobar anterior a él se para ahí, y
	// lo que dice entonces está explicado en docs/despliegue.md.
	err = errors.Join(entrada(tar.Header{Name: "./", Typeflag: tar.TypeDir}, nil),
		texto(builds.FileName, huellasJSON), texto("apps.json", apps), texto("VERSION", []byte(o.tag+"\n")),
		entrada(tar.Header{Name: "./bin/", Typeflag: tar.TypeDir}, nil))
	if err != nil {
		return err
	}
	tamaños := map[string]int64{}
	for _, name := range binarios {
		b, err := os.Open(filepath.Join(o.bin, name))
		if err != nil {
			return err
		}
		st, err := b.Stat()
		if err == nil {
			tamaños[name] = st.Size()
			err = entrada(tar.Header{Name: "./bin/" + name, Typeflag: tar.TypeReg, Size: st.Size()}, b)
		}
		if err = errors.Join(err, b.Close()); err != nil {
			return err
		}
	}
	for _, name := range enlaces {
		if err := entrada(tar.Header{Name: "./bin/" + name, Typeflag: tar.TypeSymlink, Linkname: "hs"}, nil); err != nil {
			return err
		}
	}
	if err := errors.Join(tw.Close(), gz.Close(), f.Close()); err != nil {
		return err
	}
	// Como lo leerá quien lo apruebe.
	p, err := abrirPaquete(file, "")
	if err != nil {
		return err
	}
	if err := p.comprobar(o.tag, o.raiz); err != nil {
		return err
	}
	st, err := os.Stat(file)
	if err != nil {
		return err
	}
	total := int64(0)
	for _, name := range binarios {
		c.printf("  %-11s %5.1f MB\n", name, mega(tamaños[name]))
		total += tamaños[name]
	}
	c.printf("  %d enlaces a hs. Sin comprimir, %.1f MB; el paquete, %.1f MB\n", len(enlaces), mega(total), mega(st.Size()))
	return presupuesto(tamaños["hs"], st.Size())
}

func mega(n int64) float64 { return float64(n) / 1e6 }

func presupuesto(hs, paquete int64) error {
	var errs []error
	if hs > maxHs {
		errs = append(errs, fmt.Errorf("hs ocupa %.1f MB y el límite son %.0f", mega(hs), mega(maxHs)))
	}
	if paquete > maxPaquete {
		errs = append(errs, fmt.Errorf("el paquete ocupa %.1f MB y el límite son %.0f", mega(paquete), mega(maxPaquete)))
	}
	if len(errs) > 0 {
		errs = append(errs, errors.New("mira qué ha crecido (¿una dependencia nueva?); si es lo que se quiere, el límite está en cmd/release/empaquetar.go"))
	}
	return errors.Join(errs...)
}
