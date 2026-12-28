package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const fraseApp = "lampara cuatro rio tejado"

// tallerApp es un repositorio pequeño con su origin, un GitHub y un Gradle falsos, y las
// herramientas de Android de verdad: lo que se prueba es que la firma vale.
type tallerApp struct {
	*testing.T
	dir, sdk  string
	assets    string // la carpeta de la release «app»
	hay, pre  bool
	verdes    []string // los commits con el CI de Android bien
	permisos  []string
	ordenes   []string // las de gh
	llamadas  [][]string
	a         *almacen
	otroNivel int      // si no es 0, el versionCode que pone Gradle
	sinSubir  string   // el fichero que no se puede subir
	compilado []string // los build.gradle.kts con los que ha trabajado Gradle
	mientras  func()   // lo que pasa a la vez que Gradle
	alFirmar  func()   // y cuando ya se ha pedido la frase
}

func nuevoTallerApp(t *testing.T) *tallerApp {
	t.Helper()
	sdk, err := sdkAndroid()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildTools(sdk); err != nil {
		t.Skip("sin el SDK de Android: ", err)
	}
	if _, err := exec.LookPath(java("keytool")); err != nil {
		t.Skip("sin JDK")
	}
	base := t.TempDir()
	w := &tallerApp{T: t, dir: filepath.Join(base, "repo"), sdk: sdk, assets: filepath.Join(base, "assets"), pre: true, a: almacenPrueba(t),
		permisos: []string{"android.permission.INTERNET"}}
	os.MkdirAll(w.assets, 0o700)
	w.git(base, "init", "-q", "--bare", "-b", "main", "origin.git")
	w.git(base, "init", "-q", "-b", "main", "repo")
	w.git(w.dir, "remote", "add", "origin", filepath.Join(base, "origin.git"))
	w.commit("android/app/build.gradle.kts", "esqueleto")
	return w
}

func (w *tallerApp) git(dir string, args ...string) string {
	w.Helper()
	out, err := ejecutar(dir, sinVariables(os.Environ(), "GIT_"), "git", append([]string{"-c", "user.name=prueba", "-c", "user.email=prueba@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	if err != nil {
		w.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// commit cambia un fichero y lo sube.
func (w *tallerApp) commit(file, mensaje string) string {
	w.Helper()
	full := filepath.Join(w.dir, filepath.FromSlash(file))
	os.MkdirAll(filepath.Dir(full), 0o700)
	if err := os.WriteFile(full, []byte(mensaje+"\n"), 0o600); err != nil {
		w.Fatal(err)
	}
	os.WriteFile(filepath.Join(w.dir, ".gitignore"), []byte("build/\n"), 0o600)
	w.git(w.dir, "add", "-A")
	w.git(w.dir, "commit", "-qm", mensaje)
	w.git(w.dir, "push", "-q", "origin", "main")
	return w.git(w.dir, "rev-parse", "HEAD")
}

func (w *tallerApp) run(dir string, env []string, name string, args ...string) ([]byte, error) {
	w.llamadas = append(w.llamadas, append([]string{name}, args...))
	switch {
	case name == "gh":
		return w.gh(args)
	case strings.Contains(name+strings.Join(args, " "), "gradlew"):
		return nil, w.gradle(dir, args)
	}
	return ejecutar(dir, env, name, args...)
}

func (w *tallerApp) firma(entrada, name string, args ...string) ([]byte, error) {
	w.llamadas = append(w.llamadas, append([]string{name}, args...))
	if w.alFirmar != nil && slices.Contains(args, "-exportcert") {
		w.alFirmar()
	}
	return ejecutarCon(entrada, name, args...)
}

func (w *tallerApp) gh(args []string) ([]byte, error) {
	if n := len(args); args[n-2] != "--repo" || args[n-1] != "ana/homeserver" {
		return nil, fmt.Errorf("gh sin decir el repositorio: %q", args)
	}
	args = args[:len(args)-2]
	w.ordenes = append(w.ordenes, args[1])
	switch args[0] + " " + args[1] {
	case "run list":
		if !strings.Contains(strings.Join(args, " "), "--workflow android.yml --branch main --status success") {
			return nil, fmt.Errorf("%q", args)
		}
		list := []map[string]string{}
		for _, sha := range w.verdes {
			list = append(list, map[string]string{"headSha": sha})
		}
		return json.Marshal(list)
	case "release list":
		list := []map[string]any{{"tagName": "v20260101.000000-abcdef0", "isDraft": false, "isPrerelease": false}}
		if w.hay {
			list = append(list, map[string]any{"tagName": "app", "isDraft": false, "isPrerelease": w.pre})
		}
		return json.Marshal(list)
	case "release view":
		list := []map[string]string{}
		entries, _ := os.ReadDir(w.assets)
		for _, e := range entries {
			list = append(list, map[string]string{"name": e.Name()})
		}
		return json.Marshal(map[string]any{"assets": list})
	case "release download":
		dir := args[slices.Index(args, "--dir")+1]
		os.MkdirAll(dir, 0o700)
		b, err := os.ReadFile(filepath.Join(w.assets, args[slices.Index(args, "--pattern")+1]))
		return nil, errors.Join(err, os.WriteFile(filepath.Join(dir, args[slices.Index(args, "--pattern")+1]), b, 0o600))
	case "release create":
		if !slices.Contains(args, "--prerelease") || !slices.Contains(args, "--latest=false") {
			return nil, fmt.Errorf("%q", args)
		}
		w.hay = true
		return nil, nil
	case "release upload":
		if !slices.Contains(args, "--clobber") {
			return nil, fmt.Errorf("%q", args)
		}
		if filepath.Base(args[3]) == w.sinSubir {
			return nil, errors.New("i/o timeout")
		}
		b, err := os.ReadFile(args[3])
		w.ordenes[len(w.ordenes)-1] += " " + filepath.Base(args[3])
		return nil, errors.Join(err, os.WriteFile(filepath.Join(w.assets, filepath.Base(args[3])), b, 0o600))
	}
	return nil, fmt.Errorf("gh %q", args)
}

// gradle deja un APK sin código, con su manifiesto.
func (w *tallerApp) gradle(dir string, args []string) error {
	opt := func(name string) string {
		for _, a := range args {
			if v, ok := strings.CutPrefix(a, "-P"+name+"="); ok {
				return v
			}
		}
		return ""
	}
	if !slices.Contains(args, ":app:assembleRelease") {
		return fmt.Errorf("%q", args)
	}
	if w.mientras != nil {
		w.mientras()
	}
	b, _ := os.ReadFile(filepath.Join(dir, "app", "build.gradle.kts"))
	w.compilado = append(w.compilado, strings.TrimSpace(string(b)))
	code := opt("versionCode")
	if w.otroNivel != 0 {
		code = fmt.Sprint(w.otroNivel)
	}
	xml := `<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="` + idApp + `"><uses-sdk android:minSdkVersion="29" android:targetSdkVersion="36"/>`
	for _, p := range w.permisos {
		xml += `<uses-permission android:name="` + p + `"/>`
	}
	xml += `<application android:label="x" android:hasCode="false"/></manifest>`
	manifest := filepath.Join(w.TempDir(), "AndroidManifest.xml")
	if err := os.WriteFile(manifest, []byte(xml), 0o600); err != nil {
		return err
	}
	jars, _ := filepath.Glob(filepath.Join(w.sdk, "platforms", "*", "android.jar"))
	if len(jars) == 0 {
		w.Skip("sin ninguna plataforma de Android")
	}
	out := filepath.Join(dir, filepath.FromSlash(apkSinFirm))
	os.MkdirAll(filepath.Dir(out), 0o700)
	tools, _ := buildTools(w.sdk)
	_, err := ejecutar("", nil, filepath.Join(tools, ejecutable("aapt2")), "link", "-o", out, "--manifest", manifest, "-I", jars[0],
		"--version-code", code, "--version-name", opt("versionName"))
	return err
}

func (w *tallerApp) publicar(solo bool, frases []string, lineas ...string) (string, error) {
	w.Helper()
	w.ordenes = nil
	c, out := prueba(frases, lineas...)
	err := publicarApp(c, w.run, w.firma, w.a, "ana/homeserver", solo)
	return out.String(), err
}

func (w *tallerApp) quiere(err error, texto string) {
	w.Helper()
	if err == nil || !strings.Contains(err.Error(), texto) {
		w.Errorf("error %v, y tenía que decir «%s»", err, texto)
	}
}

func TestPublicarApp(t *testing.T) {
	w := nuevoTallerApp(t)
	// La publicación trabaja en la carpeta en la que se está.
	t.Chdir(w.dir)

	_, err := w.publicar(false, nil)
	w.quiere(err, "falta la clave de la app")
	c, out := prueba([]string{"contraseña con eñe y más", "contraseña con eñe y más"})
	w.quiere(w.a.crearApp(c, w.firma), "que no todos los programas de Android leen igual")
	c, out = prueba([]string{fraseApp, fraseApp})
	if err := w.a.crearApp(c, w.firma); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "memorias USB") {
		t.Error("no dice que hay que copiarla")
	}
	antes, _ := os.ReadFile(w.a.path(ficheroApp))
	c, _ = prueba([]string{fraseApp, fraseApp})
	w.quiere(w.a.crearApp(c, w.firma), "ya existe")
	if b, _ := os.ReadFile(w.a.path(ficheroApp)); len(b) == 0 || string(b) != string(antes) {
		t.Fatal("ha tocado el almacén que había")
	}

	// Lo que no está en GitHub, o su CI no ha dado por bueno, no se compila.
	_, err = w.publicar(true, nil)
	w.quiere(err, "el CI de Android no ha terminado bien")
	bueno := w.git(w.dir, "rev-parse", "HEAD")
	w.verdes = []string{bueno}
	os.WriteFile(filepath.Join(w.dir, "suelto.txt"), nil, 0o600)
	_, err = w.publicar(true, nil)
	w.quiere(err, "cambios sin commit")
	os.Remove(filepath.Join(w.dir, "suelto.txt"))
	w.git(w.dir, "commit", "-q", "--allow-empty", "-m", "sin subir")
	_, err = w.publicar(true, nil)
	w.quiere(err, "no es el de la rama main")
	w.git(w.dir, "push", "-q", "origin", "main")

	// Mirar no pide la frase ni publica; tampoco un «no».
	if s, err := w.publicar(true, nil); err != nil || !strings.Contains(s, "Es la primera") || !strings.Contains(s, "android.permission.INTERNET") {
		t.Fatalf("%v\n%s", err, s)
	}
	_, err = w.publicar(false, []string{"otra frase cualquiera"})
	w.quiere(err, "la frase no abre")
	_, err = w.publicar(false, []string{fraseApp}, "no")
	w.quiere(err, "cancelado")
	if w.hay || slices.ContainsFunc(w.ordenes, func(o string) bool { return strings.HasPrefix(o, "upload") }) {
		t.Fatal("ha publicado")
	}

	if s, err := w.publicar(false, []string{fraseApp}, "sí"); err != nil {
		t.Fatalf("%v\n%s", err, s)
	}
	if got := strings.Join(w.ordenes, ","); !strings.HasSuffix(got, "create,upload homeserver.apk,upload app.json") {
		t.Errorf("orden: %s", got)
	}
	var n novedad
	b, _ := os.ReadFile(filepath.Join(w.assets, jsonApp))
	sum, size, _ := huella(filepath.Join(w.assets, apkApp))
	head := w.git(w.dir, "rev-parse", "HEAD")
	if err := json.Unmarshal(b, &n); err != nil || n.VersionCode != 2 || !strings.HasSuffix(n.VersionName, "-"+head[:7]) || n.SHA256 != sum || n.Size != size || n.PublishedAt.IsZero() || len(n.Changes) != 1 {
		t.Fatalf("app.json: %v\n%s", err, b)
	}

	// La misma otra vez no: Android no la instalaría.
	_, err = w.publicar(true, nil)
	w.quiere(err, "Android no baja de versión")

	// La siguiente dice qué cambia, y un commit que no toca android/ no necesita otro CI.
	w.commit("main.go", "el servidor")
	verde := w.commit("android/app/a.kt", "avisos más claros")
	_, err = w.publicar(true, nil) // el CI bueno que hay es de antes de cambiar la app
	w.quiere(err, "el CI de Android no ha terminado bien")
	w.verdes = append([]string{verde}, w.verdes...)
	w.commit("main.go", "el servidor otra vez")
	w.permisos = []string{"android.permission.CAMERA"}
	s, err := w.publicar(false, []string{fraseApp}, "sí")
	if err != nil {
		t.Fatalf("%v\n%s", err, s)
	}
	for _, x := range []string{"NUEVO: android.permission.CAMERA", "ya no: android.permission.INTERNET", "avisos más claros"} {
		if !strings.Contains(s, x) {
			t.Errorf("no dice «%s»:\n%s", x, s)
		}
	}
	b, _ = os.ReadFile(filepath.Join(w.assets, jsonApp))
	if json.Unmarshal(b, &n); !slices.Equal(n.Changes, []string{"avisos más claros"}) {
		t.Errorf("cambios: %q", n.Changes)
	}

	// Gradle con otra versión, la release mal marcada y una publicada con otra clave.
	w.commit("README.md", "otro")
	w.otroNivel = 99
	_, err = w.publicar(true, nil)
	w.quiere(err, "lo compilado dice ser")
	w.otroNivel, w.pre = 0, false
	_, err = w.publicar(true, nil)
	w.quiere(err, "tiene que ser una prerelease")
	w.pre = true
	os.Remove(w.a.path(ficheroApp))
	c, _ = prueba([]string{fraseApp, fraseApp})
	if err := w.a.crearApp(c, w.firma); err != nil {
		t.Fatal(err)
	}
	_, err = w.publicar(false, []string{fraseApp}, "sí")
	w.quiere(err, "firmada con otra clave")

	// La frase no pasa nunca por la línea de órdenes.
	for _, l := range w.llamadas {
		if strings.Contains(strings.Join(l, " "), "lampara") {
			t.Fatalf("la frase va en %s", l[0])
		}
	}
}

// listoParaPublicar es un taller con su clave y el CI en verde.
func listoParaPublicar(t *testing.T) *tallerApp {
	t.Helper()
	w := nuevoTallerApp(t)
	t.Chdir(w.dir)
	c, _ := prueba([]string{fraseApp, fraseApp})
	if err := w.a.crearApp(c, w.firma); err != nil {
		t.Fatal(err)
	}
	w.verdes = []string{w.git(w.dir, "rev-parse", "HEAD")}
	return w
}

// En este PC trabajan varios a la vez: lo que cambie en la carpeta mientras se compila, u otra
// compilación mientras se pide la frase, no acaba firmado.
func TestPublicarSoloLoComprobado(t *testing.T) {
	w := listoParaPublicar(t)
	fuente := filepath.Join(w.dir, "android", "app", "build.gradle.kts")
	w.mientras = func() { os.WriteFile(fuente, []byte("a medio cambiar"), 0o600) }
	w.alFirmar = func() {
		w.permisos = []string{"android.permission.CAMERA"}
		if err := w.gradle(filepath.Join(w.dir, "android"), []string{":app:assembleRelease", "-PversionCode=1", "-PversionName=prueba"}); err != nil {
			t.Error(err)
		}
	}
	s, err := w.publicar(false, []string{fraseApp}, "sí")
	if err != nil {
		t.Fatalf("%v\n%s", err, s)
	}
	if !slices.Equal(w.compilado, []string{"esqueleto", "a medio cambiar"}) {
		t.Errorf("ha compilado %q, y lo primero tenía que ser lo del commit", w.compilado)
	}
	p := &publicacion{revision: &revision{run: w.run}, firma: w.firma}
	p.sdk, _ = buildTools(w.sdk)
	x, err := p.leerAPK(filepath.Join(w.assets, apkApp))
	if err != nil || !slices.Equal(x.permisos, []string{"android.permission.INTERNET"}) {
		t.Fatalf("lo publicado: %+v %v", x, err)
	}
	if l := w.git(w.dir, "worktree", "list"); strings.Contains(l, "\n") {
		t.Errorf("no recoge su copia del código:\n%s", l)
	}
}

// Con el APK subido y app.json no, repetir la orden termina: con el mismo versionCode, otra
// compilación no se podría publicar.
func TestPublicarTrasUnCorte(t *testing.T) {
	w := listoParaPublicar(t)
	corta := func() string {
		t.Helper()
		w.sinSubir = jsonApp
		_, err := w.publicar(false, []string{fraseApp}, "sí")
		w.quiere(err, "repite la orden")
		w.sinSubir = ""
		sum, _, err := huella(filepath.Join(w.assets, apkApp))
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	termina := func(sum, cambio string, code int64) {
		t.Helper()
		if s, err := w.publicar(true, nil); err != nil || !strings.Contains(s, "a medias") || slices.ContainsFunc(w.ordenes, func(o string) bool { return strings.HasPrefix(o, "upload") }) {
			t.Fatalf("solo mirar: %v\n%s", err, s)
		}
		s, err := w.publicar(false, []string{fraseApp}, "sí")
		if err != nil || w.ordenes[len(w.ordenes)-1] != "upload app.json" || slices.Contains(w.ordenes, "upload homeserver.apk") {
			t.Fatalf("%v %q\n%s", err, w.ordenes, s)
		}
		var n novedad
		b, _ := os.ReadFile(filepath.Join(w.assets, jsonApp))
		if json.Unmarshal(b, &n); n.SHA256 != sum || n.VersionCode != code || !slices.Equal(n.Changes, []string{cambio}) {
			t.Fatalf("%s", b)
		}
		_, err = w.publicar(true, nil) // y ya está entera
		w.quiere(err, "Android no baja de versión")
	}
	termina(corta(), "Primera versión.", 1)
	w.verdes = []string{w.commit("android/app/a.kt", "avisos más claros")}
	termina(corta(), "avisos más claros", 2)

	// Si el que hay no lo firmó esta clave, no se da por bueno.
	w.verdes = []string{w.commit("android/app/a.kt", "otra más")}
	corta()
	os.Remove(w.a.path(ficheroApp))
	c, _ := prueba([]string{fraseApp, fraseApp})
	if err := w.a.crearApp(c, w.firma); err != nil {
		t.Fatal(err)
	}
	_, err := w.publicar(false, []string{fraseApp}, "sí")
	w.quiere(err, "firmada con otra clave")
}

// La release «app» no se confunde con una del servidor, ni en borrador ni publicada.
func TestAprobarNoVeLaApp(t *testing.T) {
	run := func(_ string, _ []string, name string, args ...string) ([]byte, error) {
		switch {
		case name == "git":
			return []byte("/repo"), nil
		case args[1] == "list":
			return []byte(`[{"tagName":"app","isDraft":true},{"tagName":"app","isDraft":false},{"tagName":"v20260101.000000-abcdef0","isDraft":false,"isLatest":true}]`), nil
		}
		return nil, errors.New("no")
	}
	r := &revision{run: run, repo: "ana/homeserver"}
	if err := r.situar(); err == nil || !strings.Contains(err.Error(), "no hay ningún borrador") {
		t.Fatalf("%v, con %q", err, r.tag)
	}
	r = &revision{run: run, repo: "ana/homeserver", tag: "app"}
	if err := r.situar(); err == nil {
		t.Fatal("aprobaría la app")
	}
}

// El CI de Android corre cuando cambia justo lo que mira publicar: si no, daría por probado
// algo que no lo está, o esperaría a uno que no va a correr.
func TestLoDeAndroidEsLoDeSuCI(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", flujoApp))
	if err != nil {
		t.Fatal(err)
	}
	partes := strings.Split(string(b), "    paths:\n")
	if len(partes) != 3 { // push y pull_request
		t.Fatalf("%d listas de rutas", len(partes)-1)
	}
	for _, p := range partes[1:] {
		var rutas []string
		for l := range strings.Lines(p) {
			r, ok := strings.CutPrefix(l, "      - ")
			if !ok {
				break
			}
			rutas = append(rutas, strings.TrimSuffix(strings.TrimSpace(r), "/**"))
		}
		if !slices.Equal(rutas, loDeAndroid) {
			t.Errorf("el CI mira %q\ny publicar, %q", rutas, loDeAndroid)
		}
	}
}
