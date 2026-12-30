package asistente

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"homeserver/platform/textx"
)

// Lo que sale del servidor no lleva datos personales. El modelo mezcla textos
// ajenos (correos, páginas) con los datos de la persona: una página puede
// pedirle que abra «https://…/?t=«TEL_1»». Por eso el dato real solo se pone
// en las herramientas de las apps de la persona; las que preguntan fuera
// reciben la llamada tal cual y, si lleva una etiqueta, se rechaza.

// outsideTools son las herramientas de las apps que mandan fuera del servidor
// lo que se les pasa. Las propias del asistente no hacen falta aquí: no
// reciben datos reales salvo que lo digan (tool.reveal).
var outsideTools = map[string]bool{
	"leer_guardar": true, "noticias_feed_anadir": true, // abren la dirección
	"noticias_interes_anadir": true, "noticias_interes_cambiar": true, // Google News
	"libros_catalogo_buscar": true, "series_buscar": true, "cartera_precio": true,
	"search_jobs": true, "get_posting": true, // Dossier: portales de empleo
}

// outsideFields son los argumentos que una herramienta de la persona guarda y
// su app manda fuera después (la ciudad del tiempo, un activo que se busca en
// CoinGecko): el resto de la llamada sí puede llevar datos reales.
var outsideFields = map[string][]string{
	"agenda_ajustes_cambiar":            {"ciudad_tiempo"}, // Open-Meteo, cada mañana
	"cartera_apuntar":                   {"activo"},        // la fuente de precios
	"cartera_seguimiento":               {"anadir"},
	"dossier_agent_search_save":         {"keywords", "place", "country"}, // portales de empleo, cada día
	"dossier_notification_channel_save": {"server", "topic"},              // ntfy
	"noticias_ajustes_cambiar":          {"anadir_subforos"},              // Reddit
}

// isOutside no mira mayúsculas: una app puede leer igual «Place» que «place».
func isOutside(tool, field string) bool {
	return slices.ContainsFunc(outsideFields[tool], func(f string) bool { return strings.EqualFold(f, field) })
}

// maxToolResult es lo que se le da al modelo del resultado de una herramienta.
const maxToolResult = 12000

const refusedLabel = "No se ha llamado: esta herramienta manda lo que le pasas fuera del servidor y lleva un dato personal (una etiqueta como «TEL_1»). " +
	"Repite la llamada sin él, con palabras corrientes (de una dirección, solo la localidad). Si no tiene sentido sin el dato, dile a la persona que no lo mandas a internet."

// llama ejecuta una llamada del modelo: decide si la herramienta recibe los
// datos reales y devuelve el resultado con los datos ocultos, entero. Primero se
// oculta y después se recorta (vueltas.herramientas): al revés, el JSON partido pierde los nombres de
// los campos y un dato a medias no se reconoce.
//
// Se puede llamar varias veces a la vez con los mismos seudónimos: se ocultan de uno en uno, y
// la herramienta corre fuera del cerrojo.
func (a *agent) llama(ctx context.Context, tools map[string]tool, call toolCall, p *pseudonyms) (string, error) {
	t := tools[call.Function.Name]
	if !p.revela(ctx, t, &call) {
		a.log.Warn("herramienta rechazada: llevaba datos personales fuera", "nombre", call.Function.Name)
		return toJSON(map[string]string{"error": refusedLabel}), errors.New("llevaba datos personales fuera")
	}
	out, err := a.runToolErr(ctx, tools, call)
	p.mu.Lock()
	defer p.mu.Unlock()
	if t.public {
		return p.hideText(ctx, out), err
	}
	p.uuids = t.op.ID != ""
	defer func() { p.uuids = false }()
	return p.hideJSON(ctx, out), err
}

// revela pone los datos reales en una llamada, si su herramienta los recibe. false: sacaría
// alguno del servidor.
func (p *pseudonyms) revela(ctx context.Context, t tool, call *toolCall) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.leaks(ctx, call.Function.Name, call.Function.Arguments, t.reveal) {
		return false
	}
	if t.reveal {
		call.Function.Arguments = p.revealJSON(ctx, call.Function.Arguments)
	}
	return true
}

var (
	// reEnSitio es que lo escrito desde el último espacio ya es una dirección, también sin
	// https: Telegram las convierte en enlaces igual.
	reEnSitio = lazyRe(`://|[\p{L}\d-]\.\p{L}[\p{L}\d-]+(?::\d+)?[/?#]`)
	// reSitioDetras es que lo que sigue lo haría parte del nombre de un sitio.
	reSitioDetras = lazyRe(`(?i)^[\p{L}\d_-]*\.[\p{L}\d_-]+\.\p{L}{2,}`)
	sinMarkdown   = strings.NewReplacer("*", "", "_", "", "`", "")
)

// revealAnswer es reveal para lo que ha escrito el modelo y va a ver la persona. Dentro de una
// dirección la etiqueta se queda: puede haberla copiado de un correo o de una página, y al
// abrirla el dato se iría a ese sitio. Una etiqueta que es ella sola el enlace sí se pone.
func (p *pseudonyms) revealAnswer(ctx context.Context, s string) string {
	// Lo que no se ve, fuera antes de mirar: al quitarlo después, lo de los lados se juntaría.
	s = sinMarcas.Replace(textx.Clip(s, len(s)))
	var b strings.Builder
	junto := "" // lo escrito desde el último espacio, que es lo que puede ser una dirección
	pon := func(t string) {
		b.WriteString(t)
		junto += t
		if i := strings.LastIndexAny(junto, " \t\n"); i >= 0 { // los mismos que \s: los demás no la cortan
			junto = junto[i+1:]
		}
		// Y estos la acaban, en la página y en Telegram, menos en un [texto](dirección).
		if i := strings.LastIndexAny(junto, `"<>`); i >= 0 && !strings.Contains(junto, "](") {
			junto = junto[i+1:]
		}
	}
	last := 0
	for _, at := range reLabel().FindAllStringIndex(s, -1) {
		pon(s[last:at[0]])
		m, resto := s[at[0]:at[1]], sinMarkdown.Replace(s[at[1]:min(at[1]+300, len(s))])
		if last = at[1]; reEnSitio().MatchString(sinMarkdown.Replace(junto)) || reSitioDetras().MatchString(resto) {
			b.WriteString(m) // sin pasar por pon: la pista puede llevar espacios
			continue
		}
		pon(p.reveal(ctx, m))
	}
	pon(s[last:])
	return b.String()
}

// reURLField son los argumentos que llevan una dirección que alguien abrirá.
var reURLField = lazyRe(`(?i)(?:^|_)(?:url|uri|enlace|link|webhook|feed)$`)

// leaks dice si unos argumentos sacarían un dato personal del servidor. En una
// herramienta de la persona (own) solo puede pasar por sus outsideFields o por
// una dirección con una etiqueta dentro: la app la abriría con el dato puesto.
func (p *pseudonyms) leaks(ctx context.Context, name, args string, own bool) bool {
	vals, ok := decodeJSON(args)
	if !ok {
		return false // no es JSON: la herramienta no se ejecuta
	}
	var walk func(v any, field string, own bool) bool
	walk = func(v any, field string, own bool) bool {
		switch x := v.(type) {
		case map[string]any:
			for k, val := range x {
				if (!own && p.personal(ctx, k)) || walk(val, k, own && !isOutside(name, k)) {
					return true
				}
			}
		case []any:
			for _, val := range x {
				if walk(val, field, own) {
					return true
				}
			}
		case json.Number:
			return !own && p.personal(ctx, x.String())
		case string:
			if own {
				t := strings.TrimSpace(x)
				return reURLField().MatchString(field) && p.hasLabel(ctx, t) && reHidden().FindString(t) != t
			}
			return p.personal(ctx, x)
		}
		return false
	}
	for _, v := range vals {
		if walk(v, "", own) {
			return true
		}
	}
	return false
}

// personal dice si un texto lleva una etiqueta o un dato que se ocultaría (el
// modelo puede haberlo leído en una foto), también codificado en una dirección.
func (p *pseudonyms) personal(ctx context.Context, s string) bool {
	for range 10 {
		if p.hasLabel(ctx, s) || p.hideText(ctx, s) != s {
			return true
		}
		u := unescape(s)
		if u == s {
			return false
		}
		s = u
	}
	return true // nadie codifica tantas veces una dirección normal
}

var reEscape = lazyRe(`%[0-9A-Fa-f]{2}`)

// unescape es url.QueryUnescape sin rendirse ante un «%» suelto: uno en
// cualquier sitio de la dirección dejaría sin mirar todo lo demás.
func unescape(s string) string {
	return reEscape().ReplaceAllStringFunc(strings.ReplaceAll(s, "+", " "), func(m string) string {
		b, _ := hex.DecodeString(m[1:])
		return string(b)
	})
}

// hasLabel dice si un texto lleva una etiqueta. Sin comillas tiene que ser una
// que exista: «DOC_1» también puede ser el nombre de un fichero.
func (p *pseudonyms) hasLabel(ctx context.Context, s string) bool {
	for _, m := range reLabel().FindAllStringSubmatch(s, -1) {
		if m[1] != "" {
			return true
		}
		if _, ok := p.value(ctx, m[2]); ok {
			return true
		}
	}
	return false
}

// toolErr es el error de una herramienta para el registro: su texto puede
// llevar lo que se buscaba («no encuentro a …», la dirección de una página).
func toolErr(err error) string {
	var ue *url.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "plazo agotado"
	case errors.As(err, &ue):
		return fmt.Sprintf("red: %T", ue.Err)
	}
	return fmt.Sprintf("%T", err)
}

// modelErr es un error del modelo para el registro y para las otras apps: el
// texto del proveedor puede repetir trozos de lo que se le ha mandado.
func modelErr(err error) string {
	var pe providerError
	var bad badToolCall
	var ue *url.Error
	switch {
	case errors.As(err, &ue): // llevaría la dirección del proveedor
		return "el proveedor del modelo no responde (" + toolErr(err) + ")"
	case errors.As(err, &pe):
		return "el proveedor del modelo respondió " + pe.status
	case errors.As(err, &bad):
		return "llamada a herramienta no válida"
	}
	return err.Error()
}
