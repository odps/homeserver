package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// La pasarela, las órdenes a runit y la comprobación de que la versión activa ha vuelto
// entera. De aquí y de monta.go depende que el móvil se recupere solo: todo va en línea
// recta, sin salidas a medias.

// gatewayService es el servicio runit de la pasarela (lo crea bootstrap.sh).
const gatewayService = "gateway"

// siteHealth es la comprobación de la pasarela en el puerto propio de una app
// (internal/gateway/site.go).
const siteHealth = "/_hs/healthz"

// waits son los plazos de las comprobaciones; los tests los acortan. Van holgados:
// agotar uno es un corte, y a la segunda la versión se descarta para siempre
// (estado.go).
type waits struct {
	app     time.Duration // /health de una app de Go
	node    time.Duration // el de una de Node: migraciones, temas y Next.js
	gateway time.Duration // la pasarela, contado desde que se ha vuelto a arrancar
	service time.Duration // un servicio sin HTTP
	steady  time.Duration // lo que lleva en marcha para no ser uno que arranca y muere
	poll    time.Duration // entre intentos
	base    time.Duration // lo que tarda PostgreSQL en abrir al encender el móvil
}

var defaultWaits = waits{
	app: 45 * time.Second, node: 4 * time.Minute, gateway: time.Minute,
	service: time.Minute, steady: 5 * time.Second, poll: time.Second, base: 90 * time.Second,
}

// runCommand ejecuta sv y pg_dump; los tests ponen el suyo.
func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

func sameContent(a, b io.Reader) bool {
	ba, bb := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		na, erra := io.ReadFull(a, ba)
		nb, errb := io.ReadFull(b, bb)
		if !bytes.Equal(ba[:na], bb[:nb]) {
			return false
		}
		if erra != nil || errb != nil {
			ended := func(err error) bool { return err == io.EOF || err == io.ErrUnexpectedEOF }
			return ended(erra) && ended(errb)
		}
	}
}

// startGateway insiste: es lo único que no puede quedarse parado.
func (u *updater) startGateway(ctx context.Context) {
	for i := range 3 {
		if i > 0 {
			time.Sleep(u.waits.poll)
		}
		err := u.sv(ctx, "start", gatewayService)
		if err == nil {
			return
		}
		u.log.Error("arrancar la pasarela", "intento", i+1, "err", err)
	}
}

// enabled dice si el servicio existe y no está desactivado a propósito
// (sv-disable deja un fichero «down»): ese ni se arranca ni se exige.
func (u *updater) enabled(service string) bool {
	dir := filepath.Join(u.cfg.SvDir, service)
	if _, err := os.Stat(dir); err != nil {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, "down"))
	return os.IsNotExist(err)
}

func (u *updater) hasGateway(m manifest) bool {
	return slices.Contains(m.Services, gatewayService) && u.enabled(gatewayService)
}

// fallos es lo que no responde de una versión, y cuánto de ello son apps de una unidad.
type fallos struct {
	err             error
	miembros, otros int
}

func (f *fallos) Error() string { return f.err.Error() }
func (f *fallos) Unwrap() error { return f.err }

// checkAll comprueba que la versión tag, repartida como dice r, ha vuelto entera: lo
// reiniciado y lo que se ha quedado como estaba. La pasarela va primero y corta: sin ella
// no entra nadie, y esperar a lo demás solo retrasaría la vuelta atrás. El error es *fallos.
func (u *updater) checkAll(ctx context.Context, m manifest, tag string, r []servicio, reiniciado seleccion) error {
	if err := u.checkGateway(ctx, m, tag, reiniciado, u.waits.gateway); err != nil {
		return &fallos{err: fmt.Errorf("pasarela: %w", err), otros: 1}
	}
	// Las apps, a la vez: de una en una, una unidad entera caída serían diez minutos con el
	// servicio roto.
	apps := make([]error, len(m.Apps))
	junta := map[string]bool{} // las que van en una unidad
	var wg sync.WaitGroup
	for _, s := range r {
		if !s.va {
			continue
		}
		for _, a := range s.apps {
			i := slices.IndexFunc(m.Apps, func(b appSpec) bool { return b.Name == a.Name })
			junta[a.Name] = s.unidad != ""
			wg.Go(func() {
				err := u.waitHealthy(ctx, a, tag, reiniciado)
				// Una unidad que arranca y muere sin parar puede llegar a responder.
				if err == nil && s.unidad != "" && a.Name == s.name {
					err = u.waitRunning(ctx, s.name)
				}
				if err != nil {
					apps[i] = fmt.Errorf("%s: %w", a.Name, err)
				}
			})
		}
	}
	wg.Wait()
	f := &fallos{}
	var errs []error
	for i, err := range apps {
		switch {
		case err == nil:
			continue
		case junta[m.Apps[i].Name]:
			f.miembros++
		default:
			f.otros++
		}
		errs = append(errs, err)
	}
	// La pasarela también: que responda una vez no quita que muera sin parar.
	for _, s := range m.Services {
		if !u.enabled(s) {
			continue
		}
		if err := u.waitRunning(ctx, s); err != nil {
			errs = append(errs, fmt.Errorf("servicio %s: %w", s, err))
			f.otros++
		}
	}
	if f.err = errors.Join(errs...); f.err == nil {
		return nil
	}
	return f
}

// checkGateway espera a que la pasarela responda en su puerto y en el de cada
// app que tiene uno propio. Con wait 0 lo mira una sola vez.
func (u *updater) checkGateway(ctx context.Context, m manifest, tag string, reiniciado seleccion, wait time.Duration) error {
	if !u.hasGateway(m) {
		return nil
	}
	if !u.gatewayConfigured() {
		u.log.Warn("la pasarela no tiene contraseña todavía: no atiende y no se comprueba")
		return nil
	}
	urls := []string{"http://" + u.cfg.GatewayAddr + "/healthz"}
	for _, a := range m.Apps {
		if a.Site != nil && !a.Retired {
			urls = append(urls, "http://"+a.Site.Listen+siteHealth)
		}
	}
	for _, url := range urls {
		// Hoy responde «ok» sin versión; si algún día la da (JSON con version,
		// como las apps), tiene que ser la que le toca.
		if err := u.waitURL(ctx, url, wait, func(v string) bool { return v == "" || u.vale(gatewayService, v, tag, reiniciado) }); err != nil {
			return err
		}
	}
	return nil
}

// gatewayConfigured: en un servidor recién preparado la pasarela no escucha
// hasta que se ejecuta «gateway passwd», y eso no es culpa de la versión.
func (u *updater) gatewayConfigured() bool {
	b, err := os.ReadFile(u.path("env", "gateway.env"))
	if err != nil {
		return true // ante la duda, se exige
	}
	for line := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "GATEWAY_PASSWORD_HASH="); ok && strings.Trim(v, `'"`) != "" {
			return true
		}
	}
	return false
}

// waitHealthy espera a que la app responda 200 con la versión que le toca (vale). Las
// apps de Node (Dossier) tienen su propia comprobación, sin la versión del homeserver.
func (u *updater) waitHealthy(ctx context.Context, a appSpec, tag string, reiniciado seleccion) error {
	if a.Kind == kindNode {
		return u.waitURL(ctx, u.healthURL(a), u.waits.node, func(string) bool { return true })
	}
	return u.waitURL(ctx, u.healthURL(a), u.waits.app, func(v string) bool { return u.vale(a.Name, v, tag, reiniciado) })
}

func (u *updater) healthURL(a appSpec) string {
	path := "/health"
	if a.Kind == kindNode {
		path = "/api/health"
	}
	return fmt.Sprintf("http://127.0.0.1:%d%s", a.Port, path)
}

// waitURL insiste hasta que url responde 200 con una versión que vale.
func (u *updater) waitURL(ctx context.Context, url string, wait time.Duration, valid func(version string) bool) error {
	return u.retry(ctx, wait, func() error {
		h, err := getHealth(ctx, url)
		if err != nil {
			return err
		}
		if !valid(h.Version) {
			return fmt.Errorf("responde la versión %q", h.Version)
		}
		return nil
	})
}

// waitRunning espera a que runit tenga el servicio en marcha de forma estable.
func (u *updater) waitRunning(ctx context.Context, name string) error {
	return u.retry(ctx, u.waits.service, func() error {
		out, err := u.exec(ctx, "sv", svArgs("status", filepath.Join(u.cfg.SvDir, name))...)
		if err != nil {
			return fmt.Errorf("sv status: %v: %s", err, out)
		}
		if !steady(string(out), u.waits.steady) {
			return fmt.Errorf("no está en marcha: %s", strings.TrimSpace(string(out)))
		}
		return nil
	})
}

// retry repite check hasta que va bien o pasa wait; entonces da el último error.
func (u *updater) retry(ctx context.Context, wait time.Duration, check func() error) error {
	deadline := time.Now().Add(wait)
	for {
		err := check()
		if err == nil || !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(u.waits.poll):
		}
	}
}

// svRun es una línea de «sv status» de un servicio en marcha; lo que sigue al
// «;» es su log:
//
//	run: /ruta/netwatch: (pid 123) 45s, got TERM; run: log: (pid 122) 45s
var svRun = patron(`^run: [^;]*: \(pid (\d+)\) (\d+)s([^;\n]*)`)

// svRunning saca de «sv status» el proceso del servicio y cuánto lleva, si está
// en marcha y nadie lo está parando.
func svRunning(status string) (pid string, up time.Duration, ok bool) {
	m := svRun().FindStringSubmatch(status)
	if m == nil || strings.Contains(m[3], "got TERM") || strings.Contains(m[3], "want down") {
		return "", 0, false
	}
	secs, err := strconv.Atoi(m[2])
	return m[1], time.Duration(secs) * time.Second, err == nil
}

// steady dice si lleva en marcha al menos min. Uno que arranca y muere sin
// parar sale como «run» con 0 o 1 s, y uno que no acaba de pararse, con «got
// TERM».
func steady(status string, min time.Duration) bool {
	_, up, ok := svRunning(status)
	return ok && up >= min
}

type healthResp struct {
	Version string `json:"version"`
	DB      string `json:"db"`
}

func getHealth(ctx context.Context, url string) (healthResp, error) {
	var h healthResp
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return h, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return h, err
	}
	defer resp.Body.Close()
	// Sin JSON (la pasarela, algunas de Node) se queda sin versión.
	json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&h)
	if resp.StatusCode != http.StatusOK {
		return h, fmt.Errorf("%s %s (db: %s)", req.URL.Path, resp.Status, h.DB)
	}
	return h, nil
}

// svArgs son los argumentos de sv. Las órdenes force-* mandan KILL a lo que no
// se para en el plazo: 7 s para una app, que es lo que espera sv (las de Go terminan en 6
// lo que tengan a medias; Next.js espera a que se cierren las conexiones abiertas, como el
// stream de un cliente MCP), y 35 para la pasarela, que espera hasta 30 a lo que esté a
// medias (internal/gateway/servir.go).
func svArgs(cmd string, dirs ...string) []string {
	args := append([]string{cmd}, dirs...)
	if cmd == "force-stop" && len(dirs) == 1 && filepath.Base(dirs[0]) == gatewayService {
		return append([]string{"-w", "35"}, args...)
	}
	return args
}

// sv envía una orden a uno o varios servicios runit a la vez. Si alguno puede ser
// nuevo, antes va waitSupervised.
func (u *updater) sv(ctx context.Context, cmd string, names ...string) error {
	if len(names) == 0 {
		return nil
	}
	var dirs []string
	for _, n := range names {
		dirs = append(dirs, filepath.Join(u.cfg.SvDir, n))
	}
	// sv ya tiene su plazo; este es por si se quedara colgado.
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := u.exec(ctx, "sv", svArgs(cmd, dirs...)...)
	if err != nil {
		return fmt.Errorf("sv %s: %v: %s", cmd, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// waitSupervised espera, 15 s como mucho entre todos, a que cada servicio tenga
// supervisor: si es nuevo, runsvdir tarda unos segundos en verlo.
func (u *updater) waitSupervised(names ...string) {
	deadline := time.Now().Add(15 * time.Second)
	for _, n := range names {
		for time.Now().Before(deadline) {
			if _, err := os.Stat(filepath.Join(u.cfg.SvDir, n, "supervise", "ok")); err == nil {
				break
			}
			time.Sleep(u.waits.poll)
		}
	}
}
