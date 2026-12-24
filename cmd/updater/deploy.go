package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
)

const keepReleases, keepBackups = 3, 5

type manifest struct {
	Apps []appSpec `json:"apps"`
	// Services son los demás binarios, sin base de datos: la pasarela, netwatch,
	// Tailscale. Su servicio runit lo crea bootstrap.sh solo donde hace falta; el
	// updater los comprueba en cada despliegue si existen, y los reinicia si su
	// binario ha cambiado (restart.go).
	Services []string `json:"services"`
}

type appSpec struct {
	Name string `json:"name"`
	Port int    `json:"port"`
	// Hidden: no sale en los lanzadores, pero se despliega y se comprueba como
	// las demás. Lo usa la pasarela; el updater solo exige que sea un booleano.
	Hidden bool `json:"hidden,omitempty"`
	// Kind: "" (Go, de este repo) o "node" (una app de Node.js de otro repo,
	// Dossier: ver vendor.go y nodeService).
	Kind   string      `json:"kind,omitempty"`
	Vendor *vendorSpec `json:"vendor,omitempty"`
	// Extensiones de PostgreSQL que la app necesita y su rol no puede crear
	// (las crea el updater en public).
	Extensions []string `json:"extensions,omitempty"`
	// Site: la pasarela sirve la app entera en un puerto suyo, que se comprueba
	// como el principal.
	Site *struct {
		Listen string `json:"listen"` // 127.0.0.1:8099
	} `json:"site,omitempty"`
	// Solo para las de Node: el fichero que se ejecuta (dentro de la
	// release) y las variables de entorno que llevan, que pueden usar
	// ${PREFIX}, ${DATA_DIR} y ${PORT}. Las de env/<app>.env mandan sobre ellas.
	Main string            `json:"main,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
	// EnvFrom toma variables de un fichero KEY=VALUE de otra app (Dossier usa
	// la clave del modelo que el panel guarda para el asistente), sin copiarlas
	// en ningún sitio: el script las lee al arrancar.
	EnvFrom []envFrom `json:"env_from,omitempty"`
}

type envFrom struct {
	File string            `json:"file"` // relativo a ~/srv: data/asistente/claves.env
	Vars map[string]string `json:"vars"` // variable de la app → variable del fichero
}

var validEnvFile = regexp.MustCompile(`^data/[a-z][a-z0-9_]*/[a-z][a-z0-9_.-]*\.env$`)

const kindNode = "node"

var (
	validEnvKey   = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	validEnvValue = regexp.MustCompile(`^[A-Za-z0-9 ._,:/=+@%{}$-]{0,256}$`)
	validMain     = regexp.MustCompile(`^[a-z][a-z0-9_]*/[A-Za-z0-9._-]+\.m?js$`)
)

type updater struct {
	cfg  config
	log  *slog.Logger
	http *http.Client
	etag string
	last *release

	// Sustituibles en los tests.
	exec    func(ctx context.Context, name string, args ...string) ([]byte, error)
	running func(pid string) (name string, binary io.ReadCloser, err error)
	waits   waits
}

func newUpdater(cfg config, log *slog.Logger) *updater {
	for _, d := range []string{"releases", "env", "backups", "state", "data"} {
		os.MkdirAll(filepath.Join(cfg.SrvDir, d), 0o700)
	}
	return &updater{cfg: cfg, log: log, http: &http.Client{Timeout: 5 * time.Minute}, exec: runCommand, running: runningBinary, waits: defaultWaits}
}

func assetName() string { return "homeserver_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz" }

func (u *updater) path(p ...string) string {
	return filepath.Join(append([]string{u.cfg.SrvDir}, p...)...)
}

func (u *updater) currentTag() string {
	target, err := os.Readlink(u.path("current"))
	if err != nil {
		return ""
	}
	return filepath.Base(target)
}

// tick despliega la última release si es nueva. Devuelve true cuando el
// binario del updater ha cambiado y conviene reiniciarlo.
func (u *updater) tick(ctx context.Context) (bool, error) {
	r, err := u.latest(ctx)
	if err != nil || r == nil || r.Tag == u.currentTag() || u.isBad(r.Tag) {
		return false, err
	}
	prev := u.currentTag()
	u.log.Info("nueva versión", "tag", r.Tag, "actual", prev)
	if err := u.deploy(ctx, r); err != nil {
		// Los fallos de red se reintentan sin dejar rastro; las versiones
		// descartadas quedan en el historial.
		if u.isBad(r.Tag) {
			u.event("descartada", r.Tag, prev, err.Error())
		}
		return false, err
	}
	u.log.Info("versión desplegada", "tag", r.Tag)
	u.event("desplegada", r.Tag, prev, "")
	u.prune()
	return u.updaterChanged(), nil
}

// maxHistorial es lo que ocupa como mucho el historial de despliegues (cientos de
// ellos) antes de pasar a .1. La pasarela lee los dos (lineasJSONL).
const maxHistorial = 64 << 10

// event añade una línea al historial de despliegues que muestra el panel. La hora
// va con decimales: la pasarela distingue por ella lo que ya ha avisado.
func (u *updater) event(kind, tag, prev, detail string) {
	path := u.path("state", "deploys.jsonl")
	if st, err := os.Stat(path); err == nil && st.Size() > maxHistorial {
		os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		u.log.Error("historial de despliegues", "err", err)
		return
	}
	defer f.Close()
	json.NewEncoder(f).Encode(map[string]string{
		"time": time.Now().UTC().Format(time.RFC3339Nano), "event": kind, "tag": tag, "prev": prev, "detail": detail,
	})
}

func (u *updater) deploy(ctx context.Context, r *release) error {
	if !filepath.IsLocal(r.Tag) || strings.ContainsAny(r.Tag, `/\`) {
		return fmt.Errorf("tag no válido: %q", r.Tag)
	}
	if err := u.fetch(ctx, r, u.path("releases", r.Tag)); err != nil {
		return err
	}
	m, err := u.manifest(r.Tag)
	if err != nil {
		return err
	}
	if err := u.ensureVendors(ctx, m, r.Tag); err != nil {
		return err
	}
	if _, err := u.ensureApps(ctx, m); err != nil {
		return err
	}
	prev := u.currentTag()
	if prev != "" {
		if err := u.backup(ctx, prev); err != nil {
			return fmt.Errorf("copia de seguridad: %w", err)
		}
	}
	// Desde aquí se termina siempre, aunque llegue TERM a mitad: o la versión
	// nueva queda comprobada o se vuelve a la anterior.
	ctx = context.WithoutCancel(ctx)
	if err := u.switchTo(r.Tag); err != nil {
		return err
	}
	err = u.restartAndCheck(ctx, m, r.Tag)
	if err == nil {
		return nil
	}

	u.markBad(r.Tag)
	if prev == "" {
		return err
	}
	u.log.Error("la versión nueva falla; vuelvo a la anterior", "tag", r.Tag, "anterior", prev, "err", err)
	if rerr := u.rollback(ctx, m, prev); rerr != nil {
		// Lo primero del texto, lo más grave: el aviso de Telegram lo recorta.
		return fmt.Errorf("ATENCIÓN: tras volver a %s algo sigue sin responder: %w\nMotivo de la vuelta atrás: %w", prev, rerr, err)
	}
	u.log.Info("la versión anterior responde", "tag", prev)
	return fmt.Errorf("%s descartada, sigue %s y responde: %w", r.Tag, prev, err)
}

// rollback vuelve a prev desde la versión fallida, cuyo manifiesto es m, y
// comprueba que responde.
func (u *updater) rollback(ctx context.Context, m manifest, prev string) error {
	if err := u.switchTo(prev); err != nil {
		return err
	}
	pm, err := u.manifest(prev)
	if err != nil {
		// Sin su lista, la de la fallida: lo que importa es que lo que está en
		// marcha pase a los binarios de prev.
		pm = m
	}
	// Las apps que solo existen en la versión descartada se paran: sin su
	// binario, runit las reiniciaría sin fin.
	for _, a := range m.Apps {
		if !slices.ContainsFunc(pm.Apps, func(p appSpec) bool { return p.Name == a.Name }) {
			if err := u.sv(ctx, "down", a.Name); err != nil {
				u.log.Error("parar una app de la versión descartada", "err", err)
			}
		}
	}
	// La versión fallida pudo cambiar el puerto o las variables de una app: sus
	// scripts vuelven a ser los de prev.
	for _, a := range pm.Apps {
		if _, err := u.writeService(a); err != nil {
			u.log.Error("script de la versión anterior", "app", a.Name, "err", err)
		}
	}
	return errors.Join(err, u.restartAndCheck(ctx, pm, prev))
}

// reconcile deja la versión actual aprovisionada y en marcha.
func (u *updater) reconcile(ctx context.Context) error {
	// Antes que nada: si el updater murió a mitad de un reinicio, dejó la
	// pasarela parada y nadie más la va a arrancar.
	if u.enabled(gatewayService) {
		u.waitSupervised(gatewayService)
		if err := u.sv(ctx, "up", gatewayService); err != nil {
			u.log.Error("arrancar la pasarela", "err", err)
		}
	}
	tag := u.currentTag()
	if tag == "" {
		return nil
	}
	m, err := u.manifest(tag)
	if err != nil {
		return err
	}
	if err := u.ensureVendors(ctx, m, tag); err != nil {
		return err
	}
	keyNew, err := u.ensureProxyKey()
	if err != nil {
		return err
	}
	changed, err := u.ensureApps(ctx, m)
	if err != nil {
		return err
	}
	if keyNew {
		// Clave nueva (la primera vez, o porque se borró): las apps y la pasarela
		// tienen que leer la misma.
		return u.restartAndCheck(ctx, m, tag)
	}
	for _, a := range m.Apps {
		u.waitSupervised(a.Name)
	}
	var svErrs []error
	for _, a := range m.Apps {
		cmd := "up"
		if slices.Contains(changed, a.Name) {
			cmd = "force-restart"
		}
		// Un fallo no deja sin arrancar a las siguientes.
		if err := u.sv(ctx, cmd, a.Name); err != nil {
			svErrs = append(svErrs, err)
		}
	}
	if err := u.checkAll(ctx, m, tag); err != nil {
		return errors.Join(err, errors.Join(svErrs...))
	}
	return nil
}

func (u *updater) manifest(tag string) (manifest, error) {
	var m manifest
	b, err := os.ReadFile(u.path("releases", tag, "apps.json"))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("apps.json de %s: %w", tag, err)
	}
	for _, a := range m.Apps {
		if !validName.MatchString(a.Name) || a.Port < 1024 || a.Port > 65535 {
			return m, fmt.Errorf("apps.json de %s: app no válida %+v", tag, a)
		}
		if a.Kind != "" && a.Kind != kindNode || (a.Kind == kindNode) != (a.Vendor != nil) {
			return m, fmt.Errorf("apps.json de %s: %s: tipo o paquete no válidos", tag, a.Name)
		}
		if a.Site != nil {
			if host, _, err := net.SplitHostPort(a.Site.Listen); err != nil || host != "127.0.0.1" {
				return m, fmt.Errorf("apps.json de %s: %s: site.listen no válido %q", tag, a.Name, a.Site.Listen)
			}
		}
		if a.Vendor != nil {
			if err := a.Vendor.valid(); err != nil {
				return m, fmt.Errorf("apps.json de %s: %s: %w", tag, a.Name, err)
			}
		}
		if a.Kind == kindNode && !validMain.MatchString(a.Main) {
			return m, fmt.Errorf("apps.json de %s: %s: main no válido %q", tag, a.Name, a.Main)
		}
		for _, ef := range a.EnvFrom {
			if a.Kind != kindNode || !validEnvFile.MatchString(ef.File) || len(ef.Vars) == 0 {
				return m, fmt.Errorf("apps.json de %s: %s: env_from no válido %q", tag, a.Name, ef.File)
			}
			for k, v := range ef.Vars {
				if !validEnvKey.MatchString(k) || !validEnvKey.MatchString(v) {
					return m, fmt.Errorf("apps.json de %s: %s: variable no válida %q", tag, a.Name, k)
				}
			}
		}
		for k, v := range a.Env {
			if !validEnvKey.MatchString(k) || !validEnvValue.MatchString(v) {
				return m, fmt.Errorf("apps.json de %s: %s: variable no válida %q", tag, a.Name, k)
			}
		}
		for _, e := range a.Extensions {
			if !validName.MatchString(e) {
				return m, fmt.Errorf("apps.json de %s: %s: extensión no válida %q", tag, a.Name, e)
			}
		}
	}
	for _, s := range m.Services {
		if !validName.MatchString(s) {
			return m, fmt.Errorf("apps.json de %s: servicio no válido %q", tag, s)
		}
	}
	return m, nil
}

// switchTo apunta current a la release de forma atómica.
func (u *updater) switchTo(tag string) error {
	tmp := u.path("current.tmp")
	os.Remove(tmp)
	if err := os.Symlink(filepath.Join("releases", tag), tmp); err != nil {
		return err
	}
	return os.Rename(tmp, u.path("current"))
}

func (u *updater) backup(ctx context.Context, tag string) error {
	file := u.path("backups", time.Now().Format("20060102-150405")+"_"+tag+".dump")
	out, err := u.exec(ctx, "pg_dump", "--format=custom", "--file="+file, "--dbname="+u.cfg.AdminDSN)
	if err != nil {
		os.Remove(file)
		return fmt.Errorf("%v: %s", err, out)
	}
	return nil
}

func (u *updater) isBad(tag string) bool {
	f, err := os.Open(u.path("state", "bad"))
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if sc.Text() == tag {
			return true
		}
	}
	return false
}

func (u *updater) markBad(tag string) {
	f, err := os.OpenFile(u.path("state", "bad"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		u.log.Error("guardar tag fallido", "err", err)
		return
	}
	defer f.Close()
	fmt.Fprintln(f, tag)
}

// updaterChanged indica si el updater de la versión activa no es el binario
// que está corriendo.
func (u *updater) updaterChanged() bool {
	self, err1 := os.Executable()
	next, err2 := filepath.EvalSymlinks(u.path("current", "bin", "updater"))
	if err1 != nil || err2 != nil {
		return false
	}
	self, _ = filepath.EvalSymlinks(self)
	return self != next
}

// prune borra releases y copias antiguas, sin tocar nunca la activa.
func (u *updater) prune() {
	cur := u.currentTag()
	entries, _ := os.ReadDir(u.path("releases"))
	var tags []string
	for _, e := range entries {
		if e.IsDir() && e.Name() != cur && !strings.HasSuffix(e.Name(), ".tmp") {
			tags = append(tags, e.Name())
		}
	}
	sort.Strings(tags) // los tags empiezan por fecha y hora
	for len(tags) > keepReleases-1 {
		os.RemoveAll(u.path("releases", tags[0]))
		tags = tags[1:]
	}
	u.pruneVendors()

	dumps, _ := filepath.Glob(u.path("backups", "*.dump"))
	slices.Sort(dumps)
	for len(dumps) > keepBackups {
		os.Remove(dumps[0])
		dumps = dumps[1:]
	}
}
