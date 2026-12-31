package telar

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/textx"
)

// El contraste mira si lo que dice la lectura es verdad, y no solo si está en los artículos:
// que una cita sea literal no quita que el artículo se equivoque o que se haya entendido mal.
const (
	maxBusquedas  = 14
	maxResultados = 3      // por búsqueda
	maxPagina     = 2500   // letras de cada página
	maxPaginas    = 45_000 // letras entre todas
	paginasALaVez = 4
	plazoPagina   = 20 * time.Second
)

// pagina es lo que se ha leído fuera: los trozos que hablan de lo que se buscaba.
type pagina struct {
	Titulo string `json:"titulo"`
	URL    string `json:"url"`
	Texto  string `json:"texto"`
	De     []int  `json:"de"` // las sospechas por las que se buscó, por su número
}

type hallazgo struct {
	Frase string `json:"frase"`
	// TambienEn son las demás frases con el mismo problema.
	TambienEn []string `json:"tambien_en,omitempty"`
	Problema  string   `json:"problema"`
	Gravedad  string   `json:"gravedad"` // falso, enganoso o dudoso
	Arreglo   string   `json:"arreglo"`
	PruebaURL string   `json:"prueba_url"` // vacía si basta con leer la lectura o hacer la cuenta
	Prueba    string   `json:"prueba"`
}

type contraste struct {
	Hecho     bool
	Frases    []frase // lo que la lupa no ve claro
	Hallazgos []hallazgo
	Paginas   []pagina
}

func (s *sesion) contrasta(ctx context.Context, l Lectura, arts []material) (contraste, error) {
	fs, entera, err := s.lupa(ctx, "lupa", l)
	if err != nil {
		return contraste{}, err
	}
	con := contraste{Frases: fs[:min(len(fs), maxSospechas)]}
	qs, van := make([]string, len(con.Frases)), 0 // cada una en el sitio de su sospecha
	for i, f := range con.Frases {
		if q := textx.Line(f.Busqueda, 200); q != "" && van < maxBusquedas {
			qs[i] = q
			van++
		}
	}
	pags, err := hecha(s, "busqueda", texto(qs), func() ([]pagina, error) { return s.busca(ctx, qs, arts) })
	if errors.Is(err, ErrSinBuscador) {
		return con, nil // y no se ha guardado: si mañana hay buscador, se busca
	}
	if err != nil || len(pags) == 0 {
		return con, err
	}
	con.Paginas = pags
	if con.Hallazgos, err = s.juzga(ctx, l, con.Frases, pags); errors.Is(err, ErrFiltro) {
		return con, nil
	} else if err != nil {
		return contraste{}, err
	}
	// Con una página suelta no se puede decir que la lectura esté contrastada.
	hay := map[int]bool{}
	for _, p := range pags {
		for _, n := range p.De {
			hay[n] = true
		}
	}
	con.Hecho = entera && 2*len(hay) >= van
	return con, nil
}

// busca da las páginas que salen con esas búsquedas; las vacías se saltan. Que falle una búsqueda o una página
// no estropea las demás.
func (s *sesion) busca(ctx context.Context, qs []string, arts []material) ([]pagina, error) {
	type candidata struct {
		Resultado
		puesto   int
		de       []int
		terminos []string
	}
	var todas []*candidata
	por := map[string]*candidata{}
	for i, q := range qs {
		if q == "" {
			continue
		}
		rs, err := s.m.Busca(ctx, q)
		if errors.Is(err, ErrSinBuscador) {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			continue
		}
		sitios := map[string]bool{} // tres páginas del mismo sitio son una sola opinión
		for _, r := range rs {
			sitio, ok := independiente(r.URL)
			if !ok || sitios[sitio] {
				continue
			}
			sitios[sitio] = true
			c := por[r.URL]
			if c == nil {
				c = &candidata{Resultado: r, puesto: len(sitios)}
				por[r.URL] = c
				todas = append(todas, c)
			}
			c.de = append(c.de, i+1)
			c.terminos = append(c.terminos, terminos(q)...)
			if len(sitios) == maxResultados {
				break
			}
		}
	}
	// Primero la mejor de cada búsqueda: si no caben todas, que ninguna se quede sin nada.
	slices.SortStableFunc(todas, func(a, b *candidata) int { return cmp.Compare(a.puesto, b.puesto) })

	articulos := huellas(arts)
	var out []pagina
	libres := maxPaginas
	for lote := range slices.Chunk(todas, paginasALaVez) {
		leidas := make([]pagina, len(lote))
		var wg sync.WaitGroup
		for i, c := range lote {
			wg.Add(1)
			go func() {
				defer wg.Done()
				app.Safe(s.log, "leer una página del contraste", func() {
					ctx, cancel := context.WithTimeout(ctx, plazoPagina)
					defer cancel()
					titulo, entera, err := s.m.Pagina(ctx, c.URL)
					trozos := ""
					if err == nil {
						if calcada(entera, articulos) {
							return
						}
						trozos = alrededor(entera, c.terminos, maxPagina)
					}
					if vacio(trozos) { // el resumen del buscador es mejor que nada
						trozos = recorta(c.Texto, maxPagina)
					}
					if vacio(titulo) {
						titulo = c.Titulo
					}
					leidas[i] = pagina{Titulo: textx.Line(titulo, 200), URL: c.URL, Texto: trozos, De: c.de}
				})
			}()
		}
		wg.Wait()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		for _, p := range leidas {
			if n := len([]rune(p.Texto)); !vacio(p.Texto) && n <= libres {
				libres -= n
				out = append(out, p)
			}
		}
		if libres < maxPagina { // casi ninguna cabría, y leer cuesta segundos
			break
		}
	}
	return out, nil
}

func (s *sesion) juzga(ctx context.Context, l Lectura, fs []frase, pags []pagina) ([]hallazgo, error) {
	var b strings.Builder
	b.WriteString(aviso + "\n\nLECTURA:\n" + soloTexto(l) + "\n\nSOSPECHAS:\n" + texto(sospechas(fs)) + "\n\nPÁGINAS:")
	for _, p := range pags {
		para := strings.Trim(fmt.Sprint(p.De), "[]")
		b.WriteString("\n" + delimita("pagina", p.Texto, "url", p.URL, "titulo", p.Titulo, "para", para))
	}
	type respuesta struct {
		Hallazgos *[]hallazgo `json:"hallazgos"`
	}
	return hecha(s, "juez", b.String(), func() ([]hallazgo, error) {
		var r respuesta
		err := s.pide(ctx, "juez", b.String(), en(&r, func(r *respuesta) error {
			if r.Hallazgos == nil { // una lista vacía es que todo está bien; que falte, que no lo ha mirado
				return errors.New("faltaba «hallazgos»")
			}
			return nil
		}))
		if err != nil {
			return nil, err
		}
		return criba(*r.Hallazgos, pags), nil
	})
}

// criba tira los hallazgos que no se pueden usar y los que se apoyan en una página que no se
// ha leído. Sin página solo valen los que se ven en la propia lectura, y lo que el modelo
// dice saber o cita mal se queda en duda: quita una frase, pero no pone otra en su lugar.
func criba(hs []hallazgo, pags []pagina) []hallazgo {
	out := []hallazgo{}
	for _, h := range hs {
		if vacio(h.Frase) || vacio(h.Problema) || vacio(h.Arreglo) {
			continue
		}
		h.Gravedad = strings.Replace(textx.Fold(strings.TrimSpace(h.Gravedad)), "ñ", "n", 1)
		if h.Gravedad != "falso" && h.Gravedad != "enganoso" {
			h.Gravedad = "dudoso"
		}
		if vacio(h.PruebaURL) {
			h.PruebaURL = ""
			if vacio(h.Prueba) || strings.HasPrefix(llano(h.Prueba), "sin pagina") {
				h.Gravedad = "dudoso"
			}
			out = append(out, h)
			continue
		}
		i := slices.IndexFunc(pags, func(p pagina) bool { return misma(p.URL, h.PruebaURL) })
		if i < 0 {
			continue
		}
		h.PruebaURL = pags[i].URL
		if !literal(h.Prueba, pags[i].Texto) {
			h.Gravedad = "dudoso"
		}
		out = append(out, h)
	}
	return out
}

func misma(a, b string) bool {
	limpia := func(u string) string { return strings.TrimRight(strings.TrimSpace(u), "/.,;:)") }
	return limpia(a) == limpia(b)
}

// literal dice si la prueba está en la página, aunque se haya saltado algo con unos puntos.
func literal(prueba, pagina string) bool {
	donde, alguno := " "+llano(pagina)+" ", false
	for _, trozo := range strings.Split(strings.ReplaceAll(prueba, "...", "…"), "…") {
		if t := llano(trozo); t != "" {
			alguno = true
			if !strings.Contains(donde, " "+t+" ") {
				return false
			}
		}
	}
	return alguno
}

// noIndependientes son Wikipedia, los sitios que la copian y los que no prueban nada.
var noIndependientes = []string{
	"wikipedia.org", "wikimedia.org", "wikiwand.com", "wikidata.org", "dbpedia.org", "alchetron.com", "infogalactic.com",
	"everybodywiki.com", "kiddle.co", "wikimili.com", "wiki2.org", "justapedia.org", "grokipedia.com", "handwiki.org",
	"thereaderwiki.com", "en-academic.com", "encyclopedia.thefreedictionary.com", "newworldencyclopedia.org", "fandom.com",
	"youtube.com", "facebook.com", "pinterest.com", "reddit.com", "quora.com", "tiktok.com", "instagram.com", "x.com", "twitter.com",
}

// independiente da el sitio de una dirección y si sirve para contrastar.
func independiente(dir string) (string, bool) {
	u, err := url.Parse(dir)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "", false
	}
	sitio := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	for _, no := range noIndependientes {
		if sitio == no || strings.HasSuffix(sitio, "."+no) {
			return sitio, false
		}
	}
	return sitio, true
}

// seguidas son las palabras iguales y seguidas que delatan una copia.
const seguidas = 8

func huellas(arts []material) map[uint64]struct{} {
	out := map[uint64]struct{}{}
	for _, a := range arts {
		for _, h := range tramos(a.Texto) {
			out[h] = struct{}{}
		}
	}
	return out
}

func tramos(s string) (out []uint64) {
	ps := textx.Words(s)
	for i := 0; i+seguidas <= len(ps); i++ {
		h := fnv.New64a()
		for _, p := range ps[i : i+seguidas] {
			h.Write([]byte(p))
			h.Write([]byte{' '})
		}
		out = append(out, h.Sum64())
	}
	return out
}

// calcada dice si una página es una copia de los artículos, esté donde esté: hay cientos, y
// darían la razón a cualquier error de Wikipedia. Citar un párrafo no llega.
func calcada(pagina string, articulos map[uint64]struct{}) bool {
	ts := tramos(pagina)
	iguales := 0
	for _, t := range ts {
		if _, ok := articulos[t]; ok {
			iguales++
		}
	}
	return len(ts) > 0 && iguales*4 >= len(ts)
}

// terminos son las palabras de una búsqueda que dicen algo, sin el final para que valgan el
// plural y las demás formas.
func terminos(busqueda string) (out []string) {
	for _, p := range textx.Words(busqueda) {
		if r := []rune(p); len(r) > 3 {
			out = append(out, string(r[:min(len(r), 6)]))
		}
	}
	return out
}

const (
	ventana     = 800
	pasoVentana = 400
)

// alrededor recorta un texto a las ventanas donde más términos salen, en su orden. Con menos
// de dos términos juntos, la página no habla de lo que se buscaba.
func alrededor(s string, terminos []string, letras int) string {
	slices.Sort(terminos)
	terminos = slices.Compact(terminos)
	r := []rune(s)
	type trozo struct{ tiene, desde int }
	var ts []trozo
	for i := 0; i < len(r); i += pasoVentana {
		donde, n := " "+llano(string(r[i:min(len(r), i+ventana)])), 0
		for _, t := range terminos {
			if strings.Contains(donde, " "+t) {
				n++
			}
		}
		if n >= min(2, len(terminos)) && n > 0 {
			ts = append(ts, trozo{n, i})
		}
	}
	slices.SortStableFunc(ts, func(a, b trozo) int { return cmp.Compare(b.tiene, a.tiene) })
	const entre = "\n[…]\n"
	var usa []int
	for _, t := range ts {
		junto := slices.ContainsFunc(usa, func(d int) bool { return max(d-t.desde, t.desde-d) < ventana })
		if !junto && (len(usa)+1)*(ventana+len([]rune(entre))) <= letras {
			usa = append(usa, t.desde)
		}
	}
	slices.Sort(usa)
	out := make([]string, len(usa))
	for i, d := range usa {
		out[i] = enteras(r, d, min(len(r), d+ventana))
	}
	return strings.Join(out, entre)
}

// enteras quita las palabras partidas de los bordes, que nadie podría citar.
func enteras(r []rune, desde, hasta int) string {
	blanco := func(i int) bool { return i < 0 || i >= len(r) || strings.ContainsRune(" \n\t\u00a0", r[i]) }
	a, b := desde, hasta
	for a < b && !blanco(a-1) {
		a++
	}
	for b > a && !blanco(b) {
		b--
	}
	return strings.TrimSpace(string(r[a:b]))
}
