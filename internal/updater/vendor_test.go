package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// tgz hace un .tar.gz con estos ficheros.
// tgz hace un paquete. Lo que empieza por «-> » es un enlace.
func tgz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if to, ok := strings.CutPrefix(body, "-> "); ok {
			tw.WriteHeader(&tar.Header{Name: name, Linkname: to, Typeflag: tar.TypeSymlink})
			continue
		}
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestVendorAndNodeService(t *testing.T) {
	if err := os.Symlink("x", filepath.Join(t.TempDir(), "enlace")); err != nil {
		t.Skip("este sistema no deja crear enlaces simbólicos (Windows sin permisos):", err)
	}
	pkg := tgz(t, map[string]string{"dossier/start.mjs": "console.log(1)", "dossier/server.js": "x"})
	sum := sha256.Sum256(pkg)
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/odps/dossier/releases/download/xperia-v1.0.0.1/dossier-termux.tar.gz" {
			http.NotFound(w, r)
			return
		}
		hits++
		w.Write(pkg)
	}))
	defer srv.Close()
	old := vendorBase
	vendorBase = srv.URL
	defer func() { vendorBase = old }()

	dir := t.TempDir()
	u := newUpdater(config{SrvDir: filepath.Join(dir, "srv"), SvDir: filepath.Join(dir, "sv"), Prefix: "/pfx"}, slog.New(slog.DiscardHandler))
	app := appSpec{Name: "dossier", Port: 8116, Kind: kindNode, Main: "dossier/start.mjs",
		Vendor: &vendorSpec{Repo: "odps/dossier", Tag: "xperia-v1.0.0.1", Asset: "dossier-termux.tar.gz", SHA256: hex.EncodeToString(sum[:]), Dir: "dossier"},
		Env:    map[string]string{"DOSSIER_DATA_DIR": "${DATA_DIR}", "DOSSIER_CHROMIUM_PATH": "${PREFIX}/bin/chromium-browser"}}
	m := manifest{Apps: []appSpec{app}}
	for _, tag := range []string{"v1", "v2"} {
		os.MkdirAll(u.path("releases", tag), 0o755)
		if err := u.ensureVendors(context.Background(), m, tag); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(u.path("releases", tag, "dossier", "start.mjs"))
		if err != nil || string(b) != "console.log(1)" {
			t.Fatalf("%s: enlace al paquete: %q %v", tag, b, err)
		}
	}
	if hits != 1 {
		t.Fatalf("descargado %d veces, una por versión", hits)
	}

	// Un paquete que no cuadra con su SHA-256 no se instala.
	bad := *app.Vendor
	bad.Tag, bad.SHA256 = "xperia-v1.0.0.1", strings.Repeat("0", 64)
	if err := u.fetchVendor(context.Background(), &bad, filepath.Join(dir, "otro")); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("checksum: %v", err)
	}

	// El servicio: variables de apps.json, luego env/<app>.env, y node.
	run := u.nodeService(app, "/pfx/bin/sh")
	for _, want := range []string{
		`export PORT="8116" HOSTNAME="127.0.0.1"`,
		`export DOSSIER_CHROMIUM_PATH="${PREFIX}/bin/chromium-browser"`,
		`export DOSSIER_DATA_DIR="${DATA_DIR}"`,
		". " + u.path("env", "dossier.env"),
		"exec " + filepath.Join("/pfx", "bin", "node") + " " + u.path("current", "dossier/start.mjs"),
	} {
		if !strings.Contains(run, want) {
			t.Errorf("falta %q en:\n%s", want, run)
		}
	}
	if strings.Index(run, "DOSSIER_DATA_DIR") > strings.Index(run, "set -a") {
		t.Error("env/<app>.env debe ir después, para mandar")
	}

	// Las versiones que ya no usa ninguna release se borran.
	os.MkdirAll(u.path("vendor", "dossier", "xperia-v0.9"), 0o700)
	os.WriteFile(u.path("releases", "v1", "apps.json"), []byte(`{"apps":[{"name":"dossier","port":8116,"kind":"node","main":"dossier/start.mjs",
		"vendor":{"repo":"odps/dossier","tag":"xperia-v1.0.0.1","asset":"dossier-termux.tar.gz","sha256":"`+hex.EncodeToString(sum[:])+`","dir":"dossier"}}]}`), 0o600)
	u.pruneVendors()
	if _, err := os.Stat(u.path("vendor", "dossier", "xperia-v0.9")); err == nil {
		t.Error("no borra la versión vieja")
	}
	if _, err := os.Stat(u.path("vendor", "dossier", "xperia-v1.0.0.1")); err != nil {
		t.Error("borra la versión en uso")
	}
}

func TestManifestValidation(t *testing.T) {
	dir := t.TempDir()
	u := newUpdater(config{SrvDir: dir}, slog.New(slog.DiscardHandler))
	sha := strings.Repeat("a", 64)
	for name, body := range map[string]string{
		"sin paquete":        `{"apps":[{"name":"x","port":8200,"kind":"node","main":"x/start.mjs"}]}`,
		"tipo raro":          `{"apps":[{"name":"x","port":8200,"kind":"python"}]}`,
		"repo raro":          `{"apps":[{"name":"x","port":8200,"kind":"node","main":"x/s.mjs","vendor":{"repo":"../x","tag":"t","asset":"a.tgz","sha256":"` + sha + `","dir":"x"}}]}`,
		"main fuera":         `{"apps":[{"name":"x","port":8200,"kind":"node","main":"../../bin/sh","vendor":{"repo":"o/x","tag":"t","asset":"a.tgz","sha256":"` + sha + `","dir":"x"}}]}`,
		"variable con shell": `{"apps":[{"name":"x","port":8200,"kind":"node","main":"x/s.mjs","env":{"A":"$(rm -rf /)"},"vendor":{"repo":"o/x","tag":"t","asset":"a.tgz","sha256":"` + sha + `","dir":"x"}}]}`,
		"hidden no booleano": `{"apps":[{"name":"x","port":8200,"hidden":"sí"}]}`,
		"sitio fuera":        `{"apps":[{"name":"x","port":8200,"site":{"listen":"0.0.0.0:8099"}}]}`,
		"extensión rara":     `{"apps":[{"name":"x","port":8200,"extensions":["citext; DROP"]}]}`,
	} {
		os.MkdirAll(filepath.Join(dir, "releases", "t"), 0o755)
		os.WriteFile(filepath.Join(dir, "releases", "t", "apps.json"), []byte(body), 0o600)
		if _, err := u.manifest("t"); err == nil {
			t.Errorf("%s: aceptado", name)
		}
	}
	os.WriteFile(filepath.Join(dir, "releases", "t", "apps.json"), []byte(`{"apps":[{"name":"x","port":8200,"kind":"node","main":"x/start.mjs","extensions":["citext"],
		"env":{"X_PATH":"${PREFIX}/bin/chromium-browser","X_ARGS":"--no-sandbox"},"vendor":{"repo":"odps/x","tag":"xperia-v1.0","asset":"x.tar.gz","sha256":"`+sha+`","dir":"x"}}]}`), 0o600)
	if _, err := u.manifest("t"); err != nil {
		t.Fatalf("válido: %v", err)
	}
}

// El apps.json del repositorio pasa la validación del updater.
func TestRepoManifest(t *testing.T) {
	dir := t.TempDir()
	b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "apps.json"))
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(dir, "releases", "t"), 0o755)
	os.WriteFile(filepath.Join(dir, "releases", "t", "apps.json"), b, 0o600)
	u := newUpdater(config{SrvDir: dir}, slog.New(slog.DiscardHandler))
	m, err := u.manifest("t")
	if err != nil {
		t.Fatal(err)
	}
	var node int
	for _, a := range m.Apps {
		// hola es la app de prueba: se despliega, pero no se enseña.
		if a.Hidden != (a.Name == "hola") {
			t.Errorf("%s: hidden %v", a.Name, a.Hidden)
		}
		if a.Kind == kindNode {
			node++
		}
	}
	if node != 1 {
		t.Fatalf("apps de Node: %d", node)
	}
}

// Los enlaces dentro del paquete se crean; los que salen de él, no.
func TestExtractSymlinks(t *testing.T) {
	if err := os.Symlink("x", filepath.Join(t.TempDir(), "enlace")); err != nil {
		t.Skip("este sistema no deja crear enlaces simbólicos (Windows sin permisos):", err)
	}
	mk := func(link string) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		tw.WriteHeader(&tar.Header{Name: "d/node_modules/pg/index.js", Mode: 0o644, Size: 2, Typeflag: tar.TypeReg})
		tw.Write([]byte("ok"))
		tw.WriteHeader(&tar.Header{Name: "d/.next/node_modules/pg-1", Linkname: link, Typeflag: tar.TypeSymlink})
		tw.Close()
		gz.Close()
		return buf.Bytes()
	}
	dir := filepath.Join(t.TempDir(), "x")
	if err := extract(bytes.NewReader(mk("../../node_modules/pg")), dir, 1<<20); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "d", ".next", "node_modules", "pg-1", "index.js")); err != nil || string(b) != "ok" {
		t.Fatalf("enlace: %q %v", b, err)
	}
	for _, bad := range []string{"../../../../etc", "/etc", "../../../../x"} {
		if err := extract(bytes.NewReader(mk(bad)), filepath.Join(t.TempDir(), "y"), 1<<20); err == nil {
			t.Errorf("acepta el enlace %q", bad)
		}
	}
}

// env_from lee las variables de otro fichero sin ejecutar su valor.
func TestNodeServiceEnvFrom(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("sin sh con rutas de Unix")
	}
	dir := t.TempDir()
	u := newUpdater(config{SrvDir: dir, Prefix: "/pfx"}, slog.New(slog.DiscardHandler))
	os.MkdirAll(filepath.Join(dir, "data", "asistente"), 0o700)
	key := "sk-a$b`touch PWNED`\"c'd"
	os.WriteFile(filepath.Join(dir, "data", "asistente", "claves.env"),
		[]byte("# Claves\nLLM_BASE_URL=https://recurso.openai.azure.com/openai/v1\nLLM_API_KEY="+key+"\n"), 0o600)
	os.WriteFile(u.path("env", "dossier.env"), []byte("DATABASE_URL=x\n"), 0o600)
	app := appSpec{Name: "dossier", Port: 8116, Kind: kindNode, Main: "dossier/start.mjs",
		Env:     map[string]string{"DOSSIER_AI_MODEL": "gpt-5.4"},
		EnvFrom: []envFrom{{File: "data/asistente/claves.env", Vars: map[string]string{"DOSSIER_AI_KEY": "LLM_API_KEY", "DOSSIER_AI_URL": "LLM_BASE_URL", "DOSSIER_NADA": "NO_EXISTE"}}}}
	run := u.nodeService(app, sh)
	// En lugar de arrancar node, enseña las variables.
	run = run[:strings.LastIndex(run, "exec ")] + `printf '%s\n%s\n%s\n%s' "$DOSSIER_AI_KEY" "$DOSSIER_AI_URL" "${DOSSIER_NADA-sin}" "$DOSSIER_AI_MODEL"`
	cmd := exec.Command(sh, "-c", run)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := key + "\nhttps://recurso.openai.azure.com/openai/v1\nsin\ngpt-5.4"
	if string(out) != want {
		t.Fatalf("variables:\n%q\nquería\n%q", out, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "PWNED")); err == nil {
		t.Fatal("se ejecutó el valor de la clave")
	}
	// Un fichero fuera de data/ no se admite.
	os.MkdirAll(filepath.Join(dir, "releases", "t"), 0o755)
	os.WriteFile(filepath.Join(dir, "releases", "t", "apps.json"), []byte(`{"apps":[{"name":"x","port":8200,"kind":"node","main":"x/s.mjs",
		"env_from":[{"file":"../../etc/passwd.env","vars":{"A":"B"}}],
		"vendor":{"repo":"o/x","tag":"t","asset":"a.tgz","sha256":"`+strings.Repeat("a", 64)+`","dir":"x"}}]}`), 0o600)
	if _, err := u.manifest("t"); err == nil {
		t.Fatal("acepta un env_from fuera de data/")
	}
}

// La pasarela se para con más margen del que tarda en acabar lo que tiene a
// medias; las demás órdenes van con el de sv.
func TestSvArgs(t *testing.T) {
	for orden, want := range map[string]string{
		"force-stop sv/gateway": "-w 35 force-stop sv/gateway", "force-stop sv/gastos sv/casa": "force-stop sv/gastos sv/casa",
		"restart d": "restart d", "force-restart d": "force-restart d", "up d": "up d",
	} {
		f := strings.Fields(orden)
		if got := strings.Join(svArgs(f[0], f[1:]...), " "); got != want {
			t.Errorf("sv %s: %q, quiero %q", orden, got, want)
		}
	}
}
