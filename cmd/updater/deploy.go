package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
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
	// Services son binarios auxiliares sin base de datos ni /health (netwatch).
	// Su servicio runit lo crea bootstrap.sh solo donde hace falta; el updater
	// los reinicia tras cada despliegue si existe.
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
}

func newUpdater(cfg config, log *slog.Logger) *updater {
	for _, d := range []string{"releases", "env", "backups", "state", "data"} {
		os.MkdirAll(filepath.Join(cfg.SrvDir, d), 0o700)
	}
	return &updater{cfg: cfg, log: log, http: &http.Client{Timeout: 5 * time.Minute}}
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

// event añade una línea al historial de despliegues que muestra el panel.
func (u *updater) event(kind, tag, prev, detail string) {
	f, err := os.OpenFile(u.path("state", "deploys.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		u.log.Error("historial de despliegues", "err", err)
		return
	}
	defer f.Close()
	json.NewEncoder(f).Encode(map[string]string{
		"time": time.Now().UTC().Format(time.RFC3339), "event": kind, "tag": tag, "prev": prev, "detail": detail,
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
	if serr := u.switchTo(prev); serr != nil {
		return errors.Join(err, serr)
	}
	if pm, merr := u.manifest(prev); merr == nil {
		// Las apps que solo existen en la versión descartada se paran: sin su
		// binario, runit las reiniciaría sin fin.
		for _, a := range m.Apps {
			if !slices.ContainsFunc(pm.Apps, func(p appSpec) bool { return p.Name == a.Name }) {
				u.sv(ctx, "down", a.Name)
			}
		}
		if rerr := u.restartAndCheck(ctx, pm, prev); rerr != nil {
			return errors.Join(err, fmt.Errorf("la versión anterior tampoco responde: %w", rerr))
		}
	}
	return fmt.Errorf("%s descartada, sigue %s: %w", r.Tag, prev, err)
}

// reconcile deja la versión actual aprovisionada y en marcha.
func (u *updater) reconcile(ctx context.Context) error {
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
	for _, a := range m.Apps {
		cmd := "up"
		if keyNew || slices.Contains(changed, a.Name) {
			cmd = "force-restart"
		}
		if err := u.sv(ctx, cmd, a.Name); err != nil {
			return err
		}
	}
	if keyNew {
		// Clave nueva (la primera vez, o porque se borró): la pasarela tiene
		// que mandar la misma que acaban de leer las apps.
		u.restartServices(ctx, m)
	}
	return u.checkAll(ctx, m, tag)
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

func (u *updater) restartAndCheck(ctx context.Context, m manifest, tag string) error {
	// force-restart: una app que no se para con TERM en 7 s (Next.js espera a
	// que se cierren las conexiones abiertas, como el stream de un cliente MCP)
	// recibe KILL, en vez de dejar la release a medias y descartarla.
	for _, a := range m.Apps {
		if err := u.sv(ctx, "force-restart", a.Name); err != nil {
			return err
		}
	}
	u.restartServices(ctx, m)
	return u.checkAll(ctx, m, tag)
}

// restartServices reinicia los servicios auxiliares que existen (la pasarela).
func (u *updater) restartServices(ctx context.Context, m manifest) {
	for _, s := range m.Services {
		if _, err := os.Stat(filepath.Join(u.cfg.SvDir, s)); err != nil {
			continue
		}
		if err := u.sv(ctx, "restart", s); err != nil {
			u.log.Error("reiniciar servicio auxiliar", "servicio", s, "err", err)
		}
	}
}

func (u *updater) checkAll(ctx context.Context, m manifest, tag string) error {
	var errs []error
	for _, a := range m.Apps {
		if err := u.waitHealthy(ctx, a, tag); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.Name, err))
		}
	}
	return errors.Join(errs...)
}

// waitHealthy espera hasta 45 s a que /health responda 200 con la versión tag.
// Las apps de Node (Dossier) tienen su propia comprobación, sin la versión del
// homeserver, y tardan más en arrancar: migraciones, temas y Next.js.
func (u *updater) waitHealthy(ctx context.Context, a appSpec, tag string) error {
	url := fmt.Sprintf("http://127.0.0.1:%d/health", a.Port)
	wait := 45 * time.Second
	if a.Kind == kindNode {
		url = fmt.Sprintf("http://127.0.0.1:%d/api/health", a.Port)
		wait = 4 * time.Minute
	}
	deadline := time.Now().Add(wait)
	last := errors.New("sin respuesta")
	for time.Now().Before(deadline) {
		if h, err := getHealth(ctx, url); err != nil {
			last = err
		} else if a.Kind != kindNode && h.Version != tag {
			last = fmt.Errorf("responde la versión %s", h.Version)
		} else {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return last
}

type healthResp struct {
	Version string `json:"version"`
	DB      string `json:"db"`
}

func getHealth(ctx context.Context, url string) (healthResp, error) {
	var h healthResp
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return h, err
	}
	defer resp.Body.Close()
	json.NewDecoder(resp.Body).Decode(&h)
	if resp.StatusCode != http.StatusOK {
		return h, fmt.Errorf("/health %s (db: %s)", resp.Status, h.DB)
	}
	return h, nil
}

// svArgs son los argumentos de sv. La pasarela espera hasta 25 s a lo que esté a
// medias antes de pararse, y sv deja de mirar a los 7 s y lo daría por error.
func svArgs(cmd, dir string) []string {
	if cmd == "restart" {
		return []string{"-w", "35", cmd, dir}
	}
	return []string{cmd, dir}
}

// sv envía una orden a un servicio runit. Si el servicio es nuevo, runsvdir
// tarda unos segundos en verlo, así que espera a que su supervisor exista.
func (u *updater) sv(ctx context.Context, cmd, name string) error {
	dir := filepath.Join(u.cfg.SvDir, name)
	for i := 0; i < 15; i++ {
		if _, err := os.Stat(filepath.Join(dir, "supervise", "ok")); err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	out, err := exec.CommandContext(ctx, "sv", svArgs(cmd, dir)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("sv %s %s: %v: %s", cmd, name, err, out)
	}
	return nil
}

func (u *updater) backup(ctx context.Context, tag string) error {
	file := u.path("backups", time.Now().Format("20060102-150405")+"_"+tag+".dump")
	out, err := exec.CommandContext(ctx, "pg_dump", "--format=custom", "--file="+file, "--dbname="+u.cfg.AdminDSN).CombinedOutput()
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
