package leer

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/netguard"
	"homeserver/platform/version"
)

// Descarga de páginas. Las direcciones las escribe la persona o se las pasa
// Talia, así que nada de fiarse:
//   - se piden con platform/netguard: solo por HTTPS (un enlace http:// se pide por
//     https://) y nunca a la red local, al propio móvil ni a Tailscale;
//   - un máximo de 5 MB y 25 segundos;
//   - sin cookies, sin ejecutar nada y con un User-Agent propio y honesto.

const (
	maxPage = 5 << 20
	maxURL  = 2048
)

// fetchError es un fallo que se le puede contar a la persona tal cual (sin
// la dirección). Los permanentes no se reintentan solos.
type fetchError struct {
	msg       string
	permanent bool
}

func (e *fetchError) Error() string { return e.msg }

func (e *fetchError) Unwrap() error { return app.Bad(e.msg) }

var (
	errBadURL   = &fetchError{"La dirección debe ser de una página web: https://… (o http://…).", true}
	errBlocked  = &fetchError{"Esa dirección es de la red local o del propio servidor: no se descarga.", true}
	errPort     = &fetchError{"Solo se descargan páginas de los puertos normales de la web.", true}
	errTooBig   = &fetchError{"La página es demasiado grande (más de 5 MB).", true}
	errNotHTML  = &fetchError{"No es una página web: es un PDF, una imagen u otro tipo de archivo.", true}
	errNoText   = &fetchError{"No se ha encontrado el texto del artículo: quizá la página necesita JavaScript o pide suscripción.", true}
	errNoHTTPS  = &fetchError{"La página no se puede abrir por HTTPS (conexión segura).", true}
	errTooMany  = &fetchError{"La página redirige demasiadas veces.", true}
	errGoogle   = &fetchError{"Google News solo deja leerlo en el medio: ábrelo con su enlace.", true}
	errTimeout  = &fetchError{"La página no responde.", false}
	errNoAnswer = &fetchError{"No se ha podido conectar con la página.", false}
)

func statusError(code int) *fetchError {
	// 408 y 429 son pasajeros, y los 5xx suelen serlo.
	permanent := code >= 400 && code < 500 && code != http.StatusRequestTimeout && code != http.StatusTooManyRequests
	return &fetchError{"La página respondió con un error (" + strconv.Itoa(code) + ").", permanent}
}

// asFetchError da un fetchError para cualquier error de la descarga.
func asFetchError(err error) *fetchError {
	var fe *fetchError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &fe):
		return fe
	}
	switch netguard.Reason(err) {
	case netguard.ErrURL:
		return errBadURL
	case netguard.ErrBlocked:
		return errBlocked
	case netguard.ErrPort:
		return errPort
	case netguard.ErrRedirects:
		return errTooMany
	case netguard.ErrTooBig:
		return errTooBig
	case netguard.ErrCert:
		return errNoHTTPS
	case netguard.ErrTimeout, context.Canceled:
		return errTimeout
	}
	return errNoAnswer
}

// fetcher descarga páginas con esas reglas.
type fetcher struct {
	opts netguard.Options
	http *http.Client
}

func newFetcher() *fetcher { return newFetcherWith(netguard.Options{Timeout: 25 * time.Second}) }

func newFetcherWith(o netguard.Options) *fetcher {
	o.MaxBody, o.UpgradeHTTP = maxPage, true
	return &fetcher{o, netguard.Client(o)}
}

// target comprueba una dirección antes de pedirla y pasa http:// a https://.
func (f *fetcher) target(u *url.URL) error {
	if u.Scheme == "http" {
		u.Scheme = "https"
		u.Host = strings.TrimSuffix(u.Host, ":80")
	}
	if err := f.opts.Check(u); err != nil {
		return asFetchError(err)
	}
	return nil
}

// Parámetros de seguimiento que se quitan al guardar un enlace: no hacen
// falta para leerlo y dicen de dónde viene.
var trackingParams = map[string]bool{"fbclid": true, "gclid": true, "dclid": true, "gbraid": true, "wbraid": true, "msclkid": true,
	"mc_cid": true, "mc_eid": true, "igshid": true, "_hsenc": true, "_hsmi": true, "mkt_tok": true, "yclid": true, "twclid": true, "ref_src": true}

// cleanURL comprueba y normaliza una dirección que llega de la persona o
// de Talia: sin espacios, con https:// si no lleva esquema, sin el
// fragmento (#…) ni los parámetros de seguimiento.
func (f *fetcher) cleanURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxURL || strings.ContainsAny(raw, " \t\r\n") {
		return "", errBadURL
	}
	if !strings.Contains(raw, "://") {
		if strings.Contains(strings.SplitN(raw, "/", 2)[0], ":") && !strings.HasPrefix(raw, "[") {
			return "", errBadURL // javascript:, data:, mailto:…
		}
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errBadURL
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errBadURL
	}
	u.Host = strings.ToLower(u.Host)
	u.Fragment, u.RawFragment = "", ""
	check := *u
	if err := f.target(&check); err != nil {
		return "", err
	}
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		u.Host = u.Hostname()
		if strings.Contains(u.Host, ":") {
			u.Host = "[" + u.Host + "]"
		}
	}
	if u.Path == "" {
		u.Path = "/"
	}
	if u.RawQuery != "" {
		q := u.Query()
		removed := false
		for k := range q {
			if lk := strings.ToLower(k); trackingParams[lk] || strings.HasPrefix(lk, "utm_") {
				q.Del(k)
				removed = true
			}
		}
		if removed {
			u.RawQuery = q.Encode()
		}
	}
	return u.String(), nil
}

// page es lo descargado.
type page struct {
	URL         *url.URL // la dirección final, tras las redirecciones
	ContentType string
	Body        []byte
}

// get descarga una página HTML (ya pasada por cleanURL).
func (f *fetcher) get(ctx context.Context, raw string) (*page, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errBadURL
	}
	if err := f.target(u); err != nil {
		return nil, err
	}
	// Sus enlaces no llevan al artículo sin JavaScript, y se guardaría su página de avisos
	// como si lo fuera.
	if u.Hostname() == "news.google.com" {
		return nil, errGoogle
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, errBadURL
	}
	req.Header.Set("User-Agent", version.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")
	req.Header.Set("Accept-Language", "es-ES,es;q=0.9,en;q=0.8")
	resp, err := f.http.Do(req)
	if err != nil {
		return nil, asFetchError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, statusError(resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if mt, _, err := mime.ParseMediaType(ct); ct != "" && (err != nil || (mt != "text/html" && mt != "application/xhtml+xml")) {
		return nil, errNotHTML
	}
	if resp.ContentLength > maxPage {
		return nil, errTooBig
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, asFetchError(err)
	}
	if ct == "" && !strings.Contains(strings.ToLower(http.DetectContentType(body)), "text/html") {
		return nil, errNotHTML
	}
	return &page{URL: resp.Request.URL, ContentType: ct, Body: body}, nil
}

// hostOf es el nombre del sitio de una dirección, sin «www.».
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(u.Hostname(), "www.")
}
