package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// runitFalso hace de sv y de lo que runit tiene en marcha: cada servicio con
// puertos es un servidor HTTP de verdad, que se abre y se cierra con las órdenes.
type runitFalso struct {
	t   *testing.T
	u   *updater
	tag func() string // versión a la que apunta current

	mu      sync.Mutex
	ordenes []string // «orden servicio…»
	marcha  map[string]*proceso

	puertos map[string][]string // servicio → direcciones en las que escucha
	// rota dice si esa versión del servicio no llega a escuchar: arranca y muere.
	rota func(servicio, tag string) bool
	// falla hace que sv dé error en esa orden (la enésima vez que se da), sin
	// hacer nada.
	falla func(orden string, vez int) bool
	// atiende cambia lo que contesta un servicio fuera de sus /health.
	atiende map[string]http.HandlerFunc
	// binario es el fichero de la release que ejecuta cada servicio.
	binario map[string]string
	pids    int
	antes   func(servicio, tag string) // antes de arrancar uno
	secs    map[string]int             // lo que dice llevar en marcha cada servicio; 60 si no está
	mal     map[string]bool            // responden 503
	// versionPasarela hace que /healthz dé su versión, como podría hacer algún día.
	versionPasarela func(tag string) string
}

type proceso struct {
	tag  string
	pid  string
	exe  []byte // el binario con el que arrancó, aunque luego se borre
	ruta string
	info os.FileInfo
	rota bool
	srvs []*http.Server
	ls   []net.Listener
}

func (f *runitFalso) exec(ctx context.Context, name string, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err // como exec.CommandContext
	}
	if name == "pg_dump" {
		return nil, os.WriteFile(strings.TrimPrefix(args[1], "--file="), []byte("PGDMP"), 0o600)
	}
	if name != "sv" {
		f.t.Errorf("orden inesperada: %s", name)
	}
	if args[0] == "-w" {
		args = args[2:]
	}
	orden := args[0]
	var names []string
	for _, d := range args[1:] {
		names = append(names, filepath.Base(d))
	}
	if orden == "status" {
		f.mu.Lock()
		defer f.mu.Unlock()
		p := f.marcha[names[0]]
		if p == nil {
			return fmt.Appendf(nil, "down: %s: 3s, normally up; run: log: (pid 9) 60s\n", args[1]), nil
		}
		secs, ok := f.secs[names[0]]
		if !ok {
			secs = 60
		}
		if p.rota {
			secs = 0
		}
		return fmt.Appendf(nil, "run: %s: (pid %s) %ds; run: log: (pid 9) 60s\n", args[1], p.pid, secs), nil
	}

	linea := orden + " " + strings.Join(names, " ")
	f.mu.Lock()
	f.ordenes = append(f.ordenes, linea)
	vez := 0
	for _, o := range f.ordenes {
		if o == linea {
			vez++
		}
	}
	f.mu.Unlock()
	if f.falla != nil && f.falla(linea, vez) {
		return []byte("fail: runsv not running"), errors.New("exit status 1")
	}
	for _, n := range names {
		switch orden {
		case "force-stop", "down":
			f.para(n)
		case "force-restart", "restart":
			f.para(n)
			f.arranca(n)
		case "start", "up":
			f.arranca(n)
		default:
			f.t.Errorf("orden de sv inesperada: %s", linea)
		}
	}
	return nil, nil
}

// para cierra el servicio. La pasarela espera a lo que tiene a medias; las apps
// lo cortan, que es lo peor que puede pasar.
func (f *runitFalso) para(name string) {
	f.mu.Lock()
	p := f.marcha[name]
	delete(f.marcha, name)
	f.mu.Unlock()
	if p == nil {
		return
	}
	// Aquí, y no solo en Shutdown: si Serve aún no ha empezado, no lo cerraría.
	for _, l := range p.ls {
		l.Close()
	}
	for _, s := range p.srvs {
		if name == gatewayService {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.Shutdown(ctx)
			cancel()
		}
		s.Close()
	}
}

func (f *runitFalso) arranca(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.marcha[name] != nil {
		return
	}
	if f.antes != nil {
		f.antes(name, f.tag())
	}
	f.pids++
	p := &proceso{tag: f.tag(), pid: fmt.Sprint(1000 + f.pids)}
	p.ruta = f.u.path("releases", p.tag, "bin", f.binario[name])
	if exe, err := os.Open(p.ruta); err == nil {
		p.info, _ = exe.Stat()
		p.exe, _ = io.ReadAll(exe)
		if runtime.GOOS == "windows" {
			exe.Close() // allí, abierto, no se podría borrar
		} else {
			// Como un proceso de verdad: mientras viva, nadie más tiene su inodo.
			f.t.Cleanup(func() { exe.Close() })
		}
	}
	// Arranca un rato después de que se escribiera lo que lee, y lleva 60 s en marcha.
	antes := time.Now().Add(-2 * time.Minute)
	for _, c := range []string{filepath.Join(f.u.cfg.SvDir, name, "run"), f.u.path("env", name+".env"), f.u.proxyKeyPath()} {
		os.Chtimes(c, antes, antes)
	}
	f.marcha[name] = p
	if p.rota = f.rota != nil && f.rota(name, p.tag); p.rota {
		return
	}
	mux := http.NewServeMux()
	salud := func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		mal := f.mal[name]
		f.mu.Unlock()
		if mal {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		if name != gatewayService {
			json.NewEncoder(w).Encode(map[string]string{"version": p.tag, "db": "ok"})
		} else if f.versionPasarela != nil {
			json.NewEncoder(w).Encode(map[string]string{"version": f.versionPasarela(p.tag)})
		} else {
			io.WriteString(w, "ok\n")
		}
	}
	for _, ruta := range []string{"/health", "/healthz", siteHealth} {
		mux.HandleFunc(ruta, salud)
	}
	if h := f.atiende[name]; h != nil {
		mux.HandleFunc("/", h)
	}
	for _, addr := range f.puertos[name] {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			f.t.Errorf("%s: %v", name, err)
			return
		}
		srv := &http.Server{Handler: mux}
		p.srvs, p.ls = append(p.srvs, srv), append(p.ls, l)
		go srv.Serve(l)
	}
}

// running hace de /proc/<pid>/exe.
func (f *runitFalso) running(pid string) (*binarioVivo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.marcha {
		if p.pid == pid && p.exe != nil {
			return &binarioVivo{p.ruta, p.info, io.NopCloser(bytes.NewReader(p.exe))}, nil
		}
	}
	return nil, os.ErrNotExist
}

func (f *runitFalso) version(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p := f.marcha[name]; p != nil {
		return p.tag
	}
	return ""
}

func (f *runitFalso) hechas() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ordenes)
}

func (f *runitFalso) olvida() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ordenes = nil
}

// dirLibre da una dirección que no usa nadie. No vale pedir el puerto 0: el
// servicio se cierra y se vuelve a abrir en el mismo puerto, y mientras tanto
// una conexión cualquiera podría salir por él. Se buscan por debajo de los que
// el sistema da a las conexiones (32768 en Linux).
func dirLibre(t *testing.T) (string, int) {
	t.Helper()
	for range 200 {
		port := 20000 + rand.IntN(12000)
		if _, visto := puertosDados.LoadOrStore(port, true); visto {
			continue
		}
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		if l, err := net.Listen("tcp", addr); err == nil {
			l.Close()
			return addr, port
		}
	}
	t.Fatal("no hay puertos libres")
	return "", 0
}

var puertosDados sync.Map

// servidorFalso deja un servidor con la versión v1 en marcha: la pasarela, dos
// apps (una con su propio puerto en la pasarela) y dos servicios sin HTTP.
func servidorFalso(t *testing.T) (*updater, *runitFalso, manifest) {
	t.Helper()
	dir := t.TempDir()
	pasarela, _ := dirLibre(t)
	sitio, _ := dirLibre(t)
	aAddr, aPort := dirLibre(t)
	bAddr, bPort := dirLibre(t)
	u := newUpdater(config{SrvDir: filepath.Join(dir, "srv"), SvDir: filepath.Join(dir, "sv"), Prefix: "/pfx", GatewayAddr: pasarela},
		slog.New(slog.DiscardHandler))
	u.claves = nil // lo que lleve este binario no cuenta: cada test pone las suyas
	u.waits = waits{app: time.Second, node: time.Second, gateway: time.Second,
		service: time.Second, steady: 5 * time.Second, poll: 10 * time.Millisecond}
	body := fmt.Sprintf(`{"apps":[{"name":"aa","port":%d},{"name":"bb","port":%d,"site":{"listen":%q}}],
		"services":["netwatch","gateway","tailscale_web","noexiste"]}`, aPort, bPort, sitio)
	for _, tag := range []string{"v1", "v2"} {
		escribe(t, u.path("releases", tag, "apps.json"), body)
	}
	for _, n := range []string{"aa", "bb"} {
		escribe(t, u.path("env", n+".env"), "DATABASE_URL=x\n") // ya aprovisionada
	}
	escribe(t, u.path("env", "gateway.env"), "GATEWAY_PASSWORD_HASH='$argon2id$x'\n")
	for _, n := range []string{"aa", "bb", "netwatch", "gateway", "tailscale_web"} {
		escribe(t, filepath.Join(dir, "sv", n, "supervise", "ok"), "")
	}
	m, err := u.manifest("v1")
	if err != nil {
		t.Fatal(err)
	}
	f := &runitFalso{t: t, u: u, tag: func() string { return "v1" }, marcha: map[string]*proceso{}, atiende: map[string]http.HandlerFunc{},
		secs: map[string]int{}, mal: map[string]bool{},
		binario: map[string]string{"netwatch": "netwatch", "tailscale_web": "tailscaled"},
		puertos: map[string][]string{"aa": {aAddr}, "bb": {bAddr}, gatewayService: {pasarela, sitio}}}
	u.exec, u.running = f.exec, f.running
	u.prueba = func(context.Context, string, string) ([]byte, error) { return nil, nil }
	t.Cleanup(func() {
		for _, n := range []string{"aa", "bb", gatewayService} {
			f.para(n)
		}
	})
	for _, n := range []string{"aa", "bb", "netwatch", gatewayService, "tailscale_web"} {
		f.arranca(n)
	}
	return u, f, m
}

func escribe(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// La pasarela se para antes de tocar las apps y vuelve al final.
func TestRestartOrder(t *testing.T) {
	u, f, m := servidorFalso(t)
	f.tag = func() string { return "v2" }
	if err := u.restartAndCheck(context.Background(), m, "v2", ""); err != nil {
		t.Fatal(err)
	}
	want := []string{"force-stop gateway", "force-restart aa bb", "restart netwatch tailscale_web", "start gateway"}
	if got := f.hechas(); !slices.Equal(got, want) {
		t.Fatalf("órdenes %q, quiero %q", got, want)
	}
}

// Un servicio que ya ejecuta el binario de la versión nueva no se reinicia (con
// tailscaled se cortaría a todo el mundo), pero se sigue comprobando.
func TestRestartKeepsSameBinary(t *testing.T) {
	const reinicio = "force-stop gateway|force-restart aa bb|%sstart gateway"
	for name, c := range map[string]struct {
		netwatch, tailscaled string // los de v2; los de v1 son «n1» y «t1»
		prepara              func(*updater, *runitFalso)
		quiere               string
		falla                string
	}{
		"los dos iguales":              {netwatch: "n1", tailscaled: "t1"},
		"cambia netwatch":              {netwatch: "n2", tailscaled: "t1", quiere: "restart netwatch|"},
		"cambia tailscaled":            {netwatch: "n1", tailscaled: "t2", quiere: "restart tailscale_web|"},
		"el nuevo es más largo":        {netwatch: "n1+", tailscaled: "t1", quiere: "restart netwatch|"},
		"cambian los dos":              {netwatch: "n2", tailscaled: "t2", quiere: "restart netwatch tailscale_web|"},
		"la versión nueva no trae uno": {netwatch: "n1", quiere: "restart tailscale_web|"},
		// Lo que cuenta es lo que está en marcha, no lo que traía v1.
		"uno se quedó en un binario anterior": {netwatch: "n1", tailscaled: "t1", quiere: "restart netwatch|",
			prepara: func(u *updater, f *runitFalso) { f.marcha["netwatch"].exe = []byte("n0") }},
		"su versión ya se ha borrado": {netwatch: "n1", tailscaled: "t1",
			prepara: func(u *updater, f *runitFalso) { os.RemoveAll(u.path("releases", "v1")) }},
		"uno estaba parado": {netwatch: "n1", tailscaled: "t1", quiere: "restart netwatch|",
			prepara: func(u *updater, f *runitFalso) { f.para("netwatch") }},
		"igual, pero no aguanta en marcha": {netwatch: "n1", tailscaled: "t1", falla: "servicio netwatch: no está en marcha",
			prepara: func(u *updater, f *runitFalso) { f.marcha["netwatch"].rota = true }},
	} {
		t.Run(name, func(t *testing.T) {
			u, f, m := servidorFalso(t)
			escribe(t, u.path("releases", "v1", "bin", "netwatch"), "n1")
			escribe(t, u.path("releases", "v1", "bin", "tailscaled"), "t1")
			for _, s := range []string{"netwatch", "tailscale_web"} {
				f.para(s)
				f.arranca(s)
			}
			escribe(t, u.path("releases", "v2", "bin", "netwatch"), c.netwatch)
			if c.tailscaled != "" {
				escribe(t, u.path("releases", "v2", "bin", "tailscaled"), c.tailscaled)
			}
			if c.prepara != nil {
				c.prepara(u, f)
			}
			f.tag = func() string { return "v2" }
			err := u.restartAndCheck(context.Background(), m, "v2", "")
			if c.falla == "" && err != nil || c.falla != "" && (err == nil || !strings.Contains(err.Error(), c.falla)) {
				t.Fatalf("%v, quiero %q", err, c.falla)
			}
			if got, want := strings.Join(f.hechas(), "|"), fmt.Sprintf(reinicio, c.quiere); got != want {
				t.Fatalf("órdenes %q, quiero %q", got, want)
			}
		})
	}
}

// El binario de un proceso se sigue pudiendo leer cuando su versión ya se ha
// borrado, que es lo que permite dejarlo en marcha.
func TestRunningBinaryAfterPrune(t *testing.T) {
	if os.Getenv("DUERME") != "" {
		time.Sleep(time.Minute)
		return
	}
	if runtime.GOOS != "linux" {
		t.Skip("necesita /proc")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "servicio")
	if err := os.WriteFile(bin, want, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.run=^TestRunningBinaryAfterPrune$")
	cmd.Env = append(os.Environ(), "DUERME=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	f, err := runningBinary(strconv.Itoa(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if f.ruta != bin || !sameContent(f, bytes.NewReader(want)) {
		t.Fatalf("binario %q, o con otro contenido", f.ruta)
	}
}

// Una petición que está pasando por la pasarela hasta una app cuando empieza el
// reinicio acaba entera.
func TestRestartDrainsBeforeApps(t *testing.T) {
	u, f, m := servidorFalso(t)
	dentro := make(chan struct{})
	f.para("aa")
	f.atiende["aa"] = func(w http.ResponseWriter, r *http.Request) {
		close(dentro)
		time.Sleep(300 * time.Millisecond)
		io.WriteString(w, "entera")
	}
	f.arranca("aa")
	f.para(gatewayService)
	f.atiende[gatewayService] = func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.Get("http://" + f.puertos["aa"][0] + "/")
		if err != nil {
			http.Error(w, "la app se ha cortado", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		io.Copy(w, resp.Body)
	}
	f.arranca(gatewayService)

	res := make(chan string, 1)
	go func() {
		resp, err := http.Get("http://" + u.cfg.GatewayAddr + "/larga")
		if err != nil {
			res <- err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		res <- string(b)
	}()
	select {
	case <-dentro:
	case got := <-res:
		t.Fatalf("la petición no llega a la app: %q", got)
	}
	f.tag = func() string { return "v2" }
	if err := u.restartAndCheck(context.Background(), m, "v2", ""); err != nil {
		t.Fatal(err)
	}
	if got := <-res; got != "entera" {
		t.Fatalf("la petición a medias se cortó: %q", got)
	}
}

// Falle lo que falle a mitad, la pasarela acaba en marcha.
func TestRestartNeverLeavesGatewayDown(t *testing.T) {
	for name, falla := range map[string]func(string, int) bool{
		"no se deja parar":     func(o string, _ int) bool { return o == "force-stop gateway" },
		"las apps fallan":      func(o string, _ int) bool { return strings.HasPrefix(o, "force-restart") },
		"los servicios fallan": func(o string, _ int) bool { return strings.HasPrefix(o, "restart") },
		"no arranca a la primera": func(o string, vez int) bool {
			return o == "start gateway" && vez < 3
		},
	} {
		t.Run(name, func(t *testing.T) {
			u, f, m := servidorFalso(t)
			f.falla = falla
			if _, err := u.restart(context.Background(), m, "v2", ""); err == nil && name != "no arranca a la primera" {
				t.Error("el fallo de sv no se devuelve")
			}
			if f.version(gatewayService) == "" {
				t.Fatalf("la pasarela se quedó parada: %q", f.hechas())
			}
		})
	}
	// Al updater le llega TERM a mitad (sv restart homeserver-updater).
	t.Run("cancelado", func(t *testing.T) {
		u, f, m := servidorFalso(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.falla = func(o string, _ int) bool {
			if o == "force-restart aa bb" {
				cancel()
			}
			return false
		}
		f.tag = func() string { return "v2" }
		if _, err := u.restart(ctx, m, "v2", ""); err != nil {
			t.Fatal(err)
		}
		if f.version(gatewayService) != "v2" || f.version("aa") != "v2" {
			t.Fatalf("reinicio a medias: %q", f.hechas())
		}
	})
}

// Matar una app que no se para (sv force-restart da error) no descarta la
// versión si luego responde.
func TestRestartKilledAppIsNotAFailure(t *testing.T) {
	u, f, m := servidorFalso(t)
	f.tag = func() string { return "v2" }
	u.exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		out, err := f.exec(ctx, name, args...)
		if args[0] == "force-restart" {
			return []byte("kill: run: aa: (pid 10) 7s, got TERM"), errors.New("exit status 1")
		}
		return out, err
	}
	if err := u.restartAndCheck(context.Background(), m, "v2", ""); err != nil {
		t.Fatal(err)
	}
}

func TestCheckAllGateway(t *testing.T) {
	for name, c := range map[string]struct {
		prepara func(*updater, *runitFalso)
		quiere  string // en el error; vacío: pasa
	}{
		"todo bien":      {func(*updater, *runitFalso) {}, ""},
		"pasarela caída": {func(u *updater, f *runitFalso) { f.para(gatewayService) }, "pasarela: "},
		"sin su puerto de la app": {func(u *updater, f *runitFalso) {
			f.para(gatewayService)
			f.puertos[gatewayService] = f.puertos[gatewayService][:1]
			f.arranca(gatewayService)
		}, "pasarela: "},
		"da la versión buena": {func(u *updater, f *runitFalso) {
			f.para(gatewayService)
			f.versionPasarela = func(tag string) string { return tag }
			f.arranca(gatewayService)
		}, ""},
		"da la versión vieja": {func(u *updater, f *runitFalso) {
			f.para(gatewayService)
			f.versionPasarela = func(string) string { return "v0" }
			f.arranca(gatewayService)
		}, `responde la versión "v0"`},
		"tarda en arrancar": {func(u *updater, f *runitFalso) {
			f.para(gatewayService)
			time.AfterFunc(100*time.Millisecond, func() { f.arranca(gatewayService) })
		}, ""},
		"servidor nuevo, sin contraseña": {func(u *updater, f *runitFalso) {
			f.para(gatewayService)
			f.puertos[gatewayService] = nil
			f.arranca(gatewayService)
			escribe(f.t, u.path("env", "gateway.env"), "GATEWAY_PASSWORD_HASH=\n")
		}, ""},
		"tailscale parado": {func(u *updater, f *runitFalso) { f.para("tailscale_web") }, "servicio tailscale_web: no está en marcha"},
		"netwatch arranca y muere": {func(u *updater, f *runitFalso) {
			f.para("netwatch")
			f.rota = func(s, _ string) bool { return s == "netwatch" }
			f.arranca("netwatch")
		}, "servicio netwatch: no está en marcha"},
		"netwatch desactivado a propósito": {func(u *updater, f *runitFalso) {
			f.para("netwatch")
			escribe(f.t, filepath.Join(u.cfg.SvDir, "netwatch", "down"), "")
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			u, f, m := servidorFalso(t)
			c.prepara(u, f)
			err := u.checkAll(context.Background(), m, "v1", seleccion{})
			if c.quiere == "" && err != nil || c.quiere != "" && (err == nil || !strings.Contains(err.Error(), c.quiere)) {
				t.Fatalf("%v, quiero %q", err, c.quiere)
			}
		})
	}
}

func TestSteady(t *testing.T) {
	for status, want := range map[string]bool{
		"run: /sv/netwatch: (pid 12) 7s; run: log: (pid 11) 900s\n":           true,
		"run: /sv/netwatch: (pid 12) 7s, normally down; run: log: (pid 1) 9s": true,
		"run: /sv/netwatch: (pid 12) 1s; run: log: (pid 11) 900s\n":           false,
		"run: /sv/netwatch: (pid 12) 900s, got TERM; run: log: (pid 11) 9s":   false,
		"run: /sv/netwatch: (pid 12) 900s, want down, got TERM":               false,
		"down: /sv/netwatch: 900s, normally up; run: log: (pid 11) 900s\n":    false,
		"finish: /sv/netwatch: (pid 12) 900s; run: log: (pid 11) 900s\n":      false,
		"fail: /sv/netwatch: runsv not running\n":                             false,
	} {
		if got := steady(status, 5*time.Second); got != want {
			t.Errorf("%q: %v", status, got)
		}
	}
}

// despliega ejecuta un ciclo entero del updater con v2 como última release.
func despliega(ctx context.Context, t *testing.T, u *updater, f *runitFalso) (reinicia bool, err error) {
	t.Helper()
	if err := os.Symlink("x", filepath.Join(t.TempDir(), "enlace")); err != nil {
		t.Skip("este sistema no deja crear enlaces simbólicos (Windows sin permisos):", err)
	}
	if _, err := u.ensureProxyKey(); err != nil {
		t.Fatal(err)
	}
	if err := u.switchTo("v1"); err != nil {
		t.Fatal(err)
	}
	f.tag = u.currentTag
	u.http.Transport = github(`{"tag_name":"v2"}`)
	return u.tick(ctx)
}

type github string

func (g github) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(g))), Request: r}, nil
}

func ultimoEvento(t *testing.T, u *updater) map[string]string {
	t.Helper()
	b, err := os.ReadFile(u.path("state", "deploys.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 1 {
		t.Fatalf("%d eventos, quiero uno:\n%s", len(lines), b)
	}
	var e map[string]string
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestDeployOK(t *testing.T) {
	u, f, _ := servidorFalso(t)
	restart, err := despliega(context.Background(), t, u, f)
	if err != nil {
		t.Fatal(err)
	}
	if e := ultimoEvento(t, u); e["event"] != "desplegada" || e["tag"] != "v2" || e["prev"] != "v1" {
		t.Fatalf("evento %v", e)
	}
	for _, n := range []string{"aa", "bb", gatewayService, "netwatch", "tailscale_web"} {
		if v := f.version(n); v != "v2" {
			t.Errorf("%s corre %q", n, v)
		}
	}
	// El propio updater sale después para que runit arranque el nuevo; aquí no
	// hay binario en la release y no tiene por qué.
	if restart {
		t.Error("pide reiniciarse sin updater nuevo")
	}
}

// Un TERM a mitad del reinicio no deja el despliegue a medias ni descarta una
// versión buena.
func TestDeployFinishesAfterTERM(t *testing.T) {
	u, f, _ := servidorFalso(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.falla = func(o string, _ int) bool {
		if o == "force-restart aa bb" {
			cancel()
		}
		return false
	}
	if _, err := despliega(ctx, t, u, f); err != nil {
		t.Fatal(err)
	}
	if e := ultimoEvento(t, u); e["event"] != "desplegada" || u.isBad("v2") || f.version(gatewayService) != "v2" {
		t.Fatalf("evento %v, v2 descartada %v, pasarela %q", e, u.isBad("v2"), f.version(gatewayService))
	}
}

// Una pasarela que no arranca descarta la versión y vuelve la anterior.
func TestDeployBrokenGatewayRollsBack(t *testing.T) {
	u, f, _ := servidorFalso(t)
	f.rota = func(s, tag string) bool { return s == gatewayService && tag == "v2" }
	_, err := despliega(context.Background(), t, u, f)
	if err == nil {
		t.Fatal("la versión con la pasarela rota se da por buena")
	}
	if u.currentTag() != "v1" || !u.isBad("v2") {
		t.Fatalf("current %s, v2 descartada %v", u.currentTag(), u.isBad("v2"))
	}
	for _, n := range []string{"aa", "bb", gatewayService} {
		if v := f.version(n); v != "v1" {
			t.Errorf("tras volver, %s corre %q", n, v)
		}
	}
	if _, err := getHealth(context.Background(), "http://"+u.cfg.GatewayAddr+"/healthz"); err != nil {
		t.Errorf("la pasarela no ha vuelto: %v", err)
	}
	e := ultimoEvento(t, u)
	if e["event"] != "descartada" || !strings.Contains(e["detail"], "sigue v1 y responde: pasarela: ") {
		t.Fatalf("evento %v", e)
	}
	// Y no se reintenta.
	f.olvida()
	if _, err := u.tick(context.Background()); err != nil || len(f.hechas()) != 0 {
		t.Fatalf("la vuelve a desplegar: %v %q", err, f.hechas())
	}
}

// Si tras volver tampoco responde, el rastro lo dice lo primero, y la pasarela
// de la versión anterior queda arrancada de todas formas.
func TestRollbackThatFailsIsReported(t *testing.T) {
	u, f, _ := servidorFalso(t)
	f.rota = func(s, tag string) bool { return s == "aa" }
	if _, err := despliega(context.Background(), t, u, f); err == nil {
		t.Fatal("sin error")
	}
	if e := ultimoEvento(t, u); e["event"] != "descartada" || !strings.HasPrefix(e["detail"], "ATENCIÓN: tras volver a v1 algo sigue sin responder: aa: ") {
		t.Fatalf("evento %v", e)
	}
	if v := f.version(gatewayService); v != "v1" {
		t.Fatalf("la pasarela corre %q", v)
	}
}

// La versión fallida cambia un puerto y añade una app: al volver, el script es
// el de la anterior y la app nueva se para.
func TestRollbackRestoresScripts(t *testing.T) {
	u, f, m := servidorFalso(t)
	addr, port := dirLibre(t)
	b, _ := os.ReadFile(u.path("releases", "v1", "apps.json"))
	v2 := strings.Replace(string(b), fmt.Sprintf(`"port":%d`, m.Apps[0].Port), fmt.Sprintf(`"port":%d`, port), 1)
	v2 = strings.Replace(v2, `"apps":[`, `"apps":[{"name":"cc","port":8999},`, 1)
	escribe(t, u.path("releases", "v2", "apps.json"), v2)
	escribe(t, u.path("env", "cc.env"), "DATABASE_URL=x\n")
	escribe(t, filepath.Join(u.cfg.SvDir, "cc", "supervise", "ok"), "")
	old := f.puertos["aa"]
	f.rota = func(s, tag string) bool {
		// aa escucha donde dice su script.
		run, _ := os.ReadFile(filepath.Join(u.cfg.SvDir, "aa", "run"))
		if f.puertos["aa"] = old; strings.Contains(string(run), addr) {
			f.puertos["aa"] = []string{addr}
		}
		return s == "cc"
	}
	if _, err := despliega(context.Background(), t, u, f); err == nil {
		t.Fatal("sin error")
	}
	if e := ultimoEvento(t, u); !strings.Contains(e["detail"], "sigue v1 y responde") {
		t.Fatalf("evento %v", e)
	}
	if f.version("cc") != "" {
		t.Error("la app de la versión descartada sigue en marcha")
	}
}

// Si el updater murió con la pasarela parada, el siguiente la arranca, aunque
// lo demás no se pueda reconciliar.
func TestReconcileStartsGateway(t *testing.T) {
	u, f, _ := servidorFalso(t)
	f.para(gatewayService)
	u.reconcile(context.Background()) // sin current: no hay nada más que hacer
	if f.version(gatewayService) == "" {
		t.Fatalf("la pasarela sigue parada: %q", f.hechas())
	}
	// Desactivada a propósito, no se toca.
	f.para(gatewayService)
	escribe(t, filepath.Join(u.cfg.SvDir, gatewayService, "down"), "")
	u.reconcile(context.Background())
	if f.version(gatewayService) != "" {
		t.Fatal("arranca una pasarela desactivada")
	}
}
