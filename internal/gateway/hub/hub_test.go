package hub

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"rsc.io/qr"

	"homeserver/platform/ui"
)

// muestra es una página con datos inventados. base es dónde se ve; persona, quién ha
// entrado, si alguien.
type muestra struct {
	nombre, plantilla, base, persona string
	datos                            func() ui.Data
}

const clave = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"

func imagenQR(t testing.TB) template.URL {
	c, err := qr.Encode("otpauth://totp/homeserver?secret="+clave, qr.M)
	if err != nil {
		t.Fatal(err)
	}
	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(c.PNG()))
}

func muestras(t testing.TB) []muestra {
	marco := func(titulo string) Marco {
		return Marco{Page: ui.Page{Title: titulo, Raiz: true, Manifest: "-"}, CSRF: "csrf-de-muestra", Descargas: true, Administra: true}
	}
	mal := func(m Marco, texto string) Marco { m.Error = errors.New(texto); return m }
	bien := func(m Marco, texto string) Marco { m.Flash = texto; return m }
	now := time.Now()
	apps := func(n int) (out []Tarjeta) {
		for _, a := range []string{"Libros", "Dossier", "Agenda", "Entreno", "Noticias", "Cartera", "Casa", "Coche", "Compra", "Gastos", "Hábitos", "Leer después", "Papeles", "Series y pelis"} {
			c := Tarjeta{Titulo: a, Href: "/" + strings.ToLower(a) + "/", Letra: a[:1]}
			if c.Icono = "/static/dossier.svg"; a != "Dossier" {
				c.Icono = "/iconos/" + strings.ToLower(strings.Fields(strings.ReplaceAll(a, "á", "a"))[0]) + ".svg"
			}
			out = append(out, c)
		}
		return append(out, Tarjeta{Titulo: "Asistente", Href: "/administracion/#asistente", Letra: "A", Nota: "Por Telegram"})[:n]
	}
	sesiones := []Sesion{
		{ID: "a", Aparato: "Chrome en Android", IP: "192.0.2.10", Vista: now, Esta: true, Como: "con llave de acceso"},
		{ID: "b", Aparato: "Firefox en Windows", IP: "198.51.100.23", Vista: now.Add(-3 * 24 * time.Hour), Como: "con código"},
		{ID: "c", Aparato: "Chrome en Windows", IP: "2001:db8:85a3::8a2e:370:7334", Vista: now.Add(-5 * time.Hour), Panel: true},
	}
	largo := "María de los Ángeles Fernández-Villaverde y Montenegro"
	cuenta := func(f func(*Cuenta)) func() ui.Data {
		return func() ui.Data {
			c := &Cuenta{Marco: marco("Mi cuenta"), Usuario: "ana", Nombre: "Ana", Factor: true, Vinculada: true, Completa: true,
				Quedan: 6, Llaves: 2, Confirma: "Cartera y Papeles", Sesiones: sesiones, Caduca: now.Add(80 * 24 * time.Hour), Dias: 90}
			f(c)
			return c
		}
	}
	avisos := func(f func(*Avisos)) func() ui.Data {
		return func() ui.Data {
			a := &Avisos{Marco: marco("Avisos"), SinLeer: 2, Ultimo: "a1", Telegram: true, Push: []Aparato{{ID: "p1", Nombre: "Chrome en Android", Desde: "26/12/2026", Este: true}, {ID: "p2", Nombre: "Firefox en Windows", Desde: "20/11/2026"}, {ID: "p3", Nombre: "App en Pixel 9", Desde: "28/12/2026"}},
				Dias: []DiaAvisos{
					{"Hoy", []AvisoBandeja{
						{ID: "a0", Titulo: "Recordatorio: Llamar al taller", Hora: "11:00", Enlace: "/agenda/tareas", Icono: "/iconos/agenda.svg", Letra: "A", Hecho: true, Posponer: true},
						{ID: "a1", Titulo: "Libros: 2 capítulos nuevos", Cuerpo: "La isla del faro: 14\nEl último tren: 7 <b>y 8</b>", Enlace: "/libros/", Hora: "10:42", Icono: "/iconos/libros.svg", Letra: "L"},
						{ID: "a2", Titulo: "Dentista dentro de una hora", Cuerpo: "17:30, calle Mayor, 4", Enlace: "/agenda/", Hora: "9:15", Icono: "/iconos/agenda.svg", Letra: "A", Leido: true, Posponer: true, Vuelve: "Vuelve a las 18:30"},
						{ID: "a4", Titulo: "Copia hecha", Hora: "8:00", Leido: true}}},
					{"sáb 26 dic", []AvisoBandeja{{ID: "a3", Titulo: "La copia de esta noche ha fallado", Hora: "4:10"}}},
				}}
			f(a)
			return a
		}
	}
	return []muestra{
		{"avisos", "avisos", "", "Ana", avisos(func(*Avisos) {})},
		{"avisos-vacio", "avisos", "", "Ana", avisos(func(a *Avisos) { a.Dias, a.Push, a.SinLeer, a.Ultimo, a.Telegram = nil, nil, 0, "", false })},
		{"inicio", "inicio", "", "Ana", func() ui.Data {
			return &Inicio{Marco: marco(""), Saludo: "Buenas noches", Nombre: "Ana", Apps: apps(15), Avisos: true, AvisosSinLeer: 3, Charla: "id-de-muestra", Hoy: []LineaHoy{
				{App: "Agenda", Cuando: "17:00", Texto: "Dentista", Href: "/agenda/evento/1"}, {App: "Agenda", Texto: "2 tareas vencidas", Href: "/agenda/", Mal: true},
				{App: "Entreno", Cuando: "hoy", Texto: "Toca Torso", Href: "/entreno/gimnasio"}}}
		}},
		{"inicio-largo", "inicio", "", "Ana", func() ui.Data {
			return &Inicio{Marco: marco(""), Saludo: "Buenos días", Nombre: "Ana", Apps: apps(14), Avisos: true, Charla: "id-de-muestra", Hoy: []LineaHoy{
				{App: "Agenda", Cuando: "mañana", Texto: "Reunión con quien lleva la reforma del cuarto de baño, a las 9:30", Href: "/agenda/evento/1"},
				{App: "Hábitos", Cuando: "2 de 12", Texto: "Faltan Beber agua, Meditar y 8 más", Href: "/habitos/"},
				{App: "Libros", Cuando: "42 %", Texto: "Relación verdadera de los sucesos <b>que</b> acontecieron en la muy noble villa", Href: "/libros/#/libros/2"}}}
		}},
		{"inicio-sin-hoy", "inicio", "", "Ana", func() ui.Data {
			return &Inicio{Marco: marco(""), Saludo: "Buenas tardes", Nombre: "Ana", Apps: apps(14), Avisos: true}
		}},
		{"inicio-recomienda", "inicio", "", "Luis", func() ui.Data { return &Inicio{Marco: marco(""), Nombre: "Luis", Apps: apps(4), Recomienda: true} }},
		{"inicio-notas", "inicio", "", largo, func() ui.Data {
			return &Inicio{Marco: marco(""), Nombre: largo, Apps: apps(15), Recomienda: true, Avisos: true, AvisosSinLeer: 120,
				Notas: []string{"Las cuentas necesitan una reparación: mira Administración, Seguridad."}}
		}},
		{"inicio-vacio", "inicio", "", "Eva", func() ui.Data { return &Inicio{Marco: marco(""), Nombre: "Eva"} }},
		{"entrar", "entrar", "", "", func() ui.Data {
			return &Entrar{Marco: marco("Entrar"), Titulo: "homeserver", Icono: "/static/icon.svg", Next: "/"}
		}},
		{"entrar-libros", "entrar", "/libros", "", func() ui.Data {
			return &Entrar{Marco: mal(marco("Entrar"), "Usuario o contraseña incorrectos."), Titulo: "Libros", Icono: "/iconos/libros.svg", Next: "/libros/", Usuario: "ana"}
		}},
		{"entrar-panel", "entrar", "", "", func() ui.Data {
			return &Entrar{Marco: marco("Entrar en Administración"), Titulo: "Administración", Icono: "/static/icon.svg", Next: "/administracion/", DelPanel: true}
		}},
		{"entrar-panel-sin", "entrar", "", "", func() ui.Data {
			return &Entrar{Marco: marco("Entrar en Administración"), Titulo: "Administración", Icono: "/static/icon.svg", Next: "/administracion/", DelPanel: true, SinCodigo: true}
		}},
		{"codigo", "codigo", "/libros", "", func() ui.Data {
			return &Codigo{Marco: marco("Código de verificación"), Accion: "/libros/_codigo", Cancelar: "/libros/_login"}
		}},
		{"codigo-mal", "codigo", "", "", func() ui.Data {
			return &Codigo{Marco: mal(marco("Código de verificación"), "Ese código no vale. En el servidor son las 18:32:05; si no coincide con tu móvil, usa un código de recuperación."), Accion: "/_codigo", Cancelar: "/_login"}
		}},
		{"codigo-recuperacion", "codigo", "", "", func() ui.Data {
			return &Codigo{Marco: marco("Código de recuperación"), Accion: "/_codigo", Cancelar: "/_login", Recuperacion: true}
		}},
		{"exportar", "cuenta-exportar", "", "Ana", func() ui.Data {
			return &Exportar{Marco: marco("Exportar mis datos"), Dossier: true, Apps: []AppExportar{{"agenda", "Agenda"}, {"casa", "Casa"}, {"gastos", "Gastos"}, {"leer", "Leer después"}, {"asistente", "Talia"}}}
		}},
		{"exportar-mal", "cuenta-exportar", "", "Ana", func() ui.Data {
			return &Exportar{Marco: mal(marco("Exportar mis datos"), "Ya se está preparando otra descarga. Espera a que acabe y vuelve a probar."), Apps: []AppExportar{{"casa", "Casa"}}}
		}},
		{"exportar-sin-codigo", "cuenta-exportar", "", "Ana", func() ui.Data {
			return &Exportar{Marco: marco("Exportar mis datos"), SinCodigo: true}
		}},
		{"confirmar", "codigo", "", "Ana", func() ui.Data {
			return &Codigo{Marco: marco("Confirma que eres tú"), Accion: "/_confirmar", Next: "/administracion/", Cancelar: "/"}
		}},
		{"confirmar-post", "codigo", "", "Ana", func() ui.Data {
			return &Codigo{Marco: marco("Confirma que eres tú"), Accion: "/panel/avisos", Cancelar: "/administracion/",
				Repite: true, Ocultos: []Campo{{"csrf", "x"}, {"apps", "agenda"}, {"apps", "gastos"}, {"nota", `<b>"hola"</b>`}}}
		}},
		{"cuenta", "cuenta", "", "Ana", cuenta(func(c *Cuenta) {})},
		{"cuenta-libros", "cuenta", "/libros", largo, cuenta(func(c *Cuenta) {
			c.Volver, c.VolverA, c.Nombre, c.Factor, c.Vinculada, c.Usuario = "Libros", "/libros/", largo, false, false, "maria.de.los.angeles.fernandez-v"
			c.Marco = bien(c.Marco, "Contraseña cambiada. Se han cerrado las sesiones de los demás dispositivos.")
		})},
		{"cuenta-a-medias", "cuenta", "", "Ana", cuenta(func(c *Cuenta) { c.Completa, c.Sesiones, c.Quedan, c.Confirmar = false, nil, 1, true })},
		{"entrar-llave", "entrar", "/libros", "", func() ui.Data {
			return &Entrar{Marco: marco("Entrar"), Titulo: "Libros", Icono: "/iconos/libros.svg", Next: "/libros/", Llaves: true}
		}},
		{"confirmar-llave", "codigo", "/libros", "Ana", func() ui.Data {
			return &Codigo{Marco: marco("Confirma que eres tú"), Accion: "/libros/_confirmar", Next: "/libros/_cuenta/clave", Cancelar: "/libros/_cuenta", Llaves: true}
		}},
		{"confirmar-llave-mal", "codigo", "", "Ana", func() ui.Data {
			return &Codigo{Marco: mal(marco("Confirma que eres tú"), "Ese código no vale."), Accion: "/_confirmar", Next: "/_cuenta", Cancelar: "/_cuenta", Llaves: true}
		}},
		{"confirmar-llave-post", "codigo", "", "Ana", func() ui.Data {
			return &Codigo{Marco: marco("Confirma que eres tú"), Accion: "/panel/avisos", Cancelar: "/administracion/", Llaves: true,
				Repite: true, Ocultos: []Campo{{"csrf", "x"}, {"apps", "agenda"}, {"llave", "de la app"}}}
		}},
		{"confirmar-llave-recuperacion", "codigo", "", "Ana", func() ui.Data {
			return &Codigo{Marco: marco("Confirma que eres tú"), Accion: "/_confirmar", Next: "/_cuenta", Cancelar: "/_cuenta", Llaves: true, Recuperacion: true}
		}},
		{"llaves", "cuenta-llaves", "", "Ana", func() ui.Data {
			return &Llaves{Marco: bien(marco("Llaves de acceso"), "Llave añadida. La próxima vez, pulsa «Entrar con llave de acceso»."), Lista: []LlaveVer{
				{ID: "k1", Nombre: "Google, Chrome en Android", Alta: "28/12/2026", Esta: true, Sincroniza: true, Uso: "ahora"},
				{ID: "k2", Nombre: "Windows Hello, Chrome en Windows", Alta: "20/11/2026"},
				{ID: "k3", Nombre: "Un gestor de contraseñas con un nombre larguísimo, Samsung Internet en Android", Alta: "02/10/2026", Uso: "hace 12 días"}}}
		}},
		{"llaves-vacia", "cuenta-llaves", "/libros", "Ana", func() ui.Data { return &Llaves{Marco: marco("Llaves de acceso")} }},
		{"llaves-sin-codigo", "cuenta-llaves", "", "Luis", func() ui.Data { return &Llaves{Marco: marco("Llaves de acceso"), SinCodigo: true} }},
		{"llaves-llena", "cuenta-llaves", "", "Ana", func() ui.Data {
			return &Llaves{Marco: marco("Llaves de acceso"), Llena: true, Lista: []LlaveVer{{ID: "k1", Nombre: "iCloud, Safari en iPhone", Alta: "28/12/2026"}}}
		}},
		{"cuenta-confirmar", "cuenta-confirmar", "", "Ana", func() ui.Data {
			return &Confirmar{Marco: marco("Confirmar para abrir Cartera y Papeles"), Apps: "Cartera y Papeles", Factor: true}
		}},
		{"cuenta-confirmar-puesto", "cuenta-confirmar", "/papeles", "Ana", func() ui.Data {
			return &Confirmar{Marco: marco("Confirmar para abrir Papeles"), Apps: "Papeles", Factor: true, Puesto: true}
		}},
		{"cuenta-confirmar-sin", "cuenta-confirmar", "", "Luis", func() ui.Data {
			return &Confirmar{Marco: marco("Confirmar para abrir Papeles"), Apps: "Papeles"}
		}},
		{"confirmar-llave-papeles", "codigo", "/papeles", "Ana", func() ui.Data {
			return &Codigo{Marco: marco("Confirma que eres tú"), Accion: "/papeles/_confirmar", Next: "/papeles/doc/1", Cancelar: "/", Llaves: true, Abre: "Papeles"}
		}},
		{"cuenta-clave", "cuenta-clave", "", "Ana", func() ui.Data {
			return &Clave{Marco: mal(marco("Cambiar la contraseña"), "La contraseña actual no es correcta."), Minimo: 12, Usuario: "ana"}
		}},
		{"activar", "cuenta-codigo", "", "Luis", func() ui.Data { return &Activar{Marco: marco("Activar el código")} }},
		{"activar-qr", "cuenta-codigo", "", "Luis", func() ui.Data { return &Activar{Marco: marco("Activar el código"), QR: imagenQR(t), Manual: clave} }},
		{"cambiar-codigo", "cuenta-codigo", "", "Luis", func() ui.Data { return &Activar{Marco: marco("Cambiar el código"), Cambia: true} }},
		{"cambiar-codigo-vinculada", "cuenta-codigo", "", "Ana", func() ui.Data { return &Activar{Marco: marco("Cambiar el código"), Cambia: true, Vinculada: true} }},
		{"codigos", "cuenta-codigos", "", "Ana", func() ui.Data {
			return &Codigos{Marco: bien(marco("Códigos de recuperación"), "El código de verificación está activado."), Llaves: "Tus llaves de acceso siguen valiendo: si no conoces alguna, quítala.", Lista: []string{
				"abcd-efgh-2345-ijkl", "mnop-qrst-6723-uvwx", "yzab-cdef-4567-ghij", "klmn-opqr-2345-stuv",
				"wxyz-abcd-6723-efgh", "ijkl-mnop-4567-qrst", "uvwx-yzab-2345-cdef", "ghij-klmn-6723-opqr"}}
		}},
		{"codigos-antes", "cuenta-codigos", "", "Ana", func() ui.Data { return &Codigos{Marco: marco("Códigos de recuperación")} }},
		{"moviles", "cuenta-moviles", "", "Ana", func() ui.Data {
			return &Moviles{Marco: bien(marco("Móviles con la app"), "Móvil quitado."), Lista: []MovilVer{
				{ID: "dev_1", Nombre: "Pixel 9", SO: "Android 16", Alta: "28/12/2026", Uso: "hace menos de una hora"},
				{ID: "dev_2", Nombre: "Un móvil con un nombre de modelo larguísimo que no cabe", Alta: "20/11/2026", Uso: "hace 12 días"}}}
		}},
		{"moviles-vacia", "cuenta-moviles", "/libros", "Luis", func() ui.Data { return &Moviles{Marco: marco("Móviles con la app"), SinCodigo: true} }},
		{"vincular", "app-vincular", "", "Ana", func() ui.Data {
			return &Vincular{Marco: marco("Unir este móvil"), Modelo: "Pixel 9", Usuario: "ana", Nombre: "Ana", Reto: "r", State: "s", No: "app.prueba://vinculado?error=cancelled"}
		}},
		{"vincular-vuelve", "app-vincular", "", "Ana", func() ui.Data {
			return &Vincular{Marco: marco("Unir este móvil"), Modelo: "Pixel 9", Usuario: "ana", Reto: "r", State: "s", Vuelve: "app.prueba://vinculado?code=x"}
		}},
		{"abrir-otra-cuenta", "app-abrir", "", "Ana", func() ui.Data {
			return &CambiaCuenta{Marco: marco("Cambiar de cuenta"), De: "Ana", A: "Un nombre bastante largo de verdad", Codigo: "c"}
		}},
		{"descargas", "descargas", "", "Ana", func() ui.Data {
			return &Descargas{Marco: marco("La app para Android"), APK: "https://prueba.example/homeserver.apk", Origen: "https://prueba.example", Abrir: "app.prueba://servidor?u=x", QR: imagenQR(t)}
		}},
		{"aviso", "aviso", "", "Luis", func() ui.Data {
			return &Aviso{Marco: marco("Administración"), Que: "Tu cuenta no abre Administración", Texto: "Solo la abre la cuenta de quien lleva el servidor. También se puede entrar con su contraseña de administración.",
				Href: "/login?next=/administracion/", Boton: "Entrar con esa contraseña"}
		}},
	}
}

func pintar(t testing.TB, k *ui.Kit, m muestra) string {
	t.Helper()
	d := m.datos()
	k.Prepare(d, m.base, m.persona)
	var b bytes.Buffer
	if err := k.Execute(&b, m.plantilla, d); err != nil {
		t.Fatalf("%s: %v", m.nombre, err)
	}
	return b.String()
}

// TestPaginas pinta todas las páginas con datos de muestra y mira lo que la política de
// contenido no deja, o lo que las dejaría a medias.
func TestPaginas(t *testing.T) {
	k, err := Nuevo()
	if err != nil {
		t.Fatal(err)
	}
	etiqueta := regexp.MustCompile(`<(input|select|textarea)\b[^>]*>`)
	for _, m := range muestras(t) {
		page := pintar(t, k, m)
		for _, no := range []string{" style=", "<script>", " onclick", "javascript:", "ZgotmplZ", "<no value>", `href=""`} {
			if strings.Contains(page, no) {
				t.Errorf("%s: lleva %q", m.nombre, no)
			}
		}
		if n := strings.Count(page, "<h1"); n != 1 {
			t.Errorf("%s: %d títulos de página", m.nombre, n)
		}
		// Los estáticos salen de /static/, aunque la página sea de una app.
		if m.base != "" && strings.Contains(page, m.base+"/static/") {
			t.Errorf("%s: pide a la app los estáticos de la pasarela", m.nombre)
		}
		for _, f := range regexp.MustCompile(`(?s)<form.*?</form>`).FindAllString(page, -1) {
			if !strings.Contains(f, `method="post"`) {
				t.Errorf("%s: un formulario que no es POST: %.80s", m.nombre, f)
			}
			// Entrar y salir no tienen sesión que proteger; los demás, su testigo.
			if m.persona != "" && !strings.Contains(f, `name="csrf"`) && !strings.Contains(f, `/_logout"`) && !strings.Contains(f, `action="/asistente/"`) { // el del chat no lo mira la pasarela
				t.Errorf("%s: un formulario sin csrf: %.120s", m.nombre, f)
			}
		}
		// Cada campo que se ve está dentro de su etiqueta.
		sin := regexp.MustCompile(`(?s)<label.*?</label>`).ReplaceAllString(page, "")
		for _, c := range etiqueta.FindAllString(sin, -1) {
			if !strings.Contains(c, `type="hidden"`) && !strings.Contains(c, " hidden>") {
				t.Errorf("%s: un campo sin etiqueta: %s", m.nombre, c)
			}
		}
	}
}

// TestRepetirFormulario: lo que se vuelve a mandar llega igual, con sus repetidos y en su
// orden, y el código va aparte para no pisar un campo que se llame como él.
func TestRepetirFormulario(t *testing.T) {
	k, err := Nuevo()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range muestras(t) {
		if m.nombre != "confirmar-post" {
			continue
		}
		page := pintar(t, k, m)
		i, j := strings.Index(page, `name="apps" value="agenda"`), strings.Index(page, `name="apps" value="gastos"`)
		if i < 0 || j < i || !strings.Contains(page, `value="&lt;b&gt;&#34;hola&#34;&lt;/b&gt;"`) {
			t.Error("los campos no se repiten tal cual")
		}
		if !strings.Contains(page, `action="/panel/avisos"`) || !strings.Contains(page, `name="_code"`) || strings.Contains(page, `name="code"`) {
			t.Error("el código no va en _code, o el formulario no vuelve a su sitio")
		}
	}
}

// TestLlaves: el botón de la llave nace oculto (sin JavaScript no hace nada), la respuesta va
// en su campo y al sitio de siempre, y no pisa uno de la app que se llame igual.
func TestLlaves(t *testing.T) {
	k, err := Nuevo()
	if err != nil {
		t.Fatal(err)
	}
	const caja = `(?s)<form method="post" action="%s">.{0,400}data-llave="%s" data-reto="%s/_reto"[^>]* hidden>.{0,120}name="%s" data-llave-campo`
	con := map[string]string{
		"entrar-llave":            fmt.Sprintf(caja, "/libros/_login", "entrar", "/libros", "llave"),
		"confirmar-llave":         fmt.Sprintf(caja, "/libros/_confirmar", "confirmar", "/libros", "llave"),
		"confirmar-llave-papeles": fmt.Sprintf(caja, "/papeles/_confirmar", "confirmar", "/papeles", "llave"),
		"confirmar-llave-mal":     fmt.Sprintf(caja, "/_confirmar", "confirmar", "", "llave"),
		"confirmar-llave-post":    fmt.Sprintf(caja, "/panel/avisos", "confirmar", "", "_llave"),
		"llaves":                  `(?s)action="/_cuenta">.{0,200}value="key-add".{0,60}data-llave="alta" data-reto="/_reto"[^>]* hidden>.{0,120}name="llave" data-llave-campo`,
		"llaves-vacia":            `data-llave="alta" data-reto="/libros/_reto"`,
	}
	for _, m := range muestras(t) {
		page := pintar(t, k, m)
		quiero := con[m.nombre]
		if quiero != "" && !regexp.MustCompile(quiero).MatchString(page) {
			t.Errorf("%s: el botón no está, no nace oculto o no va a su sitio", m.nombre)
		}
		if tiene := strings.Contains(page, "data-llave="); tiene != (quiero != "") || tiene != strings.Contains(page, "/llave.js") {
			t.Errorf("%s: con botón: %v; con su script: %v", m.nombre, tiene, strings.Contains(page, "/llave.js"))
		}
	}
}

// TestEntrarDesdeConfirmar: si la sesión se ha cerrado, el enlace para entrar lleva entera la
// dirección a la que se iba.
func TestEntrarDesdeConfirmar(t *testing.T) {
	k, err := Nuevo()
	if err != nil {
		t.Fatal(err)
	}
	page := pintar(t, k, muestra{"confirmar", "codigo", "/libros", "Ana", func() ui.Data {
		return &Codigo{Marco: Marco{Page: ui.Page{Title: "Confirma que eres tú"}}, Accion: "/libros/_confirmar", Next: "/libros/x?a=1&b=2", Cancelar: "/libros/_cuenta", Llaves: true}
	}})
	if !strings.Contains(page, `data-entrar="/libros/_login?next=%2Flibros%2Fx%3Fa%3D1%26b%3D2"`) {
		t.Errorf("%.200s", page[strings.Index(page, "data-entrar"):])
	}
}

// TestBandeja: el texto de un aviso va escapado; lo no leído lo dice también a quien no lo
// ve; y sin JavaScript se puede marcar, borrar y quitar un navegador.
func TestBandeja(t *testing.T) {
	k, err := Nuevo()
	if err != nil {
		t.Fatal(err)
	}
	page := pintar(t, k, muestras(t)[0])
	if strings.Contains(page, "<b>y 8</b>") || !strings.Contains(page, "14\nEl último tren: 7 &lt;b&gt;y 8&lt;/b&gt;") {
		t.Error("el cuerpo no va escapado, o pierde el salto de línea")
	}
	if n := strings.Count(page, "Sin leer: "); n != 3 {
		t.Errorf("%d avisos dicen que están sin leer", n)
	}
	for _, f := range []string{`(?s)action="/avisos/leidos".{0,200}name="todos" value="1".{0,60}name="hasta" value="a1"`,
		`(?s)action="/avisos/leidos"[^/]{0,200}name="id" value="a3"`, `(?s)action="/avisos/borrar"[^/]{0,200}name="id" value="a2"`,
		`(?s)action="/avisos/borrar"[^/]{0,200}name="leidos" value="1"`, `(?s)action="/avisos/push/prueba"[^/]{0,200}name="id" value="p1"`,
		`(?s)action="/avisos/push/quitar"[^/]{0,200}name="id" value="p2"`,
		`(?s)action="/avisos/hecho"[^/]{0,200}name="id" value="a0"`, `(?s)action="/avisos/posponer"[^/]{0,200}name="id" value="a2".{0,80}name="cuando" value="15min"`} {
		if !regexp.MustCompile(f).MatchString(page) {
			t.Errorf("no está %s", f)
		}
	}
	if !strings.Contains(page, `9:15 · Vuelve a las 18:30</span>`) {
		t.Error("no dice cuándo vuelve el pospuesto")
	}
	if vacia := pintar(t, k, muestras(t)[1]); !strings.Contains(vacia, "No tienes avisos.") || strings.Contains(vacia, "/avisos/leidos") {
		t.Error("la bandeja vacía no lo dice, o deja marcar")
	}
	if !strings.Contains(page, `<button type="button" class="btn primary" id="activar" hidden>`) {
		t.Error("sin JavaScript se ve un botón de activar que no hace nada")
	}
}

// TestServiceWorker prueba en Node lo que no puede fallar del de los avisos: siempre sale
// una notificación, nunca dice más de lo que ha dado el servidor, y al tocarla no se sale de
// este servidor.
func TestServiceWorker(t *testing.T) {
	b, err := ServiceWorker()
	if err != nil {
		t.Fatal(err)
	}
	for _, no := range []string{"'fetch'", "caches", "indexedDB"} {
		if bytes.Contains(b, []byte(no)) {
			t.Errorf("el service worker usa %s: no intercepta ni guarda nada", no)
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node")
	}
	if out, err := exec.Command(node, "testdata/avisos_sw_prueba.mjs").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestOtpauth(t *testing.T) {
	if got := otpauth("ABCD EFGH"); !strings.HasPrefix(string(got), "otpauth://totp/homeserver?secret=ABCDEFGH&") {
		t.Error(got)
	}
	if got := otpauth("javascript:x"); got != "#clave" {
		t.Error(got)
	}
	if got := grupos("ABCDEFGHIJ"); got != "ABCD EFGH IJ" {
		t.Error(got)
	}
}

// TestMuestra sirve todas las páginas de muestra, para mirarlas:
//
//	HS_VER=127.0.0.1:8899 go test ./internal/gateway/hub -run TestMuestra -timeout 0
func TestMuestra(t *testing.T) {
	addr := os.Getenv("HS_VER")
	if addr == "" {
		t.Skip("sin HS_VER")
	}
	mux := http.NewServeMux()
	k, err := Nuevo()
	if err != nil {
		t.Fatal(err)
	}
	mux.HandleFunc("GET /static/", k.ServeStatic)
	mux.HandleFunc("GET /iconos/{app}", func(w http.ResponseWriter, r *http.Request) {
		app := strings.TrimSuffix(r.PathValue("app"), ".svg")
		dir := "static"
		if app == "libros" {
			dir = "assets"
		}
		http.ServeFile(w, r, "../../../apps/"+app+"/web/"+dir+"/icon.svg")
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		for _, m := range muestras(t) {
			w.Write([]byte(`<p><a href="/ver/` + m.nombre + `">` + m.nombre + "</a>\n"))
		}
	})
	mux.HandleFunc("/ver/{nombre}", func(w http.ResponseWriter, r *http.Request) {
		for _, m := range muestras(t) {
			if m.nombre == r.PathValue("nombre") {
				w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; form-action 'self'")
				w.Write([]byte(pintar(t, k, m)))
			}
		}
	})
	t.Log("http://" + addr)
	t.Fatal(http.ListenAndServe(addr, mux))
}

func TestEstaticos(t *testing.T) {
	k, err := Nuevo()
	if err != nil {
		t.Fatal(err)
	}
	page := pintar(t, k, muestras(t)[0]) // con su propio fichero
	for _, m := range regexp.MustCompile(`"(/static/[^"]+)"`).FindAllStringSubmatch(page, -1) {
		rec := httptest.NewRecorder()
		k.ServeStatic(rec, httptest.NewRequest("GET", m[1], nil))
		if rec.Code != 200 || !k.Has(m[1]) {
			t.Errorf("%s: %d", m[1], rec.Code)
		}
	}
	if k.Has("/static/app.css") || k.Has("/static/000000000000/app.css") {
		t.Error("Has da por suyo lo que no lleva su hash")
	}
}
