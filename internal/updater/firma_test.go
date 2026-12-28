package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/firma"
)

// Tags como los de CI, del más viejo al más nuevo.
const (
	tag0 = "v20260101.000000-aaaaaaa"
	tag1 = "v20260201.000000-aaaaaaa"
	tag2 = "v20260301.000000-aaaaaaa"
	tag3 = "v20260401.000000-aaaaaaa"
	tag4 = "v20260501.000000-aaaaaaa"
)

type clave struct {
	pub  firma.PublicKey
	priv ed25519.PrivateKey
}

func nuevaClave(name string) clave {
	pub, priv, _ := ed25519.GenerateKey(nil)
	return clave{firma.PublicKey{Name: name, Key: pub}, priv}
}

// ghFalso es GitHub: la última release y sus ficheros.
type ghFalso struct {
	mu       sync.Mutex
	tag      string
	ficheros map[string][]byte
	bajados  []string
	mide     int64 // si no es 0, lo que dice medir todo lo que se baja
}

func (g *ghFalso) RoundTrip(r *http.Request) (*http.Response, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var body []byte
	status := http.StatusOK
	if r.URL.Host == "api.github.com" {
		rel := release{Tag: g.tag}
		for name, b := range g.ficheros {
			sum := sha256.Sum256(b)
			rel.Assets = append(rel.Assets, asset{Name: name, URL: "https://ejemplo.test/" + name, Size: int64(len(b)), Updated: hex.EncodeToString(sum[:4])})
		}
		slices.SortFunc(rel.Assets, func(a, b asset) int { return strings.Compare(a.Name, b.Name) })
		body, _ = json.Marshal(rel)
	} else {
		name := strings.TrimPrefix(r.URL.Path, "/")
		g.bajados = append(g.bajados, name)
		var ok bool
		if body, ok = g.ficheros[name]; !ok {
			status = http.StatusNotFound
		}
	}
	n := int64(len(body))
	if g.mide != 0 {
		n = g.mide
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: http.Header{}, ContentLength: n,
		Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
}

// publica deja tag como última release, sin firma.
func (g *ghFalso) publica(tag string, pkg []byte) {
	sum := sha256.Sum256(pkg)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tag = tag
	g.ficheros = map[string][]byte{assetName(): pkg, "checksums.txt": []byte(hex.EncodeToString(sum[:]) + "  " + assetName() + "\n")}
}

// firma añade release.json y su firma a lo publicado.
func (g *ghFalso) firma(t *testing.T, k clave, cambia func(*firma.Manifest)) {
	t.Helper()
	pkg := g.ficheros[assetName()]
	sum := sha256.Sum256(pkg)
	m := firma.Manifest{Format: firma.Format, Tag: g.tag, Commit: strings.Repeat("a", 40), Created: time.Now(),
		Artifacts: []firma.Artifact{{Name: assetName(), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(pkg))}}}
	if cambia != nil {
		cambia(&m)
	}
	b, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ficheros[firma.ManifestName], g.ficheros[firma.SigName] = b, firma.Sign(b, k.priv)
}

// conGitHub deja el servidor falso con tag1 en marcha y un GitHub delante. Da
// también un paquete que funciona, distinto para cada nota.
func conGitHub(t *testing.T) (*updater, *runitFalso, *ghFalso, func(nota string) []byte) {
	t.Helper()
	if err := os.Symlink("x", filepath.Join(t.TempDir(), "enlace")); err != nil {
		t.Skip("este sistema no deja crear enlaces simbólicos (Windows sin permisos):", err)
	}
	u, f, _ := servidorFalso(t)
	body, err := os.ReadFile(u.path("releases", "v1", "apps.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(u.path("releases", "v1"), u.path("releases", tag1)); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(u.path("releases", "v2"))
	if _, err := u.ensureProxyKey(); err != nil {
		t.Fatal(err)
	}
	if err := u.switchTo(tag1); err != nil {
		t.Fatal(err)
	}
	u.inicio = tag1
	for _, n := range []string{"aa", "bb", gatewayService} {
		f.para(n)
	}
	f.tag = u.currentTag
	for _, n := range []string{"aa", "bb", gatewayService} {
		f.arranca(n)
	}
	g := &ghFalso{}
	u.http.Transport = g
	return u, f, g, func(nota string) []byte {
		return tgz(t, map[string]string{"apps.json": string(body), "nota": nota})
	}
}

func eventos(t *testing.T, u *updater) (out []map[string]string) {
	t.Helper()
	b, err := os.ReadFile(u.path("state", "deploys.jsonl"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(b)) {
		var e map[string]string
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

// adelanta hace como si hubieran pasado todas las esperas y caducidades.
func adelanta(t *testing.T, u *updater) {
	t.Helper()
	ya := time.Now().Add(-time.Second)
	if err := u.anota(func(s *estado) {
		for _, f := range s.Fallos {
			f.Proximo = ya
			if !f.Hasta.IsZero() {
				f.Hasta = ya
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
}

func tick(t *testing.T, u *updater) error {
	t.Helper()
	_, err := u.tick(context.Background())
	return err
}

func quiereActiva(t *testing.T, u *updater, f *runitFalso, tag string) {
	t.Helper()
	if u.currentTag() != tag {
		t.Fatalf("activa %s, quiero %s", u.currentTag(), tag)
	}
	for _, n := range []string{"aa", "bb", gatewayService} {
		if v := f.version(n); v != tag {
			t.Fatalf("%s corre %q, quiero %s", n, v, tag)
		}
	}
}

// Nada que no lleve la firma de lo que se descarga, o que sea más antiguo, llega a
// tocar lo que está en marcha. Queda en el historial una sola vez.
func TestFirmaRechazos(t *testing.T) {
	buena, otra := nuevaClave("actual"), nuevaClave("actual")
	for name, c := range map[string]struct {
		tag     string // tag2 si está vacío
		prepara func(t *testing.T, u *updater, g *ghFalso, pkg func(string) []byte)
		quiere  string
	}{
		"sin firmar": {prepara: func(*testing.T, *updater, *ghFalso, func(string) []byte) {}, quiere: "no está firmada"},
		"sin el fichero de la firma": {prepara: func(t *testing.T, _ *updater, g *ghFalso, _ func(string) []byte) {
			g.firma(t, buena, nil)
			delete(g.ficheros, firma.SigName)
		}, quiere: "no está firmada"},
		"firma vacía": {prepara: func(t *testing.T, _ *updater, g *ghFalso, _ func(string) []byte) {
			g.firma(t, buena, nil)
			g.ficheros[firma.SigName] = nil
		}, quiere: "no está firmada"},
		"firmada con otra clave": {prepara: func(t *testing.T, _ *updater, g *ghFalso, _ func(string) []byte) {
			g.firma(t, otra, nil)
		}, quiere: "la firma de la release no es válida"},
		"lista cambiada después de firmar": {prepara: func(t *testing.T, _ *updater, g *ghFalso, _ func(string) []byte) {
			g.firma(t, buena, nil)
			g.ficheros[firma.ManifestName] = append(g.ficheros[firma.ManifestName], '\n')
		}, quiere: "la firma de la release no es válida"},
		"paquete cambiado, con su checksums.txt": {prepara: func(t *testing.T, _ *updater, g *ghFalso, pkg func(string) []byte) {
			g.firma(t, buena, nil)
			lista, sig := g.ficheros[firma.ManifestName], g.ficheros[firma.SigName]
			b := bytes.Clone(g.ficheros[assetName()])
			b[len(b)-1] ^= 1 // mide lo mismo
			g.publica(tag2, b)
			g.ficheros[firma.ManifestName], g.ficheros[firma.SigName] = lista, sig
		}, quiere: "el paquete no es el de la release"},
		"paquete con algo detrás": {prepara: func(t *testing.T, _ *updater, g *ghFalso, _ func(string) []byte) {
			g.firma(t, buena, nil)
			g.ficheros[assetName()] = append(g.ficheros[assetName()], "de más"...)
		}, quiere: "no mide lo que dice"},
		"firma de otra release": {prepara: func(t *testing.T, _ *updater, g *ghFalso, _ func(string) []byte) {
			g.firma(t, buena, func(m *firma.Manifest) { m.Tag = tag3 })
		}, quiere: "la firma es de otra release"},
		"lista sin este paquete": {prepara: func(t *testing.T, _ *updater, g *ghFalso, _ func(string) []byte) {
			g.firma(t, buena, func(m *firma.Manifest) { m.Artifacts[0].Name = "otro.tar.gz" })
		}, quiere: "no incluye " + assetName()},
		"más antigua, bien firmada": {tag: tag0, prepara: func(t *testing.T, _ *updater, g *ghFalso, _ func(string) []byte) {
			g.firma(t, buena, nil)
		}, quiere: "no es más nueva que " + tag1},
		"del mismo segundo": {tag: tag1 + "a", prepara: func(t *testing.T, _ *updater, g *ghFalso, _ func(string) []byte) {
			g.firma(t, buena, nil)
		}, quiere: "no es más nueva que " + tag1},
		"tag sin fecha": {tag: "v9", prepara: func(*testing.T, *updater, *ghFalso, func(string) []byte) {}, quiere: "no es más nueva que " + tag1},
		// Va marcada como prerelease y GitHub no la da como «latest»; pero si un día la diera…
		"la app de Android": {tag: "app", prepara: func(*testing.T, *updater, *ghFalso, func(string) []byte) {}, quiere: "no es más nueva que " + tag1},
		"hay que pasar antes por otra": {tag: tag3, prepara: func(t *testing.T, _ *updater, g *ghFalso, _ func(string) []byte) {
			g.firma(t, buena, func(m *firma.Manifest) { m.MinFrom = tag2 })
		}, quiere: "hay que pasar antes por " + tag2},
		"clave mal copiada en el binario": {prepara: func(t *testing.T, u *updater, g *ghFalso, _ func(string) []byte) {
			g.firma(t, buena, nil)
			u.claves = []firma.PublicKey{{Name: "actual"}}
		}, quiere: "la firma de la release no es válida"},
	} {
		t.Run(name, func(t *testing.T) {
			u, f, g, pkg := conGitHub(t)
			u.claves = []firma.PublicKey{buena.pub}
			tag := c.tag
			if tag == "" {
				tag = tag2
			}
			g.publica(tag, pkg("x"))
			c.prepara(t, u, g, pkg)
			f.olvida()
			if err := tick(t, u); err == nil || !strings.Contains(err.Error(), c.quiere) {
				t.Fatalf("%v, quiero %q", err, c.quiere)
			}
			comprueba := func(cuando string) {
				t.Helper()
				if quiereActiva(t, u, f, tag1); len(f.hechas()) != 0 {
					t.Fatalf("%s: ha tocado los servicios: %q", cuando, f.hechas())
				}
				if got := u.instaladas(); !slices.Equal(got, []string{tag1}) {
					t.Fatalf("%s: en releases hay %q", cuando, got)
				}
				ev := eventos(t, u)
				if len(ev) != 1 || ev[0]["event"] != "descartada" || ev[0]["tag"] != tag || ev[0]["prev"] != tag1 ||
					!strings.HasPrefix(ev[0]["detail"], "No se ha llegado a instalar: ") || !strings.Contains(ev[0]["detail"], c.quiere) {
					t.Fatalf("%s: historial %v", cuando, ev)
				}
			}
			comprueba("la primera vez")
			// A los 2 minutos no se repite nada: ni descarga ni aviso.
			g.bajados = nil
			if err := tick(t, u); err != nil || len(g.bajados) != 0 {
				t.Fatalf("no espera: %v, ha bajado %q", err, g.bajados)
			}
			comprueba("sin esperar")
			for range 4 {
				adelanta(t, u)
				if err := tick(t, u); err == nil {
					t.Fatal("aceptada al reintentar")
				}
			}
			comprueba("al reintentar")
			if m, _ := filepath.Glob(u.path("download-*")); len(m) != 0 {
				t.Fatalf("quedan descargas: %q", m)
			}
		})
	}
}

// De no exigir firma a exigirla, y de una clave a la siguiente. Cambiar u.claves es
// lo que pasa al arrancar el updater de la versión recién instalada.
func TestFirmaTransicionYRotacion(t *testing.T) {
	u, f, g, pkg := conGitHub(t)
	k1, k2 := nuevaClave("actual"), nuevaClave("siguiente")

	// Sin claves, como hasta ahora: basta checksums.txt, y vale republicar una
	// anterior para volver atrás.
	g.publica(tag2, pkg("2"))
	if err := tick(t, u); err != nil {
		t.Fatal(err)
	}
	quiereActiva(t, u, f, tag2)
	g.publica(tag1, pkg("1"))
	if err := tick(t, u); err != nil {
		t.Fatal(err)
	}
	quiereActiva(t, u, f, tag1)
	g.publica(tag2, pkg("2"))
	if err := tick(t, u); err != nil {
		t.Fatal(err)
	}
	quiereActiva(t, u, f, tag2)
	if r := u.recibo(tag2); r.Por != porChecksums {
		t.Fatalf("recibo %+v", r)
	}

	// La versión instalada trae la primera clave.
	u.claves = []firma.PublicKey{k1.pub}
	g.publica(tag3, pkg("3"))
	if err := tick(t, u); err == nil {
		t.Fatal("instala una sin firma")
	}
	quiereActiva(t, u, f, tag2)
	// Se firma lo ya publicado: entra en la vuelta siguiente, sin esperar.
	g.firma(t, k1, nil)
	if err := tick(t, u); err != nil {
		t.Fatal(err)
	}
	quiereActiva(t, u, f, tag3)
	if r := u.recibo(tag3); r.Por != porFirma {
		t.Fatalf("recibo %+v", r)
	}

	// La siguiente clave todavía no vale; en cuanto la lleva el binario, sí.
	g.publica(tag4, pkg("4"))
	g.firma(t, k2, nil)
	if err := tick(t, u); err == nil {
		t.Fatal("admite una clave que no conoce")
	}
	u.claves = []firma.PublicKey{k1.pub, k2.pub}
	adelanta(t, u)
	if err := tick(t, u); err != nil {
		t.Fatal(err)
	}
	quiereActiva(t, u, f, tag4)

	// Retirada la primera, lo que firme ya no entra.
	u.claves = []firma.PublicKey{k2.pub}
	const tag5 = "v20260601.000000-aaaaaaa"
	g.publica(tag5, pkg("5"))
	g.firma(t, k1, nil)
	if err := tick(t, u); err == nil {
		t.Fatal("admite la clave retirada")
	}
	g.firma(t, k2, nil)
	if err := tick(t, u); err != nil {
		t.Fatal(err)
	}
	quiereActiva(t, u, f, tag5)
}

// Lo que se descargó sin firma no se aprovecha si lo firmado es otra cosa.
func TestFirmaNoFiaDeLoDescargado(t *testing.T) {
	for name, igual := range map[string]bool{"lo mismo": true, "otra cosa": false} {
		t.Run(name, func(t *testing.T) {
			u, f, g, pkg := conGitHub(t)
			f.rota = func(s, tag string) bool { return s == "aa" && tag == tag2 }
			g.publica(tag2, pkg("sin firma"))
			if err := tick(t, u); err == nil {
				t.Fatal("debía fallar")
			}
			quiereActiva(t, u, f, tag1)
			f.rota = nil
			k := nuevaClave("actual")
			u.claves = []firma.PublicKey{k.pub}
			if !igual {
				g.publica(tag2, pkg("firmado"))
			}
			g.firma(t, k, nil)
			adelanta(t, u)
			g.bajados = nil
			if err := tick(t, u); err != nil {
				t.Fatal(err)
			}
			quiereActiva(t, u, f, tag2)
			nota, _ := os.ReadFile(u.path("releases", tag2, "nota"))
			if want := map[bool]string{true: "sin firma", false: "firmado"}[igual]; string(nota) != want {
				t.Fatalf("instalado %q, quiero %q", nota, want)
			}
			if slices.Contains(g.bajados, assetName()) == igual {
				t.Fatalf("descargas %q", g.bajados)
			}
			if u.recibo(tag2).Por != porFirma {
				t.Fatal("el recibo no dice que está firmada")
			}
		})
	}
}

// Sin sitio, demasiado grande o demasiado hinchado: no se instala y no quedan
// restos.
func TestLimitesDelPaquete(t *testing.T) {
	for name, c := range map[string]struct {
		prepara func(*updater, *ghFalso)
		baja    bool
		quiere  string
	}{
		"disco casi lleno":   {func(u *updater, _ *ghFalso) { u.libre = func(string) (int64, error) { return reservaDisco, nil } }, false, "no hay sitio en el disco"},
		"dice medir de más":  {func(_ *updater, g *ghFalso) { g.mide = maxPaquete + 1 }, false, "el máximo son 300"},
		"el disco no se lee": {func(u *updater, _ *ghFalso) { u.libre = func(string) (int64, error) { return 0, os.ErrPermission } }, false, "permission"},
	} {
		t.Run(name, func(t *testing.T) {
			u, f, _, pkg := conGitHub(t)
			g := u.http.Transport.(*ghFalso)
			g.publica(tag2, pkg("x"))
			// checksums.txt se baja con otro límite: aquí solo cuenta el paquete.
			p, err := u.verifica(context.Background(), &release{Tag: tag2, Assets: []asset{
				{Name: assetName(), URL: "https://ejemplo.test/" + assetName()}, {Name: "checksums.txt", URL: "https://ejemplo.test/checksums.txt"}}})
			if err != nil {
				t.Fatal(err)
			}
			c.prepara(u, g)
			if _, err := u.descarga(context.Background(), p.URL, u.cfg.SrvDir, 0, p.SHA256); err == nil || !strings.Contains(err.Error(), c.quiere) {
				t.Fatalf("%v, quiero %q", err, c.quiere)
			}
			if m, _ := filepath.Glob(u.path("download-*")); len(m) != 0 {
				t.Fatalf("restos: %q", m)
			}
			quiereActiva(t, u, f, tag1)
		})
	}
	t.Run("se vuelve a intentar cuando hay sitio", func(t *testing.T) {
		u, f, g, pkg := conGitHub(t)
		g.publica(tag2, pkg("x"))
		libre := int64(reservaDisco)
		u.libre = func(string) (int64, error) { return libre, nil }
		for i := range 5 {
			if err := tick(t, u); err == nil {
				t.Fatal("instala sin sitio")
			}
			// Falta de sitio: se arregla sola; solo se cuenta si dura.
			want := 0
			if i+1 >= fallosParaAvisar {
				want = 1
			}
			if ev := eventos(t, u); len(ev) != want {
				t.Fatalf("intento %d: historial %v", i+1, ev)
			}
			adelanta(t, u)
		}
		libre = 10 << 30
		if err := tick(t, u); err != nil {
			t.Fatal(err)
		}
		quiereActiva(t, u, f, tag2)
	})
}

func TestExtractRechaza(t *testing.T) {
	type e struct {
		name, link string
		size       int
	}
	for name, c := range map[string]struct {
		entradas []e
		quiere   string
	}{
		"demasiado grande": {[]e{{name: "a", size: 600}, {name: "b", size: 600}}, "ocupa descomprimido"},
		"sale por la ruta": {[]e{{name: "../fuera", size: 1}}, "ruta no permitida"},
		// Cada enlace parece de dentro; juntos llegan a la carpeta de arriba.
		"cadena de enlaces":        {[]e{{name: "d/b", link: ".."}, {name: "a", link: "d/b/.."}}, "enlace no permitido"},
		"cadena, en el otro orden": {[]e{{name: "a", link: "d/b/.."}, {name: "d/b", link: ".."}}, "enlace no permitido"},
		"escribe por la cadena":    {[]e{{name: "d/b", link: ".."}, {name: "a", link: "d/b/.."}, {name: "a/fuera", size: 1}}, "escape"},
	} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			if err := os.Symlink("x", filepath.Join(base, "enlace")); err != nil {
				t.Skip("este sistema no deja crear enlaces simbólicos (Windows sin permisos):", err)
			}
			os.Remove(filepath.Join(base, "enlace"))
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			for _, x := range c.entradas {
				h := &tar.Header{Name: x.name, Mode: 0o644, Size: int64(x.size), Typeflag: tar.TypeReg}
				if x.link != "" {
					h.Typeflag, h.Linkname = tar.TypeSymlink, x.link
				}
				if err := tw.WriteHeader(h); err != nil {
					t.Fatal(err)
				}
				tw.Write(make([]byte, x.size))
			}
			tw.Close()
			gz.Close()
			if err := extract(&buf, filepath.Join(base, "x"), 1000); err == nil || !strings.Contains(err.Error(), c.quiere) {
				t.Fatalf("%v, quiero %q", err, c.quiere)
			}
			if m, _ := filepath.Glob(filepath.Join(base, "*")); len(m) != 1 {
				t.Fatalf("ha escrito fuera: %q", m)
			}
		})
	}
}

// El tag es el nombre de una carpeta que se borra: solo vale uno que lo parezca.
func TestTagNoValido(t *testing.T) {
	u, f, g, pkg := conGitHub(t)
	for _, tag := range []string{".", "..", "a/b", `a\b`, tag2 + ".tmp", "a\nb", "-rf"} {
		g.publica(tag, pkg("x"))
		if err := tick(t, u); err == nil || !strings.Contains(err.Error(), "tag no válido") {
			t.Errorf("%q: %v", tag, err)
		}
	}
	quiereActiva(t, u, f, tag1)
	if got := u.instaladas(); !slices.Equal(got, []string{tag1}) {
		t.Fatalf("en releases hay %q", got)
	}
}
