package apptest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/ops"
	"homeserver/platform/textx"
)

// Contract comprueba, para todas las operaciones de una app, lo que promete platform/ops:
// quién entra, lo de otra persona, los cuerpos que no valen, repetir sin duplicar, no pisar
// lo cambiado, las páginas, sincronizar y confirmar lo que borra. mount monta la app como en
// setup, con Mount ya llamado; se le llama una vez por prueba.
//
//	func TestContract(t *testing.T) {
//		apptest.Contract(t, func(t *testing.T) (*app.Env, *ops.Registry) { e := newTestApp(t); return e.env, e.reg })
//	}
//
// Trabaja con el Example de cada operación, así que:
//   - los textos que escribiría una persona empiezan por mayúscula («Café»): tienen que
//     salir en lo que se le pregunta antes de hacerlo. Lo que va en minúsculas y sin
//     espacios se toma por una palabra de una lista («expense»);
//   - si lleva id, la fila la crea antes con <entidad>.create, que la devuelve en un campo
//     con el nombre de la entidad. Las demás referencias, por su nombre;
//   - el de una consulta tiene que encontrar lo que crean los de las que escriben: el mismo
//     mes, una palabra de su título. Si no, no se sabría si enseña lo de otra persona.
func Contract(t *testing.T, mount func(t *testing.T) (*app.Env, *ops.Registry)) {
	for _, c := range []struct {
		name string
		do   func(*contract)
	}{
		{"SinPersona", (*contract).nobody},
		{"DeOtraPersona", (*contract).foreign},
		{"ConsultasConLoDeOtra", (*contract).queries},
		{"SinPermiso", (*contract).scopes},
		{"CuerposMalos", (*contract).badBodies},
		{"Repetir", (*contract).repeat},
		{"SinPisar", (*contract).ifRev},
		{"ETag", (*contract).etag},
		{"Paginas", (*contract).pages},
		{"Cambios", (*contract).changes},
		{"BorrarConBoton", (*contract).confirmDelete},
		{"EscribirTrasLeerAlgoDeFuera", (*contract).confirmWrite},
		{"LoQueVeElModelo", (*contract).agentView},
		{"BaseRota", (*contract).broken},
	} {
		t.Run(c.name, func(t *testing.T) {
			env, reg := mount(t)
			k := &contract{T: t, env: env, reg: reg}
			k.describe()
			c.do(k)
		})
	}
}

type contract struct {
	*testing.T
	env    *app.Env
	reg    *ops.Registry
	ops    []contractOp
	people int
}

type contractOp struct {
	ops.Info
	entity, verb string
	required     []string
	fields       map[string]string // nombre → tipo
}

func (o contractOp) has(field string) bool { return o.fields[field] != "" }

// describe saca del OpenAPI qué campos tiene cada entrada: lo que se prueba es lo que se
// promete.
func (c *contract) describe() {
	c.Helper()
	b, err := c.reg.OpenAPI()
	if err != nil {
		c.Fatal(err)
	}
	var doc struct {
		Paths map[string]struct {
			Post struct {
				RequestBody struct {
					Content map[string]struct {
						Schema struct {
							Required   []string
							Properties map[string]struct{ Type any }
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		c.Fatal(err)
	}
	for _, info := range c.reg.Ops() {
		o := contractOp{Info: info, fields: map[string]string{}}
		o.entity, o.verb, _ = strings.Cut(info.ID, ".")
		s := doc.Paths["/api/v1/"+c.env.Name+"/"+info.ID].Post.RequestBody.Content["application/json"].Schema
		o.required = s.Required
		for name, p := range s.Properties {
			o.fields[name] = strings.Trim(fmt.Sprint(p.Type), "[]")
		}
		c.ops = append(c.ops, o)
	}
	if len(c.ops) < 2 {
		c.Fatal("no hay operaciones: la prueba no comprueba nada")
	}
}

func (c *contract) find(id string) (contractOp, bool) {
	i := slices.IndexFunc(c.ops, func(o contractOp) bool { return o.ID == id })
	if i < 0 {
		return contractOp{}, false
	}
	return c.ops[i], true
}

// person es alguien nuevo, sin nada: así una operación no estorba a la siguiente.
func (c *contract) person() string {
	c.people++
	return fmt.Sprintf("persona%d", c.people)
}

// ---- Llamar ----

type apiReply struct {
	code int
	h    http.Header
	raw  string
	body map[string]any
}

func (r apiReply) error() (code, message, field string) {
	e, _ := r.body["error"].(map[string]any)
	code, _ = e["code"].(string)
	message, _ = e["message"].(string)
	field, _ = e["field"].(string)
	return code, message, field
}

// post pide algo a la API, por env.Mux. header son nombre, valor…; con valor vacío, se
// quita la que se pone sola.
func (c *contract) post(ctx context.Context, user, op string, body any, header ...string) apiReply {
	c.Helper()
	var b []byte
	switch v := body.(type) {
	case string:
		b = []byte(v)
	default:
		b, _ = json.Marshal(v)
	}
	req := httptest.NewRequest("POST", "/api/v1/"+op, bytes.NewReader(b)).WithContext(ctx)
	identify(req, user)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", newKey())
	for i := 0; i+1 < len(header); i += 2 {
		if req.Header.Del(header[i]); header[i+1] != "" {
			req.Header.Set(header[i], header[i+1])
		}
	}
	rec := httptest.NewRecorder()
	c.env.Mux.ServeHTTP(rec, req)
	r := apiReply{code: rec.Code, h: rec.Header(), raw: rec.Body.String()}
	if rec.Code == http.StatusNotModified {
		if r.raw != "" {
			c.Errorf("%s: un 304 con cuerpo", op)
		}
		return r
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &r.body); err != nil {
		c.Fatalf("%s: %d, y no contesta JSON: %.200q", op, r.code, r.raw)
	}
	if r.h.Get("Cache-Control") != "no-store" || r.h.Get("X-Request-Id") == "" || r.h.Get("Content-Type") != "application/json" {
		c.Errorf("%s: cabeceras %v", op, r.h)
	}
	if code, message, _ := r.error(); r.code != http.StatusOK && (code == "" || message == "" || leaks(message)) {
		c.Errorf("%s: el error no tiene su forma, o cuenta algo de dentro: %s", op, r.raw)
	}
	return r
}

func (c *contract) do(user, op string, body any, header ...string) apiReply {
	c.Helper()
	return c.post(c.Context(), user, op, body, header...)
}

func (c *contract) must(user, op string, body any, header ...string) apiReply {
	c.Helper()
	r := c.do(user, op, body, header...)
	if r.code != http.StatusOK {
		c.Fatalf("%s: %d %s", op, r.code, r.raw)
	}
	return r
}

func newKey() string { return "prueba-" + rand.Text() }

var inside = regexp.MustCompile(`SQLSTATE|relation|ERROR:|json:|jsontext|unmarshal|goroutine|\.go:`)

func leaks(text string) bool { return inside.MatchString(text) }

// example es la entrada de ejemplo de una operación, con n distinto de 0 para otra que no
// choque con la anterior (un nombre que no se puede repetir).
func (c *contract) example(o contractOp, n int) map[string]any {
	c.Helper()
	body := map[string]any{}
	dec := json.NewDecoder(bytes.NewReader(o.Example))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		c.Fatal(err)
	}
	if n > 0 {
		for _, name := range o.required {
			if s, ok := body[name].(string); ok && name != "id" {
				body[name] = fmt.Sprintf("%s %d", s, n)
				break
			}
		}
	}
	return body
}

// create hace una fila de esa entidad y da su id y su rev.
func (c *contract) create(user, entity string, n int) (id string, rev json.Number) {
	c.Helper()
	o, ok := c.find(entity + ".create")
	if !ok {
		c.Fatalf("no hay %s.create: Contract no sabe hacer una fila para probar lo que lleva id", entity)
	}
	return c.row(c.must(user, o.ID, c.example(o, n)), entity)
}

func (c *contract) row(r apiReply, entity string) (id string, rev json.Number) {
	c.Helper()
	var out map[string]json.RawMessage
	json.Unmarshal([]byte(r.raw), &out)
	var row struct {
		ID  string
		Rev json.Number
	}
	if err := json.Unmarshal(out[entity], &row); err != nil || row.ID == "" || row.Rev == "" || row.Rev == "0" {
		c.Fatalf("lo que se crea o se cambia sale en «%s», con su id y su rev: %.300s", entity, r.raw)
	}
	return row.ID, row.Rev
}

// input es una entrada que vale para esa persona: si lleva id, el de una fila recién hecha.
func (c *contract) input(user string, o contractOp) map[string]any {
	c.Helper()
	body := c.example(o, 0)
	if o.has("id") {
		body["id"], _ = c.create(user, o.entity, 0)
	}
	return body
}

// state es todo lo de una persona, para ver si algo ha cambiado.
func (c *contract) state(user string) string {
	c.Helper()
	var all strings.Builder
	since := ""
	for range 1000 {
		body := map[string]any{"limit": 500}
		if since != "" {
			body["since"] = since
		}
		r := c.must(user, "changes", body)
		list, _ := json.Marshal(r.body["changes"])
		all.Write(list)
		since, _ = r.body["next"].(string)
		if r.body["more"] != true {
			return all.String()
		}
	}
	c.Fatal("changes no acaba nunca")
	return ""
}

// ---- Las tools ----

func (c *contract) tool(sess *mcp.ClientSession, o contractOp, body map[string]any, outside bool) (*mcp.CallToolResult, string) {
	c.Helper()
	res, err := sess.CallTool(c.Context(), &mcp.CallToolParams{Name: o.Tool, Arguments: forAgent(body), Meta: mcp.Meta{ops.MetaOutside: outside}})
	if err != nil {
		c.Fatalf("%s: %v", o.Tool, err)
	}
	if res.StructuredContent != nil {
		c.Errorf("%s: contesta StructuredContent, y tiene que ser solo texto", o.Tool)
	}
	s := text(res)
	if res.IsError && leaks(s) {
		c.Errorf("%s: cuenta algo de dentro: %s", o.Tool, s)
	}
	return res, s
}

// forAgent pasa una entrada de la API a como la manda el modelo.
func forAgent(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, x := range v {
			if n, ok := x.(json.Number); ok && strings.HasSuffix(k, "_cents") {
				cents, _ := n.Int64()
				out[strings.TrimSuffix(k, "_cents")+"_eur"] = float64(cents) / 100
			} else if k != "rev" && k != "if_rev" {
				out[k] = forAgent(x)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = forAgent(x)
		}
		return out
	}
	return v
}

// question es lo que ha quedado por confirmar, o nil.
func question(res *mcp.CallToolResult) *ops.ConfirmMeta {
	raw, ok := res.Meta[ops.MetaConfirm]
	if !ok || !res.IsError {
		return nil
	}
	b, _ := json.Marshal(raw)
	var q ops.ConfirmMeta
	if json.Unmarshal(b, &q) != nil || q.ID == "" {
		return nil
	}
	return &q
}

// confirm pulsa el botón, como el programa del asistente.
func (c *contract) confirm(user, id string, cancel bool, header ...string) (int, ops.ConfirmReply) {
	c.Helper()
	b, _ := json.Marshal(ops.ConfirmRequest{User: user, ID: id, Cancel: cancel})
	req := httptest.NewRequest("POST", ops.ConfirmPath, bytes.NewReader(b))
	req.RemoteAddr = "127.0.0.1:1"
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	c.env.Mux.ServeHTTP(rec, req)
	var out ops.ConfirmReply
	json.Unmarshal(rec.Body.Bytes(), &out)
	if leaks(rec.Body.String()) {
		c.Errorf("al confirmar cuenta algo de dentro: %s", rec.Body)
	}
	return rec.Code, out
}

func (c *contract) sql(sql string, args ...any) {
	c.Helper()
	if _, err := c.env.DB.Exec(c.Context(), sql, args...); err != nil {
		c.Fatal(err)
	}
}

// ---- Las pruebas ----

func (c *contract) nobody() {
	sess := Session(c, c.env.MCP, "")
	for _, o := range c.ops {
		if r := c.do("", o.ID, string(o.Example)); r.code != http.StatusUnauthorized {
			c.Errorf("%s sin persona: %d", o.ID, r.code)
		}
		if r := c.do("robot", o.ID, string(o.Example), "X-Auth-Role", "servicio"); r.code != http.StatusUnauthorized {
			c.Errorf("%s con un token de servicio: %d", o.ID, r.code)
		}
		if o.Tool == "" {
			continue
		}
		if res, s := c.tool(sess, o, c.example(o, 0), false); !res.IsError || !strings.Contains(s, "no está asociado") {
			c.Errorf("%s sin persona: %s", o.Tool, s)
		}
	}
}

const inventedID = "019b0000-0000-7000-8000-00000000abcd"

func (c *contract) foreign() {
	for _, o := range c.ops {
		if !o.has("id") {
			continue
		}
		ana, luis := c.person(), c.person()
		body := c.input(ana, o)
		c.state(luis) // que tenga lo de serie
		before := c.state(ana)
		sess := Session(c, c.env.MCP, luis)
		id := body["id"]
		var said, saidTool []string
		for _, id := range []any{id, inventedID, "1", "no es un id", "\x00", strings.ToUpper(inventedID)} {
			body["id"] = id
			r := c.do(luis, o.ID, body)
			if r.code != http.StatusNotFound {
				c.Errorf("%s con el id %q: %d %s", o.ID, id, r.code, r.raw)
			}
			_, m, _ := r.error()
			said = append(said, m)
			if o.Tool != "" {
				res, s := c.tool(sess, o, body, false)
				if !res.IsError || question(res) != nil {
					c.Errorf("%s con el id %q: %s", o.Tool, id, s)
				}
				saidTool = append(saidTool, s)
			}
		}
		if len(slices.Compact(said)) != 1 || len(slices.Compact(saidTool)) > 1 {
			c.Errorf("%s: lo de otra persona no se dice igual que lo que no existe: %q %q", o.ID, said, saidTool)
		}
		if c.state(ana) != before {
			c.Errorf("%s ha tocado lo de otra persona", o.ID)
		}
	}
}

// queries mira lo que no lleva id: una lista, una suma. Lo que se le contesta a una persona
// no cambia en nada por lo que escriba otra.
func (c *contract) queries() {
	ana, luis := c.person(), c.person()
	sess := map[string]*mcp.ClientSession{ana: Session(c, c.env.MCP, ana), luis: Session(c, c.env.MCP, luis)}
	bodies := map[string]map[string]any{}
	for n, o := range c.ops {
		if o.Kind != ops.Query {
			continue
		}
		for _, who := range []string{ana, luis} {
			body := c.example(o, 0)
			if o.has("id") {
				body["id"], _ = c.create(who, o.entity, 300+n)
			}
			if o.has("limit") {
				body["limit"] = 200
			}
			bodies[who+" "+o.ID] = body
		}
	}
	// El cursor va cifrado, y cada vez sale distinto.
	clean := func(raw string) string {
		var m map[string]any
		json.Unmarshal([]byte(raw), &m)
		delete(m, "next_cursor")
		return mustJSON(m)
	}
	ask := func(who string) map[string]string {
		out := map[string]string{}
		for _, o := range c.ops {
			body := bodies[who+" "+o.ID]
			if body == nil {
				continue
			}
			out[o.ID] = clean(c.must(who, o.ID, body).raw)
			if o.Tool != "" {
				_, s := c.tool(sess[who], o, body, false)
				out[o.Tool] = clean(s)
			}
		}
		return out
	}
	write := func(who string) {
		for n, o := range c.ops {
			if o.Kind != ops.Command {
				continue
			}
			body := c.example(o, 100+n)
			if o.has("id") {
				body["id"], _ = c.create(who, o.entity, 200+n)
			}
			c.must(who, o.ID, body)
		}
	}
	write(ana)
	anas, luiss := ask(ana), ask(luis)
	write(luis)
	anasAfter, luissAfter := ask(ana), ask(luis)
	for _, o := range c.ops {
		if o.Kind != ops.Query {
			continue
		}
		for _, name := range []string{o.ID, o.Tool} {
			if anas[name] != anasAfter[name] {
				c.Errorf("%s cuenta lo de otra persona: ha cambiado al escribir ella.\nAntes: %.1000s\nDespués: %.1000s", name, anas[name], anasAfter[name])
			}
		}
		if o.has("id") || luiss[o.ID] != luissAfter[o.ID] {
			continue
		}
		if _, ok := c.find(o.entity + ".create"); ok {
			c.Errorf("%s no ve nada de lo que se ha creado, así que no se sabe si enseña lo de otra persona: su Example tiene que encontrar lo que crea el de %s.create", o.ID, o.entity)
		} else {
			c.Logf("%s no depende de nada de lo que se ha escrito: no se sabe si enseña lo de otra persona", o.ID)
		}
	}
}

func (c *contract) scopes() {
	var now ops.Scopes
	c.env.MCP.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			return next(ops.WithScopes(ctx, now), method, req)
		}
	})
	who := c.person()
	sess := Session(c, c.env.MCP, who)
	for _, o := range c.ops {
		now = ops.All &^ map[ops.Kind]ops.Scopes{ops.Query: ops.Read, ops.Command: ops.WriteScope, ops.Destructive: ops.Delete}[o.Kind]
		if r := c.post(ops.WithScopes(c.Context(), now), who, o.ID, string(o.Example)); r.code != http.StatusForbidden {
			c.Errorf("%s sin permiso: %d", o.ID, r.code)
		}
		if o.Tool != "" {
			if res, s := c.tool(sess, o, c.example(o, 0), false); !res.IsError || question(res) != nil || !strings.Contains(s, "permiso") {
				c.Errorf("%s sin permiso: %s", o.Tool, s)
			}
		}
	}
}

func (c *contract) badBodies() {
	for _, o := range c.ops {
		who := c.person()
		good := c.input(who, o)
		before := c.state(who)
		type try struct {
			name string
			body any
			code int
		}
		with := func(name string, v any) map[string]any {
			m := maps.Clone(good)
			m[name] = v
			return m
		}
		whole, _ := json.Marshal(good)
		inner := strings.TrimSuffix(strings.TrimPrefix(string(whole), "{"), "}")
		tries := []try{
			{"campo desconocido", with("inventado", 1), 400},
			{"null", "null", 400}, {"una lista", "[]", 400}, {"vacío", "", 400}, {"a medias", `{"a":`, 400}, {"dos objetos", string(whole) + "{}", 400},
			{"20.000 niveles", `{"inventado":` + strings.Repeat("[", 20000) + strings.Repeat("]", 20000) + "}", 400},
			{"65 KiB", `{"inventado":"` + strings.Repeat("a", 65<<10) + `"}`, 413},
			{"no es UTF-8", "{\"inventado\":\"\xff\"}", 400},
		}
		for name, typ := range o.fields {
			tries = append(tries, try{name + " con otra letra", with(strings.ToUpper(name[:1])+name[1:], good[name]), 400})
			switch typ {
			case "integer":
				tries = append(tries, try{name + " como texto", with(name, "7"), 400}, try{name + " enorme", strings.Replace(mustJSON(with(name, "ENORME")), `"ENORME"`, "99999999999999999999", 1), 400},
					try{name + " con decimales", with(name, 1.5), 400})
			case "string":
				tries = append(tries, try{name + " como número", with(name, 7), 400})
			}
			if _, set := good[name]; set {
				tries = append(tries, try{name + " repetido", "{" + inner + "," + mustJSON(name) + ":" + mustJSON(good[name]) + "}", 400})
			}
		}
		for _, name := range o.required {
			without := maps.Clone(good)
			delete(without, name)
			tries = append(tries, try{"sin " + name, without, 400}, try{name + " null", with(name, nil), 400})
		}
		for _, x := range tries {
			if r := c.do(who, o.ID, x.body); r.code != x.code {
				c.Errorf("%s, %s: %d, quiero %d: %.200s", o.ID, x.name, r.code, x.code, r.raw)
			}
		}
		for _, h := range [][]string{{"Content-Type", "text/plain"}, {"Content-Type", ""}, {"Idempotency-Key", ""}, {"Idempotency-Key", "corta"}, {"Idempotency-Key", strings.Repeat("ñ", 20)}} {
			if h[0] == "Idempotency-Key" && o.Kind == ops.Query {
				continue
			}
			if r := c.do(who, o.ID, good, h...); r.code != http.StatusBadRequest {
				c.Errorf("%s con %q: %d", o.ID, h, r.code)
			}
		}
		if after := c.state(who); after != before {
			c.Errorf("%s: algo que no vale ha cambiado los datos", o.ID)
		}
		// Textos raros: valen o no, pero no rompen nada por dentro.
		for name, typ := range o.fields {
			if typ != "string" {
				continue
			}
			for _, s := range []string{"\x00", "", " ", "<script>alert(1)</script>", "\u202eoduter", "'; DROP TABLE x; --", "%_\\", strings.Repeat("👨‍👩‍👧", 900), "0000-00-00", "99999-12-31"} {
				if r := c.do(who, o.ID, with(name, s)); r.code >= 500 {
					c.Errorf("%s con %s = %.30q: %d", o.ID, name, s, r.code)
				}
			}
		}
		for name, typ := range o.fields {
			if typ == "integer" {
				for _, n := range []int64{0, -1, 1 << 53, -1 << 63, 1<<63 - 1} {
					if r := c.do(who, o.ID, with(name, n)); r.code >= 500 {
						c.Errorf("%s con %s = %d: %d", o.ID, name, n, r.code)
					}
				}
			}
		}
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// otherBody es otra entrada con la misma forma.
func otherBody(body map[string]any) map[string]any {
	out := maps.Clone(body)
	for _, k := range slices.Sorted(maps.Keys(out)) {
		if k != "id" && change(out, k) {
			return out
		}
	}
	out["id"] = inventedID
	return out
}

func change(m map[string]any, k string) bool {
	switch v := m[k].(type) {
	case string:
		m[k] = v + "x"
	case json.Number:
		m[k] = json.Number(v.String() + "1")
	case bool:
		m[k] = !v
	case []any:
		inner, ok := map[string]any(nil), false
		if len(v) > 0 {
			inner, ok = v[0].(map[string]any)
		}
		if !ok {
			return false
		}
		m[k] = append([]any{otherBody(inner)}, v[1:]...)
	default:
		return false
	}
	return true
}

func (c *contract) repeat() {
	for _, o := range c.ops {
		if o.Kind == ops.Query {
			continue
		}
		who := c.person()
		body := c.input(who, o)
		key := newKey()
		// Ocho a la vez: una lo hace y las demás esperan y contestan lo mismo.
		replies := make([]apiReply, 8)
		var wg sync.WaitGroup
		for i := range replies {
			wg.Go(func() { replies[i] = c.do(who, o.ID, body, "Idempotency-Key", key) })
		}
		wg.Wait()
		first := 0
		for _, r := range replies {
			if r.code != 200 || r.raw != replies[0].raw {
				c.Errorf("%s ocho veces a la vez: %d %s", o.ID, r.code, r.raw)
			}
			if r.h.Get("Idempotent-Replayed") == "" {
				first++
			}
		}
		if first != 1 {
			c.Errorf("%s ocho veces a la vez: se ha hecho %d", o.ID, first)
		}
		done := c.state(who)
		// El mismo cuerpo escrito de otra forma: los campos al revés, con espacios y con las
		// letras como \u00XX.
		var parts []string
		for _, k := range slices.Backward(slices.Sorted(maps.Keys(body))) {
			parts = append(parts, escaped(k)+" : "+escapedValue(body[k]))
		}
		if r := c.do(who, o.ID, "{ "+strings.Join(parts, " ,\n")+" }", "Idempotency-Key", key); r.code != 200 || r.raw != replies[0].raw || r.h.Get("Idempotent-Replayed") != "true" {
			c.Errorf("%s escrita de otra forma: %d %s", o.ID, r.code, r.raw)
		}
		if r := c.do(who, o.ID, otherBody(body), "Idempotency-Key", key); r.code != http.StatusUnprocessableEntity {
			c.Errorf("%s: la misma clave con otra cosa: %d %s", o.ID, r.code, r.raw)
		}
		if c.state(who) != done {
			c.Errorf("%s: repetirla ha cambiado algo", o.ID)
		}
		// La clave es de cada persona.
		other := c.person()
		if r := c.do(other, o.ID, c.input(other, o), "Idempotency-Key", key); r.code != 200 || r.h.Get("Idempotent-Replayed") != "" {
			c.Errorf("%s: la clave de otra persona: %d", o.ID, r.code)
		}
	}
	c.noPlain("idempotency")
}

func escaped(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, u := range s {
		if u < 0x10000 {
			fmt.Fprintf(&b, `\u%04X`, u)
		} else {
			b.WriteRune(u)
		}
	}
	return b.String() + `"`
}

func escapedValue(v any) string {
	if s, ok := v.(string); ok {
		return escaped(s)
	}
	return mustJSON(v)
}

// names son los nombres de tabla que da una consulta.
func (c *contract) names(sql string) []string {
	c.Helper()
	rows, _ := c.env.DB.Query(c.Context(), sql)
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		c.Fatal(err)
	}
	return out
}

// noPlain busca los textos de los ejemplos en todas las tablas que tengan algo, las de la
// app y las del motor. written es la que se acaba de llenar.
func (c *contract) noPlain(written string) {
	c.Helper()
	var texts []string
	for _, o := range c.ops {
		if o.Kind != ops.Query {
			for _, s := range spoken(c.example(o, 0)) {
				if len(s) > 4 { // cuatro letras puede ser un año
					texts = append(texts, s)
				}
			}
		}
	}
	for _, table := range c.names(`SELECT tablename FROM pg_tables WHERE schemaname = current_schema() ORDER BY 1`) {
		var some bool
		if err := c.env.DB.QueryRow(c.Context(), `SELECT EXISTS (SELECT FROM `+pgx.Identifier{table}.Sanitize()+`)`).Scan(&some); err != nil {
			c.Fatal(err)
		}
		if some || table == written {
			NoPlain(c, c.env.DB, table, texts...)
		}
	}
}

// touch cambia una fila sin cambiar nada de lo que se lee en ella: solo su rev, como si otra
// pantalla hubiera tocado algo que no sale en la pregunta.
func (c *contract) touch(id any) {
	c.Helper()
	touched := int64(0)
	for _, table := range c.names(`SELECT table_name::text FROM information_schema.columns
		WHERE table_schema = current_schema() AND column_name IN ('uid', 'rev') GROUP BY 1 HAVING count(*) = 2`) {
		tag, err := c.env.DB.Exec(c.Context(), `UPDATE `+pgx.Identifier{table}.Sanitize()+` SET rev = rev WHERE uid::text = $1`, id)
		if err != nil {
			c.Fatal(err)
		}
		touched += tag.RowsAffected()
	}
	if touched != 1 {
		c.Fatalf("el id %v está en %d filas", id, touched)
	}
}

func (c *contract) ifRev() {
	for _, o := range c.ops {
		if o.verb == "update" && !o.has("if_rev") {
			c.Errorf("%s no lleva ops.IfRev: una persona pisaría sin saberlo lo que acaba de cambiar otra pantalla", o.ID)
		}
		if !o.has("if_rev") {
			continue
		}
		who := c.person()
		body := c.example(o, 0)
		id, rev := c.create(who, o.entity, 0)
		body["id"], body["if_rev"] = id, json.Number(rev.String()+"1")
		before := c.state(who)
		r := c.do(who, o.ID, body)
		code, _, _ := r.error()
		var e struct {
			Error struct {
				Details struct {
					Current struct {
						ID  string
						Rev json.Number
					}
				}
			}
		}
		json.Unmarshal([]byte(r.raw), &e)
		if cur := e.Error.Details.Current; r.code != http.StatusConflict || code != "conflict" || cur.ID != id || cur.Rev != rev {
			c.Errorf("%s con un if_rev viejo: %d %s", o.ID, r.code, r.raw)
		}
		if c.state(who) != before {
			c.Errorf("%s con un if_rev viejo ha cambiado algo", o.ID)
		}
		body["if_rev"] = rev
		if r := c.do(who, o.ID, body); r.code != http.StatusOK {
			c.Errorf("%s con el if_rev bueno: %d %s", o.ID, r.code, r.raw)
		}
	}
}

func (c *contract) etag() {
	entity := c.anyEntity()
	for _, o := range c.ops {
		if o.Kind != ops.Query || o.has("id") {
			continue
		}
		who := c.person()
		c.create(who, entity, 1)
		body := c.example(o, 0)
		r := c.must(who, o.ID, body)
		tag := r.h.Get("ETag")
		if !strings.HasPrefix(tag, `W/"`) {
			c.Fatalf("%s: ETag %q", o.ID, tag)
		}
		for _, h := range []string{tag, strings.TrimPrefix(tag, "W/"), `"otra", W/"y otra" ,` + tag} {
			if r := c.do(who, o.ID, body, "If-None-Match", h); r.code != http.StatusNotModified || r.h.Get("ETag") != tag {
				c.Errorf("%s con %s: %d", o.ID, h, r.code)
			}
		}
		for _, h := range []string{"*", `W/"0000000000000000"`, tag[:len(tag)-2] + `"`, "sin comillas"} {
			if r := c.do(who, o.ID, body, "If-None-Match", h); r.code != http.StatusOK || r.raw == "" {
				c.Errorf("%s con %s: %d", o.ID, h, r.code)
			}
		}
		other := c.person()
		c.create(other, entity, 1)
		if r := c.do(other, o.ID, body, "If-None-Match", tag); r.code != http.StatusOK {
			c.Errorf("%s con el ETag de otra persona: %d", o.ID, r.code)
		}
		if o.has("limit") {
			body["limit"] = 7
			if r := c.do(who, o.ID, body, "If-None-Match", tag); r.code != http.StatusOK {
				c.Errorf("%s con el ETag de otra entrada: %d", o.ID, r.code)
			}
			delete(body, "limit")
		}
		c.create(who, entity, 2)
		if r := c.do(who, o.ID, body, "If-None-Match", tag); r.code != http.StatusOK || r.h.Get("ETag") == tag {
			c.Errorf("%s: tras escribir sigue dando el ETag de antes: %d", o.ID, r.code)
		}
	}
}

// anyEntity es una que se pueda crear.
func (c *contract) anyEntity() string {
	c.Helper()
	for _, o := range c.ops {
		if o.verb == "create" {
			return o.entity
		}
	}
	c.Fatal("no hay ninguna operación que cree algo")
	return ""
}

func (c *contract) pages() {
	for _, o := range c.ops {
		if !o.has("limit") || !o.has("cursor") {
			continue
		}
		ana, luis := c.person(), c.person()
		if _, ok := c.find(o.entity + ".create"); ok {
			for n := range 5 {
				c.create(ana, o.entity, n+1)
				c.create(luis, o.entity, n+1)
			}
		}
		walk := func(who string, limit int) (ids []string, cursor string) {
			body := c.example(o, 0)
			body["limit"] = limit
			for range 1000 {
				r := c.must(who, o.ID, body)
				items, ok := r.body["items"].([]any)
				if !ok || len(items) > limit {
					c.Fatalf("%s de %d en %d: %.200s", o.ID, limit, limit, r.raw)
				}
				for _, it := range items {
					ids = append(ids, mustJSON(it))
				}
				next, _ := r.body["next_cursor"].(string)
				if next == "" {
					return ids, cursor
				}
				body["cursor"], cursor = next, next
			}
			c.Fatalf("%s: las páginas no acaban nunca", o.ID)
			return nil, ""
		}
		one, cursor := walk(ana, 1)
		all, _ := walk(ana, 200)
		if !slices.Equal(one, all) {
			c.Errorf("%s: de 1 en 1 salen %d y de 200 en 200, %d, o no son las mismas", o.ID, len(one), len(all))
		}
		for _, n := range []int{-1, 201} {
			if r := c.do(ana, o.ID, map[string]any{"limit": n}); r.code != http.StatusBadRequest {
				c.Errorf("%s con limit %d: %d", o.ID, n, r.code)
			}
		}
		bad := []string{"x", "AQ", strings.Repeat("A", 200)}
		if cursor == "" {
			c.Errorf("%s: con %d filas no hay segunda página, y esa parte no se comprueba. Si filtra, su Example tiene que encontrar lo que crea el de %s.create", o.ID, len(all), o.entity)
		} else {
			flip := []byte(cursor)
			if flip[len(flip)/2]++; !regexp.MustCompile(`^[\w-]+$`).Match(flip) {
				flip[len(flip)/2] = 'A'
			}
			bad = append(bad, string(flip), cursor[:len(cursor)-1], cursor+"A")
			if r := c.do(luis, o.ID, map[string]any{"cursor": cursor}); r.code != http.StatusBadRequest {
				c.Errorf("%s con el cursor de otra persona: %d", o.ID, r.code)
			}
		}
		for _, s := range bad {
			body := c.example(o, 0)
			body["cursor"] = s
			r := c.do(ana, o.ID, body)
			if _, _, field := r.error(); r.code != http.StatusBadRequest || field != "cursor" {
				c.Errorf("%s con el cursor tocado: %d %s", o.ID, r.code, r.raw)
			}
		}
	}
}

// sync es un cliente que solo lee «changes»: qué filas tiene.
func (c *contract) sync(user string, rows map[string]string, since string, limit int) (next string, reset bool) {
	c.Helper()
	for range 10000 {
		body := map[string]any{"limit": limit}
		if since != "" {
			body["since"] = since
		}
		var out struct {
			Changes []struct {
				Entity, ID, Op string
				Seq            int64
				Data           json.RawMessage
			}
			Next        string
			More, Reset bool
		}
		if err := json.Unmarshal([]byte(c.must(user, "changes", body).raw), &out); err != nil {
			c.Fatal(err)
		}
		if out.Reset {
			return "", true
		}
		for _, x := range out.Changes {
			key := x.Entity + " " + x.ID
			switch {
			case x.Op == "delete" && x.Data == nil:
				delete(rows, key)
			case x.Op == "upsert" && x.Data != nil:
				rows[key] = string(x.Data)
			default:
				c.Fatalf("changes: una línea que no se entiende: %+v", x)
			}
		}
		since = out.Next
		if !out.More {
			return since, false
		}
	}
	c.Fatal("changes no acaba nunca")
	return "", false
}

// tombstones son cuántas filas borradas tiene apuntadas changes.
func (c *contract) tombstones(user string) (n int) {
	c.Helper()
	if err := c.env.DB.QueryRow(c.Context(), `SELECT count(*) FROM changes WHERE owner = $1 AND deleted`, user).Scan(&n); err != nil {
		c.Fatal(err)
	}
	return n
}

func (c *contract) changes() {
	if _, ok := c.find("changes"); !ok {
		c.Fatal("no hay ninguna entidad (ops.AddEntity)")
	}
	who := c.person()
	rows := map[string]string{} // lo que tiene un cliente que va siguiendo
	since, _ := c.sync(who, rows, "", 500)
	same := func(when string) {
		c.Helper()
		fresh := map[string]string{}
		c.sync(who, fresh, "", 1)
		if !maps.Equal(fresh, rows) {
			c.Errorf("%s: quien va siguiendo tiene %d filas, y quien empieza, %d, o no son iguales", when, len(rows), len(fresh))
		}
	}
	// Cada escritura sale.
	for n, o := range c.ops {
		if o.Kind == ops.Query {
			continue
		}
		body := c.example(o, 100+n)
		id := ""
		if o.has("id") {
			id, _ = c.create(who, o.entity, 200+n)
			body["id"] = id
			since, _ = c.sync(who, rows, since, 3)
			if rows[o.entity+" "+id] == "" {
				c.Errorf("%s.create no sale en changes", o.entity)
			}
		}
		gone := c.tombstones(who)
		c.must(who, o.ID, body)
		if o.Kind == ops.Command && c.tombstones(who) > gone {
			c.Errorf("%s borra algo y es un Command: con Destructive pide otro permiso y se pregunta antes", o.ID)
		}
		next, _ := c.sync(who, rows, since, 3)
		if next == since {
			c.Errorf("%s no sale en changes: ¿tiene su tabla los dos disparadores?", o.ID)
		}
		if _, still := rows[o.entity+" "+id]; o.Kind == ops.Destructive && still {
			c.Errorf("%s no deja lápida", o.ID)
		}
		since = next
		same(o.ID)
	}
	// Lo que enseñan las listas es lo que hay en changes, con el mismo rev.
	for _, o := range c.ops {
		if o.verb != "list" || !o.has("limit") {
			continue
		}
		var out struct {
			Items []struct {
				ID  string
				Rev json.Number
			}
		}
		json.Unmarshal([]byte(c.must(who, o.ID, map[string]any{"limit": 200}).raw), &out)
		for _, it := range out.Items {
			var got struct {
				ID  string
				Rev json.Number
			}
			json.Unmarshal([]byte(rows[o.entity+" "+it.ID]), &got)
			if got != it {
				c.Errorf("%s: %v en la lista y %v en changes", o.ID, it, got)
			}
		}
	}
	// Ninguna línea viva sin su fila: changes lo arreglaría con un «delete», y hay que
	// enterarse.
	var live int
	if err := c.env.DB.QueryRow(c.Context(), `SELECT count(*) FROM changes WHERE owner = $1 AND NOT deleted`, who).Scan(&live); err != nil {
		c.Fatal(err)
	}
	if live != len(rows) {
		c.Errorf("changes tiene %d líneas vivas y hay %d filas", live, len(rows))
	}
	for _, bad := range []string{"x", "1.2", since + "x", "+" + since, strings.Replace(since, ".", ".0", 1), strings.Repeat("9", 60)} {
		if r := c.do(who, "changes", map[string]any{"since": bad}); r.code != http.StatusBadRequest {
			c.Errorf("changes con since %q: %d", bad, r.code)
		}
	}

	// Las lápidas se tiran a los 90 días. at lo pone la base: mover el reloj del test no
	// serviría.
	var deleter contractOp
	for _, o := range c.ops {
		if o.Kind == ops.Destructive && o.has("id") {
			deleter = o
		}
	}
	if deleter.ID == "" {
		return
	}
	old := since
	body := c.input(who, deleter)
	c.must(who, deleter.ID, body)
	c.create(who, deleter.entity, 300)
	middle, _ := c.sync(who, rows, since, 3)
	c.sql(`UPDATE changes SET at = at - interval '91 days' WHERE deleted`)
	if err := c.reg.Purge(c.Context()); err != nil {
		c.Fatal(err)
	}
	if _, reset := c.sync(who, map[string]string{}, old, 3); !reset {
		c.Error("a quien no vio una lápida ya tirada no se le dice que empiece otra vez")
	}
	if _, reset := c.sync(who, rows, middle, 3); reset {
		c.Error("a quien estaba al día se le dice que empiece otra vez")
	}
	same("tras tirar las lápidas")
	c.must(who, deleter.ID, c.input(who, deleter))
	c.sync(who, rows, middle, 3)
	c.sql(`UPDATE changes SET at = at - interval '91 days' WHERE deleted`)
	c.reg.Purge(c.Context())
	same("sin ninguna lápida")
}

func (c *contract) confirmDelete() {
	for _, o := range c.ops {
		if o.Kind != ops.Destructive || o.Tool == "" {
			continue
		}
		who := c.person()
		sess := Session(c, c.env.MCP, who)
		body := c.input(who, o)
		ask := func() *ops.ConfirmMeta {
			c.Helper()
			before := c.state(who)
			res, s := c.tool(sess, o, body, false)
			q := question(res)
			if q == nil {
				c.Fatalf("%s no pide confirmación: %s", o.Tool, s)
			}
			if strings.Contains(s, q.ID) || !strings.Contains(s, q.Text) || strings.ContainsAny(q.Text, "\n\r") || q.Title == "" || q.Kind != "destructive" {
				c.Errorf("%s pregunta mal: %q %+v", o.Tool, s, q)
			}
			if c.state(who) != before {
				c.Errorf("%s ha hecho algo antes de que se confirme", o.Tool)
			}
			return q
		}
		refuse := func(why string, user, id string, want int) {
			c.Helper()
			before := c.state(who)
			if code, _ := c.confirm(user, id, false); code != want {
				c.Errorf("%s, %s: %d, quiero %d", o.Tool, why, code, want)
			}
			if c.state(who) != before {
				c.Errorf("%s, %s: lo ha hecho", o.Tool, why)
			}
		}
		q := ask()
		refuse("otra persona", c.person(), q.ID, 404)
		refuse("un código inventado", who, "AAAAAAAAAAAAAAAAAAAAAAAAAA", 404)
		for _, h := range [][]string{{"X-Forwarded-Prefix", "/" + c.env.Name}, {"HS-Identity", "v1.x.y"}} {
			if code, _ := c.confirm(who, q.ID, false, h...); code != http.StatusForbidden && code != http.StatusNotFound {
				c.Errorf("%s: se confirma desde fuera, con %s: %d", o.Tool, h[0], code)
			}
		}
		c.sql(`UPDATE confirmations SET created_at = created_at - interval '11 minutes' WHERE id = $1`, q.ID)
		refuse("caducada", who, q.ID, 404)
		q = ask()
		c.sql(`UPDATE confirmations SET created_at = created_at + interval '2 hours' WHERE id = $1`, q.ID)
		refuse("con el reloj dos horas atrás", who, q.ID, 404)

		if up, ok := c.find(o.entity + ".update"); ok {
			q = ask()
			change := c.example(up, 9)
			change["id"] = body["id"]
			c.must(who, up.ID, change)
			refuse("con la fila cambiada", who, q.ID, 409)
		}
		if o.has("id") {
			q = ask()
			c.touch(body["id"])
			refuse("con otro rev, aunque se lea igual (Ask da el de la fila en Rev)", who, q.ID, 409)
		}
		q = ask()
		if code, r := c.confirm(who, q.ID, true); code != 200 || r.Done {
			c.Errorf("%s, un «No»: %d %+v", o.Tool, code, r)
		}
		refuse("tras un «No»", who, q.ID, 404)

		q, other := ask(), ask()
		want := ops.ConfirmReply{Done: true, Title: q.Title, Text: q.Text, Tool: o.Tool}
		replies := make([]ops.ConfirmReply, 4)
		var wg sync.WaitGroup
		for i := range replies {
			wg.Go(func() { _, replies[i] = c.confirm(who, q.ID, false) })
		}
		wg.Wait()
		for _, r := range replies {
			if r != want {
				c.Errorf("%s confirmada: %+v, quiero %+v", o.Tool, r, want)
			}
		}
		if _, r := c.confirm(who, q.ID, false); r != want {
			c.Errorf("%s pulsada otra vez: %+v", o.Tool, r)
		}
		rows := map[string]string{}
		if c.sync(who, rows, "", 500); rows[fmt.Sprint(o.entity, " ", body["id"])] != "" {
			c.Errorf("%s confirmada, y la fila sigue", o.Tool)
		}
		refuse("con la fila ya borrada", who, other.ID, 409)
		c.noPlain("confirmations")
	}
}

func (c *contract) confirmWrite() {
	for _, o := range c.ops {
		if o.Kind != ops.Command || o.Tool == "" {
			continue
		}
		who := c.person()
		sess := Session(c, c.env.MCP, who)
		body := c.input(who, o)
		before := c.state(who)
		res, s := c.tool(sess, o, body, true)
		q := question(res)
		if q == nil || q.Kind != "command" || strings.Contains(s, q.ID) {
			c.Fatalf("%s no pide confirmación tras leer algo de fuera: %s", o.Tool, s)
		}
		if c.state(who) != before {
			c.Errorf("%s ha escrito antes de que se confirme", o.Tool)
		}
		for _, want := range spoken(c.example(o, 0)) {
			if !strings.Contains(textx.Fold(q.Text), textx.Fold(want)) {
				c.Errorf("%s no enseña «%s» antes de escribirlo: %s", o.Tool, want, q.Text)
			}
		}
		if o.has("id") {
			c.touch(body["id"])
			before = c.state(who)
			if code, _ := c.confirm(who, q.ID, false); code != http.StatusConflict || c.state(who) != before {
				c.Errorf("%s con otro rev, aunque se lea igual (Ask da el de la fila en Rev): %d, quiero 409 y que no la haga", o.Tool, code)
			}
			if res, s = c.tool(sess, o, body, true); question(res) == nil {
				c.Fatalf("%s no lo pregunta otra vez: %s", o.Tool, s)
			}
			q = question(res)
		}
		if code, r := c.confirm(who, q.ID, false); code != 200 || !r.Done {
			c.Errorf("%s confirmada: %d %+v", o.Tool, code, r)
		}
		if c.state(who) == before {
			c.Errorf("%s confirmada, y no ha escrito nada", o.Tool)
		}
		c.noPlain("confirmations")
	}
}

var isoDay = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)

// spoken es lo que la persona tiene que leer de una entrada: los textos, los importes y los
// años de las fechas.
func spoken(v any) (out []string) {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if n, ok := v[k].(json.Number); ok && strings.HasSuffix(k, "_cents") && n != "0" {
				cents, _ := n.Int64()
				out = append(out, fmtes.Euros(float64(cents)/100))
			} else if k != "id" && k != "if_rev" {
				out = append(out, spoken(v[k])...)
			}
		}
	case []any:
		for _, x := range v {
			out = append(out, spoken(x)...)
		}
	case string:
		if isoDay.MatchString(v) {
			out = append(out, v[:4])
		} else if v != strings.ToLower(v) || strings.Contains(v, " ") {
			out = append(out, v)
		}
	}
	return out
}

func (c *contract) agentView() {
	who := c.person()
	sess := Session(c, c.env.MCP, who)
	list, err := sess.ListTools(c.Context(), nil)
	if err != nil {
		c.Fatal(err)
	}
	hidden := regexp.MustCompile(`"(rev|if_rev|\w+_cents)"\s*:|\$ref`)
	for _, o := range c.ops {
		if o.Tool == "" {
			continue
		}
		i := slices.IndexFunc(list.Tools, func(t *mcp.Tool) bool { return t.Name == o.Tool })
		if i < 0 {
			c.Errorf("%s no está entre las tools: ¿se ha llamado a Mount?", o.Tool)
			continue
		}
		t := list.Tools[i]
		var meta ops.OpMeta
		json.Unmarshal([]byte(mustJSON(t.Meta[ops.MetaOp])), &meta)
		if meta != (ops.OpMeta{ID: o.ID, Kind: o.Kind.String()}) || t.OutputSchema != nil {
			c.Errorf("%s: %+v", o.Tool, meta)
		}
		if found := hidden.FindString(mustJSON(t.InputSchema)); found != "" {
			c.Errorf("%s ofrece %s", o.Tool, found)
		}
		if o.Kind == ops.Destructive {
			continue
		}
		res, s := c.tool(sess, o, c.input(who, o), false)
		if res.IsError || !json.Valid([]byte(s)) || len(s) > 10<<10 {
			c.Errorf("%s: %.300s", o.Tool, s)
		} else if found := hidden.FindString(s); found != "" {
			c.Errorf("%s contesta con %s: %.300s", o.Tool, found, s)
		}
		for _, bad := range []map[string]any{{"inventado": 1}, {"amount_cents": 1}, {"if_rev": 1}} {
			args := forAgent(c.example(o, 0)).(map[string]any)
			maps.Copy(args, bad)
			r, err := sess.CallTool(c.Context(), &mcp.CallToolParams{Name: o.Tool, Arguments: args})
			if err != nil || !r.IsError || !strings.Contains(text(r), "No conozco") {
				c.Errorf("%s con %v: %v %v", o.Tool, bad, r, err)
			}
		}
	}
}

// broken rompe la base dos veces. Primero, solo las tablas de la app: con las del motor en su
// sitio se llega a Handle y a Ask, que es donde una app podría enseñar el error de dentro.
// Después, todas.
func (c *contract) broken() {
	who := c.person()
	c.create(who, c.anyEntity(), 0) // para que «changes» tenga algo que leer
	sess := Session(c, c.env.MCP, who)
	logs := &Log{}
	c.env.Log = slog.New(slog.NewTextHandler(logs, nil))
	const engine = `'changes', 'sync_floor', 'idempotency', 'confirmations'`
	for _, round := range []struct {
		name   string
		all    bool
		tables string
	}{
		// Tampoco la de personas, de la que dependen las del motor: ready fallaría antes.
		{"sin las tablas de la app", false, `SELECT t.relname::text FROM pg_class t WHERE t.relnamespace = current_schema()::regnamespace AND t.relkind = 'r'
			AND t.relname NOT IN (` + engine + `) AND NOT EXISTS (SELECT FROM pg_constraint f JOIN pg_class e ON e.oid = f.conrelid
				WHERE f.contype = 'f' AND f.confrelid = t.oid AND e.relname IN (` + engine + `))`},
		{"sin ninguna tabla", true, `SELECT tablename FROM pg_tables WHERE schemaname = current_schema()`},
	} {
		for _, table := range c.names(round.tables) {
			c.sql(`DROP TABLE IF EXISTS ` + pgx.Identifier{table}.Sanitize() + ` CASCADE`)
		}
		failed := 0
		for _, o := range c.ops {
			body := c.example(o, 0)
			r := c.do(who, o.ID, body)
			_, m, _ := r.error()
			// Lo que no usa las tablas de la app puede salir bien. Decir que la culpa es de
			// quien lo pide, o que la fila no existe, no.
			generic := (r.code == 500 || r.code == 503) && (strings.HasPrefix(m, "Algo ha fallado") || strings.HasPrefix(m, "Ahora mismo no responde"))
			if generic {
				failed++
			} else if r.code != 200 || round.all {
				c.Errorf("%s, %s: %d %s", o.ID, round.name, r.code, r.raw)
			}
			for _, outside := range []bool{false, true} { // con true, también pregunta lo que escribe
				if o.Tool == "" {
					break
				}
				res, s := c.tool(sess, o, body, outside)
				if fine := !res.IsError || question(res) != nil; fine && round.all || !fine && !strings.HasPrefix(s, "algo ha fallado") {
					c.Errorf("%s, %s: %s", o.Tool, round.name, s)
				}
			}
			for _, s := range spoken(body) {
				if len(s) > 4 && strings.Contains(logs.String(), s) {
					c.Errorf("%s: el registro lleva %q", o.ID, s)
				}
			}
		}
		if failed == 0 {
			c.Errorf("%s no ha fallado ninguna operación: la prueba no comprueba nada", round.name)
		}
	}
	if s := logs.String(); !strings.Contains(s, "SQLSTATE") || strings.Contains(s, who) {
		c.Errorf("el registro no dice qué ha fallado, o dice de quién era: %.500s", s)
	}
	// Y con el servidor de la base sin contestar.
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	if r := c.post(ctx, who, c.ops[0].ID, string(c.ops[0].Example)); r.code != http.StatusServiceUnavailable || r.h.Get("Retry-After") == "" {
		c.Errorf("sin tiempo: %d %v", r.code, r.h)
	}
}
