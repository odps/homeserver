package gateway

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"homeserver/internal/gateway/hub"
	"homeserver/platform/textx"
	"homeserver/platform/ui"
)

// El inicio: lo de hoy y todas las apps de la persona. Las apps, solo con lo que ya sabe la
// pasarela: tiene que abrirse aunque estén todas paradas. Lo de hoy, si contestan a tiempo (hoy.go).

// kitHub es el aspecto del inicio, de entrar y de Mi cuenta. Si una plantilla está mal, la
// pasarela no arranca, y el updater vuelve a la versión anterior.
var kitHub = sync.OnceValue(func() *ui.Kit {
	k, err := hub.Nuevo()
	if err != nil {
		panic(err)
	}
	return k
})

// ordenInicio son las que más se usan, por delante (medido el 24-12-2026). Las demás van
// por su nombre: «asistente» está para que Talia siga donde salía cuando se llamaba así. No se
// guarda qué abre cada uno para ordenarlas.
var ordenInicio = []string{"libros", "dossier", "agenda", "entreno", "noticias", "cartera", "casa", "asistente"}

func (g *gateway) inicio(w http.ResponseWriter, r *http.Request) {
	v, _ := g.visitaDe(r)
	u, _ := g.users.get(v.User)
	d := &hub.Inicio{Marco: g.marco(r, ""), Saludo: saludoDe(g.clock()), Nombre: v.Name, Hoy: g.franjaHoy(r, v), Apps: sueltas(g.tarjetas(r, v.User, u, v.administra())), Recomienda: !v.Factor}
	// Con «Por Telegram», la tarjeta es de quien lleva el servidor y el chat, de otra cuenta.
	if slices.ContainsFunc(d.Apps, func(t hub.Tarjeta) bool { return t.App == assistantApp && t.Nota == "" }) {
		d.Charla = randomToken(16)
	}
	_, problema, _ := g.estadoCuentas()
	if problema != "" && (v.administra() || v.Role == "admin") {
		d.Notas = append(d.Notas, problema)
		// Allí se repara. Con las cuentas rotas no la abre ninguna, y esa página dice cómo entrar.
		d.Administra = true
	}
	if c, err := g.cuentaDe(v.User); problema == "" && err == nil && c.Factor && c.Quedan == 0 {
		d.Notas = append(d.Notas, "No te queda ningún código de recuperación. Haz otros en Mi cuenta: sin ellos, perder la app de códigos es quedarse fuera.")
	}
	d.Avisos, d.AvisosSinLeer = g.avisosDeInicio(v)
	// Con las cuentas rotas no se puede activar nada.
	d.Recomienda = d.Recomienda && problema == ""
	g.pinta(w, r, http.StatusOK, kitHub(), "inicio", d)
}

func saludoDe(now time.Time) string {
	switch h := now.In(madrid).Hour(); {
	case h >= 6 && h < 14:
		return "Buenos días"
	case h >= 14 && h < 21:
		return "Buenas tardes"
	}
	return "Buenas noches"
}

// iconoSuyo es el icono de una app, si tiene uno que se pueda pedir desde aquí. El de Dossier se
// sirve desde aquí: el suyo está en otro origen, y la CSP no lo deja pintar.
func (g *gateway) iconoSuyo(app string) string {
	a, ok := g.apps[app]
	if ok && app == "dossier" {
		return "/static/dossier.svg"
	}
	if icon := appIcon(app); ok && a.Site == nil && strings.HasPrefix(icon, "/"+app+"/") {
		return icon
	}
	return ""
}

// sueltas quita las que se ven dentro de otra.
func sueltas(list []hub.Tarjeta) []hub.Tarjeta {
	return slices.DeleteFunc(list, func(t hub.Tarjeta) bool { return t.Dentro != "" })
}

// tarjetas son las apps de la cuenta user, en su orden. Las ocultas y las retiradas, no.
func (g *gateway) tarjetas(r *http.Request, user string, u appUser, administra bool) (out []hub.Tarjeta) {
	type puesta struct {
		hub.Tarjeta
		puesto int
	}
	var list []puesta
	for _, name := range u.Apps {
		a, ok := g.apps[name]
		if !ok || a.Hidden {
			continue
		}
		title := g.appTitle(name)
		letra, _ := utf8.DecodeRuneInString(title)
		c := hub.Tarjeta{App: name, Titulo: title, Href: "/" + name + "/", Letra: strings.ToUpper(string(letra)), Icono: g.iconoSuyo(name), Dentro: g.dentroDe(name, u)}
		if a.Site != nil {
			c.Href = siteURL(r, a.Site)
		}
		p := slices.Index(ordenInicio, name)
		if p < 0 {
			p = len(ordenInicio)
		}
		if name == assistantApp && (user == "" || readEnvFile(g.assistantPath("claves.env"))["APPS_USER"] != user) {
			// El chat es de la cuenta unida al asistente. A las demás, solo dónde se configura.
			if !administra {
				continue
			}
			c.Icono, c.Nota, c.Href, p = "", "Por Telegram", rutaAdministracion+"#asistente", len(ordenInicio)+1
		}
		list = append(list, puesta{c, p})
	}
	slices.SortStableFunc(list, func(a, b puesta) int {
		return cmp.Or(a.puesto-b.puesto, cmp.Compare(textx.Fold(a.Titulo), textx.Fold(b.Titulo)))
	})
	for _, p := range list {
		out = append(out, p.Tarjeta)
	}
	return out
}
