package updater

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	maxFicheros      = 100_000
	maxDescomprimido = 2 << 30
)

// extract descomprime un .tar.gz en dir, como mucho max bytes. Escribe siempre a
// través de os.Root, que no sigue enlaces hacia fuera, y rechaza el paquete si
// trae rutas o enlaces que salgan de él.
func extract(r io.Reader, dir string, max int64) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()

	tr := tar.NewReader(gz)
	var total int64
	var links []string
	for n := 0; ; n++ {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if n >= maxFicheros {
			return rechaza("paquete", "el paquete trae más de %d ficheros", maxFicheros)
		}
		// Size es lo que ocupa descomprimido, y el lector no da más.
		if total += hdr.Size; hdr.Size > max || total > max {
			return rechaza("paquete", "el paquete ocupa descomprimido más de %d MB, lo que cabe", max>>20)
		}
		if !filepath.IsLocal(hdr.Name) {
			return rechaza("paquete", "ruta no permitida en el paquete: %s", hdr.Name)
		}
		name := filepath.Clean(hdr.Name)
		if name == "." {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0o755)
		case tar.TypeSymlink:
			// Los paquetes de Next.js (Dossier) enlazan módulos dentro de sí mismos.
			if filepath.IsAbs(hdr.Linkname) || !filepath.IsLocal(filepath.Join(filepath.Dir(name), hdr.Linkname)) {
				return rechaza("paquete", "enlace no permitido en el paquete: %s -> %s", hdr.Name, hdr.Linkname)
			}
			if err = root.MkdirAll(filepath.Dir(name), 0o755); err == nil {
				err = root.Symlink(hdr.Linkname, name)
			}
			links = append(links, name)
		case tar.TypeReg:
			err = extractFile(root, name, os.FileMode(hdr.Mode)&0o755, tr)
		}
		if err != nil {
			return err
		}
	}
	// Uno a uno pueden parecer de dentro y juntos salir (b -> d/.. con d -> .): se
	// siguen todos cuando ya no falta ninguno. Los que no llevan a nada, valen.
	for _, name := range links {
		if _, err := root.Stat(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return rechaza("paquete", "enlace no permitido en el paquete: %s: %w", name, err)
		}
	}
	return nil
}

func extractFile(root *os.Root, name string, mode os.FileMode, r io.Reader) error {
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err == nil {
		// Que esté en el disco de verdad: updater.json lo está, y si se va la luz no
		// puede apuntar a una versión con los ficheros vacíos.
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
