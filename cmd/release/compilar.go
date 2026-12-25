package main

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// La recompilación en el PC: con el mismo código, el mismo Go y las mismas opciones
// que deploy/build.sh, los binarios salen iguales byte a byte aunque CI sea Linux y
// esto Windows. Si no salen iguales, CI no ha compilado este código.
//
// No se llama a build.sh del commit que se está comprobando: sería ejecutar en el
// PC un programa que todavía no se ha aprobado. «go build» no ejecuta nada de lo
// que compila. Si las opciones de aquí dejaran de ser las de build.sh, los binarios
// no cuadrarían; TestComoBuildSh avisa antes.

const (
	ldflagsVersion    = "-s -w -X homeserver/platform/version.Version="
	ldflagsSinVersion = "-s -w"
)

// Lo que se compila sin la versión y las etiquetas de Tailscale se leen de build.sh.
var (
	reSinVersion = regexp.MustCompile(`(?m)^sin_version=\(([a-z/ ]*)\)$`)
	reTailscale  = regexp.MustCompile(`(?m)^TAILSCALE_TAGS=([a-z_,]+)$`)
	reToolchain  = regexp.MustCompile(`(?m)^toolchain (go[0-9][0-9a-z.]*)\s*$`)
	reGo         = regexp.MustCompile(`(?m)^go ([0-9][0-9a-z.]*)\s*$`)
)

// soloPC no va al móvil.
const soloPC = "cmd/release"

// binarios son los de apps/ y cmd/ que compila build.sh: nombre → carpeta.
func binarios(raiz string) (map[string]string, error) {
	m := map[string]string{}
	for _, padre := range []string{"apps", "cmd"} {
		entries, err := os.ReadDir(filepath.Join(raiz, padre))
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			dir := padre + "/" + e.Name()
			if !e.IsDir() || dir == soloPC || enHs(filepath.Join(raiz, dir)) {
				continue
			}
			if m[e.Name()] != "" {
				return nil, fmt.Errorf("%s y %s darían el mismo binario", m[e.Name()], dir)
			}
			m[e.Name()] = dir
		}
	}
	return m, nil
}

// enHs dice si la carpeta es de una app que ya es un paquete importable, que va dentro
// de cmd/hs y no tiene binario propio.
func enHs(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "app.go"))
	return err == nil
}

var tailscale = []string{"tailscale", "tailscaled"}

// compilar deja en salida los binarios de units para android/arm64, como build.sh.
// Los que no salen de este código no los compila: se ve al comparar.
func compilar(run ejecutor, raiz, tag, salida string, units []string) error {
	build, err := os.ReadFile(filepath.Join(raiz, "deploy", "build.sh"))
	if err != nil {
		return err
	}
	sin := reSinVersion.FindSubmatch(build)
	if sin == nil {
		return errors.New("deploy/build.sh ha cambiado y esta herramienta no lo entiende: hay que actualizar cmd/release/compilar.go")
	}
	dirs, err := binarios(raiz)
	if err != nil {
		return err
	}
	env, err := entornoGo(run, raiz)
	if err != nil {
		return err
	}
	var con, sinVersion []string
	for _, u := range units {
		switch dir := dirs[u]; {
		case dir == "":
		case slices.Contains(strings.Fields(string(sin[1])), dir):
			sinVersion = append(sinVersion, "./"+dir)
		default:
			con = append(con, "./"+dir)
		}
	}
	for _, g := range []struct {
		ldflags string
		dirs    []string
	}{{ldflagsVersion + tag, con}, {ldflagsSinVersion, sinVersion}} {
		if len(g.dirs) == 0 {
			continue
		}
		args := append([]string{"build", "-trimpath", "-buildvcs=false", "-ldflags", g.ldflags, "-o", salida + string(filepath.Separator)}, g.dirs...)
		if _, err := run(raiz, env, "go", args...); err != nil {
			return err
		}
	}
	for _, u := range units {
		if !slices.Contains(tailscale, u) {
			continue
		}
		tags := reTailscale.FindSubmatch(build)
		if tags == nil {
			return errors.New("deploy/build.sh no dice cómo compilar Tailscale: hay que actualizar cmd/release/compilar.go")
		}
		if _, err := run(filepath.Join(raiz, "tools", "tailscale"), env, "go", "build", "-trimpath", "-buildvcs=false",
			"-tags", string(tags[1]), "-ldflags", ldflagsSinVersion, "-o", filepath.Join(salida, u), "tailscale.com/cmd/"+u); err != nil {
			return err
		}
	}
	return nil
}

// entornoGo es el entorno para compilar: el Go exacto de go.mod (se descarga si
// falta) y nada de la configuración de Go o de git de esta máquina, que podría
// cambiar los binarios. Las cachés sí son las de siempre.
func entornoGo(run ejecutor, raiz string) ([]string, error) {
	mod, err := os.ReadFile(filepath.Join(raiz, "go.mod"))
	if err != nil {
		return nil, err
	}
	var version string
	if p := reToolchain.FindSubmatch(mod); p != nil {
		version = string(p[1])
	} else if p := reGo.FindSubmatch(mod); p != nil {
		version = "go" + string(p[1])
	} else {
		return nil, errors.New("go.mod no dice qué versión de Go usar")
	}
	out, err := run(raiz, nil, "go", "env", "GOCACHE", "GOMODCACHE")
	if err != nil {
		return nil, err
	}
	cachés := strings.Split(strings.ReplaceAll(strings.TrimSpace(string(out)), "\r", ""), "\n")
	if len(cachés) != 2 {
		return nil, fmt.Errorf("go env: %q", out)
	}
	return append(sinVariables(os.Environ(), "GO", "CGO_", "GIT_"),
		"GOCACHE="+cachés[0], "GOMODCACHE="+cachés[1], "GOTOOLCHAIN="+version,
		"GOENV=off", "GOWORK=off", "CGO_ENABLED=0", "GOOS=android", "GOARCH=arm64"), nil
}

// sinVariables quita de env las variables que empiezan por alguno de los prefijos.
func sinVariables(env []string, prefijos ...string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return slices.ContainsFunc(prefijos, func(p string) bool {
			return strings.HasPrefix(strings.ToUpper(kv), p) // en Windows da igual mayúsculas que minúsculas
		})
	})
}

// comparar mira que los binarios compilados aquí, en dir, sean los de release.json,
// y devuelve una explicación por cada uno que no. ci es la carpeta con los de CI.
func comparar(units map[string]string, raiz, dir, ci string) ([]string, error) {
	dirs, err := binarios(raiz)
	if err != nil {
		return nil, err
	}
	var difs []string
	for _, u := range slices.Sorted(maps.Keys(units)) {
		if dirs[u] == "" && !slices.Contains(tailscale, u) {
			difs = append(difs, fmt.Sprintf("%s: va en el paquete, pero no sale de este código", u))
			continue
		}
		sum, _, err := huella(filepath.Join(dir, u))
		if err != nil {
			return nil, err
		}
		if sum != units[u] {
			difs = append(difs, fmt.Sprintf("%s: el de CI no es el que sale de este código. %s", u, porQue(filepath.Join(ci, u), filepath.Join(dir, u))))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(dirs)) {
		if units[name] == "" {
			difs = append(difs, fmt.Sprintf("%s: está en %s, pero falta en el paquete", name, dirs[name]))
		}
	}
	return difs, nil
}

// porQue busca en los datos de compilación que Go deja en cada binario una causa
// inocente de que sean distintos.
func porQue(ci, pc string) string {
	a, err1 := buildinfo.ReadFile(ci)
	b, err2 := buildinfo.ReadFile(pc)
	if err1 != nil || err2 != nil {
		return "El de CI no parece un programa de Go normal: no lo apruebes."
	}
	var d []string
	if a.GoVersion != b.GoVersion {
		d = append(d, fmt.Sprintf("Go %s en CI y %s aquí", a.GoVersion, b.GoVersion))
	}
	datos := func(i *buildinfo.BuildInfo) map[string]string {
		m := map[string]string{"paquete": i.Path, "módulo " + i.Main.Path: i.Main.Version}
		for _, s := range i.Settings {
			m[s.Key] = s.Value
		}
		for _, dep := range i.Deps {
			for dep.Replace != nil {
				dep = dep.Replace
			}
			m["módulo "+dep.Path] = dep.Version + " " + dep.Sum
		}
		return m
	}
	ma, mb := datos(a), datos(b)
	keys := maps.Clone(ma)
	maps.Copy(keys, mb)
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if ma[k] != mb[k] {
			d = append(d, fmt.Sprintf("%s: %q en CI y %q aquí", k, ma[k], mb[k]))
		}
	}
	if len(d) == 0 {
		return "Se compilaron con el mismo Go, las mismas opciones y las mismas dependencias, así que lo distinto es el código: no lo apruebes sin saber por qué."
	}
	return "No se compilaron igual: " + limpio(strings.Join(d[:min(len(d), 5)], "; ")) + "."
}
