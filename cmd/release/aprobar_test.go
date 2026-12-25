package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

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
	for _, f := range []string{"deploy/build.sh", "platform/version/version.go", rutaClaves, "platform/firma/firma.go"} {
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
	w.write("deploy/apps.json", `{"apps":[{"name":"hola"},{"name":"otra","vendor":{"repo":"ana/otra","tag":"v1","asset":"otra.tar.gz","sha256":"`+strings.Repeat("a", 64)+`","dir":"otra"}}]}`)
	const main = "package main\n\nimport (\n\t_ \"embed\"\n\n\t\"homeserver/platform/version\"\n)\n\n//go:embed texto.txt\nvar texto string\n\nfunc main() { println(version.Version, texto) }\n"
	for _, dir := range []string{"apps/hola", "cmd/netwatch", "cmd/release"} {
		w.write(dir+"/main.go", main)
		w.write(dir+"/texto.txt", "uno\ndos\n")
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
	apps, _ := os.ReadFile(filepath.Join(src, "deploy", "apps.json"))
	if trampa != nil {
		trampa(src)
	}
	dirs, err := binarios(src)
	if err != nil {
		w.Fatal(err)
	}
	if err := compilar(ejecutar, src, tag, bin, slices.Collect(maps.Keys(dirs))); err != nil {
		w.Fatal(err)
	}
	files := map[string][]byte{"./apps.json": apps, "./VERSION": []byte(tag + "\n")}
	for u := range dirs {
		if files["./bin/"+u], err = os.ReadFile(filepath.Join(bin, u)); err != nil {
			w.Fatal(err)
		}
	}
	empaquetar(w.T, filepath.Join(dist, paqueteMovil), files)
	w.sumas(dist)
	c, _ := prueba(nil)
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

func empaquetar(t *testing.T, file string, files map[string][]byte) {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755})
	for _, name := range slices.Sorted(maps.Keys(files)) {
		tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(files[name]))})
		tw.Write(files[name])
	}
	if err := errors.Join(tw.Close(), gz.Close(), os.WriteFile(file, b.Bytes(), 0o600)); err != nil {
		t.Fatal(err)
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
		"CAMBIA QUIÉN PUEDE APROBAR", "Cambian: hola.", "Siguen iguales: netwatch.", rutaClaves,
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
	if err == nil || !strings.Contains(out, "hola: el de CI no es el que sale de este código") || !strings.Contains(out, "lo distinto es el código") {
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
			manifest(d, m.Units["hola"], strings.Repeat("c", 64))
		}, "binarios del paquete"},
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

// Con un motivo escrito se puede seguir, y queda apuntado.
func TestAprobarAunqueNoCuadre(t *testing.T) {
	w := nuevoTaller(t)
	a, _ := conClaves(t)
	tag := w.ci(func(src string) { os.WriteFile(filepath.Join(src, "cmd/netwatch/texto.txt"), []byte("x"), 0o600) })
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
	units := []string{"hs", "netwatch"}
	var got []map[string]string
	for _, name := range []string{"uno", filepath.Join("otra carpeta", "más larga")} {
		raiz, out := filepath.Join(t.TempDir(), name), t.TempDir()
		for _, d := range []string{"apps", "cmd/hs", "cmd/netwatch", "platform"} {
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
		if err := compilar(ejecutar, raiz, "v20260101.000000-abcdef0", out, units); err != nil {
			t.Fatal(err)
		}
		sums := map[string]string{}
		for _, u := range units {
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
		`ldflags="` + ldflagsVersion + `$tag"`,
		`then ldflags="` + ldflagsSinVersion + `"; fi`,
		`go build -trimpath -buildvcs=false -ldflags "$ldflags" -o "$out/$(basename "$dir")" "./$dir"`,
		`GOOS=android GOARCH=arm64 go -C tools/tailscale build -trimpath -buildvcs=false -tags "$TAILSCALE_TAGS" -ldflags "-s -w" -o "$1/$c" "tailscale.com/cmd/$c"`,
		`for dir in apps/* cmd/*; do`,
		`[ "$dir" = ` + soloPC + ` ] || binarios+=`,
		`GOENV=off GOWORK=off CGO_ENABLED=0`,
		`-czf dist/` + paqueteMovil,
	} {
		if !strings.Contains(text, s) {
			t.Errorf("deploy/build.sh ya no dice %q: hay que poner lo mismo en compilar.go", s)
		}
	}
	if reSinVersion.Find(b) == nil || reTailscale.Find(b) == nil {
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

func TestPaqueteSoloLoSuyo(t *testing.T) {
	base := map[string][]byte{"./bin/hola": []byte("h"), "./apps.json": []byte("{}"), "./VERSION": []byte("v\n")}
	file := filepath.Join(t.TempDir(), "p.tar.gz")
	empaquetar(t, file, base)
	if p, err := abrirPaquete(file, ""); err != nil || p.version != "v" || len(p.units) != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	for _, extra := range []string{"./arranque.sh", "./bin/../../fuera", "./bin/sub/x", "bin/hola", "/etc/x"} {
		files := maps.Clone(base)
		files[extra] = []byte("x")
		empaquetar(t, file, files)
		if _, err := abrirPaquete(file, ""); err == nil {
			t.Errorf("se admite %s en el paquete", extra)
		}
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
