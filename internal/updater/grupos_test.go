package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/servicios"
)

// El script de una app suelta es el de la 2a y la 2b, byte a byte: son ellas las que lo
// ejecutan después de volver, y si cambiara se reiniciaría todo al llegar. El de la unidad es
// un formato entre versiones.
func TestScripts(t *testing.T) {
	u := newUpdater(config{SrvDir: "/srv", SvDir: t.TempDir(), Prefix: "/pfx"}, nil)
	barras := func(s string) string { return strings.ReplaceAll(s, `\`, "/") }
	quiere := `#!/pfx/bin/sh
# Generado por el updater de homeserver; no editar.
exec 2>&1
set -a
. /srv/env/aa.env
set +a
export ADDR="127.0.0.1:8101"
export DATA_DIR="/srv/data/aa"
export HS_PROXY_KEY_FILE="/srv/env/proxy.key"
exec /srv/current/bin/aa
`
	aa, bb := appSpec{Name: "aa", Port: 8101}, appSpec{Name: "bb", Port: 8102}
	if got := barras(u.suelto(aa)); got != quiere {
		t.Errorf("suelta:\n%s", got)
	}
	aa.MemoryMB = 128
	if got := barras(u.suelto(aa)); got != strings.Replace(quiere, "exec /srv", "export GOMEMLIMIT=\"128MiB\"\nexec /srv", 1) {
		t.Errorf("suelta con límite:\n%s", got)
	}
	if got := barras(u.juntas(servicios.Unit{Name: "suite", MemoryMB: 192}, []appSpec{aa, bb})); got != `#!/pfx/bin/sh
# Generado por el updater de homeserver; no editar.
exec 2>&1
export HS_PROXY_KEY_FILE="/srv/env/proxy.key"
export GOMEMLIMIT="192MiB"
exec /srv/current/bin/hs serve --env-dir=/srv/env --data-dir=/srv/data --apps=aa:8101,bb:8102
` {
		t.Errorf("unidad:\n%s", got)
	}
}

func TestManifiestoConUnidades(t *testing.T) {
	u := newUpdater(config{SrvDir: t.TempDir()}, nil)
	const nodo = `{"name":"nodo","port":8116,"kind":"node","main":"nodo/start.mjs","vendor":{"repo":"a/b","tag":"v1","asset":"x.tar.gz",` +
		`"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","dir":"nodo"}%s}`
	lee := func(aa, nodoMas, units string) error {
		escribe(t, u.path("releases", tag1, "apps.json"), fmt.Sprintf(`{"apps":[{"name":"aa","port":8101%s},{"name":"bb","port":8102},%s],"units":[%s],"services":["gateway"]}`,
			aa, fmt.Sprintf(nodo, nodoMas), units))
		_, err := u.manifest(tag1)
		return err
	}
	for _, bien := range [][3]string{
		{}, {"", "", `{"name":"suite","memory_mb":192,"apps":["bb","aa"]}`}, {`,"memory_mb":128`, "", `{"name":"suite","apps":["bb"]}`},
		{`,"retired":true`, "", `{"name":"suite","apps":["aa","bb"]}`}, {"", "", `{"name":"x","apps":["bb"]},{"name":"y","apps":["aa"]}`},
	} {
		if err := lee(bien[0], bien[1], bien[2]); err != nil {
			t.Errorf("%q: %v", bien, err)
		}
	}
	for name, mal := range map[string][3]string{
		"nombre no válido":          {"", "", `{"name":"../x","apps":["aa"]}`},
		"nombre repetido":           {"", "", `{"name":"x","apps":["bb"]},{"name":"x","apps":["aa"]}`},
		"se llama como una app":     {"", "", `{"name":"aa","apps":["aa"]}`},
		"se llama como un servicio": {"", "", `{"name":"gateway","apps":["aa"]}`},
		"sin apps":                  {"", "", `{"name":"suite","apps":[]}`},
		"una app que no existe":     {"", "", `{"name":"suite","apps":["aa","zz"]}`},
		"una app de Node":           {"", "", `{"name":"suite","apps":["aa","nodo"]}`},
		"una app dos veces":         {"", "", `{"name":"suite","apps":["aa","aa"]}`},
		"una app en dos unidades":   {"", "", `{"name":"x","apps":["aa"]},{"name":"y","apps":["bb","aa"]}`},
		"poca memoria":              {"", "", `{"name":"suite","memory_mb":1,"apps":["aa"]}`},
		"mucha memoria":             {`,"memory_mb":4096`, "", ""},
		"memoria negativa":          {`,"memory_mb":-1`, "", ""},
		"memoria en una de Node":    {"", `,"memory_mb":128`, ""},
		"memoria en una de dentro":  {`,"memory_mb":128`, "", `{"name":"suite","apps":["aa"]}`},
	} {
		if err := lee(mal[0], mal[1], mal[2]); err == nil {
			t.Errorf("%s: lo acepta", name)
		}
	}

	b, err := os.ReadFile("../../deploy/apps.json")
	if err != nil {
		t.Fatal(err)
	}
	escribe(t, u.path("releases", tag1, "apps.json"), string(b))
	if _, err := u.manifest(tag1); err != nil {
		t.Error(err)
	}
}

// Arrancar el updater, o dar una vuelta, no reinicia nada que ya esté bien.
func TestArrancarNoReinicia(t *testing.T) {
	for _, agrupada := range []bool{true, false} {
		m := nuevoMovil(t)
		tag := map[bool]string{true: tag2, false: tag1}[agrupada]
		m.en(tag, agrupada)
		pid := func() string { m.f.mu.Lock(); defer m.f.mu.Unlock(); return m.f.marcha["aa"].pid }
		antes := pid()
		for range 2 {
			m.updaterNuevo()
			if err := m.u.reconcile(context.Background()); err != nil {
				t.Fatal(err)
			}
			tick(t, m.u)
		}
		if got := m.ordenes(); len(got) != 0 || pid() != antes {
			t.Fatalf("%s: %q", tag, got)
		}
		m.sano(nil)
	}
}

// El corte más corto: el orden de las órdenes de sv en cada recorrido.
func TestOrden(t *testing.T) {
	ctx := context.Background()
	suiteDe := func(m *movil) string { return m.lista("aa bb cc dd", suite) }
	for name, c := range map[string]struct {
		prepara func(m *movil)
		hace    func(m *movil)
		quiere  string
		forma   map[string]string
	}{
		"agrupar": {
			func(m *movil) { m.en(tag2, false) }, func(m *movil) { m.u.reconcile(ctx) },
			"force-stop bb cc|force-restart aa", juntas},
		"separar": {
			func(m *movil) { m.en(tag2, true) }, func(m *movil) { m.u.separa(ctx, "") },
			"force-restart aa|up bb cc", sueltas},
		"agrupada no responde": {
			func(m *movil) {
				m.en(tag2, false)
				m.f.rotaJunta = func(app, _ string) bool { return app == "bb" }
			}, func(m *movil) { m.u.reconcile(ctx) },
			"force-stop bb cc|force-restart aa|force-restart aa|up bb cc", sueltas},
		"cambia una de dentro: se reinicia la unidad y nada más": {
			func(m *movil) { m.en(tag2, true); m.publica(tag3, suiteDe(m), "cc=b") }, func(m *movil) { tick(m.t, m.u) },
			"force-restart aa", juntas},
		"cambia una suelta: la unidad ni se entera": {
			func(m *movil) { m.en(tag2, true); m.publica(tag3, suiteDe(m), "dd=b") }, func(m *movil) { tick(m.t, m.u) },
			"force-restart dd", juntas},
		"cambia la pasarela": {
			func(m *movil) { m.en(tag2, true); m.publica(tag3, suiteDe(m), "gateway=b") }, func(m *movil) { tick(m.t, m.u) },
			"force-stop gateway|start gateway", juntas},
		"no cambia nada": {
			func(m *movil) { m.en(tag2, true); m.publica(tag3, suiteDe(m)) }, func(m *movil) { tick(m.t, m.u) },
			"", juntas},
		"clave de la pasarela nueva: un solo reinicio de todo": {
			func(m *movil) { m.en(tag2, true); os.Remove(m.u.proxyKeyPath()) }, func(m *movil) { m.u.reconcile(ctx) },
			"force-stop gateway|force-restart aa dd|start gateway", juntas},
		"cambia el env de una de dentro": {
			func(m *movil) {
				m.en(tag2, true)
				m.publica(tag3, suiteDe(m))
				toca(m.t, m.u.path("env", "bb.env"))
			}, func(m *movil) { tick(m.t, m.u) },
			"force-restart aa", juntas},
		"una de dentro ya estaba mal": {
			func(m *movil) {
				m.en(tag2, true)
				m.publica(tag3, suiteDe(m))
				m.f.mal["cc"] = true
				m.f.antes = func(string, string) { delete(m.f.mal, "cc") }
			}, func(m *movil) { tick(m.t, m.u) },
			"force-restart aa", juntas},
		"se retira una suelta: se para": {
			func(m *movil) { m.en(tag2, true); m.publica(tag3, m.retirada("dd")) }, func(m *movil) { tick(m.t, m.u) },
			"force-stop gateway|force-stop dd|start gateway", map[string]string{"aa": "aa", "bb": "aa", "cc": "aa"}},
		"un sv restart a mano de una de dentro": {
			func(m *movil) { m.en(tag2, true); m.f.exec(ctx, "sv", "restart", "bb") }, func(m *movil) { m.f.olvida(); tick(m.t, m.u) },
			"force-stop bb", juntas},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := nuevoMovil(t)
			c.prepara(m)
			c.hace(m)
			if got := strings.Join(m.ordenes(), "|"); got != c.quiere {
				t.Errorf("órdenes %q, quiero %q", got, c.quiere)
			}
			m.sano(c.forma)
		})
	}
}

// Nadie se queda sin puerto mientras la pasarela atiende: al reiniciar la unidad por un
// despliegue que también la cambia a ella, para antes que las apps y arranca después.
func TestPasarelaFueraDelCambio(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, true)
	m.publica(tag3, m.lista("aa bb cc dd", suite), "bb=b", "gateway=b")
	tick(t, m.u)
	if got := strings.Join(m.ordenes(), "|"); got != "force-stop gateway|force-restart aa|start gateway" {
		t.Fatalf("%q", got)
	}
}

// separadas son los avisos del historial.
func (m *movil) separadas() (out []string) {
	for _, e := range eventos(m.t, m.u) {
		if e["event"] == "separada" {
			if e["tag"] == "" || e["prev"] != "" {
				m.t.Errorf("evento %v", e)
			}
			out = append(out, e["detail"])
		}
	}
	return out
}

// Una versión que agrupada no responde y separada sí se queda, separada, y se avisa una vez.
func TestSeSeparaYSeQueda(t *testing.T) {
	ctx := context.Background()
	m := nuevoMovil(t)
	m.en(tag1, false)
	m.f.rotaJunta = func(app, _ string) bool { return app == "cc" }
	// La instala el updater de la 2b, que no sabe de unidades y deja todo suelto; el de la 2c
	// la agrupa al arrancar.
	m.en(tag2, false)
	for range 3 {
		if err := m.u.reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		m.updaterNuevo()
	}
	m.sano(sueltas)
	if got := m.separadas(); len(got) != 1 || !strings.Contains(got[0], "cc: ") {
		t.Fatalf("avisos %q", got)
	}
	if len(m.ordenes()) != 4 {
		t.Fatalf("lo intenta otra vez: %q", m.ordenes())
	}

	// La siguiente se prueba agrupada: aquí, en un cambio de versión.
	m.f.rotaJunta = nil
	m.publica(tag3, m.lista("aa bb cc dd", suite), "cc=b")
	tick(t, m.u)
	m.sano(juntas)
	m.f.rotaJunta = func(app, tag string) bool { return app == "cc" && tag == tag4 }
	m.publica(tag4, m.lista("aa bb cc dd", suite), "cc=c")
	tick(t, m.u)
	m.sano(sueltas)
	if m.u.currentTag() != tag4 || eventos(t, m.u)[len(eventos(t, m.u))-1]["tag"] != tag4 || slices.Contains(m.u.descartados(), tag4) || len(m.separadas()) != 1+1 {
		t.Fatalf("%s %q %v", m.u.currentTag(), m.u.descartados(), eventos(t, m.u))
	}
}

// Agrupar escribe scripts y reinicia en el acto lo que ha cambiado. Eso no es motivo para que la
// versión siguiente lo reinicie otra vez: solo toca lo que trae distinto.
func TestScriptRecienEscrito(t *testing.T) {
	m := nuevoMovil(t)
	// La instaló un updater que no sabe de memory_mb: dd va sin su límite.
	m.en(tag2, false)
	os.WriteFile(m.u.path("releases", tag2, "apps.json"), []byte(m.lista(`aa bb cc dd,"memory_mb":64`, suite)), 0o600)
	if err := m.u.reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.ordenes(), "|"); got != "force-stop bb cc|force-restart aa dd" {
		t.Fatalf("%q", got)
	}
	m.f.olvida()
	m.publica(tag3, m.lista(`aa bb cc dd,"memory_mb":64`, suite), "bb=b")
	tick(t, m.u)
	if got := strings.Join(m.ordenes(), "|"); got != "force-restart aa" {
		t.Fatalf("%q", got)
	}
	m.sano(juntas)
	// Si no se puede leer lo que apunta runsv, la hora no se inventa: vale la de sv.
	os.WriteFile(filepath.Join(m.u.cfg.SvDir, "dd", "supervise", "status"), nil, 0o600)
	if _, ok := m.u.arrancado("dd"); ok {
		t.Fatal("se inventa cuándo arrancó")
	}
}

func (m *movil) quiereGrupo(tag string, quiere grupo) {
	m.t.Helper()
	if g := m.u.grupo(tag); g != quiere {
		m.t.Fatalf("%+v, quiero %+v", g, quiere)
	}
}

// Lo que ya ha respondido agrupado no se separa porque un día una app no responda: sería de
// otra cosa, y separar es otro corte.
func TestBienNoSeSepara(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, true)
	os.Remove(filepath.Join(m.u.cfg.SvDir, "aa", "run"))
	m.f.mal["bb"] = true
	if err := m.u.reconcile(context.Background()); err == nil {
		t.Fatal("no dice que bb no responde")
	}
	if en := m.f.en("cc"); en != "aa" || len(m.separadas()) != 0 {
		t.Fatalf("cc en %q", en)
	}
	m.quiereGrupo(tag2, grupo{Bien: true})
}

// Sin PostgreSQL no responde nadie, y no es culpa de la unidad. Se vuelve a mirar en cada
// vuelta, y cuando la base vuelve, queda.
func TestSinBaseNoEsVeredicto(t *testing.T) {
	ctx := context.Background()
	m := nuevoMovil(t)
	m.en(tag2, false)
	caida := errors.New("connection refused")
	m.u.base = func(context.Context) error { return caida }
	todas := []string{"aa", "bb", "cc", "dd"}
	for _, a := range todas {
		m.f.mal[a] = true
	}
	for range interrupciones + 2 {
		if err := m.u.reconcile(ctx); err == nil || !strings.Contains(err.Error(), "PostgreSQL") {
			t.Fatal(err)
		}
		m.updaterNuevo()
	}
	m.u.reconcile(ctx)
	// Montada sí está: en cuanto vuelva la base, sin updater, responde.
	if en := m.f.en("cc"); en != "aa" || m.u.grupo(tag2).Motivo != "" {
		t.Fatalf("cc en %q: %+v", en, m.u.grupo(tag2))
	}
	if err := tick(t, m.u); err == nil {
		t.Fatal("da por buena una versión que no responde")
	}
	m.u.base = func(context.Context) error { return nil }
	clear(m.f.mal)
	m.f.olvida()
	if err := tick(t, m.u); err != nil {
		t.Fatal(err)
	}
	m.sano(juntas)
	m.quiereGrupo(tag2, grupo{Bien: true})
	if len(m.ordenes()) != 0 {
		t.Fatalf("%q", m.ordenes())
	}
}

// Ni si se cae después, mientras se comprueba.
func TestBaseCaeAlComprobar(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, false)
	veces := 0
	m.u.base = func(context.Context) error {
		if veces++; veces > 1 {
			return errors.New("connection refused")
		}
		m.f.mal["bb"] = true
		return nil
	}
	if err := m.u.reconcile(context.Background()); err == nil || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Fatal(err)
	}
	m.quiereGrupo(tag2, grupo{})
	if en := m.f.en("cc"); en != "aa" || !m.u.pendiente {
		t.Fatalf("cc en %q", en)
	}
}

// En un cambio de versión, si no se pueden escribir los servicios no se para nada de lo que
// atiende a alguien: se reinicia lo que hay, y decide la comprobación.
func TestSinEscribirNoPara(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, false)
	mf, err := m.u.manifest(tag2)
	if err != nil {
		t.Fatal(err)
	}
	m.u.disco = func(string) error { return errors.New("no queda espacio") }
	if _, err := m.u.monta(context.Background(), encargo{m: mf, tag: tag2, version: true}, m.u.reparto(mf, false), true); err == nil {
		t.Fatal("no lo dice")
	}
	if got := strings.Join(m.ordenes(), "|"); got != "force-restart aa bb cc dd" {
		t.Fatalf("%q", got)
	}
	// Sin cambio de versión, ni eso.
	m.f.olvida()
	if _, err := m.u.monta(context.Background(), encargo{m: mf, tag: tag2}, m.u.reparto(mf, false), true); err == nil || len(m.ordenes()) != 0 {
		t.Fatalf("%v %q", err, m.ordenes())
	}
}

// Al updater le llega TERM mientras comprueba: tampoco es un veredicto.
func TestTermNoEsVeredicto(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, false)
	ctx, cancel := context.WithCancel(context.Background())
	m.f.rotaJunta = func(string, string) bool { return true }
	m.u.waits.app = 5 * time.Second
	time.AfterFunc(200*time.Millisecond, cancel)
	if err := m.u.reconcile(ctx); err == nil {
		t.Fatal("sin error")
	}
	if g := m.u.grupo(tag2); g.Motivo != "" || g.Bien {
		t.Fatalf("%+v", g)
	}
}

// Un updater que muere siempre al agrupar (la unidad deja al móvil sin memoria, por
// ejemplo) lo deja de intentar.
func TestDosInterrupciones(t *testing.T) {
	ctx := context.Background()
	m := nuevoMovil(t)
	m.en(tag2, false)
	real := m.u.exec
	muertes := 0
	for range 5 {
		m.u.exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if args[0] == "force-restart" {
				muertes++
				panic(muerto{})
			}
			return real(ctx, name, args...)
		}
		if muertes >= interrupciones {
			m.u.exec = real
		}
		func() {
			defer func() { recover() }()
			m.u.reconcile(ctx)
		}()
		m.updaterNuevo()
	}
	m.sano(sueltas)
	if got := m.separadas(); muertes != interrupciones || len(got) != 1 || !strings.Contains(got[0], "se interrumpió") {
		t.Fatalf("%d muertes, %q", muertes, got)
	}
}

// Instalar una versión se interrumpe dos veces, y se vuelve. Al probarla otra vez no va
// separada por aquello: no se ha visto que juntas no vayan. Lo que ya se sabía, sí se recuerda.
func TestInterrumpidaYOtraVez(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		antes  grupo // lo que se sabía de la nueva
		quiere map[string]string
	}{
		"nunca probada":     {quiere: map[string]string{"aa": "bb", "bb": "bb", "cc": "bb", "dd": "dd"}},
		"separada de antes": {grupo{Motivo: "a mano: gasta mucho", Avisada: true}, sueltas},
	} {
		t.Run(name, func(t *testing.T) {
			m := nuevoMovil(t)
			m.en(tag2, true)
			// Con otra anfitriona: hay que montarla, y eso es lo que se cuenta.
			m.publica(tag3, m.lista("aa bb cc dd", `{"name":"suite","apps":["bb","aa","cc"]}`), "cc=b")
			m.u.anotaGrupo(tag3, func(g *grupo) { *g = c.antes })
			real := m.u.exec
			m.u.exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if m.u.currentTag() == tag3 && (args[0] == "up" || slices.Contains(args, "force-restart")) && filepath.Base(args[1]) != gatewayService {
					panic(muerto{})
				}
				return real(ctx, name, args...)
			}
			for range interrupciones {
				func() {
					defer func() { recover() }()
					m.u.tick(ctx)
				}()
				m.updaterNuevo()
			}
			if e := m.u.estado(); m.u.currentTag() != tag3 || e.EnCurso == nil || e.EnCurso.Veces != interrupciones {
				t.Fatalf("no se ha interrumpido: %s %+v", m.u.currentTag(), e.EnCurso)
			}
			m.u.exec = real
			m.u.reconcile(ctx)
			m.sano(juntas)
			if m.u.currentTag() != tag2 || !slices.Contains(m.u.descartados(), tag3) {
				t.Fatalf("no ha vuelto: %s", m.u.currentTag())
			}

			m.updaterNuevo() // sigue el de la versión a la que se ha vuelto
			adelanta(t, m.u)
			if err := tick(t, m.u); err != nil {
				t.Fatal(err)
			}
			if m.u.currentTag() != tag3 {
				t.Fatalf("no la prueba otra vez: sigue %s", m.u.currentTag())
			}
			m.sano(c.quiere)
			if got := m.separadas(); len(got) != 0 {
				t.Fatalf("avisos %q", got)
			}
		})
	}
}

// Si no se puede apuntar que se va a agrupar, no se empieza: se repetiría sin fin. Lo que
// hay sigue en marcha.
func TestSinEstadoNoAgrupa(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, false)
	m.u.disco = func(path string) error {
		if filepath.Base(path) == "updater.json" {
			return errors.New("no queda espacio")
		}
		return nil
	}
	if err := m.u.reconcile(context.Background()); err == nil || len(m.ordenes()) != 0 {
		t.Fatalf("%v %q", err, m.ordenes())
	}
	m.u.disco = func(string) error { return nil }
	tick(t, m.u)
	m.sano(juntas)
}

// sv down lo pone alguien que quiere el servicio parado (para restaurar sus datos). Dura
// más de una vuelta, y no lo levanta que haya otra cosa por arreglar.
func TestParadaAMano(t *testing.T) {
	ctx := context.Background()
	m := nuevoMovil(t)
	m.en(tag2, true)
	m.f.exec(ctx, "sv", "down", "dd")
	m.f.olvida()
	for range 2 {
		tick(t, m.u)
	}
	escribe(t, filepath.Join(m.u.cfg.SvDir, "aa", "run"), "#!/bin/sh\n# otra cosa\n")
	tick(t, m.u)
	if got := m.ordenes(); len(got) != 0 || m.f.version("dd") != "" {
		t.Fatalf("%q", got)
	}
	m.f.exec(ctx, "sv", "up", "dd")
	tick(t, m.u)
	m.sano(juntas)

	// Parar la anfitriona es parar la unidad.
	m.f.exec(ctx, "sv", "down", "aa")
	m.f.olvida()
	tick(t, m.u)
	if got := m.ordenes(); len(got) != 0 {
		t.Fatalf("%q", got)
	}
}

// Una app apagada por una persona sale de la unidad en la vuelta siguiente, y vuelve a ella
// al quitar el down. Los ficheros de quien no la usa no se tocan.
func TestApagaYEnciende(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, true)
	for app, sinElla := range map[string]map[string]string{
		"bb": {"aa": "aa", "cc": "aa", "dd": "dd"},
		"aa": {"bb": "bb", "cc": "bb", "dd": "dd"},
		"dd": {"aa": "aa", "bb": "aa", "cc": "aa"},
	} {
		down := filepath.Join(m.u.cfg.SvDir, app, "down")
		m.apaga(app)
		m.f.exec(context.Background(), "sv", "down", app)
		if err := tick(t, m.u); err != nil {
			t.Fatal(app, err)
		}
		m.sano(sinElla)
		if b, err := os.ReadFile(down); err != nil || len(b) != 0 {
			t.Fatalf("cambia el down de una persona: %q %v", b, err)
		}
		os.Remove(down)
		m.f.exec(context.Background(), "sv", "up", app) // «sv-enable»
		if err := tick(t, m.u); err != nil {
			t.Fatal(app, err)
		}
		m.sano(juntas)
	}
}

// Una app retirada deja de correr y sus datos se quedan. Quitar «retired» la trae de vuelta.
func TestRetiraYVuelve(t *testing.T) {
	for _, app := range []string{"cc", "dd"} {
		m := nuevoMovil(t)
		m.en(tag2, true)
		datos, envf := m.u.path("data", app, "x"), m.u.path("env", app+".env")
		escribe(t, datos, "suyo")
		m.publica(tag3, m.retirada(app))
		tick(t, m.u)
		sin := map[string]string{"aa": "aa", "bb": "aa", "cc": "aa", "dd": "dd"}
		delete(sin, app)
		m.sano(sin)
		for _, p := range []string{datos, envf, filepath.Join(m.u.cfg.SvDir, app, "run")} {
			if _, err := os.Stat(p); err != nil {
				t.Errorf("borra algo de la retirada: %v", err)
			}
		}
		m.updaterNuevo()
		m.publica(tag4, m.lista("aa bb cc dd", suite))
		tick(t, m.u)
		m.sano(juntas)
	}
}

// Una retirada que nunca ha estado aquí no crea nada.
func TestRetiradaNueva(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, true)
	m.publica(tag3, m.lista(`aa bb cc dd ee,"retired":true`, suite))
	tick(t, m.u)
	m.sano(juntas)
	for _, p := range []string{filepath.Join(m.u.cfg.SvDir, "ee"), m.u.path("data", "ee")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("crea %s", p)
		}
	}
}

func TestSepararYAgrupar(t *testing.T) {
	ctx := context.Background()
	m := nuevoMovil(t)
	m.en(tag2, true)
	if err := m.u.separa(ctx, "gasta mucho"); err != nil {
		t.Fatal(err)
	}
	m.sano(sueltas)
	if got := m.separadas(); len(got) != 1 || got[0] != "a mano: gasta mucho" {
		t.Fatalf("%q", got)
	}
	// Dura: ni las vueltas ni otro updater la agrupan.
	m.f.olvida()
	m.updaterNuevo()
	m.u.reconcile(ctx)
	tick(t, m.u)
	if err := m.u.separa(ctx, ""); err == nil || len(m.ordenes()) != 0 {
		t.Fatalf("%v %q", err, m.ordenes())
	}
	m.sano(sueltas)

	m.f.rotaJunta = func(app, _ string) bool { return app == "bb" }
	if err := m.u.agrupa(ctx); err == nil || !strings.Contains(err.Error(), "bb: ") {
		t.Fatal(err)
	}
	m.sano(sueltas)
	m.f.rotaJunta = nil
	if err := m.u.agrupa(ctx); err != nil {
		t.Fatal(err)
	}
	m.sano(juntas)

	if err := m.u.switchTo(tag1); err != nil {
		t.Fatal(err)
	}
	for _, f := range []func() error{func() error { return m.u.separa(ctx, "") }, func() error { return m.u.agrupa(ctx) }} {
		if err := f(); err == nil || !strings.Contains(err.Error(), "no agrupa ninguna app") {
			t.Fatal(err)
		}
	}
}

// Alguien ha apuntado current a mano a una versión sin unidades. El updater que está en marcha
// aún es el de esta: antes de ceder el sitio al otro, lo deja todo suelto.
func TestCedeSuelto(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, true)
	if err := m.u.switchTo(tag1); err != nil {
		t.Fatal(err)
	}
	if sale, err := m.u.tick(context.Background()); !sale || err != nil {
		t.Fatal(sale, err)
	}
	if err := m.invariantes([]string{"aa", "bb", "cc", "dd"}); err != nil {
		t.Fatal(err)
	}
	m.sano(sueltas)
	m.f.apagon(false)
	m.updaterNuevo()
	m.sano(sueltas)
}

// Lo que se sabe de las versiones que ya no están se olvida.
func TestPodaGrupos(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, true)
	m.u.anotaGrupo("v0", func(g *grupo) { g.Bien = true })
	m.u.podaGrupos()
	if g := m.u.estado().Grupos; len(g) != 1 || g[tag2] == nil {
		t.Fatalf("%v", g)
	}
}

// Un updater de antes no conoce «grupos» y lo borra al escribir el estado; y si lee un estado
// de este, no se queja.
func TestEstadoDeAntes(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, true)
	b, _ := os.ReadFile(m.u.path("state", "updater.json"))
	var viejo struct {
		Anterior string            `json:"anterior,omitempty"`
		EnCurso  *cambio           `json:"en_curso,omitempty"`
		Suelo    string            `json:"suelo,omitempty"`
		Fallos   map[string]*fallo `json:"fallos,omitempty"`
	}
	if err := json.Unmarshal(b, &viejo); err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(viejo)
	escribe(t, m.u.path("state", "updater.json"), string(b))
	if err := m.u.reconcile(context.Background()); err != nil || len(m.ordenes()) != 0 {
		t.Fatalf("%v %q", err, m.ordenes())
	}
	m.sano(juntas)
}

// Con la unidad, una petición larga que está a medias acaba: la pasarela la espera antes de
// que se paren las apps.
func TestPeticionLargaConUnidad(t *testing.T) {
	m := nuevoMovil(t)
	m.en(tag2, true)
	dentro, sigue := make(chan struct{}), make(chan struct{})
	m.f.atiende[gatewayService] = func(w http.ResponseWriter, r *http.Request) {
		close(dentro)
		<-sigue
		io.WriteString(w, "entera")
	}
	m.f.apagon(false)
	m.updaterNuevo()
	res := make(chan string, 1)
	go func() {
		r, err := http.Get("http://" + m.u.cfg.GatewayAddr + "/larga")
		if err != nil {
			res <- err.Error()
			return
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		res <- string(b)
	}()
	<-dentro
	m.f.atiende[gatewayService] = nil
	m.publica(tag3, m.lista("aa bb cc dd", suite), "bb=b", "gateway=b")
	time.AfterFunc(300*time.Millisecond, func() { close(sigue) })
	tick(t, m.u)
	if got := <-res; got != "entera" {
		t.Fatalf("%q", got)
	}
	m.sano(juntas)
}
