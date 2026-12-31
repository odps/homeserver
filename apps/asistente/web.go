package asistente

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"

	"homeserver/platform/version"
)

// Búsqueda web con la API oficial de Brave Search (hace falta su clave) y
// lectura de páginas.
// El cliente no se conecta a direcciones de la red local ni del propio móvil,
// también tras una redirección: una página no puede llevar al asistente a la
// pasarela, a PostgreSQL ni al router.

type webClient struct {
	http         *http.Client
	braveURL     string // https://api.search.brave.com
	allowPrivate bool   // solo en los tests
}

type searchResult struct {
	Title   string `json:"titulo"`
	URL     string `json:"url"`
	Snippet string `json:"extracto"`
}

func newWebClient(allowPrivate bool) *webClient {
	w := &webClient{braveURL: "https://api.search.brave.com", allowPrivate: allowPrivate}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, _ := net.SplitHostPort(address)
			ip := net.ParseIP(host)
			if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() ||
				// Rango de Tailscale (CGNAT): ahí están tus otros dispositivos.
				(ip.To4() != nil && ip.To4()[0] == 100 && ip.To4()[1]&0xc0 == 64) {
				return errPrivate{}
			}
			return nil
		}
	}
	w.http = &http.Client{
		Timeout: 25 * time.Second,
		Transport: &http.Transport{Proxy: nil, DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second, MaxIdleConns: 4, IdleConnTimeout: 60 * time.Second},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errTooManyRedirects
			}
			if !w.okScheme(req.URL) || req.URL.User != nil {
				return errRedirect
			}
			// A otra web, por https y con la misma guarda (el dialer), pero sin
			// la clave del buscador ni la dirección de la que se viene.
			if !strings.EqualFold(req.URL.Host, via[len(via)-1].URL.Host) {
				req.Header.Del("X-Subscription-Token")
				req.Header.Del("Referer")
			}
			return nil
		},
	}
	return w
}

// okScheme: solo https (http, en los tests).
func (w *webClient) okScheme(u *url.URL) bool {
	return u.Scheme == "https" || (w.allowPrivate && u.Scheme == "http")
}

// errPrivate corta una conexión a la red de casa o al propio móvil.
type errPrivate struct{}

func (errPrivate) Error() string { return "dirección no permitida" }

var (
	errRedirect         = errors.New("la página lleva a una dirección que no es https")
	errTooManyRedirects = errors.New("la página redirige demasiadas veces")
)

// webErr es el fallo de una descarga para el modelo: sin la dirección ni los
// detalles de la red (llevarían IP internas).
func webErr(err error) error {
	var private errPrivate
	var ne net.Error
	switch {
	case errors.Is(err, errRedirect):
		return errRedirect
	case errors.Is(err, errTooManyRedirects):
		return errTooManyRedirects
	case errors.As(err, &private):
		return errors.New("esa dirección es de la red de casa: no se puede abrir")
	case errors.As(err, &ne) && ne.Timeout(), errors.Is(err, context.DeadlineExceeded):
		return errors.New("la página ha tardado demasiado en contestar")
	}
	return errors.New("la página no responde")
}

// estadoWeb es una respuesta que no es un 200.
type estadoWeb int

func (e estadoWeb) Error() string {
	return fmt.Sprintf("la página respondió con el código %d", int(e))
}

func (w *webClient) get(ctx context.Context, rawURL string, header map[string]string) ([]byte, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || !w.okScheme(u) || u.Host == "" || u.User != nil {
		return nil, "", errors.New("dirección no válida: tiene que ser una página con https://")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	req.Header.Set("User-Agent", version.UserAgent)
	req.Header.Set("Accept-Language", "es-ES,es;q=0.9,en;q=0.8")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := w.http.Do(req)
	if err != nil {
		return nil, "", webErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", estadoWeb(resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 3<<20))
	if err != nil {
		return nil, "", webErr(err)
	}
	return b, resp.Header.Get("Content-Type"), nil
}

func (w *webClient) search(ctx context.Context, q, braveKey string) ([]searchResult, error) {
	if braveKey == "" {
		return nil, errors.New("no hay clave de búsqueda web configurada")
	}
	res, err := w.brave(ctx, q, "es", braveKey)
	if err != nil {
		return nil, fmt.Errorf("el buscador no responde: %w", err)
	}
	if len(res) == 0 {
		return nil, errors.New("sin resultados")
	}
	return res, nil
}

// brave busca en un idioma: es o en.
func (w *webClient) brave(ctx context.Context, q, lang, key string) ([]searchResult, error) {
	v := url.Values{"q": {q}, "count": {"6"}, "search_lang": {lang}, "safesearch": {"moderate"}}
	b, _, err := w.get(ctx, w.braveURL+"/res/v1/web/search?"+v.Encode(), map[string]string{"X-Subscription-Token": key, "Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	var out struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	var res []searchResult
	for _, r := range out.Web.Results {
		res = append(res, searchResult{Title: stripTags(r.Title), URL: r.URL, Snippet: stripTags(r.Description)})
	}
	return res, nil
}

var (
	reDrop  = dropTags("script", "style", "noscript", "svg", "nav", "footer", "header", "form", "iframe", "template")
	reBlock = lazyRe(`(?i)<\s*(br|/p|/div|/li|/h[1-6]|/tr|/section|/article)[^>]*>`)
	reTag   = lazyRe(`(?s)<[^>]*>`)
	reTitle = lazyRe(`(?is)<title[^>]*>(.*?)</title>`)
	reSpace = lazyRe(`[ \t\r\f\v]+`)
	reLines = lazyRe(`\n\s*\n+`)
)

// dropTags quita esas etiquetas con todo su contenido (RE2 no admite
// referencias hacia atrás: una expresión por etiqueta).
func dropTags(tags ...string) []func() *regexp.Regexp {
	var res []func() *regexp.Regexp
	for _, t := range tags {
		res = append(res, lazyRe(`(?is)<`+t+`\b.*?</\s*`+t+`\s*>`))
	}
	return res
}

func stripTags(s string) string {
	return strings.TrimSpace(reSpace().ReplaceAllString(html.UnescapeString(reTag().ReplaceAllString(s, "")), " "))
}

// read descarga una página y devuelve su título y su texto (recortado).
func (w *webClient) read(ctx context.Context, rawURL string) (string, string, error) {
	title, text, err := w.texto(ctx, rawURL)
	return title, cutMarked(text, 15000), err
}

// texto es read sin recortar.
func (w *webClient) texto(ctx context.Context, rawURL string) (string, string, error) {
	b, ct, err := w.get(ctx, rawURL, nil)
	if err != nil {
		return "", "", err
	}
	if strings.HasPrefix(ct, "text/plain") || strings.Contains(ct, "json") {
		return "", string(b), nil
	}
	if !strings.Contains(ct, "html") && ct != "" {
		return "", "", fmt.Errorf("no es una página de texto (%s)", ct)
	}
	page := string(b)
	title := ""
	if m := reTitle().FindStringSubmatch(page); m != nil {
		title = stripTags(m[1])
	}
	for _, re := range reDrop {
		page = re().ReplaceAllString(page, " ")
	}
	page = reBlock().ReplaceAllString(page, "\n")
	page = html.UnescapeString(reTag().ReplaceAllString(page, " "))
	page = reSpace().ReplaceAllString(page, " ")
	page = reLines().ReplaceAllString(page, "\n\n")
	return title, strings.TrimSpace(page), nil
}
