package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/builds"
	"homeserver/platform/firma"
)

// raizRepo es el repositorio de verdad.
var raizRepo = filepath.Join("..", "..")

// github hace de GitHub (el programa gh) sobre una carpeta por release.
type github struct {
	t        *testing.T
	dir      string
	borrador map[string]bool
	ultima   string
	ordenes  []string
}

func (g *github) run(dir string, env []string, name string, args ...string) ([]byte, error) {
	if name != "gh" {
		// En el PC no se ejecuta nada del código que se está comprobando: go solo lee y
		// compila.
		if name != "git" && !(name == "go" && slices.Contains([]string{"env", "list", "build"}, args[0])) || strings.Contains(strings.Join(args, " "), "exec") {
			g.t.Errorf("ejecuta %s %q", name, args)
		}
		return ejecutar(dir, env, name, args...)
	}
	if n := len(args); n < 2 || args[n-2] != "--repo" || args[n-1] != "ana/homeserver" {
		return nil, fmt.Errorf("gh sin decir el repositorio: %q", args)
	}
	args = args[:len(args)-2]
	g.ordenes = append(g.ordenes, args[1])
	opt := func(name string) string {
		if i := slices.Index(args, name); i >= 0 {
			return args[i+1]
		}
		return ""
	}
	tag := args[2]
	switch args[1] {
	case "list":
		type rel struct {
			TagName  string `json:"tagName"`
			IsDraft  bool   `json:"isDraft"`
			IsLatest bool   `json:"isLatest"`
		}
		var list []rel
		for t, d := range g.borrador {
			list = append(list, rel{t, d, t == g.ultima})
		}
		return json.Marshal(list)
	case "download":
		files, _ := filepath.Glob(filepath.Join(g.dir, tag, "*"))
		n := 0
		for _, f := range files {
			if p := opt("--pattern"); p == "" || p == filepath.Base(f) {
				b, err := os.ReadFile(f)
				if err != nil {
					return nil, err
				}
				os.MkdirAll(opt("--dir"), 0o700)
				if err := os.WriteFile(filepath.Join(opt("--dir"), filepath.Base(f)), b, 0o600); err != nil {
					return nil, err
				}
				n++
			}
		}
		if n == 0 {
			return nil, errors.New("no assets match")
		}
		return nil, nil
	case "upload":
		b, err := os.ReadFile(args[3])
		if err != nil {
			return nil, err
		}
		return nil, os.WriteFile(filepath.Join(g.dir, tag, filepath.Base(args[3])), b, 0o600)
	case "edit":
		if !slices.Contains(args, "--draft=false") || !slices.Contains(args, "--latest") {
			return nil, fmt.Errorf("%q", args)
		}
		g.borrador[tag], g.ultima = false, tag
		return nil, nil
	}
	return nil, fmt.Errorf("gh %q", args)
}

// taller es un repositorio pequeño, con su origin, y un GitHub falso.
type taller struct {
	*testing.T
	dir string // el repositorio del PC
	gh  *github
	n   int
}

func nuevoTaller(t *testing.T) *taller {
	reales := embebidas
	embebidas = func() []firma.PublicKey { return nil }
	t.Cleanup(func() { embebidas = reales })
	if testing.Short() {
		t.Skip("compila de verdad")
	}
	base := t.TempDir()
	w := &taller{T: t, dir: filepath.Join(base, "repo"), gh: &github{t: t, dir: filepath.Join(base, "github"), borrador: map[string]bool{}}}
	w.git(base, "init", "-q", "--bare", "-b", "main", "origin.git")
	w.git(base, "init", "-q", "-b", "main", "repo")
	w.git(w.dir, "remote", "add", "origin", filepath.Join(base, "origin.git"))
	// Como en un Windows cualquiera, y sin .gitattributes: aun así, lo que se
	// compila tiene que llevar los finales de línea de git.
	w.git(w.dir, "config", "core.autocrlf", "true")
	w.git(w.dir, "config", "core.safecrlf", "false")
	for _, f := range []string{"deploy/build.sh", rutaClaves, "platform/firma/firma.go"} {
		b, err := os.ReadFile(filepath.Join(raizRepo, f))
		if err != nil {
			t.Fatal(err)
		}
		w.write(f, string(b))
	}
	w.claves("", "")
	mod, err := os.ReadFile(filepath.Join(raizRepo, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	w.write("go.mod", "module homeserver\n\n"+reGo.FindString(string(mod))+"\n")
	w.write("deploy/apps.json", `{"apps":[{"name":"hola"},{"name":"gastos","port":1},{"name":"otra","kind":"node","vendor":{"repo":"ana/otra","tag":"v1","asset":"otra.tar.gz","sha256":"`+strings.Repeat("a", 64)+`","dir":"otra"}}]}`)
	// hs, con la forma del de verdad.
	w.write("platform/app/app.go", "package app\n\ntype App struct{ Title string }\n")
	w.write("cmd/hs/main.go", "package main\n\nimport \"homeserver/platform/app\"\n\nfunc main() {\n\tfor _, spec := range apps {\n\t\tvar a app.App = spec()\n\t\tprintln(a.Title)\n\t}\n\tfor _, run := range services {\n\t\trun(nil)\n\t}\n}\n")
	w.write("cmd/hs/apps.go", "package main\n\nimport (\n\t\"homeserver/apps/gastos\"\n\t\"homeserver/apps/hola\"\n\t\"homeserver/platform/app\"\n)\n\nvar apps = map[string]func() app.App{\n\t\"gastos\": gastos.Spec,\n\t\"hola\": hola.Spec,\n}\n")
	w.write("cmd/hs/servicios.go", "package main\n\nimport \"homeserver/internal/netwatch\"\n\nvar services = map[string]func(args []string) int{\"netwatch\": netwatch.Main}\n")
	w.write("internal/netwatch/main.go", "package netwatch\n\nfunc Main([]string) int { println(\"netwatch\"); return 0 }\n")
	for name, files := range map[string]string{"hola": "texto.txt migrations", "gastos": "texto.txt"} {
		w.write("apps/"+name+"/app.go", "package "+name+"\n\nimport (\n\t\"embed\"\n\n\t\"homeserver/platform/app\"\n)\n\n//go:embed "+files+"\nvar files embed.FS\n\nfunc Spec() app.App {\n\tb, _ := files.ReadFile(\"texto.txt\")\n\treturn app.App{Title: string(b)}\n}\n")
		w.write("apps/"+name+"/texto.txt", "uno\ndos\n")
	}
	// Tailscale, uno de mentira: el de verdad tarda minutos en compilarse.
	w.write("tools/tailscale/go.mod", "module homeserver/tools/tailscale\n\n"+reGo.FindString(string(mod))+"\n\nrequire tailscale.com v1.0.0\n\nreplace tailscale.com => ./falso\n")
	w.write("tools/tailscale/falso/go.mod", "module tailscale.com\n\ngo 1.21\n")
	for _, name := range tailscale {
		w.write("tools/tailscale/falso/cmd/"+name+"/main.go", "package main\n\nfunc main() { println(\""+name+"\") }\n")
	}
	w.write("apps/hola/migrations/001_hola.sql", "-- clase: expand\nCREATE TABLE a ();\n")
	return w
}

func (w *taller) git(dir string, args ...string) string {
	w.Helper()
	out, err := ejecutar(dir, append(sinVariables(os.Environ(), "GIT_"), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Ana", "GIT_AUTHOR_EMAIL=ana@example.com", "GIT_COMMITTER_NAME=Ana", "GIT_COMMITTER_EMAIL=ana@example.com"), "git", args...)
	if err != nil {
		w.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func (w *taller) write(file, text string) {
	w.Helper()
	p := filepath.Join(w.dir, file)
	os.MkdirAll(filepath.Dir(p), 0o700)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		w.Fatal(err)
	}
}

func (w *taller) claves(actual, siguiente string) {
	w.write(rutaClaves, "package firma\n\nconst (\n\tclaveActual    = \""+actual+"\"\n\tclaveSiguiente = \""+siguiente+"\"\n)\n")
}

// ci hace un commit con lo que hay, lo sube y deja el borrador, como CI: en otra
// carpeta y con el código recién clonado. trampa puede cambiar el código antes de
// compilar.
func (w *taller) ci(trampa func(codigo string)) string {
	w.Helper()
	w.n++
	w.git(w.dir, "add", "-A")
	w.git(w.dir, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("cambio %d", w.n))
	w.git(w.dir, "push", "-q", "origin", "main")
	commit := w.git(w.dir, "rev-parse", "HEAD")
	tag := time.Date(2026, 1, 1, 0, 0, w.n, 0, time.UTC).Format("v20060102.150405-") + commit[:7]

	runner := w.TempDir()
	w.git(runner, "clone", "-q", filepath.Join(filepath.Dir(w.dir), "origin.git"), "src")
	src, bin, dist := filepath.Join(runner, "src"), filepath.Join(runner, "bin"), filepath.Join(w.gh.dir, tag)
	os.MkdirAll(dist, 0o700)
	os.MkdirAll(bin, 0o700)
	if trampa != nil {
		trampa(src)
	}
	if err := compilar(ejecutar, src, bin); err != nil {
		w.Fatal(err)
	}
	c, _ := prueba(nil)
	if err := empaquetar(c, ejecutar, opcionesPaquete{tag: tag, bin: bin, dir: dist, raiz: src}); err != nil {
		w.Fatal(err)
	}
	w.sumas(dist)
	if err := run([]string{"manifiesto", "-tag", tag, "-commit", commit, "-dir", dist, "-raiz", src}, c); err != nil {
		w.Fatal(err)
	}
	w.gh.borrador[tag] = true
	return tag
}

func (w *taller) sumas(dist string) {
	sum, _, err := huella(filepath.Join(dist, paqueteMovil))
	if err != nil {
		w.Fatal(err)
	}
	os.WriteFile(filepath.Join(dist, "checksums.txt"), []byte(sum+"  "+paqueteMovil+"\n"), 0o600)
}

// entrada es una del paquete.
type entrada struct {
	tar.Header
	datos []byte
}

func leerTar(t *testing.T, file string) (list []entrada) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return list
		}
		if err != nil {
			t.Fatal(err)
		}
		datos, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, entrada{*h, datos})
	}
}

func escribirTar(t *testing.T, file string, list []entrada) {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, e := range list {
		h := e.Header
		h.Size = int64(len(e.datos))
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		tw.Write(e.datos)
	}
	if err := errors.Join(tw.Close(), gz.Close(), os.WriteFile(file, b.Bytes(), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func fichero(name, text string) entrada {
	return entrada{tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755}, []byte(text)}
}

func enlace(name, to string) entrada {
	return entrada{tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: to, Mode: 0o755}, nil}
}

// trucar cambia el paquete de un borrador y pone en los demás ficheros lo que toque,
// como haría quien controlara CI: por fuera todo es coherente.
func (w *taller) trucar(dist string, cambiar func([]entrada) []entrada) {
	w.Helper()
	pkg := filepath.Join(dist, paqueteMovil)
	list := cambiar(leerTar(w.T, pkg))
	escribirTar(w.T, pkg, list)
	w.sumas(dist)
	file := filepath.Join(dist, firma.ManifestName)
	b, err := os.ReadFile(file)
	if err != nil {
		w.Fatal(err)
	}
	m, err := firma.Parse(b)
	if err != nil {
		w.Fatal(err)
	}
	for i, a := range m.Artifacts {
		if m.Artifacts[i].SHA256, m.Artifacts[i].Size, err = huella(filepath.Join(dist, a.Name)); err != nil {
			w.Fatal(err)
		}
	}
	m.Units = map[string]string{}
	for _, e := range list {
		if name, ok := strings.CutPrefix(e.Name, "./bin/"); ok && name != "" && e.Typeflag == tar.TypeReg {
			m.Units[name] = fmt.Sprintf("%x", sha256.Sum256(e.datos))
		}
	}
	if b, err = m.Encode(); err != nil {
		w.Fatal(err)
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		w.Fatal(err)
	}
}

// aprueba lanza «release aprobar» y comprueba que no deja nada detrás.
func (w *taller) aprueba(a *almacen, o opcionesAprobar, frases []string, lineas ...string) (string, error) {
	w.Helper()
	w.Chdir(w.dir)
	tmp := w.TempDir()
	w.Setenv("TMP", tmp)
	w.Setenv("TMPDIR", tmp)
	o.repo = "ana/homeserver"
	c, out := prueba(frases, lineas...)
	err := aprobar(c, w.gh.run, a, o)
	if left, _ := os.ReadDir(tmp); slices.ContainsFunc(left, func(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), "release-") }) {
		w.Errorf("quedan ficheros temporales: %v", left)
	}
	if l := w.git(w.dir, "worktree", "list"); strings.Contains(l, "\n") {
		w.Errorf("queda el worktree temporal:\n%s", l)
	}
	return out.String(), err
}

// publicada dice si el móvil la vería: publicada y, con keys, con una firma buena.
func (w *taller) publicada(tag string, keys []firma.PublicKey) error {
	if w.gh.borrador[tag] || w.gh.ultima != tag {
		return errors.New("sigue en borrador")
	}
	if len(keys) == 0 {
		return nil
	}
	b, _ := os.ReadFile(filepath.Join(w.gh.dir, tag, firma.ManifestName))
	sig, _ := os.ReadFile(filepath.Join(w.gh.dir, tag, firma.SigName))
	_, err := firma.Verify(b, sig, keys)
	return err
}

// La historia entera: sin claves, la primera firmada, y el cambio de clave.
func TestAprobar(t *testing.T) {
	w := nuevoTaller(t)
	a, pub := conClaves(t)

	// Transición: sin claves en el código se publica sin firma, tras lo mismo.
	t1 := w.ci(nil)
	out, err := w.aprueba(a, opcionesAprobar{soloComprobar: true}, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "byte a byte") || w.publicada(t1, nil) == nil {
		t.Fatalf("-solo-comprobar ha publicado o no ha comprobado:\n%s", out)
	}
	if out, err = w.aprueba(a, opcionesAprobar{}, nil, ""); err == nil || w.publicada(t1, nil) == nil {
		t.Fatalf("ha publicado sin un sí:\n%s", out)
	}
	if out, err = w.aprueba(a, opcionesAprobar{}, nil, "sí"); err != nil || !strings.Contains(out, "SIN FIRMA") {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := w.publicada(t1, nil); err != nil || slices.Contains(w.gh.ordenes, "upload") {
		t.Fatalf("transición: %v, %v", err, w.gh.ordenes)
	}

	// La que trae las claves se firma ya: así se ve que funcionan antes de exigirlas.
	w.claves(pub.Actual, pub.Siguiente)
	w.write("apps/hola/migrations/002_quita.sql", "-- clase: contract\nDROP TABLE a;\n")
	w.write("apps/hola/migrations/003_nose.sql", "SELECT 1;\n")
	t2 := w.ci(nil)
	if out, err = w.aprueba(a, opcionesAprobar{}, []string{"no es esta la frase"}, "sí"); err == nil || w.publicada(t2, nil) == nil {
		t.Fatalf("publicada con otra frase:\n%s", out)
	}
	// Empieza a exigirse la firma: hay que enseñar una copia de las claves, y buena.
	fuera := filepath.Join(t.TempDir(), "claves")
	for _, donde := range []string{"", fuera, a.dir} {
		if donde == a.dir {
			a.otroDisco = func(_, _ string) bool { return false }
		}
		if out, err = w.aprueba(a, opcionesAprobar{}, []string{frase}, donde, "sí"); err == nil || w.publicada(t2, nil) == nil {
			t.Fatalf("publicada sin una copia de las claves en otro disco (%q):\n%s", donde, out)
		}
	}
	a.otroDisco = func(_, _ string) bool { return true }
	if err := os.CopyFS(fuera, os.DirFS(a.dir)); err != nil {
		t.Fatal(err)
	}
	buena, _ := os.ReadFile(filepath.Join(fuera, ficheroCopias))
	os.WriteFile(filepath.Join(fuera, ficheroCopias), buena[:len(buena)-1], 0o600)
	if out, err = w.aprueba(a, opcionesAprobar{}, []string{frase}, fuera, "sí"); err == nil || !strings.Contains(err.Error(), ficheroCopias) || w.publicada(t2, nil) == nil {
		t.Fatalf("publicada con una copia estropeada: %v\n%s", err, out)
	}
	os.WriteFile(filepath.Join(fuera, ficheroCopias), buena, 0o600)
	if out, err = w.aprueba(a, opcionesAprobar{}, []string{frase}, fuera, "no"); err == nil || w.publicada(t2, nil) == nil {
		t.Fatalf("publicada con un no:\n%s", out)
	}
	if out, err = w.aprueba(a, opcionesAprobar{}, []string{frase}, `"`+fuera+`"`, "sí"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := w.publicada(t2, firma.ParseKeys(pub.Actual, "")); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"Publicada ahora:  " + t1, "Ana: cambio 2", "002_quita.sql — BORRA", "003_nose.sql — sin clase", "copia de seguridad",
		"CAMBIA QUIÉN PUEDE APROBAR", "Cambian y se reinician: hola, otra.", "Siguen iguales: gastos, netwatch, tailscale, tailscaled.", rutaClaves,
	} {
		if !strings.Contains(out, s) {
			t.Errorf("el resumen no dice %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "001_hola.sql") || strings.Contains(out, "cambio 1") {
		t.Errorf("el resumen cuenta cosas de antes:\n%s", out)
	}
	if b, _ := os.ReadFile(a.path("aprobaciones.log")); !strings.Contains(string(b), t2) {
		t.Error("no queda constancia en el PC")
	}

	// Cambio de clave: el móvil tiene las de antes y la firma es de la de repuesto.
	viejas := firma.ParseKeys(pub.Actual, pub.Siguiente)
	c, _ := prueba([]string{frase}, "sí")
	if err := a.rotar(c); err != nil {
		t.Fatal(err)
	}
	pub, _ = a.publicas()
	w.claves(pub.Actual, pub.Siguiente)
	t3 := w.ci(nil)
	if out, err = w.aprueba(a, opcionesAprobar{}, []string{frase}, "sí"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := w.publicada(t3, viejas); err != nil {
		t.Fatalf("el móvil con las claves de antes no la acepta: %v", err)
	}

	// Una versión que quita las claves dejaría el móvil sin protección.
	w.claves("", "")
	t4 := w.ci(nil)
	if out, err = w.aprueba(a, opcionesAprobar{}, []string{frase}, "sí"); err == nil || w.publicada(t4, nil) == nil {
		t.Fatalf("ha publicado una versión que quita las claves:\n%s", out)
	}
	// Y una con claves que no se tienen, sin forma de aprobar la siguiente.
	_, ajenas := conClaves(t)
	w.claves(ajenas.Actual, ajenas.Siguiente)
	t5 := w.ci(nil)
	if out, err = w.aprueba(a, opcionesAprobar{}, []string{frase}, "sí"); err == nil || !strings.Contains(err.Error(), "no podrías aprobar") || w.publicada(t5, nil) == nil {
		t.Fatalf("ha publicado una versión con claves ajenas: %v\n%s", err, out)
	}
}

// firmar deja la release tag publicada y firmada, sin pasar por aprobar.
func (w *taller) firmar(a *almacen, tag string) {
	w.Helper()
	k, err := a.claveFirma(ficheroActual, frase)
	if err != nil {
		w.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(w.gh.dir, tag, firma.ManifestName))
	if err != nil {
		w.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.gh.dir, tag, firma.SigName), firma.Sign(b, k), 0o600); err != nil {
		w.Fatal(err)
	}
	w.gh.borrador[tag], w.gh.ultima = false, tag
}

// El resumen se compara con la publicada: si GitHub dice que es una que la persona no ha
// firmado, no vale. Una falsa con el commit del borrador haría que saliera «no cambia nada».
func TestPublicadaFalsa(t *testing.T) {
	w := nuevoTaller(t)
	a, pub := conClaves(t)
	embebidas = func() []firma.PublicKey { return firma.ParseKeys(pub.Actual, pub.Siguiente) }
	w.claves(pub.Actual, pub.Siguiente)
	buena := w.ci(nil)
	w.firmar(a, buena)
	w.write("apps/hola/migrations/002_quita.sql", "-- clase: contract\nDROP TABLE a;\n")
	w.write("internal/netwatch/main.go", "package netwatch\n\nfunc Main([]string) int { println(\"otro\"); return 0 }\n")
	draft := w.ci(nil)

	falsa := "v20260101.000001-" + draft[len(draft)-7:]
	dir := filepath.Join(w.gh.dir, falsa)
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(w.gh.dir, draft))); err != nil {
		t.Fatal(err)
	}
	lista := filepath.Join(dir, firma.ManifestName)
	b, _ := os.ReadFile(lista)
	os.WriteFile(lista, bytes.ReplaceAll(b, []byte(draft), []byte(falsa)), 0o600)
	w.gh.borrador[falsa], w.gh.ultima = false, falsa
	mira := func(o opcionesAprobar) (string, error) { o.soloComprobar = true; return w.aprueba(a, o, nil) }
	rechaza := func(name string) {
		t.Helper()
		if out, err := mira(opcionesAprobar{}); err == nil || !strings.Contains(err.Error(), "la aprobaras tú") || strings.Contains(out, "==") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
	rechaza("sin firma")
	sig, _ := os.ReadFile(filepath.Join(w.gh.dir, buena, firma.SigName))
	os.WriteFile(filepath.Join(dir, firma.SigName), sig, 0o600)
	rechaza("con la firma de otra")
	b, _ = os.ReadFile(filepath.Join(w.gh.dir, buena, firma.ManifestName))
	os.WriteFile(lista, b, 0o600)
	rechaza("con la lista y la firma de otra")
	os.Remove(lista)
	rechaza("sin lista")
	delete(w.gh.borrador, falsa)
	w.gh.borrador["algo"], w.gh.ultima = false, "algo"
	rechaza("con otro nombre")
	delete(w.gh.borrador, "algo")

	w.gh.ultima = buena
	out, err := mira(opcionesAprobar{})
	if err != nil || strings.Contains(out, "AVISO: la última") {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, s := range []string{"Publicada ahora:  " + buena, "Ana: cambio 2", "002_quita.sql — BORRA", "se reinician: hola, netwatch, otra."} {
		if !strings.Contains(out, s) {
			t.Errorf("no dice %q:\n%s", s, out)
		}
	}

	// Si aquí consta otra como la última aprobada, se dice; también si no hay publicada.
	const aprobada = "v20260101.000000-abcdef0"
	a.apuntar("2026-01-01T00:00:00Z " + aprobada + " abcdef0" + strings.Repeat("0", 33) + " firmada")
	for _, ultima := range []string{buena, ""} {
		w.gh.ultima = ultima
		if out, err := mira(opcionesAprobar{}); err != nil || !strings.Contains(out, "AVISO: la última que se aprobó en este PC es "+aprobada) {
			t.Errorf("%v\n%s", err, out)
		}
	}

	// Tras perder las claves se instala una a mano, sin firma: solo diciéndolo.
	w.gh.ultima = buena
	os.Remove(filepath.Join(w.gh.dir, buena, firma.SigName))
	rechaza("publicada a mano")
	if _, err := mira(opcionesAprobar{sinFirma: "porque sí"}); err == nil || !strings.Contains(err.Error(), "el motivo") {
		t.Errorf("vale cualquier motivo: %v", err)
	}
	if out, err := mira(opcionesAprobar{sinFirma: "perdí las claves y la puse a mano"}); err != nil || !strings.Contains(out, "AVISO: no lleva tu firma") || !strings.Contains(out, "002_quita.sql — BORRA") {
		t.Errorf("%v\n%s", err, out)
	}
}

// Con la herramienta puesta al día tras rotar, la publicada lleva la firma de la clave de
// antes, que ya no está en ella: vale la de su propio código, si se aprobó aquí.
func TestPublicadaAntesDeRotar(t *testing.T) {
	w := nuevoTaller(t)
	a, pub := conClaves(t)
	w.claves(pub.Actual, pub.Siguiente)
	tag := w.ci(nil)
	w.firmar(a, tag)
	commit := w.git(w.dir, "rev-parse", "HEAD")
	w.ci(nil)
	_, nuevas := conClaves(t)
	embebidas = func() []firma.PublicKey { return firma.ParseKeys(nuevas.Actual, nuevas.Siguiente) }
	if _, err := w.aprueba(a, opcionesAprobar{soloComprobar: true}, nil); err == nil || !strings.Contains(err.Error(), "la aprobaras tú") {
		t.Fatalf("no consta que se aprobara aquí: %v", err)
	}
	a.apuntar("2026-01-01T00:00:00Z " + tag + " " + commit + " firmada")
	if out, err := w.aprueba(a, opcionesAprobar{soloComprobar: true}, nil); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Quien lee release.json en el móvil es la versión publicada: un campo o un formato que
// no conoce la dejaría sin poder instalar nada más.
func TestComprobarFormato(t *testing.T) {
	actual, err := os.ReadFile(filepath.Join(raizRepo, rutaFormato))
	if err != nil {
		t.Fatal(err)
	}
	m := firma.Manifest{Format: firma.Format, Tag: "v20260101.000000-abcdef0", Commit: "abcdef0" + strings.Repeat("0", 33), Created: time.Now(),
		Artifacts:  []firma.Artifact{{Name: "a", SHA256: strings.Repeat("a", 64), Size: 1}},
		Units:      map[string]string{"nombre_cualquiera": strings.Repeat("a", 64)},
		Migrations: map[string][]firma.Migration{"hola": {{File: "001.sql", Class: "expand", SHA256: strings.Repeat("a", 64)}}},
	}
	b, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	sin := func(s string) string {
		if !bytes.Contains(actual, []byte(s)) {
			t.Fatalf("%s ya no dice %q", rutaFormato, s)
		}
		return strings.Replace(string(actual), s, "", 1)
	}
	for name, c := range map[string]struct{ publicada, quiere string }{
		"la misma":                {string(actual), ""},
		"no conoce un campo":      {sin("`json:\"min_from\"`"), "«min_from»"},
		"ni uno de las de dentro": {sin("`json:\"class\"`"), "«class»"},
		"otro formato":            {strings.Replace(string(actual), "Format = 1", "Format = 7", 1), "solo entiende el 7"},
		"no se entiende":          {"package firma\n", "no entiendo"},
	} {
		r := &revision{antes: "x", m: &m, bytes: b, acepta: []firma.PublicKey{{}}, run: func(_ string, _ []string, _ string, args ...string) ([]byte, error) {
			if slices.Contains(args, "ls-tree") {
				return []byte(rutaFormato), nil
			}
			return []byte(c.publicada), nil
		}}
		if err := r.comprobarFormato(); (err == nil) != (c.quiere == "") || err != nil && !strings.Contains(err.Error(), c.quiere) {
			t.Errorf("%s: %v", name, err)
		}
		if r.acepta = nil; r.comprobarFormato() != nil {
			t.Errorf("%s: sin claves el móvil no lo lee", name)
		}
	}
}

// otraHuella cambia la de un programa en builds.json, o la quita.
func otraHuella(name, id string) func([]entrada) []entrada {
	return func(l []entrada) []entrada {
		for i, e := range l {
			if e.Name != "./"+builds.FileName {
				continue
			}
			b, err := builds.Parse(e.datos)
			if err != nil {
				panic(err)
			}
			if b.Units[name] = id; id == "" {
				delete(b.Units, name)
			}
			l[i].datos, _ = b.Encode()
		}
		return l
	}
}

// Lo que no sale del commit, o no es lo que dice release.json, no se publica.
func TestAprobarRechaza(t *testing.T) {
	w := nuevoTaller(t)
	a, _ := conClaves(t)
	primera := w.ci(nil)
	w.gh.borrador[primera], w.gh.ultima = false, primera

	// CI compila otra cosa y lo declara todo coherente: solo se ve recompilando.
	mala := w.ci(func(src string) {
		os.WriteFile(filepath.Join(src, "apps", "hola", "texto.txt"), []byte("puerta trasera\n"), 0o600)
	})
	out, err := w.aprueba(a, opcionesAprobar{}, nil, "sí")
	if err == nil || !strings.Contains(out, "hs: el de CI no es el que sale de este código") || !strings.Contains(out, "la huella de hola no es") || !strings.Contains(out, "lo distinto es el código") {
		t.Fatalf("no se nota que CI ha compilado otra cosa: %v\n%s", err, out)
	}
	if out, err = w.aprueba(a, opcionesAprobar{motivo: "porque sí"}, nil, "sí"); err == nil {
		t.Fatalf("vale cualquier motivo:\n%s", out)
	}
	if w.publicada(mala, nil) == nil {
		t.Fatal("publicada")
	}

	pkg := func(dist string) string { return filepath.Join(dist, paqueteMovil) }
	manifest := func(dist, old, new string) {
		f := filepath.Join(dist, firma.ManifestName)
		b, _ := os.ReadFile(f)
		if !bytes.Contains(b, []byte(old)) {
			t.Fatalf("release.json no tiene %q", old)
		}
		os.WriteFile(f, bytes.Replace(b, []byte(old), []byte(new), 1), 0o600)
	}
	sana := w.ci(nil)
	copia := t.TempDir()
	if err := os.CopyFS(copia, os.DirFS(filepath.Join(w.gh.dir, sana))); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		estropear func(dist string)
		want      string
	}{
		"paquete cambiado":     {func(d string) { b, _ := os.ReadFile(pkg(d)); os.WriteFile(pkg(d), append(b, 0), 0o600) }, "mide"},
		"fichero de más":       {func(d string) { os.WriteFile(filepath.Join(d, "extra.apk"), []byte("x"), 0o600) }, "no incluye"},
		"falta un fichero":     {func(d string) { os.Remove(filepath.Join(d, "checksums.txt")) }, "falta el fichero"},
		"sin release.json":     {func(d string) { os.Remove(filepath.Join(d, firma.ManifestName)) }, "no tiene release.json"},
		"clase de otra manera": {func(d string) { manifest(d, `"class": "expand"`, `"class": "contract"`) }, "migraciones"},
		"otro paquete de fuera": {func(d string) {
			manifest(d, strings.Repeat("a", 64), strings.Repeat("b", 64))
		}, "paquetes de fuera"},
		"otro hash de un binario": {func(d string) {
			b, _ := os.ReadFile(filepath.Join(d, firma.ManifestName))
			m, _ := firma.Parse(b)
			manifest(d, m.Units["hs"], strings.Repeat("c", 64))
		}, "binarios del paquete"},
		"un programa de más": {func(d string) {
			w.trucar(d, func(l []entrada) []entrada { return append(l, fichero("./bin/puerta", "x")) })
		}, "sobra puerta"},
		"un enlace de más": {func(d string) {
			w.trucar(d, func(l []entrada) []entrada { return append(l, enlace("./bin/puerta", "hs")) })
		}, "sobra puerta"},
		"falta el enlace de una app": {func(d string) {
			w.trucar(d, func(l []entrada) []entrada {
				return slices.DeleteFunc(l, func(e entrada) bool { return e.Name == "./bin/gastos" })
			})
		}, "falta gastos"},
		"una app que no es un enlace": {func(d string) {
			w.trucar(d, func(l []entrada) []entrada {
				l = slices.DeleteFunc(l, func(e entrada) bool { return e.Name == "./bin/gastos" })
				return append(l, fichero("./bin/gastos", "x"))
			})
		}, "falta gastos"},
		"un enlace a otro sitio": {func(d string) {
			w.trucar(d, func(l []entrada) []entrada {
				l = slices.DeleteFunc(l, func(e entrada) bool { return e.Name == "./bin/gastos" })
				return append(l, enlace("./bin/gastos", "../../otra/bin/hs"))
			})
		}, "enlace que no debería"},
		"sin builds.json": {func(d string) {
			w.trucar(d, func(l []entrada) []entrada {
				return slices.DeleteFunc(l, func(e entrada) bool { return e.Name == "./"+builds.FileName })
			})
		}, "no lleva builds.json"},
		"builds.json sin un programa": {func(d string) {
			w.trucar(d, otraHuella("gastos", ""))
		}, "falta gastos"},
		// Con la huella de antes, el móvil seguiría con el programa viejo.
		"una huella que no es": {func(d string) {
			w.trucar(d, otraHuella("gastos", strings.Repeat("d", 64)))
		}, "el borrador no sale de este código"},
	} {
		dist := filepath.Join(w.gh.dir, sana)
		os.RemoveAll(dist)
		if err := os.CopyFS(dist, os.DirFS(copia)); err != nil {
			t.Fatal(err)
		}
		c.estropear(dist)
		out, err := w.aprueba(a, opcionesAprobar{}, nil, "sí")
		if err == nil || !strings.Contains(err.Error(), c.want) || w.publicada(sana, nil) == nil {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
	delete(w.gh.borrador, sana)
	delete(w.gh.borrador, mala)

	// Un commit que no está en main.
	w.git(w.dir, "checkout", "-q", "-b", "aparte")
	w.write("apps/hola/texto.txt", "de otra rama\n")
	w.git(w.dir, "commit", "-qam", "aparte")
	fuera := w.git(w.dir, "rev-parse", "HEAD")
	w.git(w.dir, "checkout", "-q", "main")
	tag := w.ci(nil)
	main := w.git(w.dir, "rev-parse", "HEAD")
	otro := tag[:len(tag)-7] + fuera[:7]
	if err := os.Rename(filepath.Join(w.gh.dir, tag), filepath.Join(w.gh.dir, otro)); err != nil {
		t.Fatal(err)
	}
	manifest(filepath.Join(w.gh.dir, otro), main, fuera)
	manifest(filepath.Join(w.gh.dir, otro), tag, otro)
	delete(w.gh.borrador, tag)
	w.gh.borrador[otro] = true
	if out, err := w.aprueba(a, opcionesAprobar{}, nil, "sí"); err == nil || !strings.Contains(err.Error(), "no está en la rama main") {
		t.Errorf("commit de otra rama: %v\n%s", err, out)
	}
	delete(w.gh.borrador, otro)

	// Una más antigua que la publicada, o la propia publicada.
	buena := w.ci(nil)
	w.gh.borrador["v20250101.000000-abcdef0"] = true
	if _, err := w.aprueba(a, opcionesAprobar{tag: "v20250101.000000-abcdef0"}, nil, "sí"); err == nil || !strings.Contains(err.Error(), "no es más nueva") {
		t.Errorf("una antigua: %v", err)
	}
	if _, err := w.aprueba(a, opcionesAprobar{tag: primera}, nil, "sí"); err == nil || !strings.Contains(err.Error(), "ya está publicada") {
		t.Errorf("la publicada: %v", err)
	}
	// Y después de todo eso, una buena sí.
	if out, err := w.aprueba(a, opcionesAprobar{}, nil, "sí"); err != nil || w.publicada(buena, nil) != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Al mover el updater de carpeta, lo que además cambia no se puede perder entre lo que
// solo cambia de sitio.
func TestResumenMaquinaria(t *testing.T) {
	w := nuevoTaller(t)
	largo := strings.Repeat("// una línea cualquiera\n", 40)
	for _, f := range []string{"igual", "igual2", "cambia"} {
		w.write("cmd/updater/"+f+".go", "package main\n\n// "+f+"\n"+largo)
	}
	commit := func() string {
		w.git(w.dir, "add", "-A")
		w.git(w.dir, "commit", "-qm", "x")
		return w.git(w.dir, "rev-parse", "HEAD")
	}
	antes := commit()
	os.Mkdir(filepath.Join(w.dir, "internal", "updater"), 0o700)
	for _, f := range []string{"igual", "igual2", "cambia"} {
		if err := os.Rename(filepath.Join(w.dir, "cmd/updater", f+".go"), filepath.Join(w.dir, "internal/updater", f+".go")); err != nil {
			t.Fatal(err)
		}
	}
	w.write("internal/updater/cambia.go", "package main\n\n// cambia\n// puerta\n"+largo)
	w.write("platform/version/version.go", "package version\n")
	w.write("apps/hola/texto.txt", "otra cosa\n")
	w.write("internal/updater/señal.go", "package main\n")
	w.write("cmd/release/ñ.go", "package main\n")
	os.Remove(filepath.Join(w.dir, "platform/firma/firma.go"))
	c, out := prueba(nil)
	r := &revision{c: c, run: w.gh.run, raiz: w.dir, antes: antes, m: &firma.Manifest{Commit: commit()}}
	if err := r.resumenMaquinaria(); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"internal/updater/cambia.go (estaba en cmd/updater/cambia.go)", "platform/version/version.go (nuevo)", "platform/firma/firma.go (borrado)",
		"internal/updater/señal.go (nuevo)", "cmd/release/ñ.go (nuevo)", "sin tocarlos: 2 de cmd/updater/ → internal/updater/",
	} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("no dice %q:\n%s", s, out)
		}
	}
	if strings.Contains(out.String(), "hola") || strings.Contains(out.String(), "igual") {
		t.Errorf("dice de más:\n%s", out)
	}
	if err := r.resumenCambios(); err != nil || !r.propia {
		t.Errorf("no ve que cambia la herramienta: %v", err)
	}
	// Y sin nada que decir, no dice nada.
	out.Reset()
	r.antes = r.m.Commit
	if err := r.resumenMaquinaria(); err != nil || out.Len() > 0 {
		t.Errorf("%v %s", err, out)
	}
}

// Lo que se compila en las herramientas que ven la frase de paso es lo que se dice que hay
// que mirar antes de guardar una copia nueva.
func TestCodigoHerramientas(t *testing.T) {
	out, err := ejecutar(raizRepo, nil, "go", "list", "-deps", "-f", "{{if not .Standard}}{{with .Module}}{{if .Main}}{{$.ImportPath}}{{end}}{{end}}{{end}}", "./cmd/release", "./cmd/copias")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, p := range strings.Fields(string(out)) {
		n++
		dir := strings.TrimPrefix(p, "homeserver/") + "/"
		if !slices.ContainsFunc(codigoHerramientas, func(c string) bool { return strings.HasPrefix(dir, c) }) {
			t.Errorf("falta %s en codigoHerramientas", dir)
		}
	}
	if n < 3 {
		t.Errorf("solo salen %d paquetes:\n%s", n, out)
	}
	doc, err := os.ReadFile(filepath.Join(raizRepo, "docs", "despliegue.md"))
	if err != nil {
		t.Fatal(err)
	}
	var rutas []string
	for _, c := range codigoHerramientas {
		rutas = append(rutas, strings.TrimSuffix(c, "/"))
	}
	if orden := "git log -p -- " + strings.Join(rutas, " "); !strings.Contains(string(doc), orden) {
		t.Errorf("docs/despliegue.md no dice %q", orden)
	}
}

// Con un motivo escrito se puede seguir, y queda apuntado.
func TestAprobarAunqueNoCuadre(t *testing.T) {
	w := nuevoTaller(t)
	a, _ := conClaves(t)
	tag := w.ci(func(src string) { os.WriteFile(filepath.Join(src, "apps/gastos/texto.txt"), []byte("x"), 0o600) })
	const motivo = "CI usó una caché vieja, ya está mirado"
	out, err := w.aprueba(a, opcionesAprobar{motivo: motivo}, nil, "sí")
	if err != nil || w.publicada(tag, nil) != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if b, _ := os.ReadFile(a.path("aprobaciones.log")); !strings.Contains(string(b), motivo) {
		t.Errorf("no queda apuntado el motivo: %s", b)
	}
}

func TestVerificar(t *testing.T) {
	a, pub := conClaves(t)
	keys := firma.ParseKeys(pub.Actual, pub.Siguiente)
	w := nuevoTaller(t)
	tag := w.ci(nil)
	dist := filepath.Join(w.gh.dir, tag)
	verifica := func(que string) error {
		c, _ := prueba(nil)
		return verificarCon(c, w.gh.run, "ana/homeserver", que, keys)
	}
	if err := verifica(dist); !errors.Is(err, firma.ErrUnsigned) {
		t.Fatalf("sin firma: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(dist, firma.ManifestName))
	k, err := a.claveFirma(ficheroSiguiente, frase)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dist, firma.SigName), firma.Sign(b, k), 0o600)
	for _, que := range []string{dist, tag} {
		if err := verifica(que); err != nil {
			t.Errorf("%s: %v", que, err)
		}
	}
	os.WriteFile(filepath.Join(dist, "checksums.txt"), []byte("x"), 0o600)
	if err := verifica(dist); err == nil {
		t.Error("no se nota que un fichero ha cambiado")
	}
}

// Lo mismo compilado en dos carpetas da los mismos bytes, con programas de verdad.
func TestReproducible(t *testing.T) {
	if testing.Short() {
		t.Skip("compila de verdad")
	}
	var got []map[string]string
	for _, name := range []string{"uno", filepath.Join("otra carpeta", "más larga")} {
		raiz, out := filepath.Join(t.TempDir(), name), t.TempDir()
		for _, d := range []string{"apps", "cmd", "internal", "platform", "tools"} {
			if err := os.CopyFS(filepath.Join(raiz, d), os.DirFS(filepath.Join(raizRepo, d))); err != nil {
				t.Fatal(err)
			}
		}
		os.Mkdir(filepath.Join(raiz, "deploy"), 0o700)
		for _, f := range []string{"go.mod", "go.sum", "deploy/build.sh"} {
			b, err := os.ReadFile(filepath.Join(raizRepo, f))
			if err != nil {
				t.Fatal(err)
			}
			os.WriteFile(filepath.Join(raiz, f), b, 0o600)
		}
		if err := compilar(ejecutar, raiz, out); err != nil {
			t.Fatal(err)
		}
		sums := map[string]string{}
		for _, u := range binarios {
			sum, _, err := huella(filepath.Join(out, u))
			if err != nil {
				t.Fatal(err)
			}
			sums[u] = sum
		}
		got = append(got, sums)
		// Las rutas de este PC no pueden estar dentro.
		b, _ := os.ReadFile(filepath.Join(out, "hs"))
		if bytes.Contains(b, []byte("otra carpeta")) {
			t.Error("el binario lleva la ruta donde se compiló")
		}
	}
	if !maps.Equal(got[0], got[1]) {
		t.Fatalf("no salen iguales: %v", got)
	}
}

// compilar repite las opciones de deploy/build.sh. Si cambian allí, aquí también, o
// todas las releases parecerían manipuladas.
func TestComoBuildSh(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(raizRepo, "deploy", "build.sh"))
	if err != nil {
		t.Fatal(err)
	}
	text := regexp.MustCompile(`\\\n\s*`).ReplaceAllString(string(b), "")
	for _, s := range []string{
		`GOOS=$1 GOARCH=$2 go build -trimpath -buildvcs=false -ldflags "` + ldflags + `" -o "$3/hs" ./` + dirHs + "\n",
		`GOOS=android GOARCH=arm64 go -C tools/tailscale build -trimpath -buildvcs=false -tags "$TAILSCALE_TAGS" -ldflags "` + ldflags + `" -o "$1/$c" "` + paqueteTailscale + `$c"` + "\n",
		`compile_hs android arm64 "$stage"`,
		`for c in tailscaled tailscale; do`,
		`GOENV=off GOWORK=off CGO_ENABLED=0`,
		`go run ./cmd/release paquete -tag "$1" -bin "$2" -dir "$3"`,
	} {
		if !strings.Contains(text, s) {
			t.Errorf("deploy/build.sh ya no dice %q: hay que poner lo mismo en compilar.go", s)
		}
	}
	if o := (opcionesGo{ldflags: ldflags}); opcionesHs != o || !slices.Equal(o.args(), []string{"-trimpath", "-buildvcs=false", "-ldflags", ldflags}) {
		t.Errorf("las opciones de compilar.go no son las de build.sh: %q", opcionesHs.args())
	}
	if reTailscale.Find(b) == nil {
		t.Error("compilar.go no encuentra en build.sh lo que lee de él")
	}
	claves, err := os.ReadFile(filepath.Join(raizRepo, rutaClaves))
	if err != nil || reClaves.Find(claves) == nil {
		t.Errorf("no se entienden las claves de %s (%v)", rutaClaves, err)
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Error(err)
	}
}

func TestClase(t *testing.T) {
	for sql, want := range map[string]string{
		"-- clase: expand\nCREATE": "expand", "--clase:data": "data", "-- clase: contract \r\nDROP": "contract",
		"-- Otra cosa\n-- clase: expand\n": "", "CREATE TABLE a ();": "", "": "",
	} {
		if got, err := clase(sql); err != nil || got != want {
			t.Errorf("%q: %q, %v", sql, got, err)
		}
	}
	for _, sql := range []string{"-- clase: borra\n", "-- clase:\n", "-- clase: Contract"} {
		if _, err := clase(sql); err == nil {
			t.Errorf("%q se da por buena", sql)
		}
	}
}

// Una migración que release.json no admite no se vería hasta después del merge: CI hace el
// manifiesto solo en main.
func TestMigracionesDelRepo(t *testing.T) {
	m := &firma.Manifest{Format: firma.Format, Tag: "v20260101.000000-0000000", Commit: strings.Repeat("0", 40), Created: time.Now(),
		Artifacts: []firma.Artifact{{Name: paqueteMovil, SHA256: strings.Repeat("0", 64), Size: 1}}, Units: map[string]string{}}
	if err := delCodigo(m, raizRepo); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Encode(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(raizRepo, "deploy", "apps.json"))
	if err != nil {
		t.Fatal(err)
	}
	var a appsJSON
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, x := range a.Apps {
		known[x.Name] = true
	}
	for name := range m.Migrations {
		if !known[name] {
			t.Errorf("apps/%s/migrations no es de ninguna app de deploy/apps.json", name)
		}
	}
}

func TestPaqueteSoloLoSuyo(t *testing.T) {
	huella := `{"format":1,"units":{"hola":"` + strings.Repeat("a", 64) + `"}}`
	base := []entrada{fichero("./builds.json", huella), fichero("./apps.json", "{}"), fichero("./VERSION", "v\n"),
		fichero("./bin/hs", "h"), enlace("./bin/hola", "hs")}
	file := filepath.Join(t.TempDir(), "p.tar.gz")
	escribirTar(t, file, base)
	if p, err := abrirPaquete(file, ""); err != nil || p.version != "v" || len(p.units) != 1 || !slices.Equal(p.enlaces, []string{"hola"}) || p.builds.ID("hola") == "" {
		t.Fatalf("%+v %v", p, err)
	}
	// El de una release de antes: un binario por programa y sin builds.json.
	escribirTar(t, file, []entrada{fichero("./apps.json", "{}"), fichero("./VERSION", "v\n"), fichero("./bin/hola", "h"), fichero("./bin/netwatch", "n")})
	if p, err := abrirPaquete(file, ""); err != nil || len(p.units) != 2 || p.builds != nil || len(p.enlaces) != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	duro := enlace("./bin/otro", "bin/hs")
	duro.Typeflag = tar.TypeLink
	for _, extra := range []entrada{
		fichero("./arranque.sh", "x"), fichero("./bin/../../fuera", "x"), fichero("./bin/sub/x", "x"), fichero("bin/hs", "x"), fichero("/etc/x", "x"),
		fichero("bin/hola", "x"), enlace("bin/hola", "hs"), enlace("bin/hs", "hs"),
		enlace("./bin/otro", "hola"), enlace("./bin/otro", "./hs"), enlace("./bin/otro", "../bin/hs"), enlace("./bin/otro", "/system/bin/sh"), enlace("./bin/otro", ""),
		enlace("./otro", "hs"), enlace("./VERSION", "hs"), enlace("./bin/Otro", "hs"), duro,
	} {
		escribirTar(t, file, append(slices.Clone(base), extra))
		if _, err := abrirPaquete(file, ""); err == nil {
			t.Errorf("se admite %s (%c, %q) en el paquete", extra.Name, extra.Typeflag, extra.Linkname)
		}
	}
	base[0] = fichero("./builds.json", `{"format":2,"units":{}}`)
	escribirTar(t, file, base)
	if _, err := abrirPaquete(file, ""); err == nil || !strings.Contains(err.Error(), "formato 2") {
		t.Errorf("un builds.json que no se entiende: %v", err)
	}
}

// El paquete se hace aquí y no con tar, también en Windows: los enlaces son enlaces, los
// permisos los de siempre, y los mismos binarios dan los mismos bytes.
func TestEmpaquetar(t *testing.T) {
	w := nuevoTaller(t)
	bin, tag := t.TempDir(), "v20260101.000000-abcdef0"
	for _, u := range binarios {
		os.WriteFile(filepath.Join(bin, u), []byte("binario "+u), 0o600)
	}
	var iguales [][]byte
	for range 2 {
		dir := t.TempDir()
		c, out := prueba(nil)
		if err := run([]string{"paquete", "-tag", tag, "-bin", bin, "-dir", dir, "-raiz", w.dir}, c); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "3 enlaces a hs") {
			t.Errorf("no dice lo que lleva:\n%s", out)
		}
		b, err := os.ReadFile(filepath.Join(dir, paqueteMovil))
		if err != nil {
			t.Fatal(err)
		}
		iguales = append(iguales, b)
		var got []string
		for _, e := range leerTar(t, filepath.Join(dir, paqueteMovil)) {
			if e.Mode != 0o755 || e.Uid != 0 || e.Gid != 0 || e.Uname != "" || !e.ModTime.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
				t.Errorf("%s: permisos %o de %d:%d %s, del %v", e.Name, e.Mode, e.Uid, e.Gid, e.Uname, e.ModTime)
			}
			got = append(got, e.Name+strings.Repeat(" -> "+e.Linkname, min(1, len(e.Linkname))))
		}
		// builds.json, el primero: ahí se para la herramienta anterior a él.
		want := "./|./builds.json|./apps.json|./VERSION|./bin/|./bin/hs|./bin/tailscale|./bin/tailscaled|./bin/gastos -> hs|./bin/hola -> hs|./bin/netwatch -> hs"
		if strings.Join(got, "|") != want {
			t.Errorf("lleva %q", got)
		}
	}
	if !bytes.Equal(iguales[0], iguales[1]) {
		t.Error("los mismos binarios no dan el mismo paquete")
	}
	// Una app de apps.json que no está en hs dejaría al móvil sin poder arrancarla.
	w.write("deploy/apps.json", `{"apps":[{"name":"olvidada"}]}`)
	c, _ := prueba(nil)
	if err := empaquetar(c, ejecutar, opcionesPaquete{tag: tag, bin: bin, dir: t.TempDir(), raiz: w.dir}); err == nil || !strings.Contains(err.Error(), "olvidada") {
		t.Errorf("falta una app: %v", err)
	}
}

func TestPresupuesto(t *testing.T) {
	if err := presupuesto(maxHs, maxPaquete); err != nil {
		t.Error(err)
	}
	for want, err := range map[string]error{"hs ocupa": presupuesto(maxHs+1, 1), "el paquete ocupa": presupuesto(1, maxPaquete+1)} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// Qué se reinicia, según lo que haya publicado.
func TestReinicios(t *testing.T) {
	const tag = "v20260101.000000-abcdef0"
	id := func(c string) string { return strings.Repeat(c, 64) }
	nuevo := &paquete{apps: []byte(`{"apps":[{"name":"hola","port":1},{"name":"gastos","port":2}]}`),
		builds: builds.New(map[string]string{"hola": id("a"), "gastos": id("a"), "gateway": id("a"), "netwatch": id("a"), "tailscaled": id("a")})}
	publicada := func(t *testing.T, units map[string]string, list []entrada) string {
		dir := t.TempDir()
		m := firma.Manifest{Format: firma.Format, Tag: tag, Commit: "abcdef0" + strings.Repeat("0", 33), Created: time.Now(), Units: units}
		escribirTar(t, filepath.Join(dir, paqueteMovil), list)
		sum, size, err := huella(filepath.Join(dir, paqueteMovil))
		if err != nil {
			t.Fatal(err)
		}
		m.Artifacts = []firma.Artifact{{Name: paqueteMovil, SHA256: sum, Size: size}}
		b, err := m.Encode()
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, firma.ManifestName), b, 0o600)
		return dir
	}
	const apps = `{"apps":[{"name":"hola","port":1},{"name":"gastos","port":2}]}`
	con := func(apps string, units map[string]string) []entrada {
		b, err := builds.New(units).Encode()
		if err != nil {
			t.Fatal(err)
		}
		return []entrada{fichero("./builds.json", string(b)), fichero("./apps.json", apps), fichero("./VERSION", tag), fichero("./bin/hs", "x")}
	}
	hs := map[string]string{"hs": id("b")}
	viejas := map[string]string{"hola": id("b"), "gastos": id("a"), "gateway": id("a"), "netwatch": id("a"), "tailscaled": id("a")}
	conOtra := maps.Clone(viejas)
	conOtra["vieja"] = id("a")
	for name, c := range map[string]struct {
		dir    string
		quiere []string
	}{
		"los 18 binarios de antes": {publicada(t, map[string]string{"hola": id("a"), "gateway": id("a")}, []entrada{fichero("./bin/hola", "x")}),
			[]string{"Todo: la publicada lleva 2 binarios"}},
		"sin release.json":        {t.TempDir(), []string{"no tiene release.json", "se reinicia todo"}},
		"cambia hola":             {publicada(t, hs, con(apps, viejas)), []string{"se reinician: hola.", "Siguen iguales: gastos, gateway, netwatch, tailscaled."}},
		"nada":                    {publicada(t, hs, con(apps, nuevo.builds.Units)), []string{"Nada", "Siguen iguales: gastos, gateway, hola, netwatch, tailscaled."}},
		"apps.json":               {publicada(t, hs, con(strings.Replace(apps, `:2}`, `:3}`, 1), nuevo.builds.Units)), []string{"se reinician: gastos, gateway.", "Siguen iguales: hola, netwatch, tailscaled."}},
		"una de otro repositorio": {publicada(t, hs, con(apps, nuevo.builds.Units)), []string{"se reinician: gateway, node.", "Siguen iguales: gastos, hola, netwatch, tailscaled."}},
		"una menos":               {publicada(t, hs, con(apps, conOtra)), []string{"se reinician: hola.", "Ya no están: vieja."}},
		"sin builds.json":         {publicada(t, hs, con(apps, viejas)[1:]), []string{"no lleva builds.json", "se reinicia todo"}},
	} {
		nuevo := *nuevo
		if name == "una de otro repositorio" {
			nuevo.apps = []byte(strings.Replace(apps, `[`, `[{"name":"node","kind":"node"},`, 1))
		}
		r := &revision{tag: "v2", anterior: tag, tmp: t.TempDir(), p: &nuevo, run: func(_ string, _ []string, _ string, args ...string) ([]byte, error) {
			b, err := os.ReadFile(filepath.Join(c.dir, args[slices.Index(args, "--pattern")+1]))
			if err != nil {
				return nil, err
			}
			dir := args[slices.Index(args, "--dir")+1]
			os.MkdirAll(dir, 0o700)
			return nil, os.WriteFile(filepath.Join(dir, args[slices.Index(args, "--pattern")+1]), b, 0o600)
		}}
		if b, err := os.ReadFile(filepath.Join(c.dir, firma.ManifestName)); err == nil {
			if r.base, err = firma.Parse(b); err != nil {
				t.Fatal(err)
			}
		}
		got := r.reinicios()
		for _, q := range c.quiere {
			if !strings.Contains(got, q) {
				t.Errorf("%s: dice %q, y quiero %q", name, got, q)
			}
		}
	}
	if got := (&revision{}).reinicios(); !strings.Contains(got, "es la primera") {
		t.Error(got)
	}
}

// Las opciones valen también detrás del tag: que «-solo-comprobar» se perdiera
// acabaría publicando.
func TestOpciones(t *testing.T) {
	o := opcionesAprobar{}
	fs := opcionesDeAprobar(&o)
	pos, err := parse(fs, []string{"v1", "--solo-comprobar", "-aunque-no-cuadre", "un motivo"})
	if err != nil || !slices.Equal(pos, []string{"v1"}) || !o.soloComprobar || o.motivo != "un motivo" {
		t.Fatalf("%v %+v %v", pos, o, err)
	}
	c, _ := prueba(nil)
	for _, args := range [][]string{{}, {"nada"}, {"aprobar", "-otra"}, {"aprobar", "a", "b"}, {"manifiesto", "-tag", "x"}, {"claves", "x"}} {
		if err := run(args, c); !errors.Is(err, errUso) {
			t.Errorf("%q: %v", args, err)
		}
	}
}

func TestLimpio(t *testing.T) {
	if got := limpio("a\x1b[2Jb\u202ec\u009bd\ne"); got != "a[2Jbcd\ne" {
		t.Errorf("%q", got)
	}
}
