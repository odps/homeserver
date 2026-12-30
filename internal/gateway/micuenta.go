package gateway

import (
	"net/http"
	"strings"

	"homeserver/internal/gateway/hub"
)

// Mi cuenta: las páginas. Lo que hacen sus formularios está en cuenta_acciones.go.

// minClaveVinculada es lo mínimo de la contraseña que abre Administración: lo que pide
// también «gateway passwd».
const minClaveVinculada = 12

// verCuenta atiende GET <base>/_cuenta y lo que cuelga. Quién la ve, y si ha dado un
// código reciente, ya está comprobado.
func (g *gateway) verCuenta(w http.ResponseWriter, r *http.Request) {
	switch strings.TrimPrefix(r.URL.Path, baseDe(r)+"/_cuenta") {
	case "":
		g.paginaCuenta(w, r, http.StatusOK, "", nil)
	case "/clave":
		g.verClave(w, r, http.StatusOK, nil)
	case "/codigo":
		g.verCodigo(w, r, http.StatusOK, nil)
	case "/codigos":
		g.verCodigos(w, r, http.StatusOK, nil)
	case "/llaves":
		g.verLlaves(w, r, http.StatusOK, "", nil)
	case "/moviles":
		g.verMoviles(w, r, http.StatusOK, "", nil)
	case "/confirmar":
		g.verConfirmar(w, r, http.StatusOK, nil)
	case "/exportar":
		g.verExportar(w, r, http.StatusOK, nil)
	default:
		g.noEncontrado(w, r)
	}
}

// paginaCuenta pinta Mi cuenta. Con un fallo, la página del formulario que ha fallado,
// para corregirlo donde estaba; las contraseñas no se repiten nunca.
func (g *gateway) paginaCuenta(w http.ResponseWriter, r *http.Request, status int, aviso string, fallo error) {
	if fallo != nil && r.Method == http.MethodPost {
		switch r.PostFormValue("action") {
		case "password":
			g.verClave(w, r, status, fallo)
			return
		case "factor-start", "factor-confirm", "factor-remove":
			g.verCodigo(w, r, status, fallo)
			return
		case "recovery-new":
			g.verCodigos(w, r, status, fallo)
			return
		}
	}
	v, ok := g.visitaDe(r)
	if !ok || v.Ses == nil {
		g.sinSesion(w, r)
		return
	}
	d := &hub.Cuenta{Marco: g.marco(r, "Mi cuenta"), Usuario: v.User, Nombre: v.Name, Factor: v.Factor, Vinculada: v.Vinculada, Completa: v.Completa,
		Caduca: g.appSessions.caduca(v.Ses), Dias: int(appSessionTTL.Hours() / 24)}
	// El nombre de ahora: puede ser esta misma petición la que lo ha cambiado.
	if u, ok := g.users.get(v.User); ok {
		d.Nombre = u.Name
	}
	d.Flash, d.Error = aviso, fallo
	if app := g.appDe(r); app != "" {
		d.Volver, d.VolverA = g.appTitle(app), baseDe(r)+"/"
		if isSite(r) {
			d.VolverA = "/"
		}
	}
	if c, err := g.cuentaDe(v.User); err == nil {
		d.Quedan = c.Quedan
	}
	d.Llaves, d.Moviles = len(g.llavesDe(v)), len(g.movilesDeCuenta(v))
	if d.Confirma = g.susConfirmadas(v.usuario); d.Confirma != "" {
		d.Confirmar = g.cuentas.confirmar.puesto(v.User, v.usuario)
	}
	if v.Completa {
		for _, s := range g.sesionesDe(v) {
			d.Sesiones = append(d.Sesiones, hub.Sesion{ID: s.ID, Aparato: aparato(s.Agent), IP: s.IP, Vista: s.LastSeen, Como: s.como(),
				Esta: s.ID == v.Ses.ID || v.Panel != nil && s.ID == v.Panel.ID, Panel: s.User == ""})
		}
	}
	g.pinta(w, r, status, kitHub(), "cuenta", d)
}

func (g *gateway) verClave(w http.ResponseWriter, r *http.Request, status int, fallo error) {
	v, _ := g.visitaDe(r)
	d := &hub.Clave{Marco: g.marco(r, "Cambiar la contraseña"), Minimo: minAppPassword, Usuario: v.User}
	if v.Vinculada {
		d.Minimo = minClaveVinculada
	}
	d.Error = fallo
	g.pinta(w, r, status, kitHub(), "cuenta-clave", d)
}

func (g *gateway) verCodigo(w http.ResponseWriter, r *http.Request, status int, fallo error) {
	v, _ := g.visitaDe(r)
	title := "Activar el código"
	if v.Factor {
		title = "Cambiar el código"
	}
	d := &hub.Activar{Marco: g.marco(r, title), Cambia: v.Factor, Vinculada: v.Vinculada}
	d.Error = fallo
	g.pinta(w, r, status, kitHub(), "cuenta-codigo", d)
}

func (g *gateway) verCodigos(w http.ResponseWriter, r *http.Request, status int, fallo error) {
	v, _ := g.visitaDe(r)
	if !v.Factor { // sin código no hay nada que recuperar
		http.Redirect(w, r, baseDe(r)+"/_cuenta/codigo", http.StatusSeeOther)
		return
	}
	d := &hub.Codigos{Marco: g.marco(r, "Códigos de recuperación")}
	d.Error = fallo
	g.pinta(w, r, status, kitHub(), "cuenta-codigos", d)
}

// aparato es lo que se entiende de lo que dice de sí un navegador: «Chrome en Android».
func aparato(agent string) string {
	first := func(list ...string) string {
		for i := 0; i < len(list); i += 2 {
			if strings.Contains(agent, list[i]) {
				return list[i+1]
			}
		}
		return ""
	}
	// Todos dicen ser Safari, y casi todos, Chrome: van de más a menos concreto.
	browser := first("Edg", "Edge", "OPR/", "Opera", "SamsungBrowser", "Samsung Internet", "Firefox/", "Firefox", "FxiOS", "Firefox",
		"CriOS", "Chrome", "Chrome/", "Chrome", "Safari/", "Safari")
	system := first("iPhone", "iPhone", "iPad", "iPad", "Android", "Android", "Windows", "Windows", "CrOS", "ChromeOS", "Macintosh", "Mac", "Linux", "Linux")
	switch {
	case browser != "" && system != "":
		return browser + " en " + system
	case browser != "" || system != "":
		return browser + system
	}
	return "Un dispositivo"
}
