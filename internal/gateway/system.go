package gateway

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"homeserver/platform/builds"
)

// Recogida de datos para el panel. Todo es de solo lectura salvo restart. Lo
// que tarda (termux-api) se guarda en caché un minuto.

type appStatus struct {
	Name    string
	Port    int
	OK      bool
	Version string // la que dice ella
	Error   string
	Hidden  bool     // vigilada, pero sin tarjeta en el panel
	Off     bool     // no responde porque la ha apagado una persona: no es un fallo
	Unit    string   // su unidad, si comparte proceso
	With    []string // las apps de ese proceso, contándola

	// Other es Version si no es la activa. No es un fallo: el updater solo reinicia
	// lo que cambia, y una app puede seguir meses en la release en que cambió.
	Other     string
	Unchanged bool // Other es anterior, y su código es el mismo que el de la activa

	Identidad *usoIdentidad // cómo le llega la identidad; nil si no lo dice (identidad.go)
}

// ttlEstados es lo que vale en el panel la última comprobación: cada sección se
// refresca por su lado, y con varias pestañas eran varias rondas a la vez.
const ttlEstados = 10 * time.Second

// estadosApps guarda la última comprobación de las apps y une las que coinciden.
type estadosApps struct {
	mu    sync.Mutex
	list  []appStatus
	when  time.Time
	curso *comprobacion
}

type comprobacion struct {
	hecha chan struct{}
	list  []appStatus // cuando hecha se cierra
}

// appStatuses dice cómo está cada app, con lo que se sepa de los últimos
// ttlEstados.
func (g *gateway) appStatuses(ctx context.Context) []appStatus {
	return g.appStatusesSince(ctx, ttlEstados)
}

// appStatusesSince admite una respuesta de hace menos de ttl (0: preguntar
// ahora). Si ya se está preguntando, espera a esa ronda.
func (g *gateway) appStatusesSince(ctx context.Context, ttl time.Duration) []appStatus {
	e := &g.estados
	e.mu.Lock()
	if e.list != nil && time.Since(e.when) < ttl {
		defer e.mu.Unlock()
		return slices.Clone(e.list)
	}
	c := e.curso
	if c == nil {
		c = &comprobacion{hecha: make(chan struct{})}
		e.curso = c
		go func() {
			// Aparte de la petición que la pide: si el cliente se va, la ronda
			// sirve a los demás y no da todas las apps por caídas.
			c.list = g.checkApps(context.WithoutCancel(ctx))
			e.mu.Lock()
			if e.curso == c { // si no, olvidar la dejó anticuada
				e.list, e.when, e.curso = c.list, time.Now(), nil
			}
			e.mu.Unlock()
			close(c.hecha)
		}()
	}
	e.mu.Unlock()
	select {
	case <-c.hecha:
		return slices.Clone(c.list)
	case <-ctx.Done():
		return nil
	}
}

// olvidar hace que se vuelva a preguntar, tras un cambio hecho desde el panel.
func (e *estadosApps) olvidar() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list, e.curso = nil, nil
}

func (g *gateway) checkApps(ctx context.Context) []appStatus {
	names := make([]string, 0, len(g.apps))
	for n := range g.apps {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]appStatus, len(names))
	donde := g.reparto()
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Go(func() {
			a := g.apps[n]
			st := appStatus{Name: n, Port: a.Port, Hidden: a.Hidden}
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://127.0.0.1:%d%s", a.Port, a.healthPath()), nil)
			g.firmar(req.Header, n, quien{})
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				st.Error = "no responde"
			} else {
				var h struct {
					Version, DB string
					Identidad   *usoIdentidad
				}
				json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&h)
				resp.Body.Close()
				st.Version, st.OK, st.Identidad = h.Version, resp.StatusCode == http.StatusOK, h.Identidad
				if !st.OK {
					st.Error = "base de datos: " + h.DB
				}
			}
			st.Off = !st.OK && g.apagada(n)
			st.Unit, st.With = g.proceso(donde, n)
			out[i] = st
		})
	}
	wg.Wait()
	g.compareVersions(out, g.currentTag())
	return out
}

// reTag es la forma del tag de una release. Empieza por la fecha y la hora: el orden
// alfabético es el de las versiones.
var reTag = regexpAlUsar(`^v[0-9]{8}\.[0-9]{6}-[0-9a-f]{7,40}$`)

// compareVersions rellena Other y Unchanged. tag es la versión activa.
func (g *gateway) compareVersions(apps []appStatus, tag string) {
	read := sync.OnceValue(func() *builds.Builds { return g.readBuilds(tag) })
	for i := range apps {
		a := &apps[i]
		a.Other, a.Unchanged = "", false
		if a.Version == tag {
			continue
		}
		a.Other = a.Version
		if reTag().MatchString(tag) && reTag().MatchString(a.Version) && a.Version < tag {
			a.Unchanged = builds.Same(g.readBuilds(a.Version), read(), a.Name)
		}
	}
}

// readBuilds da las huellas de una release; nil si no las tiene o ya no está.
func (g *gateway) readBuilds(tag string) *builds.Builds {
	b, err := builds.Read(filepath.Join(g.srvDir, "releases", tag))
	if err != nil {
		return nil
	}
	return b
}

// currentTag es la versión activa, a la que apunta current; vacía si no hay ninguna.
func (g *gateway) currentTag() string {
	target, err := os.Readlink(filepath.Join(g.srvDir, "current"))
	if err != nil {
		return ""
	}
	return filepath.Base(target)
}

type serviceStatus struct {
	Name    string // el del servicio o, si es de una unidad, el de la unidad
	Service string // el del servicio, que es lo que se reinicia
	Up      bool
	State   string // run, down, finish
	Uptime  string
	Apps    []string // las que corren dentro, si es de una unidad
	Off     bool     // la ha apagado una persona
	Memory  string   // lo que ocupan sus procesos (memoria.go); vacío, no se sabe
}

var svLine = regexp.MustCompile(`^(\w+): ([^:]+): (?:\(pid (\d+)\) )?(\d+)s`)

// services lee el estado de todos los servicios runit con un solo «sv status». Los de
// las apps que van en una unidad no salen: están parados porque corren en ella.
func (g *gateway) services(ctx context.Context) []serviceStatus {
	entries, _ := os.ReadDir(g.svDir)
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") { // lo que empieza por punto no lo mira runit
			dirs = append(dirs, filepath.Join(g.svDir, e.Name()))
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	// Sale con error si hay alguno parado.
	out, _ := g.runSV(ctx, append([]string{"status"}, dirs...)...)
	var list []serviceStatus
	donde, procs := g.reparto(), procesos(g.procDir())
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		m := svLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name := filepath.Base(m[2])
		pid, _ := strconv.Atoi(m[3])
		secs, _ := strconv.Atoi(m[4])
		s := serviceStatus{Name: name, Service: name, Up: m[1] == "run", State: m[1], Uptime: humanDuration(time.Duration(secs) * time.Second),
			Off: g.apagada(name)}
		if !s.Up && slices.Contains(g.retiradas, name) {
			continue // lo suyo es estar parado; si corriera, sí se dice
		}
		if unidad, apps := g.proceso(donde, name); unidad != "" {
			if donde[name] != name {
				continue
			}
			s.Name, s.Apps = unidad, apps
		}
		if kb := memoriaDe(g.procDir(), procs, pid); kb > 0 {
			s.Memory = fmt.Sprintf("%d MB", (kb+512)/1024)
		}
		list = append(list, s)
	}
	return list
}

func (g *gateway) procDir() string { return cmp.Or(g.proc, "/proc") }

type phoneStatus struct {
	HasBattery    bool // termux-api respondió
	HasWifi       bool
	BatteryPct    int
	BatteryTemp   float64
	BatteryStatus string
	Plugged       bool
	CPUTemp       float64
	MemUsedPct    int
	MemAvailMB    int
	DiskUsedPct   int
	DiskFreeGB    float64
	WifiRSSI      int
	WifiMHz       int
	WifiMbps      int
	WifiIP        string
	Updated       time.Time
}

type cached[T any] struct {
	mu   sync.Mutex
	val  T
	when time.Time
}

func (c *cached[T]) get(ttl time.Duration, fill func() T) T {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.when) > ttl {
		c.val, c.when = fill(), time.Now()
	}
	return c.val
}

func (g *gateway) phone(ctx context.Context) phoneStatus {
	slow := g.slowPhone.get(time.Minute, func() phoneStatus {
		var p phoneStatus
		var bat struct {
			Percentage  int     `json:"percentage"`
			Temperature float64 `json:"temperature"`
			Status      string  `json:"status"`
			Plugged     string  `json:"plugged"`
		}
		if runJSON(ctx, &bat, "termux-battery-status") == nil {
			p.HasBattery = true
			p.BatteryPct, p.BatteryTemp, p.BatteryStatus = bat.Percentage, bat.Temperature, batteryStatus(bat.Status)
			p.Plugged = bat.Plugged != "" && bat.Plugged != "UNPLUGGED"
		}
		var wifi struct {
			RSSI      int    `json:"rssi"`
			Frequency int    `json:"frequency_mhz"`
			Link      int    `json:"link_speed_mbps"`
			IP        string `json:"ip"`
		}
		if runJSON(ctx, &wifi, "termux-wifi-connectioninfo") == nil {
			p.HasWifi = wifi.IP != ""
			p.WifiRSSI, p.WifiMHz, p.WifiMbps, p.WifiIP = wifi.RSSI, wifi.Frequency, wifi.Link, wifi.IP
		}
		return p
	})
	p := slow
	p.CPUTemp = maxCPUTemp()
	if total, avail := meminfo(); total > 0 {
		p.MemUsedPct = int(100 - avail*100/total)
		p.MemAvailMB = int(avail / 1024)
	}
	p.DiskUsedPct, p.DiskFreeGB = diskUsage(g.srvDir)
	p.Updated = time.Now()
	return p
}

func runJSON(ctx context.Context, v any, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name).Output()
	if err != nil {
		return err
	}
	return json.Unmarshal(out, v)
}

func batteryStatus(s string) string {
	switch s {
	case "CHARGING":
		return "cargando"
	case "DISCHARGING":
		return "descargando"
	case "FULL":
		return "llena"
	case "NOT_CHARGING":
		return "sin cargar (límite)"
	}
	return strings.ToLower(s)
}

func maxCPUTemp() float64 {
	zones, _ := filepath.Glob("/sys/class/thermal/thermal_zone*")
	best := 0.0
	for _, z := range zones {
		t, err := os.ReadFile(filepath.Join(z, "type"))
		if err != nil || !strings.HasPrefix(string(t), "cpu") {
			continue
		}
		v, err := os.ReadFile(filepath.Join(z, "temp"))
		if err != nil {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSpace(string(v))); err == nil && float64(n)/1000 > best {
			best = float64(n) / 1000
		}
	}
	return best
}

func meminfo() (totalKB, availKB uint64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			totalKB = v
		case "MemAvailable:":
			availKB = v
		}
	}
	return
}

type netEvent struct {
	Time   time.Time      `json:"time"`
	Event  string         `json:"event"`
	Detail map[string]any `json:"detail"`
}

type deployEvent struct {
	Time   time.Time `json:"time"`
	Event  string    `json:"event"`
	Tag    string    `json:"tag"`
	Prev   string    `json:"prev,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

type fileInfo struct {
	Name string
	Size string
	Time time.Time
}

type deployStatus struct {
	Current  string
	Releases []string
	Bad      []string
	Backups  []fileInfo
	Events   []deployEvent
	Problem  string // el updater no funciona (updater.go)
}

func (g *gateway) deploys() deployStatus {
	d := deployStatus{Current: g.currentTag()}
	entries, _ := os.ReadDir(filepath.Join(g.srvDir, "releases"))
	for _, e := range entries {
		if e.IsDir() && !strings.HasSuffix(e.Name(), ".tmp") {
			d.Releases = append(d.Releases, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(d.Releases)))
	if b, err := os.ReadFile(filepath.Join(g.srvDir, "state", "bad")); err == nil {
		d.Bad = strings.Fields(string(b))
	}
	dumps, _ := filepath.Glob(filepath.Join(g.srvDir, "backups", "*.dump"))
	cifrados, _ := filepath.Glob(filepath.Join(g.srvDir, "backups", "*.dump.age"))
	dumps = append(dumps, cifrados...)
	sort.Sort(sort.Reverse(sort.StringSlice(dumps)))
	for _, p := range dumps {
		if st, err := os.Stat(p); err == nil {
			d.Backups = append(d.Backups, fileInfo{Name: filepath.Base(p), Size: humanBytes(st.Size()), Time: st.ModTime()})
		}
	}
	d.Events = tailJSONL[deployEvent](g.deploysPath(), 10)
	d.Problem = g.updaterProblem(g.clock())
	return d
}

func (g *gateway) netEvents() []netEvent { return tailJSONL[netEvent](g.netwatchPath(), 5) }

// Los historiales del updater y de netwatch. Al pasar de 64 KB los rotan ellos a
// .1, como la auditoría.
func (g *gateway) deploysPath() string { return filepath.Join(g.srvDir, "state", "deploys.jsonl") }

func (g *gateway) netwatchPath() string { return filepath.Join(g.srvDir, "state", "netwatch.jsonl") }

func humanDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d d", int(d.Hours()/24))
}

func humanBytes(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}
