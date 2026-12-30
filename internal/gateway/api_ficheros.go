package gateway

import (
	"bytes"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Los ficheros de la API: GET /api/v1/<app>/file/<qué>/<id>, para lo que no cabe en una
// operación (un libro, una portada, un documento). Entra quien entra a las operaciones, y a la
// app le llega GET /api/v1/file/<qué>/<id>. Si es suyo, lo mira ella. Con Range y ETag, si usa
// http.ServeContent; sus errores salen en JSON, también los que no lo son (un 416).

var reFichero = regexpAlUsar(`^/api/v1/([a-z0-9_]+)(/file/[a-z_]+/[0-9a-f-]{36})$`)

func (g *gateway) fichero(w http.ResponseWriter, r *http.Request, app, ruta string) {
	r, p, ok := g.pasaAPI(w, r, app)
	if !ok {
		return
	}
	// Con su propia cuenta: una estantería pide muchas portadas a la vez, y las operaciones no
	// pueden quedarse esperando por ellas.
	if !g.apiLimite.reserve(p.clave+"/ficheros", g.clock()) {
		g.fallaAPI(w, r, http.StatusTooManyRequests, "")
		return
	}
	plazoDe(r).ampliar(g.limites().subida) // una descarga con mala cobertura
	r.URL = &url.URL{Path: "/" + app + "/api/v1" + ruta}
	r.SetPathValue("app", app)
	g.proxy(w, r)
}

// respuestaFichero repasa lo que contesta la app. Se guarda solo si ella lo dice, y nunca en una
// caché común; y si alguien lo abre en un navegador, no puede hacer nada en este origen.
func respuestaFichero(resp *http.Response, r *http.Request) error {
	h, pedido := resp.Header, pedidoDe(r)
	cache := h.Get("Cache-Control")
	mt, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	switch status := resp.StatusCode; {
	case status >= 400 && mt == "application/json":
		cache = ""
	case status >= 500:
		return errSinFichero
	case status >= 400:
		e, ok := erroresAPI[status]
		if !ok {
			e = errorAPI{Code: "invalid_input", Message: "Ese trozo no está en el fichero."} // 416
		}
		e.RequestID = pedido
		b := e.cuerpo()
		resp.Body.Close()
		resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
		h.Set("Content-Type", "application/json")
		h.Set("Content-Length", strconv.Itoa(len(b)))
		cache = ""
	case status != http.StatusOK && status != http.StatusPartialContent && status != http.StatusNotModified:
		return errSinFichero
	}
	cabecerasAPI(h, pedido)
	if strings.HasPrefix(cache, "private") {
		h.Set("Cache-Control", cache)
	}
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	return nil
}
