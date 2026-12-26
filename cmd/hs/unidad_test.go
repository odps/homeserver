package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/dbtest"
	"homeserver/platform/proxykey"
)

// alone son las apps que no van con las demás: libros abre ficheros de cualquiera, de
// hasta 250 MB, y asistente lanza programas y tiene conversaciones largas.
var alone = []string{"asistente", "libros"}

func TestChooseUnit(t *testing.T) {
	const dirs = "hs serve --env-dir=/srv/env --data-dir=/srv/data "
	for _, args := range []string{
		dirs + "--apps=hola:8101", dirs + "--apps=agenda:8105,cartera:8109",
		dirs + "--apps=agenda:8105,futura:8199", // de otra versión: se salta al servir
		dirs + "--apps=agenda:8105,cartera:8109 --arranca",
	} {
		if start, err := choose(strings.Fields(args)); err != nil || start == nil {
			t.Errorf("%s: %v", args, err)
		}
	}
	for args, want := range map[string]string{
		dirs:                                           "falta --apps",
		dirs + "--apps=agenda":                         `"agenda"`, // sin puerto
		dirs + "--apps=agenda:":                        "<puerto>",
		dirs + "--apps=:8105":                          "<puerto>",
		dirs + "--apps=agenda:0":                       "<puerto>",
		dirs + "--apps=agenda:65536":                   "<puerto>",
		dirs + "--apps=agenda:-1":                      "<puerto>",
		dirs + "--apps=agenda:8105,":                   `""`,
		dirs + "--apps=agenda:8105,agenda:8106":        "repetidos",
		dirs + "--apps=agenda:8105,cartera:8105":       "repetidos",
		dirs + "--apps=agenda:8105,cartera:08105":      "repetidos",
		dirs + "--apps=agenda:8105,futura:1 --arranca": "futura",
		dirs + "--apps=agenda:8105 otra":               `"otra"`,
		dirs + "--otra=1 --apps=agenda:8105":           "otra",
		"hs serve --env-dir=/e --apps=agenda:8105":     "--data-dir",
		"hs serve --data-dir=/d --apps=agenda:8105":    "--env-dir",
		"hs serve --apps=agenda:8105":                  "--env-dir",
		"hs serve --apps=agenda,cartera":               "--env-dir",
		"hs serve --apps=agenda --arranca":             "--env-dir",
	} {
		if start, err := choose(strings.Fields(args)); err == nil || start != nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, quiero %q", args, err, want)
		}
	}

	members, _, err := unit("agenda:8105,futura:8199", "/srv/env", "/srv/data")
	if err != nil || len(members) != 2 {
		t.Fatal(members, err)
	}
	if m := members[0]; m.New == nil || m.Name != "agenda" || m.Addr != "127.0.0.1:8105" || filepath.ToSlash(m.EnvFile) != "/srv/env/agenda.env" || filepath.ToSlash(m.DataDir) != "/srv/data/agenda" {
		t.Errorf("%+v", m)
	}
	if m := members[1]; m.New != nil || m.Name != "futura" {
		t.Errorf("%+v", m)
	}
}

// Lo que hace «updater comprobar» con la orden de la unidad: dice su versión y no toca
// nada, ni las carpetas, que aquí no existen.
func TestUnitSelfTest(t *testing.T) {
	bin := release(t, "v20260101.000000-abcdef0")
	run := func(list string) (string, int) {
		cmd := exec.Command(filepath.Join(bin, "hs"), "serve", "--env-dir=/no/existe", "--data-dir=/no/existe", "--apps="+list, autotest)
		cmd.Env = append(os.Environ(), "HS_TEST=hs", "DATABASE_URL=", proxykey.EnvFile+"=")
		out, _ := cmd.Output()
		return string(out), cmd.ProcessState.ExitCode()
	}
	var list []string
	for i, name := range slices.Sorted(maps.Keys(apps)) {
		list = append(list, fmt.Sprintf("%s:%d", name, 8101+i))
	}
	if out, code := run(strings.Join(list, ",")); code != 0 || out != "hs v20260101.000000-abcdef0\n" {
		t.Errorf("sale con %d: %q", code, out)
	}
	if out, code := run("agenda:8105,futura:8199"); code != 2 || out != "" {
		t.Errorf("con una app que no tiene sale con %d: %q", code, out)
	}
}

// withoutDNS es para el proceso de prueba que arranca apps enteras, con sus tareas: no
// encuentran ningún servidor de fuera.
func withoutDNS() {
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("sin DNS en los tests")
	}}
}

// byAddress cambia el nombre del servidor de la base por su dirección, para withoutDNS.
func byAddress(t *testing.T, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	ips, err := net.DefaultResolver.LookupHost(t.Context(), u.Hostname())
	if err != nil {
		t.Fatal(err)
	}
	u.Host = net.JoinHostPort(ips[0], u.Port())
	return u.String()
}

// La unidad de verdad, como la arranca runit: todas las apps que pueden ir juntas, a la
// vez y con sus tareas. Una no puede migrar, otra tiene el puerto ocupado, otra un
// fichero que no se lee y otra no la conoce este hs: las demás atienden, y esas vuelven
// solas al arreglarlo. En CI va con -race, que mira que no se pisen entre ellas.
func TestSuite(t *testing.T) {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(apps)) {
		if !slices.Contains(alone, name) {
			names = append(names, name)
		}
	}
	dsn := byAddress(t, dbtest.Database(t, names...))
	conn, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	exec1 := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	exec1("CREATE TABLE gastos.movements (estorba int)")

	const tag = "v20260101.000000-abcdef0"
	bin, dir := release(t, tag), t.TempDir()
	envDir, dataDir := filepath.Join(dir, "env"), filepath.Join(dir, "data")
	putEnv := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(envDir, name+".env"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	addr, list := map[string]string{}, []string{"futura:1"}
	for _, d := range []string{envDir, dataDir} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range names {
		addr[name] = freeAddr(t)
		_, port, _ := net.SplitHostPort(addr[name])
		list = append(list, name+":"+port)
		putEnv(name, "DATABASE_URL='"+dsn+"'\n")
		if err := os.Mkdir(filepath.Join(dataDir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	putEnv("papeles", `DATABASE_URL="`+dsn+`"`) // sh lo leería de otra forma
	busy, err := net.Listen("tcp", addr["casa"])
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	broken := []string{"casa", "gastos", "papeles"}

	keyFile, key := writeProxyKey(t)
	cmd := exec.Command(filepath.Join(bin, "hs"), "serve", "--env-dir="+envDir, "--data-dir="+dataDir, "--apps="+strings.Join(list, ","))
	cmd.Env = append(os.Environ(), "HS_TEST=unidad", "DATABASE_URL=postgres://otra@127.0.0.1:1/otra", "ADDR=127.0.0.1:1", "DATA_DIR="+filepath.Join(dir, "otra"),
		proxykey.EnvFile+"="+keyFile, "HS_DEV=")
	out, err := os.Create(filepath.Join(dir, "salida"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	log := func() string { b, _ := os.ReadFile(out.Name()); return string(b) }
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
		if t.Failed() {
			t.Logf("%s", log())
		}
	}()

	use := func(names []string) {
		t.Helper()
		var wg sync.WaitGroup
		for _, name := range names {
			wg.Go(func() {
				h := http.Header{"X-Auth-User": {"ana"}, "X-Auth-Role": {"usuario"}, proxykey.Header: {key}}
				for range 3 {
					if code, body := get(t, addr[name], h); code != http.StatusOK || !strings.Contains(strings.ToLower(body), "<title>") {
						t.Errorf("%s: %d %.200s", name, code, body)
					}
				}
				req, _ := http.NewRequest("POST", "http://"+addr[name]+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
				req.Header = h.Clone()
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Error(err)
					return
				}
				defer resp.Body.Close()
				if b, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"tools"`) {
					t.Errorf("%s, tools: %d %.200s", name, resp.StatusCode, b)
				}
			})
		}
		wg.Wait()
	}
	var sound []string
	for _, name := range names {
		if !slices.Contains(broken, name) {
			sound = append(sound, name)
		}
	}
	for _, name := range sound {
		if h := waitHealth(t, addr[name]); h["app"] != name || h["version"] != tag || h["db"] != "ok" {
			t.Errorf("/health de %s: %v", name, h)
		}
	}
	use(sound)
	for _, name := range broken {
		c := http.Client{Timeout: 500 * time.Millisecond}
		if resp, err := c.Get("http://" + addr[name] + "/health"); err == nil {
			t.Errorf("%s responde %d", name, resp.StatusCode)
			resp.Body.Close()
		}
	}

	exec1("DROP TABLE gastos.movements")
	busy.Close()
	putEnv("papeles", "DATABASE_URL='"+dsn+"'\n")
	for _, name := range broken {
		if h := waitHealth(t, addr[name]); h["app"] != name || h["version"] != tag {
			t.Errorf("/health de %s, ya arreglada: %v", name, h)
		}
	}
	use(names)

	if runtime.GOOS != "windows" { // no hay SIGTERM
		start := time.Now()
		cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Errorf("al parar: %v", err)
		}
		if d := time.Since(start); d > 7*time.Second {
			t.Errorf("ha tardado %v: runit la habría matado", d)
		} else {
			t.Logf("ha parado en %v", d)
		}
	}
	for line := range strings.Lines(log()) {
		if !strings.Contains(line, " app=") {
			t.Errorf("sin app=: %s", line)
		}
	}
	if strings.Contains(log(), dsn) {
		t.Error("el log lleva la dirección de la base")
	}
}

// Los servicios cuyo script es de bootstrap.sh llevan su límite puesto por hs, salvo que
// el entorno diga otro.
func TestMemoryLimits(t *testing.T) {
	for name := range memoryLimits {
		if services[name] == nil {
			t.Errorf("%s no es un servicio", name)
		}
	}
	var got int64
	services["servicio"], memoryLimits["servicio"] = func([]string) int { got = debug.SetMemoryLimit(-1); return 0 }, 64<<20
	defer func() { delete(services, "servicio"); delete(memoryLimits, "servicio") }()
	before := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(before)
	run := func(env string) int64 {
		t.Setenv("GOMEMLIMIT", env)
		start, err := choose([]string{"servicio"})
		if err != nil {
			t.Fatal(err)
		}
		start()
		return got
	}
	if v := run("32MiB"); v != before { // ya lo leyó el runtime al arrancar
		t.Errorf("cambia el que ya estaba: %d", v)
	}
	if v := run(""); v != 64<<20 {
		t.Errorf("límite %d", v)
	}
}
