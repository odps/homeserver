package gateway

import (
	"embed"
	"html/template"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	"homeserver/internal/gateway/hub"
	"homeserver/platform/ui"
)

// Administración es el panel de siempre (panel.go), en /administracion/ y con la
// carcasa de las apps. Es una sola página: sus formularios vuelven al ancla de su
// sección, y cada una se refresca sola.

//go:embed administracion
var administracionFS embed.FS

// kitPanel es su aspecto: solo la carcasa común, porque el panel aún lleva sus piezas.
// Si una plantilla está mal, la pasarela no arranca.
var kitPanel = sync.OnceValue(func() *ui.Kit {
	web, err := fs.Sub(administracionFS, "administracion")
	if err != nil {
		panic(err)
	}
	k, err := ui.New(ui.App{
		Title: "Administración", Accent: hub.Accent, Home: rutaAdministracion, ShellOnly: true, JS: true, Web: web,
		Foot: "El servidor, por dentro.",
		Funcs: template.FuncMap{
			"since":     func(t time.Time) string { return humanDuration(time.Since(t)) },
			"date":      func(t time.Time) string { return t.In(madrid).Format("02/01 15:04") },
			"short":     func(s string) string { return truncate(s, 60) },
			"join":      strings.Join,
			"miles":     miles,
			"inc":       func(n int) int { return n + 1 },
			"categoria": categoria,
			"evento":    func(s string) string { return strings.ReplaceAll(s, "_", " ") },
			"aparato":   aparato,
			"detalle":   detalle,
			"dia":       diaDe,
		},
	})
	if err != nil {
		panic(err)
	}
	return k
})

// rutasInicio registra el inicio y Administración. Sus POST siguen en /panel/…, que es
// donde los mandan también las páginas abiertas antes de actualizar.
func (g *gateway) rutasInicio(mux *http.ServeMux) {
	mux.Handle("GET /{$}", g.conVisita(http.HandlerFunc(g.inicio)))
	admin := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, g.conAdministracion(h)) }
	mux.Handle("GET /administracion", http.RedirectHandler(rutaAdministracion, http.StatusMovedPermanently))
	admin("GET "+rutaAdministracion+"{$}", g.dashboard)
	admin("GET /panel/frag/{section}", g.fragment)
	admin("POST /panel/restart", g.restart)
	admin("POST /panel/sessions/revoke", g.revokeSession)
	admin("POST /panel/tokens", g.createToken)
	admin("POST /panel/tokens/revoke", g.revokeToken)
	admin("POST /panel/users", g.userAction)
	admin("POST /panel/asistente", g.assistantAction)
	admin("POST /panel/avisos", g.alertsAction)
	admin("POST /panel/copias", g.backupAction)
}

// usoVista es cómo le llega la identidad a una app, para Seguridad.
type usoVista struct {
	App, Estado string
	Lista       bool
}

// usoIdentidades dice, app por app, si se le puede quitar ya la clave compartida.
func (g *gateway) usoIdentidades(apps []appStatus, now time.Time) (out []usoVista) {
	for _, a := range apps {
		v, u := usoVista{App: a.Name}, a.Identidad
		switch {
		case g.apps[a.Name].Kind == "node":
			v.Estado = "usa la clave antigua: no sabe leer la nueva"
		case u == nil:
			v.Estado = "sin datos"
		case u.lista(now):
			v.Estado, v.Lista = "lista", true
		case !u.UltimaSinFirma.IsZero():
			v.Estado = "la última petición con la antigua, hace " + humanDuration(now.Sub(u.UltimaSinFirma))
		default:
			v.Estado = "sin ninguna con la antigua desde hace " + humanDuration(now.Sub(u.Desde))
		}
		if u != nil && u.Malas > 0 {
			v.Estado += " · " + miles(u.Malas) + " rechazadas"
		}
		out = append(out, v)
	}
	return out
}

// detalle es un dato de un evento, como se enseña: las fechas, en hora de aquí.
func detalle(k, v string) string {
	if t, err := time.Parse(time.RFC3339, v); k == "desde" && err == nil {
		return t.In(madrid).Format("02/01 15:04")
	}
	return v
}

// diaDe es un día guardado como AAAA-MM-DD, como se enseña.
func diaDe(s string) string {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return s
	}
	return t.Format("02/01/2006")
}
