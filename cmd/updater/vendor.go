package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Apps de otro repositorio (Dossier, de odps/dossier): apps.json fija la
// release, el paquete y su SHA-256. El paquete se descarga una vez por versión
// a vendor/<app>/<tag>/ (fuera de las releases, que así no crecen) y cada
// release lo enlaza en <release>/<dir>, de modo que cambiar de versión o
// volver atrás lo cambia con el resto.

type vendorSpec struct {
	Repo   string `json:"repo"`   // dueño/nombre en GitHub
	Tag    string `json:"tag"`    // la release
	Asset  string `json:"asset"`  // el paquete .tar.gz de esa release
	SHA256 string `json:"sha256"` // del paquete
	Dir    string `json:"dir"`    // carpeta de dentro del paquete y enlace en la release
}

var (
	validRepo  = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100}$`)
	validPart  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	validSHA   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	vendorBase = "https://github.com" // en los tests, un servidor local
)

func (v *vendorSpec) valid() error {
	switch {
	case !validRepo.MatchString(v.Repo):
		return fmt.Errorf("repo no válido %q", v.Repo)
	case !validPart.MatchString(v.Tag) || !validPart.MatchString(v.Asset):
		return fmt.Errorf("release o paquete no válidos %q %q", v.Tag, v.Asset)
	case !validSHA.MatchString(v.SHA256):
		return fmt.Errorf("sha256 no válido %q", v.SHA256)
	case !validName.MatchString(v.Dir):
		return fmt.Errorf("carpeta no válida %q", v.Dir)
	}
	return nil
}

// ensureVendors deja descargados los paquetes de las apps de la release tag y
// enlazados dentro de ella.
func (u *updater) ensureVendors(ctx context.Context, m manifest, tag string) error {
	for _, a := range m.Apps {
		if a.Vendor == nil {
			continue
		}
		v := a.Vendor
		dest := u.path("vendor", a.Name, v.Tag)
		if _, err := os.Stat(filepath.Join(dest, v.Dir)); err != nil {
			if err := u.fetchVendor(ctx, v, dest); err != nil {
				return fmt.Errorf("%s %s: %w", a.Name, v.Tag, err)
			}
			u.log.Info("paquete descargado", "app", a.Name, "release", v.Tag)
		}
		link := u.path("releases", tag, v.Dir)
		target := filepath.Join(dest, v.Dir)
		if cur, err := os.Readlink(link); err == nil && cur == target {
			continue
		}
		os.Remove(link)
		if err := os.Symlink(target, link); err != nil {
			return err
		}
	}
	return nil
}

func (u *updater) fetchVendor(ctx context.Context, v *vendorSpec, dest string) error {
	url := fmt.Sprintf("%s/%s/releases/download/%s/%s", vendorBase, v.Repo, v.Tag, v.Asset)
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), "download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	h := sha256.New()
	if err := u.get(ctx, url, io.MultiWriter(tmp, h)); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != v.SHA256 {
		return fmt.Errorf("checksum de %s: %s, esperaba %s", v.Asset, got, v.SHA256)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	staging := dest + ".tmp"
	os.RemoveAll(staging)
	if err := extract(tmp, staging); err != nil {
		os.RemoveAll(staging)
		return err
	}
	if _, err := os.Stat(filepath.Join(staging, v.Dir)); err != nil {
		os.RemoveAll(staging)
		return fmt.Errorf("el paquete no trae la carpeta %s", v.Dir)
	}
	os.RemoveAll(dest)
	return os.Rename(staging, dest)
}

// pruneVendors borra las versiones de los paquetes que ya no usa ninguna
// release guardada.
func (u *updater) pruneVendors() {
	used := map[string]bool{}
	entries, _ := os.ReadDir(u.path("releases"))
	for _, e := range entries {
		if !e.IsDir() || strings.HasSuffix(e.Name(), ".tmp") {
			continue
		}
		m, err := u.manifest(e.Name())
		if err != nil {
			continue
		}
		for _, a := range m.Apps {
			if a.Vendor != nil {
				used[filepath.Join(a.Name, a.Vendor.Tag)] = true
			}
		}
	}
	apps, _ := os.ReadDir(u.path("vendor"))
	for _, app := range apps {
		tags, _ := os.ReadDir(u.path("vendor", app.Name()))
		for _, t := range tags {
			if !used[filepath.Join(app.Name(), t.Name())] {
				os.RemoveAll(u.path("vendor", app.Name(), t.Name()))
			}
		}
	}
}
