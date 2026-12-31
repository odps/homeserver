package telar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/version"
)

const (
	wikiAPI        = "https://en.wikipedia.org/w/api.php"
	wikiRevision   = "https://en.wikipedia.org/w/index.php"
	wikiPausa      = 1500 * time.Millisecond
	wikiEspera     = 20 * time.Second // si pide esperar sin decir cuánto
	wikiMaxEspera  = 90 * time.Second
	wikiIntentos   = 4
	wikiReintentos = 2 // de Existen, si se corta
	wikiCorta      = 3 * time.Second
	wikiBloque     = 50 // títulos por consulta, lo que deja la API
	wikiMaxCuerpo  = 8 << 20
)

var errWikiFrena = errors.New("telar: Wikipedia sigue pidiendo esperar")

// wikiCorte es un fallo de los que se pasan solos: la red, o Wikipedia con un 5xx.
type wikiCorte struct{ error }

func (e wikiCorte) Unwrap() error { return e.error }

// wikiTurno es de todo el proceso, a propósito: a Wikipedia se le habla de uno en uno, y a
// ritmo rápido contesta 429. Lo que guarda es cuándo acabó la última consulta.
var wikiTurno = func() chan time.Time {
	c := make(chan time.Time, 1)
	c <- time.Time{}
	return c
}()

// Wikipedia lee la edición en inglés por su API. Tiene los Articulos y Existen que pide Motor.
type Wikipedia struct {
	cliente *http.Client
	api     string
	espera  func(context.Context, time.Duration) error // en los tests no se espera
}

func NewWikipedia() *Wikipedia {
	return &Wikipedia{
		cliente: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("la API no redirige") },
		},
		api: wikiAPI, espera: duerme,
	}
}

func duerme(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type wikiPaso struct{ From, To string }

type wikiPagina struct {
	Title     string
	NS        int // 0 son los artículos; lo demás, categorías, ficheros, charlas
	Missing   bool
	Invalid   bool
	Length    int
	LastRevID int64
	Extract   string
	PageProps map[string]string
}

type wikiConsulta struct {
	Normalized []wikiPaso
	Redirects  []wikiPaso
	Pages      []wikiPagina
}

// busca da la página a la que lleva un título, o nil si no hay artículo que leer.
func (q *wikiConsulta) busca(titulo string) *wikiPagina {
	for _, pasos := range [][]wikiPaso{q.Normalized, q.Redirects} {
		for _, p := range pasos {
			if p.From == titulo {
				titulo = p.To
				break
			}
		}
	}
	i := slices.IndexFunc(q.Pages, func(p wikiPagina) bool { return p.Title == titulo })
	if i < 0 || q.Pages[i].Missing || q.Pages[i].Invalid || q.Pages[i].NS != 0 {
		return nil
	}
	if _, varios := q.Pages[i].PageProps["disambiguation"]; varios {
		return nil // una lista de artículos que se llaman igual no cuenta nada
	}
	return &q.Pages[i]
}

// Existen dice cuántos bytes tiene cada artículo; 0, no existe.
func (w *Wikipedia) Existen(ctx context.Context, titulos []string) ([]int, error) {
	paginas, err := w.paginas(ctx, titulos)
	// Se pregunta con el camino ya escrito y pagado: por un corte de nada no se tira.
	var corte wikiCorte
	for n := 1; n <= wikiReintentos && errors.As(err, &corte); n++ {
		if err := w.espera(ctx, time.Duration(n)*wikiCorta); err != nil {
			return nil, err
		}
		paginas, err = w.paginas(ctx, titulos)
	}
	if err != nil {
		return nil, err
	}
	out := make([]int, len(titulos))
	for i, p := range paginas {
		if p != nil {
			out[i] = p.Length
		}
	}
	return out, nil
}

// Articulos da los que existen, en su orden. Dos títulos que llevan al mismo artículo dan uno.
func (w *Wikipedia) Articulos(ctx context.Context, titulos []string) ([]Articulo, error) {
	paginas, err := w.paginas(ctx, titulos)
	if err != nil {
		return nil, err
	}
	var out []Articulo
	vistos := map[string]bool{}
	for _, p := range paginas {
		if p == nil || vistos[p.Title] {
			continue
		}
		vistos[p.Title] = true
		// El texto entero solo lo da de uno en uno.
		q, err := w.pide(ctx, url.Values{"prop": {"extracts|info"}, "explaintext": {"1"}, "titles": {p.Title}})
		if err != nil {
			return nil, err
		}
		a := q.busca(p.Title)
		if a == nil || vacio(a.Extract) {
			continue
		}
		rev := url.Values{"title": {a.Title}, "oldid": {strconv.FormatInt(a.LastRevID, 10)}}
		out = append(out, Articulo{Titulo: a.Title, URL: wikiRevision + "?" + rev.Encode(), Texto: soloCuerpo(a.Extract)})
	}
	return out, nil
}

// paginas resuelve los títulos en bloques. Las que no existen, o no pueden ser un título,
// son nil.
func (w *Wikipedia) paginas(ctx context.Context, titulos []string) ([]*wikiPagina, error) {
	out := make([]*wikiPagina, len(titulos))
	var limpios []string
	for _, t := range titulos {
		if t = strings.TrimSpace(t); valeTitulo(t) && !slices.Contains(limpios, t) {
			limpios = append(limpios, t)
		}
	}
	for bloque := range slices.Chunk(limpios, wikiBloque) {
		q, err := w.pide(ctx, url.Values{"prop": {"info|pageprops"}, "ppprop": {"disambiguation"}, "titles": {strings.Join(bloque, "|")}})
		if err != nil {
			return nil, err
		}
		for i, t := range titulos {
			if t = strings.TrimSpace(t); slices.Contains(bloque, t) {
				out[i] = q.busca(t)
			}
		}
	}
	return out, nil
}

// valeTitulo deja fuera lo que no puede ser un título: uno solo estropearía el bloque entero,
// y con | sería más de uno.
func valeTitulo(t string) bool {
	return t != "" && len(t) <= 255 && !strings.ContainsAny(t, "|#<>[]{}\n\x1f")
}

// pide hace una consulta cuando le toca. Mientras Wikipedia pide esperar nadie más pregunta.
func (w *Wikipedia) pide(ctx context.Context, q url.Values) (*wikiConsulta, error) {
	for k, v := range map[string]string{"action": "query", "format": "json", "formatversion": "2", "redirects": "1", "maxlag": "5"} {
		q.Set(k, v)
	}
	var ultima time.Time
	select {
	case ultima = <-wikiTurno:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { wikiTurno <- ultima }()
	if err := w.espera(ctx, wikiPausa-time.Since(ultima)); err != nil {
		return nil, err
	}
	for i := range wikiIntentos {
		c, frena, err := w.una(ctx, q)
		ultima = time.Now()
		if err != nil || frena == 0 {
			return c, err
		}
		if i == wikiIntentos-1 {
			break
		}
		if err := w.espera(ctx, max(frena, wikiPausa)); err != nil {
			return nil, err
		}
	}
	return nil, errWikiFrena
}

// una es una petición. frena es cuánto pide esperar; 0, ha contestado. Los errores van sin
// la dirección, que lleva lo que se está leyendo.
func (w *Wikipedia) una(ctx context.Context, q url.Values) (c *wikiConsulta, frena time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.api+"?"+q.Encode(), nil)
	if err != nil {
		return nil, 0, errors.New("telar: petición a Wikipedia mal hecha")
	}
	req.Header.Set("User-Agent", version.UserAgent)
	res, err := w.cliente.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, 0, wikiCorte{fmt.Errorf("telar: Wikipedia: %w", err)}
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable {
		return nil, cuantoEspera(res.Header.Get("Retry-After"), time.Now()), nil
	}
	if res.StatusCode != http.StatusOK {
		err := fmt.Errorf("telar: Wikipedia contesta %d", res.StatusCode)
		if res.StatusCode >= http.StatusInternalServerError {
			err = wikiCorte{err}
		}
		return nil, 0, err
	}
	var r struct {
		Error *struct{ Code string }
		Query *wikiConsulta
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, wikiMaxCuerpo))
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	if err != nil {
		return nil, 0, wikiCorte{fmt.Errorf("telar: la respuesta de Wikipedia no ha llegado entera: %w", err)}
	}
	if json.Unmarshal(b, &r) != nil {
		return nil, 0, errors.New("telar: respuesta ilegible de Wikipedia")
	}
	switch {
	case r.Error != nil && (r.Error.Code == "maxlag" || r.Error.Code == "ratelimited"): // con un 200
		return nil, cuantoEspera(res.Header.Get("Retry-After"), time.Now()), nil
	case r.Error != nil:
		return nil, 0, errors.New("telar: Wikipedia no ha entendido la consulta")
	case r.Query == nil:
		return nil, 0, errors.New("telar: respuesta de Wikipedia sin páginas")
	}
	return r.Query, 0, nil
}

// cuantoEspera lee un Retry-After, en segundos o con una fecha. Siempre da algo más que 0.
func cuantoEspera(s string, ahora time.Time) time.Duration {
	d := wikiEspera
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		// Se recorta antes de multiplicar, que un número enorme daría la vuelta.
		d = time.Duration(min(max(n, 0), int(wikiMaxEspera/time.Second))) * time.Second
	} else if t, err := http.ParseTime(s); err == nil {
		d = t.Sub(ahora)
	}
	return min(max(d, time.Second), wikiMaxEspera)
}

var finCuerpo = regexp.MustCompile(`\n==\s*(?:See also|References|Notes|Notes and references|Citations|Further reading|External links|Bibliography)\s*==`)

// soloCuerpo quita las listas del final, que no cuentan nada.
func soloCuerpo(s string) string {
	if i := finCuerpo.FindStringIndex(s); i != nil {
		s = s[:i[0]]
	}
	return strings.TrimSpace(s)
}
