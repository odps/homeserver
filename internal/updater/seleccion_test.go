package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"homeserver/platform/builds"
)

// huellas son las de una release: cada programa, con una nota que dice qué código es.
// En cambios, las que no son «a».
func huellas(cambios ...string) map[string]string {
	units := map[string]string{}
	for _, n := range []string{"aa", "bb", gatewayService, "netwatch", "tailscale_web", "updater"} {
		units[n] = "a"
	}
	for _, c := range cambios {
		n, nota, _ := strings.Cut(c, "=")
		units[n] = nota
	}
	for n, nota := range units {
		sum := sha256.Sum256([]byte(n + nota))
		units[n] = hex.EncodeToString(sum[:])
	}
	return units
}

func buildsJSON(t *testing.T, units map[string]string) string {
	t.Helper()
	b, err := builds.New(units).Encode()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// conHS deja el servidor falso con la release v1 en marcha, hecha de un hs, y v2
// instalada con lo que se diga que cambia. El hs de cada release es siempre distinto,
// como los de verdad en cuanto cambia algo.
func conHS(t *testing.T, cambia ...string) (*updater, *runitFalso, manifest) {
	t.Helper()
	u, f, m := servidorFalso(t)
	f.sonHS()
	for tag, units := range map[string]map[string]string{"v1": huellas(), "v2": huellas(cambia...)} {
		ponHS(t, u, tag, units)
	}
	f.rearranca()
	return u, f, m
}

func (f *runitFalso) sonHS() {
	for _, n := range []string{"aa", "bb", gatewayService, "netwatch"} {
		f.binario[n] = hsBin
	}
}

func (f *runitFalso) rearranca() {
	for _, n := range []string{"aa", "bb", gatewayService, "netwatch", "tailscale_web"} {
		f.para(n)
		f.arranca(n)
	}
	f.olvida()
}

func ponHS(t *testing.T, u *updater, tag string, units map[string]string) {
	t.Helper()
	escribe(t, u.path("releases", tag, "bin", hsBin), "hs de "+tag)
	escribe(t, u.path("releases", tag, "bin", "tailscaled"), "tailscaled")
	escribe(t, u.path("releases", tag, builds.FileName), buildsJSON(t, units))
}

// toca cambia un fichero ahora, después de que arrancara todo.
func toca(t *testing.T, path string) { t.Helper(); escribe(t, path, "nuevo") }

const todo = "force-stop gateway|force-restart aa bb|restart netwatch|start gateway"

// Qué se reinicia al pasar de v1 a v2.
func TestElige(t *testing.T) {
	for name, c := range map[string]struct {
		cambia  []string
		prepara func(t *testing.T, u *updater, f *runitFalso)
		evita   string
		quiere  string
	}{
		"nada":                       {},
		"una app":                    {cambia: []string{"aa=b"}, quiere: "force-restart aa"},
		"la pasarela":                {cambia: []string{"gateway=b"}, quiere: "force-stop gateway|start gateway"},
		"netwatch":                   {cambia: []string{"netwatch=b"}, quiere: "restart netwatch"},
		"solo el updater":            {cambia: []string{"updater=b"}},
		"platform/, que es de todos": {cambia: []string{"aa=b", "bb=b", "gateway=b", "netwatch=b", "updater=b"}, quiere: todo},

		// Lo que leen al arrancar.
		"el script de una app": {prepara: func(t *testing.T, u *updater, _ *runitFalso) { toca(t, filepath.Join(u.cfg.SvDir, "bb", "run")) }, quiere: "force-restart bb"},
		"el env de una app":    {prepara: func(t *testing.T, u *updater, _ *runitFalso) { toca(t, u.path("env", "aa.env")) }, quiere: "force-restart aa"},
		"el env de la pasarela": {prepara: func(t *testing.T, u *updater, _ *runitFalso) {
			escribe(t, u.path("env", "gateway.env"), "GATEWAY_PASSWORD_HASH=otra\n")
		}, quiere: "force-stop gateway|start gateway"},
		"el script de netwatch":   {prepara: func(t *testing.T, u *updater, _ *runitFalso) { toca(t, filepath.Join(u.cfg.SvDir, "netwatch", "run")) }, quiere: "restart netwatch"},
		"la clave de la pasarela": {prepara: func(t *testing.T, u *updater, _ *runitFalso) { toca(t, u.proxyKeyPath()) }, quiere: todo},
		"apps.json, que lee la pasarela": {prepara: func(t *testing.T, u *updater, _ *runitFalso) {
			b, _ := os.ReadFile(u.path("releases", "v2", "apps.json"))
			escribe(t, u.path("releases", "v2", "apps.json"), string(b)+"\n")
		}, quiere: "force-stop gateway|start gateway"},

		// Lo que no está como tiene que estar.
		"una app parada":     {prepara: func(_ *testing.T, _ *updater, f *runitFalso) { f.para("bb") }, quiere: "force-restart bb"},
		"la pasarela parada": {prepara: func(_ *testing.T, _ *updater, f *runitFalso) { f.para(gatewayService) }, quiere: "force-stop gateway|start gateway"},
		"netwatch parado":    {prepara: func(_ *testing.T, _ *updater, f *runitFalso) { f.para("netwatch") }, quiere: "restart netwatch"},
		"una app que responde 503": {prepara: func(t *testing.T, _ *updater, f *runitFalso) {
			f.mal["aa"] = true
			t.Cleanup(func() { delete(f.mal, "aa") })
		}, quiere: "force-restart aa"},
		"la pasarela, colgada": {prepara: func(_ *testing.T, _ *updater, f *runitFalso) {
			for _, s := range f.marcha[gatewayService].srvs {
				s.Close()
			}
		}, quiere: "force-stop gateway|start gateway"},
		"una app que acaba de arrancar": {prepara: func(_ *testing.T, _ *updater, f *runitFalso) { f.secs["aa"] = 1 }, quiere: "force-restart aa"},
		"en marcha desde una versión con otro código": {cambia: []string{"aa=b"}, prepara: func(t *testing.T, u *updater, f *runitFalso) {
			ponHS(t, u, "v0", huellas("bb=0"))
			f.tag = func() string { return "v0" }
			f.para("bb")
			f.arranca("bb")
		}, quiere: "force-restart aa bb"},
		"en marcha desde una versión con el mismo": {cambia: []string{"aa=b"}, prepara: func(t *testing.T, u *updater, f *runitFalso) {
			ponHS(t, u, "v0", huellas("aa=0"))
			f.tag = func() string { return "v0" }
			f.para("bb")
			f.arranca("bb")
		}, quiere: "force-restart aa"},

		"una app de antes de hs, aunque sea el mismo binario": {prepara: func(t *testing.T, u *updater, f *runitFalso) {
			for _, tag := range []string{"v1", "v2"} {
				escribe(t, u.path("releases", tag, "bin", "aa"), "aa")
			}
			f.binario["aa"] = "aa"
			f.para("aa")
			f.arranca("aa")
		}, quiere: "force-restart aa"},

		// Cuando no se sabe.
		"su release ya no está": {prepara: func(_ *testing.T, u *updater, _ *runitFalso) { os.RemoveAll(u.path("releases", "v1")) }, quiere: todo},
		"v1 sin huellas": {prepara: func(_ *testing.T, u *updater, _ *runitFalso) {
			os.Remove(u.path("releases", "v1", builds.FileName))
		}, quiere: todo},
		"v2 sin huellas": {prepara: func(_ *testing.T, u *updater, _ *runitFalso) {
			os.Remove(u.path("releases", "v2", builds.FileName))
		}, quiere: todo},
		"huellas a medias": {prepara: func(t *testing.T, u *updater, _ *runitFalso) {
			escribe(t, u.path("releases", "v2", builds.FileName), `{"format":1,"units":{"aa":`)
		}, quiere: todo},
		"huellas de otro formato, las dos": {prepara: func(t *testing.T, u *updater, _ *runitFalso) {
			for _, tag := range []string{"v1", "v2"} {
				b, _ := os.ReadFile(u.path("releases", tag, builds.FileName))
				escribe(t, u.path("releases", tag, builds.FileName), strings.Replace(string(b), `"format": 1`, `"format": 2`, 1))
			}
		}, quiere: todo},
		"a las huellas les falta una": {prepara: func(t *testing.T, u *updater, _ *runitFalso) {
			for _, tag := range []string{"v1", "v2"} {
				units := huellas()
				delete(units, "aa")
				escribe(t, u.path("releases", tag, builds.FileName), buildsJSON(t, units))
			}
		}, quiere: "force-restart aa"},

		// Tailscale se compara por su binario, no por la huella.
		"tailscaled es otro": {prepara: func(t *testing.T, u *updater, _ *runitFalso) {
			escribe(t, u.path("releases", "v2", "bin", "tailscaled"), "otro")
		}, quiere: "restart tailscale_web"},
		"tailscaled, el mismo con otra huella": {cambia: []string{"tailscale_web=b"}},
		"tailscaled, con otro script": {prepara: func(t *testing.T, u *updater, _ *runitFalso) {
			toca(t, filepath.Join(u.cfg.SvDir, "tailscale_web", "run"))
		}},

		// Al volver atrás no se deja nada de la que falla.
		"huyendo de v1": {evita: "v1", quiere: todo},
	} {
		t.Run(name, func(t *testing.T) {
			u, f, m := conHS(t, c.cambia...)
			if c.prepara != nil {
				c.prepara(t, u, f)
			}
			f.olvida()
			f.tag = func() string { return "v2" }
			err := u.restartAndCheck(context.Background(), m, "v2", c.evita)
			if got := strings.Join(f.hechas(), "|"); got != c.quiere {
				t.Fatalf("órdenes %q, quiero %q", got, c.quiere)
			}
			// Lo que se queda responde la versión de antes, y vale. La que da 503 no
			// se arregla sola en este servidor falso.
			if mal := name == "una app que responde 503"; (err != nil) != mal {
				t.Fatal(err)
			}
		})
	}
}

// Lo que se ha reiniciado tiene que responder la versión nueva, aunque la que sigue
// respondiendo lleve lo mismo: es que el reinicio no se ha hecho.
func TestReiniciadoDaLaNueva(t *testing.T) {
	u, f, m := conHS(t)
	toca(t, u.path("env", "aa.env"))
	f.falla = func(o string, _ int) bool { return o == "force-restart aa" }
	f.tag = func() string { return "v2" }
	if err := u.restartAndCheck(context.Background(), m, "v2", ""); err == nil || !strings.Contains(err.Error(), `aa: responde la versión "v1"`) {
		t.Fatalf("%v", err)
	}
}

// La versión que dice una app viene de fuera: no puede sacar de releases/.
func TestValeSoloReleases(t *testing.T) {
	u, _, _ := conHS(t)
	escribe(t, filepath.Join(u.cfg.SrvDir, "fuera", builds.FileName), buildsJSON(t, huellas()))
	for v, want := range map[string]bool{"v2": true, "v1": true, "": false, "dev": false, "v9": false, "../fuera": false, "..": false, "v1/../v1": false} {
		if u.vale("aa", v, "v2", seleccion{}) != want {
			t.Errorf("%q: quiero %v", v, want)
		}
	}
}

// Las releases que se conservan solo por estar en uso tienen un tope: lo que ejecuta
// las más viejas se reinicia.
func TestEligeRezagados(t *testing.T) {
	u, f, m := conHS(t)
	for i, n := range []string{"aa", "bb", "netwatch", gatewayService} {
		tag := fmt.Sprintf("v2026010%d.000000-aaaaaaa", i+1)
		b, _ := os.ReadFile(u.path("releases", "v1", "apps.json"))
		escribe(t, u.path("releases", tag, "apps.json"), string(b))
		ponHS(t, u, tag, huellas())
		f.tag = func() string { return tag }
		f.para(n)
		f.arranca(n)
	}
	f.olvida()
	f.tag = func() string { return "v2" }
	if err := u.restartAndCheck(context.Background(), m, "v2", ""); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.hechas(), "|"); got != "force-restart aa bb" {
		t.Fatalf("órdenes %q", got)
	}
}

// Una release borrada y vuelta a bajar no es la que ejecuta el proceso, aunque se llame
// igual.
func TestReleaseDeMismoFichero(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("un fichero abierto no se puede borrar")
	}
	u, f, _ := conHS(t)
	b, err := f.running(f.marcha["aa"].pid)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.releaseDe(b); got != "v1" {
		t.Fatalf("es de %q", got)
	}
	os.Remove(u.path("releases", "v1", "bin", hsBin))
	if got := u.releaseDe(b); got != "" {
		t.Fatalf("borrada, es de %q", got)
	}
	ponHS(t, u, "v1", huellas())
	if got := u.releaseDe(b); got != "" {
		t.Fatalf("vuelta a bajar, es de %q", got)
	}
}

// hsConGitHub deja tag1 en marcha con su hs y un GitHub delante, y da cómo hacer el
// paquete de una versión con lo que cambia en ella. El updater es uno más de los
// programas que se ejecutan: el de tag1.
func hsConGitHub(t *testing.T) (*updater, *runitFalso, *ghFalso, func(tag string, cambia ...string) []byte) {
	t.Helper()
	u, f, g, _ := conGitHub(t)
	f.sonHS()
	ponHS(t, u, tag1, huellas())
	if err := os.Symlink(hsBin, u.path("releases", tag1, "bin", "updater")); err != nil {
		t.Fatal(err)
	}
	escribeScripts(t, u)
	f.rearranca()
	f.ponUpdater()
	body, err := os.ReadFile(u.path("releases", tag1, "apps.json"))
	if err != nil {
		t.Fatal(err)
	}
	return u, f, g, func(tag string, cambia ...string) []byte {
		return tgz(t, map[string]string{"apps.json": string(body), "VERSION": tag + "\n", builds.FileName: buildsJSON(t, huellas(cambia...)),
			"bin/hs": "hs de " + tag, "bin/updater": "-> hs", "bin/aa": "-> hs", "bin/tailscaled": "tailscaled"})
	}
}

// escribeScripts deja los de las apps como los escribió el updater que instaló tag1.
func escribeScripts(t *testing.T, u *updater) {
	t.Helper()
	m, err := u.manifest(tag1)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range m.Apps {
		if _, err := u.writeService(a); err != nil {
			t.Fatal(err)
		}
	}
}

// ponUpdater hace que el updater sea el de la versión activa, como cuando lo arranca
// runit.
func (f *runitFalso) ponUpdater() {
	f.binario["self"] = "updater"
	f.para("self")
	f.arranca("self")
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.marcha["self"]
	p.pid = "self"
	// /proc da el fichero de verdad, no el enlace.
	if ruta, err := filepath.EvalSymlinks(p.ruta); err == nil {
		p.ruta = ruta
	}
	f.u.inicio = p.tag
}

// versiones comprueba qué release ejecuta cada cosa: la que se dice, o activa.
func versiones(t *testing.T, u *updater, f *runitFalso, activa string, otras map[string]string) {
	t.Helper()
	if u.currentTag() != activa {
		t.Fatalf("activa %s, quiero %s", u.currentTag(), activa)
	}
	for _, n := range []string{"aa", "bb", gatewayService, "netwatch"} {
		want := activa
		if o := otras[n]; o != "" {
			want = o
		}
		if got := f.version(n); got != want {
			t.Fatalf("%s ejecuta %q, quiero %q", n, got, want)
		}
	}
}

const (
	tag5 = "v20260601.000000-aaaaaaa"
	tag6 = "v20260701.000000-aaaaaaa"
	tag7 = "v20260801.000000-aaaaaaa"
)

// Un mes de despliegues que solo cambian una app: ni la pasarela ni el updater se
// tocan, hasta que se quedan demasiado atrás; y nunca hay más de unas pocas releases.
func TestDespliegueSelectivo(t *testing.T) {
	u, f, g, pkg := hsConGitHub(t)
	cede := map[string]bool{}
	deploy := func(tag string, cambia ...string) string {
		t.Helper()
		f.olvida()
		g.publica(tag, pkg(tag, cambia...))
		sale, err := u.tick(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if sale {
			cede[tag] = true
			f.ponUpdater()
		}
		if n := len(u.instaladas()); n > 2+maxViejas {
			t.Fatalf("%s: se guardan %d releases: %q", tag, n, u.instaladas())
		}
		// Lo que ejecuta alguien no se borra, y todo sigue respondiendo lo que debe.
		for _, n := range []string{"aa", "bb", gatewayService, "netwatch"} {
			if !u.usable(f.version(n)) {
				t.Fatalf("%s: %s ejecuta %s, que ya no está", tag, n, f.version(n))
			}
		}
		m, _ := u.manifest(tag)
		if err := u.checkAll(context.Background(), m, tag, seleccion{}); err != nil {
			t.Fatalf("%s: %v", tag, err)
		}
		// Y la vuelta siguiente no hace nada.
		antes := f.hechas()
		if sale, err := u.tick(context.Background()); sale || err != nil || len(f.hechas()) != len(antes) {
			t.Fatalf("%s: la vuelta siguiente: %v %v %q", tag, sale, err, f.hechas())
		}
		return strings.Join(antes, "|")
	}
	for i, tag := range []string{tag2, tag3, tag4} {
		if got := deploy(tag, fmt.Sprint("aa=", i)); got != "force-restart aa" {
			t.Fatalf("%s: órdenes %q", tag, got)
		}
		versiones(t, u, f, tag, map[string]string{"bb": tag1, gatewayService: tag1, "netwatch": tag1})
	}
	if len(cede) != 0 {
		t.Fatalf("el updater cede el sitio sin haber cambiado: %v", cede)
	}
	if got, want := u.instaladas(), []string{tag4, tag3, tag1}; !slices.Equal(got, want) {
		t.Fatalf("quedan %q, quiero %q", got, want)
	}
	// Cambia el updater: solo él, que cede el sitio.
	if got := deploy(tag5, "aa=2", "updater=b"); got != "" || !cede[tag5] {
		t.Fatalf("órdenes %q, cede %v", got, cede)
	}
	versiones(t, u, f, tag5, map[string]string{"aa": tag4, "bb": tag1, gatewayService: tag1, "netwatch": tag1})
	// Cambia bb. Quedan en uso tag1 y tag4, además de la activa y la anterior.
	if got := deploy(tag6, "aa=2", "bb=b", "updater=b"); got != "force-restart bb" || cede[tag6] {
		t.Fatalf("órdenes %q, cede %v", got, cede)
	}
	versiones(t, u, f, tag6, map[string]string{"aa": tag4, gatewayService: tag1, "netwatch": tag1})
	if got, want := u.instaladas(), []string{tag6, tag5, tag4, tag1}; !slices.Equal(got, want) {
		t.Fatalf("quedan %q, quiero %q", got, want)
	}
	// Con la siguiente serían tres (tag6 también): lo de tag1 se pone al día.
	if got := deploy(tag7, "aa=2", "bb=b", "updater=b"); got != "force-stop gateway|restart netwatch|start gateway" {
		t.Fatalf("órdenes %q", got)
	}
	versiones(t, u, f, tag7, map[string]string{"aa": tag4, "bb": tag6})
}

// Una versión que solo cambia una app y falla: vuelve esa, y la pasarela ni se entera.
// Nada se queda ejecutando la descartada.
func TestVueltaAtrasSelectiva(t *testing.T) {
	u, f, g, pkg := hsConGitHub(t)
	g.publica(tag2, pkg(tag2, "aa=b"))
	// bb no ha cambiado de código, pero sí lo que lee: también pasa a tag2.
	toca(t, u.path("env", "bb.env"))
	f.rota = func(s, tag string) bool { return s == "aa" && tag == tag2 }
	if err := tick(t, u); err == nil || !strings.Contains(err.Error(), "sigue "+tag1+" y responde: aa: ") {
		t.Fatal(err)
	}
	versiones(t, u, f, tag1, nil)
	if got := strings.Join(f.hechas(), "|"); got != "force-restart aa bb|force-restart aa bb" {
		t.Fatalf("órdenes %q", got)
	}
	// Pasada la hora se prueba otra vez y funciona.
	f.rota = nil
	adelanta(t, u)
	if err := tick(t, u); err != nil {
		t.Fatal(err)
	}
	versiones(t, u, f, tag2, map[string]string{"bb": tag1, gatewayService: tag1, "netwatch": tag1})
}

// Volver a mano: nada se queda en la que se deja, y se puede deshacer.
func TestVolverSelectivo(t *testing.T) {
	u, f, g, pkg := hsConGitHub(t)
	g.publica(tag2, pkg(tag2, "aa=b", "gateway=b"))
	if err := tick(t, u); err != nil {
		t.Fatal(err)
	}
	versiones(t, u, f, tag2, map[string]string{"bb": tag1, "netwatch": tag1})
	f.olvida()
	if err := u.volver(context.Background(), tag1, "x"); err != nil {
		t.Fatal(err)
	}
	versiones(t, u, f, tag1, nil)
	if got := strings.Join(f.hechas(), "|"); got != "force-stop gateway|force-restart aa|start gateway" {
		t.Fatalf("órdenes %q", got)
	}
	if err := u.volver(context.Background(), tag2, "x"); err != nil {
		t.Fatal(err)
	}
	versiones(t, u, f, tag2, nil)
}

// El updater es el mismo en las dos, pero tras volver a mano tampoco él sigue ejecutando
// la que se deja: cede el sitio, una sola vez.
func TestVolverCambiaDeUpdater(t *testing.T) {
	u, f, g, pkg := hsConGitHub(t)
	g.publica(tag2, pkg(tag2, "aa=b"))
	if sale, err := u.tick(context.Background()); err != nil || sale {
		t.Fatalf("cede el sitio sin haber cambiado: %v %v", sale, err)
	}
	f.ponUpdater() // se ha reiniciado: ejecuta ya tag2
	if err := u.volver(context.Background(), tag1, "x"); err != nil {
		t.Fatal(err)
	}
	if sale, err := u.tick(context.Background()); err != nil || !sale {
		t.Fatalf("sigue ejecutando la que se deja: %v %v", sale, err)
	}
	f.ponUpdater()
	if sale, err := u.tick(context.Background()); err != nil || sale {
		t.Fatalf("cede el sitio otra vez: %v %v", sale, err)
	}
}

// antigua pone en marcha una release como las de antes de hs: un binario por programa,
// con la versión dentro, y sin huellas.
func antigua(t *testing.T, u *updater, f *runitFalso, tag string) {
	t.Helper()
	os.RemoveAll(u.path("releases", tag, "bin"))
	os.Remove(u.path("releases", tag, builds.FileName))
	for _, n := range []string{"aa", "bb", gatewayService, "updater"} {
		escribe(t, u.path("releases", tag, "bin", n), n+" de "+tag)
	}
	escribe(t, u.path("releases", tag, "bin", "netwatch"), "netwatch, sin versión")
	escribe(t, u.path("releases", tag, "bin", "tailscaled"), "tailscaled")
}

// segunRelease hace que lo que arranque a partir de ahora sea lo que hay en el bin/ de la
// versión activa: un programa suelto o, si es un enlace, hs.
func (f *runitFalso) segunRelease() {
	f.antes = func(name, tag string) {
		bin := name
		if name == "tailscale_web" {
			bin = "tailscaled"
		}
		f.binario[name] = bin
		if _, err := os.Lstat(f.u.path("releases", tag, "bin", bin)); err != nil {
			f.binario[name] = hsBin
		}
	}
}

// De una release de antes de hs a una con hs, y vuelta, a mano y sola. Se reinicia todo
// menos Tailscale, y el updater cede el sitio.
func TestDesdeYHaciaBinariosSueltos(t *testing.T) {
	u, f, g, pkg := hsConGitHub(t)
	f.segunRelease()
	antigua(t, u, f, tag1)
	f.rearranca()
	f.ponUpdater()
	if f.binario["aa"] != "aa" {
		t.Fatal("no son sueltos")
	}

	// La nueva no arranca: vuelve sola.
	g.publica(tag2, pkg(tag2))
	f.rota = func(s, tag string) bool { return s == "bb" && tag == tag2 }
	if err := tick(t, u); err == nil || !strings.Contains(err.Error(), "sigue "+tag1+" y responde") {
		t.Fatal(err)
	}
	versiones(t, u, f, tag1, nil)
	if got, want := strings.Join(f.hechas(), "|"), todo+"|"+todo; got != want {
		t.Fatalf("órdenes %q, quiero %q", got, want)
	}

	// Entra a la segunda.
	f.rota = nil
	adelanta(t, u)
	f.olvida()
	if sale, err := u.tick(context.Background()); err != nil || !sale {
		t.Fatalf("no cede el sitio: %v %v", sale, err)
	}
	versiones(t, u, f, tag2, nil)
	if got := strings.Join(f.hechas(), "|"); got != todo {
		t.Fatalf("órdenes %q, quiero %q", got, todo)
	}
	f.ponUpdater()

	// Y a mano, vuelta a la de antes.
	f.olvida()
	if err := u.volver(context.Background(), tag1, "x"); err != nil {
		t.Fatal(err)
	}
	versiones(t, u, f, tag1, nil)
	if got := strings.Join(f.hechas(), "|"); got != todo {
		t.Fatalf("órdenes %q, quiero %q", got, todo)
	}
	if v := f.version("tailscale_web"); v != tag1 {
		t.Fatalf("tailscale_web se ha tocado: %q", v)
	}
	if sale, err := u.tick(context.Background()); err != nil || !sale {
		t.Fatalf("el updater con hs no cede el sitio al de antes: %v %v", sale, err)
	}
}

type muerto struct{}

// El updater muere en cada una de las órdenes de un cambio, antes o después de que se
// cumpla. El siguiente deja todo como tiene que estar, y la pasarela en marcha.
func TestRetomaEnCadaPaso(t *testing.T) {
	cambios := map[string][]string{
		"cambia todo":               {"aa=b", "bb=b", "gateway=b", "netwatch=b"},
		"cambia bb, y aa de script": {"bb=b"},
	}
	for name, cambia := range cambios {
		for _, falla := range []bool{false, true} { // la nueva no va: hay que volver
			for _, despues := range []bool{false, true} {
				for n := 1; ; n++ {
					murio := false
					t.Run(fmt.Sprintf("%s, falla %v, después %v, orden %d", name, falla, despues, n), func(t *testing.T) {
						u, f, g, pkg := hsConGitHub(t)
						u.waits.app = 200 * time.Millisecond
						if falla {
							f.rota = func(s, tag string) bool { return s == "aa" && tag == tag2 }
						}
						cambiaScript(t, u, f)
						g.publica(tag2, pkg(tag2, cambia...))
						f.olvida()
						real, i := u.exec, 0
						u.exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
							if name != "sv" || args[0] == "status" {
								return real(ctx, name, args...)
							}
							if i++; i > n {
								return nil, errors.New("ya está muerto") // lo que hagan los defer no cuenta
							}
							if i == n && !despues {
								murio = true
								panic(muerto{})
							}
							out, err := real(ctx, name, args...)
							if i == n {
								murio = true
								panic(muerto{})
							}
							return out, err
						}
						func() {
							defer func() {
								if v := recover(); v != nil && v != any(muerto{}) {
									panic(v)
								}
							}()
							tick(t, u)
						}()
						u.exec = real
						if !murio {
							return
						}
						// Lo arranca runit: el de la versión a la que apunte current.
						f.ponUpdater()
						u.reconcile(context.Background())
						tick(t, u)
						if u.estado().EnCurso != nil {
							t.Fatal("sigue a medias")
						}
						if falla {
							versiones(t, u, f, tag1, nil)
						} else {
							versiones(t, u, f, tag2, otras(append(cambia, "aa=script"), tag1))
						}
						// aa ha leído su script de ahora, no el de antes.
						m, _ := u.manifest(u.currentTag())
						if s := u.elige(context.Background(), m, u.currentTag(), ""); s.pasarela || len(s.apps)+len(s.otros) != 0 {
							t.Fatalf("queda algo por reiniciar: %+v", s)
						}
						if ev := eventos(t, u); len(ev) != 1 {
							t.Fatalf("historial %v", ev)
						}
					})
					if t.Failed() {
						return
					}
					if !murio {
						break
					}
				}
			}
		}
	}
}

// Si murió con current ya en la versión nueva y las apps todavía en la anterior, lo
// primero al arrancar es terminar el cambio: esperar a que las apps digan la nueva sin
// haberlas reiniciado son 45 s por cada una, con el cerrojo echado.
func TestReconcileTerminaElCambio(t *testing.T) {
	u, f, g, pkg := hsConGitHub(t)
	cambios := []string{"aa=b", "bb=b", "gateway=b", "netwatch=b"}
	g.publica(tag2, pkg(tag2, cambios...))
	r, err := u.latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(u.fetch(context.Background(), r), u.anota(func(s *estado) { s.EnCurso = &cambio{De: tag1, A: tag2, Veces: 1} }), u.switchTo(tag2)); err != nil {
		t.Fatal(err)
	}
	f.para(gatewayService)
	f.ponUpdater()
	if err := u.reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	versiones(t, u, f, tag2, nil)
	if u.estado().EnCurso != nil || len(eventos(t, u)) != 1 {
		t.Fatalf("%+v, historial %v", u.estado(), eventos(t, u))
	}
}

// cambiaScript deja el script de aa como lo escribiría un updater anterior: el cambio de
// versión lo reescribe, y hay que reiniciarla aunque su código sea el mismo.
func cambiaScript(t *testing.T, u *updater, f *runitFalso) {
	t.Helper()
	run := filepath.Join(u.cfg.SvDir, "aa", "run")
	b, _ := os.ReadFile(run)
	escribe(t, run, string(b)+"# otro\n")
	f.para("aa")
	f.arranca("aa")
}

// otras es lo que no ha cambiado, que sigue en la release tag.
func otras(cambia []string, tag string) map[string]string {
	out := map[string]string{"aa": tag, "bb": tag, gatewayService: tag, "netwatch": tag}
	for _, c := range cambia {
		n, _, _ := strings.Cut(c, "=")
		delete(out, n)
	}
	return out
}

// Con el updater nuevo recién puesto, nada se reinicia al arrancar.
func TestReconcileNoReinicia(t *testing.T) {
	u, f, g, pkg := hsConGitHub(t)
	g.publica(tag2, pkg(tag2, "aa=b", "updater=b"))
	if err := tick(t, u); err != nil {
		t.Fatal(err)
	}
	f.ponUpdater()
	f.olvida()
	if err := u.reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	versiones(t, u, f, tag2, map[string]string{"bb": tag1, gatewayService: tag1, "netwatch": tag1})
	for _, o := range f.hechas() {
		if !strings.HasPrefix(o, "up ") {
			t.Fatalf("órdenes %q", f.hechas())
		}
	}
}

// Las apps de Node no tienen huella: se reinician siempre, y su /api/health vale sin
// versión.
func TestNodeSiempreSeReinicia(t *testing.T) {
	u, f, m := conHS(t)
	addr, port := dirLibre(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"status":"ok"}`) })
	srv := &http.Server{Addr: addr, Handler: mux}
	go srv.ListenAndServe()
	defer srv.Close()
	m.Apps = append(slices.Clone(m.Apps), appSpec{Name: "nodo", Port: port, Kind: kindNode})
	escribe(t, filepath.Join(u.cfg.SvDir, "nodo", "supervise", "ok"), "")
	f.tag = func() string { return "v2" }
	if err := u.restartAndCheck(context.Background(), m, "v2", ""); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.hechas(), "|"); got != "force-restart nodo" {
		t.Fatalf("órdenes %q", got)
	}
}

// En el log se ve qué se reinicia y por qué.
func TestMotivosEnElLog(t *testing.T) {
	u, f, m := conHS(t, "aa=b")
	var log bytes.Buffer
	u.log = slog.New(slog.NewTextHandler(&log, nil))
	f.para("bb")
	f.tag = func() string { return "v2" }
	u.elige(context.Background(), m, "v2", "")
	for _, want := range []string{`"se reinicia" servicio=aa motivo="ha cambiado desde v1"`, `"se reinicia" servicio=bb motivo="no está en marcha"`, `"no se reinicia: no ha cambiado" servicio=gateway sigue_en=v1`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("falta %s en:\n%s", want, &log)
		}
	}
}

// Con un TERM no se borra lo que está en uso, hay un tope, y un fallo de sv status no es
// «no ha cambiado».
func TestPruneConTERM(t *testing.T) {
	u, f, _, _ := hsConGitHub(t)
	b, _ := os.ReadFile(u.path("releases", tag1, "apps.json"))
	for _, tag := range []string{tag0, tag2, tag3, tag4, tag5} {
		escribe(t, u.path("releases", tag, "apps.json"), string(b))
		ponHS(t, u, tag, huellas())
	}
	f.tag = func() string { return tag0 }
	f.para("aa")
	f.arranca("aa")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	u.prune(ctx)
	if got, want := u.instaladas(), []string{tag5, tag1, tag0}; !slices.Equal(got, want) {
		t.Fatalf("quedan %q, quiero %q", got, want)
	}
	// Si no se ha podido reiniciar a los rezagados, tampoco se guarda sin límite.
	for n, tag := range map[string]string{"bb": tag2, "netwatch": tag3} {
		ponHS(t, u, tag, huellas())
		f.tag = func() string { return tag }
		f.para(n)
		f.arranca(n)
	}
	u.prune(context.Background())
	if got, want := u.instaladas(), []string{tag3, tag2, tag1}; !slices.Equal(got, want) {
		t.Fatalf("quedan %q, quiero %q", got, want)
	}
	u.exec = func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("exit status 1") }
	m, _ := u.manifest(tag1)
	if s := u.elige(context.Background(), m, tag1, ""); !s.pasarela || len(s.apps) != 2 {
		t.Fatalf("sin sv no reinicia: %+v", s)
	}
}

// Con un proceso de verdad, arrancado como runit: por current y por el enlace de la app.
func TestReleaseDeUnProceso(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("necesita /proc")
	}
	u, _, _ := conHS(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	hs := u.path("releases", "v2", "bin", hsBin)
	if err := errors.Join(os.Remove(hs), os.WriteFile(hs, b, 0o700), os.Symlink(hsBin, u.path("releases", "v2", "bin", "aa")), u.switchTo("v2")); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(u.path("current", "bin", "aa"), "-test.run=^TestRunningBinaryAfterPrune$")
	cmd.Env = append(os.Environ(), "DUERME=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	de := func() string {
		t.Helper()
		vivo, err := runningBinary(strconv.Itoa(cmd.Process.Pid))
		if err != nil {
			t.Fatal(err)
		}
		defer vivo.Close()
		return u.releaseDe(vivo)
	}
	if got := de(); got != "v2" {
		t.Fatalf("es de %q", got)
	}
	os.RemoveAll(u.path("releases", "v2"))
	if got := de(); got != "" {
		t.Fatalf("borrada, es de %q", got)
	}
}
