package gateway

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"homeserver/platform/statefile"
)

// enConsola da las órdenes como otro proceso: con sus propios almacenes sobre los mismos
// ficheros, y con la pasarela en marcha.
func (i *instalacion) enConsola() (*consolaCuentas, *bytes.Buffer) {
	var out bytes.Buffer
	return &consolaCuentas{
		users: &userStore{path: i.fichero("gateway-users.json")}, cuentas: newCuentaStore(filepath.Join(i.srv, "state"), filepath.Join(i.srv, "env"), ""),
		recovery: &recoveryStore{path: i.fichero("gateway-recovery.json")}, tokens: &tokenStore{path: i.fichero("gateway-tokens.json")},
		audit: &auditLog{path: i.fichero("audit.jsonl"), log: i.g.log}, out: &out,
	}, &out
}

// totpPorConsola es «gateway totp»: lee la clave que enseña y escribe el código.
func (i *instalacion) totpPorConsola() []byte {
	i.t.Helper()
	c, out := i.enConsola()
	txt := newTOTPSecret()
	secreto, _ := leeSecreto(txt)
	in := strings.NewReader("000000\n" + totpCode(secreto, pasoDe(i.reloj.now())) + "\n")
	if err := c.codigoNuevo(in, txt, i.reloj.now); err != nil {
		i.t.Fatal(err)
	}
	if !strings.Contains(out.String(), txt) || strings.Count(out.String(), "\n  ") != nCodigos {
		i.t.Fatalf("no enseña la clave y los códigos: %s", out)
	}
	return secreto
}

func (i *instalacion) orden(args ...string) (string, error) {
	c, out := i.enConsola()
	err := c.cuenta(args)
	return out.String(), err
}

func TestTOTPPorConsolaConLaPasarelaEnMarcha(t *testing.T) {
	i := de2c(t)
	ana, luis := i.persona(), i.persona()
	i.entra(ana, "ana", "clave-de-ana-2c", i.secret)
	i.entra(luis, "luis", "clave-de-luis-2c", nil)
	panel := i.persona()
	panel.quiere(panel.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	secreto := i.totpPorConsola()
	if panel.get("/administracion/").StatusCode == http.StatusOK {
		t.Fatal("la del panel, con el código de antes, sigue abierta")
	}
	// Vale desde la petición siguiente, cierra las de la unida y no toca a los demás.
	if ana.get("/hola/x").StatusCode == http.StatusOK {
		t.Fatal("la sesión con el código de antes sigue abierta")
	}
	if luis.get("/hola/x").StatusCode != http.StatusOK {
		t.Fatal("cierra la de otro")
	}
	if i.g.cuentas.gasta(clavePanel, i.g.cuentas.panel.actual(), totpCode(secreto, pasoDe(i.reloj.now())), i.reloj.now()) {
		t.Fatal("el código escrito en la consola vale otra vez")
	}
	i.entra(ana, "ana", "clave-de-ana-2c", secreto)
	if !slices.Contains(i.eventos(), "codigo_cambiado") {
		t.Error("sin apuntar")
	}
	// Tres códigos mal: no cambia nada.
	c, _ := i.enConsola()
	if err := c.codigoNuevo(strings.NewReader("1\n2\n3\n"), newTOTPSecret(), i.reloj.now); err == nil || i.g.cuentas.panel.actual().id != idFactor(secreto) {
		t.Fatalf("cambia sin comprobar: %v", err)
	}
}

func TestOrdenesDeCuentas(t *testing.T) {
	i := de2c(t)
	secreto, _ := i.conCodigo("luis")
	ana, luis := i.persona(), i.persona()
	i.entra(ana, "ana", "clave-de-ana-2c", i.secret)
	i.entra(luis, "luis", "clave-de-luis-2c", secreto)

	for _, mal := range [][]string{{}, {"nada"}, {"vincular"}, {"vincular", "nadie"}, {"vincular", "luis"}, {"vincular", "eva"}, {"vincular", "ana"}, {"lista", "ana"},
		{"clave", "nadie"}, {"sin-codigo", "ana"}, {"sin-codigo", "eva"}, {"reparar"}} {
		if out, err := i.orden(mal...); err == nil {
			t.Errorf("%v: %s", mal, out)
		}
	}
	idAna, _ := i.cuenta("ana")
	out, err := i.orden("lista")
	for _, want := range []string{idAna + "  abre Administración, con código", "desactivada"} {
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("lista: %v %s", err, out)
		}
	}

	out, err = i.orden("clave", "Luis")
	campos := strings.Fields(out)
	if err != nil || luis.get("/hola/x").StatusCode == http.StatusOK {
		t.Fatalf("clave: %v", err)
	}
	clave := ""
	for k, c := range campos {
		if c == "enseñar):" {
			clave = campos[k+1]
		}
	}
	i.entra(luis, "luis", clave, secreto)

	if out, err = i.orden("sin-codigo", "luis"); err != nil || luis.get("/hola/x").StatusCode == http.StatusOK {
		t.Fatalf("sin-codigo: %v %s", err, out)
	}
	i.entra(luis, "luis", clave, nil)

	if _, err = i.orden("desvincular"); err != nil || ana.get("/hola/x").StatusCode == http.StatusOK {
		t.Fatalf("desvincular: %v", err)
	}
	if _, err = i.orden("desvincular"); err == nil {
		t.Error("desvincula dos veces")
	}
	// Otra persona pasa a abrirla: pierde su código propio, y el suyo es ya el del panel.
	i.conCodigo("luis")
	i.g.users.update("luis", func(u *appUser) error { u.Role = "admin"; return nil })
	if out, err = i.orden("vincular", "luis"); err != nil || !strings.Contains(out, "ya no vale") {
		t.Fatalf("vincular: %v %s", err, out)
	}
	i.entra(luis, "luis", clave, i.secret)
	luis.quiere(luis.get("/administracion/"), http.StatusOK, "")
	i.entra(ana, "ana", "clave-de-ana-2c", nil)
	if r := ana.get("/administracion/"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("Ana sigue entrando: %d", r.StatusCode)
	}
	if out, err = i.orden("vincular", "ana"); err != nil || !strings.Contains(out, "luis ya no abre") {
		t.Fatalf("de uno a otro: %v %s", err, out)
	}

	os.WriteFile(i.fichero("gateway-accounts.json"), []byte("{"), 0o600)
	if _, err = i.orden("lista"); !errors.Is(err, errCuentasRotas) || !strings.Contains(err.Error(), "reparar") {
		t.Errorf("lista con el fichero roto: %v", err)
	}
	if _, err = i.orden("clave", "luis"); err != nil {
		t.Errorf("clave con el fichero roto: %v", err)
	}
	if out, err = i.orden("reparar"); err != nil || !strings.Contains(out, "eva") || !strings.Contains(out, "ninguna cuenta") { // Ana y Luis son admin
		t.Errorf("reparar: %v %s", err, out)
	}
	for _, e := range i.g.audit.recientes(1000) {
		if strings.HasPrefix(e.Event, "cuenta") && e.Detail["origen"] == "" || e.Event == "usuario_reset" && e.Detail["origen"] != "consola" {
			t.Errorf("sin origen: %+v", e)
		}
		for _, v := range e.Detail {
			if v == clave {
				t.Error("la contraseña temporal, en la auditoría")
			}
		}
	}
}

// La consola puede ir antes que el primer arranque: hace lo mismo que el repaso.
func TestConsolaAntesDeArrancar(t *testing.T) {
	i := de2c(t)
	os.Remove(i.fichero("gateway-accounts.json"))
	out, err := i.orden("lista")
	if err != nil || !strings.Contains(out, "abre Administración") {
		t.Fatalf("%v %s", err, out)
	}
	id, _ := i.cuenta("ana")
	i.arranca()
	if id2, c := i.cuenta("ana"); id2 != id || !c.Panel {
		t.Fatal("la pasarela rehace lo de la consola")
	}
	// Una cuenta creada otra vez en la 2c, vista antes por la consola: sus tokens también se van.
	reescribe2c(i, "gateway-users.json", func(m map[string]usuario2c) {
		u := m["luis"]
		u.Created = ahora2c
		m["luis"] = u
	})
	if _, err := i.orden("lista"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := i.g.tokens.check("token-de-prueba-agente-luis", "hola", ahora2c); ok {
		t.Error("el token del anterior sigue valiendo")
	}
}

// La pasarela y la consola escribiendo a la vez: no se pierde nada de nadie.
func TestDosProcesosEscribiendo(t *testing.T) {
	i := de2c(t)
	c, _ := i.enConsola()
	id, _ := i.cuenta("luis")
	var wg sync.WaitGroup
	const n = 15
	wg.Go(func() {
		for k := range n {
			i.g.cuentas.dispositivo(id, string(rune('a'+k)))
			i.g.users.update("ana", func(u *appUser) error { u.Apps = append(u.Apps, "g"+string(rune('a'+k))); return nil })
		}
	})
	wg.Go(func() {
		idAna, _ := i.cuenta("ana")
		for k := range n {
			c.cuentas.dispositivo(idAna, string(rune('A'+k)))
			c.users.update("ana", func(u *appUser) error { u.Apps = append(u.Apps, "c"+string(rune('a'+k))); return nil })
		}
	})
	wg.Wait()
	idAna, _ := i.cuenta("ana")
	if a, b := len(i.cuentaDe(id).Devices), len(i.cuentaDe(idAna).Devices); a != n || b != n {
		t.Errorf("dispositivos: %d y %d", a, b)
	}
	if u, _ := i.g.users.get("ana"); len(u.Apps) != 2+2*n {
		t.Errorf("apps: %d", len(u.Apps))
	}
}

// ---- gateway.env ----

func TestSetEnvNoPierdeNada(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.env")
	larga := strings.Repeat("x", 200_000) // más de lo que admite bufio.Scanner
	os.WriteFile(path, []byte("A='1'\r\nLARGA="+larga+"\nGATEWAY_PASSWORD_HASH='h$1'\n# nota\nSIN_SALTO=1"), 0o600)
	if err := setEnv(path, claveTOTP, "ABC"); err != nil {
		t.Fatal(err)
	}
	if err := setEnv(path, claveTOTP, "DEF"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if want := "A='1'\nLARGA=" + larga + "\nGATEWAY_PASSWORD_HASH='h$1'\n# nota\nSIN_SALTO=1\nGATEWAY_TOTP_SECRET='DEF'\n"; string(b) != want {
		t.Fatalf("%.300q", b)
	}
	// Si no se puede leer, no se escribe: se perdería la contraseña del panel.
	guardaCon(t, func(string, []byte) error { t.Error("escribe sin haber leído"); return nil })
	if err := setEnv(dir, claveTOTP, "ABC"); err == nil {
		t.Fatal("da por hecho lo que no ha hecho")
	}
}

func TestFactorDeGatewayEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.env")
	uno, dos := newTOTPSecret(), newTOTPSecret()
	id := func(s string) string { b, _ := leeSecreto(s); return idFactor(b) }
	p := nuevoFactorPanel(path, uno)
	if p.actual().id != id(uno) {
		t.Fatal("sin fichero vale el de la variable de entorno")
	}
	for _, linea := range []string{claveTOTP + "='" + dos + "'", claveTOTP + "=" + dos, claveTOTP + `="` + strings.ToLower(dos) + `"`, "export " + claveTOTP + "=" + dos,
		claveTOTP + "=" + uno + "\n" + claveTOTP + "=" + dos} {
		p = nuevoFactorPanel(path, uno)
		os.WriteFile(path, []byte("X=1\n"+linea+"\n"), 0o600)
		if p.actual().id != id(dos) {
			t.Errorf("%q: no manda el fichero", linea)
		}
		// Sin la línea, ilegible o borrado: el último conocido, nunca «sin código».
		for _, malo := range []string{"X=1\n", claveTOTP + "=nada\n", ""} {
			if os.WriteFile(path, []byte(malo), 0o600); p.actual().id != id(dos) {
				t.Errorf("%q: se queda sin código", malo)
			}
		}
		if os.Remove(path); p.actual().id != id(dos) {
			t.Error("borrado: se queda sin código")
		}
	}
	// Dos cambios seguidos con la misma fecha y el mismo tamaño.
	at := time.Now()
	for _, s := range []string{uno, dos} {
		statefile.Write(path, []byte(claveTOTP+"="+s))
		os.Chtimes(path, at, at)
		if p.actual().id != id(s) {
			t.Fatal("se queda con el de antes")
		}
	}
	if nuevoFactorPanel(filepath.Join(t.TempDir(), "x"), "").actual().id != "" {
		t.Fatal("sin secreto en ningún sitio hay código")
	}
}
