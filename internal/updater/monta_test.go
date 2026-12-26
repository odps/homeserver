package updater

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/builds"
	"homeserver/platform/servicios"
)

// Un móvil con unidades. Las releases, sin decir otra cosa:
//
//	tag1  una app por proceso, como la 2a y la 2b: su hs no sabe de unidades
//	tag2  «suite» con aa, bb y cc; dd va suelta
type movil struct {
	t       *testing.T
	u       *updater
	f       *runitFalso
	gh      *ghFalso
	puertos map[string]int
}

const suite = `{"name":"suite","memory_mb":192,"apps":["aa","bb","cc"]}`

func nuevoMovil(t *testing.T) *movil {
	t.Helper()
	if err := os.Symlink("x", filepath.Join(t.TempDir(), "enlace")); err != nil {
		t.Skip("este sistema no deja crear enlaces simbólicos (Windows sin permisos):", err)
	}
	dir := t.TempDir()
	pasarela, _ := dirLibre(t)
	u := newUpdater(config{SrvDir: filepath.Join(dir, "srv"), SvDir: filepath.Join(dir, "sv"), Prefix: "/pfx", GatewayAddr: pasarela},
		slog.New(slog.DiscardHandler))
	u.claves = nil
	u.waits = waits{app: 150 * time.Millisecond, node: time.Second, gateway: time.Second,
		service: 150 * time.Millisecond, steady: 5 * time.Second, poll: 5 * time.Millisecond, base: 50 * time.Millisecond}
	m := &movil{t: t, u: u, f: nuevoRunit(t, u), gh: &ghFalso{}, puertos: map[string]int{}}
	m.f.sonHS()
	m.f.puertos = map[string][]string{gatewayService: {pasarela}}
	for _, n := range []string{"aa", "bb", "cc", "dd", "ee"} {
		addr, port := dirLibre(t)
		m.puertos[n], m.f.puertos[n], m.f.binario[n] = port, []string{addr}, hsBin
		escribe(t, u.path("env", n+".env"), "DATABASE_URL=x\n")
	}
	escribe(t, u.path("env", "gateway.env"), "GATEWAY_PASSWORD_HASH='$argon2id$x'\n")
	for _, n := range []string{"aa", "bb", "cc", "dd", "netwatch", gatewayService, "tailscale_web"} {
		escribe(t, filepath.Join(u.cfg.SvDir, n, "supervise", "ok"), "")
	}
	m.f.sinUnidades = func(tag string) bool { return tag == tag1 }
	m.f.tag = u.currentTag
	u.exec, u.running, u.args = m.f.exec, m.f.running, m.f.cmdline
	u.base = func(context.Context) error { return nil }
	u.prueba = func(context.Context, string, string) ([]byte, error) { return nil, nil }
	u.http.Transport = m.gh
	m.pon(tag1, m.lista("aa bb cc dd"), "updater=viejo")
	m.pon(tag2, m.lista("aa bb cc dd", suite))
	if _, err := u.ensureProxyKey(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, n := range m.f.corren() {
			m.f.para(n)
		}
		for _, port := range m.puertos {
			puertosDados.Delete(port)
		}
	})
	return m
}

// lista es un apps.json. Una app puede llevar detrás lo que se le añade: «aa,"retired":true».
func (m *movil) lista(apps string, units ...string) string {
	var out []string
	for _, a := range strings.Fields(apps) {
		name, mas, _ := strings.Cut(a, ",")
		if mas != "" {
			mas = "," + mas
		}
		out = append(out, fmt.Sprintf(`{"name":%q,"port":%d%s}`, name, m.puertos[name], mas))
	}
	return fmt.Sprintf(`{"apps":[%s],"units":[%s],"services":["netwatch","gateway","tailscale_web"]}`, strings.Join(out, ","), strings.Join(units, ","))
}

func (m *movil) ficheros(tag, lista string, cambia ...string) map[string]string {
	return map[string]string{"apps.json": lista, "VERSION": tag + "\n", builds.FileName: buildsJSON(m.t, huellas(cambia...)),
		"bin/hs": "hs de " + tag, "bin/updater": "-> hs", "bin/tailscaled": "tailscaled"}
}

// pon deja una release en releases/.
func (m *movil) pon(tag, lista string, cambia ...string) {
	m.t.Helper()
	if err := os.MkdirAll(m.u.path("releases", tag, "bin"), 0o755); err != nil {
		m.t.Fatal(err)
	}
	for name, body := range m.ficheros(tag, lista, cambia...) {
		p := m.u.path("releases", tag, filepath.FromSlash(name))
		if to, ok := strings.CutPrefix(body, "-> "); ok {
			if err := os.Symlink(to, p); err != nil {
				m.t.Fatal(err)
			}
			continue
		}
		escribe(m.t, p, body)
	}
}

// publica deja una release en GitHub.
func (m *movil) publica(tag, lista string, cambia ...string) {
	m.t.Helper()
	m.gh.publica(tag, tgz(m.t, m.ficheros(tag, lista, cambia...)))
}

// en deja el móvil con esa release en marcha y sana, como la dejó un updater: el de antes, una
// app por proceso; este, agrupada.
func (m *movil) en(tag string, agrupada bool) {
	m.t.Helper()
	if err := m.u.switchTo(tag); err != nil {
		m.t.Fatal(err)
	}
	mf, err := m.u.manifest(tag)
	if err != nil {
		m.t.Fatal(err)
	}
	if _, err := m.u.escribe(m.u.reparto(mf, !agrupada)); err != nil {
		m.t.Fatal(err)
	}
	if agrupada {
		m.u.anotaGrupo(tag, func(g *grupo) { g.Bien = true })
	}
	m.f.apagon(false)
	m.updaterNuevo()
	m.f.olvida()
	m.gh.publica(tag, nil) // es la última que hay
}

// ordenes son las de sv que han hecho algo: al arrancar siempre se da «up gateway», por si el
// updater anterior murió con ella parada.
func (m *movil) ordenes() []string {
	return slices.DeleteFunc(m.f.hechas(), func(o string) bool { return o == "up "+gatewayService })
}

// updaterNuevo es el que arranca runit cuando muere el que había: no recuerda nada.
func (m *movil) updaterNuevo() {
	m.f.ponUpdater()
	m.u.pendiente, m.u.claveNueva, m.u.etag, m.u.last = false, false, "", nil
}

// junto y suelto comprueban la forma, y que todo está sano.
func (m *movil) sano(forma map[string]string) {
	m.t.Helper()
	if err := m.mal(forma); err != nil {
		m.t.Fatal(err)
	}
}

// mal dice qué no está como tiene que estar en la release activa. forma, si no es nil, es en
// qué servicio tiene que atender cada app; las que no están, en ninguno.
func (m *movil) mal(forma map[string]string) error {
	tag := m.u.currentTag()
	mf, err := m.u.manifest(tag)
	if err != nil {
		return err
	}
	g := m.u.grupo(tag)
	r := m.u.reparto(mf, separada(mf, g))
	en := servicioDe(r)
	if forma != nil && !maps.Equal(forma, en) {
		return fmt.Errorf("reparto %v, quiero %v (%+v)", en, forma, g)
	}
	if err := m.u.checkAll(context.Background(), mf, tag, r, seleccion{}); err != nil {
		return err
	}
	if !m.u.enDisco(r) {
		return errors.New("el disco no está como toca")
	}
	corren := []string{gatewayService, "netwatch", "self", "tailscale_web"}
	for _, s := range r {
		if s.va {
			corren = append(corren, s.name)
		}
	}
	slices.Sort(corren)
	if got := m.f.corren(); !slices.Equal(got, corren) {
		return fmt.Errorf("corren %q, quiero %q", got, corren)
	}
	for _, a := range mf.Apps {
		if got := m.f.en(a.Name); got != en[a.Name] {
			return fmt.Errorf("%s atiende en %q, quiero %q", a.Name, got, en[a.Name])
		}
	}
	if s := m.u.estado(); s.EnCurso != nil || g.Veces != 0 {
		return fmt.Errorf("a medias: %+v %+v", s.EnCurso, g)
	}
	return nil
}

var (
	juntas  = map[string]string{"aa": "aa", "bb": "aa", "cc": "aa", "dd": "dd"}
	sueltas = map[string]string{"aa": "aa", "bb": "bb", "cc": "cc", "dd": "dd"}
)

func (m *movil) retirada(app string) string {
	return m.lista(strings.Replace("aa bb cc dd", app, app+`,"retired":true`, 1), suite)
}

// apaga deja el fichero down de una app como lo pondría una persona.
func (m *movil) apaga(app string) { escribe(m.t, filepath.Join(m.u.cfg.SvDir, app, "down"), "") }

// invariantes mira en el disco I1 e I2 (monta.go) para esas apps.
func (m *movil) invariantes(apps []string) error {
	mf, err := m.u.manifest(m.u.currentTag())
	if err != nil {
		return err
	}
	en := map[string]bool{} // las que arrancaría runit solo
	for _, s := range mf.Apps {
		b, err := os.ReadFile(filepath.Join(m.u.cfg.SvDir, s.Name, "run"))
		if err != nil || servicios.State(m.u.cfg.SvDir, s.Name) != servicios.Up {
			continue
		}
		_, lista, junta := strings.Cut(strings.TrimSpace(string(b)), "--apps=")
		if !junta {
			en[s.Name] = true
			continue
		}
		if len(mf.Units) == 0 {
			return fmt.Errorf("I1: %s está activa y %s lleva el script de una unidad", m.u.currentTag(), s.Name)
		}
		for x := range strings.SplitSeq(lista, ",") {
			app, _, _ := strings.Cut(x, ":")
			en[app] = true
		}
	}
	for _, a := range apps {
		if !en[a] {
			return fmt.Errorf("I2: a %s no la arrancaría nadie", a)
		}
	}
	return nil
}

// recorrido es una fila de TestCortes.
type recorrido struct {
	prepara func(m *movil)
	hace    func(m *movil)
	apps    []string // las que no pueden faltar en ningún momento
	// acaba es la forma en cada release en la que se puede acabar; nil, cualquiera.
	acaba map[string]map[string]string
	// mano es una orden a mano: si no llega ni a apuntarse, no ha pasado nada.
	mano bool
}

// TestCortes corta cada recorrido antes de cada escritura en el disco y de cada orden de sv: con
// kill -9 al updater, sin luz, y con el disco lleno desde ahí. Es la tabla de cortes de la
// que habla escribe. En cada punto se miran los invariantes en el disco; tras un apagón, que
// responda todo antes de que arranque ningún updater; y cuando arranca el siguiente, que
// todo acaba sano y con la forma que toca.
func TestCortes(t *testing.T) {
	ctx := context.Background()
	todas := []string{"aa", "bb", "cc", "dd"}
	var filas sync.WaitGroup
	defer filas.Wait()
	aLaVez := make(chan struct{}, 24)
	for name, c := range map[string]recorrido{
		"1 y 2: 2b cambió current a 2c y murió": {
			prepara: func(m *movil) {
				m.en(tag1, false)
				m.u.anota(func(s *estado) { s.EnCurso = &cambio{De: tag1, A: tag2, Veces: 1} })
				m.u.switchTo(tag2)
				m.gh.publica(tag2, nil)
			},
			hace: func(m *movil) { m.updaterNuevo(); m.u.reconcile(ctx) }, apps: todas,
			acaba: map[string]map[string]string{tag2: juntas, tag1: sueltas}, // a la segunda, vuelve
		},
		"1: y no responde de ninguna forma": {
			prepara: func(m *movil) {
				m.en(tag1, false)
				m.f.rota = func(app, tag string) bool { return app == "cc" && tag == tag2 }
				m.u.anota(func(s *estado) { s.EnCurso = &cambio{De: tag1, A: tag2, Veces: 1} })
				m.u.switchTo(tag2)
				m.gh.publica(tag2, nil)
			},
			hace: func(m *movil) { m.updaterNuevo(); m.u.reconcile(ctx) }, apps: todas,
			acaba: map[string]map[string]string{tag1: sueltas},
		},
		"1: y falla una suelta, así que vuelve sin separar": {
			prepara: func(m *movil) {
				m.en(tag1, false)
				escribe(m.t, m.u.path("releases", tag2, builds.FileName), buildsJSON(m.t, huellas("dd=b")))
				m.f.rota = func(app, tag string) bool { return app == "dd" && tag == tag2 }
				m.u.anota(func(s *estado) { s.EnCurso = &cambio{De: tag1, A: tag2, Veces: 1} })
				m.u.switchTo(tag2)
				m.gh.publica(tag2, nil)
			},
			hace: func(m *movil) { m.updaterNuevo(); m.u.reconcile(ctx) }, apps: todas,
			acaba: map[string]map[string]string{tag1: sueltas},
		},
		"3 a 7: agrupar lo recién instalado": {
			prepara: func(m *movil) { m.en(tag2, false) },
			hace:    func(m *movil) { m.u.reconcile(ctx) }, apps: todas,
			acaba: map[string]map[string]string{tag2: juntas},
		},
		"7 a 11: agrupada no responde": {
			prepara: func(m *movil) {
				m.en(tag2, false)
				m.f.rotaJunta = func(app, _ string) bool { return app == "cc" }
			},
			hace: func(m *movil) { m.u.reconcile(ctx) }, apps: todas,
			acaba: map[string]map[string]string{tag2: sueltas},
		},
		"9 a 11: separar a mano": {
			mano:    true,
			prepara: func(m *movil) { m.en(tag2, true) },
			hace:    func(m *movil) { m.u.separa(ctx, "prueba") }, apps: todas,
			acaba: map[string]map[string]string{tag2: sueltas},
		},
		"agrupar a mano": {
			mano: true,
			prepara: func(m *movil) {
				m.en(tag2, false)
				m.u.anotaGrupo(tag2, func(g *grupo) { *g = grupo{Motivo: "x", Avisada: true} })
			},
			hace: func(m *movil) { m.u.agrupa(ctx) }, apps: todas,
			acaba: map[string]map[string]string{tag2: juntas},
		},
		"12: 2c a 2c'": {
			prepara: func(m *movil) {
				m.en(tag2, true)
				m.publica(tag3, m.lista("aa bb cc dd", suite), "bb=b", "gateway=b")
			},
			hace: func(m *movil) { tick(m.t, m.u) }, apps: todas,
			acaba: map[string]map[string]string{tag3: juntas},
		},
		"12: 2c a una 2c' que no va, y vuelve": {
			prepara: func(m *movil) {
				m.en(tag2, true)
				m.publica(tag3, m.lista("aa bb cc dd", suite), "bb=b")
				m.f.rota = func(app, tag string) bool { return app == "bb" && tag == tag3 }
			},
			hace: func(m *movil) { tick(m.t, m.u) }, apps: todas,
			acaba: map[string]map[string]string{tag2: juntas},
		},
		"13 a 17: volver de 2c a 2b": {
			prepara: func(m *movil) { m.en(tag2, true) },
			hace:    func(m *movil) { m.u.volver(ctx, tag1, "x") }, apps: todas,
			acaba: map[string]map[string]string{tag1: sueltas, tag2: juntas},
		},
		"volver a una 2b que no va, y sigue la 2c": {
			prepara: func(m *movil) {
				m.en(tag2, true)
				m.f.rota = func(app, tag string) bool { return app == "dd" && tag == tag1 }
			},
			hace: func(m *movil) { m.u.volver(ctx, tag1, "x") }, apps: todas,
			acaba: map[string]map[string]string{tag2: juntas},
		},
		"20: se retira una de dentro": {
			prepara: func(m *movil) { m.en(tag2, true); m.publica(tag3, m.retirada("bb")) },
			hace:    func(m *movil) { tick(m.t, m.u) }, apps: []string{"aa", "cc", "dd"},
			acaba: map[string]map[string]string{tag3: {"aa": "aa", "cc": "aa", "dd": "dd"}},
		},
		"20: se retira una suelta": {
			prepara: func(m *movil) { m.en(tag2, true); m.publica(tag3, m.retirada("dd")) },
			hace:    func(m *movil) { tick(m.t, m.u) }, apps: []string{"aa", "bb", "cc"},
			acaba: map[string]map[string]string{tag3: {"aa": "aa", "bb": "aa", "cc": "aa"}},
		},
		"21: se retira la anfitriona": {
			prepara: func(m *movil) { m.en(tag2, true); m.publica(tag3, m.retirada("aa")) },
			hace:    func(m *movil) { tick(m.t, m.u) }, apps: []string{"bb", "cc", "dd"},
			acaba: map[string]map[string]string{tag3: {"bb": "bb", "cc": "bb", "dd": "dd"}},
		},
		"21: vuelve la anfitriona retirada": {
			prepara: func(m *movil) {
				m.pon(tag3, m.retirada("aa"))
				m.en(tag3, true)
				m.publica(tag4, m.lista("aa bb cc dd", suite))
			},
			hace: func(m *movil) { tick(m.t, m.u) }, apps: []string{"bb", "cc", "dd"},
			acaba: map[string]map[string]string{tag4: juntas},
		},
		"21: la anfitriona sale a su proceso": {
			prepara: func(m *movil) {
				m.en(tag2, true)
				m.publica(tag3, m.lista("aa bb cc dd", `{"name":"suite","apps":["bb","cc"]}`))
			},
			hace: func(m *movil) { tick(m.t, m.u) }, apps: todas,
			acaba: map[string]map[string]string{tag3: {"aa": "aa", "bb": "bb", "cc": "bb", "dd": "dd"}},
		},
		"21: entra otra delante": {
			prepara: func(m *movil) {
				m.en(tag2, true)
				m.publica(tag3, m.lista("aa bb cc dd", `{"name":"suite","apps":["dd","aa","bb","cc"]}`))
			},
			hace: func(m *movil) { tick(m.t, m.u) }, apps: todas,
			acaba: map[string]map[string]string{tag3: {"aa": "dd", "bb": "dd", "cc": "dd", "dd": "dd"}},
		},
		"21: delante, una app nueva": {
			prepara: func(m *movil) {
				m.en(tag2, true)
				m.publica(tag3, m.lista("ee aa bb cc dd", `{"name":"suite","apps":["ee","aa","bb","cc"]}`))
			},
			hace: func(m *movil) { tick(m.t, m.u) }, apps: todas,
			acaba: map[string]map[string]string{tag3: {"aa": "ee", "bb": "ee", "cc": "ee", "ee": "ee", "dd": "dd"}},
		},
		"21: una persona apaga la anfitriona": {
			prepara: func(m *movil) { m.en(tag2, true); m.apaga("aa") },
			// Hasta que arranca el updater, tras un corte de luz no la levantaría nadie.
			hace:  func(m *movil) { m.updaterNuevo(); m.u.reconcile(ctx) },
			acaba: map[string]map[string]string{tag2: {"bb": "bb", "cc": "bb", "dd": "dd"}},
		},
		"una persona apaga una de dentro": {
			prepara: func(m *movil) { m.en(tag2, true); m.apaga("bb") },
			hace:    func(m *movil) { tick(m.t, m.u) }, apps: []string{"aa", "cc", "dd"},
			acaba: map[string]map[string]string{tag2: {"aa": "aa", "cc": "aa", "dd": "dd"}},
		},
	} {
		// Casi todo es esperar: van muchos a la vez, más que los que dejaría t.Parallel.
		filas.Go(func() {
			t.Run(name, func(t *testing.T) {
				var puntos int
				t.Run("sin cortar", func(t *testing.T) { puntos = c.corta(t, 0, "") })
				var cortes sync.WaitGroup
				defer cortes.Wait()
				for n := 1; n <= puntos; n++ {
					for _, modo := range []string{"kill", "luz", "disco lleno"} {
						cortes.Go(func() {
							aLaVez <- struct{}{}
							defer func() { <-aLaVez }()
							t.Run(fmt.Sprintf("%d %s", n, modo), func(t *testing.T) { c.corta(t, n, modo) })
						})
					}
				}
			})
		})
	}
}

// corta hace el recorrido hasta el punto n, y dice por cuántos ha pasado. Con 0, entero.
func (c recorrido) corta(t *testing.T, n int, modo string) (puntos int) {
	ctx := context.Background()
	m := nuevoMovil(t)
	m.f.runsvdir()
	c.prepara(m)
	muerta := false // lo que haga un updater muerto (los defer) no cuenta
	real := m.u.exec
	punto := func(que string) error {
		if muerta {
			return errors.New("ya está muerto")
		}
		if err := m.invariantes(c.apps); err != nil {
			t.Errorf("antes de %s: %v", que, err)
		}
		switch puntos++; {
		case n == 0 || puntos < n:
		case modo != "disco lleno":
			muerta = true
			t.Log("muere antes de", que)
			panic(muerto{})
		case strings.HasPrefix(que, "/"): // un fichero, y no una orden de sv
			return errors.New("no queda espacio")
		}
		return nil
	}
	m.u.disco = punto
	m.u.exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "sv" && args[0] != "status" {
			if err := punto(strings.Join(args, " ")); err != nil {
				return nil, err
			}
		}
		return real(ctx, name, args...)
	}
	func() {
		defer func() {
			if v := recover(); v != nil && v != any(muerto{}) {
				panic(v)
			}
		}()
		c.hace(m)
	}()
	m.u.exec, m.u.disco = real, func(string) error { return nil }

	if modo == "luz" {
		m.f.apagon(n%2 == 0)
	}
	if modo == "luz" || modo == "disco lleno" {
		for _, a := range c.apps {
			rota := m.f.rotaJunta != nil || m.f.rota != nil && m.f.rota(a, m.u.currentTag())
			if m.f.en(a) == "" && !rota {
				t.Errorf("sin que el updater haga nada, %s no responde", a)
			}
		}
		if m.f.version(gatewayService) == "" {
			t.Error("la pasarela no está en marcha")
		}
	}
	if muerta {
		m.updaterNuevo()
		m.u.reconcile(ctx)
	}
	for range 3 { // a la primera puede tocarle ceder
		if sale, _ := m.u.tick(ctx); sale {
			m.updaterNuevo()
			m.u.reconcile(ctx)
		}
	}
	forma, ok := c.acaba[m.u.currentTag()]
	// Con el disco lleno se puede seguir en la que había, hasta que toque otra vez.
	if !ok && modo != "disco lleno" {
		t.Fatalf("acaba en %s: %v", m.u.currentTag(), eventos(t, m.u))
	}
	if c.mano && n == 1 {
		forma = nil
	}
	m.sano(forma)
	// Y ya no hay nada que hacer.
	m.f.olvida()
	if err := tick(t, m.u); err != nil || len(m.f.hechas()) != 0 {
		t.Fatalf("la vuelta siguiente: %v %q", err, m.f.hechas())
	}
	return puntos
}
