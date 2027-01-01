package gateway

import (
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/ui"
	"homeserver/platform/version"
)

// Administración: apps, móvil, despliegues, cuentas y seguridad. Cada sección es un
// fragmento HTML que la página refresca sola (administracion/web/static/panel.js).

type tokenView struct {
	Name     string
	User     string
	Apps     string
	Created  time.Time
	Expires  *time.Time
	LastUsed *time.Time
}

type panelData struct {
	ui.Page
	Version   string // la activa; la de ui.Page es la de este programa
	CSRF      string
	SessionID string
	NewToken  string // se muestra una sola vez tras crearlo
	Apps      []appStatus
	Services  []serviceStatus
	Apart     []unitStatus // unidades que no van agrupadas
	Aperturas []aperturasVista
	Desde     string // desde qué día se cuentan; vacío, aún no hay ninguna
	Phone     phoneStatus
	NetEvents []netEvent
	Deploys   deployStatus
	Sessions  []session
	Tokens    []tokenView
	Audit     []auditEvent
	Recovery  int
	AppNames  []string
	Offered   []string // AppNames sin las ocultas: las que se ofrecen a una cuenta nueva
	// Dentro dice de las apps que van dentro de otra cómo se ven: «leer», «Guardados, en Noticias».
	Dentro    map[string]string
	Users     []userView
	Cuentas   map[string]cuentaVista // por usuario: su código y si abre Administración
	Vinculada string                 // la cuenta que abre Administración; vacía, ninguna
	Problema  string                 // lo que hay que arreglar en las cuentas
	Reparable bool                   // y lo arregla «Reparar las cuentas»
	Abre      string                 // la sección que sale desplegada: la del formulario que no ha valido
	Alta      altaForm               // lo escrito en «Crear cuenta», si no ha valido
	Uso       []usoVista             // cómo le llega a cada app quién pide (identidad.go)
	UsoListas int
	UsoTotal  int
	AppSess   []session // sesiones abiertas de las cuentas de apps
	NewSecret string    // contraseña temporal recién creada (se muestra una vez)
	SecretFor string
	Cerrada   bool // y con ella se ha cerrado esta sesión: es la cuenta de quien la pide
	Assistant assistantView
	Alerts    alertsView
	Backups   backupView
	// Clave privada de las copias recién creada (se muestra una vez).
	NewBackupKey string
}

// altaForm es el formulario de una cuenta nueva.
type altaForm struct {
	Usuario, Nombre, Rol string
	Apps                 []string
	Misma                bool
}

// sections dice qué datos necesita cada fragmento, para no recoger de más.
var sections = map[string]func(g *gateway, r *http.Request, d *panelData){
	// Resumen de arriba: lo esencial de varias secciones, todo local y barato
	// (el móvil va en caché). En la página completa no repite lo ya leído.
	"resumen": func(g *gateway, r *http.Request, d *panelData) {
		if d.Apps == nil {
			d.Apps = g.appStatuses(r.Context())
		}
		d.Phone = g.phone(r.Context())
		d.Deploys = g.deploys()
		d.Apart = g.separadas()
		d.Backups = g.backupView()
		d.Vinculada, d.Problema, d.Reparable = g.estadoCuentas()
	},
	"apps": func(g *gateway, r *http.Request, d *panelData) {
		if d.Apps == nil {
			d.Apps = g.appStatuses(r.Context())
		}
		d.Services = g.services(r.Context())
		d.Apart = g.separadas()
		if g.aperturas != nil {
			d.Aperturas, d.Desde = g.aperturas.vista(g.appNames(), g.clock())
		}
	},
	"phone": func(g *gateway, r *http.Request, d *panelData) {
		d.Phone = g.phone(r.Context())
		d.NetEvents = g.netEvents()
	},
	"deploys": func(g *gateway, r *http.Request, d *panelData) { d.Deploys = g.deploys() },
	"security": func(g *gateway, r *http.Request, d *panelData) {
		now := g.clock()
		d.Sessions = g.sessions.list(now)
		d.Audit = g.audit.recientes(40)
		d.Recovery = g.recovery.remaining()
		d.Vinculada, d.Problema, d.Reparable = g.estadoCuentas()
		if d.Apps == nil {
			d.Apps = g.appStatuses(r.Context())
		}
		d.Uso = g.usoIdentidades(d.Apps, now)
		d.UsoListas, d.UsoTotal = g.listasSinClave(d.Apps, now)
		tokens, _ := g.tokens.list()
		for name, e := range tokens {
			d.Tokens = append(d.Tokens, tokenView{Name: name, User: e.User, Apps: strings.Join(e.Apps, ", "), Created: e.Created, Expires: e.Expires, LastUsed: e.LastUsed})
		}
		sort.Slice(d.Tokens, func(i, j int) bool { return d.Tokens[i].Name < d.Tokens[j].Name })
		d.AppNames = g.appNames()
		d.Users = g.userViews()
	},
	"asistente": func(g *gateway, r *http.Request, d *panelData) {
		d.Assistant = g.assistantView()
		d.Users = g.userViews()
	},
	"copias": func(g *gateway, r *http.Request, d *panelData) { d.Backups = g.backupView() },
	"avisos": func(g *gateway, r *http.Request, d *panelData) {
		d.Alerts = g.alertsView()
		d.Users = g.userViews()
	},
	"users": func(g *gateway, r *http.Request, d *panelData) {
		d.AppNames = g.appNames()
		d.Offered = slices.DeleteFunc(g.appNames(), func(n string) bool { return g.apps[n].Hidden })
		d.Users = g.userViews()
		d.Vinculada, d.Problema, d.Reparable = g.estadoCuentas()
		d.Cuentas = map[string]cuentaVista{}
		for _, u := range d.Users {
			if c, err := g.cuentaDe(u.Username); err == nil {
				d.Cuentas[u.Username] = c
			}
		}
		d.AppSess = g.appSessions.list(g.clock())
	},
}

// userViews son las cuentas como se enseñan: sin sus apps retiradas, que conservan.
func (g *gateway) userViews() []userView {
	list, _ := g.users.list()
	for i := range list {
		list[i].Apps = g.sinRetiradas(list[i].Apps)
	}
	return list
}

func (g *gateway) appNames() []string {
	var names []string
	for n := range g.apps {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (g *gateway) base(r *http.Request) *panelData {
	s := sessionFrom(r)
	// La versión activa. La pasarela puede llevar en marcha desde una anterior.
	tag := g.currentTag()
	if tag == "" {
		tag = version.Version
	}
	return &panelData{Version: tag, CSRF: taparCSRF(s.CSRF), SessionID: s.ID, Dentro: g.dentros(), Page: ui.Page{
		Flash: flashText(r.URL.Query().Get("ok")), Script: "panel.js", Hub: "/", Manifest: manifiestoInicio}}
}

// manifiestoInicio es el de la pasarela instalada: abre el inicio.
const manifiestoInicio = "/static/manifest.webmanifest"

func (g *gateway) dashboard(w http.ResponseWriter, r *http.Request) {
	g.panelEntero(w, r, http.StatusOK, func(*panelData) {})
}

// panelEntero pinta la página con todas sus secciones. poner añade lo que solo existe en
// esta respuesta: una contraseña o un token recién creados, o lo que hay que corregir.
func (g *gateway) panelEntero(w http.ResponseWriter, r *http.Request, status int, poner func(*panelData)) {
	d := g.base(r)
	for _, fill := range sections {
		fill(g, r, d)
	}
	poner(d)
	g.renderStatus(w, r, status, "panel.html", d)
}

func (g *gateway) fragment(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("section")
	fill, ok := sections[name]
	if !ok {
		g.noEncontrado(w, r)
		return
	}
	d := g.base(r)
	fill(g, r, d)
	g.render(w, r, "sec-"+name, d)
}

var flashes = map[string]string{
	"reiniciado":   "Servicio reiniciado.",
	"unidad":       "Reiniciada la unidad entera, con todas sus apps.",
	"apagado":      "No se ha tocado: ese servicio está apagado a propósito.",
	"retirada":     "No se ha tocado: esa app está retirada.",
	"sesion":       "Sesión cerrada.",
	"sesiones":     "Se han cerrado todas las demás sesiones.",
	"revocado":     "Token revocado.",
	"usuario":      "Cuenta actualizada.",
	"borrado":      "Cuenta borrada. Sus tokens ya no valen.",
	"sincodigo":    "Se ha quitado su código de verificación.",
	"appsesion":    "Sesión cerrada.",
	"asistente":    "Configuración del asistente guardada. Se aplica en unos segundos.",
	"avisos":       "Avisos guardados.",
	"copias":       "Configuración de las copias guardada.",
	"copia_pedida": "Copia pedida: el móvil la hará en los próximos minutos.",
	"aviso_prueba": "Aviso de prueba enviado: míralo en Telegram.",
	"error":        "No se pudo completar la acción; mira la auditoría.",
}

func flashText(k string) string { return flashes[k] }

func (g *gateway) back(w http.ResponseWriter, r *http.Request, flash, anchor string) {
	http.Redirect(w, r, rutaAdministracion+"?ok="+flash+"#"+anchor, http.StatusSeeOther)
}

func (g *gateway) restart(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("name")
	ip := clientIP(r)
	unidad, err := g.restartService(r.Context(), name)
	if err != nil {
		g.audit.add("reinicio_fallido", ip, map[string]string{"servicio": name, "error": err.Error()})
		flash := "error"
		switch err {
		case errApagada:
			flash = "apagado"
		case errRetirada:
			flash = "retirada"
		}
		g.back(w, r, flash, "apps")
		return
	}
	g.estados.olvidar()
	detail, flash := map[string]string{"servicio": name}, "reiniciado"
	if unidad != "" {
		detail["unidad"], flash = unidad, "unidad"
	}
	g.audit.add("reinicio", ip, detail)
	g.back(w, r, flash, "apps")
}

func (g *gateway) revokeSession(w http.ResponseWriter, r *http.Request) {
	now, ip := g.clock(), clientIP(r)
	if id := r.FormValue("id"); id != "" {
		g.sessions.revoke(id, now)
		g.audit.add("sesion_cerrada", ip, map[string]string{"sesion": id})
		g.back(w, r, "sesion", "security")
		return
	}
	// «Cerrar las demás»: todas menos la actual.
	current := sessionFrom(r).ID
	for _, s := range g.sessions.list(now) {
		if s.ID != current {
			g.sessions.revoke(s.ID, now)
		}
	}
	g.audit.add("sesiones_cerradas", ip, nil)
	g.back(w, r, "sesiones", "security")
}

func (g *gateway) createToken(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	user := r.FormValue("user")
	apps := r.Form["apps"]
	if user != "" {
		if _, ok := g.users.get(user); !ok {
			http.Error(w, "usuario desconocido", http.StatusBadRequest)
			return
		}
	}
	ttl, err := tokenTTL(r.FormValue("days"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	for _, a := range apps {
		if _, ok := g.apps[a]; !ok && a != "*" {
			http.Error(w, "app desconocida", http.StatusBadRequest)
			return
		}
	}
	tok, err := g.tokens.create(name, user, apps, ttl)
	ip := clientIP(r)
	if err != nil {
		g.audit.add("token_fallido", ip, map[string]string{"token": name, "error": err.Error()})
		g.back(w, r, "error", "security")
		return
	}
	g.audit.add("token_creado", ip, map[string]string{"token": name, "apps": strings.Join(apps, ","), "dias": strconv.Itoa(int(ttl / tokenDay))})
	// Sin redirección: el token solo existe en esta respuesta.
	g.panelEntero(w, r, http.StatusOK, func(d *panelData) {
		d.NewToken, d.Flash = tok, "Token «"+name+"» creado. Cópialo ahora: no se vuelve a mostrar."
	})
}

func (g *gateway) revokeToken(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("name")
	ip := clientIP(r)
	if err := g.tokens.revoke(name); err != nil {
		g.back(w, r, "error", "security")
		return
	}
	g.audit.add("token_revocado", ip, map[string]string{"token": name})
	g.back(w, r, "revocado", "security")
}

// userAction gestiona las cuentas de las apps: crear, permisos y rol,
// activar o desactivar, nueva contraseña, quitar su código, borrar, cerrar sesiones y
// reparar el fichero de las cuentas.
func (g *gateway) userAction(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	username := r.FormValue("username")
	apps := r.Form["apps"]
	for _, a := range apps {
		if _, ok := g.apps[a]; !ok {
			http.Error(w, "app desconocida", http.StatusBadRequest)
			return
		}
	}
	var secret string
	var err error
	action := r.FormValue("action")
	switch action {
	case "create":
		secret, err = g.altaCuenta(username, r.FormValue("name"), apps, r.FormValue("role"), r.FormValue("misma") == "1")
		username = strings.ToLower(strings.TrimSpace(username))
	case "update":
		role := r.FormValue("role")
		err = g.cambiaCuenta(username, func(u *appUser) error {
			if role != "admin" && role != "usuario" {
				return errors.New("rol no válido")
			}
			// Las retiradas no salen en el formulario: si vuelven, que siga teniéndolas.
			for _, a := range u.Apps {
				if slices.Contains(g.retiradas, a) {
					apps = append(apps, a)
				}
			}
			u.Apps, u.Role = cleanApps(apps), role
			if n := strings.TrimSpace(r.FormValue("name")); n != "" {
				u.Name = truncate(n, 60)
			}
			return nil
		})
	case "toggle":
		err = g.cambiaCuenta(username, func(u *appUser) error { u.Disabled = !u.Disabled; return nil })
	case "reset":
		secret, err = g.claveNueva(username)
	case "delete":
		err = g.bajaCuenta(username)
	case "sin-codigo":
		err = g.quitaCodigo(username)
	case "reparar":
		g.reparar(w, r)
		return
	case "revoke-session":
		g.appSessions.revoke(r.FormValue("id"), g.clock())
	default:
		http.Error(w, "acción no válida", http.StatusBadRequest)
		return
	}
	if err != nil {
		g.audit.add("usuario_fallido", ip, map[string]string{"usuario": username, "accion": action, "error": err.Error()})
		// Dice qué ha pasado, y al crear una cuenta no se pierde lo escrito.
		g.panelEntero(w, r, http.StatusBadRequest, func(d *panelData) {
			d.Error, d.Abre = err, "users"
			if action == "create" {
				d.Alta = altaForm{username, r.FormValue("name"), r.FormValue("role"), apps, r.FormValue("misma") == "1"}
			}
		})
		return
	}
	g.audit.add("usuario_"+strings.ReplaceAll(action, "-", "_"), ip, map[string]string{"usuario": username})
	if action == "update" {
		g.syncAssistantToken() // si es la cuenta del asistente, que vea sus apps nuevas
	}
	if secret == "" {
		flash := map[string]string{"delete": "borrado", "revoke-session": "appsesion", "sin-codigo": "sincodigo"}[action]
		if flash == "" {
			flash = "usuario"
		}
		g.back(w, r, flash, "users")
		return
	}
	// Contraseña temporal: solo existe en esta respuesta.
	g.panelEntero(w, r, http.StatusOK, func(d *panelData) {
		d.NewSecret, d.SecretFor = secret, username
		d.Flash = "Contraseña temporal de «" + username + "». Pásasela por un canal seguro; la puede cambiar en Mi cuenta."
		// La de quien abre Administración cierra también esta sesión (claveNueva).
		if c, err := g.cuentaDe(username); err == nil && c.Vinculada {
			d.Cerrada, d.Flash = true, "Contraseña temporal de «"+username+"». Cópiala antes de salir de esta página: se han cerrado sus sesiones, y esta también."
		}
	})
}

// reparar rehace el fichero de las cuentas (cuentas.go). Dice quién se queda sin código:
// es lo único que se pierde.
func (g *gateway) reparar(w http.ResponseWriter, r *http.Request) {
	sin, err := g.reparaCuentas()
	if err != nil {
		g.audit.add("usuario_fallido", clientIP(r), map[string]string{"accion": "reparar", "error": err.Error()})
		g.panelEntero(w, r, http.StatusInternalServerError, func(d *panelData) { d.Error, d.Abre = err, "security" })
		return
	}
	g.panelEntero(w, r, http.StatusOK, func(d *panelData) {
		d.Flash = "Cuentas reparadas."
		if len(sin) > 0 {
			d.Flash += " Se quedan sin código de verificación: " + strings.Join(sin, ", ") + "."
		}
		d.Flash += " Las llaves de acceso que hubiera ya no valen."
	})
}
