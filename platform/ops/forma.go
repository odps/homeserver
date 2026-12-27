package ops

import (
	"bytes"
	"encoding"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"

	"homeserver/platform/textx"
)

// shape es la forma en JSON de una entrada o una salida: qué campos tiene, cuáles hacen
// falta y qué cambia para el modelo. Se calcula una vez, al registrar la operación.
type shape struct {
	kind   shapeKind
	fields []field // de un objeto
	elem   *shape  // de una lista o de un mapa
}

type shapeKind uint8

const (
	leaf shapeKind = iota
	object
	list
	dict
)

type field struct {
	name     string
	required bool // sin omitempty ni omitzero
	hidden   bool // agent:"-", o rev: el modelo no lo ve
	cents    bool // x_cents: para el modelo, x_eur
	of       *shape
}

const (
	centsSuffix = "_cents"
	eurSuffix   = "_eur"
	maxCents    = 1e13
	maxFields   = 64 // los que caben en la marca de los vistos (walkIn)
)

func (f *field) agentName() string {
	if f.cents {
		return strings.TrimSuffix(f.name, centsSuffix) + eurSuffix
	}
	return f.name
}

func (s *shape) find(name string, agent bool) int {
	for i := range s.fields {
		f := &s.fields[i]
		if agent && !f.hidden && f.agentName() == name || !agent && f.name == name {
			return i
		}
	}
	return -1
}

// shapeOf entra en pánico si el tipo no se puede ofrecer: es un error de quien lo escribe.
func shapeOf(t reflect.Type, seen ...reflect.Type) *shape {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	for _, m := range []reflect.Type{reflect.TypeFor[jsonv1.Marshaler](), reflect.TypeFor[json.MarshalerTo](), reflect.TypeFor[encoding.TextMarshaler]()} {
		if t.Implements(m) || reflect.PointerTo(t).Implements(m) {
			return &shape{} // time.Time y los que se escriben a su manera
		}
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			panic(fmt.Sprintf("ops: %s: los ficheros no van en una operación", t))
		}
		return &shape{kind: list, elem: shapeOf(t.Elem(), seen...)}
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			panic(fmt.Sprintf("ops: %s: la clave tiene que ser texto", t))
		}
		return &shape{kind: dict, elem: shapeOf(t.Elem(), seen...)}
	case reflect.Struct:
	case reflect.Chan, reflect.Func, reflect.Complex64, reflect.Complex128, reflect.UnsafePointer:
		panic(fmt.Sprintf("ops: %s no se puede escribir en JSON", t))
	default:
		return &shape{}
	}
	for _, s := range seen {
		if s == t {
			panic(fmt.Sprintf("ops: %s se contiene a sí mismo", t))
		}
	}
	s := &shape{kind: object}
	s.addFields(t, append(seen[:len(seen):len(seen)], t))
	return s
}

func (s *shape) addFields(t reflect.Type, seen []reflect.Type) {
	for i := range t.NumField() {
		sf := t.Field(i)
		name, opts, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if sf.Anonymous && name == "" && sf.Type.Kind() == reflect.Struct {
			s.addFields(sf.Type, seen)
			continue
		}
		if name == "-" && opts == "" || !sf.IsExported() {
			continue
		}
		if name == "" || strings.ToLower(name) != name {
			panic(fmt.Sprintf("ops: %s.%s: falta su nombre en JSON, en minúsculas", t, sf.Name))
		}
		if s.find(name, false) >= 0 {
			panic(fmt.Sprintf("ops: %s: «%s» está dos veces", t, name))
		}
		f := field{name: name, required: !strings.Contains(opts, "omitempty") && !strings.Contains(opts, "omitzero"),
			hidden: sf.Tag.Get("agent") == "-" || name == "rev" || name == "if_rev", cents: strings.HasSuffix(name, centsSuffix)}
		if f.cents {
			k := sf.Type
			if k.Kind() == reflect.Pointer {
				k = k.Elem()
			}
			if k.Kind() != reflect.Int64 {
				panic(fmt.Sprintf("ops: %s.%s: los céntimos van en un int64", t, sf.Name))
			}
		}
		if of := shapeOf(sf.Type, seen...); of.kind != leaf {
			f.of = of
		}
		s.fields = append(s.fields, f)
	}
	if len(s.fields) > maxFields {
		panic(fmt.Sprintf("ops: %s tiene más de %d campos", t, maxFields))
	}
}

// ---- Entrada ----

// read lee estricto un cuerpo y lo deja en in, que es un puntero al struct de s. Con
// agent, los nombres son los que ve el modelo y los euros pasan a céntimos: raw es lo que
// se ha leído, ya con los nombres de la API.
//
// encoding/json/v2 rechaza lo que no se ajusta al tipo, las claves repetidas y lo que
// sobra detrás. No dice qué falta, y por eso se recorre antes.
func (s *shape) read(body []byte, in any, agent bool) (raw []byte, err error) {
	dec := jsontext.NewDecoder(bytes.NewReader(body))
	raw = body
	var enc *jsontext.Encoder
	var buf bytes.Buffer
	if agent {
		enc = jsontext.NewEncoder(&buf)
	}
	if k := dec.PeekKind(); k != '{' && k != jsontext.KindInvalid {
		return nil, Invalid("", "Tiene que ser un objeto JSON.")
	}
	if err := s.walkIn(dec, enc, ""); err != nil {
		return nil, readError(err, agent)
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		return nil, Invalid("", "Sobra algo detrás del objeto JSON.")
	}
	if agent {
		raw = bytes.TrimSpace(buf.Bytes())
	}
	if err := json.Unmarshal(raw, in, json.RejectUnknownMembers(true)); err != nil {
		return nil, readError(err, agent)
	}
	return raw, nil
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// walkIn mira que no sobre ni falte nada. enc, si no es nil, es la cara del asistente: se
// escribe ahí lo mismo con los nombres de la API.
func (s *shape) walkIn(dec *jsontext.Decoder, enc *jsontext.Encoder, path string) error {
	agent := enc != nil
	put := func(t jsontext.Token) error {
		if !agent {
			return nil
		}
		return enc.WriteToken(t)
	}
	switch k := dec.PeekKind(); {
	case s != nil && s.kind == object && k == '{', s != nil && s.kind == dict && k == '{':
		tok, err := dec.ReadToken()
		if err == nil {
			err = put(tok)
		}
		if err != nil {
			return err
		}
		var seen uint64
		for dec.PeekKind() != '}' {
			tok, err := dec.ReadToken()
			if err != nil {
				return err
			}
			name := tok.String()
			here := join(path, name)
			if s.kind == dict {
				if err := put(jsontext.String(name)); err != nil {
					return err
				}
				if err := s.elem.walkItem(dec, enc, here); err != nil {
					return err
				}
				continue
			}
			i := s.find(name, agent)
			if i < 0 {
				return Invalid(shorten(here), "No conozco el campo «"+shorten(here)+"».")
			}
			f := &s.fields[i]
			if err := put(jsontext.String(f.name)); err != nil {
				return err
			}
			if k := dec.PeekKind(); k == 'n' && f.required {
				return missing(here)
			} else if agent && f.cents && k != 'n' {
				c, err := readEuros(dec, here)
				if err != nil {
					return err
				}
				if err := put(jsontext.Int(c)); err != nil {
					return err
				}
			} else if err := f.of.walkIn(dec, enc, here); err != nil {
				return err
			}
			seen |= 1 << i
		}
		if s.kind == object {
			for i := range s.fields {
				if f := &s.fields[i]; f.required && seen&(1<<i) == 0 {
					name := f.name
					if agent {
						name = f.agentName()
					}
					return missing(join(path, name))
				}
			}
		}
		if tok, err = dec.ReadToken(); err != nil {
			return err
		}
		return put(tok)
	case s != nil && s.kind == list && k == '[':
		tok, err := dec.ReadToken()
		if err == nil {
			err = put(tok)
		}
		if err != nil {
			return err
		}
		for i := 0; dec.PeekKind() != ']'; i++ {
			if err := s.elem.walkItem(dec, enc, join(path, strconv.Itoa(i))); err != nil {
				return err
			}
		}
		if tok, err = dec.ReadToken(); err != nil {
			return err
		}
		return put(tok)
	}
	// Un valor suelto, o uno que no es de su tipo: eso lo dice luego json.Unmarshal.
	v, err := dec.ReadValue()
	if err != nil || !agent {
		return err
	}
	return enc.WriteValue(v)
}

// walkItem es walkIn dentro de una lista o de un mapa, donde un null pasaría por un objeto
// vacío, con todo lo obligatorio sin poner.
func (s *shape) walkItem(dec *jsontext.Decoder, enc *jsontext.Encoder, path string) error {
	if dec.PeekKind() == 'n' {
		return missing(path)
	}
	return s.walkIn(dec, enc, path)
}

func readEuros(dec *jsontext.Decoder, path string) (int64, error) {
	path = shorten(path)
	if dec.PeekKind() != '0' {
		if err := dec.SkipValue(); err != nil {
			return 0, err // ni siquiera es JSON
		}
		return 0, Invalid(path, "«"+path+"» tiene que ser un número, en euros.")
	}
	tok, err := dec.ReadToken()
	if err != nil {
		return 0, err
	}
	v, err := tok.Float()
	if c := math.Round(v * 100); err == nil && math.Abs(c) <= maxCents { // NaN no lo cumple
		return int64(c), nil
	}
	return 0, Invalid(path, "«"+path+"» no es un importe que valga.")
}

func missing(path string) error {
	path = shorten(path)
	return Invalid(path, "Falta «"+path+"».")
}

// shorten: el nombre de un campo que no existe, y el de cada cosa de un mapa, lo escribe quien
// llama.
func shorten(path string) string { return textx.Line(path, 60) }

// readError dice en español qué le pasa a un cuerpo. El texto de Go no sale: es en
// inglés, y lleva dentro el valor.
func readError(err error, agent bool) error {
	if own, ok := errors.AsType[*Error](err); ok {
		return own
	}
	if sem, ok := errors.AsType[*json.SemanticError](err); ok {
		path := pointerPath(sem.JSONPointer)
		if agent && strings.HasSuffix(path, centsSuffix) {
			path = strings.TrimSuffix(path, centsSuffix) + eurSuffix
		}
		return Invalid(path, "«"+path+"» tiene que ser "+typeName(sem.GoType)+".")
	}
	if syn, ok := errors.AsType[*jsontext.SyntacticError](err); ok && errors.Is(err, jsontext.ErrDuplicateName) {
		path := pointerPath(syn.JSONPointer)
		return Invalid(path, "«"+path+"» está dos veces.")
	}
	return Invalid("", "El cuerpo no es JSON, o está a medias.")
}

func pointerPath(p jsontext.Pointer) string {
	var parts []string
	for t := range p.Tokens() {
		parts = append(parts, t)
	}
	return shorten(strings.Join(parts, "."))
}

func typeName(t reflect.Type) string {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t != nil {
		switch t.Kind() {
		case reflect.String:
			return "un texto"
		case reflect.Bool:
			return "true o false"
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			return "un número entero"
		case reflect.Float32, reflect.Float64:
			return "un número"
		case reflect.Slice, reflect.Array:
			return "una lista"
		}
	}
	return "otra cosa"
}

// ---- Salida para el modelo ----

// forAgent reescribe un resultado como lo ve el modelo: sin lo que no le hace falta y con
// los céntimos en euros, escritos desde el entero.
func (s *shape) forAgent(body []byte) ([]byte, error) {
	var buf bytes.Buffer
	dec, enc := jsontext.NewDecoder(bytes.NewReader(body), jsontext.AllowInvalidUTF8(true)), jsontext.NewEncoder(&buf)
	if err := s.walkOut(dec, enc); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

func (s *shape) walkOut(dec *jsontext.Decoder, enc *jsontext.Encoder) error {
	k := dec.PeekKind()
	switch {
	case s == nil || s.kind == leaf || s.kind == list && k != '[' || s.kind != list && k != '{':
		v, err := dec.ReadValue()
		if err != nil {
			return err
		}
		return enc.WriteValue(v)
	case s.kind == list:
		if err := copyToken(dec, enc); err != nil {
			return err
		}
		for dec.PeekKind() != ']' {
			if err := s.elem.walkOut(dec, enc); err != nil {
				return err
			}
		}
		return copyToken(dec, enc)
	}
	if err := copyToken(dec, enc); err != nil {
		return err
	}
	for dec.PeekKind() != '}' {
		tok, err := dec.ReadToken()
		if err != nil {
			return err
		}
		name, of := tok.String(), s.elem
		euros := false
		if s.kind == object {
			i := s.find(name, false)
			if i < 0 {
				return fmt.Errorf("ops: el campo %q no está en su tipo", name)
			}
			f := &s.fields[i]
			if f.hidden {
				if err := dec.SkipValue(); err != nil {
					return err
				}
				continue
			}
			name, of, euros = f.agentName(), f.of, f.cents && dec.PeekKind() != 'n'
		}
		if err := enc.WriteToken(jsontext.String(name)); err != nil {
			return err
		}
		if !euros {
			if err := of.walkOut(dec, enc); err != nil {
				return err
			}
			continue
		}
		v, err := dec.ReadValue()
		if err != nil {
			return err
		}
		c, err := strconv.ParseInt(string(v), 10, 64)
		if err != nil {
			return errors.New("ops: unos céntimos que no son un entero")
		}
		if err := enc.WriteValue(euroNumber(c)); err != nil {
			return err
		}
	}
	return copyToken(dec, enc)
}

// euroNumber escribe 1250 como 12.50.
func euroNumber(c int64) jsontext.Value {
	sign, u := "", uint64(c)
	if c < 0 {
		sign, u = "-", -u
	}
	return jsontext.Value(fmt.Sprintf("%s%d.%02d", sign, u/100, u%100))
}

func copyToken(dec *jsontext.Decoder, enc *jsontext.Encoder) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	return enc.WriteToken(tok)
}
