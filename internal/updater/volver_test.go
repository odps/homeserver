package updater

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"homeserver/platform/firma"
)

// instala publica tag, firmada si hay clave, y espera que quede activa.
func instala(t *testing.T, u *updater, f *runitFalso, g *ghFalso, k *clave, tag string, pkg []byte) {
	t.Helper()
	g.publica(tag, pkg)
	if k != nil {
		g.firma(t, *k, nil)
	}
	if err := tick(t, u); err != nil {
		t.Fatal(err)
	}
	quiereActiva(t, u, f, tag)
	u.inicio = tag // el updater nuevo
}

// Con firmas, volver a una instalada funciona, dura hasta que hay una más nueva y
// no abre la puerta a republicar las de en medio.
func TestVolver(t *testing.T) {
	for _, firmas := range []bool{true, false} {
		t.Run(fmt.Sprint("con firmas ", firmas), func(t *testing.T) {
			u, f, g, pkg := conGitHub(t)
			var k *clave
			if firmas {
				c := nuevaClave("actual")
				k, u.claves = &c, []firma.PublicKey{c.pub}
			}
			instala(t, u, f, g, k, tag2, pkg("2"))
			instala(t, u, f, g, k, tag3, pkg("3"))

			ctx := context.Background()
			for _, malo := range []string{tag3, tag4, "../releases/" + tag2, ""} {
				if err := u.volver(ctx, malo, ""); err == nil {
					t.Errorf("vuelve a %q", malo)
				}
			}
			quiereActiva(t, u, f, tag3)
			if err := u.volver(ctx, tag2, "Agenda no abre"); err != nil {
				t.Fatal(err)
			}
			quiereActiva(t, u, f, tag2)
			ev := eventos(t, u)
			if e := ev[len(ev)-1]; e["event"] != "desplegada" || e["tag"] != tag2 || e["prev"] != tag3 || !strings.Contains(e["detail"], "Agenda no abre") {
				t.Fatalf("evento %v", e)
			}
			// También donde lo leen los updaters de antes: es lo que corre tras volver.
			if b, _ := os.ReadFile(u.path("state", "bad")); string(b) != tag3+"\n" {
				t.Fatalf("state/bad: %q", b)
			}

			// GitHub sigue diciendo que la última es tag3: ni se instala ni se avisa.
			f.olvida()
			for range 3 {
				adelanta(t, u)
				if err := tick(t, u); err != nil || len(f.hechas()) != 0 || len(eventos(t, u)) != len(ev) {
					t.Fatalf("%v, órdenes %q", err, f.hechas())
				}
			}
			quiereActiva(t, u, f, tag2)

			if firmas {
				// Aunque se borre state/bad, con firmas no se vuelve a la que se dejó.
				os.Remove(u.path("state", "bad"))
				if err := tick(t, u); err == nil || !strings.Contains(err.Error(), "no es más nueva que "+tag3) {
					t.Fatalf("reinstala la que se dejó: %v", err)
				}
			}

			// Se puede deshacer a mano, y una más nueva entra sola.
			if err := u.volver(ctx, tag3, "ya está"); err != nil {
				t.Fatal(err)
			}
			quiereActiva(t, u, f, tag3)
			if err := u.volver(ctx, tag2, ""); err != nil {
				t.Fatal(err)
			}
			instala(t, u, f, g, k, tag4, pkg("4"))
		})
	}
}

// Sin firmas sigue valiendo la forma de siempre, también después de usar volver.
func TestVolverYRepublicarSinFirmas(t *testing.T) {
	u, f, g, pkg := conGitHub(t)
	instala(t, u, f, g, nil, tag2, pkg("2"))
	instala(t, u, f, g, nil, tag3, pkg("3"))
	if err := u.volver(context.Background(), tag1, ""); err != nil {
		t.Fatal(err)
	}
	instala(t, u, f, g, nil, tag2, pkg("2"))
}

// Si la versión a la que se vuelve no responde, se queda la que había, y no queda
// descartada: la próxima vez puede ir bien.
func TestVolverFallido(t *testing.T) {
	u, f, g, pkg := conGitHub(t)
	instala(t, u, f, g, nil, tag2, pkg("2"))
	f.rota = func(s, tag string) bool { return s == "bb" && tag == tag1 }
	if err := u.volver(context.Background(), tag1, "x"); err == nil || !strings.Contains(err.Error(), "sigue "+tag2+" y responde") {
		t.Fatalf("%v", err)
	}
	quiereActiva(t, u, f, tag2)
	ev := eventos(t, u)
	if e := ev[len(ev)-1]; e["event"] != "descartada" || e["tag"] != tag1 {
		t.Fatalf("evento %v", e)
	}
	if u.isBad(tag1) || u.isBad(tag2) || u.estado().EnCurso != nil {
		t.Fatalf("estado %+v, descartadas %q", u.estado(), u.descartados())
	}
}

// Tras volver a mano, el servicio cede el sitio al updater de la versión activa; si
// alguien está cambiando de versión, no hace nada.
func TestServicioTrasVolver(t *testing.T) {
	u, f, g, pkg := conGitHub(t)
	instala(t, u, f, g, nil, tag2, pkg("2"))
	if runtime.GOOS != "windows" {
		suelta, err := u.bloquea(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		g.publica(tag3, pkg("3"))
		if err := tick(t, u); err != nil || u.currentTag() != tag2 {
			t.Fatalf("despliega con el cerrojo de otro: %v", err)
		}
		suelta()
	}
	g.publica(tag2, pkg("2"))
	if err := u.volver(context.Background(), tag1, ""); err != nil {
		t.Fatal(err)
	}
	escribe(t, u.path("releases", tag1, "bin", "updater"), "otro")
	if sale, err := u.tick(context.Background()); err != nil || !sale {
		t.Fatalf("no cede el sitio: %v %v", sale, err)
	}
	quiereActiva(t, u, f, tag1)
}

// Una versión que no responde se prueba otra vez más tarde, y a la segunda no más.
func TestDescarteConCaducidad(t *testing.T) {
	for name, mejora := range map[string]bool{"era el puerto ocupado": true, "está rota": false} {
		t.Run(name, func(t *testing.T) {
			u, f, g, pkg := conGitHub(t)
			g.publica(tag2, pkg("2"))
			f.rota = func(s, tag string) bool { return s == "aa" && tag == tag2 }
			if err := tick(t, u); err == nil {
				t.Fatal("la da por buena")
			}
			quiereActiva(t, u, f, tag1)
			fa := u.estado().Fallos[tag2]
			if d := time.Until(fa.Hasta); d < 50*time.Minute || d > time.Hour || !strings.Contains(fa.Motivo, "aa: ") {
				t.Fatalf("descarte %+v", fa)
			}
			// Mientras dura, ni se toca.
			f.olvida()
			if err := tick(t, u); err != nil || len(f.hechas()) != 0 {
				t.Fatalf("%v %q", err, f.hechas())
			}
			adelanta(t, u)
			if mejora {
				f.rota = nil
				if err := tick(t, u); err != nil {
					t.Fatal(err)
				}
				quiereActiva(t, u, f, tag2)
				if len(u.descartados()) != 0 || len(u.estado().Fallos) != 0 {
					t.Fatalf("quedan restos: %q %+v", u.descartados(), u.estado())
				}
				return
			}
			if err := tick(t, u); err == nil {
				t.Fatal("la da por buena")
			}
			if !u.estado().Fallos[tag2].Hasta.IsZero() {
				t.Fatal("a la segunda sigue caducando")
			}
			f.olvida()
			adelanta(t, u)
			if err := tick(t, u); err != nil || len(f.hechas()) != 0 || len(eventos(t, u)) != 2 {
				t.Fatalf("la prueba una tercera vez: %v %q %v", err, f.hechas(), eventos(t, u))
			}
			// Quitar la línea a mano la readmite.
			os.Remove(u.path("state", "bad"))
			if u.isBad(tag2) {
				t.Fatal("sigue descartada")
			}
		})
	}
}

// Que el reloj se retrase un poco al ponerse en hora no acorta la espera; que venga de
// otro día, sí.
func TestFalta(t *testing.T) {
	for retraso, espera := range map[time.Duration]bool{0: true, time.Second: true, time.Minute: true, 24 * time.Hour: false} {
		if got := falta(time.Now().Add(descarteTemporal+retraso), descarteTemporal); got > 0 != espera {
			t.Errorf("reloj retrasado %v: faltan %v", retraso, got)
		}
	}
	if falta(time.Now().Add(-time.Second), descarteTemporal) > 0 {
		t.Error("ya ha pasado")
	}
}

// Las líneas de state/bad que no tienen más datos (de un updater anterior o puestas
// a mano) no caducan.
func TestDescarteAntiguo(t *testing.T) {
	u, _, _, _ := conGitHub(t)
	escribe(t, u.path("state", "bad"), tag2+"\n")
	if !u.isBad(tag2) || u.isBad(tag3) {
		t.Fatal("no respeta state/bad")
	}
}

// Un fallo antes de cambiar de versión no toca los scripts ni lo que corre, y se
// reintenta cada vez más tarde.
func TestFalloAntesDeCambiar(t *testing.T) {
	u, f, g, _ := conGitHub(t)
	m, err := u.manifest(tag1)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range m.Apps {
		if _, err := u.writeService(a); err != nil {
			t.Fatal(err)
		}
	}
	run := filepath.Join(u.cfg.SvDir, "aa", "run")
	antes, _ := os.ReadFile(run)
	b, _ := os.ReadFile(u.path("releases", tag1, "apps.json"))
	otro := strings.Replace(string(b), fmt.Sprintf(`"port":%d`, m.Apps[0].Port), `"port":8999`, 1)
	g.publica(tag2, tgz(t, map[string]string{"apps.json": otro}))
	exec := u.exec
	u.exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "pg_dump" {
			return []byte("sin conexión"), errors.New("exit status 1")
		}
		return exec(ctx, name, args...)
	}
	f.olvida()
	var esperas []time.Duration
	for range 4 {
		if err := tick(t, u); err == nil || !strings.Contains(err.Error(), "copia de seguridad") {
			t.Fatal(err)
		}
		esperas = append(esperas, time.Until(u.estado().Fallos[tag2].Proximo).Round(time.Minute))
		adelanta(t, u)
	}
	if want := []time.Duration{2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute}; !slices.Equal(esperas, want) {
		t.Errorf("esperas %v, quiero %v", esperas, want)
	}
	if espera(100) != esperaMaxima {
		t.Errorf("la espera no tiene tope: %v", espera(100))
	}
	despues, _ := os.ReadFile(run)
	if !bytes.Equal(antes, despues) || len(f.hechas()) != 0 {
		t.Fatalf("ha tocado algo: %q\n%s", f.hechas(), despues)
	}
	if ev := eventos(t, u); len(ev) != 1 || !strings.Contains(ev[0]["detail"], "copia de seguridad") {
		t.Fatalf("historial %v", ev)
	}
	if u.isBad(tag2) {
		t.Fatal("descarta la versión por un fallo que no es suyo")
	}
}

// El updater muere a mitad de un cambio. El siguiente lo termina, y si la versión
// nueva no responde, vuelve. Un fallo se cuenta una sola vez.
func TestRetoma(t *testing.T) {
	for name, c := range map[string]struct {
		activa  string
		cambio  cambio
		rota    bool
		prepara func(t *testing.T, u *updater)
		quiere  string
		eventos int
		fallos  int // arranques fallidos de tag2
	}{
		"murió después de cambiar": {activa: tag2, cambio: cambio{Veces: 1}, quiere: tag2, eventos: 1},
		"y la nueva no responde":   {activa: tag2, cambio: cambio{Veces: 1}, rota: true, quiere: tag1, eventos: 1, fallos: 1},
		"murió dos veces":          {activa: tag2, cambio: cambio{Veces: 2}, quiere: tag1, eventos: 1, fallos: 1},
		"murió antes de cambiar":   {activa: tag1, cambio: cambio{Veces: 1}, quiere: tag2, eventos: 1},
		"murió volviendo": {activa: tag1, cambio: cambio{Veces: 1, Fallo: "aa: no responde"}, prepara: func(t *testing.T, u *updater) {
			u.suspende(cambio{De: tag1, A: tag2, Veces: 1, Fallo: "aa: no responde"})
		}, quiere: tag1, eventos: 1, fallos: 1},
		"la lista de la nueva está vacía": {activa: tag2, cambio: cambio{Veces: 1}, prepara: func(t *testing.T, u *updater) {
			escribe(t, u.path("releases", tag2, "apps.json"), "")
		}, quiere: tag1, eventos: 1, fallos: 1},
		"alguien ha puesto otra": {activa: tag3, cambio: cambio{Veces: 1, Mano: true}, quiere: tag3},
	} {
		t.Run(name, func(t *testing.T) {
			u, f, g, pkg := conGitHub(t)
			for _, tag := range []string{tag3, tag2} { // tag2, la que queda publicada
				g.publica(tag, pkg(tag))
				r, err := u.latest(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				if err := u.fetch(context.Background(), r); err != nil {
					t.Fatal(err)
				}
			}
			if c.activa == tag3 {
				g.publica(tag3, pkg(tag3))
			}
			c.cambio.De, c.cambio.A = tag1, tag2
			if c.prepara != nil {
				c.prepara(t, u)
			}
			if err := u.anota(func(s *estado) { s.EnCurso = &c.cambio }); err != nil {
				t.Fatal(err)
			}
			if err := u.switchTo(c.activa); err != nil {
				t.Fatal(err)
			}
			for _, n := range []string{"aa", "bb", gatewayService} {
				f.para(n)
				f.arranca(n)
			}
			if c.rota {
				f.rota = func(s, tag string) bool { return s == "aa" && tag == tag2 }
			}
			tick(t, u)
			quiereActiva(t, u, f, c.quiere)
			if u.estado().EnCurso != nil {
				t.Fatal("sigue a medias")
			}
			if len(eventos(t, u)) != c.eventos {
				t.Fatalf("historial %v", eventos(t, u))
			}
			n := 0
			if fa := u.estado().Fallos[tag2]; fa != nil {
				n = fa.Arranques
				if fa.Hasta.IsZero() {
					t.Error("descartada para siempre a la primera")
				}
			}
			if n != c.fallos {
				t.Fatalf("%d fallos contados, quiero %d", n, c.fallos)
			}
			// Y no se queda atascado: la siguiente entra.
			g.publica(tag4, pkg("4"))
			if err := tick(t, u); err != nil {
				t.Fatal(err)
			}
			quiereActiva(t, u, f, tag4)
		})
	}
}

// Si no se puede volver porque la anterior ya no está, current no se queda apuntando a
// nada y el updater sigue instalando lo que venga.
func TestSinAnterior(t *testing.T) {
	u, f, g, pkg := conGitHub(t)
	instala(t, u, f, g, nil, tag2, pkg("2"))
	u.anota(func(s *estado) { s.EnCurso = &cambio{De: tag1, A: tag2, Veces: 2} })
	os.RemoveAll(u.path("releases", tag1))
	if err := tick(t, u); err == nil {
		t.Fatal("sin error")
	}
	quiereActiva(t, u, f, tag2)
	if u.estado().EnCurso != nil {
		t.Fatal("sigue a medias")
	}
	instala(t, u, f, g, nil, tag3, pkg("3"))
}

// Una release que se quedó con la lista vacía se vuelve a bajar.
func TestReleaseVacia(t *testing.T) {
	u, f, g, pkg := conGitHub(t)
	escribe(t, u.path("releases", tag2, "apps.json"), "")
	instala(t, u, f, g, nil, tag2, pkg("2"))
}

// Una versión puesta a mano en releases/ puede traer una app nueva: se aprovisiona
// antes de cambiar, y si no se puede, no se toca nada.
func TestVolverAprovisiona(t *testing.T) {
	u, f, _, _ := conGitHub(t)
	b, _ := os.ReadFile(u.path("releases", tag1, "apps.json"))
	_, port := dirLibre(t)
	escribe(t, u.path("releases", tag2, "apps.json"), strings.Replace(string(b), `"apps":[`, fmt.Sprintf(`"apps":[{"name":"cc","port":%d},`, port), 1))
	u.cfg.AdminDSN = "postgres://nadie@127.0.0.1:1/x?connect_timeout=1"
	f.olvida()
	if err := u.volver(context.Background(), tag2, ""); err == nil || !strings.Contains(err.Error(), "aprovisionar cc") {
		t.Fatalf("%v", err)
	}
	if len(f.hechas()) != 0 {
		t.Fatalf("ha tocado algo: %q", f.hechas())
	}
	quiereActiva(t, u, f, tag1)
}

// Una app que solo está en la versión descartada queda parada también tras
// reiniciar el móvil, y vuelve cuando vuelve su versión. El down de una persona no
// se toca.
func TestAppQueYaNoEsta(t *testing.T) {
	u, f, g, _ := conGitHub(t)
	b, _ := os.ReadFile(u.path("releases", tag1, "apps.json"))
	_, port := dirLibre(t)
	con := strings.Replace(string(b), `"apps":[`, fmt.Sprintf(`"apps":[{"name":"cc","port":%d},`, port), 1)
	escribe(t, u.path("env", "cc.env"), "DATABASE_URL=x\n")
	escribe(t, filepath.Join(u.cfg.SvDir, "cc", "supervise", "ok"), "")
	g.publica(tag2, tgz(t, map[string]string{"apps.json": con}))
	down := filepath.Join(u.cfg.SvDir, "cc", "down")
	if err := tick(t, u); err == nil { // cc no escucha
		t.Fatal("la da por buena")
	}
	if _, err := os.Stat(down); err != nil || f.version("cc") != "" {
		t.Fatalf("cc sigue: %v %q", err, f.version("cc"))
	}
	f.puertos["cc"] = []string{fmt.Sprint("127.0.0.1:", port)}
	defer f.para("cc")
	adelanta(t, u)
	if err := tick(t, u); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(down); err == nil || f.version("cc") != tag2 {
		t.Fatalf("cc no vuelve: %q", f.version("cc"))
	}
	escribe(t, down, "")
	if _, err := u.writeService(appSpec{Name: "cc", Port: port}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(down); err != nil {
		t.Fatal("quita el down que puso una persona")
	}
}

// Ni la activa ni la anterior se borran nunca, aunque haya otras más nuevas.
func TestPrune(t *testing.T) {
	u, _, _, _ := conGitHub(t)
	for _, tag := range []string{tag0, tag2, tag3, tag4, "v20260701.000000-aaaaaaa"} {
		escribe(t, u.path("releases", tag, "apps.json"), "{}")
	}
	escribe(t, u.path("releases", tag2+".tmp", "medio"), "")
	u.anota(func(s *estado) { s.Anterior = tag0 })
	u.descarta("v20260701.000000-aaaaaaa")
	u.prune(context.Background())
	if got, want := u.instaladas(), []string{tag4, tag1, tag0}; !slices.Equal(got, want) {
		t.Fatalf("quedan %q, quiero %q", got, want)
	}
	if _, err := os.Stat(u.path("releases", tag2+".tmp")); err == nil {
		t.Error("quedan restos")
	}
}

// Las copias de antes de desplegar rotan todas juntas, cifradas o no, y una a medias
// no cuenta como copia.
func TestRotacionDeCopias(t *testing.T) {
	u, _, _, _ := conGitHub(t)
	for i := range 7 {
		name := fmt.Sprintf("2026010%d-000000_v.dump", i+1)
		if i%2 == 0 {
			name += ".age"
		}
		escribe(t, u.path("backups", name), "x")
	}
	escribe(t, u.path("backups", "20260109-000000_v.dump.tmp"), "medio")
	if err := u.backup(context.Background(), tag1); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(u.path("backups"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != keepBackups || !strings.HasPrefix(names[0], "20260104") || !strings.Contains(names[4], tag1+".dump") {
		t.Fatalf("quedan %q", names)
	}
}

// Con clave de copias, los volcados de antes de desplegar no se quedan en claro,
// tampoco los que ya había.
func TestCopiaDeAntesCifrada(t *testing.T) {
	u, _, _, _ := conGitHub(t)
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	escribe(t, u.path("backups", "20260101-000000_v.dump"), "PGDMP vieja")
	escribe(t, u.path("state", "copias.json"), fmt.Sprintf(`{"recipient":%q}`, id.Recipient().String()))
	if err := u.backup(context.Background(), tag1); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(u.path("backups", "*.dump*"))
	if len(files) != 2 {
		t.Fatalf("hay %q", files)
	}
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil || !strings.HasSuffix(p, ".dump.age") || bytes.Contains(b, []byte("PGDMP")) {
			t.Fatalf("%s sigue en claro (%v)", p, err)
		}
		r, err := age.Decrypt(bytes.NewReader(b), id)
		if err != nil {
			t.Fatal(err)
		}
		if claro, err := io.ReadAll(r); err != nil || !bytes.HasPrefix(claro, []byte("PGDMP")) {
			t.Fatalf("%s no se recupera: %q %v", p, claro, err)
		}
	}
}

func TestListaYEnv(t *testing.T) {
	u, f, g, pkg := conGitHub(t)
	k := nuevaClave("actual")
	u.claves = []firma.PublicKey{k.pub}
	instala(t, u, f, g, &k, tag2, pkg("2"))
	var out bytes.Buffer
	u.lista(&out)
	for _, want := range []string{"* " + tag2 + "  (firmada)\n", "  " + tag1 + "  (comprobada con checksums.txt, sin firma; la anterior)\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("falta %q en:\n%s", want, out.String())
		}
	}

	path := filepath.Join(t.TempDir(), "updater.env")
	escribe(t, path, "# nota\nHSX_A=postgres://p@/h?host=/x y\nHSX_B='con comillas'\nHSX_C=no\nmal\n")
	t.Setenv("HSX_C", "ya estaba")
	for _, v := range []string{"HSX_A", "HSX_B"} {
		t.Setenv(v, "")
	}
	if err := cargaEnv(path); err != nil {
		t.Fatal(err)
	}
	if a, b, c := os.Getenv("HSX_A"), os.Getenv("HSX_B"), os.Getenv("HSX_C"); a != "postgres://p@/h?host=/x y" || b != "con comillas" || c != "ya estaba" {
		t.Fatalf("%q %q %q", a, b, c)
	}
}
