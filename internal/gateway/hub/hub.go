// Package hub son las páginas de la suite entera: el inicio con todas las apps, entrar
// y Mi cuenta. Solo el aspecto: qué datos lleva cada una y su plantilla. Quién entra,
// qué puede abrir y qué se guarda lo decide internal/gateway, que las pinta.
//
// Se ven en cualquier base: en la raíz, dentro de una app (/libros/_cuenta) y en el
// puerto de Dossier (/_hs/_cuenta). Por eso todos los enlaces salen de Marco.
package hub

import (
	"embed"
	"html/template"
	"io/fs"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/hora"
	"homeserver/platform/ui"
)

//go:embed web
var webFS embed.FS

// Accent es el color de la pasarela: el inicio y Administración.
var Accent = ui.Accent{Light: "#4a55cc", Dark: "#8c9bff"}

// Marco es lo que llevan todas.
type Marco struct {
	ui.Page
	CSRF string
	// Lo que lleva además el menú de la cuenta (cuenta-extra). En el puerto de una app, nada.
	Descargas, Administra bool
}

// Entrar es «entrar»: usuario y contraseña; con DelPanel, la contraseña del panel y el
// código en la misma página (/login).
type Entrar struct {
	Marco
	Titulo, Icono, Next, Usuario string
	DelPanel, SinCodigo          bool // SinCodigo: el panel no tiene código y no se puede abrir
	// Llaves: hay alguna llave de acceso en el servidor y se enseña su botón. No dice de quién.
	Llaves bool
}

// Campo es uno de los de un formulario que se repite.
type Campo struct{ Nombre, Valor string }

// Codigo es «codigo»: el segundo paso de entrar, confirmar que es él, y volver a mandar
// un formulario que ha llegado sin un código reciente (Repite).
type Codigo struct {
	Marco
	Accion, Next, Cancelar string
	Recuperacion           bool
	Repite                 bool    // vuelve a mandar un formulario, que puede no tener campos
	Ocultos                []Campo // los suyos
	Multiparte             bool    // y se manda como multipart, que es como lo espera la app
	// Llaves: la cuenta tiene alguna llave de acceso y puede confirmar con ella.
	Llaves bool
	// Abre es la app para la que se pide, si es una de las que lo piden.
	Abre string
}

// Cuenta es «cuenta», Mi cuenta.
type Cuenta struct {
	Marco
	Usuario, Nombre             string
	Factor, Vinculada, Completa bool
	Quedan                      int    // códigos de recuperación sin usar
	Llaves                      int    // llaves de acceso que tiene
	Moviles                     int    // móviles con la app unidos
	Confirma                    string // las apps que pueden pedir confirmación, «Cartera y Papeles»; vacío, no tiene ninguna
	Confirmar                   bool   // y si lo piden
	Sesiones                    []Sesion
	// Volver es la app en la que se está y VolverA, su dirección. Vacío en el inicio.
	Volver, VolverA string
	// Caduca es cuándo acaba esta sesión como muy tarde; Dias, lo que dura una.
	Caduca time.Time
	Dias   int
}

// Sesion es un sitio donde se ha entrado.
type Sesion struct {
	ID, Aparato, IP string
	Vista           time.Time
	Esta, Panel     bool
	Como            string // cómo se entró: «con llave de acceso», «con código»…
}

// Clave es «cuenta-clave»: cambiar la contraseña.
type Clave struct {
	Marco
	Minimo int
	// Usuario es para el gestor de contraseñas, que así sabe de quién es.
	Usuario string
}

// Activar es «cuenta-codigo»: sin QR, pide la contraseña para empezar; con él, enseña el
// código nuevo y pide comprobarlo.
type Activar struct {
	Marco
	QR                template.URL
	Manual, Resguardo string // la clave, y con qué se demuestra que se ha visto esta página
	Cambia, Vinculada bool   // ya tiene uno; abre Administración
}

// Codigos es «cuenta-codigos»: los de recuperación, que se ven una vez. Sin Lista,
// pregunta antes de hacerlos.
type Codigos struct {
	Marco
	Lista []string
	// Llaves es qué ha pasado con sus llaves de acceso al cambiar el código; vacío, no tiene.
	Llaves string
}

// Llaves es «cuenta-llaves»: las llaves de acceso de la cuenta.
type Llaves struct {
	Marco
	SinCodigo bool // hay que activar antes el código de verificación
	Lista     []LlaveVer
	Llena     bool // no caben más
}

// LlaveVer es una llave de acceso. ID es el corto, para quitarla; nunca el de verdad.
type LlaveVer struct {
	ID, Nombre, Alta, Uso string // Uso vacío: aún no se ha usado
	Esta                  bool   // con ella se abrió esta sesión
	Sincroniza            bool   // la guarda un gestor y vale en más de un dispositivo
}

// Moviles es «cuenta-moviles»: los móviles con la app de Android unidos a la cuenta.
type Moviles struct {
	Marco
	SinCodigo bool // hay que activar antes el código de verificación
	Lista     []MovilVer
}

// MovilVer es uno.
type MovilVer struct{ ID, Nombre, SO, Alta, Uso string }

// Exportar es «cuenta-exportar»: llevarse lo de cada app en un ZIP.
type Exportar struct {
	Marco
	SinCodigo bool // hay que activar antes el código de verificación
	Apps      []AppExportar
	Dossier   bool // la tiene, y va aparte
}

// AppExportar es una de las que se pueden llevar.
type AppExportar struct{ Nombre, Titulo string }

// Vincular es «app-vincular»: la pregunta antes de unir un móvil. Con Vuelve, ya se ha dicho
// que sí, y es el enlace para volver a la app.
type Vincular struct {
	Marco
	Modelo, Usuario, Nombre, Reto, State string
	No, Vuelve                           template.URL
}

// CambiaCuenta es «app-abrir»: la app va a abrir una página con la cuenta A en un navegador
// que tiene abierta la de otra persona.
type CambiaCuenta struct {
	Marco
	De, A, Codigo string
}

// Confirmar es «cuenta-confirmar»: si esas apps piden confirmar en la web.
type Confirmar struct {
	Marco
	Apps           string // «Cartera y Papeles»
	Puesto, Factor bool
}

// Descargas es «descargas»: la app de Android, en dos pasos.
type Descargas struct {
	Marco
	APK, Origen string
	Abrir       template.URL
	QR          template.URL // esta misma página, para abrirla en el móvil; vacío si ya se está en él
}

// Aviso es «aviso»: una página que explica por qué no se puede seguir y qué hacer.
type Aviso struct {
	Marco
	Que, Texto, Href, Boton string
}

// Inicio es «inicio»: lo de hoy y todas las apps de la persona.
type Inicio struct {
	Marco
	Saludo, Nombre string
	Hoy            []LineaHoy
	Charla         string // el id_cliente de lo que le pregunte a Talia; vacío, el chat no es suyo
	Apps           []Tarjeta
	Recomienda     bool
	Notas          []string // solo lo que hay que arreglar
	// Avisos: hay bandeja y se enseña su entrada; AvisosSinLeer, los que no ha leído.
	Avisos        bool
	AvisosSinLeer int
}

// LineaHoy es una de la franja «Hoy». Cuando va delante y es corto: «17:00», «2 de 6»;
// vacío, el texto ya lo dice todo: «2 tareas vencidas».
type LineaHoy struct {
	App, Cuando, Texto, Href string
	Mal                      bool // vencido
}

// Tarjeta es una app del inicio. App es su nombre en las rutas. Letra es lo que se ve si no hay icono o no llega.
// Dentro es la app en la que se ve, si va en otra: esa no se pinta, pero la app del móvil la tiene que conocer.
type Tarjeta struct{ App, Titulo, Href, Icono, Letra, Nota, Dentro string }

// Avisos es «avisos»: la bandeja. No tiene nada que ver con el chat, ni al revés.
type Avisos struct {
	Marco
	Dias    []DiaAvisos // del más nuevo al más viejo
	SinLeer int
	// Ultimo es el id del más nuevo que se ve, y UltimaHora su hora, por si lo borran en
	// otro sitio antes de marcarlos.
	Ultimo, UltimaHora string
	Push               []Aparato // navegadores y móviles donde están activados
	Telegram           bool      // siguen saliendo también por Telegram
	Parado             string    // por qué no van a llegar nuevos; vacío, llegan
}

// DiaAvisos son los de un día: «Hoy», «Ayer», «sáb 26 dic».
type DiaAvisos struct {
	Titulo string
	Avisos []AvisoBandeja
}

// AvisoBandeja es uno. Letra es la de su app, por si no tiene icono o no llega; vacía, no es de
// ninguna. Entero, si no está vacío, es todo el texto de uno largo, y Cuerpo solo el principio.
type AvisoBandeja struct {
	Entero                                         string
	ID, Titulo, Cuerpo, Enlace, Hora, Icono, Letra string
	Leido, Hecho, Posponer                         bool   // Hecho y Posponer: se puede
	Vuelve                                         string // «Vuelve a las 18:30», si está pospuesto
}

// Aparato es un navegador, o un móvil con la app, que recibe los avisos. Este: es el que abre
// la página.
type Aparato struct {
	ID, Nombre, Desde string
	Este              bool
}

// Nuevo prepara las páginas. Si una plantilla está mal da un error, y la pasarela no
// arranca: así el updater vuelve a la versión anterior.
func Nuevo() (*ui.Kit, error) {
	return ui.New(ui.App{
		Title: "homeserver", Accent: Accent, IsHub: true, JS: true, Web: fs.FS(webFS),
		Foot:  "Tus apps, en tu servidor.",
		Funcs: template.FuncMap{"hace": hace, "dia": dia, "grupos": grupos, "otpauth": otpauth},
	})
}

// ServiceWorker es el de los avisos. Va aparte de los demás estáticos: su dirección no
// lleva hash, y de ella sale qué páginas son suyas (/avisos/).
func ServiceWorker() ([]byte, error) { return webFS.ReadFile("web/static/avisos-sw.js") }

// hace es cuándo se usó por última vez una sesión.
func hace(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < 2*time.Minute:
		return "ahora"
	case d < time.Hour:
		return "hace " + strconv.Itoa(int(d.Minutes())) + " min"
	case d < 24*time.Hour:
		return "hace " + strconv.Itoa(int(d.Hours())) + " h"
	case d < 48*time.Hour:
		return "hace 1 día"
	case d < 30*24*time.Hour:
		return "hace " + strconv.Itoa(int(d.Hours()/24)) + " días"
	}
	return "el " + t.In(hora.Madrid).Format("02/01/2006")
}

// grupos parte la clave en grupos de cuatro, que es como se copia sin perderse.
func grupos(s string) string {
	var b strings.Builder
	for i, r := range strings.ReplaceAll(s, " ", "") {
		if i > 0 && i%4 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func dia(t time.Time) string { return t.In(hora.Madrid).Format("02/01/2006") }

// otpauth es el enlace que abre la app de códigos si está en el mismo dispositivo: el QR
// de su propia pantalla no lo puede escanear. Solo con una clave en base32.
func otpauth(clave string) template.URL {
	clave = strings.ReplaceAll(clave, " ", "")
	if strings.Trim(clave, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
		return "#clave"
	}
	return template.URL("otpauth://totp/homeserver?secret=" + clave + "&issuer=homeserver&algorithm=SHA1&digits=6&period=30")
}
