package updater

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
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
// Ejecuta lo que dice el script que hay en el disco, una app o una unidad.
type runitFalso struct {
	t   *testing.T
	u   *updater
	tag func() string // versión a la que apunta current

	mu      sync.Mutex
	ordenes []string // «orden servicio…»
	marcha  map[string]*proceso
	quiere  map[string]byte // «u» o «d»: lo que se le ha pedido a runsv de cada servicio

	puertos map[string][]string // app o servicio → direcciones en las que escucha
	// rota dice si esa versión de la app no llega a escuchar: arranca y muere. rotaJunta,
	// si solo le pasa dentro de una unidad.
	rota, rotaJunta func(app, tag string) bool
	// sinUnidades dice si el hs de esa versión no entiende el script de una unidad.
	sinUnidades func(tag string) bool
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
	args []string
	rota bool
	hora time.Time // cuándo arrancó
	srvs []*http.Server
	ls   []net.Listener
	oye  map[string]bool // las apps que han conseguido su puerto
	pide []puerto        // los que faltan
}

// puerto es una dirección en la que tiene que escuchar una app.
type puerto struct{ app, dir string }

func nuevoRunit(t *testing.T, u *updater) *runitFalso {
	return &runitFalso{t: t, u: u, tag: func() string { return "v1" }, marcha: map[string]*proceso{}, quiere: map[string]byte{},
		atiende: map[string]http.HandlerFunc{}, secs: map[string]int{}, mal: map[string]bool{},
		binario: map[string]string{"netwatch": "netwatch", "tailscale_web": "tailscaled"}}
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
	// Como sv: la orden les llega a todos antes de esperar a ninguno.
	if orden != "start" && orden != "up" {
		for _, n := range names {
			f.para(n)
		}
	}
	for _, n := range names {
		switch orden {
		case "force-stop", "down":
			f.apunta(n, 'd')
		case "force-restart", "restart", "start", "up":
			f.arranca(n)
		default:
			f.t.Errorf("orden de sv inesperada: %s", linea)
		}
	}
	return nil, nil
}

// apunta escribe lo que runsv deja en supervise/status; quiere 0, lo que ya se quería.
func (f *runitFalso) apunta(name string, quiere byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apuntado(name, quiere)
}

func (f *runitFalso) apuntado(name string, quiere byte) {
	if quiere != 0 {
		f.quiere[name] = quiere
	}
	b := make([]byte, bytesEstado)
	b[byteQuiere] = f.quiere[name]
	if p := f.marcha[name]; p != nil {
		n, _ := strconv.Atoi(p.pid)
		binary.LittleEndian.PutUint32(b[bytePid:], uint32(n))
		binary.BigEndian.PutUint64(b, uint64(p.hora.Unix())+tai64)
		binary.BigEndian.PutUint32(b[byteNanos:], uint32(p.hora.Nanosecond()))
	}
	// Si el servicio no tiene carpeta, nada.
	os.WriteFile(filepath.Join(f.u.cfg.SvDir, name, "supervise", "status"), b, 0o600)
}

// para cierra el servicio. La pasarela espera a lo que tiene a medias; las apps
// lo cortan, que es lo peor que puede pasar.
func (f *runitFalso) para(name string) {
	f.mu.Lock()
	p := f.marcha[name]
	delete(f.marcha, name)
	f.apuntado(name, 0)
	f.mu.Unlock()
	if p == nil {
		return
	}
	p.cierra(name == gatewayService)
	f.reparte()
}

func (p *proceso) cierra(espera bool) {
	// Aquí, y no solo en Shutdown: si Serve aún no ha empezado, no lo cerraría.
	for _, l := range p.ls {
		l.Close()
	}
	for _, s := range p.srvs {
		if espera {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.Shutdown(ctx)
			cancel()
		}
		s.Close()
	}
}

func (f *runitFalso) arranca(name string) {
	defer f.reparte()
	f.mu.Lock()
	defer f.mu.Unlock()
	defer func() { f.apuntado(name, 'u') }()
	if f.marcha[name] != nil {
		return
	}
	if f.antes != nil {
		f.antes(name, f.tag())
	}
	f.pids++
	p := &proceso{tag: f.tag(), pid: fmt.Sprint(1000 + f.pids), oye: map[string]bool{}, hora: time.Now()}
	run := filepath.Join(f.u.cfg.SvDir, name, "run")
	p.args = []string{name}
	if b, err := os.ReadFile(run); err == nil {
		lineas := strings.Split(strings.TrimSpace(string(b)), "\n")
		p.args = strings.Fields(strings.TrimPrefix(lineas[len(lineas)-1], "exec "))
	}
	apps, bin := []string{name}, f.binario[name]
	if lista, ok := strings.CutPrefix(p.args[len(p.args)-1], "--apps="); ok {
		apps, bin = nil, hsBin
		for x := range strings.SplitSeq(lista, ",") {
			app, port, _ := strings.Cut(x, ":")
			if want := f.puertos[app]; len(want) > 0 && !strings.HasSuffix(want[0], ":"+port) {
				f.t.Errorf("%s va en el puerto %s, y es %s", app, port, want[0])
			}
			apps = append(apps, app)
		}
	}
	// Arranca después de que se escribiera lo que lee, diga lo que diga el reloj: el de una
	// máquina virtual, como la de Docker, se corrige hacia atrás de golpe.
	lee := []string{run, f.u.proxyKeyPath()}
	for _, a := range apps {
		lee = append(lee, f.u.path("env", a+".env"))
	}
	for _, l := range lee {
		if info, err := os.Stat(l); err == nil && info.ModTime().After(p.hora) {
			p.hora = info.ModTime()
		}
	}
	p.ruta = f.u.path("releases", p.tag, "bin", bin)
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
	f.marcha[name] = p
	junta := bin == hsBin && slices.Contains(p.args, "serve")
	if p.rota = !junta && f.rota != nil && f.rota(name, p.tag); p.rota {
		return
	}
	if p.rota = junta && f.sinUnidades != nil && f.sinUnidades(p.tag); p.rota {
		return
	}
	for _, a := range apps {
		if junta && (f.rota != nil && f.rota(a, p.tag) || f.rotaJunta != nil && f.rotaJunta(a, p.tag)) {
			continue
		}
		for _, dir := range f.puertos[a] {
			p.pide = append(p.pide, puerto{a, dir})
		}
	}
}

// reparte da a cada proceso los puertos que le faltan y ya están libres: el que no consigue
// el suyo lo intenta otra vez, dentro de la unidad o porque runit lo levanta de nuevo.
func (f *runitFalso) reparte() {
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
	for n := range f.marcha {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		p := f.marcha[n]
		p.pide = slices.DeleteFunc(p.pide, func(x puerto) bool {
			l, err := net.Listen("tcp", x.dir)
			if err != nil {
				return false
			}
			srv := &http.Server{Handler: f.web(p, x.app)}
			p.srvs, p.ls = append(p.srvs, srv), append(p.ls, l)
			p.oye[x.app] = true
			go srv.Serve(l)
			return true
		})
	}
}

// web es lo que contesta un proceso como app.
func (f *runitFalso) web(p *proceso, app string) http.Handler {
	mux := http.NewServeMux()
	salud := func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		mal := f.mal[app]
		f.mu.Unlock()
		if mal {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		if app != gatewayService {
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
	if h := f.atiende[app]; h != nil {
		mux.HandleFunc("/", h)
	}
	return mux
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

// cmdline hace de /proc/<pid>/cmdline.
func (f *runitFalso) cmdline(pid string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.marcha {
		if p.pid == pid {
			return p.args, nil
		}
	}
	return nil, os.ErrNotExist
}

// version es la release del proceso que atiende a una app o un servicio.
func (f *runitFalso) version(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.marcha {
		if p.oye[name] {
			return p.tag
		}
	}
	if p := f.marcha[name]; p != nil {
		return p.tag
	}
	return ""
}

// en dice en qué servicio atiende una app; "" si no la atiende nadie.
func (f *runitFalso) en(app string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for n, p := range f.marcha {
		if p.oye[app] {
			return n
		}
	}
	return ""
}

// corren son los servicios en marcha, por orden.
func (f *runitFalso) corren() (out []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for n := range f.marcha {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// apagon es quedarse sin luz y volver a encender: muere todo, y runit arranca lo que no
// tiene down. Quién llega antes a cada puerto no se sabe: alReves prueba el otro orden.
func (f *runitFalso) apagon(alReves bool) {
	f.mu.Lock()
	muertos := f.marcha
	f.marcha = map[string]*proceso{}
	f.mu.Unlock()
	for _, p := range muertos {
		p.cierra(false)
	}
	entries, err := os.ReadDir(f.u.cfg.SvDir)
	if err != nil {
		f.t.Fatal(err)
	}
	if alReves {
		slices.Reverse(entries)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, err := os.Stat(filepath.Join(f.u.cfg.SvDir, e.Name(), "down")); err == nil {
			f.apunta(e.Name(), 'd')
			continue
		}
		f.arranca(e.Name())
	}
}

// runsvdir pone supervisor a las carpetas nuevas, como el de verdad, hasta que acaba el test.
func (f *runitFalso) runsvdir() {
	fin, fuera := make(chan struct{}), make(chan struct{})
	f.t.Cleanup(func() { close(fin); <-fuera })
	go func() {
		defer close(fuera)
		for {
			entries, _ := os.ReadDir(f.u.cfg.SvDir)
			for _, e := range entries {
				dir := filepath.Join(f.u.cfg.SvDir, e.Name())
				if _, err := os.Stat(filepath.Join(dir, "supervise")); err == nil || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				// Lo que hay en ese momento es lo que ve runsv: sin log/run, se queda sin log.
				if _, err := os.Stat(filepath.Join(dir, "log", "run")); err != nil {
					f.t.Errorf("%s aparece a medias: %v", e.Name(), err)
				}
				os.Mkdir(filepath.Join(dir, "supervise"), 0o700)
				if _, err := os.Stat(filepath.Join(dir, "down")); err == nil {
					f.apunta(e.Name(), 'd')
				} else {
					f.arranca(e.Name())
				}
				os.WriteFile(filepath.Join(dir, "supervise", "ok"), nil, 0o600)
			}
			select {
			case <-fin:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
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
