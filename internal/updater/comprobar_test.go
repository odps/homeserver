package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"homeserver/platform/version"
)

// Una versión cuyo updater no funciona aquí no se llega a poner en marcha: después no
// quedaría quien volviera.
func TestUpdaterRoto(t *testing.T) {
	u, f, g, pkg := conGitHub(t)
	g.publica(tag2, pkg("2"))
	u.cfg.Repo = "ana/homeserver"
	var probados []string
	u.prueba = func(_ context.Context, bin, repo string) ([]byte, error) {
		probados = append(probados, bin+" "+repo)
		return []byte("bad system call\n"), errors.New("exit status 159")
	}
	f.olvida()
	if err := tick(t, u); err == nil || !strings.Contains(err.Error(), "bad system call") {
		t.Fatalf("%v", err)
	}
	if want := u.path("releases", tag2, "bin", "updater") + " " + u.cfg.Repo; len(probados) != 1 || probados[0] != want {
		t.Fatalf("prueba %q, quiero %q", probados, want)
	}
	quiereActiva(t, u, f, tag1)
	if len(f.hechas()) != 0 || u.isBad(tag2) {
		t.Fatalf("ha tocado algo: %q, descartadas %q", f.hechas(), u.descartados())
	}
	if ev := eventos(t, u); len(ev) != 1 || ev[0]["event"] != "descartada" || !strings.Contains(ev[0]["detail"], "su updater no funciona") {
		t.Fatalf("historial %v", ev)
	}
	// A mano, tampoco.
	if err := u.volver(context.Background(), tag2, ""); err == nil {
		t.Fatal("vuelve a una sin updater")
	}
	// A una no más nueva que este no se le pregunta: puede no conocer la orden.
	antes := version.Version
	defer func() { version.Version = antes }()
	version.Version = tag2
	if err := u.compruebaUpdater(context.Background(), tag1); err != nil {
		t.Fatal(err)
	}
	if err := u.compruebaUpdater(context.Background(), tag3); err == nil {
		t.Fatal("no comprueba una más nueva")
	}
}

// Al updater nuevo se le llama sin REPO en el entorno: uno que no conozca la orden
// tiene que terminar, y no quedarse de servicio.
func TestComprobarUpdaterSinRepo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh")
	}
	t.Setenv("REPO", "ana/homeserver")
	bin := filepath.Join(t.TempDir(), "updater")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$1 $2 [$REPO]\"\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := comprobarUpdater(context.Background(), bin, "ana/otro")
	if err == nil || strings.TrimSpace(string(out)) != "comprobar ana/otro []" {
		t.Fatalf("%q %v", out, err)
	}
}

// hsFalso deja en releases/<tag> una release con enlaces a un hs de mentira, que es este
// script. Da la ruta de ese hs.
func hsFalso(t *testing.T, srv, tag, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("necesita sh y enlaces")
	}
	dir := filepath.Join(srv, "releases", tag)
	escribe(t, filepath.Join(dir, "apps.json"), `{"units":[{"name":"suite","apps":["bb","cc"]}],"apps":[{"name":"aa","port":8101},
		{"name":"bb","port":8102},{"name":"cc","port":8103,"retired":true},{"name":"nodo","port":8116,"kind":"node","main":"nodo/start.mjs",
		"vendor":{"repo":"a/b","tag":"v1","asset":"x.tar.gz","sha256":"`+strings.Repeat("a", 64)+`","dir":"nodo"}}],
		"services":["netwatch","gateway","tailscale_web"]}`)
	hs := filepath.Join(dir, "bin", "hs")
	for _, bin := range []string{hs, filepath.Join(dir, "bin", "tailscaled")} {
		escribe(t, bin, "#!/bin/sh\n"+script+"\n")
		os.Chmod(bin, 0o755)
	}
	for _, name := range []string{"aa", "bb", "cc", "gateway", "netwatch", "updater"} {
		if err := os.Symlink("hs", filepath.Join(dir, "bin", name)); err != nil {
			t.Fatal(err)
		}
	}
	antes := version.Version
	t.Cleanup(func() { version.Version = antes })
	version.Version = tag
	return hs
}

// ok es lo que dice un hs que funciona.
const (
	ok  = `[ "$1" = --arranca ] && echo "${0##*/} ` + tag1 + `"; ` + okJ
	okJ = `[ "$1" = serve ] && [ "${4}" = --apps=bb:8102,cc:8103 ] && [ "$5" = --arranca ] && echo "hs ` + tag1 + `"; exit 0`
)

func TestComprobar(t *testing.T) {
	srv := t.TempDir()
	hs := hsFalso(t, srv, tag1, ok)
	t.Setenv("SRV_DIR", srv)
	for _, k := range []string{"REPO", "ADMIN_DATABASE_URL", "INTERVAL"} {
		t.Setenv(k, "")
	}
	escribe(t, filepath.Join(srv, ".comprobar-1", "resto"), "x")
	var out bytes.Buffer
	if err := comprobarCmd([]string{"ana/homeserver"}, hs, &out); err == nil {
		t.Fatal("da por buena una configuración a medias")
	}
	escribe(t, filepath.Join(srv, "env", "updater.env"), "REPO=ana/homeserver\nADMIN_DATABASE_URL=postgres://x\n")
	// Por su enlace, que es como se le llama.
	if err := comprobarCmd(nil, filepath.Join(filepath.Dir(hs), "updater"), &out); err != nil ||
		!strings.Contains(out.String(), "funciona aquí: "+tag1+". Arrancan: updater, aa, bb, cc, netwatch, gateway, suite\n") {
		t.Fatalf("%v %q", err, &out)
	}
	if !strings.Contains(out.String(), "Aviso: ") {
		t.Fatalf("no avisa de que faltan las huellas: %q", &out)
	}
	entries, _ := os.ReadDir(srv)
	if len(entries) != 2 {
		t.Fatalf("deja restos: %v", entries)
	}
}

// Un aviso al arrancar (un HS_DNS mal puesto, por ejemplo) no es motivo para rechazar la
// versión: en marcha iría al log.
func TestAvisoAlArrancar(t *testing.T) {
	hs := hsFalso(t, t.TempDir(), tag1, "echo 'WARN HS_DNS' >&2; "+ok)
	if _, err := compruebaProgramas(hs, io.Discard); err != nil {
		t.Fatal(err)
	}
	// Pero si no arranca, se dice por qué.
	hs = hsFalso(t, t.TempDir(), tag1, "echo 'panic: x' >&2; exit 2")
	if _, err := compruebaProgramas(hs, io.Discard); err == nil || !strings.Contains(err.Error(), "panic: x") {
		t.Fatalf("%v", err)
	}
}

// Una release a la que le falta un programa, o con uno que no arranca, no se llega a
// poner en marcha.
func TestCompruebaProgramas(t *testing.T) {
	for name, c := range map[string]struct {
		script string
		rompe  func(bin string)
		quiere string
	}{
		"una app entra en pánico":       {script: `[ "${0##*/}" = aa ] && { echo "panic: x"; exit 2; }; ` + ok, quiere: "aa no arranca: exit status 2: panic: x"},
		"la pasarela dice otra versión": {script: `[ "${0##*/}" = gateway ] && { echo "gateway dev"; exit; }; ` + ok, quiere: "gateway no arranca: dice \"gateway dev\""},
		"la unidad no arranca":          {script: `[ "$1" = serve ] && { echo "no hay ninguna app cc" >&2; exit 2; }; ` + ok, quiere: "la unidad suite no arranca: exit status 2"},
		"no conoce la orden":            {script: "exit 0", quiere: "updater no arranca: dice"},
		"falta un enlace":               {script: ok, rompe: func(bin string) { os.Remove(filepath.Join(bin, "netwatch")) }, quiere: "netwatch no arranca"},
		"un enlace a otro sitio": {script: ok, rompe: func(bin string) {
			os.Remove(filepath.Join(bin, "aa"))
			os.Symlink("no-existe", filepath.Join(bin, "aa"))
		}, quiere: "aa no arranca"},
		"falta tailscaled":            {script: ok, rompe: func(bin string) { os.Remove(filepath.Join(bin, "tailscaled")) }, quiere: "falta tailscaled"},
		"tailscaled no es ejecutable": {script: ok, rompe: func(bin string) { os.Chmod(filepath.Join(bin, "tailscaled"), 0o600) }, quiere: "falta tailscaled"},
		"sin VERSION":                 {script: ok, rompe: func(string) { version.Version = "dev" }, quiere: "dice ser la versión dev"},
		"sin apps.json":               {script: ok, rompe: func(bin string) { os.Remove(filepath.Join(bin, "..", "apps.json")) }, quiere: "apps.json"},
	} {
		t.Run(name, func(t *testing.T) {
			hs := hsFalso(t, t.TempDir(), tag1, c.script)
			if c.rompe != nil {
				c.rompe(filepath.Dir(hs))
			}
			if names, err := compruebaProgramas(hs, io.Discard); err == nil || !strings.Contains(err.Error(), c.quiere) {
				t.Fatalf("%v %v, quiero %q", names, err, c.quiere)
			}
		})
	}
	// El binario de este test no es el hs de ninguna release.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compruebaProgramas(exe, io.Discard); err == nil {
		t.Fatal("da por bueno algo que no es una release")
	}
}

// La señal dice cuándo acabó la última vuelta y cuándo la última sin error.
func TestAvisaVivo(t *testing.T) {
	u := newUpdater(config{SrvDir: t.TempDir()}, slog.New(slog.DiscardHandler))
	lee := func() (s señal) {
		b, err := os.ReadFile(u.path("state", "updater-vivo.json"))
		if err != nil || json.Unmarshal(b, &s) != nil {
			t.Fatalf("%s %v", b, err)
		}
		return s
	}
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	u.avisaVivo(t0, errors.New("sin red"))
	if s := lee(); !s.Vuelta.Equal(t0) || !s.Bien.Equal(t0) || s.Error != "sin red" {
		t.Fatalf("%+v", s)
	}
	u.avisaVivo(t0.Add(time.Hour), errors.New("sin red"))
	if s := lee(); !s.Vuelta.Equal(t0.Add(time.Hour)) || !s.Bien.Equal(t0) {
		t.Fatalf("%+v", s)
	}
	u.avisaVivo(t0.Add(2*time.Hour), nil)
	if s := lee(); !s.Bien.Equal(t0.Add(2*time.Hour)) || s.Error != "" {
		t.Fatalf("%+v", s)
	}
}
