package gateway

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func auditoriaDe(t *testing.T, r *reloj) *auditLog {
	return &auditLog{path: filepath.Join(t.TempDir(), "audit.jsonl"), log: slog.New(slog.DiscardHandler), now: r.now}
}

// Una avalancha desde fuera no borra la historia ni llena el disco.
func TestAuditoriaInundada(t *testing.T) {
	r := &reloj{t: ahora2c}
	a := auditoriaDe(t, r)
	a.add("cuenta_vinculada", "", map[string]string{"usuario": "ana"})
	for k := range 50_000 {
		a.add("app_login_fallido", fmt.Sprintf("198.%d.%d.%d", 18+k%2, k/250%250, k%250), map[string]string{"usuario": "(desconocido)"})
	}
	if e := tailJSONL[auditEvent](a.path, 10); len(e) != 1 || e[0].Event != "cuenta_vinculada" {
		t.Fatalf("en audit.jsonl: %+v", e)
	}
	r.pasa(ventanaFallos)
	a.repaso(r.now())
	lineas := tailJSONL[auditEvent](a.fallos(), 100_000)
	if len(lineas) > 2*(maxGrupos+1) || len(a.grupos) != 0 {
		t.Fatalf("%d líneas, %d grupos", len(lineas), len(a.grupos))
	}
	// Pero no se pierde la cuenta.
	total := 0
	for _, e := range lineas {
		if v := e.Detail["veces"]; v == "" {
			total++
		} else {
			var n int
			fmt.Sscan(v, &n)
			total += n
		}
	}
	if total != 50_000 {
		t.Fatalf("suman %d", total)
	}
}

func TestAuditoriaAgrupada(t *testing.T) {
	r := &reloj{t: ahora2c}
	a := auditoriaDe(t, r)
	malo := func(ip, user, motivo string) {
		a.add("codigo_fallido", ip, map[string]string{"usuario": user, "motivo": motivo})
	}
	malo("192.0.2.1", "ana", "x")
	if len(tailJSONL[auditEvent](a.fallos(), 9)) != 1 {
		t.Fatal("el primero no se escribe ya")
	}
	malo("192.0.2.1", "ana", "x")
	malo("192.0.2.1", "ana", "x")
	malo("192.0.2.2", "ana", "x")
	malo("192.0.2.1", "luis", "x")
	malo("192.0.2.1", "ana", "y")
	if n := len(tailJSONL[auditEvent](a.fallos(), 9)); n != 4 {
		t.Fatalf("%d líneas: red, cuenta y motivo van aparte", n)
	}
	r.pasa(ventanaFallos)
	malo("192.0.2.1", "ana", "x") // cierra la ventana y abre otra
	got := tailJSONL[auditEvent](a.fallos(), 9)
	if len(got) != 6 || got[1].Detail["veces"] != "2" || got[1].Detail["desde"] != ahora2c.Format(time.RFC3339) || got[1].Detail["usuario"] != "ana" || got[0].Detail["veces"] != "" {
		t.Fatalf("%+v", got)
	}
	malo("192.0.2.1", "ana", "x")
	a.parar()
	if got = tailJSONL[auditEvent](a.fallos(), 1); got[0].Detail["veces"] != "1" {
		t.Fatalf("al parar: %+v", got)
	}
	// Todos juntos, del más nuevo al más antiguo.
	a.add("login", "", nil)
	r.pasa(time.Second)
	malo("192.0.2.9", "", "")
	if got = a.recientes(2); len(got) != 2 || got[0].Event != "codigo_fallido" || got[1].Event != "login" {
		t.Fatalf("recientes: %+v", got)
	}
}

// Un año después no queda nada de lo de hoy.
func TestAuditoriaCaduca(t *testing.T) {
	r := &reloj{t: ahora2c}
	a := auditoriaDe(t, r)
	a.add("login", "", nil)
	a.add("codigo_fallido", "192.0.2.1", nil)
	hay := func(p string) bool { _, err := os.Stat(p); return err == nil }
	for d := range 400 {
		r.pasa(dia)
		if d%30 == 0 && d < 200 {
			a.add("logout", "", nil)
		}
		a.repaso(r.now())
		switch d {
		case 88:
			if !hay(a.fallos()) {
				t.Error("fallos: antes de tiempo")
			}
		case 91:
			if hay(a.fallos()) {
				t.Error("fallos: no rota a los 90 días")
			}
		case 178:
			if !hay(a.path) || hay(a.path+".1") {
				t.Error("antes de tiempo")
			}
		case 181:
			if !hay(a.path + ".1") {
				t.Error("no rota a los 180 días")
			}
		}
	}
	if hay(a.fallos()+".1") || hay(a.path+".1") {
		t.Error("lo rotado no se borra")
	}
}

func TestCategorias(t *testing.T) {
	for e, want := range map[string]string{"codigo_fallido": "Seguridad", "dispositivo_nuevo": "Seguridad", "login": "Seguridad", "token_creado": "Seguridad", "cuentas_rotas": "Seguridad",
		"usuario_create": "Cuentas", "app_nombre": "Cuentas", "copias_clave": "Servidor", "reinicio": "Servidor"} {
		if got := categoria(e); got != want {
			t.Errorf("%s: %s", e, got)
		}
	}
}

// ---- Avisos ----

func TestAvisosDeSeguridad(t *testing.T) {
	i := de2c(t)
	i.g.audit.now = i.reloj.now
	c, s := defaultAlerts(), &alertsState{}
	apunta := func(evento string) {
		i.reloj.pasa(time.Second)
		i.g.audit.add(evento, "192.0.2.7", map[string]string{"usuario": "ana"})
	}
	ronda := func() (out []string) {
		i.reloj.pasa(time.Minute)
		i.g.alertSecurity(c, s, func(kind, text string) {
			if kind != "seguridad" {
				t.Errorf("clase %q", kind)
			}
			out = append(out, text)
		})
		return out
	}
	i.g.audit.add("cuentas_rotas", "", nil)
	if got := ronda(); len(got) != 0 || s.SecurityAt.IsZero() {
		t.Fatalf("recién llegado de la 2c avisa de lo viejo: %q", got)
	}
	for evento, quiere := range map[string]string{
		"dispositivo_nuevo": "Seguridad: se ha entrado desde un dispositivo nuevo. Si no has sido tú, ciérralo en Mi cuenta.",
		"app_contraseña":    "Seguridad: se ha cambiado una contraseña.", "usuario_reset": "Seguridad: se ha cambiado una contraseña.", "panel_contraseña": "Seguridad: se ha cambiado una contraseña.",
		"codigo_activado": "Seguridad: ha cambiado el código de verificación de una cuenta.", "codigo_cambiado": "Seguridad: ha cambiado el código de verificación de una cuenta.",
		"codigo_quitado": "Seguridad: ha cambiado el código de verificación de una cuenta.", "codigos_nuevos": "Seguridad: ha cambiado el código de verificación de una cuenta.",
		"codigo_recuperacion": "Seguridad: se ha usado un código de recuperación.",
		"codigos_fallados":    "Seguridad: alguien sabe una contraseña, o tiene una sesión abierta, y ha fallado el código. Cámbiala si no has sido tú.",
		"cuenta_vinculada":    "Seguridad: mira Administración, Seguridad.", "cuenta_desvinculada": "Seguridad: mira Administración, Seguridad.", "cuenta_recreada": "Seguridad: mira Administración, Seguridad.",
		"cuentas_rotas": "Seguridad: mira Administración, Seguridad.", "cuentas_reparadas": "Seguridad: mira Administración, Seguridad.", "sesiones_rotas": "Seguridad: mira Administración, Seguridad.",
		"login": "", "app_login": "", "codigo_fallido": "", "confirmacion": "",
	} {
		apunta(evento)
		apunta(evento)
		got := ronda()
		if quiere == "" && len(got) != 0 || quiere != "" && !slices.Equal(got, []string{quiere}) {
			t.Errorf("%s: %q", evento, got)
		}
		if strings.Contains(strings.Join(got, ""), "ana") || strings.Contains(strings.Join(got, ""), "192") {
			t.Errorf("dice de quién: %q", got)
		}
		if got = ronda(); len(got) != 0 {
			t.Errorf("%s se repite: %q", evento, got)
		}
	}
	// Apagados no salen, ni salen de golpe al encenderlos.
	c.Security.On = false
	apunta("usuario_reset")
	if got := ronda(); len(got) != 0 {
		t.Errorf("apagados: %q", got)
	}
	c.Security.On = true
	if got := ronda(); len(got) != 0 {
		t.Errorf("al encenderlos: %q", got)
	}
	// Una marca del futuro, de un reloj mal puesto, no los calla para siempre.
	s.SecurityAt = i.reloj.now().Add(100 * dia)
	ronda()
	apunta("usuario_reset")
	if got := ronda(); len(got) != 1 {
		t.Errorf("tras arreglar el reloj: %q", got)
	}
}

// Salir con una cookie inventada no apunta nada: cualquiera borraría la historia y, con
// ella, los avisos que aún no han salido.
func TestSalirSinSesionNoSeApunta(t *testing.T) {
	i := de2c(t)
	salidas := func() (n int) {
		for _, e := range i.eventos() {
			if e == "logout" {
				n++
			}
		}
		return n
	}
	antes, habia := i.lee("audit.jsonl"), salidas()
	for _, ruta := range []string{"/logout", "/_logout", "/hola/_logout"} {
		for range 50 {
			n := i.persona()
			n.galleta[cookieName], n.galleta[appCookie] = "inventada", "inventada"
			n.quiere(n.post(ruta, url.Values{}), http.StatusSeeOther, strings.TrimSuffix(strings.Replace(ruta, "/logout", "/_logout", 1), "_logout")+"_login")
		}
	}
	if i.lee("audit.jsonl") != antes {
		t.Fatal("audit.jsonl crece")
	}
	// La de verdad sí, una vez.
	n := i.persona()
	n.quiere(n.post("/login", url.Values{"password": {"panel-de-prueba-largo"}, "code": {i.codigo(i.secret)}}), http.StatusSeeOther, "/administracion/")
	cookie := n.galleta[cookieName]
	for range 2 {
		n.galleta[cookieName] = cookie
		n.post("/logout", url.Values{})
	}
	if got := salidas() - habia; got != 1 {
		t.Fatalf("salir se apunta %d veces", got)
	}
}

// Una cuenta tampoco la llena cambiándose el nombre: se agrupa, sin salir de audit.jsonl.
func TestAuditoriaDeUnaCuentaQueRepite(t *testing.T) {
	r := &reloj{t: ahora2c}
	a := auditoriaDe(t, r)
	for range 5000 {
		a.add("app_nombre", "192.0.2.1", map[string]string{"usuario": "luis"})
		a.add("app_sesiones_cerradas", "192.0.2.1", map[string]string{"usuario": "luis"})
	}
	r.pasa(ventanaFallos)
	a.repaso(r.now())
	got := tailJSONL[auditEvent](a.path, 99)
	if len(got) != 4 || got[0].Detail["veces"] != "4999" || got[0].Detail["usuario"] != "luis" {
		t.Fatalf("%d líneas: %+v", len(got), got[:min(4, len(got))])
	}
	if len(tailJSONL[auditEvent](a.fallos(), 9)) != 0 {
		t.Error("van con los fallos de fuera")
	}
}

// Llenar los grupos desde fuera no quita de audit.jsonl quién cerró las sesiones de otro,
// y una cuenta que repite desde muchas redes ni la llena ni tapa a las demás.
func TestAuditoriaDeUnaCuentaConLosGruposLlenos(t *testing.T) {
	r := &reloj{t: ahora2c}
	a := auditoriaDe(t, r)
	fuera := func(red int) { a.add("token_rechazado", fmt.Sprintf("2001:db8:0:%x::1", red), nil) }
	de := func(ip, user string) {
		a.add("app_sesiones_cerradas", ip, map[string]string{"usuario": user})
		a.add("app_nombre", ip, map[string]string{"usuario": user})
	}
	for red := range maxGrupos + 5 {
		fuera(red)
	}
	de("192.0.2.1", "luis")
	got := tailJSONL[auditEvent](a.path, 9)
	if len(got) != 2 || got[0].Event != "app_nombre" || got[1].Event != "app_sesiones_cerradas" || got[1].IP != "192.0.2.1" || got[1].Detail["usuario"] != "luis" {
		t.Fatalf("con los fallos de fuera llenos: %+v", got)
	}

	r.pasa(ventanaFallos)
	a.repaso(r.now())
	for red := range 5000 {
		de(fmt.Sprintf("2001:db8:1:%x::1", red), "luis")
	}
	antes := len(tailJSONL[auditEvent](a.path, 100_000))
	if antes > 2*(maxGrupos+5) {
		t.Fatalf("una cuenta escribe %d líneas", antes)
	}
	de("192.0.2.2", "ana")
	if got = tailJSONL[auditEvent](a.path, 100_000); len(got) != antes+2 || got[0].Detail["usuario"] != "ana" || got[1].Detail["usuario"] != "ana" {
		t.Fatalf("la de Ana no sale: %+v", got[:2])
	}
	fuera(7)
	if e := tailJSONL[auditEvent](a.fallos(), 1); e[0].IP == "" {
		t.Fatal("una cuenta quita el sitio a los fallos de fuera")
	}
	r.pasa(ventanaFallos)
	a.repaso(r.now())
	total := 0
	for _, e := range tailJSONL[auditEvent](a.path, 100_000) {
		if e.Detail["usuario"] == "" {
			t.Fatalf("sin decir de quién: %+v", e)
		}
		n := 1
		if v := e.Detail["veces"]; v != "" {
			fmt.Sscan(v, &n)
		}
		total += n
	}
	if total != 2+2*5000+2 {
		t.Fatalf("suman %d", total)
	}
}
