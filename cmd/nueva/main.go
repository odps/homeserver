// Command nueva hace una app a partir de _plantilla y la apunta donde hace falta:
// cmd/hs/apps.go, deploy/apps.json, la lista de apps que cifran (platform/app) y la de las
// que tienen API (internal/gateway).
//
//	go run ./cmd/nueva recetas "Recetas"
//	go run ./cmd/nueva -acento "#2b5c86,#8db8f2" recetas "Recetas"
//
// Va aparte de hs porque solo sirve con el código delante: en el móvil sería peso, y una
// orden que escribe ficheros en el mismo binario que atiende a la red. La plantilla no se
// incrusta: se lee de la carpeta, y así siempre es la del código que se está tocando. No
// está en apps/ porque de ahí salen las migraciones de cada release (cmd/release).
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

func main() {
	accent := flag.String("acento", templateAccent, "el color de la app, en claro y en oscuro")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "uso: go run ./cmd/nueva [-acento #claro,#oscuro] nombre \"Título\"")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 2 {
		flag.Usage()
		os.Exit(2)
	}
	name := flag.Arg(0)
	port, err := create(".", name, flag.Arg(1), *accent)
	if err != nil {
		fmt.Fprintln(os.Stderr, "nueva:", err)
		os.Exit(1)
	}
	fmt.Printf(`Hecha: apps/%[1]s, en el puerto %[2]d.

  go run ./cmd/hs openapi -w api/openapi                                   y cada vez que cambies una operación
  ANOTAR_HERRAMIENTAS=1 go test ./cmd/hs -run TestEvaluationTools          igual, para el examen del asistente
  go test ./apps/%[1]s ./cmd/hs                                            con TEST_DATABASE_URL
  HS_VER=127.0.0.1:8899 go test ./apps/%[1]s -run TestSee -timeout 0       para verla
  go run ./platform/ui/iconos apps/%[1]s                                   al acabar su icon.svg

Antes de publicarla, revisa sus tools en apps/asistente/politica.go: el asistente tiene
que saber cuáles borran. Desde el chat no se podrá borrar nada de ella hasta que alguien
lo permita a mano. Lo demás, en docs/CONVENTIONS.md, «Operaciones».
`, name, port)
}

// Lo que cambia en la plantilla. Son palabras que no salen en ella para otra cosa.
const (
	templateDir    = "cmd/nueva/_plantilla"
	templateName   = "plantilla"
	templateTitle  = "Plantilla"
	templateAccent = "#5b4b8a,#c3b6f0"
)

var (
	reName   = regexp.MustCompile(`^[a-z][a-z0-9_]{1,19}$`)
	reTitle  = regexp.MustCompile(`^\p{L}[\p{L}\p{N} -]{0,23}$`) // va en Go, en HTML y en los textos
	reAccent = regexp.MustCompile(`^#[0-9a-f]{6},#[0-9a-f]{6}$`)
	reUnit   = regexp.MustCompile(`"name": "suite",[^\]]*?"apps": \[[^\]]*"\]`)
	reOneApp = regexp.MustCompile(`(?m)^    \{ "name": "[a-z0-9_]+", "port": \d+.*\}(,?)$`)
)

// notNames no pueden ser una app: son otra cosa en cmd/hs, en el móvil, en PostgreSQL o en
// la dirección (reserved, en internal/gateway).
var notNames = []string{templateName, "app", "apps", "main", "hs", "api", "public", "static", "login", "logout", "panel", "administracion", "avisos", "healthz", "gateway", "updater", "netwatch", "tailscale", "tailscaled", "tailscale_web", "current"}

// create hace la app en el módulo de root y dice qué puerto le ha tocado. Lo prepara todo
// antes de escribir nada: si algo no cuadra, el código se queda como estaba.
func create(root, name, title, accent string) (port int, err error) {
	switch {
	case !reName.MatchString(name) || strings.HasPrefix(name, "pg_"):
		return 0, fmt.Errorf("«%s» no vale: minúsculas, números y _, de 2 a 20, empezando por una letra", name)
	case token.IsKeyword(name) || slices.Contains(notNames, name):
		return 0, fmt.Errorf("«%s» ya es otra cosa", name)
	case !reTitle.MatchString(title):
		return 0, fmt.Errorf("el título «%s» no vale: letras, números y espacios, hasta 24", title)
	case !reAccent.MatchString(accent):
		return 0, errors.New("el acento son dos colores: #1f6a66,#72d1c8")
	}
	dir := "apps/" + name
	if _, err := os.Stat(filepath.Join(root, dir)); err == nil {
		return 0, fmt.Errorf("%s ya existe", dir)
	}
	files, err := fromTemplate(root, name, title, accent)
	if err != nil {
		return 0, err
	}
	edit := func(file string, change func(string) (string, error)) {
		if err != nil {
			return
		}
		var b []byte
		if b, err = os.ReadFile(filepath.Join(root, file)); err != nil {
			return
		}
		var s string
		if s, err = change(string(b)); err != nil {
			err = fmt.Errorf("%s: %w", file, err)
			return
		}
		files[file] = []byte(s)
	}
	edit("cmd/hs/apps.go", func(s string) (string, error) { return addToHs(s, name) })
	edit("deploy/apps.json", func(s string) (out string, err error) { out, port, err = addToDeploy(s, name, title); return })
	edit("platform/app/clave_apps_test.go", func(s string) (string, error) {
		return insert(s, "var sealedApps = map[string]map[string]string{\n", "\t\""+name+"\": {},\n")
	})
	edit("internal/gateway/api.go", func(s string) (string, error) {
		return insert(s, "var conAPI = map[string]bool{\n", "\t\""+name+"\": true,\n")
	})
	if err != nil {
		return 0, err
	}
	for file, b := range files {
		file = filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return 0, err
		}
		if err := os.WriteFile(file, b, 0o644); err != nil {
			return 0, err
		}
	}
	return port, nil
}

// fromTemplate son los ficheros de la app, por su ruta en el módulo.
func fromTemplate(root, name, title, accent string) (map[string][]byte, error) {
	light, dark, _ := strings.Cut(accent, ",")
	oldLight, oldDark, _ := strings.Cut(templateAccent, ",")
	words := strings.NewReplacer(templateName, name, templateTitle, title, oldLight, light, oldDark, dark)
	files := map[string][]byte{}
	src := os.DirFS(filepath.Join(root, templateDir))
	err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		if ext := path.Ext(p); ext != ".png" {
			b = []byte(words.Replace(string(b)))
			if ext == ".go" { // con un nombre más largo, lo alineado se mueve
				if b, err = format.Source(b); err != nil {
					return fmt.Errorf("%s: %w", p, err)
				}
			}
		}
		files["apps/"+name+"/"+words.Replace(p)] = b
		return nil
	})
	if err == nil && len(files) == 0 {
		err = fmt.Errorf("%s está vacía", templateDir)
	}
	return files, err
}

// addToHs añade el import y la línea de la app, en su sitio por orden alfabético.
func addToHs(s, name string) (string, error) {
	s, err := insert(s, "import (\n", "\t\"homeserver/apps/"+name+"\"\n") // format los ordena
	if err != nil {
		return "", err
	}
	lines := strings.SplitAfter(s, "\n")
	at := 0
	for i, l := range lines {
		other, spec, ok := strings.Cut(strings.TrimSpace(l), "\": ")
		if !ok || !strings.HasSuffix(spec, ".Spec,") {
			continue
		}
		if at == 0 || strings.TrimPrefix(other, `"`) < name {
			at = i
			if strings.TrimPrefix(other, `"`) < name {
				at++
			}
		}
	}
	if at == 0 {
		return "", errors.New("no encuentro la lista de apps")
	}
	return gofmt(strings.Join(slices.Insert(lines, at, "\t\""+name+"\": "+name+".Spec,\n"), ""))
}

// addToDeploy añade la app detrás de las que ocupan una línea, con el puerto siguiente al
// más alto, y a la unidad «suite», si la hay. Allí va la última: la primera es la que da su
// servicio a todas, y cambiarla es moverlas.
func addToDeploy(s, name, title string) (string, int, error) {
	var m struct {
		Apps []struct {
			Name string
			Port int
		}
		Units []json.RawMessage
	}
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return "", 0, err
	}
	port := 0
	for _, a := range m.Apps {
		if a.Name == name {
			return "", 0, errors.New("ya está")
		}
		port = max(port, a.Port+1)
	}
	found := reOneApp.FindAllStringSubmatchIndex(s, -1)
	if port == 0 || found == nil {
		return "", 0, errors.New("no encuentro la lista de apps")
	}
	last := found[len(found)-1]
	end, comma := last[1], s[last[2]:last[3]]
	line := fmt.Sprintf(`    { "name": "%s", "port": %d, "title": "%s" }`, name, port, title)
	s = s[:end-len(comma)] + ",\n" + line + comma + s[end:]
	if at := reUnit.FindStringIndex(s); at != nil {
		s = s[:at[1]-1] + `, "` + name + `"]` + s[at[1]:]
	} else if len(m.Units) > 0 {
		return "", 0, errors.New("no encuentro la unidad suite")
	}
	if !json.Valid([]byte(s)) {
		return "", 0, errors.New("no sé dónde ponerla")
	}
	return s, port, nil
}

// insert pone text detrás de mark, que tiene que salir una vez.
func insert(s, mark, text string) (string, error) {
	if strings.Count(s, mark) != 1 {
		return "", fmt.Errorf("no encuentro «%s»", strings.TrimSpace(mark))
	}
	before, after, _ := strings.Cut(s, mark)
	return gofmt(before + mark + text + after)
}

func gofmt(s string) (string, error) {
	b, err := format.Source([]byte(s))
	return string(b), err
}
