package updater

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"homeserver/platform/proxykey"
)

// La clave de la pasarela se crea una vez, en env/ y con 0600, y no se pisa.
func TestEnsureProxyKey(t *testing.T) {
	dir := t.TempDir()
	u := newUpdater(config{SrvDir: dir, Prefix: "/pfx"}, slog.New(slog.DiscardHandler))
	if u.proxyKeyPath() != filepath.Join(dir, "env", "proxy.key") {
		t.Fatalf("ruta %s", u.proxyKeyPath())
	}
	created, err := u.ensureProxyKey()
	if err != nil || !created {
		t.Fatalf("crear: %v %v", created, err)
	}
	key, err := proxykey.Load(u.proxyKeyPath())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(u.proxyKeyPath()); fi.Mode().Perm() != 0o600 {
			t.Fatalf("permisos %v", fi.Mode().Perm())
		}
	}
	created, err = u.ensureProxyKey()
	again, _ := proxykey.Load(u.proxyKeyPath())
	if err != nil || created || again != key {
		t.Fatalf("segunda vez: creada %v, misma %v, %v", created, again == key, err)
	}
}

// Las apps de Go reciben la ruta del fichero (nunca la clave) en su script.
func TestGoServiceProxyKeyFile(t *testing.T) {
	dir := t.TempDir()
	u := newUpdater(config{SrvDir: dir, SvDir: filepath.Join(dir, "sv"), Prefix: "/pfx"}, slog.New(slog.DiscardHandler))
	if _, err := u.ensureProxyKey(); err != nil {
		t.Fatal(err)
	}
	key, _ := proxykey.Load(u.proxyKeyPath())
	if _, err := u.writeService(appSpec{Name: "hola", Port: 8101}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "sv", "hola", "run"))
	run := string(b)
	want := `export HS_PROXY_KEY_FILE="` + u.proxyKeyPath() + `"`
	if !strings.Contains(run, want) || strings.Contains(run, key) {
		t.Fatalf("script sin la ruta o con la clave:\n%s", run)
	}
	if strings.Index(run, want) > strings.Index(run, "exec "+u.path("current")) {
		t.Fatal("la variable va después de exec")
	}
}

// Dossier recibe la clave en DOSSIER_PROXY_SECRET, leída sin ejecutarla.
func TestNodeServiceProxySecret(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("sin sh con rutas de Unix")
	}
	dir := t.TempDir()
	u := newUpdater(config{SrvDir: dir, Prefix: "/pfx"}, slog.New(slog.DiscardHandler))
	os.WriteFile(u.path("env", "dossier.env"), []byte("DATABASE_URL=x\n"), 0o600)
	app := appSpec{Name: "dossier", Port: 8116, Kind: kindNode, Main: "dossier/start.mjs"}
	show := func() string {
		t.Helper()
		run := u.nodeService(app, sh)
		run = run[:strings.LastIndex(run, "exec ")] + `printf '%s|%s' "${DOSSIER_PROXY_SECRET-sin}" "${v-}"`
		cmd := exec.Command(sh, "-c", run)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}

	// Sin fichero: sin variable y sin errores en el log.
	if got := show(); got != "sin|" {
		t.Fatalf("sin fichero: %q", got)
	}
	// Un contenido con órdenes de shell llega tal cual y no se ejecuta.
	evil := "a$(touch PWNED)`touch PWNED2`\"b'c;touch PWNED3"
	os.WriteFile(u.proxyKeyPath(), []byte(evil+"\nsegunda línea\n"), 0o600)
	if got := show(); got != evil+"|" {
		t.Fatalf("variable: %q", got)
	}
	for _, f := range []string{"PWNED", "PWNED2", "PWNED3"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Fatal("se ejecutó el contenido de la clave")
		}
	}
	// La clave de verdad.
	if _, err := proxykey.Ensure(u.proxyKeyPath() + ".nueva"); err != nil {
		t.Fatal(err)
	}
	os.Rename(u.proxyKeyPath()+".nueva", u.proxyKeyPath())
	key, _ := proxykey.Load(u.proxyKeyPath())
	if got := show(); got != key+"|" {
		t.Fatal("no llega la clave")
	}
	if strings.Contains(u.nodeService(app, sh), key) {
		t.Fatal("la clave está escrita en el script")
	}
}
