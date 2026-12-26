package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/dbtest"
	"homeserver/platform/proxykey"
	"homeserver/platform/seal"
)

// El binario de este test lleva lo mismo que hs: en otro proceso hace de hs, o cuenta
// cómo ha quedado tras inicializarse (init_test.go).
func TestMain(m *testing.M) {
	switch os.Getenv("HS_TEST") {
	case "hs":
		main()
	case "unidad":
		withoutDNS()
		main()
	case "init":
		reportInit()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestChoose(t *testing.T) {
	var got []string
	services["servicio"] = func(args []string) int { got = args; return 7 }
	defer delete(services, "servicio")

	for _, args := range []string{"hola", "/srv/current/bin/gastos", "hola.exe", "gastos lo que sea", "hs serve --apps=hola", "hs serve --apps gastos"} {
		if start, err := choose(strings.Fields(args)); err != nil || start == nil {
			t.Errorf("%s: %v", args, err)
		}
	}
	for _, args := range []string{"/srv/current/bin/servicio volver -x", "hs servicio volver -x"} {
		start, err := choose(strings.Fields(args))
		if err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		if code := start(); code != 7 || strings.Join(got, " ") != "volver -x" {
			t.Errorf("%s: %d %q", args, code, got)
		}
	}
	for args, want := range map[string]string{
		"":                               "sin nombre",
		"hs":                             "falta",
		"/x/nadie":                       `"nadie"`,
		"hs nadie":                       `"nadie"`,
		"hs hola":                        `"hola"`, // las apps, con serve
		"hs serve":                       "falta --apps",
		"hs serve --apps=":               "falta --apps",
		"hs serve --apps=nadie":          `"nadie"`,
		"hs serve --apps=servicio":       `"servicio"`,
		"hs serve --apps=hola,gastos":    "--env-dir",
		"hs serve --apps=hola otra":      `"otra"`,
		"hs serve --otra=hola":           "otra",
		"hs --apps=hola":                 "apps",
		"HS serve --apps=hola":           `"HS"`,
		"hs.exe.exe serve --apps=gastos": "hs.exe",
	} {
		if start, err := choose(strings.Fields(args)); err == nil || start != nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, quiero %q", args, err, want)
		}
	}
}

// El nombre es el mismo en todas partes, y toda app que ya es un paquete está aquí.
func TestRegistry(t *testing.T) {
	for name, spec := range apps {
		a := spec()
		if a.Name != name || a.Title == "" || a.Setup == nil {
			t.Errorf("%s: Spec %q, título %q, Setup %v", name, a.Name, a.Title, a.Setup != nil)
		}
		if a.Keys != nil && a.Keys.Dir != "" {
			t.Errorf("%s: Keys.Dir va vacío: es DATA_DIR", name)
		}
		if m, _ := a.Migrations.ReadDir("migrations"); len(m) == 0 {
			t.Errorf("%s: sin migraciones", name)
		}
		if services[name] != nil || name == self || name == "serve" {
			t.Errorf("%s ya es otra cosa", name)
		}
	}
	dirs, err := filepath.Glob("../../apps/*/app.go")
	if err != nil || len(dirs) == 0 {
		t.Fatal(dirs, err)
	}
	for _, f := range dirs {
		if name := filepath.Base(filepath.Dir(f)); apps[name] == nil {
			t.Errorf("falta %s en apps.go", name)
		}
	}
}

// release deja el binario de este test como en el móvil: <tag>/bin/hs, con VERSION.
func release(t *testing.T, tag string, names ...string) (bin string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "releases", tag)
	bin = filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(me)
	if err != nil {
		t.Fatal(err)
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, "hs"+ext), b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte(tag+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		link := filepath.Join(bin, name+ext)
		if os.Symlink("hs"+ext, link) == nil {
			continue
		}
		if err := os.WriteFile(link, b, 0o755); err != nil { // un Windows que no deja crear enlaces
			t.Fatal(err)
		}
	}
	return bin
}

// Un nombre que no conoce no arranca nada: runit lo reintenta y /health no responde.
func TestUnknownNameExits(t *testing.T) {
	bin := release(t, "v1", "nadie")
	cmd := exec.Command(filepath.Join(bin, "nadie"))
	cmd.Env = append(os.Environ(), "HS_TEST=hs")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.Run()
	if code := cmd.ProcessState.ExitCode(); code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), `"nadie"`) || !strings.Contains(stderr.String(), "gastos, ") {
		t.Fatalf("sale con %d: %s%s", code, &stdout, &stderr)
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// waitHealth espera a que la app responda bien y da lo que dice.
func waitHealth(t *testing.T, addr string) map[string]string {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		resp, err := http.Get("http://" + addr + "/health")
		if err == nil {
			var h map[string]string
			err = json.NewDecoder(resp.Body).Decode(&h)
			resp.Body.Close()
			if err == nil && resp.StatusCode == http.StatusOK {
				return h
			}
		}
		if time.Now().After(end) {
			t.Fatalf("%s no responde: %v", addr, err)
		}
	}
}

func get(t *testing.T, addr string, header http.Header) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", "http://"+addr+"/", nil)
	req.Header = header
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func writeProxyKey(t *testing.T) (path, key string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), proxykey.File)
	if _, err := proxykey.Ensure(path); err != nil {
		t.Fatal(err)
	}
	key, err := proxykey.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, key
}

// Como en el móvil: el enlace bin/gastos, con las variables de su script de arranque.
// El updater da por buena la versión si /health responde con el tag.
func TestAppProcess(t *testing.T) {
	dsn := dbtest.Database(t, "gastos")
	const tag = "v20260101.000000-abcdef0"
	bin, addr, data := release(t, tag, "gastos"), freeAddr(t), filepath.Join(t.TempDir(), "gastos")
	keyFile, _ := writeProxyKey(t)
	cmd := exec.Command(filepath.Join(bin, "gastos"))
	cmd.Env = append(os.Environ(), "HS_TEST=hs", "DATABASE_URL="+dsn, "ADDR="+addr, "DATA_DIR="+data, proxykey.EnvFile+"="+keyFile, "HS_DEV=")
	out, err := os.Create(filepath.Join(t.TempDir(), "salida"))
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
		out.Close()
		if t.Failed() {
			b, _ := os.ReadFile(out.Name())
			t.Logf("%s", b)
		}
	}()
	if h := waitHealth(t, addr); h["app"] != "gastos" || h["version"] != tag || h["db"] != "ok" {
		t.Errorf("/health: %v", h)
	}
	if _, err := os.Stat(filepath.Join(data, seal.KeyFile)); err != nil {
		t.Errorf("la clave no está en DATA_DIR: %v", err)
	}
	if runtime.GOOS == "windows" {
		return // no hay SIGTERM
	}
	cmd.Process.Signal(os.Interrupt)
	if err := cmd.Wait(); err != nil {
		t.Errorf("al parar: %v", err)
	}
}

// Dos apps en el mismo proceso, cada una con su configuración y hasta con su clave de la
// pasarela. Todas juntas, y como las arranca runit, en TestSuite.
func TestTwoAppsInOneProcess(t *testing.T) {
	dsn := dbtest.Database(t, "hola", "gastos")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type running struct {
		addr, dir, key string
		done           chan error
	}
	all := map[string]running{}
	for _, name := range []string{"hola", "gastos"} {
		keyFile, key := writeProxyKey(t)
		r := running{addr: freeAddr(t), dir: filepath.Join(t.TempDir(), name), key: key, done: make(chan error, 1)}
		conf := map[string]string{"DATABASE_URL": dsn, "ADDR": r.addr, "DATA_DIR": r.dir, proxykey.EnvFile: keyFile}
		go func() {
			r.done <- app.Serve(ctx, apps[name](), func(k string) string { return conf[k] }, slog.New(slog.DiscardHandler))
		}()
		all[name] = r
	}
	identity := func(key string) http.Header {
		return http.Header{"X-Auth-User": {"ana"}, "X-Auth-Role": {"usuario"}, proxykey.Header: {key}}
	}
	for name, r := range all {
		if h := waitHealth(t, r.addr); h["app"] != name {
			t.Errorf("%s: %v", name, h)
		}
		if code, body := get(t, r.addr, identity(r.key)); code != http.StatusOK || !strings.Contains(strings.ToLower(body), "<title>") {
			t.Errorf("%s: %d %s", name, code, body)
		}
		for other, o := range all { // la clave de una no vale en la otra
			if other != name {
				if code, _ := get(t, r.addr, identity(o.key)); code == http.StatusOK {
					t.Errorf("%s admite la clave de %s", name, other)
				}
			}
		}
		_, err := os.Stat(filepath.Join(r.dir, seal.KeyFile))
		if sealed := apps[name]().Keys != nil; sealed != (err == nil) {
			t.Errorf("%s: clave en su DATA_DIR: %v", name, err)
		}
	}
	cancel()
	for name, r := range all {
		select {
		case err := <-r.done:
			if err != nil {
				t.Errorf("%s, al parar: %v", name, err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s no para", name)
		}
	}
}
