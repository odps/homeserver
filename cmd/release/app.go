package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// La app de Android se compila y se firma en este PC, con una clave que solo está aquí, y
// se publica en una release fija de GitHub. No va por «aprobar»: el móvil del servidor no la
// instala, y Android ya exige la misma firma y no bajar de versión.

const (
	ficheroApp = "app.p12" // el almacén de firma, en ~/.homeserver
	aliasApp   = "app"
	idApp      = "io.github.odps.homeserver"
	tagApp     = "app" // la release; prerelease, para que la «latest» siga siendo la del servidor
	apkApp     = "homeserver.apk"
	jsonApp    = "app.json"
	flujoApp   = "android.yml"
	apkSinFirm = "app/build/outputs/apk/release/app-release-unsigned.apk"

	maxCambios = 20
)

// loDeAndroid es lo que mira su CI, que además de android/ es lo que Gradle lee de fuera (los
// colores, los iconos, el lector de libros y los ejemplos de la API): si no ha cambiado, lo que probó vale.
var loDeAndroid = []string{
	"android", "api/fixtures", "platform/ui/tokens.json", "internal/gateway/hub/hub.go", "internal/gateway/hub/web/static/icon.svg",
	"apps/*/web.go", "apps/asistente/app.go", "apps/libros/web/assets/app.css", "apps/libros/web/vendor/foliate", "apps/*/web/*/icon.svg", ".github/workflows/" + flujoApp,
}

// novedad es app.json: lo que lee la app para saber si hay una versión más nueva.
type novedad struct {
	VersionCode int64     `json:"version_code"`
	VersionName string    `json:"version_name"`
	Size        int64     `json:"size"`
	SHA256      string    `json:"sha256"`
	PublishedAt time.Time `json:"published_at"`
	Changes     []string  `json:"changes"`
}

// java es un programa del JDK: el de JAVA_HOME o el que haya en el PATH.
func java(name string) string {
	if home := os.Getenv("JAVA_HOME"); home != "" {
		return filepath.Join(home, "bin", name)
	}
	return name
}

// crearApp crea el almacén con el que se firma la app.
func (a *almacen) crearApp(c *consola, run conFrase) error {
	file := a.path(ficheroApp)
	if _, err := os.Lstat(file); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("ya existe %s y no lo toco: sin él, la app que hay en los móviles no se podría actualizar", file)
	}
	c.printf(`Voy a crear la clave con la que se firma la app de Android, en
%s, cerrada con una frase de paso.

Puede ser la misma de los despliegues, si solo lleva letras sin tilde, números y
espacios. Al escribirla no se ve nada en pantalla.

`, file)
	pass, err := nuevaFrase(c)
	if err != nil {
		return err
	}
	// Java lee la entrada estándar según el idioma del PC, y no siempre igual en keytool que
	// en apksigner: una ñ podría dejar la clave cerrada para siempre.
	if strings.ContainsFunc(pass, func(r rune) bool { return r < ' ' || r > '~' }) {
		return errors.New("esa frase lleva tildes, eñes u otros signos que no todos los programas de Android leen igual: repite la orden con una sin ellos")
	}
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return err
	}
	if err := a.proteger(a.dir); err != nil {
		return fmt.Errorf("no puedo dejar %s solo para tu cuenta: %w", a.dir, err)
	}
	tmp := file + ".nueva"
	os.Remove(tmp) // de un intento anterior cortado
	defer os.Remove(tmp)
	c.printf("\nCreando la clave…\n")
	if _, err := run(pass+"\n"+pass+"\n", java("keytool"), "-genkeypair", "-keystore", tmp, "-storetype", "PKCS12", "-alias", aliasApp,
		"-keyalg", "RSA", "-keysize", "4096", "-sigalg", "SHA256withRSA", "-validity", "10957", "-dname", "CN=Homeserver"); err != nil {
		return fmt.Errorf("no se ha podido crear (hace falta un JDK): %w", err)
	}
	cert, err := certificado(run, tmp, pass)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		return err
	}
	c.printf(`La he vuelto a abrir con la frase y funciona. Su certificado (SHA-256):
  %s

AHORA, cópiala a las dos memorias USB donde están las otras claves:
  %s
Sin ella no se puede actualizar la app: habría que desinstalarla de cada móvil,
instalar otra y volver a unirla.
`, cert, file)
	return nil
}

// certificado abre el almacén con la frase y da la huella de su certificado.
func certificado(run conFrase, file, pass string) (string, error) {
	out, err := run(pass+"\n", java("keytool"), "-exportcert", "-rfc", "-keystore", file, "-storetype", "PKCS12", "-alias", aliasApp)
	if err != nil {
		return "", fmt.Errorf("la frase no abre %s: %w", file, err)
	}
	b, _ := pem.Decode(out)
	if b == nil || b.Type != "CERTIFICATE" {
		return "", fmt.Errorf("%s no tiene la clave «%s»", file, aliasApp)
	}
	sum := sha256.Sum256(b.Bytes)
	return hex.EncodeToString(sum[:]), nil
}

// publicacion es una versión de la app mientras se prepara.
type publicacion struct {
	*revision
	firma conFrase
	sdk   string // la carpeta de las build-tools
	now   func() time.Time

	hay       bool     // la release «app» existe
	publicada *apk     // lo que lleva; nil, nada
	anterior  *novedad // su app.json; nil, no está o no se entiende
	nueva     *apk
	cambios   []string
}

// apk es lo que se sabe de uno.
type apk struct {
	file, nombre string // nombre: la versión, como la ve la persona
	codigo       int64
	size         int64
	permisos     []string
	cert         string // la huella del certificado; vacía si no va firmado
}

func publicarApp(c *consola, run ejecutor, firma conFrase, a *almacen, repo string, soloComprobar bool) error {
	p := &publicacion{revision: &revision{c: c, run: run, repo: repo}, firma: firma, now: time.Now}
	if _, err := os.Stat(a.path(ficheroApp)); err != nil && !soloComprobar {
		return errors.New("falta la clave de la app. Si nunca la has creado: go run ./cmd/release app claves. Si la tenías, cópiala de una de las memorias USB: con otra nueva, los móviles no aceptarían la actualización")
	}
	if err := p.ubicar(); err != nil {
		return err
	}
	raizSDK, err := sdkAndroid()
	if err != nil {
		return err
	}
	if p.sdk, err = buildTools(raizSDK); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "app-")
	if err != nil {
		return err
	}
	p.tmp, p.arbol = tmp, filepath.Join(tmp, "codigo")
	defer alInterrumpir(sync.OnceFunc(p.limpiar))()

	c.printf("\n[1/3] Comprobando el código y lo que hay publicado…\n")
	head, err := p.comprobarCodigo()
	if err != nil {
		return err
	}
	if err := p.verPublicada(); err != nil {
		return err
	}
	n, err := p.git("rev-list", "--count", head)
	if err != nil {
		return err
	}
	codigo, err := strconv.ParseInt(n, 10, 64)
	if err != nil {
		return err
	}
	if p.aMedias(head, codigo) {
		return p.terminar(a.path(ficheroApp), soloComprobar)
	}
	c.printf("[2/3] Compilando la app en este PC (tarda unos minutos)…\n")
	if err := p.compilar(raizSDK, head, codigo); err != nil {
		return err
	}
	c.printf("[3/3] Mirando qué cambia…\n")
	if err := p.resumenApp(); err != nil {
		return err
	}
	if soloComprobar {
		c.printf("\nSolo era una comprobación: no se ha firmado ni publicado nada.\n")
		return nil
	}
	if err := p.firmar(a.path(ficheroApp)); err != nil {
		return err
	}
	if err := p.confirmar(); err != nil {
		return err
	}
	return p.subir(head)
}

// sdkAndroid es ANDROID_HOME o ~/Android.
func sdkAndroid() (string, error) {
	if dir := os.Getenv("ANDROID_HOME"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Android"), err
}

// buildTools son las más nuevas que haya instaladas.
func buildTools(sdk string) (string, error) {
	entries, _ := os.ReadDir(filepath.Join(sdk, "build-tools"))
	mejor, dir := []int(nil), ""
	for _, e := range entries {
		var v []int
		for s := range strings.SplitSeq(e.Name(), ".") {
			n, err := strconv.Atoi(s)
			if err != nil {
				v = nil // «37.0.0-rc1»
				break
			}
			v = append(v, n)
		}
		if slices.Compare(v, mejor) > 0 {
			mejor, dir = v, filepath.Join(sdk, "build-tools", e.Name())
		}
	}
	if dir == "" {
		return "", fmt.Errorf("no encuentro las herramientas de Android en %s: pon la variable ANDROID_HOME con la carpeta del SDK", sdk)
	}
	return dir, nil
}

func ejecutable(name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// apksigner va con su .jar, y no con el .bat: así no pasa por cmd.
func (p *publicacion) apksigner(entrada string, args ...string) ([]byte, error) {
	return p.firma(entrada, java("java"), append([]string{"-jar", filepath.Join(p.sdk, "lib", "apksigner.jar")}, args...)...)
}

// comprobarCodigo exige que lo que se va a compilar sea lo que hay en main de GitHub, y
// probado por su CI.
func (p *publicacion) comprobarCodigo() (head string, err error) {
	// Sin las opciones de p.git: sin la conversión de finales de línea de este PC, ficheros
	// que nadie ha tocado saldrían como cambiados.
	sucio, err := p.run(p.raiz, sinVariables(os.Environ(), "GIT_"), "git", "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if len(sucio) > 0 {
		return "", fmt.Errorf("hay cambios sin commit, y la app tiene que salir de lo que está en GitHub:\n%s", limpio(string(sucio)))
	}
	if _, err := p.git("fetch", "--quiet", "--no-tags", "origin", "+refs/heads/main:"+refMain); err != nil {
		return "", err
	}
	if head, err = p.git("rev-parse", "HEAD"); err != nil {
		return "", err
	}
	main, err := p.git("rev-parse", refMain)
	if err != nil {
		return "", err
	}
	if head != main {
		return "", errors.New("este código no es el de la rama main de GitHub: git switch main, git pull, y repite")
	}
	out, err := p.gh("run", "list", "--workflow", flujoApp, "--branch", "main", "--status", "success", "--limit", "20", "--json", "headSha")
	if err != nil {
		return "", err
	}
	var buenas []struct{ HeadSha string }
	if err := json.Unmarshal(out, &buenas); err != nil {
		return "", fmt.Errorf("gh run list: %w", err)
	}
	for _, b := range buenas {
		// El CI de Android solo corre si cambia lo suyo: vale el de un commit anterior que
		// tuviera exactamente lo mismo.
		if !reCommit.MatchString(b.HeadSha) {
			continue
		}
		if _, err := p.git(append([]string{"diff", "--quiet", b.HeadSha, "HEAD", "--"}, loDeAndroid...)...); err == nil {
			return head, nil
		}
	}
	return "", errors.New("el CI de Android no ha terminado bien con este código. Míralo con «gh run list --workflow " + flujoApp + "»; para lanzarlo otra vez: gh workflow run " + flujoApp)
}

var reCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// verPublicada baja la app publicada, si la hay. Lo que se compara sale del APK, que va
// firmado, y no de app.json, que no.
func (p *publicacion) verPublicada() error {
	out, err := p.gh("release", "list", "--limit", "1000", "--json", "tagName,isDraft,isPrerelease")
	if err != nil {
		return err
	}
	var list []struct {
		TagName               string
		IsDraft, IsPrerelease bool
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return fmt.Errorf("gh release list: %w", err)
	}
	for _, l := range list {
		if l.TagName != tagApp {
			continue
		}
		if l.IsDraft || !l.IsPrerelease {
			return errors.New("la release «app» tiene que ser una prerelease publicada, o el móvil del servidor podría tomarla por una versión suya. Arréglalo: gh release edit app --draft=false --prerelease")
		}
		p.hay = true
	}
	if !p.hay {
		return nil
	}
	if out, err = p.gh("release", "view", tagApp, "--json", "assets"); err != nil {
		return err
	}
	var v struct{ Assets []struct{ Name string } }
	if err := json.Unmarshal(out, &v); err != nil {
		return fmt.Errorf("gh release view: %w", err)
	}
	tiene := func(name string) bool {
		return slices.ContainsFunc(v.Assets, func(a struct{ Name string }) bool { return a.Name == name })
	}
	if !tiene(apkApp) {
		return nil // se creó, y se cortó antes de subirla
	}
	dir := filepath.Join(p.tmp, "publicada")
	if tiene(jsonApp) {
		if _, err := p.gh("release", "download", tagApp, "--pattern", jsonApp, "--dir", dir); err != nil {
			return err
		}
		if b, err := os.ReadFile(filepath.Join(dir, jsonApp)); err != nil {
			return err
		} else if n := new(novedad); json.Unmarshal(b, n) == nil {
			p.anterior = n
		}
	}
	if _, err := p.gh("release", "download", tagApp, "--pattern", apkApp, "--dir", dir); err != nil {
		return err
	}
	if p.publicada, err = p.leerAPK(filepath.Join(dir, apkApp)); err != nil {
		return fmt.Errorf("la publicada: %w", err)
	}
	if p.publicada.cert, err = p.firmante(p.publicada.file); err != nil {
		return fmt.Errorf("la publicada no va bien firmada; si no la has cambiado tú, alguien ha entrado en GitHub: %w", err)
	}
	return nil
}

// aMedias dice si la subida de este mismo commit se cortó entre el APK y app.json.
func (p *publicacion) aMedias(head string, codigo int64) bool {
	if p.publicada == nil || p.publicada.codigo != codigo || !strings.HasSuffix(p.publicada.nombre, "-"+head[:7]) {
		return false
	}
	sum, _, err := huella(p.publicada.file)
	return err == nil && (p.anterior == nil || p.anterior.VersionCode != codigo || p.anterior.SHA256 != sum)
}

// terminar sube el app.json que falta. El APK que ya está es el bueno si lo firmó esta clave.
func (p *publicacion) terminar(almacen string, soloComprobar bool) error {
	p.c.printf("\nLa subida anterior se quedó a medias: la app %s (%d) ya está, y falta %s. No hay que compilar otra vez.\n", limpio(p.publicada.nombre), p.publicada.codigo, jsonApp)
	if soloComprobar {
		p.c.printf("Solo era una comprobación: no se ha publicado nada.\n")
		return nil
	}
	if _, err := p.abreClave(almacen); err != nil {
		return err
	}
	p.nueva = p.publicada
	if p.anterior == nil {
		p.cambios = []string{primeraVersion}
	} else if err := p.verCambios(p.anterior.VersionName); err != nil {
		return err
	}
	if err := p.confirmar(); err != nil {
		return err
	}
	return p.subirNovedad()
}

func (p *publicacion) confirmar() error {
	ok, err := p.c.confirma("\n¿Publico la app " + limpio(p.nueva.nombre) + "? Escribe sí: ")
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("cancelado; no se ha publicado nada")
	}
	return nil
}

// compilar trabaja en una copia aparte del commit: lo que cambie mientras tanto en la carpeta
// del repositorio, u otro Gradle en ella, no acaba en lo que se firma.
func (p *publicacion) compilar(sdk, head string, codigo int64) error {
	if p.publicada != nil && codigo <= p.publicada.codigo {
		return fmt.Errorf("la publicada es la %s (%d), y esta sería la %d: Android no baja de versión, y hace falta un commit más", limpio(p.publicada.nombre), p.publicada.codigo, codigo)
	}
	nombre := p.now().UTC().Format("2006.01.02") + "-" + head[:7]
	if _, err := p.git("worktree", "add", "--quiet", "--detach", p.arbol, head); err != nil {
		return err
	}
	dir := filepath.Join(p.arbol, "android")
	file := filepath.Join(dir, filepath.FromSlash(apkSinFirm))
	orden := []string{"sh", "./gradlew"}
	if runtime.GOOS == "windows" {
		orden = []string{filepath.Join(dir, "gradlew.bat")}
	}
	orden = append(orden, "--no-daemon", "--console=plain", ":app:assembleRelease", "-PversionCode="+strconv.FormatInt(codigo, 10), "-PversionName="+nombre)
	env := append(sinVariables(os.Environ(), "GIT_", "ANDROID_HOME="), "ANDROID_HOME="+sdk)
	if _, err := p.run(dir, env, orden[0], orden[1:]...); err != nil {
		return fmt.Errorf("no se ha podido compilar: %w", err)
	}
	var err error
	if p.nueva, err = p.leerAPK(file); err != nil {
		return err
	}
	if p.nueva.codigo != codigo || p.nueva.nombre != nombre {
		return fmt.Errorf("lo compilado dice ser la %s (%d), y tenía que ser la %s (%d)", limpio(p.nueva.nombre), p.nueva.codigo, nombre, codigo)
	}
	return nil
}

var (
	rePaquete = regexp.MustCompile(`(?m)^package: name='([^']*)' versionCode='(\d+)' versionName='([^']*)'`)
	rePermiso = regexp.MustCompile(`(?m)^uses-permission(?:-sdk-\d+)?: name='([^']*)'`)
	reCert    = regexp.MustCompile(`certificate SHA-256 digest: ([0-9a-f]{64})`)
	reEsquema = regexp.MustCompile(`(?m)^Verified using v([23]) scheme .*: true\s*$`)
)

// leerAPK saca de un APK su versión y sus permisos.
func (p *publicacion) leerAPK(file string) (*apk, error) {
	st, err := os.Stat(file)
	if err != nil {
		return nil, fmt.Errorf("no está el APK: %w", err)
	}
	out, err := p.run("", nil, filepath.Join(p.sdk, ejecutable("aapt2")), "dump", "badging", file)
	if err != nil {
		return nil, err
	}
	m := rePaquete.FindStringSubmatch(string(out))
	if m == nil || m[1] != idApp {
		return nil, fmt.Errorf("ese APK no es de %s", idApp)
	}
	if regexp.MustCompile(`(?m)^application-debuggable`).Match(out) {
		return nil, errors.New("ese APK es de depuración: cualquiera con un cable podría leer lo que guarda")
	}
	x := &apk{file: file, nombre: m[3], size: st.Size()}
	if x.codigo, err = strconv.ParseInt(m[2], 10, 64); err != nil {
		return nil, err
	}
	for _, m := range rePermiso.FindAllStringSubmatch(string(out), -1) {
		x.permisos = append(x.permisos, m[1])
	}
	slices.Sort(x.permisos)
	x.permisos = slices.Compact(x.permisos)
	return x, nil
}

// firmante comprueba la firma de un APK, con los esquemas v2 y v3, y da la huella de su
// certificado.
func (p *publicacion) firmante(file string) (string, error) {
	out, err := p.apksigner("", "verify", "--verbose", "--print-certs", "--min-sdk-version", "24", file)
	if err != nil {
		return "", err
	}
	var esquemas []string
	for _, m := range reEsquema.FindAllStringSubmatch(string(out), -1) {
		esquemas = append(esquemas, m[1])
	}
	if !slices.Equal(esquemas, []string{"2", "3"}) {
		return "", fmt.Errorf("va firmado con %v, y tienen que ser v2 y v3", esquemas)
	}
	var certs []string
	for _, m := range reCert.FindAllStringSubmatch(string(out), -1) {
		certs = append(certs, m[1])
	}
	if certs = slices.Compact(certs); len(certs) != 1 {
		return "", fmt.Errorf("lleva %d certificados, y tiene que ser uno", len(certs))
	}
	return certs[0], nil
}

func (p *publicacion) resumenApp() error {
	c, n := p.c, p.nueva
	c.printf("\nApp %s (%d), %.1f MB\n", n.nombre, n.codigo, float64(n.size)/1e6)
	if p.publicada == nil {
		c.printf("Es la primera: no hay ninguna publicada.\n")
	} else {
		c.printf("Publicada: %s (%d), %.1f MB\n", limpio(p.publicada.nombre), p.publicada.codigo, float64(p.publicada.size)/1e6)
	}
	c.printf("\nPermisos:\n")
	var antes []string
	if p.publicada != nil {
		antes = p.publicada.permisos
	}
	for _, x := range n.permisos {
		marca := " "
		if p.publicada != nil && !slices.Contains(antes, x) {
			marca = "+ NUEVO:"
		}
		c.printf("  %s %s\n", marca, limpio(x))
	}
	for _, x := range antes {
		if !slices.Contains(n.permisos, x) {
			c.printf("  - ya no: %s\n", limpio(x))
		}
	}
	if p.publicada == nil {
		p.cambios = []string{primeraVersion}
		return nil
	}
	return p.verCambios(p.publicada.nombre)
}

const primeraVersion = "Primera versión."

// verCambios enseña y se queda con lo que ha cambiado desde una versión publicada.
func (p *publicacion) verCambios(version string) error {
	c, desde := p.c, ""
	if i := strings.LastIndexByte(version, '-'); regexp.MustCompile(`^[0-9a-f]{7}$`).MatchString(version[i+1:]) {
		desde, _ = p.git("rev-parse", "--verify", "--quiet", version[i+1:]+"^{commit}")
	}
	if desde == "" {
		c.printf("\nEl commit de la publicada no está en este PC: no puedo decir qué cambia.\n")
		p.cambios = []string{"Mejoras y arreglos."}
		return nil
	}
	out, err := p.git("log", "--no-merges", "--format=%h %s", desde+"..HEAD", "--", "android")
	if err != nil {
		return err
	}
	c.printf("\nCommits de android/ desde ella:\n")
	for l := range strings.Lines(limpio(out)) {
		l = strings.TrimSpace(l)
		c.printf("  %s\n", l)
		if _, texto, ok := strings.Cut(l, " "); ok && len(p.cambios) < maxCambios {
			r := []rune(texto)
			p.cambios = append(p.cambios, string(r[:min(len(r), 200)]))
		}
	}
	if len(p.cambios) == 0 {
		c.printf("  ninguno: la app sería la misma\n")
		p.cambios = []string{"Sin cambios en la app."}
	}
	return nil
}

// clave es la frase del almacén, ya comprobada, y su certificado.
type clave struct{ pass, cert string }

func (p *publicacion) abreClave(almacen string) (k clave, err error) {
	p.c.printf("\nEscribe la frase de paso de la app (no se ve nada mientras escribes).\n")
	if k.pass, err = p.c.secreto("Frase de paso: "); err != nil {
		return k, err
	}
	if k.cert, err = certificado(p.firma, almacen, k.pass); err != nil {
		return k, err
	}
	if p.publicada != nil && p.publicada.cert != k.cert {
		return k, errors.New("la publicada va firmada con otra clave: los móviles que ya la tienen no aceptarían esta. Busca el app.p12 de entonces en las memorias USB; si no has publicado tú la otra, alguien ha entrado en GitHub")
	}
	return k, nil
}

// firmar pide la frase y deja firmado lo compilado.
func (p *publicacion) firmar(almacen string) error {
	k, err := p.abreClave(almacen)
	if err != nil {
		return err
	}
	alineado, firmado := filepath.Join(p.tmp, "alineado.apk"), filepath.Join(p.tmp, apkApp)
	if _, err := p.run("", nil, filepath.Join(p.sdk, ejecutable("zipalign")), "-f", "-P", "16", "4", p.nueva.file, alineado); err != nil {
		return err
	}
	if _, err := p.apksigner(k.pass+"\n", "sign", "--ks", almacen, "--ks-type", "PKCS12", "--ks-key-alias", aliasApp, "--ks-pass", "stdin",
		"--v1-signing-enabled", "false", "--v2-signing-enabled", "true", "--v3-signing-enabled", "true", "--v4-signing-enabled", "false",
		"--out", firmado, alineado); err != nil {
		return fmt.Errorf("no se ha podido firmar: %w", err)
	}
	x, err := p.leerAPK(firmado)
	if err != nil {
		return err
	}
	if x.cert, err = p.firmante(firmado); err != nil {
		return err
	}
	if x.cert != k.cert {
		return errors.New("lo firmado no lleva el certificado del almacén")
	}
	if n := p.nueva; x.codigo != n.codigo || x.nombre != n.nombre || !slices.Equal(x.permisos, n.permisos) {
		return errors.New("lo firmado no es lo que te he enseñado: ha cambiado mientras tanto. No se ha publicado nada")
	}
	p.nueva = x
	p.c.printf("Firmada, y comprobada con tu certificado: %s\n", k.cert)
	return nil
}

// subir publica: primero el APK y al final app.json, que es lo que mira la app para avisar.
func (p *publicacion) subir(head string) error {
	if !p.hay {
		if _, err := p.gh("release", "create", tagApp, "--prerelease", "--latest=false", "--target", head, "--title", "App de Android",
			"--notes", "La última versión de la app. Se instala desde la página de descargas de tu servidor."); err != nil {
			return err
		}
	}
	if err := p.sube(p.nueva.file); err != nil {
		return err
	}
	return p.subirNovedad()
}

func (p *publicacion) sube(file string) error {
	if _, err := p.gh("release", "upload", tagApp, file, "--clobber"); err != nil {
		return fmt.Errorf("se ha quedado a medias; repite la orden: %w", err)
	}
	return nil
}

// subirNovedad escribe y sube el app.json de p.nueva.
func (p *publicacion) subirNovedad() error {
	sum, size, err := huella(p.nueva.file)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(novedad{p.nueva.codigo, p.nueva.nombre, size, sum, p.now().UTC().Truncate(time.Second), p.cambios}, "", "  ")
	if err != nil {
		return err
	}
	js := filepath.Join(p.tmp, jsonApp)
	if err := os.WriteFile(js, append(b, '\n'), 0o600); err != nil {
		return err
	}
	if err := p.sube(js); err != nil {
		return err
	}
	p.c.printf("\nPublicada la app %s. Se instala desde la página de descargas de tu servidor, y la que ya esté en un móvil dirá que hay una nueva.\n", p.nueva.nombre)
	return nil
}
