package main

import (
	"archive/zip"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"homeserver/platform/builds"
)

// módulos es un repositorio de módulos de Go en disco, para cambiar de versión una
// dependencia sin red, y el ejecutor que lo usa.
type módulos struct {
	dir     string
	env     []string
	version string // si no está vacía, la que dice «go env GOVERSION»
}

func nuevosMódulos(t *testing.T) *módulos {
	t.Helper()
	m := &módulos{dir: t.TempDir()}
	// El Go que toque, sin que tenga que buscarlo en la caché, que aquí es otra.
	out, err := ejecutar(raizRepo, nil, "go", "env", "GOROOT")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(strings.TrimSpace(string(out)), "bin")+string(filepath.ListSeparator)+os.Getenv("PATH"))
	p := filepath.ToSlash(m.dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	m.env = []string{"GOPROXY=file://" + p, "GOSUMDB=off", "GOFLAGS=-modcacherw", "GOMODCACHE=" + t.TempDir()}
	return m
}

func (m *módulos) publica(t *testing.T, mod, version, code string) {
	t.Helper()
	dir := filepath.Join(m.dir, filepath.FromSlash(mod), "@v")
	gomod := "module " + mod + "\n\ngo 1.21\n"
	z := filepath.Join(dir, version+".zip")
	err := errors.Join(os.MkdirAll(dir, 0o700),
		os.WriteFile(filepath.Join(dir, version+".mod"), []byte(gomod), 0o600),
		os.WriteFile(filepath.Join(dir, version+".info"), []byte(`{"Version":"`+version+`"}`), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(z)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, text := range map[string]string{"go.mod": gomod, "x.go": code} {
		w, err := zw.Create(mod + "@" + version + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(text))
	}
	if err := errors.Join(zw.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
}

func (m *módulos) run(dir string, env []string, name string, args ...string) ([]byte, error) {
	if name == "go" && env != nil {
		if m.version != "" && slices.Equal(args, []string{"env", "GOVERSION"}) {
			return []byte(m.version + "\n"), nil
		}
		env = append(slices.Clone(env), m.env...)
	}
	return ejecutar(dir, env, name, args...)
}

// Cada cosa que entra en un programa cambia su huella, y solo la de los que la llevan. Con
// commits de verdad, sacados como en Linux y como en un Windows que cambia los finales
// de línea.
func TestHuellas(t *testing.T) {
	w := nuevoTaller(t)
	m := nuevosMódulos(t)
	for _, v := range []string{"v1.0.0", "v1.1.0"} {
		m.publica(t, "example.com/dep", v, "package dep\n\nconst V = \""+v+"\"\n")
		m.publica(t, "example.com/deprueba", v, "package deprueba\n\nconst V = \""+v+"\"\n")
	}
	get := func(mods ...string) {
		t.Helper()
		env := append(sinVariables(os.Environ(), "GO", "GIT_"), "GOWORK=off", "GOENV=off")
		if _, err := m.run(w.dir, env, "go", append([]string{"get"}, mods...)...); err != nil {
			t.Fatal(err)
		}
	}
	cambia := func(file, old, new string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(w.dir, file))
		text := strings.ReplaceAll(string(b), "\r\n", "\n") // los pone git, con autocrlf
		if err != nil || !strings.Contains(text, old) {
			t.Fatalf("%s no dice %q (%v)", file, old, err)
		}
		w.write(file, strings.Replace(text, old, new, 1))
	}
	añade := func(file, text string) { t.Helper(); cambia(file, "", text) }

	w.write("apps/hola/dep.go", "package hola\n\nimport _ \"example.com/dep\"\n\nfunc suma(a, b int64) int64\n")
	w.write("apps/hola/suma_arm64.s", "#include \"suma.h\"\n\nTEXT ·suma(SB), 4, $0-24\n\tRET\n")
	w.write("apps/hola/suma.h", "#define NADA 1\n")
	w.write("apps/hola/hola_test.go", "package hola\n\nimport _ \"example.com/deprueba\"\n")
	w.write("apps/hola/solo_windows.go", "package hola\n")
	w.write("apps/hola/imagen.bin", "\x00\x01\r\n\x02\n")
	w.write("apps/hola/imagen.go", "package hola\n\nimport _ \"embed\"\n\n//go:embed imagen.bin\nvar imagen []byte\n")
	w.write("apps/gastos/solo.go", "package gastos\n\nimport _ \"homeserver/platform/solo\"\n")
	w.write("platform/solo/solo.go", "package solo\n")
	w.write("platform/dehs/dehs.go", "package dehs\n")
	w.write("cmd/hs/otro.go", "package main\n\nimport _ \"homeserver/platform/dehs\"\n")
	get("example.com/dep@v1.0.0", "example.com/deprueba@v1.0.0")
	w.git(w.dir, "add", "-A")
	w.git(w.dir, "commit", "-qm", "base")
	base := w.git(w.dir, "rev-parse", "HEAD")

	copias := map[string]string{}
	for crlf, dir := range map[string]string{"false": "linux", "true": "windows"} {
		copias[crlf] = filepath.Join(t.TempDir(), dir)
		w.git(w.dir, "clone", "-q", "-c", "core.autocrlf="+crlf, "-c", "core.eol=lf", ".", copias[crlf])
	}
	// de hace un commit con lo que hay y calcula sus huellas en las dos copias.
	de := func() map[string]string {
		t.Helper()
		w.git(w.dir, "add", "-A")
		w.git(w.dir, "commit", "-q", "--allow-empty", "-m", "cambio")
		commit := w.git(w.dir, "rev-parse", "HEAD")
		type res struct {
			ids map[string]string
			err error
		}
		got := map[string]chan res{}
		for crlf, dir := range copias {
			w.git(dir, "fetch", "-q", "origin", "+HEAD:refs/heads/nueva")
			w.git(dir, "checkout", "-qf", "--detach", commit)
			w.git(dir, "clean", "-qfd")
			ch := make(chan res, 1)
			got[crlf] = ch
			go func() { ids, err := huellas(m.run, dir); ch <- res{ids, err} }()
		}
		linux, windows := <-got["false"], <-got["true"]
		if err := errors.Join(linux.err, windows.err); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(linux.ids, windows.ids) {
			t.Errorf("no dan lo mismo en Linux y en Windows: cambian %v", builds.Changed(builds.New(linux.ids), builds.New(windows.ids)))
		}
		return linux.ids
	}
	antes := de()
	if b, _ := os.ReadFile(filepath.Join(copias["true"], "apps/hola/texto.txt")); !strings.Contains(string(b), "\r\n") {
		t.Fatal("la copia de Windows no tiene los finales de línea de Windows: no se prueba nada")
	}
	if got := slices.Sorted(maps.Keys(antes)); !slices.Equal(got, []string{"gastos", "hola", "netwatch", "tailscale", "tailscaled"}) {
		t.Fatalf("programas: %v", got)
	}

	mod, err := os.ReadFile(filepath.Join(raizRepo, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	goActual := strings.Fields(reGo.FindString(string(mod)))[1]
	// bajaGo pone otra versión de Go en go.mod y sigue compilando con la misma.
	bajaGo := func(v string) { cambia("go.mod", "go "+goActual, "go "+v+"\n\ntoolchain go"+goActual) }

	const deHs, deTailscale = "gastos hola netwatch", "tailscale tailscaled"
	for _, c := range []struct {
		name    string
		cambio  func()
		cambian string
	}{
		{"nada", func() {}, ""},
		{"el código de una app", func() { añade("apps/hola/app.go", "// x\n") }, "hola"},
		{"un fichero embebido", func() { añade("apps/hola/texto.txt", "tres\n") }, "hola"},
		{"una línea en blanco", func() { añade("apps/hola/texto.txt", "\n") }, "hola"},
		{"un binario embebido", func() { w.write("apps/hola/imagen.bin", "\x00\x01\n\x02\n") }, "hola"},
		{"una migración nueva", func() { w.write("apps/hola/migrations/002.sql", "SELECT 1;\n") }, "hola"},
		{"ensamblador", func() { cambia("apps/hola/suma_arm64.s", "RET", "NOP\n\tRET") }, "hola"},
		{"una cabecera", func() { cambia("apps/hola/suma.h", "1", "2") }, "hola"},
		{"un fichero con otro nombre", func() {
			if err := os.Rename(filepath.Join(w.dir, "apps/hola/dep.go"), filepath.Join(w.dir, "apps/hola/deps.go")); err != nil {
				t.Fatal(err)
			}
		}, "hola"},
		{"lo que no se compila", func() {
			añade("apps/hola/hola_test.go", "// x\n")
			añade("apps/hola/solo_windows.go", "// x\n")
			w.write("apps/hola/LEEME.md", "x\n")
			w.write("README.md", "x\n")
		}, ""},
		{"un paquete de una sola app", func() { añade("platform/solo/solo.go", "// x\n") }, "gastos"},
		{"un paquete que usa cmd/hs", func() { añade("platform/app/app.go", "// x\n") }, deHs},
		{"un paquete al que solo llega cmd/hs", func() { añade("platform/dehs/dehs.go", "// x\n") }, deHs},
		{"el código de cmd/hs", func() { añade("cmd/hs/main.go", "// x\n") }, deHs},
		{"el perfil del compilador", func() { w.write("cmd/hs/default.pgo", "x") }, deHs},
		{"un import de más en la lista de apps", func() {
			cambia("cmd/hs/apps.go", "import (", "import (\n\t_ \"homeserver/platform/solo\"")
		}, "hola netwatch"}, // gastos ya lo llevaba
		{"una app nueva", func() {
			w.write("apps/nueva/app.go", "package nueva\n\nimport \"homeserver/platform/app\"\n\nfunc Spec() app.App { return app.App{} }\n")
			cambia("cmd/hs/apps.go", "import (", "import (\n\t\"homeserver/apps/nueva\"")
			cambia("cmd/hs/apps.go", "\"hola\"", "\"nueva\": nueva.Spec,\n\t\"hola\"")
		}, "nueva"},
		{"una app menos", func() {
			cambia("cmd/hs/apps.go", "\t\"homeserver/apps/gastos\"\n", "")
			cambia("cmd/hs/apps.go", "\t\"gastos\": gastos.Spec,\n", "")
		}, "gastos"},
		{"otra función en la lista", func() { cambia("cmd/hs/apps.go", "gastos.Spec", "gastos.Otra") }, "gastos"},
		{"la versión de un módulo", func() { get("example.com/dep@v1.1.0") }, "hola"},
		{"la de uno que solo usan los tests", func() { get("example.com/deprueba@v1.1.0") }, ""},
		{"la suma de un módulo", func() { // la misma versión, publicada otra vez con otro código
			m.publica(t, "example.com/dep", "v1.0.0", "package dep\n\nconst V = \"otra\"\n")
			m.env = append(slices.Clone(m.env), "GOMODCACHE="+t.TempDir())
			w.write("go.sum", "")
			get("example.com/dep@v1.0.0", "example.com/deprueba@v1.0.0")
		}, "hola"},
		{"el Go del módulo", func() { bajaGo("1.26.0") }, deHs},
		{"el Go del módulo, sin que cambie GODEBUG", func() { bajaGo(goActual[:strings.LastIndex(goActual, ".")] + "rc1") }, deHs},
		{"un ajuste de GODEBUG", func() { añade("go.mod", "godebug panicnil=1\n\n") }, deHs},
		{"las etiquetas de Tailscale", func() { cambia("deploy/build.sh", "TAILSCALE_TAGS=ts_omit_ssh,", "TAILSCALE_TAGS=") }, deTailscale},
		{"Tailscale", func() { añade("tools/tailscale/falso/cmd/tailscaled/main.go", "// x\n") }, "tailscaled"},
		{"otra versión de Go", func() { m.version = "go9.9.9" }, deHs + " " + deTailscale},
		{"otras opciones de compilar", func() { opcionesHs.ldflags = "-s" }, deHs},
		{"otras etiquetas", func() { opcionesHs.tags = "algo" }, deHs},
	} {
		w.git(w.dir, "reset", "-q", "--hard", base)
		w.git(w.dir, "clean", "-qfd")
		opciones, env := opcionesHs, m.env
		c.cambio()
		got := de()
		m.version, opcionesHs, m.env = "", opciones, env
		if got := strings.Join(builds.Changed(builds.New(antes), builds.New(got)), " "); got != c.cambian {
			t.Errorf("%s: cambian [%s], quiero [%s]", c.name, got, c.cambian)
		}
	}
}

// Las listas de cmd/hs no entran en la huella de los demás: lo que no sea una línea
// normal se tiene que ver.
func TestProgramas(t *testing.T) {
	const app = "package main\n\nimport (\n\t\"homeserver/apps/hola\"\n\t\"homeserver/platform/app\"\n)\n\n"
	const mapa = "var apps = map[string]func() app.App{\"hola\": hola.Spec}\n"
	const serv = "package main\n\nvar services = map[string]func(args []string) int{}\n"
	lee := func(apps, servicios string) (map[string]programa, []string, error) {
		dir := t.TempDir()
		os.MkdirAll(filepath.Join(dir, "cmd", "hs"), 0o700)
		for f, s := range map[string]string{"main.go": "package main\n\nimport _ \"fmt\"\n", "apps.go": apps, "servicios.go": servicios, "x_test.go": "nada"} {
			if s == "" {
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, "cmd", "hs", f), []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		progs, comunes, _, err := programas(dir)
		return progs, comunes, err
	}
	progs, comunes, err := lee(app+mapa, serv)
	if err != nil || len(progs) != 1 || progs["hola"] != (programa{"apps", "homeserver/apps/hola", "Spec"}) {
		t.Fatalf("%v %v", progs, err)
	}
	if slices.Sort(comunes); !slices.Equal(comunes, []string{"fmt", "homeserver/platform/app"}) {
		t.Fatalf("comunes: %v", comunes)
	}
	for name, c := range map[string][2]string{
		"una función":           {app + mapa + "\nfunc init() {}\n", serv},
		"otra variable":         {app + mapa + "\nvar x = 1\n", serv},
		"una función en línea":  {app + strings.Replace(mapa, "hola.Spec", "func() app.App { return hola.Spec() }", 1), serv},
		"una llamada":           {app + strings.Replace(mapa, "hola.Spec", "hola.Otra()", 1), serv},
		"una constante":         {app + strings.Replace(mapa, `"hola"`, "nombre", 1), serv},
		"un paquete sin import": {app + strings.Replace(mapa, "hola.Spec", "otra.Spec", 1), serv},
		"una directiva":         {app + "//go:linkname x y\n" + mapa, serv},
		"dos con el nombre":     {app + mapa, strings.Replace(strings.Replace(serv, "{}", `{"hola": hola.Main}`, 1), "\n\n", "\n\nimport \"homeserver/internal/hola\"\n\n", 1)},
		"un nombre raro":        {app + strings.Replace(mapa, `"hola"`, `"../hola"`, 1), serv},
		"hs":                    {app + strings.Replace(mapa, `"hola"`, `"hs"`, 1), serv},
		"sin mapa":              {"package main\n", serv},
		"sin servicios.go":      {app + mapa, ""},
	} {
		if progs, _, err := lee(c[0], c[1]); err == nil {
			t.Errorf("%s: se admite: %v", name, progs)
		}
	}
	// Los de verdad: todos los de apps.json, y los servicios.
	enlaces, err := enlacesDe(raizRepo)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"gastos", "gateway", "netwatch", "updater"} {
		if !slices.Contains(enlaces, s) {
			t.Errorf("falta %s en cmd/hs", s)
		}
	}
}

// Una carpeta vendor se compilaría en vez de lo que dice go.mod, sin que se notara aquí.
func TestHuellasSinVendor(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "vendor"), 0o700)
	if _, err := huellas(ejecutar, dir); err == nil || !strings.Contains(err.Error(), "vendor") {
		t.Fatal(err)
	}
}

// Con los nombres de dos paquetes cruzados, el hash de cada programa saldría del código
// del otro.
func TestHuellasNombresCruzados(t *testing.T) {
	w := nuevoTaller(t)
	for name, otro := range map[string]string{"gastos": "hola", "hola": "gastos"} {
		file := "apps/" + name + "/app.go"
		b, err := os.ReadFile(filepath.Join(w.dir, file))
		if err != nil {
			t.Fatal(err)
		}
		w.write(file, strings.Replace(string(b), "package "+name, "package "+otro, 1))
	}
	if _, err := huellas(ejecutar, w.dir); err == nil || !strings.Contains(err.Error(), "se llama") {
		t.Fatalf("%v", err)
	}
	// Con su alias se sabe cuál es cada uno.
	w.write("cmd/hs/apps.go", "package main\n\nimport (\n\tgastos \"homeserver/apps/hola\"\n\thola \"homeserver/apps/gastos\"\n\t\"homeserver/platform/app\"\n)\n\nvar apps = map[string]func() app.App{\n\t\"gastos\": gastos.Spec,\n\t\"hola\": hola.Spec,\n}\n")
	textos, err := recetas(ejecutar, w.dir)
	if err != nil || !strings.Contains(textos["gastos"], "paquete homeserver/apps/hola") || strings.Contains(textos["gastos"], "paquete homeserver/apps/gastos") {
		t.Fatalf("%v\n%s", err, textos["gastos"])
	}
}

func TestEnseñarBuilds(t *testing.T) {
	w := nuevoTaller(t)
	c, out := prueba(nil)
	if err := run([]string{"builds", "-raiz", w.dir}, c); err != nil {
		t.Fatal(err)
	}
	if b, err := builds.Parse(out.Bytes()); err != nil || b.ID("hola") == "" {
		t.Fatalf("%v\n%s", err, out)
	}
	out.Reset()
	if err := run([]string{"builds", "-raiz", w.dir, "-detalle", "hola"}, c); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"paquete homeserver/apps/hola", `"migrations/001_hola.sql"`, "paquete homeserver/cmd/hs", `"main.go"`, "homeserver/platform/app"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("no dice %s:\n%s", s, out)
		}
	}
	if s := out.String(); strings.Contains(s, "apps/gastos") || strings.Contains(s, listaApps) || strings.Contains(s, filepath.Base(w.dir)+string(filepath.Separator)) {
		t.Errorf("dice de más:\n%s", s)
	}
	if err := run([]string{"builds", "-raiz", w.dir, "-detalle", "nadie"}, c); err == nil {
		t.Error("un programa que no hay")
	}
}
