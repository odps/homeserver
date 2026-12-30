package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"homeserver/internal/gateway/hub"
	"homeserver/platform/llave"
	"homeserver/platform/llave/llavetest"
)

// ---- Un navegador con llaves ----

func (n *persona) sitio() llave.Sitio {
	u, _ := url.Parse(n.base)
	return llave.Sitio{RP: u.Hostname(), Origen: "https://" + u.Hostname() + n.puerto}
}

type retoLeido struct {
	Challenge, RPID    string
	AllowCredentials   []struct{ Type, ID string }
	ExcludeCredentials []struct{ Type, ID string }
	User               struct{ ID, Name, DisplayName string }
}

// reto pide uno a una base («», «/hola»…).
func (n *persona) reto(base, para string) (out retoLeido) {
	n.t.Helper()
	r := n.get(base + "/_reto?para=" + para)
	if r.StatusCode != http.StatusOK || r.Header.Get("Cache-Control") != "no-store" || json.Unmarshal([]byte(r.texto), &out) != nil || out.Challenge == "" {
		n.t.Fatalf("reto para %s: %d %s", para, r.StatusCode, r.texto)
	}
	return out
}

func (n *persona) entraConLlave(base string, k *llavetest.Llave, next string) contesta {
	n.t.Helper()
	return n.post(base+"/_login", url.Values{"llave": {string(k.Firma(n.reto(base, "entrar").Challenge))}, "next": {next}})
}

// confirma con una llave para volver a next.
func (n *persona) confirma(k *llavetest.Llave, next string) contesta {
	n.t.Helper()
	return n.envia("/_confirmar?next="+url.QueryEscape(next), "/_confirmar", url.Values{"next": {next}, "llave": {string(k.Firma(n.reto("", "confirmar").Challenge))}})
}

// anade da de alta una llave en la cuenta de quien ha entrado, que tiene el código reciente.
func (n *persona) anade() *llavetest.Llave {
	n.t.Helper()
	k := llavetest.NuevaES256(n.sitio(), "")
	if r := n.pon(k); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "Llave añadida.") {
		n.t.Fatalf("alta: %d %.600s", r.StatusCode, r.texto)
	}
	return k
}

func (n *persona) pon(k *llavetest.Llave) contesta {
	n.t.Helper()
	reto := n.reto("", "alta")
	k.Usuario, _ = base64.RawURLEncoding.DecodeString(reto.User.ID)
	return n.envia("/_cuenta/llaves", "/_cuenta", url.Values{"action": {"key-add"}, "llave": {string(k.Alta(reto.Challenge))}})
}

// llavero son las llaves que valen ahora de una cuenta, leídas como las lee otro proceso.
func (i *instalacion) llavero(user string) []llaveGuardada {
	i.t.Helper()
	s := newCuentaStore(filepath.Join(i.srv, "state"), filepath.Join(i.srv, "env"), "")
	u, _ := i.g.users.get(user)
	list, err := s.llaves.de(s.de(user, u), u)
	if err != nil {
		i.t.Fatal(err)
	}
	return list
}

type conLlaves struct {
	*instalacion
	ana, luis         *persona // con los que se dieron de alta
	deAna, deLuis     *llavetest.Llave
	secretoLuis       []byte
	recuperacionDeUno []string
}

// llavesDeDos es una instalación donde Ana (que abre Administración) y Luis tienen una cada
// uno, y han entrado con contraseña y código.
func llavesDeDos(t *testing.T) *conLlaves {
	t.Helper()
	c := &conLlaves{instalacion: de2c(t)}
	c.secretoLuis, c.recuperacionDeUno = c.conCodigo("luis")
	c.ana, c.luis = c.persona(), c.persona()
	c.entra(c.ana, "ana", "clave-de-ana-2c", c.secret)
	c.entra(c.luis, "luis", "clave-de-luis-2c", c.secretoLuis)
	c.deAna, c.deLuis = c.ana.anade(), c.luis.anade()
	return c
}

// noEntra comprueba que esa llave no abre, y que se dice siempre lo mismo.
func (c *conLlaves) noEntra(k *llavetest.Llave) {
	c.t.Helper()
	n := c.persona()
	c.g.cuentas.llaves.red = newBackoff()
	r := n.entraConLlave("", k, "/")
	if r.StatusCode != http.StatusUnauthorized || !strings.Contains(r.texto, llaveNoEntra) || n.galleta[appCookie] != "" {
		c.t.Fatalf("entra: %d %.500s", r.StatusCode, r.texto)
	}
}

func (c *conLlaves) siEntra(k *llavetest.Llave) *persona {
	c.t.Helper()
	n := c.persona()
	n.quiere(n.entraConLlave("", k, "/hola/x"), http.StatusSeeOther, "/hola/x")
	n.quiere(n.get("/hola/x"), http.StatusOK, "")
	return n
}

// ---- Entrar ----

func TestEntrarConLlave(t *testing.T) {
	c := llavesDeDos(t)
	for _, b := range []struct{ base, dir, next, va string }{
		{c.gw.URL, "", "/hola/x?a=1", "/hola/x?a=1"},
		{c.gw.URL, "/hola", "/hola/x", "/hola/x"},
		{c.gw.URL, "/hola", "https://otro.example/", "/hola/"},
		{c.site.URL, "/_hs", "/jobs", "/jobs"},
	} {
		for user, k := range map[string]*llavetest.Llave{"ana": c.deAna, "luis": c.deLuis} {
			n := c.persona()
			if n.base = b.base; b.base == c.site.URL {
				n.puerto = ":8443"
			}
			otra := *k // la misma llave en el otro puerto: comparten RP
			otra.Sitio = n.sitio()
			n.galleta[appCookie] = "puesta-por-otro"
			if r := n.get(b.dir + "/_login"); !strings.Contains(r.texto, `data-llave="entrar"`) {
				t.Fatal("no se ofrece")
			}
			n.quiere(n.entraConLlave(b.dir, &otra, b.next), http.StatusSeeOther, b.va)
			v := c.visitaDe(n)
			if v.User != user || v.Ses.AMR != amrLlave || v.Ses.Llave == "" || !v.Completa || !v.Reciente || !slices.Equal(v.AMR, []string{"hwk", "user"}) {
				t.Fatalf("%s%s: %+v %+v", b.dir, b.next, v.quien, v.Ses)
			}
		}
	}
	// Vale como el código para lo delicado; en Mi cuenta dice cómo se entró y cuál es.
	n := c.siEntra(c.deLuis)
	if r := n.get("/_cuenta/llaves"); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "Esta sesión") {
		t.Fatalf("%d %.900s", r.StatusCode, r.texto)
	}
	if r := n.get("/_cuenta"); !strings.Contains(r.texto, "con llave de acceso") || !strings.Contains(r.texto, "con código") {
		t.Fatalf("%.3000s", r.texto)
	}
	n.quiere(n.get("/administracion/"), http.StatusForbidden, "")
	a := c.siEntra(c.deAna)
	a.quiere(a.get("/administracion/"), http.StatusOK, "")
	c.reloj.pasa(codigoReciente + time.Second)
	a.quiere(a.get("/administracion/"), http.StatusSeeOther, "/_confirmar?next=%2Fadministracion%2F")
	if ev := c.g.audit.recientes(1000); !slices.ContainsFunc(ev, func(e auditEvent) bool { return e.Event == "app_login" && e.Detail["factor"] == "llave" }) ||
		!slices.ContainsFunc(ev, func(e auditEvent) bool { return e.Event == "dispositivo_nuevo" }) {
		t.Error("no queda apuntado")
	}
}

// Con RSA, y con un contador que cuenta: la firma de una copia, que va por detrás, no vale.
func TestContadorDeLaLlave(t *testing.T) {
	c := llavesDeDos(t)
	k := llavetest.NuevaRS256(c.luis.sitio(), "")
	k.Cuenta = 5
	if r := c.luis.pon(k); r.StatusCode != http.StatusOK {
		t.Fatalf("%d %.500s", r.StatusCode, r.texto)
	}
	copia := *k
	c.siEntra(k) // 6
	c.siEntra(k) // 7
	c.noEntra(&copia)
	c.arranca()
	c.noEntra(&copia)
	c.siEntra(k)
	// Dos firmas a la vez con el mismo contador: una. Con la llave de verdad: el uso de una
	// que no está en el fichero se olvida al guardar.
	corto := c.llavero("luis")[0].Corto
	var bien atomic.Int32
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if ok, _ := c.g.cuentas.llaves.usa(corto, k.Cuenta+1, c.reloj.now()); ok {
				bien.Add(1)
			}
		})
	}
	if wg.Wait(); bien.Load() != 1 {
		t.Fatalf("%d", bien.Load())
	}
}

func TestLlaveQueNoEntra(t *testing.T) {
	for nombre, pasa := range map[string]func(*conLlaves){
		"desactivada": func(c *conLlaves) {
			c.g.cambiaCuenta("luis", func(u *appUser) error { u.Disabled = true; return nil })
		},
		"borrada": func(c *conLlaves) { c.g.bajaCuenta("luis") },
		"recreada": func(c *conLlaves) {
			c.g.bajaCuenta("luis")
			if _, err := c.g.altaCuenta("luis", "Luis", nil, "usuario", true); err != nil {
				c.t.Fatal(err)
			}
			c.conCodigo("luis")
		},
		"recreada en la 4c": func(c *conLlaves) {
			c.g.users.delete("luis")
			c.g.users.create("luis", "Luis", nil, "usuario")
		},
		"sin código":       func(c *conLlaves) { c.g.quitaCodigo("luis") },
		"nueva contraseña": func(c *conLlaves) { c.g.claveNueva("luis") },
	} {
		t.Run(nombre, func(t *testing.T) {
			c := llavesDeDos(t)
			c.siEntra(c.deLuis)
			pasa(c)
			c.noEntra(c.deLuis)
			c.g.repaso(c.reloj.now())
			c.noEntra(c.deLuis)
			c.siEntra(c.deAna)
			if m, _, _ := c.g.cuentas.llaves.lee(); nombre != "desactivada" && len(m) != 1 {
				t.Errorf("siguen guardadas las de %d", len(m))
			}
		})
	}
	t.Run("cuentas rotas", func(t *testing.T) {
		c := llavesDeDos(t)
		os.WriteFile(c.fichero("gateway-accounts.json"), []byte("{roto"), 0o600)
		n := c.persona()
		if r := n.entraConLlave("", c.deLuis, "/"); r.StatusCode != http.StatusServiceUnavailable || n.galleta[appCookie] != "" {
			t.Fatalf("%d", r.StatusCode)
		}
		c.g.repaso(c.reloj.now())
		if m, _, _ := c.g.cuentas.llaves.lee(); len(m) != 2 {
			t.Fatal("se borran sin saber de quién son")
		}
		// Al reparar, los ids son otros: no hereda nadie.
		if _, err := c.g.reparaCuentas(); err != nil {
			t.Fatal(err)
		}
		c.noEntra(c.deAna)
		if m, _, _ := c.g.cuentas.llaves.lee(); len(m) != 0 {
			t.Error("siguen guardadas")
		}
	})
}

func TestFirmaQueNoVale(t *testing.T) {
	c := llavesDeDos(t)
	sitio := c.luis.sitio()
	retos := c.g.cuentas.llaves.retos
	manda := func(b []byte) int {
		c.g.cuentas.llaves.red = newBackoff()
		n := c.persona()
		r := n.post("/_login", url.Values{"llave": {string(b)}})
		if (r.StatusCode == http.StatusSeeOther) != (n.galleta[appCookie] != "") {
			t.Fatal("contesta una cosa y hace otra")
		}
		if r.StatusCode != http.StatusSeeOther && !strings.Contains(r.texto, llaveNoEntra) {
			t.Fatalf("otro mensaje: %.400s", r.texto)
		}
		return r.StatusCode
	}
	da := func() string { return retos.Da(usoReto(paraEntrar, nil), c.reloj.now()) }
	buena := c.deLuis.Firma(da())
	if manda(buena) != http.StatusSeeOther {
		t.Fatal("la buena no entra")
	}
	if manda(buena) == http.StatusSeeOther {
		t.Fatal("el mismo reto vale dos veces")
	}
	vencido := c.deLuis.Firma(da())
	c.reloj.pasa(llave.VidaReto + time.Second)
	otroSitio, deOtro, sinDueno := *c.deLuis, *c.deLuis, *c.deLuis
	otroSitio.Sitio.Origen = "https://otro.example"
	deOtro.Usuario = []byte(func() string { id, _ := c.cuenta("ana"); return id }())
	sinDueno.Usuario = nil
	falsa := llavetest.NuevaES256(sitio, string(c.deLuis.Usuario))
	falsa.ID = c.deLuis.ID
	sesLuis := c.visitaDe(c.luis).Ses
	for nombre, b := range map[string][]byte{
		"vencido":       vencido,
		"de confirmar":  c.deLuis.Firma(retos.Da(usoReto(paraConfirmar, sesLuis), c.reloj.now())),
		"de un alta":    c.deLuis.Firma(retos.Da(usoReto(paraAlta, sesLuis), c.reloj.now())),
		"inventado":     c.deLuis.Firma(base64.RawURLEncoding.EncodeToString(make([]byte, 32))),
		"otra web":      otroSitio.Firma(da()),
		"de otra":       deOtro.Firma(da()),
		"sin dueño":     sinDueno.Firma(da()),
		"otra clave":    falsa.Firma(da()),
		"no es JSON":    []byte("x"),
		"desconocida":   llavetest.NuevaES256(sitio, string(c.deLuis.Usuario)).Firma(da()),
		"cuenta panel":  llavetest.NuevaES256(sitio, clavePanel).Firma(da()),
		"cuenta rara":   llavetest.NuevaES256(sitio, "luis").Firma(da()),
		"JSON de sobra": append(c.deLuis.Firma(da()), '{'),
	} {
		if s := manda(b); s != http.StatusUnauthorized {
			t.Errorf("%s: %d", nombre, s)
		}
	}
	// Una llave creada con otro host no vale aquí, aunque el navegador la diera.
	c.g.cuentas.llaves.cambia(func(m map[string]llavero) error {
		for id := range m {
			for i := range m[id].Llaves {
				m[id].Llaves[i].RP = "otro.example"
			}
		}
		return nil
	})
	c.noEntra(c.deLuis)
	if r := c.persona().get("/_login"); strings.Contains(r.texto, `data-llave="entrar"`) {
		t.Error("se ofrece donde no vale ninguna")
	}
}

// Las llaves malas tienen su freno: ni gastan los intentos del dueño ni llenan la auditoría.
func TestLlavesMalasFrenadas(t *testing.T) {
	c := llavesDeDos(t)
	falsa := llavetest.NuevaES256(c.luis.sitio(), string(c.deLuis.Usuario))
	n := c.persona()
	frenada := false
	for range 40 {
		if n.entraConLlave("", falsa, "/").StatusCode == http.StatusTooManyRequests {
			frenada = true
		}
	}
	if !frenada {
		t.Fatal("sin freno")
	}
	veces := 0
	for _, e := range c.g.audit.recientes(1000) {
		if strings.HasPrefix(e.Event, "llave_fallida") || e.Event == "llave_bloqueada" {
			veces++
			if e.Detail["usuario"] != "" {
				t.Error("dice de quién es sin saberlo")
			}
		}
	}
	if veces == 0 || veces > 2 {
		t.Errorf("%d líneas en la auditoría", veces)
	}
	// Por la misma red, el dueño entra con su contraseña y su código a la primera.
	c.entra(n, "luis", "clave-de-luis-2c", c.secretoLuis)
	// Confirmando, tampoco: después de fallar con la llave vale el código.
	c.reloj.pasa(codigoReciente + time.Second)
	for range 7 {
		n.envia("/_confirmar?next=/_cuenta/clave", "/_confirmar", url.Values{"next": {"/_cuenta/clave"}, "llave": {string(falsa.Firma(n.reto("", "confirmar").Challenge))}})
	}
	n.quiere(n.envia("/_confirmar?next=/_cuenta/clave", "/_confirmar", url.Values{"next": {"/_cuenta/clave"}, "code": {c.codigo(c.secretoLuis)}}), http.StatusSeeOther, "/_cuenta/clave")
	if slices.Contains(c.eventos(), "codigos_fallados") {
		t.Error("una llave mala avisa como un código mal")
	}
}

// La basura no cuenta: con ella no se acierta, y frenaría a los de la misma red.
func TestLaBasuraNoFrena(t *testing.T) {
	c := llavesDeDos(t)
	for range 20 {
		if r := c.persona().post("/_login", url.Values{"llave": {"{}"}}); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%d", r.StatusCode)
		}
	}
	c.siEntra(c.deLuis)
}

// Las buenas también tienen un tope, por cuenta: si no, quien tiene una borraría la auditoría
// entrando sin parar.
func TestTopeDeEntradasConLlave(t *testing.T) {
	c := llavesDeDos(t)
	for range maxUsos - 1 {
		c.siEntra(c.deLuis)
	}
	conf := c.siEntra(c.deLuis)
	n := c.persona()
	if r := n.entraConLlave("", c.deLuis, "/"); r.StatusCode != http.StatusTooManyRequests || !strings.Contains(r.texto, "o entra con tu contraseña.") || n.galleta[appCookie] != "" {
		t.Fatalf("%d %.900s", r.StatusCode, r.texto)
	}
	form := url.Values{"next": {"/_cuenta/clave"}, "llave": {string(c.deLuis.Firma(conf.reto("", "confirmar").Challenge))}}
	if r := conf.envia("/_cuenta", "/_confirmar", form); r.StatusCode != http.StatusTooManyRequests || !strings.Contains(r.texto, "o usa el código.") {
		t.Errorf("confirmar: %d", r.StatusCode)
	}
	c.siEntra(c.deAna)
	c.entra(n, "luis", "clave-de-luis-2c", c.secretoLuis)
	veces := map[string]int{}
	for _, e := range c.g.audit.recientes(1000) {
		if e.Detail["usuario"] == "luis" && e.Detail["factor"] == amrLlave {
			veces[e.Event]++
		}
	}
	if veces["app_login"] != 1 || veces["dispositivo_nuevo"] != 1 {
		t.Errorf("en la auditoría: %v", veces)
	}
	c.reloj.pasa(loginWindow)
	c.siEntra(c.deLuis)
}

// Quitar una llave mientras alguien entra o confirma con ella: lo que abra no se queda.
func TestQuitarLlaveMientrasSeUsa(t *testing.T) {
	c := llavesDeDos(t)
	s := c.g.cuentas.llaves
	aLaVez := func(corto string, usa func()) {
		t.Helper()
		c.reloj.pasa(time.Second)
		ahora := c.reloj.now()
		c.g.cuentas.op.Lock()
		hecho := make(chan struct{})
		go func() { defer close(hecho); usa() }()
		for { // hasta que se ha dado por buena
			s.memoMu.Lock()
			u := s.usos[corto].uso
			s.memoMu.Unlock()
			if u.Equal(ahora) {
				break
			}
			select {
			case <-hecho:
				t.Error("no espera")
			case <-time.After(time.Millisecond):
				continue
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
		id, _ := c.cuenta("luis")
		s.quita(id, corto)
		c.g.appSessions.cierraLlave("luis", corto, "", ahora)
		c.g.cuentas.op.Unlock()
		<-hecho
	}
	conf := c.persona()
	c.entra(conf, "luis", "clave-de-luis-2c", c.secretoLuis)
	otra := conf.anade()
	n := c.persona()
	firma := string(c.deLuis.Firma(n.reto("", "entrar").Challenge))
	aLaVez(c.llavero("luis")[0].Corto, func() {
		if r := n.post("/_login", url.Values{"llave": {firma}}); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("entrar: %d", r.StatusCode)
		}
	})
	if n.galleta[appCookie] != "" {
		t.Error("ha entrado")
	}
	c.reloj.pasa(codigoReciente + time.Second)
	aLaVez(c.llavero("luis")[0].Corto, func() {
		if r := conf.confirma(otra, "/_cuenta/clave"); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("confirmar: %d", r.StatusCode)
		}
	})
	if c.visitaDe(conf).Reciente {
		t.Error("ha confirmado")
	}
}

// Una cuenta no acumula sesiones sin fin: se cierra la que lleva más sin usarse, y no toca
// las de las demás.
func TestTopeDeSesiones(t *testing.T) {
	s, err := newSessionStore(filepath.Join(t.TempDir(), "s.json"), appSessionTTL, appSessionIdle)
	if err != nil {
		t.Fatal(err)
	}
	var cerradas []string
	s.alCerrar = func(ids []string) { cerradas = append(cerradas, ids...) }
	now := time.Now()
	deAna, _, _ := s.abre(session{User: "ana"}, now.Add(-time.Hour))
	usada, _, _ := s.abre(session{User: "luis"}, now.Add(-time.Hour))
	vieja, laVieja, _ := s.abre(session{User: "luis"}, now.Add(-30*time.Minute))
	s.get(usada, "192.0.2.7", now)
	for k := range maxSesiones - 1 {
		s.abre(session{User: "luis"}, now.Add(time.Duration(k)*time.Millisecond))
	}
	for nombre, x := range map[string]struct {
		cookie string
		ok     bool
	}{"de otra cuenta": {deAna, true}, "usada hace poco": {usada, true}, "la más vieja": {vieja, false}} {
		if _, ok := s.mira(x.cookie, now); ok != x.ok {
			t.Errorf("%s: %v", nombre, ok)
		}
	}
	if n := len(s.byHash); n != maxSesiones+1 || !slices.Equal(cerradas, []string{laVieja.ID}) {
		t.Errorf("%d sesiones, cerradas %v", n, cerradas)
	}
}

// ---- Confirmar ----

func TestConfirmarConLlave(t *testing.T) {
	c := llavesDeDos(t)
	c.reloj.pasa(codigoReciente + time.Second)
	if r := c.ana.get("/_confirmar?next=/administracion/"); !strings.Contains(r.texto, `data-llave="confirmar"`) {
		t.Fatalf("no se ofrece: %.900s", r.texto)
	}
	antes := c.ana.galleta[appCookie]
	// La de otra cuenta no: ni la suya con el dueño cambiado.
	ajena := *c.deLuis
	for _, suyo := range [][]byte{c.deLuis.Usuario, c.deAna.Usuario, nil} {
		ajena.Usuario = suyo
		if r := c.ana.confirma(&ajena, "/administracion/"); r.StatusCode != http.StatusUnauthorized || !strings.Contains(r.texto, llaveNoConfirma) || c.ana.galleta[appCookie] != antes {
			t.Fatalf("la llave de Luis confirma a Ana: %d %.400s", r.StatusCode, r.texto)
		}
	}
	c.ana.quiere(c.ana.get("/administracion/"), http.StatusSeeOther, "/_confirmar?next=%2Fadministracion%2F")
	// Ni la suya diciendo que es de otro.
	mezclada := *c.deAna
	mezclada.Usuario = c.deLuis.Usuario
	if r := c.ana.confirma(&mezclada, "/administracion/"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("de otro: %d", r.StatusCode)
	}
	// La suya, aunque el dispositivo no diga de quién es, y con cookie nueva.
	suya := *c.deAna
	suya.Usuario = nil
	c.ana.quiere(c.ana.confirma(&suya, "/administracion/"), http.StatusSeeOther, "/administracion/")
	c.ana.quiere(c.ana.get("/administracion/"), http.StatusOK, "")
	if c.ana.galleta[appCookie] == antes {
		t.Error("la misma cookie")
	}
	ladron := c.persona()
	ladron.galleta[appCookie] = antes
	ladron.quiere(ladron.get("/administracion/"), http.StatusSeeOther, "/_confirmar?next=%2Fadministracion%2F")
	if ev := c.g.audit.recientes(1000); !slices.ContainsFunc(ev, func(e auditEvent) bool { return e.Event == "confirmacion" && e.Detail["factor"] == "llave" }) {
		t.Error("no queda apuntado")
	}

	// El reto de otra sesión, el de entrar y uno ya usado, no.
	c.reloj.pasa(codigoReciente + time.Second)
	otra := c.siEntra(c.deAna)
	c.reloj.pasa(codigoReciente + time.Second)
	usada := c.deAna.Firma(c.ana.reto("", "confirmar").Challenge)
	manda := func(b []byte) contesta {
		return c.ana.envia("/_cuenta", "/_confirmar", url.Values{"next": {"/_cuenta/clave"}, "llave": {string(b)}})
	}
	for nombre, reto := range map[string]string{"otra sesión": otra.reto("", "confirmar").Challenge, "entrar": c.ana.reto("", "entrar").Challenge} {
		if r := manda(c.deAna.Firma(reto)); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: %d", nombre, r.StatusCode)
		}
	}
	// Sin el token del formulario, tampoco.
	if r := c.ana.post("/_confirmar", url.Values{"next": {"/_cuenta/clave"}, "llave": {string(usada)}}); r.StatusCode != http.StatusForbidden {
		t.Errorf("sin CSRF: %d", r.StatusCode)
	}
	c.ana.quiere(manda(usada), http.StatusSeeOther, "/_cuenta/clave")
	if r := manda(usada); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("usado: %d", r.StatusCode)
	}
}

// Un formulario de Administración que llega tarde se confirma con la llave, sin perderlo, y
// no se queda el campo.
func TestRepetirFormularioConLlave(t *testing.T) {
	c := llavesDeDos(t)
	csrf := reCSRF.FindStringSubmatch(c.ana.get("/administracion/").texto)[1]
	form := url.Values{"csrf": {csrf}, "action": {"toggle"}, "username": {"luis"}}
	c.reloj.pasa(codigoReciente + time.Second)
	r := c.ana.post("/panel/users", form)
	if r.StatusCode != http.StatusOK || !strings.Contains(r.texto, `name="_llave"`) || !strings.Contains(r.texto, `name="username" value="luis"`) {
		t.Fatalf("%d %.900s", r.StatusCode, r.texto)
	}
	form.Set("_llave", string(c.deLuis.Firma(c.ana.reto("", "confirmar").Challenge)))
	if r := c.ana.post("/panel/users", form); r.StatusCode != http.StatusUnauthorized || strings.Contains(r.texto, "clientDataJSON") || !strings.Contains(r.texto, `name="username" value="luis"`) {
		t.Fatalf("con la de otro: %d %.900s", r.StatusCode, r.texto)
	}
	if u, _ := c.g.users.get("luis"); u.Disabled {
		t.Fatal("se ha hecho")
	}
	form.Set("_llave", string(c.deAna.Firma(c.ana.reto("", "confirmar").Challenge)))
	if r := c.ana.post("/panel/users", form); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %.600s", r.StatusCode, r.texto)
	}
	if u, _ := c.g.users.get("luis"); !u.Disabled {
		t.Fatal("no se ha hecho")
	}
}

// La sesión de /login se sube con su código y con nada más.
func TestLlaveNoSubeLaDelPanel(t *testing.T) {
	c := llavesDeDos(t)
	n := c.siEntra(c.deLuis) // Luis no abre Administración, y en este navegador está también el panel
	n.quiere(n.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {c.codigo(c.secret)}}), http.StatusSeeOther, "/administracion/")
	c.reloj.pasa(codigoReciente + time.Second)
	if r := n.get("/_confirmar?next=/administracion/"); strings.Contains(r.texto, "data-llave") {
		t.Error("se ofrece")
	}
	for _, k := range []*llavetest.Llave{c.deLuis, c.deAna} {
		if r := n.confirma(k, "/administracion/"); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%d %q", r.StatusCode, r.va())
		}
		n.quiere(n.get("/administracion/"), http.StatusSeeOther, "/_confirmar?next=%2Fadministracion%2F")
	}
	// Solo con la del panel no hay retos de nadie.
	p := c.persona()
	p.quiere(p.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {c.codigo(c.secret)}}), http.StatusSeeOther, "/administracion/")
	for _, para := range []string{"confirmar", "alta"} {
		if r := p.get("/_reto?para=" + para); r.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: %d", para, r.StatusCode)
		}
	}
	if r := p.post("/login", url.Values{"llave": {string(c.deAna.Firma(p.reto("", "entrar").Challenge))}}); r.StatusCode == http.StatusSeeOther {
		t.Error("/login acepta una llave")
	}
}

// ---- Los retos ----

func TestRetos(t *testing.T) {
	c := llavesDeDos(t)
	idLuis, _ := c.cuenta("luis")
	r := c.persona().get("/_reto?para=entrar")
	var campos map[string]any
	json.Unmarshal([]byte(r.texto), &campos)
	if len(campos) != 2 || campos["challenge"] == "" || campos["rpId"] != "127.0.0.1" {
		t.Fatalf("entrar dice de más: %s", r.texto)
	}
	conf := c.luis.reto("", "confirmar")
	if len(conf.AllowCredentials) != 1 || conf.AllowCredentials[0].ID != llavetest.B64(c.deLuis.ID) || conf.AllowCredentials[0].Type != "public-key" {
		t.Fatalf("%+v", conf)
	}
	alta := c.luis.reto("", "alta")
	if b, _ := base64.RawURLEncoding.DecodeString(alta.User.ID); string(b) != idLuis || alta.User.Name != "luis" || len(alta.ExcludeCredentials) != 1 {
		t.Fatalf("%+v", alta)
	}
	for _, base := range []string{"/hola"} {
		c.luis.reto(base, "alta")
	}
	sitio := c.persona()
	sitio.base, sitio.galleta, sitio.puerto = c.site.URL, c.luis.galleta, ":8443"
	sitio.reto("/_hs", "confirmar")

	quiere := func(n *persona, para string, status int) {
		t.Helper()
		if r := n.get("/_reto?para=" + para); r.StatusCode != status || strings.Contains(r.texto, "challenge") {
			t.Errorf("%s: %d, quiero %d: %s", para, r.StatusCode, status, r.texto)
		}
	}
	nadie := c.persona()
	quiere(nadie, "confirmar", http.StatusUnauthorized)
	quiere(nadie, "alta", http.StatusUnauthorized)
	quiere(nadie, "otra", http.StatusBadRequest)
	// De otra web, ninguno. Con un token, los de una persona no.
	c.luis.cab = map[string]string{"Sec-Fetch-Site": "cross-site"}
	for _, para := range []string{"entrar", "confirmar", "alta"} {
		quiere(c.luis, para, http.StatusForbidden)
	}
	c.luis.cab = map[string]string{"Authorization": "Bearer token-de-prueba-agente-luis"}
	quiere(c.luis, "confirmar", http.StatusUnauthorized)
	c.luis.cab = nil
	c.reloj.pasa(codigoReciente + time.Second)
	quiere(c.luis, "alta", http.StatusForbidden)
}

func TestSitioDe(t *testing.T) {
	g := &gateway{apps: map[string]appSpec{"hola": {}, "dossier": {Site: &siteSpec{PublicPort: 8443}}, "otra": {Site: &siteSpec{PublicPort: 443}}}}
	for host, quiero := range map[string]llave.Sitio{
		"srv.example":          {RP: "srv.example", Origen: "https://srv.example"},
		"SRV.example:443":      {RP: "srv.example", Origen: "https://srv.example"},
		"srv.example:8443":     {RP: "srv.example", Origen: "https://srv.example"},
		"localhost:8100":       {RP: "localhost", Origen: "http://localhost:8100"},
		"localhost":            {RP: "localhost", Origen: "http://localhost"},
		"localhost.example":    {RP: "localhost.example", Origen: "https://localhost.example"},
		"app.localhost:8100":   {RP: "app.localhost", Origen: "https://app.localhost"},
		"localhost.:8100":      {RP: "localhost.", Origen: "https://localhost."},
		"127.0.0.1:8100":       {RP: "127.0.0.1", Origen: "https://127.0.0.1"},
		"localhost@evil:44300": {RP: "localhost@evil", Origen: "https://localhost@evil"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = host
		if s := g.sitioDe(r); s != quiero {
			t.Errorf("%s: %+v", host, s)
		}
	}
	for app, origen := range map[string]string{"dossier": "https://srv.example:8443", "otra": "https://srv.example"} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = "srv.example:9999"
		if s := g.sitioDe(r.WithContext(context.WithValue(r.Context(), siteKey{}, app))); s.Origen != origen {
			t.Errorf("%s: %+v", app, s)
		}
	}
}

// Lo firmado en una página de otro puerto del mismo host no vale, aunque se mande con el
// Host de esa página.
func TestLlaveDeOtroPuerto(t *testing.T) {
	c := llavesDeDos(t)
	for puerto, status := range map[string]int{":9999": http.StatusUnauthorized, "": http.StatusSeeOther} {
		k := *c.deLuis
		k.Sitio.Origen += puerto
		form := url.Values{"llave": {string(k.Firma(c.persona().reto("", "entrar").Challenge))}}
		r := httptest.NewRequest("POST", "/_login", strings.NewReader(form.Encode()))
		r.Host = "127.0.0.1" + puerto
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		if c.g.handler().ServeHTTP(w, r); w.Code != status {
			t.Errorf("%q: %d", puerto, w.Code)
		}
	}
}

// ---- Dar de alta ----

func TestAltaDeLlave(t *testing.T) {
	c := llavesDeDos(t)
	alta := func(n *persona, k *llavetest.Llave, reto string) contesta {
		return n.envia("/_cuenta/llaves", "/_cuenta", url.Values{"action": {"key-add"}, "llave": {string(k.Alta(reto))}})
	}
	nueva := func() *llavetest.Llave { return llavetest.NuevaES256(c.luis.sitio(), "") }
	reto := c.luis.reto("", "alta").Challenge
	for nombre, x := range map[string]string{"entrar": c.luis.reto("", "entrar").Challenge, "confirmar": c.luis.reto("", "confirmar").Challenge, "otra sesión": c.ana.reto("", "alta").Challenge} {
		if r := alta(c.luis, nueva(), x); r.StatusCode != http.StatusBadRequest {
			t.Errorf("reto de %s: %d", nombre, r.StatusCode)
		}
	}
	// La misma, ni en su cuenta ni en otra.
	for _, n := range []*persona{c.luis, c.ana} {
		if r := alta(n, c.deLuis, n.reto("", "alta").Challenge); r.StatusCode != http.StatusConflict {
			t.Errorf("repetida: %d", r.StatusCode)
		}
	}
	// Sin CSRF, sin sesión y con un token, no.
	k := nueva()
	form := url.Values{"action": {"key-add"}, "llave": {string(k.Alta(reto))}}
	if r := c.luis.post("/_cuenta", form); r.StatusCode != http.StatusForbidden {
		t.Errorf("sin CSRF: %d", r.StatusCode)
	}
	if r := c.persona().post("/_cuenta", form); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("sin sesión: %d", r.StatusCode)
	}
	c.luis.cab = map[string]string{"Authorization": "Bearer token-de-prueba-agente-luis"}
	if r := c.luis.post("/_cuenta", form); r.StatusCode != http.StatusForbidden {
		t.Errorf("con un token: %d", r.StatusCode)
	}
	c.luis.cab = nil
	if r := alta(c.luis, k, reto); r.StatusCode != http.StatusOK {
		t.Fatalf("%d", r.StatusCode)
	}
	if r := alta(c.luis, nueva(), reto); r.StatusCode != http.StatusBadRequest {
		t.Errorf("el mismo reto dos veces: %d", r.StatusCode)
	}
	if len(c.llavero("luis")) != 2 || len(c.llavero("ana")) != 1 {
		t.Fatal("han entrado otras")
	}
	// Sin haber confirmado hace poco, a confirmar.
	c.reloj.pasa(codigoReciente + time.Second)
	c.luis.quiere(c.luis.get("/_cuenta/llaves"), http.StatusSeeOther, "/_confirmar?next=%2F_cuenta%2Fllaves")
	m := reCSRF.FindStringSubmatch(c.luis.get("/_cuenta").texto)
	for _, accion := range []string{"key-add", "key-remove"} {
		c.luis.quiere(c.luis.post("/_cuenta", url.Values{"action": {accion}, "csrf": {m[1]}, "id": {c.llavero("luis")[0].Corto}}), http.StatusSeeOther, "/_confirmar?next=%2F_cuenta%2Fllaves")
	}

	// Una cuenta sin código no puede.
	i := de2c(t)
	n := i.persona()
	i.entra(n, "luis", "clave-de-luis-2c", nil)
	if r := n.get("/_cuenta/llaves"); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "/_cuenta/codigo") {
		t.Fatalf("%d", r.StatusCode)
	}
	if r := n.get("/_reto?para=alta"); r.StatusCode != http.StatusConflict {
		t.Fatalf("%d", r.StatusCode)
	}
	id, _ := i.cuenta("luis")
	suelto := llavetest.NuevaES256(n.sitio(), id)
	reto = i.g.cuentas.llaves.retos.Da(usoReto(paraAlta, i.visitaDe(n).Ses), i.reloj.now())
	if r := n.envia("/_cuenta", "/_cuenta", url.Values{"action": {"key-add"}, "llave": {string(suelto.Alta(reto))}}); r.StatusCode != http.StatusConflict || len(i.llavero("luis")) != 0 {
		t.Fatalf("%d", r.StatusCode)
	}
}

func TestNoCabenMasLlaves(t *testing.T) {
	c := llavesDeDos(t)
	for range maxLlaves - 1 {
		c.g.cuentas.llaves.nuevas = newLimiter(maxLlaves, loginWindow)
		c.luis.anade()
	}
	if d := c.luis.get("/_cuenta/llaves"); strings.Contains(d.texto, "key-add") {
		t.Error("se ofrece otra")
	}
	// El reto no se da: el dispositivo crearía una que no se puede guardar.
	c.g.cuentas.llaves.nuevas = newLimiter(maxLlaves, loginWindow)
	if r := c.luis.get("/_reto?para=alta"); r.StatusCode != http.StatusConflict || !strings.Contains(r.texto, "no caben más") {
		t.Errorf("reto: %d %s", r.StatusCode, r.texto)
	}
	k := llavetest.NuevaES256(c.luis.sitio(), "")
	reto := c.g.cuentas.llaves.retos.Da(usoReto(paraAlta, c.visitaDe(c.luis).Ses), c.reloj.now())
	if r := c.luis.envia("/_cuenta/llaves", "/_cuenta", url.Values{"action": {"key-add"}, "llave": {string(k.Alta(reto))}}); r.StatusCode != http.StatusConflict || !strings.Contains(r.texto, "No caben más") {
		t.Fatalf("%d", r.StatusCode)
	}
	list := c.llavero("luis")
	if len(list) != maxLlaves {
		t.Fatal("ha cabido")
	}
	nombres := map[string]bool{} // todas desde el mismo navegador: que se sepa cuál es cada una
	for _, k := range list {
		nombres[k.Nombre] = true
	}
	if len(nombres) != maxLlaves || !nombres[list[0].Nombre+" (2)"] {
		t.Errorf("se llaman igual: %v", nombres)
	}
}

// El tope de altas es de la cuenta: entrar otra vez no lo estrena. Y se dice antes de que el
// dispositivo cree una.
func TestTopeDeAltas(t *testing.T) {
	c := llavesDeDos(t)
	for range maxLlaves - 1 { // la primera la puso llavesDeDos
		c.luis.anade()
		c.luis.envia("/_cuenta/llaves", "/_cuenta", url.Values{"action": {"key-remove"}, "id": {c.llavero("luis")[1].Corto}})
	}
	n := c.siEntra(c.deLuis)
	if r := n.get("/_reto?para=alta"); r.StatusCode != http.StatusTooManyRequests {
		t.Errorf("reto: %d", r.StatusCode)
	}
	k := llavetest.NuevaES256(n.sitio(), "")
	reto := c.g.cuentas.llaves.retos.Da(usoReto(paraAlta, c.visitaDe(n).Ses), c.reloj.now())
	if r := n.envia("/_cuenta/llaves", "/_cuenta", url.Values{"action": {"key-add"}, "llave": {string(k.Alta(reto))}}); r.StatusCode != http.StatusTooManyRequests || !strings.Contains(r.texto, "bórrala de él") {
		t.Errorf("alta: %d", r.StatusCode)
	}
	c.ana.anade()
	c.reloj.pasa(loginWindow)
	n = c.siEntra(c.deLuis)
	n.anade()
}

// Recargar la página de «Llave añadida» la manda otra vez: ni da error ni la repite.
func TestRecargarTrasElAlta(t *testing.T) {
	c := llavesDeDos(t)
	reto := c.luis.reto("", "alta")
	k := llavetest.NuevaES256(c.luis.sitio(), reto.User.ID)
	form := url.Values{"action": {"key-add"}, "llave": {string(k.Alta(reto.Challenge))}}
	for range 2 {
		if r := c.luis.envia("/_cuenta/llaves", "/_cuenta", form); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "Llave añadida.") {
			t.Fatalf("%d %.900s", r.StatusCode, r.texto)
		}
	}
	if len(c.llavero("luis")) != 2 {
		t.Fatal("repetida")
	}
	// La misma respuesta en otra sesión no: ahí no se ha añadido nada.
	if r := c.ana.envia("/_cuenta/llaves", "/_cuenta", form); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("en otra cuenta: %d", r.StatusCode)
	}
}

// Si la contraseña, el código o la sesión cambian mientras se añade, no se añade: se
// llevaría por delante las que sí valen.
func TestAltaConLaCuentaCambiada(t *testing.T) {
	for nombre, cambia := range map[string]func(*conLlaves){
		"otra contraseña": func(c *conLlaves) {
			c.luis.envia("/_cuenta/clave", "/_cuenta", url.Values{"action": {"password"}, "current": {"clave-de-luis-2c"}, "new": {"otra-clave-larga"}, "repeat": {"otra-clave-larga"}})
		},
		"sesión cerrada": func(c *conLlaves) {
			c.g.appSessions.revokeOthers("luis", c.visitaDe(c.luis).Ses.ID, c.reloj.now())
		},
	} {
		t.Run(nombre, func(t *testing.T) {
			c := llavesDeDos(t)
			n := c.siEntra(c.deLuis)
			v := c.visitaDe(n)
			k := llavetest.NuevaES256(n.sitio(), v.Cuenta)
			form := url.Values{"llave": {string(k.Alta(n.reto("", "alta").Challenge))}}
			r := httptest.NewRequest("POST", "/_cuenta", strings.NewReader(form.Encode()))
			r.Host = "127.0.0.1"
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.AddCookie(&http.Cookie{Name: appCookie, Value: n.galleta[appCookie]})
			cambia(c)
			w := httptest.NewRecorder()
			if c.g.ponLlave(w, ponVisita(r, v, v.Ses), v); w.Code != http.StatusConflict {
				t.Errorf("%d", w.Code)
			}
			if len(c.llavero("luis")) != 1 {
				t.Error("se han perdido las que valían")
			}
			c.siEntra(c.deLuis)
		})
	}
}

func TestNombreDeLlave(t *testing.T) {
	const ua = "Mozilla/5.0 (Windows NT 10.0) Chrome/140 Safari/537.36"
	if n := nombreLlave("08987058-cadc-4b81-b6e1-30de50dcbe96", ua); n != "Windows Hello, Chrome en Windows" {
		t.Error(n)
	}
	if n := nombreLlave("00000000-0000-0000-0000-000000000001", ua); n != "Chrome en Windows" {
		t.Error(n)
	}
}

// ---- Quitar una ----

func TestQuitarLlave(t *testing.T) {
	c := llavesDeDos(t)
	segunda := c.luis.anade()
	con1, con2, propia := c.siEntra(c.deLuis), c.siEntra(segunda), c.siEntra(c.deLuis)
	deAna := c.siEntra(c.deAna)
	corto := c.visitaDe(propia).Ses.Llave
	quita := func(n *persona, id string) contesta {
		return n.envia("/_cuenta/llaves", "/_cuenta", url.Values{"action": {"key-remove"}, "id": {id}})
	}
	// Ni la de otro ni una que no hay.
	for _, id := range []string{c.visitaDe(deAna).Ses.Llave, "x", ""} {
		if r := quita(propia, id); r.StatusCode != http.StatusNotFound {
			t.Fatalf("%q: %d", id, r.StatusCode)
		}
	}
	if r := quita(propia, corto); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "Llave quitada.") {
		t.Fatalf("%d %.500s", r.StatusCode, r.texto)
	}
	for nombre, x := range map[string]struct {
		n  *persona
		ok bool
	}{"abierta con ella": {con1, false}, "con otra": {con2, true}, "la que la quita": {propia, true}, "de contraseña": {c.luis, true}, "de Ana": {deAna, true}} {
		if r := x.n.get("/hola/x"); (r.StatusCode == http.StatusOK) != x.ok {
			t.Errorf("%s: %d", nombre, r.StatusCode)
		}
	}
	if v := c.visitaDe(propia); v.Ses.Llave != "" || !v.Reciente {
		t.Errorf("%+v", v.Ses)
	}
	c.noEntra(c.deLuis)
	c.g.repaso(c.reloj.now())
	propia.quiere(propia.get("/hola/x"), http.StatusOK, "")
	c.siEntra(segunda)
	if ev := c.eventos(); !slices.Contains(ev, "llave_quitada") || !slices.Contains(ev, "llave_nueva") {
		t.Error("no queda apuntado")
	}
	if textoSeguridad("llave_nueva") == "" || textoSeguridad("llave_quitada") == "" || textoSeguridad("llaves_rotas") == "" || categoria("llave_fallida") != "Seguridad" {
		t.Error("no avisa")
	}
}

// Quien ha perdido un dispositivo cierra su sesión: que sepa que su llave sigue valiendo.
func TestCerrarSesionesHablaDeLasLlaves(t *testing.T) {
	c := llavesDeDos(t)
	const dice = "Tus llaves de acceso siguen valiendo: si has perdido un dispositivo, quita la suya."
	movil := c.siEntra(c.deLuis)
	for _, form := range []url.Values{{"action": {"logout-one"}, "id": {c.visitaDe(movil).Ses.ID}}, {"action": {"logout-others"}}} {
		if r := c.luis.envia("/_cuenta", "/_cuenta", form); r.StatusCode != http.StatusOK || !strings.Contains(r.texto, dice) || !strings.Contains(r.texto, "quita también su llave de acceso") {
			t.Errorf("%v: %d", form, r.StatusCode)
		}
	}
	c.luis.envia("/_cuenta/llaves", "/_cuenta", url.Values{"action": {"key-remove"}, "id": {c.llavero("luis")[0].Corto}})
	if r := c.luis.envia("/_cuenta", "/_cuenta", url.Values{"action": {"logout-others"}}); strings.Contains(r.texto, dice) || strings.Contains(r.texto, "su llave de acceso") {
		t.Error("lo dice sin tener ninguna")
	}
}

// El repaso cierra las de una llave que ya no está; si no se sabe, ninguna.
func TestRepasoDeSesionesConLlave(t *testing.T) {
	c := llavesDeDos(t)
	n := c.siEntra(c.deLuis)
	c.g.repaso(c.reloj.now())
	n.quiere(n.get("/hola/x"), http.StatusOK, "")
	clave := filepath.Join(c.srv, "env", "clave-datos")
	b, _ := os.ReadFile(clave)
	os.WriteFile(clave, []byte("corta"), 0o600)
	c.arranca() // con la clave ilegible
	n.base = c.gw.URL
	n.quiere(n.get("/hola/x"), http.StatusOK, "")
	if _, err := os.Stat(c.fichero("llaves.json")); err != nil {
		t.Fatal("aparta un fichero que está bien")
	}
	os.WriteFile(clave, b, 0o600)
	c.arranca()
	n.base = c.gw.URL
	n.quiere(n.get("/hola/x"), http.StatusOK, "")
	c.g.cuentas.llaves.cambia(func(m map[string]llavero) error {
		id, _ := c.cuenta("luis")
		l := m[id]
		l.Llaves = nil
		m[id] = l
		return nil
	})
	c.g.repaso(c.reloj.now())
	if r := n.get("/hola/x"); r.StatusCode == http.StatusOK {
		t.Fatal("sigue abierta")
	}
}

// ---- Cada camino que se las lleva, y los que no ----

func TestLoQueQuitaLasLlaves(t *testing.T) {
	orden := func(args ...string) func(*conLlaves) string {
		return func(c *conLlaves) string {
			out, err := c.orden(args...)
			if err != nil {
				c.t.Fatal(err)
			}
			return out
		}
	}
	mal := func(c *conLlaves, err error) string {
		if err != nil {
			c.t.Fatal(err)
		}
		return ""
	}
	for nombre, x := range map[string]struct {
		hace    func(*conLlaves) string
		de      []string // de quién se van
		siguen  []string
		consola bool
	}{
		"las quita él": {func(c *conLlaves) string {
			r := c.luis.envia("/_cuenta/codigo", "/_cuenta", url.Values{"action": {"factor-remove"}, "current": {"clave-de-luis-2c"}})
			if r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "tus llaves de acceso") {
				c.t.Fatalf("%d %.500s", r.StatusCode, r.texto)
			}
			return ""
		}, []string{"luis"}, []string{"ana"}, false},
		"Quitar su código":      {func(c *conLlaves) string { return mal(c, c.g.quitaCodigo("luis")) }, []string{"luis"}, []string{"ana"}, false},
		"Nueva contraseña":      {func(c *conLlaves) string { _, err := c.g.claveNueva("ana"); return mal(c, err) }, []string{"ana"}, []string{"luis"}, false},
		"baja":                  {func(c *conLlaves) string { return mal(c, c.g.bajaCuenta("luis")) }, []string{"luis"}, []string{"ana"}, false},
		"consola: sin-codigo":   {orden("sin-codigo", "luis"), []string{"luis"}, []string{"ana"}, true},
		"consola: clave":        {orden("clave", "luis"), []string{"luis"}, []string{"ana"}, true},
		"consola: clave de Ana": {orden("clave", "ana"), []string{"ana"}, []string{"luis"}, true},
		"consola: desvincular":  {orden("desvincular"), []string{"ana"}, []string{"luis"}, true},
		"consola: lista":        {orden("lista"), nil, []string{"ana", "luis"}, false},
		"consola: totp":         {func(c *conLlaves) string { c.totpPorConsola(); return "" }, []string{"ana"}, []string{"luis"}, false},
		"consola: vincular a Luis": {func(c *conLlaves) string {
			c.g.users.update("luis", func(u *appUser) error { u.Role = "admin"; return nil })
			return orden("vincular", "luis")(c)
		}, []string{"ana", "luis"}, nil, true},
		"consola: reparar": {func(c *conLlaves) string {
			os.WriteFile(c.fichero("gateway-accounts.json"), []byte("{roto"), 0o600)
			return orden("reparar")(c)
		}, []string{"ana", "luis"}, nil, true},
		// La 4c no sabe que hay llaves.
		"nueva contraseña desde la 4c": {func(c *conLlaves) string { _, err := c.g.users.resetPassword("luis"); return mal(c, err) }, []string{"luis"}, []string{"ana"}, false},
		"desde la 4c": {func(c *conLlaves) string {
			id, _ := c.cuenta("luis")
			c.g.cuentas.sinFactor(id)
			c.conCodigo("luis")
			return ""
		}, []string{"luis"}, []string{"ana"}, false},
	} {
		t.Run(nombre, func(t *testing.T) {
			c := llavesDeDos(t)
			llaves := map[string]*llavetest.Llave{"ana": c.deAna, "luis": c.deLuis}
			con := map[string]*persona{"ana": c.siEntra(c.deAna), "luis": c.siEntra(c.deLuis)}
			out := x.hace(c)
			if x.consola && !strings.Contains(out, "laves de acceso") {
				t.Errorf("no lo dice: %s", out)
			}
			// Desde la petición siguiente, sin esperar al repaso.
			for _, u := range x.de {
				c.noEntra(llaves[u])
				if nombre == "consola: reparar" { // su contraseña y su código son los mismos: la cierra el repaso
					c.g.repaso(c.reloj.now())
				}
				if con[u].get("/hola/x").StatusCode == http.StatusOK {
					t.Errorf("la sesión que abrió la llave de %s sigue", u)
				}
			}
			for _, u := range x.siguen {
				c.siEntra(llaves[u])
			}
			c.g.repaso(c.reloj.now())
			if m, _, err := c.g.cuentas.llaves.lee(); err != nil || len(m) != len(x.siguen) {
				t.Errorf("quedan las de %d cuentas: %v", len(m), err)
			}
			if len(x.de) > 0 && nombre != "consola: reparar" && !slices.Contains(c.eventos(), "llave_quitada") {
				t.Error("no queda apuntado")
			}
		})
	}
}

// Cambiar uno mismo la contraseña o el código no las quita, y se dice.
func TestCambiarLoSuyoNoQuitaLasLlaves(t *testing.T) {
	c := llavesDeDos(t)
	r := c.luis.envia("/_cuenta/clave", "/_cuenta", url.Values{"action": {"password"}, "current": {"clave-de-luis-2c"}, "new": {"otra-clave-larga"}, "repeat": {"otra-clave-larga"}})
	if r.StatusCode != http.StatusOK || !strings.Contains(r.texto, "Tus llaves de acceso siguen valiendo") || !strings.Contains(r.texto, "/_cuenta/llaves") {
		t.Fatalf("%d %.900s", r.StatusCode, r.texto)
	}
	c.siEntra(c.deLuis)
	for user, n := range map[string]*persona{"ana": c.ana, "luis": c.luis} {
		clave := map[string]string{"ana": "clave-de-ana-2c", "luis": "otra-clave-larga"}[user]
		if _, codes := c.activa(n, clave); len(codes) == 0 {
			t.Fatal(user)
		}
		c.g.repaso(c.reloj.now())
	}
	c.siEntra(c.deLuis)
	c.siEntra(c.deAna).get("/administracion/")
	c.arranca()
	c.siEntra(c.deLuis)
}

// ---- El disco ----

func TestFicheroDeLlavesDanado(t *testing.T) {
	c := llavesDeDos(t)
	n := c.siEntra(c.deLuis)
	os.WriteFile(c.fichero("llaves.json"), []byte(`{"sealed":"AAAA"}`), 0o600)
	c.noEntra(c.deLuis)
	c.g.repaso(c.reloj.now())
	c.g.repaso(c.reloj.now())
	veces := 0
	for _, e := range c.eventos() {
		if e == "llaves_rotas" {
			veces++
		}
	}
	apartados, _ := filepath.Glob(c.fichero("llaves.json.roto-*"))
	if veces != 1 || len(apartados) != 1 {
		t.Fatalf("%d avisos, %d apartados", veces, len(apartados))
	}
	n.quiere(n.get("/hola/x"), http.StatusOK, "") // no se cierra nada sin saber
	otro := c.persona()
	c.entra(otro, "luis", "clave-de-luis-2c", c.secretoLuis)
	if r := otro.get("/_login"); r.StatusCode == http.StatusInternalServerError {
		t.Fatal("la página se rompe")
	}
	k := otro.anade()
	c.siEntra(k)
	c.g.repaso(c.reloj.now())
	n.quiere(n.get("/hola/x"), http.StatusOK, "")
}

func TestLlavesConElDiscoLleno(t *testing.T) {
	c := llavesDeDos(t)
	contada := llavetest.NuevaES256(c.luis.sitio(), "")
	contada.Cuenta = 1
	if r := c.luis.pon(contada); r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode)
	}
	bueno := guardarFichero
	defer func() { guardarFichero = bueno }()
	guardarFichero = func(string, []byte) error { return errors.New("lleno") }
	copia := *contada
	n := c.siEntra(contada)
	c.noEntra(&copia) // el contador vale aunque no se guarde
	k := llavetest.NuevaES256(n.sitio(), "")
	if r := n.pon(k); r.StatusCode != http.StatusInternalServerError || !strings.Contains(r.texto, "espacio libre") {
		t.Fatalf("alta: %d %.400s", r.StatusCode, r.texto)
	}
	c.noEntra(k)
	otra := c.siEntra(c.deLuis)
	corto := c.visitaDe(otra).Ses.Llave
	r := n.envia("/_cuenta/llaves", "/_cuenta", url.Values{"action": {"key-remove"}, "id": {corto}})
	if r.StatusCode != http.StatusInternalServerError || !strings.Contains(r.texto, "espacio libre") {
		t.Fatalf("quitar: %d %.400s", r.StatusCode, r.texto)
	}
	c.noEntra(c.deLuis)
	if otra.get("/hola/x").StatusCode == http.StatusOK {
		t.Error("su sesión sigue")
	}
	c.g.repaso(c.reloj.now())
	// Con sitio, el repaso lo guarda todo.
	guardarFichero = bueno
	c.g.repaso(c.reloj.now())
	if l := c.llavero("luis"); len(l) != 1 || l[0].Cuenta != contada.Cuenta || l[0].Uso.IsZero() {
		t.Fatalf("%+v", l)
	}
	c.arranca()
	c.noEntra(c.deLuis)
	c.siEntra(contada)
}

// Lo que pone la pasarela y lo que quita la consola a la vez no se pisan.
func TestLlavesEnDosProcesos(t *testing.T) {
	c := llavesDeDos(t)
	otro := newLlaveStore(filepath.Join(c.srv, "state"), filepath.Join(c.srv, "env"))
	var wg sync.WaitGroup
	for k := range 8 {
		id := "acc_prueba" + string('a'+byte(k))
		s := []*llaveStore{otro, c.g.cuentas.llaves}[k%2]
		wg.Go(func() {
			if err := s.pon(id, "c", "f", llaveGuardada{Llave: llave.Llave{ID: []byte(id)}, Corto: id}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if m, _, _ := c.g.cuentas.llaves.lee(); len(m) != 10 {
		t.Fatalf("%d", len(m))
	}
}

// ---- Lo que no sale ----

func TestLlavesNoSeCuentan(t *testing.T) {
	c := llavesDeDos(t)
	var log bytes.Buffer
	var mu sync.Mutex
	c.g.log = slog.New(slog.NewTextHandler(escribeCon(func(b []byte) { mu.Lock(); log.Write(b); mu.Unlock() }), nil))
	c.g.audit.log = c.g.log
	n := c.siEntra(c.deLuis)
	c.noEntra(llavetest.NuevaES256(n.sitio(), string(c.deLuis.Usuario)))
	n.envia("/_cuenta/llaves", "/_cuenta", url.Values{"action": {"key-add"}, "llave": {`{"id":"` + llavetest.B64(c.deLuis.ID) + `"}`}})
	n.envia("/_cuenta/llaves", "/_cuenta", url.Values{"action": {"key-remove"}, "id": {c.visitaDe(n).Ses.Llave}})
	mu.Lock()
	defer mu.Unlock()
	id := llavetest.B64(c.deLuis.ID)
	hex := base64.StdEncoding.EncodeToString(c.deLuis.ID)
	for _, s := range []string{id, hex, string(c.deLuis.Usuario)} {
		if strings.Contains(log.String(), s) {
			t.Errorf("el log lleva %q", s)
		}
		for _, f := range []string{"audit.jsonl", auditFallos, "llaves.json", "gateway-app-sessions.json"} {
			if strings.Contains(c.lee(f), s) {
				t.Errorf("%s lleva %q", f, s)
			}
		}
	}
	if strings.Contains(c.lee("llaves.json"), "nombre") {
		t.Error("en claro")
	}
}

type escribeCon func([]byte)

func (f escribeCon) Write(b []byte) (int, error) { f(b); return len(b), nil }

// ---- La 4c ----

// sesion4c es la sesión de la versión 4c (f2a2c35): lo que no conoce, lo tira.
type sesion4c struct {
	ID       string    `json:"id"`
	User     string    `json:"user,omitempty"`
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"last_seen"`
	IP       string    `json:"ip"`
	Agent    string    `json:"agent"`
	CSRF     string    `json:"csrf"`
	Cred     string    `json:"cred,omitempty"`
	Fac      string    `json:"fac,omitempty"`
	AMR      string    `json:"amr,omitempty"`
	FactorAt time.Time `json:"factor_at,omitzero"`
	Renovada time.Time `json:"renovada,omitzero"`
	Hasta    time.Time `json:"hasta,omitzero"`
}

func TestVueltaALa4cYOtraVezAqui(t *testing.T) {
	c := llavesDeDos(t)
	n, conf := c.siEntra(c.deLuis), c.siEntra(c.deLuis)
	antes := c.lee("llaves.json")
	// Allí la sesión vale (la contraseña y el código son los de ahora) y no cuenta como con
	// código: solo lo hacen pwd+otp y pwd+rec. Una confirma allí con su código.
	reescribe2c[sesion4c](c.instalacion, "gateway-app-sessions.json", func(m map[string]sesion4c) {
		for _, x := range []*persona{n, conf} {
			s := m[hashSession(x.galleta[appCookie])]
			_, cta := c.cuenta("luis")
			if s.User != "luis" || s.Fac != cta.Factor.ID || s.Cred != c.credDe("luis") || s.AMR == "" || s.AMR == amrOTP || s.AMR == amrRec {
				t.Fatalf("%+v", s)
			}
		}
		h := hashSession(conf.galleta[appCookie])
		s := m[h]
		s.AMR, s.FactorAt = amrOTP, c.reloj.now()
		m[h] = s
	})
	reescribe2c[cuenta](c.instalacion, "gateway-accounts.json", nil)
	c.arranca()
	n.base, conf.base = c.gw.URL, c.gw.URL
	c.luis.base = c.gw.URL
	if c.lee("llaves.json") != antes {
		t.Error("al volver cambia el fichero")
	}
	for _, x := range []*persona{n, conf, c.luis} {
		x.quiere(x.get("/hola/x"), http.StatusOK, "")
	}
	c.siEntra(c.deAna)
	// La que ha perdido con cuál se abrió se cierra también al quitarla.
	corto := c.llavero("luis")[0].Corto
	c.siEntra(c.deLuis)
	if r := c.luis.envia("/_cuenta/llaves", "/_cuenta", url.Values{"action": {"key-remove"}, "id": {corto}}); r.StatusCode != http.StatusOK {
		t.Fatalf("%d", r.StatusCode)
	}
	if n.get("/hola/x").StatusCode == http.StatusOK {
		t.Error("sigue abierta la que se abrió con ella")
	}
	c.luis.quiere(c.luis.get("/hola/x"), http.StatusOK, "")
}

// Que las páginas de verdad pinten lo que se les da.
func TestPaginaDeLlaves(t *testing.T) {
	c := llavesDeDos(t)
	c.siEntra(c.deLuis)
	r := c.luis.get("/_cuenta/llaves")
	if r.StatusCode != http.StatusOK || !strings.Contains(r.texto, c.llavero("luis")[0].Corto) || strings.Contains(r.texto, llavetest.B64(c.deLuis.ID)) {
		t.Fatalf("%d %.900s", r.StatusCode, r.texto)
	}
	for _, d := range []hub.Llaves{{SinCodigo: true}, {Llena: true}} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/_cuenta/llaves", nil)
		d.Marco = c.g.marco(req, "Llaves de acceso")
		if c.g.pinta(w, req, http.StatusOK, kitHub(), "cuenta-llaves", &d); w.Code != http.StatusOK {
			t.Errorf("%+v: %d", d, w.Code)
		}
	}
}
