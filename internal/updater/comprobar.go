package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"homeserver/platform/firma"
	"homeserver/platform/version"
)

// Un updater que no arranca deja el móvil sin despliegues, sin copias y sin forma de
// volver solo, y nadie lo comprobaría: el que despliega sale para dejarle el sitio.
// Por eso, antes de cambiar de versión, se ejecuta el de la nueva con «comprobar»,
// que hace en una carpeta temporal lo que Android podría no dejarle: cerrojo, disco
// y extraer un paquete. No toca nada de lo que está en marcha, así que también se
// puede lanzar a mano.
//
// Si aun así deja de funcionar, la señal de cada vuelta (señal) se queda vieja y avisa
// la pasarela (cmd/gateway/updater.go).

// plazoComprobar es holgado: son décimas, pero el móvil puede estar cargado.
const plazoComprobar = 2 * time.Minute

// comprobarUpdater ejecuta «comprobar» con el updater bin. REPO va como argumento y
// no en el entorno: uno anterior a esta orden no la entiende y arrancaría como
// servicio, a la vez que este; sin REPO, termina con un error.
func comprobarUpdater(ctx context.Context, bin, repo string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, plazoComprobar)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "comprobar", repo)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "REPO=") })
	cmd.WaitDelay = 5 * time.Second
	return cmd.CombinedOutput()
}

// compruebaUpdater rechaza la versión tag si su updater no funciona aquí. A las que
// no son más nuevas que este no se les pregunta: pueden ser de antes de esta orden.
func (u *updater) compruebaUpdater(ctx context.Context, tag string) error {
	if _, ok := firma.TagTime(version.Version); ok && firma.CompareTags(tag, version.Version) <= 0 {
		return nil
	}
	out, err := u.prueba(ctx, u.path("releases", tag, "bin", "updater"), u.cfg.Repo)
	if err == nil || ctx.Err() != nil {
		return ctx.Err()
	}
	text := strings.TrimSpace(string(out))
	return rechaza("updater", "su updater no funciona en este móvil: %w: %s", err, text[max(0, len(text)-500):])
}

// comprobarCmd es «updater comprobar [repo]».
func comprobarCmd(args []string, out io.Writer) error {
	if len(args) > 0 {
		os.Setenv("REPO", args[0])
	}
	home, _ := os.UserHomeDir()
	// A mano, por SSH, no están las variables del servicio.
	if err := cargaEnv(filepath.Join(env("SRV_DIR", filepath.Join(home, "srv")), "env", "updater.env")); err != nil {
		return err
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	for _, k := range firma.PublicKeys() {
		if k.Key == nil {
			return fmt.Errorf("la clave de firma «%s» está mal copiada: no se podría instalar nada más", k.Name)
		}
	}
	if err := comprobar(cfg.SrvDir); err != nil {
		return err
	}
	fmt.Fprintln(out, "Este updater funciona aquí:", version.Version)
	return nil
}

func comprobar(srv string) error {
	const prefijo = ".comprobar-"
	restos, _ := filepath.Glob(filepath.Join(srv, prefijo+"*")) // de una que se cortó
	for _, d := range restos {
		os.RemoveAll(d)
	}
	dir, err := os.MkdirTemp(srv, prefijo)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	cerrojo := filepath.Join(dir, "cerrojo")
	suelta, ok, err := cierra(cerrojo)
	if err != nil || !ok {
		return fmt.Errorf("cerrojo: %v %w", ok, err)
	}
	defer suelta()
	if _, ok, err := cierra(cerrojo); err != nil || ok && runtime.GOOS != "windows" {
		return errors.Join(errors.New("el cerrojo no impide que entre otro"), err)
	}
	if n, err := discoLibre(dir); err != nil || n <= 0 {
		return fmt.Errorf("sitio en el disco: %d %w", n, err)
	}

	// Un paquete como los de verdad: una carpeta, un programa y un enlace.
	var pkg bytes.Buffer
	gz := gzip.NewWriter(&pkg)
	tw := tar.NewWriter(gz)
	entradas := []tar.Header{{Name: "./bin/", Typeflag: tar.TypeDir, Mode: 0o755}, {Name: "./bin/x", Typeflag: tar.TypeReg, Mode: 0o755, Size: 2}}
	leer := "bin/x"
	if runtime.GOOS != "windows" { // allí hacen falta permisos
		leer = "bin/enlace"
		entradas = append(entradas, tar.Header{Name: "./bin/enlace", Typeflag: tar.TypeSymlink, Linkname: "x"})
	}
	for _, h := range entradas {
		if err := tw.WriteHeader(&h); err != nil {
			return err
		}
		if h.Typeflag == tar.TypeReg {
			io.WriteString(tw, "ok")
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		return err
	}
	if err := extract(&pkg, filepath.Join(dir, "paquete.tmp"), 1<<20); err != nil {
		return fmt.Errorf("extraer un paquete: %w", err)
	}
	if err := os.Rename(filepath.Join(dir, "paquete.tmp"), filepath.Join(dir, "paquete")); err != nil {
		return err
	}
	if b, err := os.ReadFile(filepath.Join(dir, "paquete", leer)); err != nil || string(b) != "ok" {
		return fmt.Errorf("lo extraído no se lee bien: %q %w", b, err)
	}
	if err := escribeSeguro(filepath.Join(dir, "estado"), []byte("{}")); err != nil {
		return fmt.Errorf("guardar el estado: %w", err)
	}
	// Buscar y lanzar programas: si Android no lo deja, mata el proceso. Que aquí no
	// haya este no importa.
	exec.Command("true").Run()
	return nil
}

// señal es state/updater-vivo.json: lo que mira la pasarela para saber que hay un
// updater trabajando.
type señal struct {
	Version string    `json:"version"`
	Vuelta  time.Time `json:"vuelta"` // la última acabada
	Bien    time.Time `json:"bien"`   // la última sin error
	Error   string    `json:"error,omitempty"`
}

// avisaVivo apunta que ha acabado una vuelta, y cómo. No se escribe al arrancar: uno
// que muere y vuelve a arrancar sin parar parecería vivo.
func (u *updater) avisaVivo(now time.Time, fallo error) {
	path := u.path("state", "updater-vivo.json")
	var s señal
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &s)
	}
	s.Version, s.Vuelta, s.Error = version.Version, now.UTC(), ""
	if fallo != nil {
		s.Error = fallo.Error()
	}
	// Uno del futuro es de cuando el reloj iba mal.
	if fallo == nil || s.Bien.IsZero() || s.Bien.After(now) {
		s.Bien = s.Vuelta
	}
	b, _ := json.Marshal(s)
	if _, err := writeFile(path, string(b), 0o600); err != nil {
		u.log.Error("señal de vida", "err", err)
	}
}
