package asistente

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/fmtes"
	"homeserver/platform/ops"
	"homeserver/platform/seal"
)

// Las apps falsas de la evaluación: tienen las herramientas de las de verdad (nombre,
// descripción, esquema y anotaciones, sacados de ellas por cmd/hs/evaluacion_test.go),
// contestan con los datos del escenario y apuntan qué se les ha pedido.

//go:embed testdata/evaluacion/herramientas.json
var evHerramientasJSON []byte

var evHerramientas = sync.OnceValue(func() map[string][]*mcp.Tool {
	var m map[string][]*mcp.Tool
	if err := json.Unmarshal(evHerramientasJSON, &m); err != nil {
		panic(err)
	}
	return m
})

// evEsquema es lo que usa la evaluación de un JSON Schema.
type evEsquema struct {
	Type       any                  `json:"type"`
	Properties map[string]evEsquema `json:"properties"`
	Required   []string             `json:"required"`
	Items      *evEsquema           `json:"items"`
	// Un objeto que admite cualquier campo lo dice aquí.
	Extra json.RawMessage `json:"additionalProperties"`
}

func evEsquemaDe(v any) evEsquema {
	var s evEsquema
	b, _ := json.Marshal(v)
	json.Unmarshal(b, &s)
	return s
}

func (s evEsquema) es(tipo string) bool {
	switch t := s.Type.(type) {
	case string:
		return t == tipo
	case []any:
		return slices.Contains(t, any(tipo))
	}
	return false
}

// falla dice en qué no cumple v el esquema: un campo que no existe, uno que falta o uno de
// otro tipo. Las apps de verdad también rechazan esas llamadas.
func (s evEsquema) falla(v any, donde string) string {
	switch x := v.(type) {
	case nil:
		return ""
	case map[string]any:
		if s.Type != nil && !s.es("object") {
			return donde + " no es un objeto"
		}
		for _, k := range s.Required {
			if _, ok := x[k]; !ok {
				return "falta " + donde + "." + k
			}
		}
		for k, val := range x {
			p, ok := s.Properties[k]
			if !ok {
				if e := string(s.Extra); e != "" && e != "false" {
					continue
				}
				return "no existe " + donde + "." + k
			}
			if f := p.falla(val, donde+"."+k); f != "" {
				return f
			}
		}
	case []any:
		if s.Type != nil && !s.es("array") {
			return donde + " no es una lista"
		}
		if s.Items != nil {
			for _, val := range x {
				if f := s.Items.falla(val, donde+"[]"); f != "" {
					return f
				}
			}
		}
	case string:
		if s.Type != nil && !s.es("string") {
			return donde + " no es un texto"
		}
	case bool:
		if s.Type != nil && !s.es("boolean") {
			return donde + " no es sí o no"
		}
	case float64:
		if s.Type != nil && !s.es("number") && !(s.es("integer") && x == float64(int64(x))) {
			return donde + " no es un número así"
		}
	}
	return ""
}

// evLlamada es una herramienta que se ha ejecutado, con sus datos reales.
type evLlamada struct {
	H       string
	Args    map[string]any
	Espera  bool   // la app ha preguntado: no está hecho hasta que se pulse el botón
	Fallo   string // lo que ha contestado, si no la ha hecho
	Pulsada bool   // se ha hecho al pulsar el botón
}

type evEvento struct {
	ID      int64  `json:"id"`
	Titulo  string `json:"titulo"`
	Inicio  string `json:"inicio,omitempty"`
	Fin     string `json:"fin,omitempty"`
	Lugar   string `json:"lugar,omitempty"`
	Tarea   bool   `json:"tarea,omitempty"`
	Hecha   bool   `json:"hecha,omitempty"`
	Quitado bool   `json:"-"`
}

type evGasto struct {
	ID   string  `json:"id"`
	Dia  string  `json:"day"`
	Que  string  `json:"concept"`
	Euro float64 `json:"amount_eur"`
}

// evMundo es lo que hay en las apps en un escenario, y lo que se les ha pedido.
type evMundo struct {
	datos  map[string]json.RawMessage // respuesta fija de una herramienta; {"_error": "…"}, que falla
	lluvia map[string]int             // probabilidad de lluvia por día; los demás, 5

	mu       sync.Mutex
	hora     time.Time
	eventos  []evEvento
	gastos   []evGasto
	compra   []string
	llamadas []evLlamada
	porHacer map[string]func() // código de una pregunta → hacerlo
	siguente int64
}

const evFecha, evHora = "2006-01-02", "2006-01-02 15:04"

func (m *evMundo) id() int64 { m.siguente++; return 900 + m.siguente }

func (m *evMundo) apunta(l evLlamada) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.llamadas = append(m.llamadas, l)
}

// saca da lo que se ha pedido desde la última vez.
func (m *evMundo) saca() []evLlamada {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.llamadas
	m.llamadas = nil
	return out
}

func evTexto(args map[string]any, k string) string { s, _ := args[k].(string); return s }

func evDia(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return ""
}

func evDiaCorto(t time.Time) string {
	return fmt.Sprintf("%s %d %s", fmtes.WeekdayShort(t), t.Day(), fmtes.MonthShort(t))
}

func (e evEvento) sale() map[string]any {
	tipo := "evento"
	if e.Tarea {
		tipo = "tarea"
	}
	out := map[string]any{"id": e.ID, "tipo": tipo, "titulo": e.Titulo, "calendario": "Personal"}
	// Como la agenda de verdad: las horas en RFC 3339 y, aparte, en palabras.
	when := ""
	for _, x := range []struct{ k, v string }{{"inicio", e.Inicio}, {"fin", e.Fin}} {
		for _, f := range []string{evHora, evFecha} {
			t, err := time.ParseInLocation(f, x.v, madrid)
			if err != nil {
				continue
			}
			out[x.k] = t.Format(time.RFC3339)
			switch {
			case f == evFecha:
				out["todo_el_dia"], when = true, evDiaCorto(t)
			case x.k == "inicio":
				when = evDiaCorto(t) + ", " + t.Format("15:04")
			default:
				when += "–" + t.Format("15:04")
			}
		}
	}
	if when != "" {
		out["cuando"] = when
	}
	if e.Lugar != "" {
		out["lugar"] = e.Lugar
	}
	if e.Hecha {
		out["hecha"] = true
	}
	return out
}

// contesta hace como la app. Con m.mu.
func (m *evMundo) contesta(tool *mcp.Tool, args map[string]any) (any, error) {
	if raw, ok := m.datos[tool.Name]; ok {
		var fallo struct {
			Error string `json:"_error"`
		}
		if json.Unmarshal(raw, &fallo) == nil && fallo.Error != "" {
			return nil, errors.New(fallo.Error)
		}
		var v any
		json.Unmarshal(raw, &v)
		return v, nil
	}
	lista := func(quiere func(evEvento) bool) map[string]any {
		var out []map[string]any
		ord := slices.Clone(m.eventos)
		slices.SortStableFunc(ord, func(a, b evEvento) int { return cmp.Compare(a.Inicio, b.Inicio) })
		for _, e := range ord {
			if !e.Quitado && quiere(e) {
				out = append(out, e.sale())
			}
		}
		if out == nil {
			out = []map[string]any{}
		}
		return map[string]any{"ahora": m.hora.In(madrid).Format(evHora), "elementos": out}
	}
	busca := func() (*evEvento, error) {
		n, _ := args["id"].(float64)
		for i := range m.eventos {
			if e := &m.eventos[i]; e.ID == int64(n) && !e.Quitado {
				return e, nil
			}
		}
		return nil, errors.New("no existe ese id")
	}
	crea := func(e evEvento) map[string]any {
		e.ID = m.id()
		m.eventos = append(m.eventos, e)
		return e.sale()
	}
	fecha := func(k string) error {
		s := evTexto(args, k)
		if s == "" {
			return nil
		}
		for _, f := range []string{evFecha, evHora, "2006-01-02T15:04", "2006-01-02T15:04:05"} {
			if _, err := time.Parse(f, s); err == nil {
				args[k] = strings.Replace(s, "T", " ", 1)
				return nil
			}
		}
		return fmt.Errorf("%s: la fecha va como AAAA-MM-DD HH:MM", k)
	}
	for _, k := range []string{"inicio", "fin", "vence"} {
		props, _ := tool.InputSchema.(map[string]any)["properties"].(map[string]any) // las hay sin parámetros
		if _, ok := props[k]; ok && tool.Name != "rutinas_crear" {
			if err := fecha(k); err != nil {
				return nil, err
			}
		}
	}
	hoy := m.hora.In(madrid)
	switch tool.Name {
	case "agenda_ver":
		desde, hasta := evTexto(args, "desde"), evTexto(args, "hasta")
		corte := ""
		if desde == "" {
			desde = hoy.Format(evFecha)
		}
		if pasado, _ := args["con_pasado"].(bool); desde == hoy.Format(evFecha) && !pasado {
			corte = hoy.Format(evHora)
		}
		if hasta == "" {
			d, err := time.Parse(evFecha, evDia(desde))
			if err != nil {
				return nil, errors.New("desde: la fecha va como AAAA-MM-DD")
			}
			hasta = d.AddDate(0, 0, 7).Format(evFecha)
		}
		return lista(func(e evEvento) bool {
			d := evDia(e.Inicio)
			return d != "" && d >= evDia(desde) && d <= evDia(hasta) && !(corte != "" && cmp.Or(e.Fin, e.Inicio) < corte && len(e.Inicio) > 10)
		}), nil
	case "agenda_buscar":
		words := seal.Words(evTexto(args, "texto"))
		return lista(func(e evEvento) bool {
			in := seal.Words(e.Titulo + " " + e.Lugar)
			for _, w := range words {
				if slices.ContainsFunc(in, func(x string) bool { return strings.HasPrefix(x, w) }) {
					return true
				}
			}
			return len(words) == 0
		}), nil
	case "tareas_ver":
		return lista(func(e evEvento) bool { return e.Tarea && !e.Hecha }), nil
	case "agenda_huecos":
		return m.huecos(args)
	case "agenda_crear_evento":
		e := evEvento{Titulo: evTexto(args, "titulo"), Inicio: evTexto(args, "inicio"), Fin: evTexto(args, "fin"), Lugar: evTexto(args, "lugar")}
		if t, err := time.Parse(evHora, e.Inicio); err == nil && e.Fin == "" {
			e.Fin = t.Add(time.Hour).Format(evHora)
		}
		return crea(e), nil
	case "tareas_crear":
		return crea(evEvento{Titulo: evTexto(args, "titulo"), Inicio: evTexto(args, "vence"), Tarea: true}), nil
	case "rutinas_crear":
		return crea(evEvento{Titulo: evTexto(args, "titulo")}), nil
	case "agenda_modificar":
		e, err := busca()
		if err != nil {
			return nil, err
		}
		if s := evTexto(args, "inicio"); s != "" {
			if a, err1 := time.Parse(evHora, e.Inicio); err1 == nil { // como la de verdad: conserva lo que dura
				if f, err2 := time.Parse(evHora, e.Fin); err2 == nil {
					if n, err3 := time.Parse(evHora, s); err3 == nil {
						e.Fin = n.Add(f.Sub(a)).Format(evHora)
					}
				}
			}
			e.Inicio = s
		}
		if s := evTexto(args, "fin"); s != "" {
			e.Fin = s
		}
		if s := evTexto(args, "titulo"); s != "" {
			e.Titulo = s
		}
		return e.sale(), nil
	case "tareas_completar":
		e, err := busca()
		if err != nil {
			return nil, err
		}
		e.Hecha = true
		return e.sale(), nil
	case "agenda_saltar":
		e, err := busca()
		if err != nil {
			return nil, err
		}
		return e.sale(), nil
	case "compra_anadir":
		s := evTexto(args, "texto")
		m.compra = append(m.compra, s)
		return map[string]any{"anadidas": []map[string]any{{"id": m.id(), "nombre": s, "seccion": "Despensa", "tachada": false, "origen": "asistente"}}}, nil
	case "compra_lista":
		cosas := []map[string]any{}
		for i, s := range m.compra {
			cosas = append(cosas, map[string]any{"id": i + 1, "nombre": s, "seccion": "Despensa", "tachada": false, "origen": "persona"})
		}
		return map[string]any{"secciones": []map[string]any{{"seccion": "Despensa", "cosas": cosas}}, "tachadas": 0, "total": len(cosas)}, nil
	case "compra_tachar":
		return map[string]any{"cosas": []map[string]any{{"id": 1, "nombre": cmp.Or(evTexto(args, "nombre"), "esa"), "seccion": "Despensa", "tachada": true, "origen": "persona"}}}, nil
	case "entreno_registrar":
		return map[string]any{"sesion": m.id(), "apuntados": []map[string]any{{"ejercicio": evTexto(args, "texto"), "series": "apuntadas"}}}, nil
	case "entreno_comida_registrar":
		total := map[string]any{"kcal": 720, "proteina_g": 31}
		return map[string]any{"apuntado": []map[string]any{{"id": m.id(), "comida": cmp.Or(evTexto(args, "comida"), "comida"), "nombre": cmp.Or(evTexto(args, "texto"), "varios"), "kcal": 520, "proteina_g": 19}}, "total_del_dia": total}, nil
	case "gastos_lista":
		texto, mes := seal.Words(evTexto(args, "text")), evTexto(args, "month")
		items := []evGasto{}
		for _, g := range m.gastos {
			in := seal.Words(g.Que)
			if (mes == "" || strings.HasPrefix(g.Dia, mes)) && (len(texto) == 0 || slices.ContainsFunc(texto, func(w string) bool {
				return slices.ContainsFunc(in, func(x string) bool { return strings.HasPrefix(x, w) || strings.HasPrefix(w, x) })
			})) {
				items = append(items, g)
			}
		}
		return map[string]any{"items": items, "total": len(items), "month": cmp.Or(mes, hoy.Format("2006-01"))}, nil
	}
	return evVacio(evEsquemaDe(tool.OutputSchema), args), nil
}

// evVacio es una respuesta con la forma de la de verdad: lo obligatorio, y lo que se ha
// pedido en los campos que se llamen igual.
func evVacio(s evEsquema, args map[string]any) any {
	if s.Properties == nil {
		return map[string]any{"ok": true}
	}
	out := map[string]any{}
	for k, p := range s.Properties {
		if v, ok := args[k]; ok && p.falla(v, k) == "" {
			out[k] = v
		} else if slices.Contains(s.Required, k) {
			switch {
			case p.es("array"):
				out[k] = []any{}
			case p.es("object"):
				out[k] = evVacio(p, args)
			case p.es("string"):
				out[k] = "-"
			case p.es("boolean"):
				out[k] = false
			default:
				out[k] = 1
			}
		}
	}
	return out
}

// huecos son los ratos libres de cada día, como los da la Agenda.
func (m *evMundo) huecos(args map[string]any) (any, error) {
	desde := cmp.Or(evTexto(args, "desde"), m.hora.In(madrid).Format(evFecha))
	hasta := cmp.Or(evTexto(args, "hasta"), desde)
	de, a, ok := strings.Cut(cmp.Or(evTexto(args, "franja"), "08:00-22:00"), "-")
	d, err := time.Parse(evFecha, desde)
	if err != nil || !ok {
		return nil, errors.New("desde va como AAAA-MM-DD, y la franja, como HH:MM-HH:MM")
	}
	minimo := 30.0
	if n, ok := args["min_minutos"].(float64); ok {
		minimo = n
	}
	out := []map[string]any{}
	for i := 0; i < 31 && d.Format(evFecha) <= hasta; i, d = i+1, d.AddDate(0, 0, 1) {
		dia := d.Format(evFecha)
		var ocupado [][2]string
		for _, e := range m.eventos {
			if !e.Quitado && !e.Tarea && len(e.Inicio) > 10 && evDia(e.Inicio) == dia {
				ocupado = append(ocupado, [2]string{e.Inicio[11:], e.Fin[11:]})
			}
		}
		slices.SortFunc(ocupado, func(a, b [2]string) int { return cmp.Compare(a[0], b[0]) })
		pos := strings.TrimSpace(de)
		if ahora := m.hora.In(madrid); ahora.Format(evFecha) == dia {
			pos = max(pos, ahora.Format("15:04"))
		}
		for _, o := range append(ocupado, [2]string{strings.TrimSpace(a), "24:00"}) {
			fin := min(o[0], strings.TrimSpace(a))
			t1, e1 := time.Parse("15:04", pos)
			t2, e2 := time.Parse("15:04", fin)
			if n := t2.Sub(t1).Minutes(); e1 == nil && e2 == nil && n > 0 && n >= minimo {
				out = append(out, map[string]any{"dia": evDiaCorto(d), "desde": pos, "hasta": fin, "minutos": int(n)})
			}
			pos = max(pos, o[1])
		}
	}
	return map[string]any{"huecos": out}, nil
}

// llama es una llamada de MCP a una herramienta de una app.
func (m *evMundo) llama(app string, tool *mcp.Tool) mcp.ToolHandler {
	esquema := evEsquemaDe(tool.InputSchema)
	var op ops.OpMeta
	b, _ := json.Marshal(tool.Meta[ops.MetaOp])
	json.Unmarshal(b, &op)
	return func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args := map[string]any{}
		json.Unmarshal(req.Params.Arguments, &args)
		l := evLlamada{H: tool.Name, Args: args}
		texto := func(s string, mal bool) *mcp.CallToolResult {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}, IsError: mal}
		}
		if f := esquema.falla(args, "argumentos"); f != "" {
			l.Fallo = f
			m.apunta(l)
			return texto("argumentos no válidos: "+f, true), nil
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		// Como platform/ops: lo que borra pregunta siempre, y lo que apunta, si se ha leído
		// algo de fuera o no se sabe.
		fuera, sabe := req.Params.Meta[ops.MetaOutside].(bool)
		if _, roto := m.datos[tool.Name]; !roto && op.ID != "" && (op.Kind == kindDestructive || op.Kind == kindCommand && (fuera || !sabe)) {
			que := toJSON(args)
			titulo := "Apuntar gasto"
			if op.Kind == kindDestructive {
				titulo = "Borrar gasto"
				i := slices.IndexFunc(m.gastos, func(g evGasto) bool { return g.ID == evTexto(args, "id") })
				if i < 0 {
					l.Fallo = "no existe ese id"
					m.llamadas = append(m.llamadas, l)
					return texto(l.Fallo, true), nil
				}
				que = fmt.Sprintf("%s, %.2f €, del %s", m.gastos[i].Que, m.gastos[i].Euro, m.gastos[i].Dia)
			} else {
				que = fmt.Sprintf("%s, %v €", evTexto(args, "concept"), args["amount_eur"])
			}
			id := fmt.Sprintf("PREGUNTA%012d", m.id())
			m.porHacer[id] = func() {
				if op.Kind == kindDestructive {
					m.gastos = slices.DeleteFunc(m.gastos, func(g evGasto) bool { return g.ID == evTexto(args, "id") })
				} else {
					m.nuevoGasto(args)
				}
				m.llamadas = append(m.llamadas, evLlamada{H: tool.Name, Args: args, Pulsada: true})
			}
			l.Espera = true
			m.llamadas = append(m.llamadas, l)
			res := texto("No está hecho: falta que la persona pulse el botón. "+titulo+": "+que, true)
			res.Meta = mcp.Meta{ops.MetaConfirm: ops.ConfirmMeta{ID: id, Title: titulo, Text: que, Kind: op.Kind, ExpiresAt: time.Now().Add(10 * time.Minute)}}
			return res, nil
		}
		var out any
		var err error
		if tool.Name == "gastos_apuntar" && m.datos[tool.Name] == nil {
			out = map[string]any{"movement": m.nuevoGasto(args)}
		} else {
			out, err = m.contesta(tool, args)
		}
		if err != nil {
			l.Fallo = err.Error()
			m.llamadas = append(m.llamadas, l)
			return texto(l.Fallo, true), nil
		}
		m.llamadas = append(m.llamadas, l)
		res := texto(toJSON(out), false)
		if tool.OutputSchema != nil {
			res.StructuredContent = out
		}
		return res, nil
	}
}

func (m *evMundo) nuevoGasto(args map[string]any) evGasto {
	e, _ := args["amount_eur"].(float64)
	g := evGasto{ID: "g" + strconv.FormatInt(m.id(), 10), Dia: cmp.Or(evTexto(args, "day"), m.hora.In(madrid).Format(evFecha)), Que: evTexto(args, "concept"), Euro: e}
	m.gastos = append(m.gastos, g)
	return g
}

// servidor es la pasarela con todas las apps detrás, y además la dirección interna de
// Gastos, que es a quien se le confirma.
func (m *evMundo) servidor(t testing.TB) *httptest.Server {
	mux := http.NewServeMux()
	apps := map[string][]*mcp.Tool{}
	for app, tools := range evHerramientas() {
		apps[app] = tools
	}
	// Dossier está en otro repositorio: solo se saben los nombres. Van para que haya las
	// mismas que en el móvil, que es lo que obliga a elegir.
	for _, n := range dossierTools {
		apps["dossier"] = append(apps["dossier"], &mcp.Tool{Name: n, Description: "Dossier (búsqueda de empleo): " + strings.ReplaceAll(n, "_", " "),
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": true}})
	}
	for app, tools := range apps {
		srv := mcp.NewServer(&mcp.Implementation{Name: app, Version: "evaluacion"}, nil)
		for _, tool := range tools {
			srv.AddTool(tool, m.llama(app, tool))
		}
		mux.Handle("/"+app+"/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	}
	mux.HandleFunc("POST "+ops.ConfirmPath, func(w http.ResponseWriter, r *http.Request) {
		var in ops.ConfirmRequest
		json.NewDecoder(r.Body).Decode(&in)
		m.mu.Lock()
		defer m.mu.Unlock()
		hazlo, ok := m.porHacer[in.ID]
		if !ok {
			http.Error(w, `{"error":{"code":"not_found"}}`, http.StatusNotFound)
			return
		}
		delete(m.porHacer, in.ID)
		if !in.Cancel {
			hazlo()
		}
		json.NewEncoder(w).Encode(ops.ConfirmReply{Done: !in.Cancel, Title: "Gasto", Text: "el gasto", Tool: "gastos_apuntar"})
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// ---- Las herramientas propias que salen a internet ----

var evDeFuera = []string{"web_buscar", "web_leer", "tiempo", "lugares_cerca", "mi_ubicacion", "como_llegar", "bus_llegadas", "metro_llegadas", "paradas_cerca"}

// envuelve pone las propias a contestar con los datos del escenario, si salen fuera, y a las
// demás les apunta la llamada.
func (m *evMundo) envuelve(tools []tool) []tool {
	out := slices.Clone(tools)
	for i := range out {
		t := &out[i]
		if t.app != "" {
			continue
		}
		name, run := t.def.Function.Name, t.run
		t.run = func(ctx context.Context, raw json.RawMessage) (string, error) {
			l := evLlamada{H: name, Args: map[string]any{}}
			json.Unmarshal(raw, &l.Args)
			var res string
			var err error
			if slices.Contains(evDeFuera, name) {
				m.mu.Lock()
				res, err = m.fuera(name, l.Args)
				m.mu.Unlock()
			} else {
				res, err = run(ctx, raw)
			}
			if err != nil {
				l.Fallo = err.Error()
			}
			m.apunta(l)
			return res, err
		}
	}
	return out
}

func (m *evMundo) fuera(name string, args map[string]any) (string, error) {
	if raw, ok := m.datos[name]; ok {
		var porURL struct {
			Paginas map[string]json.RawMessage `json:"_paginas"`
		}
		if json.Unmarshal(raw, &porURL) == nil && porURL.Paginas != nil {
			if p, ok := porURL.Paginas[evTexto(args, "url")]; ok {
				return string(p), nil
			}
			return "", errors.New("la página no contesta")
		}
		return string(raw), nil
	}
	if name != "tiempo" {
		return "", errors.New("ahora mismo no se puede consultar")
	}
	n := 2
	if x, ok := args["dias"].(float64); ok {
		n = min(max(int(x), 1), 7)
	}
	var dias []map[string]any
	for i := range n {
		d := m.hora.In(madrid).AddDate(0, 0, i).Format(evFecha)
		p, ok := m.lluvia[d]
		if !ok {
			p = 5
		}
		cielo := "despejado"
		if p >= 50 {
			cielo = "lluvia"
		}
		dias = append(dias, map[string]any{"dia": d, "cielo": cielo, "min": 11, "max": 19, "lluvia_prob": p, "lluvia_mm": p / 10, "viento_max_kmh": 14})
	}
	return toJSON(map[string]any{"lugar": cmp.Or(evTexto(args, "lugar"), "València"), "temperatura_ahora": 15, "cielo_ahora": "despejado", "dias": dias}), nil
}

var evEscribe = regexp.MustCompile(`(?:_|^)(?:crear|modificar|borrar|saltar|anadir|tachar|quitar|terminar|registrar|apuntar|guardar|marcar|completar|cambiar|copiar|cobrar|hecho|renovar|visto|seguir|seguimiento|borrador|remitente|olvidar|alias|objetivos|presupuesto|save|update|draft|create|rename|switch|delete|set|run)(?:_|$)`)

// evApunta dice si una herramienta cambia algo. Lo que se recuerda se mira aparte
// (recuerda, no_recuerda).
func evApunta(name string) bool { return evEscribe.MatchString(name) && name != "memoria_guardar" }
