// Package ops define cada cosa que se puede hacer en una app una sola vez y la ofrece por
// tres caras: los formularios de su web, la API (/api/v1) y la tool del asistente. El motor
// pone lo que es igual en todas: quién llama, permisos, lectura estricta, transacción,
// repetir sin duplicar, no pisar lo de otro, sincronizar y confirmar lo que borra.
//
// Cómo se usa: docs/CONVENTIONS.md, «Operaciones».
package ops

import (
	"context"
	"encoding/json/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/app"
	"homeserver/platform/version"
)

// Kind es lo que hace una operación con los datos.
type Kind uint8

const (
	Query       Kind = iota // solo lee
	Command                 // cambia algo que se puede volver a cambiar
	Destructive             // borra
)

func (k Kind) String() string {
	switch k {
	case Query:
		return "query"
	case Command:
		return "command"
	case Destructive:
		return "destructive"
	}
	return "?"
}

// Via es la cara por la que llega una llamada.
type Via uint8

const (
	Web   Via = iota // un formulario de la app
	API              // /api/v1, por la pasarela
	Agent            // la tool, por /mcp
)

func (v Via) String() string {
	switch v {
	case Web:
		return "web"
	case API:
		return "api"
	case Agent:
		return "agent"
	}
	return "?"
}

// Call es una llamada: quién, por dónde, cuándo y con qué transacción.
type Call struct {
	Who app.Identity
	Via Via
	Now time.Time
	Tx  pgx.Tx // toda consulta va por aquí; nunca por env.DB

	reg   *Registry // para los cursores
	op    string
	after []func()
}

// After apunta algo que hacer cuando ya esté guardado (despertar una tarea que lo va a
// leer). Si la transacción falla o se repite, lo de esa vez no se hace.
func (c *Call) After(do func()) { c.after = append(c.after, do) }

// Owner es el dueño de los datos.
func (c *Call) Owner() string { return c.Who.User }

// Op es una operación.
type Op[In, Out any] struct {
	ID    string // «movement.create»: <entidad>.<verbo>
	Title string // «Borrar un movimiento»: encabeza el botón y OpenAPI
	Doc   string // para el modelo y OpenAPI
	Kind  Kind
	Tool  string // nombre de la tool; vacío, no se ofrece al asistente
	// Live es una consulta que depende de algo que no sale en changes (los titulares que se
	// recogen, tablas sin disparadores): su ETag es la huella de la respuesta.
	Live    bool
	Example In // para OpenAPI y los tests; obligatorio si escribe
	// Ask dice qué se va a hacer, para preguntárselo a la persona; obligatorio si la
	// operación escribe y tiene Tool.
	Ask    func(ctx context.Context, c *Call, in In) (Ask, error)
	Handle func(ctx context.Context, c *Call, in In) (Out, error)
}

// Ask es lo que se le pregunta a la persona, sacado de lo guardado.
type Ask struct {
	Text string // una línea, hasta 600 letras, con todo lo que se va a escribir
	Rev  int64  // el de la fila que se toca; 0, ninguna
}

// Registry son las operaciones de una app.
type Registry struct {
	env      *app.Env
	now      func() time.Time
	ready    func(ctx context.Context, owner string) error
	ops      []*operation // por id
	entities []*entity
	version  string // de la forma de las respuestas: entra en el ETag
	mounted  bool
}

// operation es una Op sin sus tipos, que es como la ve el motor.
type operation struct {
	id, title, doc, tool string

	kind     Kind
	live     bool
	in, out  reflect.Type
	inShape  *shape
	outShape func() *shape
	example  []byte
	pageIn   []int // dónde está PageIn en la entrada; nil, no pagina
	idIn     []int // y dónde el id de la fila

	newIn  func() any // *In
	ask    func(ctx context.Context, c *Call, in any) (Ask, error)
	handle func(ctx context.Context, c *Call, in any) (any, error)
}

// entity es algo que se sincroniza: sale por «changes».
type entity struct {
	name string
	typ  reflect.Type
	load func(ctx context.Context, c *Call, ids []string) (map[string]any, error)
}

// Info describe una operación, para apptest.
type Info struct {
	ID, Tool string
	Kind     Kind
	Example  []byte
}

// New no toca la base ni env.Mux: sirve también para describir (OpenAPI). ready da de alta
// a la persona; va antes de la transacción y con el pool. Puede ser nil.
func New(env *app.Env, now func() time.Time, ready func(ctx context.Context, owner string) error) *Registry {
	return &Registry{env: env, now: now, ready: ready, version: version.Version}
}

// Add apunta una operación. Entra en pánico si está mal declarada, y la app no arranca.
func Add[In, Out any](r *Registry, op Op[In, Out]) *Action[In, Out] {
	o := &operation{id: op.ID, title: op.Title, doc: op.Doc, tool: op.Tool, kind: op.Kind, live: op.Live,
		in: reflect.TypeFor[In](), out: reflect.TypeFor[Out](), newIn: func() any { return new(In) }}
	if op.Ask != nil {
		o.ask = func(ctx context.Context, c *Call, in any) (Ask, error) { return op.Ask(ctx, c, *in.(*In)) }
	}
	if op.Handle != nil {
		o.handle = func(ctx context.Context, c *Call, in any) (any, error) { return op.Handle(ctx, c, *in.(*In)) }
	}
	if op.ID == changesID {
		panic("ops: " + r.env.Name + ": «changes» la pone AddEntity")
	}
	r.add(o, op.Example)
	return &Action[In, Out]{r, o}
}

func (r *Registry) add(o *operation, example any) {
	bad := func(why string) { panic("ops: " + r.env.Name + " " + o.id + ": " + why) }
	entity, verb, _ := strings.Cut(o.id, ".")
	switch writes := o.kind != Query; {
	case r.mounted:
		bad("se apunta después de Mount")
	case o.id != changesID && (!isName(entity) || !isName(verb)):
		bad("el id es <entidad>.<verbo>, en minúsculas")
	case o.kind > Destructive:
		bad("de esa clase no hay")
	case o.title == "" || o.doc == "" || o.handle == nil:
		bad("faltan Title, Doc o Handle")
	case o.in.Kind() != reflect.Struct || o.out.Kind() != reflect.Struct:
		bad("la entrada y la salida son structs")
	case writes && o.tool != "" && o.ask == nil:
		bad("escribe y tiene Tool: falta Ask")
	case o.tool != "" && (!strings.HasPrefix(o.tool, r.env.Name+"_") || !isName(o.tool)):
		bad("la tool se llama " + r.env.Name + "_<verbo>")
	}
	for _, other := range r.ops {
		if other.id == o.id || o.tool != "" && other.tool == o.tool {
			bad("el id o la tool están repetidos")
		}
	}
	o.inShape = shapeOf(o.in)
	o.outShape = sync.OnceValue(func() *shape { return shapeOf(o.out) })
	required := false
	for _, f := range o.inShape.fields {
		required = required || f.required
		if f.required && f.hidden && o.tool != "" {
			bad("el modelo no puede mandar «" + f.name + "», y es obligatorio")
		}
	}
	if f, ok := o.in.FieldByName("PageIn"); ok && f.Type == reflect.TypeFor[PageIn]() {
		o.pageIn = f.Index
	}
	for _, f := range reflect.VisibleFields(o.in) {
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name == "id" && f.Type.Kind() == reflect.String {
			o.idIn = f.Index
		}
	}
	if o.kind != Query && required && reflect.ValueOf(example).IsZero() {
		bad("falta Example")
	}
	var err error
	if o.example, err = json.Marshal(example); err != nil {
		bad("el Example no se puede escribir")
	}
	if o.kind != Query {
		in := o.newIn()
		if _, err := o.inShape.read(o.example, in, false); err != nil {
			bad("el Example no vale: " + err.Error())
		}
		if err := o.check(in); err != nil {
			bad("el Example no vale: su id es un uuid en minúsculas")
		}
	}
	at, _ := slices.BinarySearchFunc(r.ops, o.id, func(x *operation, id string) int { return strings.Compare(x.id, id) })
	r.ops = slices.Insert(r.ops, at, o)
}

// isName: minúsculas y _, como en la dirección (internal/gateway/api.go).
func isName(s string) bool {
	for _, c := range s {
		if c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return s != ""
}

func (r *Registry) find(id string) *operation {
	at, ok := slices.BinarySearchFunc(r.ops, id, func(x *operation, id string) int { return strings.Compare(x.id, id) })
	if !ok {
		return nil
	}
	return r.ops[at]
}

// AddEntity apunta una entidad de las que salen por «changes»: T es como la ve un
// programa, con «id» y «rev». load lee las filas de la persona que tienen esos ids; las
// que no estén, no van en el mapa.
func AddEntity[T any](r *Registry, name string, load func(ctx context.Context, c *Call, ids []string) (map[string]T, error)) {
	e := &entity{name: name, typ: reflect.TypeFor[T](), load: func(ctx context.Context, c *Call, ids []string) (map[string]any, error) {
		rows, err := load(ctx, c, ids)
		if err != nil {
			return nil, err
		}
		out := make(map[string]any, len(rows))
		for id, row := range rows {
			out[id] = row
		}
		return out, nil
	}}
	s := shapeOf(e.typ)
	if !isName(name) || s.kind != object || s.find("id", false) < 0 || s.find("rev", false) < 0 || load == nil {
		panic("ops: " + r.env.Name + ": la entidad " + name + " tiene que ser un struct con «id» y «rev», y su load")
	}
	for _, other := range r.entities {
		if other.name == name {
			panic("ops: " + r.env.Name + ": la entidad " + name + " está dos veces")
		}
	}
	if len(r.entities) == 0 {
		r.addChanges()
	}
	r.entities = append(r.entities, e)
}

// Mount pone en marcha las caras que no son la web: /api/v1/, ConfirmPath y las tools.
func (r *Registry) Mount() {
	r.mounted = true
	r.env.Mux.HandleFunc(apiPrefix, r.serveAPI)
	r.env.Mux.HandleFunc(ConfirmPath, r.serveConfirm)
	for _, o := range r.ops {
		if o.tool != "" {
			r.addTool(o)
		}
	}
}

// Ops son las operaciones, para apptest.
func (r *Registry) Ops() []Info {
	var out []Info
	for _, o := range r.ops {
		out = append(out, Info{ID: o.id, Tool: o.tool, Kind: o.kind, Example: slices.Clone(o.example)})
	}
	return out
}

// Action es una operación registrada: con ella llaman los formularios.
type Action[In, Out any] struct {
	r *Registry
	o *operation
}

// Do la ejecuta por la cara Web. Los errores salen como los da Handle, para que la página
// diga lo de siempre.
func (a *Action[In, Out]) Do(ctx context.Context, who app.Identity, in In) (Out, error) {
	start := time.Now()
	res, err := a.r.run(ctx, &request{op: a.o, who: who, via: Web, in: &in})
	a.r.log(a.o.id, Web, "", start, err)
	out, _ := res.out.(Out)
	return out, err
}

// PageIn se incrusta en la entrada de una lista.
type PageIn struct {
	Limit  int    `json:"limit,omitzero" jsonschema:"cuántos como mucho, de 1 a 200; por defecto 50"`
	Cursor string `json:"cursor,omitempty" jsonschema:"para seguir: el next_cursor de la página anterior"`
}

// Size es cuántos caben: 50 si no se dijo. De 1 a 200, que lo comprueba el motor.
func (p PageIn) Size() int {
	if p.Limit == 0 {
		return defaultPage
	}
	return p.Limit
}

const (
	defaultPage = 50
	maxPage     = 200
)

// Page es la salida de una lista, sola o incrustada.
type Page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// IfRev se incrusta en la entrada de lo que cambia o borra una fila.
type IfRev struct {
	// El campo no se llama como su tipo: incrustado, el nombre del tipo lo taparía, y
	// jsonschema no lo vería.
	Rev int64 `json:"if_rev,omitzero" jsonschema:"el rev que se vio; si la fila ha cambiado desde entonces, no se toca"`
}

// Check da Conflict si se dijo un rev y no es el de ahora; current es la fila de ahora.
func (i IfRev) Check(rev int64, current any) error {
	if i.Rev != 0 && i.Rev != rev {
		return Conflict("Ha cambiado desde que lo abriste.", current)
	}
	return nil
}

// Empty es la entrada o la salida de lo que no lleva nada.
type Empty struct{}

// Scopes son los permisos de quien llama. Hoy todos los tienen todos; la 3c2 los pondrá
// según el dispositivo.
type Scopes uint8

const (
	Read Scopes = 1 << iota
	WriteScope
	Delete
	All = Read | WriteScope | Delete
)

type scopesKey struct{}

// WithScopes limita lo que se puede hacer con ese contexto. Sin él, All.
func WithScopes(ctx context.Context, s Scopes) context.Context {
	return context.WithValue(ctx, scopesKey{}, s)
}

func scopesOf(ctx context.Context) Scopes {
	if s, ok := ctx.Value(scopesKey{}).(Scopes); ok {
		return s
	}
	return All
}
