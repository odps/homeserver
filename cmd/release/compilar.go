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

const ldflags = "-s -w"

// Las etiquetas de Tailscale se leen de build.sh.
var (
	reTailscale = regexp.MustCompile(`(?m)^TAILSCALE_TAGS=([a-z_,]+)\r?$`)
	reToolchain = regexp.MustCompile(`(?m)^toolchain (go[0-9][0-9a-z.]*)\s*$`)
	reGo        = regexp.MustCompile(`(?m)^go ([0-9][0-9a-z.]*)\s*$`)
)

// tailscale son sus dos programas; el servicio tailscale_web ejecuta tailscaled.
var tailscale = []string{"tailscale", "tailscaled"}

const paqueteTailscale = "tailscale.com/cmd/"

// binarios son los del paquete del móvil. Las apps y los demás servicios son enlaces a
// hs.
var binarios = append([]string{"hs"}, tailscale...)

func opcionesTailscale(raiz string) (opcionesGo, error) {
	build, err := os.ReadFile(filepath.Join(raiz, "deploy", "build.sh"))
	if err != nil {
		return opcionesGo{}, err
	}
	tags := reTailscale.FindSubmatch(build)
	if tags == nil {
		return opcionesGo{}, errors.New("deploy/build.sh no dice cómo compilar Tailscale: hay que actualizar cmd/release/compilar.go")
	}
	return opcionesGo{ldflags: ldflags, tags: string(tags[1])}, nil
}

// compilar deja en salida los binarios del móvil, para android/arm64, como build.sh.
func compilar(run ejecutor, raiz, salida string) error {
	env, err := entornoGo(run, raiz)
	if err != nil {
		return err
	}
	o, err := opcionesTailscale(raiz)
	if err != nil {
		return err
	}
	build := func(dir string, o opcionesGo, name, pkg string) error {
		args := append([]string{"build"}, o.args()...)
		_, err := run(dir, env, "go", append(args, "-o", filepath.Join(salida, name), pkg)...)
		return err
	}
	if err := build(raiz, opcionesHs, "hs", "./"+dirHs); err != nil {
		return err
	}
	for _, name := range tailscale {
		if err := build(filepath.Join(raiz, "tools", "tailscale"), o, name, paqueteTailscale+name); err != nil {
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
func comparar(units map[string]string, dir, ci string) ([]string, error) {
	var difs []string
	for _, u := range binarios {
		sum, _, err := huella(filepath.Join(dir, u))
		if err != nil {
			return nil, err
		}
		if sum != units[u] {
			difs = append(difs, fmt.Sprintf("%s: el de CI no es el que sale de este código. %s", u, porQue(filepath.Join(ci, u), filepath.Join(dir, u))))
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
