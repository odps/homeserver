package asistente

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// Seudónimos: los datos personales no llegan al modelo. Teléfonos,
// direcciones, correos, IBAN, tarjetas, DNI/NIE, matrículas, cumpleaños y
// enlaces de Maps se cambian por etiquetas («TEL_1», «DIR_2:Madrid»,
// «EMAIL_3»…) en lo que escribe la persona y en lo que devuelven las
// herramientas. El valor queda en la tabla pseudonyms, cifrado. Al llamar a
// una herramienta y al contestar por Telegram se pone de vuelta el dato real;
// en el historial se guardan las etiquetas. A lo que sale del servidor (buscar
// en internet, abrir una página) no se le pone nunca el dato: salida.go.
//
// Los nombres de personas no se tocan (decisión del 02-11-2026): sin ellos el
// asistente escribe mucho peor. Tampoco se detectan direcciones dentro de un
// texto libre (un correo que diga «en la calle Mayor 3»): solo en los campos
// de las herramientas que lo son y, una vez vistas ahí, en cualquier texto.

const sealPseudonym = "asistente/pseudonyms"

// Campos de las herramientas que son datos personales, por su nombre JSON.
// «valor» hereda el tipo de su lista (contactos: telefonos[].valor…).
var piiFields = map[string]string{
	"lugar": "DIR", "direccion": "DIR", "direcciones": "DIR", "casa": "DIR", "origen": "DIR", "destino": "DIR",
	"telefono": "TEL", "telefonos": "TEL", "correos": "EMAIL", "correo": "EMAIL", "email": "EMAIL",
	"mapa": "ENLACE", "ruta": "ENLACE", "cumpleanos": "CUMPLE",
	"numero": "DOC", // números de documento (papeles) y de seguimiento (envíos)
	// Dossier (MCP en inglés): el contacto del perfil y de sus referencias.
	"phone": "TEL", "address": "DIR", "date_of_birth": "CUMPLE",
	"linkedin": "ENLACE", "website": "ENLACE", "github_url": "ENLACE", "portfolio_url": "ENLACE",
}

// pseudonyms cambia datos por etiquetas y al revés, para una conversación.
// Sin base de datos (resúmenes internos), las etiquetas viven en memoria.
type pseudonyms struct {
	mu sync.Mutex // solo lo toma llama: varias herramientas a la vez

	st      store
	chat    int64
	memory  bool
	byLabel map[string]string // etiqueta → valor
	byValue map[string]string // tipo + valor normalizado → etiqueta

	// Los datos con etiqueta, para taparlos también donde no se reconocen por
	// su forma: la herramienta que recibe una dirección la suele repetir en un
	// texto («nota guardada: …») o en un error.
	loaded bool
	known  []knownValue // de más largo a más corto

	// uuids: lo que se está mirando viene de una app con operaciones, donde los ids son
	// UUID. Uno de cada treinta lleva dentro algo que parece un teléfono.
	uuids bool

	// publico: lo que se mira son artículos y páginas de internet, no cosas de una persona. Un
	// año con unas siglas detrás («1912 RMS») o una cantidad de nueve cifras no se tapan.
	publico bool
}

func newPseudonyms(st store, chat int64, memory bool) *pseudonyms {
	return &pseudonyms{st: st, chat: chat, memory: memory, byLabel: map[string]string{}, byValue: map[string]string{}}
}

func normalize(kind, value string) string {
	switch kind {
	case "TEL", "TARJETA", "IBAN":
		return strings.Map(func(r rune) rune {
			if unicode.IsDigit(r) || unicode.IsUpper(r) {
				return r
			}
			return -1
		}, strings.ToUpper(value))
	case "EMAIL": // «a-b@…» y «ab@…» son de personas distintas
		return strings.ToUpper(strings.TrimSpace(value))
	case "DNI", "MATRICULA":
		return strings.ToUpper(strings.NewReplacer(" ", "", "-", "", ".", "").Replace(value))
	}
	return strings.TrimSpace(value)
}

// label devuelve la etiqueta de un dato (la misma para el mismo dato).
func (p *pseudonyms) label(ctx context.Context, kind, value string) (string, error) {
	key := kind + "\x00" + normalize(kind, value)
	if l, ok := p.byValue[key]; ok {
		return l, nil
	}
	var l string
	if p.memory {
		n := 1
		for _, have := range p.byValue {
			if strings.HasPrefix(have, kind+"_") {
				n++
			}
		}
		l = fmt.Sprintf("%s_%d", kind, n)
	} else {
		vk := p.st.box.Token("seudonimo", key)
		var err error
		for try := 0; try < 3; try++ {
			err = p.st.db.QueryRow(ctx, `INSERT INTO pseudonyms (chat_id, label, kind, value_key, sealed)
				VALUES ($1, $2 || '_' || (SELECT coalesce(max(split_part(label, '_', 2)::int), 0) + 1 FROM pseudonyms
					WHERE chat_id = $1 AND kind = $2), $2, $3, $4)
				ON CONFLICT (chat_id, value_key) DO UPDATE SET used_at = now()
				RETURNING label`, p.chat, kind, vk, p.st.box.SealString(sealPseudonym, value)).Scan(&l)
			if err == nil {
				break
			}
		}
		if err != nil {
			return "", err
		}
	}
	p.byValue[key], p.byLabel[l] = l, value
	p.remember(kind, value)
	return l, nil
}

func (p *pseudonyms) remember(kind, value string) {
	if k := (knownValue{kind, value}); k.recognizable() && !slices.Contains(p.known, k) {
		p.known = append(p.known, k)
		sortKnown(p.known)
	}
}

// load trae los datos que ya tienen etiqueta en este chat (duran un mes).
// Si la base falla no hay nada que traer: label tampoco podrá guardar y
// tag tapa el dato sin número.
func (p *pseudonyms) load(ctx context.Context) {
	if p.loaded || p.memory {
		return
	}
	p.loaded = true
	rows, err := p.st.db.Query(ctx, `SELECT kind, sealed FROM pseudonyms WHERE chat_id = $1`, p.chat)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var k knownValue
		var sealed []byte
		if rows.Scan(&k.kind, &sealed) != nil {
			return
		}
		if k.value, err = p.st.box.OpenString(sealPseudonym, sealed); err == nil && k.recognizable() {
			p.known = append(p.known, k)
		}
	}
	sortKnown(p.known)
}

// value devuelve el dato de una etiqueta.
func (p *pseudonyms) value(ctx context.Context, label string) (string, bool) {
	if v, ok := p.byLabel[label]; ok {
		return v, true
	}
	if p.memory {
		return "", false
	}
	var sealed []byte
	err := p.st.db.QueryRow(ctx, `UPDATE pseudonyms SET used_at = now() WHERE chat_id = $1 AND label = $2 RETURNING sealed`,
		p.chat, label).Scan(&sealed)
	if err != nil {
		return "", false
	}
	v, err := p.st.box.OpenString(sealPseudonym, sealed)
	if err != nil {
		return "", false
	}
	p.byLabel[label] = v
	return v, true
}

// tag es la etiqueta tal como la ve el modelo, con una pista si la hay.
func (p *pseudonyms) tag(ctx context.Context, kind, value string) string {
	l, err := p.label(ctx, kind, value)
	if err != nil {
		return "«" + kind + "»" // sin poder guardarlo, mejor perderlo que enseñarlo
	}
	if kind == "DIR" {
		if h := cityHint(value); h != "" {
			return "«" + l + ":" + h + "»"
		}
	}
	return "«" + l + "»"
}

// cityHint es la localidad de una dirección («Calle Mayor 3, 28013 Madrid» →
// «Madrid»), para que el modelo sepa por dónde cae sin ver la dirección.
func cityHint(addr string) string {
	parts := strings.Split(addr, ",")
	if len(parts) < 2 {
		return ""
	}
	// Solo un nombre, con su código postal como mucho: lo que lleve otra cosa
	// puede ser el piso, la calle o un teléfono.
	last := strings.TrimSpace(rePostcode().ReplaceAllString(strings.TrimSpace(parts[len(parts)-1]), ""))
	if !rePlace().MatchString(last) || reStreet().MatchString(last) {
		return ""
	}
	return last
}

var (
	rePostcode = lazyRe(`^\d{5}\b|\b\d{5}$`)
	rePlace    = lazyRe(`^\p{L}[\p{L} .'’·/()-]{0,29}$`)
	reStreet   = lazyRe(`(?i)^(?:calle|c|cl|carrer|avda?|avenida|avinguda|av|plaza|plaça|pza|paseo|passeig|camino|camí|carretera|ctra|ronda|travesía|urbanización|urb|piso|puerta|escalera|esc|bajo)(?:[^\p{L}]|$)`)
)

// hideText cambia por etiquetas lo que se reconoce en un texto libre: los
// datos que ya tienen una y los que se conocen por su forma.
func (p *pseudonyms) hideText(ctx context.Context, s string) string {
	if p.uuids && reUUID().MatchString(s) {
		return s
	}
	p.load(ctx)
	s = replaceKnown(s, slices.Clone(p.known), func(k knownValue) string { return p.tag(ctx, k.kind, k.value) })
	tag := func(kind string) func(string) string {
		return func(m string) string { return p.tag(ctx, kind, m) }
	}
	match := func(re *regexp.Regexp, kind string, ok func(string) bool) {
		s = outsideTags(s, func(s string) string {
			return re.ReplaceAllStringFunc(s, func(m string) string {
				if ok != nil && !ok(m) {
					return m
				}
				return p.tag(ctx, kind, m)
			})
		})
	}
	match(reMaps(), "ENLACE", nil)
	match(reEmail(), "EMAIL", nil)
	s = outsideTags(s, func(s string) string { return replaceIBAN(s, tag("IBAN")) })
	s = outsideTags(s, func(s string) string { return replaceDigits(s, luhn, cardAt, tag("TARJETA")) })
	match(reDNI(), "DNI", validDNI)
	whole, at := phoneLike, phoneAt
	if p.publico {
		whole, at = func(string) bool { return false }, phonePrefixedAt
	} else {
		match(rePlate(), "MATRICULA", nil)
	}
	return outsideTags(s, func(s string) string {
		return outsideISIN(s, func(s string) string { return replaceDigits(s, whole, at, tag("TEL")) })
	})
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// phoneLike: un móvil o fijo de España (9 cifras que empiezan por 6-9) o un
// número internacional con prefijo; así no se confunde con fechas o importes.
func phoneLike(m string) bool {
	d := digits(m)
	t := strings.TrimSpace(m)
	if strings.HasPrefix(t, "+") || strings.HasPrefix(t, "00") {
		return len(d) >= 9 && len(d) <= 15
	}
	if len(d) == 11 && strings.HasPrefix(d, "34") {
		d = d[2:]
	}
	return len(d) == 9 && strings.ContainsRune("6789", rune(d[0]))
}

func luhn(m string) bool {
	d := digits(m)
	if len(d) < 13 || len(d) > 19 {
		return false
	}
	return luhnSum(d)%10 == 0
}

// luhnSum es la suma de control de una tira de cifras.
func luhnSum(d string) int {
	sum := 0
	for i := len(d) - 1; i >= 0; i-- {
		n := int(d[i] - '0')
		if (len(d)-1-i)%2 == 1 {
			if n *= 2; n > 9 {
				n -= 9
			}
		}
		sum += n
	}
	return sum
}

func validIBAN(m string) bool {
	s := strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(m))
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	var b strings.Builder
	for _, r := range s[4:] + s[:4] {
		if r >= 'A' && r <= 'Z' {
			fmt.Fprintf(&b, "%d", r-'A'+10)
		} else {
			b.WriteRune(r)
		}
	}
	n, ok := new(big.Int).SetString(b.String(), 10)
	return ok && new(big.Int).Mod(n, big.NewInt(97)).Int64() == 1
}

func validDNI(m string) bool {
	s := strings.ToUpper(strings.NewReplacer("-", "", ".", "", " ", "").Replace(m))
	if strings.Contains(m, " ") && !strings.HasSuffix(m, s[len(s)-1:]) {
		return false // «12345678 a las…»
	}
	num := strings.NewReplacer("X", "0", "Y", "1", "Z", "2").Replace(s[:len(s)-1])
	n, ok := new(big.Int).SetString(num, 10)
	return ok && "TRWAGMYFPDXBNJZSQVHLCKE"[new(big.Int).Mod(n, big.NewInt(23)).Int64()] == s[len(s)-1]
}

// hideJSON oculta los datos de lo que devuelve una herramienta: por el
// nombre del campo y, en todos los textos, por lo que se reconoce. Hay que
// darle el resultado entero: recortado ya no es JSON y se perderían los campos.
func (p *pseudonyms) hideJSON(ctx context.Context, s string) string {
	vals, ok := decodeJSON(s)
	if !ok {
		return p.hideText(ctx, s)
	}
	p.load(ctx)
	before := len(p.known)
	hidden := p.hideValue(ctx, vals, "").([]any)
	if len(p.known) > before {
		// Una dirección que se ha conocido por su campo puede estar también en
		// un texto que ya se había mirado.
		hidden = p.hideValue(ctx, hidden, "").([]any)
	}
	out := make([]string, len(hidden))
	for i, v := range hidden {
		b, err := json.Marshal(v)
		if err != nil {
			return p.hideText(ctx, s)
		}
		out[i] = string(b)
	}
	return strings.Join(out, "\n")
}

// decodeJSON lee uno o varios objetos o listas seguidos (una herramienta MCP
// puede contestar en varios trozos). Lo demás es texto.
func decodeJSON(s string) ([]any, bool) {
	if t := strings.TrimSpace(s); !strings.HasPrefix(t, "{") && !strings.HasPrefix(t, "[") {
		return nil, false
	}
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber() // un id largo no puede salir redondeado
	var out []any
	for {
		var v any
		err := d.Decode(&v)
		if errors.Is(err, io.EOF) {
			return out, true
		}
		if err != nil {
			return nil, false
		}
		switch v.(type) {
		case map[string]any, []any:
			out = append(out, v)
		default:
			return nil, false
		}
	}
}

func (p *pseudonyms) hideValue(ctx context.Context, v any, kind string) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			sub := piiFields[k]
			if k == "valor" {
				sub = kind
			}
			out[p.hideText(ctx, k)] = p.hideValue(ctx, val, sub)
		}
		return out
	case []any:
		for i, val := range x {
			x[i] = p.hideValue(ctx, val, kind)
		}
		return x
	case string:
		// Un lugar sin números («Oficina», «Club») no es una dirección.
		if x != "" && kind != "" && reHidden().FindString(x) != x && (kind != "DIR" || strings.IndexFunc(x, unicode.IsDigit) >= 0) {
			return p.tag(ctx, kind, x)
		}
		return p.hideJSON(ctx, x) // un texto puede ser a su vez JSON
	case json.Number:
		if kind == "TEL" && phoneLike(x.String()) {
			return p.tag(ctx, kind, x.String())
		}
	}
	return v
}

// reveal pone los datos reales en lugar de las etiquetas que conozca.
func (p *pseudonyms) reveal(ctx context.Context, s string) string {
	return reLabel().ReplaceAllStringFunc(s, func(m string) string {
		sub := reLabel().FindStringSubmatch(m)
		l := sub[1] + sub[2]
		if v, ok := p.value(ctx, l); ok {
			return v
		}
		return m
	})
}

// revealJSON hace reveal en los textos de unos argumentos JSON.
func (p *pseudonyms) revealJSON(ctx context.Context, s string) string {
	vals, ok := decodeJSON(s)
	if !ok || len(vals) != 1 {
		return s
	}
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			for k, val := range x {
				x[k] = walk(val)
			}
		case []any:
			for i, val := range x {
				x[i] = walk(val)
			}
		case string:
			return p.reveal(ctx, x)
		}
		return v
	}
	b, err := json.Marshal(walk(vals[0]))
	if err != nil {
		return s
	}
	return string(b)
}

// prunePseudonyms borra las etiquetas que no se usan desde hace un mes (lo
// mismo que dura la conversación guardada).
func (s store) prunePseudonyms(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `DELETE FROM pseudonyms WHERE used_at < $1`, time.Now().Add(-keepTurns))
	return err
}
