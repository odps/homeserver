// Package ui es el aspecto común de las apps: los colores y medidas (tokens.json), la
// hoja de estilos, la carcasa (barra, menú de cuenta, pestañas, pie), las piezas de
// las plantillas y los ficheros estáticos con el hash en la dirección. No sabe nada de
// quién pide la página ni de sus rutas: de eso se ocupa platform/httpx, que es lo que
// usan las apps.
//
// Una app dice cómo se llama, su acento y sus pestañas (App), y mete ui.Page en lo que
// reciben sus plantillas, que empiezan con {{template "head" .}} y acaban con
// {{template "foot" .}}. Las demás piezas están en layout.html, y las clases, en base.css.
package ui

import (
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"homeserver/platform/version"
)

//go:embed layout.html tokens.json tokens.css shell.css base.css hs.js
var files embed.FS

// App es lo que cada app dice de su web.
type App struct {
	Title  string        // el nombre que se ve: «Gastos»
	Accent Accent        // su único color propio
	Tabs   []Tab         // de 2 a 6, o ninguna
	Foot   template.HTML // la frase del pie
	// Web lleva la carpeta web/ de la app: web/*.html, web/static/icon.svg y, si
	// añade algo a la hoja común, web/static/app.css.
	Web   fs.FS
	Funcs template.FuncMap // para sus plantillas, además de las de aquí
	// Flashes son los avisos que puede enseñar una página después de guardar, por la
	// clave que viaja en ?ok= (httpx.Back). El texto nunca sale de la dirección.
	Flashes map[string]string
	// JS añade hs.js a todas las páginas (y script-src a su CSP): no deja mandar dos
	// veces un formulario. Nada depende de él.
	JS bool
	// ShellOnly es para las apps que aún no usan base.css: solo se les pone la
	// carcasa, y su app.css, que va detrás, sigue mandando en lo demás.
	ShellOnly bool
	// Home es adónde lleva la marca, si no es a la raíz de la app: la de
	// Administración no está en la suya, que es la del inicio.
	Home string
	// Host es la app en la que va metida esta (platform/juntas): a quien tiene las dos se le
	// pinta con la barra y las pestañas de ella, y las suyas (Tabs) quedan debajo, como secciones.
	Host *Host
	// IsHub es para las páginas del propio inicio (internal/gateway/hub): su marca ya
	// lleva a él, así que no se les pone el botón.
	IsHub bool
}

// Host es una app que lleva otras dentro. Cada una sigue siendo una app, con su ruta, sus datos
// y su permiso: lo que se junta es lo que se ve.
type Host struct {
	App    string // su nombre en las rutas: «agenda»
	Title  string
	Accent Accent // el de las que lleva dentro también
	Tabs   []Tab  // las suyas y, con Tab.App, una por cada app que lleva dentro
}

// Accent es el color de una app, en claro y en oscuro («#1f6a66»). Lo que se pone
// encima y su versión suave se calculan (tokens.go).
type Accent struct{ Light, Dark string }

// Tab es una pestaña de la app.
type Tab struct {
	Key   string        // la compara con Page.Tab
	Label string        // corta: en el móvil caben unas 12 letras
	Path  string        // dentro de la app, con la barra: «/presupuesto»
	Icon  template.HTML // el interior de un <svg viewBox="0 0 24 24"> de línea
	// App: lleva a otra app, que va dentro de esta («habitos»), y Path es de ella. Solo sale si
	// la cuenta la tiene (Page.Juntas).
	App string
}

// Page es lo común a todas las páginas. Se mete (sin nombre) en los datos de cada
// una, y sus plantillas la usan como si fuera suya: {{.Base}}, {{.Title}}…
type Page struct {
	Title   string // en la pestaña del navegador, delante del nombre de la app
	Tab     string // la pestaña que se marca
	Tabs    []Tab  // si no son las de siempre (llevan a algo que se está viendo)
	Flash   string // aviso de que algo ha ido bien; sin él, el de ?ok=
	Error   error  // lo que hay que corregir, de lo que se ha escrito (app.Bad)
	Field   string // el name del campo que está mal, si es uno: lo usan Invalid y FieldError
	Status  int    // estado HTTP; 0 es 200
	Script  string // un fichero de static/ que necesita esta página («lista.js»)
	Class   string // otra clase para el <body>
	Refresh int    // segundos hasta que se recarga sola; 0, nunca

	// Hub es la dirección del inicio, donde están todas las apps: el botón de la
	// barra. Vacía, no hay botón, salvo detrás de la pasarela, que Prepare pone «/».
	Hub string
	// Raiz: los estáticos son los de /static/, aunque Base sea otra. Es para las
	// páginas de la pasarela que se ven dentro de una app (/gastos/_cuenta).
	Raiz bool
	// Manifest es la dirección del manifiesto, si no es el de la app; «-», ninguno.
	Manifest string

	// Esto lo pone httpx al pintarla.
	Juntas  []string // de las apps que van con esta, las que tiene la cuenta; sin la pasarela, ninguna
	Base    string   // donde está la app: «/gastos» detrás de la pasarela
	Name    string   // el nombre visible de la persona
	Version string
	Confirm bool // ha pulsado «Borrar…» (?borrar=1)

	kit *Kit
}

// Data es lo que recibe una plantilla: un puntero a un struct que lleva una Page.
type Data interface{ Shell() *Page }

// Shell da la Page que lleva una página.
func (p *Page) Shell() *Page { return p }

// Static es la dirección de un fichero de static/, con su hash: {{.Static "lista.js"}}.
func (p *Page) Static(name string) string {
	if p.Raiz {
		return p.kit.path(name)
	}
	return p.Base + p.kit.path(name)
}

// Invalid son los atributos del campo name si es el que está mal: el navegador va a él, y
// quien no ve la pantalla oye el texto de FieldError.
func (p *Page) Invalid(name string) template.HTMLAttr {
	if p.Error == nil || name != p.Field {
		return ""
	}
	return template.HTMLAttr(`aria-invalid="true" aria-describedby="mal-` + template.HTMLEscapeString(name) + `" autofocus`)
}

// FieldError es lo que hay que corregir en el campo name, para ponerlo detrás de él:
//
//	<label class="field">Título<input name="titulo" value="{{.Text}}" {{.Invalid "titulo"}}>{{.FieldError "titulo"}}</label>
func (p *Page) FieldError(name string) template.HTML {
	if p.Error == nil || name != p.Field {
		return ""
	}
	return template.HTML(`<span class="mal" id="mal-` + template.HTMLEscapeString(name) + `">` + template.HTMLEscapeString(p.Error.Error()) + `</span>`)
}

// inside es la app en la que se está viendo esta, o nil si va suelta: nadie tiene que tener las dos.
func (p *Page) inside() *Host {
	if h := p.kit.Host; h != nil && p.Base != "" && slices.Contains(p.Juntas, h.App) {
		return h
	}
	return nil
}

// Brand es adónde lleva la marca de la barra.
func (p *Page) Brand() string {
	h := p.inside()
	switch {
	case h != nil:
		return "/" + h.App + "/"
	case p.kit.Home != "":
		return p.kit.Home
	case p.kit.IsHub && p.Hub != "":
		return p.Hub
	}
	return p.Base + "/"
}

// AppTitle es el nombre que va en la barra.
func (p *Page) AppTitle() string {
	if h := p.inside(); h != nil {
		return h.Title
	}
	return p.kit.Title
}

// Icon es el dibujo de la barra.
func (p *Page) Icon() string {
	if h := p.inside(); h != nil {
		return "/" + h.App + "/static/icon.svg"
	}
	return p.Static("icon.svg")
}

// TouchIconURL es el icono para el móvil; vacío, no tiene.
func (p *Page) TouchIconURL() string {
	h := p.inside()
	switch {
	case h != nil:
		return "/" + h.App + "/assets/icon-maskable.png"
	case !p.kit.TouchIcon:
		return ""
	case p.Manifest != "":
		return p.Static("icon-maskable.png")
	}
	return p.Base + "/assets/icon-maskable.png"
}

// ManifestURL es la dirección del manifiesto; vacía, no se enlaza ninguno.
func (p *Page) ManifestURL() string {
	h := p.inside()
	switch {
	case p.Manifest == "-":
		return ""
	case p.Manifest != "":
		return p.Manifest
	case h != nil:
		return "/" + h.App + "/manifest.webmanifest"
	}
	return p.Base + "/manifest.webmanifest"
}

// App es la app de la página, para la carcasa.
func (p *Page) App() *Kit { return p.kit }

// TabLink es una pestaña ya preparada para pintarla.
type TabLink struct {
	Tab
	Href string
	On   bool
}

// TabLinks son las pestañas de la barra, con la suya marcada. Dentro de otra app son las de esa.
func (p *Page) TabLinks() []TabLink {
	h := p.inside()
	if h == nil {
		return p.links(p.own())
	}
	if len(p.own()) == 0 {
		return nil // una página que no quiere pestañas: se está leyendo
	}
	out := make([]TabLink, 0, len(h.Tabs))
	for _, t := range h.Tabs {
		switch {
		case t.App == "":
			out = append(out, TabLink{t, "/" + h.App + t.Path, false})
		case "/"+t.App == p.Base || slices.Contains(p.Juntas, t.App):
			out = append(out, TabLink{t, "/" + t.App + t.Path, "/"+t.App == p.Base})
		}
	}
	return out
}

// Sections son las pestañas de una app que se está viendo dentro de otra: van debajo de la barra.
func (p *Page) Sections() []TabLink {
	if p.inside() == nil {
		return nil
	}
	return p.links(p.own())
}

func (p *Page) own() []Tab {
	if p.Tabs != nil {
		return p.Tabs
	}
	return p.kit.Tabs
}

func (p *Page) links(tabs []Tab) []TabLink {
	out := make([]TabLink, 0, len(tabs))
	for _, t := range tabs {
		switch {
		case t.App == "":
			out = append(out, TabLink{t, p.Base + t.Path, t.Key == p.Tab})
		case p.Base != "" && slices.Contains(p.Juntas, t.App):
			out = append(out, TabLink{t, "/" + t.App + t.Path, false})
		}
	}
	return out
}

// Option es una opción de un <select>: {{template "options" .Categorias}}.
type Option struct {
	Key, Label string
	Selected   bool
}

// Months es el mes que se ve y los enlaces al anterior y al siguiente (vacío: no se
// pasa de este): {{template "monthnav" .Month}}.
type Months struct{ Label, Prev, Next string }

// Kit es el aspecto de una app, listo para usar.
type Kit struct {
	App
	Theme     Accent // el color de la barra del navegador
	TouchIcon bool   // tiene icon-maskable.png, que no deja esquinas transparentes
	pages     *template.Template
	assets    map[string]*asset
}

// own son las plantillas que una app no puede cambiar: la carcasa y las piezas.
// «bar-extra» y «cuenta-extra» sí. Con ShellOnly, solo las de la carcasa: la app aún lleva sus piezas, y
// alguna se llama igual.
var (
	ownShell  = []string{"head", "foot", "fallo"}
	ownPieces = []string{"monthnav", "options", "empty", "confirm", "bars"}
)

// New prepara el aspecto de una app. Si algo está mal (una plantilla, un color que no
// se lee, un icono que falta) da un error, y la app no debe arrancar: así el updater
// vuelve a la versión anterior, en vez de fallar al abrir la página.
func New(a App) (*Kit, error) {
	if a.Title == "" || a.Web == nil {
		return nil, errors.New("ui: a la app le falta el nombre o la carpeta web")
	}
	k := &Kit{App: a}
	accent, err := k.loadTheme()
	if err != nil {
		return nil, err
	}
	if err := k.loadAssets(accent); err != nil {
		return nil, err
	}
	t := template.New("").Funcs(template.FuncMap{"initial": initial, "confirm": newConfirm}).Funcs(a.Funcs)
	if t, err = t.ParseFS(files, "layout.html"); err != nil {
		return nil, err
	}
	own := ownShell
	if !a.ShellOnly {
		own = slices.Concat(own, ownPieces)
	}
	ours := map[string]any{}
	for _, name := range own {
		ours[name] = t.Lookup(name).Tree
	}
	if t, err = t.ParseFS(a.Web, "web/*.html"); err != nil {
		return nil, err
	}
	for _, name := range own {
		if ours[name] != any(t.Lookup(name).Tree) {
			return nil, fmt.Errorf("ui: la app vuelve a definir la plantilla «%s», que es de platform/ui", name)
		}
	}
	k.pages = t
	return k, nil
}

// Execute pinta una plantilla de la app. Antes hay que llamar a Prepare.
func (k *Kit) Execute(w io.Writer, name string, d Data) error {
	if d.Shell().Error == nil || k.ShellOnly {
		return k.pages.ExecuteTemplate(w, name, d)
	}
	var b strings.Builder
	if err := k.pages.ExecuteTemplate(&b, name, d); err != nil {
		return err
	}
	_, err := io.WriteString(w, errorBelowTitle(b.String()))
	return err
}

var (
	errorLine = regexp.MustCompile(`<p class="toast error" role="alert">[^<]*</p>\n`) // la de «head»
	heroOpen  = regexp.MustCompile(`<(header|section|div) class="hero[" ]`)
)

// errorBelowTitle baja el error de encima del título a debajo, junto al formulario. «head» lo
// pone antes de saber qué título hay, y así las plantillas no tienen que acordarse. Si el
// formulario va antes que el título, se queda arriba.
func errorBelowTitle(page string) string {
	at := errorLine.FindStringIndex(page)
	if at == nil {
		return page
	}
	line, rest := page[at[0]:at[1]], page[at[1]:]
	end := -1
	form := strings.Index(rest, "<form")
	if hero := heroOpen.FindStringSubmatchIndex(rest); hero != nil && (form < 0 || hero[0] < form) {
		end = closing(rest, hero[0], rest[hero[2]:hero[3]])
	} else if h1 := strings.Index(rest, "</h1>"); h1 >= 0 && (form < 0 || h1 < form) {
		end = h1 + len("</h1>")
	}
	if end < 0 {
		return page
	}
	return page[:at[0]] + rest[:end] + "\n" + line + rest[end:]
}

// closing es dónde acaba el elemento tag que empieza en from.
func closing(s string, from int, tag string) int {
	for i, depth := from, 0; ; {
		open, shut := strings.Index(s[i:], "<"+tag), strings.Index(s[i:], "</"+tag+">")
		if shut < 0 {
			return -1
		}
		if open >= 0 && open < shut {
			depth++
			i += open + 1
			continue
		}
		depth--
		i += shut + len("</"+tag+">")
		if depth == 0 {
			return i
		}
	}
}

// Prepare completa la Page de d con lo que es igual en todas.
func (k *Kit) Prepare(d Data, base, name string) *Page {
	p := d.Shell()
	p.kit, p.Base, p.Name, p.Version = k, base, name, version.Version
	if p.Hub == "" && base != "" {
		p.Hub = "/"
	}
	return p
}

// Fallo es la página de un error: qué ha pasado y cómo seguir. La pinta httpx.
type Fallo struct {
	Page
	What, Text string
	Again      bool // tiene sentido pedir otra vez la misma página
	Cerrada    bool // es la portada de la app la que no se deja ver: volver a ella no lleva a nada
}

// Fallo pinta la página de un error.
func (k *Kit) Fallo(w io.Writer, f *Fallo) error { return k.pages.ExecuteTemplate(w, "fallo", f) }

// initial es la letra del botón de la cuenta.
func initial(name string) string {
	r, _ := utf8.DecodeRuneInString(strings.TrimSpace(name))
	if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
		return "·"
	}
	return string(unicode.ToUpper(r))
}

// confirmView es lo que recibe la pieza «confirm».
type confirmView struct {
	Href, Ask, Title, Text, Yes, Open string
	On                                bool
}

// newConfirm es la función «confirm» de las plantillas:
//
//	{{template "confirm" (confirm . (printf "/nota/%d" .ID) "¿Ya no la quieres?" "¿Borrar esta nota?" "No se puede deshacer." "Sí, borrarla")}}
//
// path es la página de lo que se borra; el POST va a path + "/borrar". El botón que lo abre
// dice «Borrar…», o lo que se ponga detrás: «Dejar de seguir…».
func newConfirm(d Data, path, ask, title, text, yes string, open ...string) confirmView {
	p := d.Shell()
	return confirmView{p.Base + path, ask, title, text, yes, append(open, "Borrar…")[0], p.Confirm}
}
