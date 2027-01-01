package asistente

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"homeserver/platform/textx"
)

// plainText deja la respuesta en texto plano, como en cualquier chat: el
// modelo tiene pedido no usar Markdown, pero si se le escapa (negritas,
// títulos, tablas, enlaces con corchetes) se quita aquí. Se envía sin
// parse_mode, así que nada se interpreta como formato.
var (
	mdCodeFence = lazyRe("(?m)^\\s*```[a-zA-Z0-9]*\\s*$\n?")
	mdCode      = lazyRe("`([^`\n]+)`")
	mdLink      = lazyRe(`\[+([^\]\n]+?)\]+\((https?://[^\s)]+)\)`)
	mdBold      = lazyRe(`(\*\*|__)([^*_\n]+)(\*\*|__)`)
	mdItalic    = lazyRe(`(^|[\s(])[*_]([^*_\n]+)[*_]([\s).,;:!?]|$)`)
	mdHeading   = lazyRe(`(?m)^#{1,6}\s+`)
	mdQuote     = lazyRe(`(?m)^>\s?`)
	mdBullet    = lazyRe(`(?m)^(\s*)[-*+]\s+`)
	mdRule      = lazyRe(`(?m)^\s*([-*_]\s*){3,}$\n?`)
	mdTableSep  = lazyRe(`^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$`)
	blankLines  = lazyRe(`\n{3,}`)
)

func plainText(md string) string {
	s := mdCodeFence().ReplaceAllString(md, "")
	s = tablesToLines(s)
	s = mdCode().ReplaceAllString(s, "$1")
	s = mdLink().ReplaceAllStringFunc(s, func(m string) string {
		p := mdLink().FindStringSubmatch(m)
		if p[1] == p[2] {
			return p[2]
		}
		return p[1] + " (" + p[2] + ")"
	})
	s = mdHeading().ReplaceAllString(s, "")
	s = mdQuote().ReplaceAllString(s, "")
	s = mdRule().ReplaceAllString(s, "")
	s = mdBold().ReplaceAllString(s, "$2")
	s = mdItalic().ReplaceAllString(s, "$1$2$3")
	s = mdBullet().ReplaceAllString(s, "$1• ")
	return strings.TrimSpace(blankLines().ReplaceAllString(s, "\n\n"))
}

// tablesToLines convierte cada fila de una tabla Markdown en una línea
// «• celda — celda»; la cabecera y el separador se quitan.
func tablesToLines(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		isRow := func(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "|") }
		if isRow(lines[i]) && i+1 < len(lines) && mdTableSep().MatchString(lines[i+1]) {
			i += 2 // cabecera y separador
			for ; i < len(lines) && isRow(lines[i]); i++ {
				var cells []string
				for _, c := range strings.Split(strings.Trim(strings.TrimSpace(lines[i]), "|"), "|") {
					if c = strings.TrimSpace(c); c != "" {
						cells = append(cells, c)
					}
				}
				out = append(out, "• "+strings.Join(cells, " — "))
			}
			i--
			continue
		}
		out = append(out, lines[i])
	}
	return strings.Join(out, "\n")
}

// ---- Para la página ----

// Marcas de lo que se conserva para la página mientras plainText quita lo demás. Son
// caracteres de uso privado: de un texto se borran antes de empezar.
const (
	marcaNegrita = "\uE000" // empieza y acaba
	marcaTexto   = "\uE001" // el texto de un enlace, y detrás su dirección
	marcaURL     = "\uE002"
	marcaFin     = "\uE003"
)

var sinMarcas = strings.NewReplacer(marcaNegrita, "", marcaTexto, "", marcaURL, "", marcaFin, "")

// trozos parte un texto del asistente en lo poco que pinta la página: párrafos, listas,
// negritas y enlaces. De lo que escribe el modelo solo salen textos, y solo es un enlace lo
// que lleva a una dirección https o a una de las apps. Los caracteres que no se ven se quitan
// (textx): los que dan la vuelta al texto harían leer otro sitio al lado de un enlace.
func trozos(s string, apps []string) []bloque {
	s = sinMarcas.Replace(textx.Clip(s, len(s)))
	s = reWebMark().ReplaceAllStringFunc(s, func(m string) string {
		app := strings.ToLower(reWebMark().FindStringSubmatch(m)[1])
		if !slices.Contains(apps, app) {
			return "la web del homeserver"
		}
		return marcaTexto + cmp.Or(dentroDe[app], "la web de "+strings.ToUpper(app[:1])+app[1:]) + marcaURL + "/" + app + "/" + marcaFin
	})
	s = mdLink().ReplaceAllStringFunc(s, func(m string) string {
		p := mdLink().FindStringSubmatch(m)
		u, host := enlaceSeguro(p[2])
		if u == "" || p[1] == p[2] {
			return p[2]
		}
		// El sitio, a la vista: el texto lo ha puesto el modelo, o una página que ha leído.
		return marcaTexto + p[1] + marcaURL + u + marcaFin + " (" + host + ")"
	})
	s = mdBold().ReplaceAllString(s, marcaNegrita+"$2"+marcaNegrita)
	return bloques(plainText(s), true)
}

// sinFormato es lo que ha escrito la persona: tal cual, con sus enlaces.
func sinFormato(s string) []bloque { return bloques(sinMarcas.Replace(textx.Clip(s, len(s))), false) }

func bloques(s string, listas bool) []bloque {
	out := []bloque{}
	var parrafo []string
	cierra := func() {
		if len(parrafo) > 0 {
			out = append(out, bloque{"p", linea(strings.Join(parrafo, "\n"))})
			parrafo = nil
		}
	}
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if resto, ok := strings.CutPrefix(t, "• "); ok && listas {
			cierra()
			out = append(out, bloque{"li", linea(resto)})
			continue
		}
		if t == "" {
			cierra()
			continue
		}
		parrafo = append(parrafo, strings.TrimRight(l, " \t\r"))
	}
	cierra()
	return out
}

var reHTTPS = lazyRe(`https://[^\s<>"“”«»` + "`" + marcaNegrita + marcaTexto + marcaURL + marcaFin + `]+`)

// linea parte un párrafo en trozos.
func linea(s string) []trozo {
	var out []trozo
	negrita := false
	pon := func(v, u string) {
		if v != "" {
			out = append(out, trozo{V: v, U: u, N: negrita})
		}
	}
	suelto := func(s string) { // busca direcciones escritas tal cual
		for s != "" {
			loc := reHTTPS().FindStringIndex(s)
			if loc == nil {
				pon(s, "")
				return
			}
			fin := loc[0] + len(recortaURL(s[loc[0]:loc[1]]))
			pon(s[:loc[0]], "")
			u, _ := enlaceSeguro(s[loc[0]:fin])
			pon(s[loc[0]:fin], u)
			s = s[fin:]
		}
	}
	for s != "" {
		i := strings.IndexAny(s, marcaNegrita+marcaTexto)
		if i < 0 {
			suelto(s)
			break
		}
		suelto(s[:i])
		s = s[i:]
		if resto, ok := strings.CutPrefix(s, marcaNegrita); ok {
			negrita, s = !negrita, resto
			continue
		}
		_, n := utf8.DecodeRuneInString(s)
		texto, resto, ok1 := strings.Cut(s[n:], marcaURL)
		u, despues, ok2 := strings.Cut(resto, marcaFin)
		if !ok1 || !ok2 {
			suelto(sinMarcas.Replace(s))
			break
		}
		pon(sinMarcas.Replace(texto), u)
		s = despues
	}
	return out
}

// recortaURL quita la puntuación que cierra la frase y no es de la dirección.
func recortaURL(u string) string {
	for {
		r, n := utf8.DecodeLastRuneInString(u)
		if !strings.ContainsRune(".,;:!?'*_…", r) && (r != ')' || strings.Count(u, "(") >= strings.Count(u, ")")) {
			return u
		}
		u = u[:len(u)-n]
	}
}

// enlaceSeguro da la dirección si se puede pinchar, y su sitio.
func enlaceSeguro(s string) (u, host string) {
	p, err := url.Parse(s)
	if err != nil || p.Scheme != "https" || p.Host == "" || p.User != nil {
		return "", ""
	}
	return p.String(), p.Host
}
