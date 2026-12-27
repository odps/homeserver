package ops

import (
	"bytes"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// Los esquemas salen de los tipos, con jsonschema.ForType y la etiqueta jsonschema de cada
// campo. Aquí se arreglan para quien los lee: el modelo (agentSchema) o un programa
// (OpenAPI).

const (
	hintEuros = "en euros"
	hintCents = "en céntimos: 12,50 € son 1250"
)

// describe añade algo a la descripción de un campo.
func describe(s *jsonschema.Schema, hint string) {
	if s.Description == "" {
		s.Description = hint
		return
	}
	s.Description += " (" + hint + ")"
}

// inputSchema es el esquema de la entrada de una operación, sin referencias.
func (o *operation) inputSchema() (*jsonschema.Schema, error) {
	s, err := jsonschema.ForType(o.in, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", o.id, err)
	}
	if err := complete(s, o.inShape, o.id); err != nil {
		return nil, err
	}
	if o.pageIn != nil {
		s.Properties["limit"].Minimum, s.Properties["limit"].Maximum = jsonschema.Ptr(1.0), jsonschema.Ptr(float64(maxPage))
	}
	return s, nil
}

// complete mira que el esquema lleve todos los campos que se leen o se escriben: los busca
// jsonschema y no encoding/json, y uno que le tape otro nombre faltaría sin que nada fallara.
func complete(s *jsonschema.Schema, sh *shape, path string) error {
	if s == nil || sh == nil || s.Ref != "" {
		return nil
	}
	switch sh.kind {
	case list:
		return complete(s.Items, sh.elem, path)
	case dict:
		return complete(s.AdditionalProperties, sh.elem, path)
	}
	for i := range sh.fields {
		f := &sh.fields[i]
		if s.Properties[f.name] == nil {
			return fmt.Errorf("%s: el esquema no tiene «%s»", path, f.name)
		}
		if err := complete(s.Properties[f.name], f.of, path+" "+f.name); err != nil {
			return err
		}
	}
	return nil
}

// agentSchema quita y cambia lo mismo que shape.forAgent, y deja un solo tipo por campo:
// en la entrada, no mandar algo y mandarlo null es igual.
func agentSchema(s *jsonschema.Schema, sh *shape) {
	s.Types = slices.DeleteFunc(s.Types, func(t string) bool { return t == "null" })
	if len(s.Types) == 1 {
		s.Type, s.Types = s.Types[0], nil
	}
	if sh == nil {
		return
	}
	if sh.kind == list {
		agentSchema(s.Items, sh.elem)
		return
	}
	if sh.kind != object {
		return
	}
	rename := map[string]string{}
	for i := range sh.fields {
		f := &sh.fields[i]
		p := s.Properties[f.name]
		delete(s.Properties, f.name)
		if f.hidden {
			rename[f.name] = ""
			continue
		}
		agentSchema(p, f.of)
		if f.cents {
			p.Type = "number"
			describe(p, hintEuros)
		}
		rename[f.name] = f.agentName()
		s.Properties[f.agentName()] = p
	}
	for _, names := range []*[]string{&s.Required, &s.PropertyOrder} {
		var out []string
		for _, n := range *names {
			if to := rename[n]; to != "" {
				out = append(out, to)
			}
		}
		*names = out
	}
}

// apiSchema arregla lo que ForType no sabe: una lista nunca va null, un puntero a una
// entidad es una referencia que puede ir vacía, y qué son los céntimos. En lo que sale no
// se cierra la puerta a campos nuevos.
func apiSchema(s *jsonschema.Schema, output bool) {
	if s == nil {
		return
	}
	if slices.Contains(s.Types, "array") {
		s.Type, s.Types = "array", nil
	}
	if s.Ref != "" && len(s.Types) > 0 {
		s.AnyOf = []*jsonschema.Schema{{Ref: s.Ref}, {Type: "null"}}
		s.Ref, s.Types = "", nil
	}
	if output && s.Properties != nil {
		s.AdditionalProperties = nil
	}
	for name, p := range s.Properties {
		apiSchema(p, output)
		if strings.HasSuffix(name, centsSuffix) {
			describe(p, hintCents)
		}
	}
	apiSchema(s.Items, output)
	if s.Properties == nil {
		apiSchema(s.AdditionalProperties, output)
	}
}

// ---- OpenAPI ----

type (
	apiDoc struct {
		OpenAPI    string              `json:"openapi"`
		Info       apiInfo             `json:"info"`
		Security   []map[string]noList `json:"security"`
		Paths      map[string]apiPath  `json:"paths"`
		Components apiComponents       `json:"components"`
	}
	noList  [0]string
	apiInfo struct {
		Title       string `json:"title"`
		Version     string `json:"version"`
		Description string `json:"description"`
	}
	apiPath struct {
		Post apiOperation `json:"post"`
	}
	apiOperation struct {
		OperationID string                 `json:"operationId"`
		Summary     string                 `json:"summary"`
		Description string                 `json:"description"`
		Kind        string                 `json:"x-kind"`
		Parameters  []apiRef               `json:"parameters"`
		RequestBody apiBody                `json:"requestBody"`
		Responses   map[string]apiResponse `json:"responses"`
	}
	apiRef struct {
		Ref string `json:"$ref"`
	}
	apiBody struct {
		Required bool                `json:"required"`
		Content  map[string]apiMedia `json:"content"`
	}
	apiMedia struct {
		Schema  *jsonschema.Schema `json:"schema"`
		Example jsonv1.RawMessage  `json:"example,omitempty"`
	}
	apiResponse struct {
		Ref         string              `json:"$ref,omitempty"`
		Description string              `json:"description,omitempty"`
		Headers     map[string]apiRef   `json:"headers,omitempty"`
		Content     map[string]apiMedia `json:"content,omitempty"`
	}
	apiParam struct {
		Name        string             `json:"name,omitempty"`
		In          string             `json:"in,omitempty"`
		Required    bool               `json:"required,omitempty"`
		Description string             `json:"description"`
		Schema      *jsonschema.Schema `json:"schema"`
	}
	apiComponents struct {
		Schemas         map[string]*jsonschema.Schema `json:"schemas"`
		Parameters      map[string]apiParam           `json:"parameters"`
		Headers         map[string]apiParam           `json:"headers"`
		Responses       map[string]apiResponse        `json:"responses"`
		SecuritySchemes map[string]map[string]string  `json:"securitySchemes"`
	}
)

const mediaJSON = "application/json"

// apiErrors es lo que contesta cada estado, para OpenAPI.
var apiErrors = []struct {
	name   string
	status int
	text   string
	writes bool // solo en lo que escribe
}{
	{"Invalid", 400, "Algo de lo que se ha mandado no vale: `field` dice qué campo.", false},
	{"Unauthenticated", 401, "Sin sesión ni token, o ya no valen.", false},
	{"Forbidden", 403, "Otro origen, una app que la cuenta no tiene, o sin permiso.", false},
	{"NotFound", 404, "No existe, o es de otra persona.", false},
	{"Conflict", 409, "Ha cambiado: `details.current` es lo que hay ahora.", true},
	{"TooLarge", 413, "Más de 64 KiB.", false},
	{"KeyReused", 422, "Esa `Idempotency-Key` ya se usó con otra cosa.", true},
	{"RateLimited", 429, "Demasiadas peticiones: esperar `Retry-After`.", false},
	{"Internal", 500, "Ha fallado algo. Se puede repetir con la misma `Idempotency-Key`.", false},
	{"Unavailable", 503, "Ahora no responde: repetir tras `Retry-After`, con la misma `Idempotency-Key`.", false},
}

// OpenAPI describe las operaciones de la app en OpenAPI 3.1. Dos veces lo mismo da los
// mismos bytes: no lleva fechas ni versiones.
func (r *Registry) OpenAPI() ([]byte, error) {
	doc := apiDoc{
		OpenAPI: "3.1.0",
		Info: apiInfo{r.env.Title, "1", "Todo se pide con POST y se contesta en JSON. En una respuesta puede haber campos nuevos: " +
			"quien la lee no hace caso de los que no conoce. Lo genera `hs openapi`: no se edita."},
		Security: []map[string]noList{{"session": {}}, {"token": {}}},
		Paths:    map[string]apiPath{},
		Components: apiComponents{
			Schemas: map[string]*jsonschema.Schema{"Error": errorSchema()},
			Parameters: map[string]apiParam{
				"IdempotencyKey": {"Idempotency-Key", "header", true, "Una por cada cosa que se quiere hacer, la misma en cada intento; se recomienda un UUIDv7.",
					&jsonschema.Schema{Type: "string", Pattern: "^[A-Za-z0-9_-]{16,64}$"}},
				"IfNoneMatch": {"If-None-Match", "header", false, "El `ETag` de la última respuesta: si no ha cambiado nada, 304.", &jsonschema.Schema{Type: "string"}},
			},
			Headers: map[string]apiParam{
				"ETag":               {Description: "Para `If-None-Match`.", Schema: &jsonschema.Schema{Type: "string"}},
				"IdempotentReplayed": {Description: "`true` si ya estaba hecho y se repite la respuesta.", Schema: &jsonschema.Schema{Type: "string"}},
			},
			Responses: map[string]apiResponse{"NotModified": {Description: "Nada ha cambiado."}},
			SecuritySchemes: map[string]map[string]string{
				"session": {"type": "apiKey", "in": "cookie", "name": "__Host-hs_app", "description": "La sesión de la web, solo desde sus propias páginas."},
				"token":   {"type": "http", "scheme": "bearer"},
			},
		},
	}
	for _, e := range apiErrors {
		doc.Components.Responses[e.name] = apiResponse{Description: e.text,
			Content: map[string]apiMedia{mediaJSON: {Schema: &jsonschema.Schema{Ref: "#/components/schemas/Error"}}}}
	}
	refs := map[reflect.Type]*jsonschema.Schema{}
	for _, e := range r.entities {
		name := typeTitle(e.name)
		s, err := jsonschema.ForType(e.typ, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.name, err)
		}
		if err := complete(s, shapeOf(e.typ), e.name); err != nil {
			return nil, err
		}
		if doc.Components.Schemas[name] != nil {
			return nil, fmt.Errorf("%s: ya hay un esquema %s", e.name, name)
		}
		apiSchema(s, true)
		doc.Components.Schemas[name] = s
		refs[e.typ] = &jsonschema.Schema{Ref: "#/components/schemas/" + name}
	}
	for _, o := range r.ops {
		in, err := o.inputSchema()
		if err != nil {
			return nil, err
		}
		apiSchema(in, false)
		out, err := jsonschema.ForType(o.out, &jsonschema.ForOptions{TypeSchemas: refs})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", o.id, err)
		}
		if err := complete(out, o.outShape(), o.id); err != nil {
			return nil, err
		}
		apiSchema(out, true)
		if o.id == changesID {
			r.changesSchema(in, out)
		}
		op := apiOperation{OperationID: o.id, Summary: o.title, Description: o.doc, Kind: o.kind.String(),
			Parameters:  []apiRef{{"#/components/parameters/IfNoneMatch"}},
			RequestBody: apiBody{true, map[string]apiMedia{mediaJSON: {Schema: in, Example: o.example}}},
			Responses:   map[string]apiResponse{}}
		ok := apiResponse{Description: "Hecho.", Headers: map[string]apiRef{"ETag": {"#/components/headers/ETag"}}, Content: map[string]apiMedia{mediaJSON: {Schema: out}}}
		if o.kind == Query {
			op.Responses["304"] = apiResponse{Ref: "#/components/responses/NotModified"}
		} else {
			op.Parameters[0].Ref = "#/components/parameters/IdempotencyKey"
			ok.Headers = map[string]apiRef{"Idempotent-Replayed": {"#/components/headers/IdempotentReplayed"}}
		}
		op.Responses["200"] = ok
		for _, e := range apiErrors {
			if !e.writes || o.kind != Query {
				op.Responses[strconv.Itoa(e.status)] = apiResponse{Ref: "#/components/responses/" + e.name}
			}
		}
		doc.Paths["/api/v1/"+r.env.Name+"/"+o.id] = apiPath{op}
	}
	b, err := jsonv1.Marshal(doc)
	if err != nil {
		return nil, err
	}
	v := jsontext.Value(b)
	if err := v.Format(jsontext.Multiline(true), jsontext.WithIndent("  ")); err != nil {
		return nil, err
	}
	return append(bytes.TrimSpace(v), '\n'), nil
}

func errorSchema() *jsonschema.Schema {
	codes := make([]any, 0, len(statuses))
	for c := range statuses {
		codes = append(codes, c)
	}
	slices.SortFunc(codes, func(a, b any) int { return strings.Compare(a.(string), b.(string)) })
	text := func(d string) *jsonschema.Schema { return &jsonschema.Schema{Type: "string", Description: d} }
	return &jsonschema.Schema{Type: "object", Required: []string{"error"}, Properties: map[string]*jsonschema.Schema{
		"error": {Type: "object", Required: []string{"code", "message", "request_id"},
			PropertyOrder: []string{"code", "message", "field", "details", "request_id"},
			Properties: map[string]*jsonschema.Schema{
				"code":       {Type: "string", Enum: codes, Description: "Puede haber otros más adelante: ante uno desconocido, el estado HTTP."},
				"message":    text("En español, y se puede enseñar."),
				"field":      text("El campo de la entrada que no vale."),
				"details":    {Type: "object", Description: "En un conflicto, `current` es la fila de ahora."},
				"request_id": text("Para buscarlo en el registro."),
			}}}}
}

// changesSchema pone en «changes» lo que su tipo de Go no dice: qué entidades hay.
func (r *Registry) changesSchema(in, out *jsonschema.Schema) {
	in.Properties["limit"].Minimum, in.Properties["limit"].Maximum = jsonschema.Ptr(1.0), jsonschema.Ptr(float64(maxChanges))
	item := out.Properties["changes"].Items
	data := &jsonschema.Schema{Description: "La fila de ahora; solo en un `upsert`."}
	var names []any
	for _, e := range r.entities {
		names = append(names, e.name)
		data.AnyOf = append(data.AnyOf, &jsonschema.Schema{Ref: "#/components/schemas/" + typeTitle(e.name)})
	}
	item.Properties["entity"].Enum = names
	item.Properties["op"].Enum = []any{changeUpsert, changeDelete}
	item.Properties["data"] = data
}

// typeTitle hace «ShoppingItem» de «shopping_item».
func typeTitle(name string) string {
	var b strings.Builder
	for _, w := range strings.Split(name, "_") {
		b.WriteString(strings.ToUpper(w[:1]) + w[1:])
	}
	return b.String()
}
