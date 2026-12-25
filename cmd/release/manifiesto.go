package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"homeserver/platform/builds"
	"homeserver/platform/firma"
)

const paqueteMovil = "homeserver_android_arm64.tar.gz"

type opcionesManifiesto struct {
	tag, commit, dir, raiz, minFrom string
}

// manifiesto escribe dir/release.json con lo que hay en dir y en el código.
func manifiesto(c *consola, o opcionesManifiesto) error {
	m := &firma.Manifest{Format: firma.Format, Tag: o.tag, Commit: o.commit, Created: time.Now().UTC().Truncate(time.Second), MinFrom: o.minFrom}
	entries, err := os.ReadDir(o.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == firma.ManifestName || e.Name() == firma.SigName {
			continue
		}
		if !e.Type().IsRegular() {
			return fmt.Errorf("%s no es un fichero de la release", filepath.Join(o.dir, e.Name()))
		}
		sum, size, err := huella(filepath.Join(o.dir, e.Name()))
		if err != nil {
			return err
		}
		m.Artifacts = append(m.Artifacts, firma.Artifact{Name: e.Name(), SHA256: sum, Size: size})
	}
	p, err := abrirPaquete(filepath.Join(o.dir, paqueteMovil), "")
	if err != nil {
		return err
	}
	if err := p.comprobar(o.tag, o.raiz); err != nil {
		return err
	}
	m.Units = p.units
	if err := delCodigo(m, o.raiz); err != nil {
		return err
	}
	b, err := m.Encode()
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(o.dir, firma.ManifestName), b, 0o644); err != nil {
		return err
	}
	c.printf("%s: %d ficheros, %d binarios, %d apps y servicios, migraciones de %d apps, %d paquetes de fuera.\n",
		firma.ManifestName, len(m.Artifacts), len(m.Units), len(p.enlaces), len(m.Migrations), len(m.Vendor))
	return nil
}

// delCodigo rellena lo que sale del código y no de lo compilado. En el PC se vuelve
// a calcular y se compara con lo que dijo CI.
func delCodigo(m *firma.Manifest, raiz string) error {
	var err error
	if m.Migrations, err = migraciones(raiz); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(raiz, "deploy", "apps.json"))
	if err != nil {
		return err
	}
	m.Vendor, err = vendors(b)
	return err
}

type appsJSON struct {
	Apps []struct {
		Name   string `json:"name"`
		Kind   string `json:"kind"` // vacío, una app de Go
		Vendor *struct {
			Repo   string `json:"repo"`
			Tag    string `json:"tag"`
			Asset  string `json:"asset"`
			SHA256 string `json:"sha256"`
		} `json:"vendor"`
	} `json:"apps"`
}

func vendors(apps []byte) ([]firma.Artifact, error) {
	var a appsJSON
	if err := json.Unmarshal(apps, &a); err != nil {
		return nil, fmt.Errorf("deploy/apps.json: %w", err)
	}
	list := []firma.Artifact{}
	for _, app := range a.Apps {
		if v := app.Vendor; v != nil {
			list = append(list, firma.Artifact{Name: firma.VendorName(v.Repo, v.Tag, v.Asset), SHA256: v.SHA256})
		}
	}
	return list, nil
}

// migraciones son las de apps/<app>/migrations/*.sql, por orden de nombre.
func migraciones(raiz string) (map[string][]firma.Migration, error) {
	files, err := filepath.Glob(filepath.Join(raiz, "apps", "*", "migrations", "*.sql"))
	if err != nil {
		return nil, err
	}
	m := map[string][]firma.Migration{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		class, err := clase(string(b))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		app := filepath.Base(filepath.Dir(filepath.Dir(f)))
		sum := sha256.Sum256(b)
		m[app] = append(m[app], firma.Migration{File: filepath.Base(f), Class: class, SHA256: hex.EncodeToString(sum[:])})
	}
	return m, nil
}

var reClase = regexp.MustCompile(`^--\s*clase:\s*(.*?)\s*$`)

// clase lee la primera línea de una migración, «-- clase: expand» (o data, o
// contract). Sin ella no se sabe. Mal escrita es un error: se tomaría por «no se
// sabe» algo que borra datos.
func clase(sql string) (string, error) {
	line, _, _ := strings.Cut(sql, "\n")
	p := reClase.FindStringSubmatch(line)
	if p == nil {
		return "", nil
	}
	if p[1] == "" || !firma.ValidClass(p[1]) {
		return "", fmt.Errorf("la clase %q no existe: es expand, data o contract", p[1])
	}
	return p[1], nil
}

// paquete es lo que lleva el .tar.gz del móvil.
type paquete struct {
	units   map[string]string // binario → SHA-256
	enlaces []string          // los de bin/ que llevan a hs, por orden
	version string
	apps    []byte         // apps.json
	builds  *builds.Builds // nil en las releases de antes de que todo fuera en hs
}

// maxTexto es lo que se lee de apps.json, de builds.json y de VERSION.
const maxTexto = 1 << 20

// abrirPaquete lee el paquete del móvil. Solo admite lo que pone build.sh: los
// binarios y los enlaces a hs de bin/, apps.json, builds.json y VERSION. Cualquier otra
// cosa llegaría al móvil sin que nadie la haya mirado. Si dir no está vacío, deja ahí
// los binarios. Que no falte nada ni sobre un enlace lo mira comprobar.
func abrirPaquete(file, dir string) (*paquete, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(file), err)
	}
	p := &paquete{units: map[string]string{}}
	seen := map[string]bool{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(file), err)
		}
		name := path.Clean(h.Name)
		if h.Typeflag == tar.TypeDir && (name == "." || name == "bin") {
			continue
		}
		unit := strings.TrimPrefix(name, "bin/")
		esBin := unit != name && reUnidad.MatchString(unit)
		texto := name == "apps.json" || name == builds.FileName || name == "VERSION"
		enlace := esBin && h.Typeflag == tar.TypeSymlink && h.Linkname == "hs"
		if seen[name] || !enlace && (h.Typeflag != tar.TypeReg || !esBin && !texto) {
			if h.Typeflag == tar.TypeSymlink {
				return nil, fmt.Errorf("el paquete del móvil lleva un enlace que no debería: %s -> %s", limpio(h.Name), limpio(h.Linkname))
			}
			return nil, fmt.Errorf("el paquete del móvil lleva algo que no debería: %s", limpio(h.Name))
		}
		seen[name] = true
		if enlace {
			p.enlaces = append(p.enlaces, unit)
			continue
		}
		if texto {
			b, err := io.ReadAll(io.LimitReader(tr, maxTexto+1))
			if err != nil || len(b) > maxTexto {
				return nil, fmt.Errorf("%s del paquete: ilegible o demasiado grande (%v)", name, err)
			}
			switch name {
			case "VERSION":
				p.version = strings.TrimSpace(string(b))
			case "apps.json":
				p.apps = b
			default:
				if p.builds, err = builds.Parse(b); err != nil {
					return nil, errors.New(limpio(err.Error()))
				}
			}
			continue
		}
		hash := sha256.New()
		var w io.Writer = hash
		var out *os.File
		if dir != "" {
			if out, err = os.OpenFile(filepath.Join(dir, unit), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err != nil {
				return nil, err
			}
			w = io.MultiWriter(hash, out)
		}
		_, err = io.Copy(w, tr)
		if out != nil {
			err = errors.Join(err, out.Close())
		}
		if err != nil {
			return nil, err
		}
		p.units[unit] = hex.EncodeToString(hash.Sum(nil))
	}
	if len(p.units) == 0 || p.apps == nil || p.version == "" {
		return nil, errors.New("al paquete del móvil le faltan los binarios, apps.json o VERSION")
	}
	slices.Sort(p.enlaces)
	return p, nil
}

// comprobar mira que el paquete sea el de la versión tag del código de raiz: esos
// binarios, un enlace por app y por servicio, y ninguno más. Lo que dicen los binarios y
// builds.json por dentro se comprueba aparte, volviendo a hacerlos.
func (p *paquete) comprobar(tag, raiz string) error {
	if p.version != tag {
		return fmt.Errorf("el paquete dice que es la versión %q, no %s", limpio(p.version), tag)
	}
	apps, err := os.ReadFile(filepath.Join(raiz, "deploy", "apps.json"))
	if err != nil {
		return err
	}
	if !bytes.Equal(p.apps, apps) {
		return errors.New("el apps.json del paquete no es el de ese commit")
	}
	enlaces, err := enlacesDe(raiz)
	if err != nil {
		return err
	}
	if d := diferencia(p.enlaces, enlaces); d != "" {
		return fmt.Errorf("los enlaces a hs del paquete no son los de %s: %s", dirHs, d)
	}
	if d := diferencia(slices.Sorted(maps.Keys(p.units)), binarios); d != "" {
		return fmt.Errorf("los binarios del paquete no son los que tienen que ser: %s", d)
	}
	if p.builds == nil {
		return fmt.Errorf("el paquete no lleva %s", builds.FileName)
	}
	if d := diferencia(slices.Sorted(maps.Keys(p.builds.Units)), slices.Concat(enlaces, tailscale)); d != "" {
		return fmt.Errorf("los programas de %s no son los del paquete: %s", builds.FileName, d)
	}
	return nil
}

// enlacesDe son los nombres de los enlaces a hs: los de las apps y los servicios de
// cmd/hs. Sin el de una app de apps.json el móvil no podría arrancarla.
func enlacesDe(raiz string) ([]string, error) {
	progs, _, _, err := programas(raiz)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(raiz, "deploy", "apps.json"))
	if err != nil {
		return nil, err
	}
	var a appsJSON
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, fmt.Errorf("deploy/apps.json: %w", err)
	}
	for _, app := range a.Apps {
		if app.Kind == "" && progs[app.Name].lista != "apps" {
			return nil, fmt.Errorf("%s está en deploy/apps.json y no en %s/%s", limpio(app.Name), dirHs, listaApps)
		}
	}
	return slices.Sorted(maps.Keys(progs)), nil
}

// diferencia dice qué falta y qué sobra, o nada si son los mismos.
func diferencia(hay, quiere []string) string {
	var d []string
	for _, n := range quiere {
		if !slices.Contains(hay, n) {
			d = append(d, "falta "+n)
		}
	}
	for _, n := range hay {
		if !slices.Contains(quiere, n) {
			d = append(d, "sobra "+limpio(n))
		}
	}
	return strings.Join(d, ", ")
}

var reUnidad = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// huella es el SHA-256 y el tamaño de un fichero.
func huella(file string) (string, int64, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}
