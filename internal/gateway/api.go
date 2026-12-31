package gateway

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// La API: POST /api/v1/<app>/<operación>, para programas y para el chat propio. Una app
// la tiene si define operaciones (platform/ops), que es quien lee lo que se pide y
// contesta; aquí se decide quién entra y cuánto. Se llega a ella por esta puerta y por
// ninguna otra: con dos, los límites de una no valdrían.
//
// El chat del asistente también entra por aquí, sin ser operaciones: es una conversación en
// directo, y solo la pide la app (apps/asistente/api.go). Y Dossier, que no las tiene por ser de
// otro repositorio: las suyas las traduce la pasarela (api_dossier.go).
//
// Todo lo que contesta es JSON, también los errores de antes de llegar a la app.

// conAPI son las apps con operaciones. cmd/nueva añade aquí las suyas.
var conAPI = map[string]bool{
	"agenda": true, "cartera": true, "casa": true, "coche": true, "compra": true, "entreno": true, "gastos": true, "habitos": true, "hilo": true, "leer": true, "libros": true, "noticias": true, "papeles": true, "series": true,
}

// AppsConAPI da sus nombres, en orden. Un test de cmd/hs los compara con las que tienen
// App.API.
func AppsConAPI() []string {
	names := make([]string, 0, len(conAPI))
	for name := range conAPI {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

const (
	rutaAPI        = "/api/"
	cuerpoAPI      = 64 << 10
	maxAPI         = 120 // peticiones por ventanaAPI de cada token o cuenta
	ventanaAPI     = time.Minute
	esperaLimite   = 10 // segundos de Retry-After
	esperaApagada  = 5
	cabeceraPedido = "X-Request-Id"
)

var reOperacion = regexp.MustCompile(`^/api/v1/([a-z0-9_]+)/([a-z_]+\.[a-z_]+|changes)$`)

// apiKey marca en el contexto una petición de la API, con su X-Request-Id.
type apiKey struct{}

// comoAPI la marca en cuanto llega: pueden contestarle antes de llegar a api (pasarela
// llena, otro origen). No basta con mirar la ruta: la de Dossier también tiene un /api/, y
// la de aquí cambia al ir hacia la app.
func comoAPI(r *http.Request) *http.Request {
	pedido := strings.ToLower(rand.Text()[:16])
	r = r.WithContext(context.WithValue(r.Context(), apiKey{}, pedido))
	r.Header.Set(cabeceraPedido, pedido) // el de fuera no vale: sale en el log de la app
	return r
}

func pedidoDe(r *http.Request) string {
	pedido, _ := r.Context().Value(apiKey{}).(string)
	return pedido
}

// esAPI dice si hay que contestar en JSON.
func esAPI(r *http.Request) bool { return pedidoDe(r) != "" }

// errorAPI es la forma de los errores, la misma que en platform/ops. No se importa de
// allí: cada cambio del motor reiniciaría la pasarela. La compara un test.
type errorAPI struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func (e errorAPI) cuerpo() []byte {
	b, _ := json.Marshal(map[string]errorAPI{"error": e})
	return b
}

// Lo que contesta la pasarela por su cuenta, por estado HTTP.
var erroresAPI = map[int]errorAPI{
	http.StatusBadRequest:            {Code: "invalid_input", Message: "La petición no se entiende."},
	http.StatusUnauthorized:          {Code: "unauthenticated", Message: "Hay que entrar otra vez."},
	http.StatusForbidden:             {Code: "forbidden", Message: "No se ha aceptado la petición."},
	http.StatusNotFound:              {Code: "not_found", Message: "Eso no existe."},
	http.StatusMethodNotAllowed:      {Code: "invalid_input", Message: "Las operaciones se piden con POST."},
	http.StatusRequestEntityTooLarge: {Code: "payload_too_large", Message: "Es demasiado grande: como mucho, 64 KB."},
	http.StatusTooManyRequests:       {Code: "rate_limited", Message: "Son demasiadas peticiones seguidas. Espera un momento."},
	http.StatusServiceUnavailable:    {Code: "unavailable", Message: "Ahora mismo no responde. Prueba otra vez en un momento."},
}

// fallaAPI contesta un error. mensaje vacío, el de siempre para ese estado.
func (g *gateway) fallaAPI(w http.ResponseWriter, r *http.Request, status int, mensaje string) {
	g.fallaCon(w, r, status, "", mensaje)
}

// fallaCon es fallaAPI con otro código que el de siempre para ese estado.
func (g *gateway) fallaCon(w http.ResponseWriter, r *http.Request, status int, code, mensaje string) {
	switch status {
	case http.StatusBadGateway, http.StatusGatewayTimeout:
		// Para quien llama es lo mismo: no se sabe si se ha hecho, y se repite con la
		// misma clave.
		status = http.StatusServiceUnavailable
	}
	e, ok := erroresAPI[status]
	if !ok {
		e = errorAPI{Code: "internal", Message: "Algo ha fallado. Prueba otra vez."}
	}
	if code != "" {
		e.Code = code
	}
	if mensaje != "" {
		e.Message = mensaje
	}
	e.RequestID = pedidoDe(r)
	b := e.cuerpo()
	h := w.Header()
	cabecerasAPI(h, e.RequestID)
	h.Set("Content-Type", "application/json")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	switch status {
	case http.StatusUnauthorized:
		h.Set("WWW-Authenticate", `Bearer realm="homeserver"`)
	case http.StatusMethodNotAllowed:
		h.Set("Allow", http.MethodPost)
	case http.StatusTooManyRequests:
		h.Set("Retry-After", strconv.Itoa(esperaLimite))
	case http.StatusServiceUnavailable:
		h.Set("Retry-After", strconv.Itoa(esperaApagada))
	}
	w.WriteHeader(status)
	w.Write(b)
}

// cabecerasAPI van en todo lo de la API: no se guarda, y otra web no puede ni incrustarlo.
// No hay ninguna de CORS a propósito.
func cabecerasAPI(h http.Header, pedido string) {
	h.Set("Cache-Control", "no-store")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set(cabeceraPedido, pedido)
}

// api atiende /api/….
func (g *gateway) api(w http.ResponseWriter, r *http.Request) {
	g.limpiaIdentidad(r.Header)
	if m := reFichero().FindStringSubmatch(r.URL.Path); m != nil && r.Method == http.MethodGet && m[1] != appDossier {
		g.fichero(w, r, m[1], m[2])
		return
	}
	m := reOperacion.FindStringSubmatch(r.URL.Path)
	if m == nil {
		g.fallaAPI(w, r, http.StatusNotFound, "")
		return
	}
	app, op := m[1], m[2]
	if r.Method != http.MethodPost { // tampoco OPTIONS: nadie de otra web tiene nada que preguntar
		g.fallaAPI(w, r, http.StatusMethodNotAllowed, "")
		return
	}
	if app == appHub {
		g.apiHub(w, r, op)
		return
	}
	r, p, ok := g.pasaAPI(w, r, app)
	if !ok {
		return
	}

	ruta := "/api/v1/" + op
	sube := rutaDeSubida(uploads[app], r.Method, ruta) >= 0 // un fichero: el límite y el plazo los pone proxy
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if sube && (err != nil || mt != "multipart/form-data") {
		g.fallaAPI(w, r, http.StatusBadRequest, "El cuerpo tiene que ser un formulario con el fichero (multipart/form-data).")
		return
	}
	if !sube && (err != nil || mt != "application/json") {
		g.fallaAPI(w, r, http.StatusBadRequest, "El cuerpo tiene que ser JSON (Content-Type: application/json).")
		return
	}
	if !g.apiLimite.reserve(p.clave, g.clock()) {
		g.fallaAPI(w, r, http.StatusTooManyRequests, "")
		return
	}
	if !sube && !g.limitarCuerpo(w, r, cuerpoAPI) {
		return
	}
	if app == appDossier { // no tiene operaciones: las hace la pasarela
		g.apuntaApertura(r, app)
		g.apiDossier(w, r, op)
		return
	}
	// A la app le llega como todo lo suyo: con su prefijo, la identidad firmada y sin
	// credenciales. Nada va en la dirección, así que lo que venga ahí se queda aquí.
	r.URL = &url.URL{Path: "/" + app + ruta}
	r.SetPathValue("app", app)
	if app == assistantApp && op == "chat.get" { // casi siempre está esperando a que pase algo
		plazoDe(r).noEsperar()
	}
	g.proxy(w, r)
}

// pasaAPI dice quién entra en la API de una app. Si no es nadie, ya ha contestado.
func (g *gateway) pasaAPI(w http.ResponseWriter, r *http.Request, app string) (*http.Request, pase, bool) {
	// Antes de mirar el token: si no, cualquiera llenaría la auditoría de nombres
	// inventados. No cuenta nada que no diga ya /<app>/.
	if _, ok := g.apps[app]; !ok || !conAPI[app] && app != assistantApp && app != appDossier {
		g.fallaAPI(w, r, http.StatusNotFound, "")
		return r, pase{}, false
	}
	r, p := g.quienEntra(r, app)
	switch p.como {
	case entraToken:
		return r, p, true
	case entraSesion:
		if desdeAqui(r) {
			return r, p, true
		}
		g.fallaAPI(w, r, http.StatusForbidden, "")
	case sinPermiso:
		g.fallaAPI(w, r, http.StatusForbidden, "Tu cuenta no tiene esta app.")
	case sinConfirmar:
		g.fallaAPI(w, r, http.StatusForbidden, confirmaAntes)
	default:
		g.fallaAPI(w, r, http.StatusUnauthorized, "")
	}
	return r, p, false
}

// desdeAqui exige que el navegador diga que la petición sale de una página de este mismo
// origen. sameOrigin deja pasar a quien no dice nada, porque puede no ser un navegador;
// aquí no: un programa tiene un token.
func desdeAqui(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin"
	}
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Host != "" && u.Host == r.Host
}

// rutaViejaAPI: /<app>/api/v1/… pedido desde fuera, que saltaría lo de arriba. La ruta ya
// viene sin escapar; se limpia por si llega con «//» o «..».
func rutaViejaAPI(app, ruta string) bool {
	ruta, base := path.Clean(ruta), "/"+app+"/api/v1"
	return ruta == base || strings.HasPrefix(ruta, base+"/")
}

var (
	errSinJSON    = errors.New("contesta a la API con algo que no es JSON")
	errSinFichero = errors.New("no da el fichero que se le pide")
)

// respuestaAPI repasa lo que contesta la app. Una que está arrancando, o una versión de
// antes de las operaciones, contesta texto: quien llama espera siempre lo mismo.
func respuestaAPI(resp *http.Response, r *http.Request) error {
	if r.Method == http.MethodGet { // las operaciones son todas POST
		return respuestaFichero(resp, r)
	}
	if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt != "application/json" && resp.StatusCode != http.StatusNotModified {
		return errSinJSON
	}
	cabecerasAPI(resp.Header, pedidoDe(r))
	return nil
}
