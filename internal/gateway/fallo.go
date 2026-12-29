package gateway

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Páginas de error de la propia pasarela: la app no responde, esa dirección no
// existe, el fichero es demasiado grande… Quien abre una página en un navegador ve
// qué ha pasado y por dónde seguir. A todo lo demás (fetch, JSON, MCP, DAV, un
// cliente que acepta lo que sea) se le contesta el texto de siempre, letra por
// letra: hay programas que lo leen.

// fallo es lo que cuenta la página. Todo son textos de aquí o de apps.json: nada
// de lo que venga en la petición.
type fallo struct {
	What, Text string
	Panel      bool // el camino es Administración, no el inicio de la app
	Cuenta     bool // o Mi cuenta
	Avisos     bool // o la bandeja
	Entrar     bool // hay que entrar antes
	Sola       bool // la página vuelve a probar sola
}

// falloCSP: ni un script. La hoja de estilos y el icono son de la pasarela.
const falloCSP = "default-src 'none'; style-src 'self'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// refresco es cada cuántos segundos vuelve a probar la página de una app que no
// responde: reiniciarla son unos pocos.
const refresco = 5

// falla responde con un error: a un navegador que va a enseñarlo, con una página; a
// los demás, texto, que es lo que se contesta desde siempre. En la API, JSON (api.go).
func (g *gateway) falla(w http.ResponseWriter, r *http.Request, status int, texto string, f fallo) {
	if esAPI(r) {
		g.fallaAPI(w, r, status, "")
		return
	}
	var page bytes.Buffer
	if !esPagina(r) || templates().ExecuteTemplate(&page, "fallo.html", g.datosFallo(r, status, f)) != nil {
		http.Error(w, texto, status)
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", falloCSP)
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(page.Len()))
	if f.Sola && r.Method == http.MethodGet {
		h.Set("Refresh", strconv.Itoa(refresco))
	}
	w.WriteHeader(status)
	w.Write(page.Bytes())
}

func (g *gateway) datosFallo(r *http.Request, status int, f fallo) map[string]any {
	d := map[string]any{"Status": status, "What": f.What, "Text": f.Text, "Static": "/static",
		"Marca": "homeserver", "Ir": "/", "Boton": "Ir al inicio", "Otra": false, "Cada": 0}
	if r.Method == http.MethodGet {
		// Repetir un envío es cosa del navegador, que pregunta antes.
		d["Otra"] = status >= 500
		if f.Sola {
			d["Cada"] = refresco
		}
	}
	if isSite(r) {
		d["Static"] = siteBase + "/static"
	}
	app := g.appDe(r)
	switch {
	case f.Panel:
		d["Ir"], d["Boton"] = rutaAdministracion, "Volver a Administración"
	case f.Cuenta:
		d["Ir"], d["Boton"] = baseDe(r)+"/_cuenta", "Volver a Mi cuenta"
	case f.Avisos:
		d["Ir"], d["Boton"] = rutaAvisos, "Volver a Avisos"
	case app != "":
		title := g.appTitle(app)
		d["Marca"], d["Boton"] = title, "Ir al inicio de "+title
		if !isSite(r) {
			d["Ir"] = "/" + app + "/"
		}
		d["Inicio"] = inicioDe(r)
	}
	if f.Entrar {
		sigue := baseDe(r) + "/_cuenta"
		if f.Avisos {
			sigue = rutaAvisos
		}
		d["Ir"], d["Boton"] = baseDe(r)+"/_login?next="+url.QueryEscape(sigue), "Entrar"
	}
	return d
}

// appDe es la app a la que va la petición, por su puerto o por la ruta; vacía si no
// es ninguna. Vale antes de que nadie haya repartido la petición.
func (g *gateway) appDe(r *http.Request) string {
	name := siteApp(r)
	if name == "" {
		name, _, _ = strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	}
	if _, ok := g.apps[name]; !ok {
		return ""
	}
	return name
}

// esPagina dice si quien pide es un navegador que va a enseñar la respuesta. Un
// formulario solo lo es si el navegador lo dice: sin Sec-Fetch-Mode puede ser
// cualquier programa.
func esPagina(r *http.Request) bool {
	mode := r.Header.Get("Sec-Fetch-Mode")
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if mode != "" && mode != "navigate" {
			return false
		}
	case http.MethodPost:
		if mode != "navigate" {
			return false
		}
	default:
		return false
	}
	return pideHTML(r.Header) && !esMCP(r) && !esDAV(r)
}

// pideHTML exige text/html con todas las letras: */* es lo que manda un programa
// que no ha dicho nada.
func pideHTML(h http.Header) bool {
	return slices.ContainsFunc(strings.Split(strings.Join(h.Values("Accept"), ","), ","), func(v string) bool {
		mt, params, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(v, " ", "")), ";")
		return mt == "text/html" && params != "q=0"
	})
}

// esMCP: /<app>/mcp, y /api/mcp en el puerto propio de una app.
func esMCP(r *http.Request) bool {
	return strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/mcp")
}

// esDAV: /<app>/dav y lo que cuelga.
func esDAV(r *http.Request) bool {
	parts := strings.SplitN(r.URL.Path, "/", 4) // "", app, "dav", resto
	return len(parts) > 2 && parts[2] == "dav"
}

func (g *gateway) noEncontrado(w http.ResponseWriter, r *http.Request) {
	g.falla(w, r, http.StatusNotFound, "404 page not found", fallo{
		What: "Aquí no hay nada", Text: "Esa dirección no existe, o ya no está donde estaba."})
}

func (g *gateway) demasiadoGrande(w http.ResponseWriter, r *http.Request, limit int64) {
	if esAPI(r) && limit > cuerpoAPI {
		g.fallaAPI(w, r, http.StatusRequestEntityTooLarge, fmt.Sprintf("Es demasiado grande: como mucho, %d MB.", limit>>20))
		return
	}
	g.falla(w, r, http.StatusRequestEntityTooLarge, fmt.Sprintf("Es demasiado grande: aquí se admiten %d MB como máximo.", limit>>20), fallo{
		What: "Es demasiado grande",
		Text: fmt.Sprintf("Aquí se admiten %d MB como máximo. No se ha guardado nada: vuelve atrás y elige algo más pequeño.", limit>>20)})
}

func (g *gateway) formularioCaducado(w http.ResponseWriter, r *http.Request, f fallo) {
	f.What = "El formulario ha caducado"
	f.Text = "Llevaba mucho tiempo abierto, o has vuelto a entrar desde entonces. No se ha cambiado nada: abre otra vez la página y repítelo."
	g.falla(w, r, http.StatusForbidden, "formulario caducado, recarga la página", f)
}

func (g *gateway) sinSesion(w http.ResponseWriter, r *http.Request) {
	g.falla(w, r, http.StatusForbidden, "solo con sesión de usuario", fallo{
		What: "Solo con tu cuenta", Text: "Esta página es de quien ha entrado con su usuario y su contraseña."})
}
