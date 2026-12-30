package asistente

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"homeserver/platform/ops"
	"homeserver/platform/seal"
	"homeserver/platform/textx"
)

// El freno. Lo que se lee de fuera (un correo, una web, algo reenviado) puede pedir que se cree
// un evento o se cambie un teléfono, y el programa no sabe si lo que llama el modelo lo ha pedido
// la persona o el texto. Por eso, con algo de fuera a la vista, lo que escribe no se hace: queda
// apuntado con sus argumentos de verdad y se hace al pulsar un botón. Lo que dice el botón lo
// compone el programa con esos argumentos (frases.go), nunca el modelo.
//
// Gastos y la memoria ya preguntan por su cuenta, y siguen con la suya.

// llamada es una llamada frenada, con los datos de verdad. Va cifrada en asks.sealed.
type llamada struct {
	Tool string `json:"tool"`
	Args string `json:"args"`
}

// prefijoFreno distingue sus códigos de los de la memoria, que son de la misma app. La versión
// anterior no los conoce: al pulsarlos dice que ya no valen, y no hace nada.
const prefijoFreno = "f-"

// maxTextoAsk es lo que cabe en un botón: en Telegram, 4096 letras con todo.
const maxTextoAsk = 3500

func esFreno(app, id string) bool { return app == appPropia && strings.HasPrefix(id, prefijoFreno) }

// deRecuerdo: de un recuerdo no queda copia fuera de memories.
func (g askGuardada) deRecuerdo() bool { return g.App == appPropia && !esFreno(g.App, g.Codigo) }

// leido es lo que ha dado una consulta en este mensaje, entero: de ahí salen los nombres de los ids.
type leido struct{ tool, args, out string }

// frenada dice si una llamada tiene que esperar a su botón. Una que no se conoce cuenta como
// escritura. Haber contestado con un botón no es haber leído algo de fuera.
func (v *vueltas) frenada(t tool, name, args string) bool {
	if t.run == nil || !v.st.tainted || v.st.byButton || soloLee[name] || soloMira(name, args) {
		return false
	}
	return !(t.app == "" && strings.HasPrefix(name, "memoria_")) && t.op.Kind != kindCommand && t.op.Kind != kindDestructive
}

// miran son las que, según lo que se les pase, consultan o escriben, y con qué siguen siendo una
// consulta. Con cualquier otra cosa, escriben.
var miran = map[string][]string{"coche_mantenimiento": {"vehiculo"}, "cartera_seguimiento": nil}

func soloMira(name, args string) bool {
	con, ok := miran[name]
	vals, _ := decodeJSON(args)
	if !ok || len(vals) > 1 || len(vals) == 0 && strings.TrimSpace(args) != "" {
		return false
	}
	m, _ := first(vals).(map[string]any)
	if len(vals) == 1 && m == nil {
		return false
	}
	for k, val := range m {
		// Un null no borra lo que diga el mismo campo repetido antes: cuenta como dicho.
		if (val == nil || given(val)) && !slices.Contains(con, k) {
			return false
		}
	}
	return true
}

// pideBoton deja una llamada a la espera de su botón y da lo que se le contesta al modelo. Las de
// la misma herramienta en la misma vuelta van en un solo botón.
func (v *vueltas) pideBoton(ctx context.Context, t tool, call toolCall) string {
	name := call.Function.Name
	no := func(why string) string {
		v.apuntaFallo(name)
		return toJSON(map[string]string{"error": why})
	}
	if out, again := v.repetida(name, v.a.store.claveLlamada(name, call.Function.Arguments)); again {
		return out
	}
	if !v.p.revela(ctx, t, &call) {
		v.a.log.Warn("herramienta rechazada: llevaba datos personales fuera", "nombre", name)
		return no(refusedLabel)
	}
	args, why := argumentos(t, call.Function.Arguments)
	if why != "" {
		return no(why)
	}
	f := fraseDe(t)
	texto, why := v.enPalabras(ctx, f, name, args)
	if why != "" {
		if v.sinNombre == nil {
			v.sinNombre = map[string]int{}
		}
		if antes := v.sinNombre[name+why]; antes == 0 {
			v.sinNombre[name+why] = v.vuelta
		} else if antes < v.vuelta { // ya se le dijo que lo buscara, y no sale: que no dé vueltas
			why = noCabe(t.app, "no se sabe cómo se llama lo que lleva ese id")
		}
		return no(why)
	}
	nueva := llamada{name, toJSON(args)}
	junto := -1 // la pregunta de esta vuelta en la que cabe
	for i, q := range v.st.asked {
		if slices.Contains(q.llamadas, nueva) {
			return no(refusedAsked)
		}
		if len(q.llamadas) > 0 && q.llamadas[0].Tool == name && q.vuelta == v.vuelta {
			junto = i
		}
	}
	q := ask{app: appPropia, vuelta: v.vuelta}
	if junto >= 0 {
		q = v.st.asked[junto]
	} else if len(v.st.asked) >= maxAsks {
		return no(refusedMany)
	}
	q.llamadas, q.trozos = append(slices.Clip(q.llamadas), nueva), append(slices.Clip(q.trozos), texto)
	q.Title, q.Text = f.titulo(len(q.trozos), given(args["id"])), juntaTrozos(q.trozos)
	if textx.Line(q.Text, maxTextoAsk) != textx.Line(q.Text, 2*maxTextoAsk) {
		return no(noCabe(t.app, "esto no cabe entero en él"))
	}
	if junto >= 0 {
		v.st.asked[junto] = q
	} else {
		now, err := v.a.store.ahora(ctx)
		if err != nil {
			v.a.log.Error("preguntar", "err", toolErr(err))
			return no("no se ha hecho: ha fallado al preguntárselo a la persona; repite la llamada")
		}
		q.Kind, q.ID, q.ExpiresAt = kindCommand, prefijoFreno+rand.Text(), now.Add(duraPregunta)
		v.st.asked = append(v.st.asked, q)
	}
	v.fallos = slices.DeleteFunc(v.fallos, func(n string) bool { return n == name })
	v.hechas++
	v.a.log.Info("herramienta, con botón", "nombre", name)
	return toJSON(map[string]any{"pendiente": true, "aviso": faltaPulsar + q.Title + "."})
}

func juntaTrozos(l []string) string {
	if len(l) == 1 {
		return l[0]
	}
	out := make([]string, len(l))
	for i, s := range l {
		out[i] = fmt.Sprintf("%d) %s", i+1, s)
	}
	return strings.Join(out, " ")
}

func noCabe(app, porque string) string {
	s := "No se ha hecho: ya se ha leído algo de fuera, así que la persona tiene que confirmarlo con un botón, y " + porque + ". Dile que "
	if app != "" {
		s += "lo haga en la web, con este enlace escrito exactamente así: [[web:" + app + "]]; o que "
	}
	return s + "mande /nuevo y te lo vuelva a pedir."
}

// argumentos lee los de una llamada y mira que valgan, para no enseñar un botón que va a fallar.
// Lo que no se ve (marcas de dirección, letras de control) se quita: se guarda lo que se enseña.
func argumentos(t tool, raw string) (args map[string]any, why string) {
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	vals, ok := decodeJSON(raw)
	if args, _ = first(vals).(map[string]any); !ok || len(vals) != 1 || args == nil {
		return nil, "argumentos no válidos (JSON mal formado)"
	}
	args = limpia(args).(map[string]any)
	var s struct {
		Properties map[string]struct{ Type any }
		Required   []string
	}
	json.Unmarshal([]byte(toJSON(t.def.Function.Parameters)), &s)
	for k, val := range args {
		p, known := s.Properties[k]
		if !known && len(s.Properties) > 0 {
			return nil, "no se ha hecho: no tiene ningún argumento «" + textx.Line(k, 40) + "»"
		}
		if val == nil { // un nulo es no decirlo
			delete(args, k)
		} else if !esDeTipo(val, p.Type) {
			return nil, "no se ha hecho: «" + k + "» no es del tipo que toca"
		}
	}
	for _, k := range s.Required {
		if _, ok := args[k]; !ok {
			return nil, "no se ha hecho: falta «" + k + "»"
		}
	}
	return args, ""
}

func first(l []any) any {
	if len(l) == 0 {
		return nil
	}
	return l[0]
}

func limpia(v any) any {
	switch x := v.(type) {
	case string:
		return textx.Clip(x, len(x))
	case []any:
		for i := range x {
			x[i] = limpia(x[i])
		}
	case map[string]any:
		for k := range x {
			x[k] = limpia(x[k])
		}
	}
	return v
}

// esDeTipo compara con el «type» de JSON Schema, que es un nombre o una lista. Sin él, vale todo.
func esDeTipo(v, tipo any) bool {
	var is []string
	switch x := v.(type) {
	case string:
		is = []string{"string"}
	case bool:
		is = []string{"boolean"}
	case json.Number:
		is = []string{"number"}
		if _, err := x.Int64(); err == nil {
			is = append(is, "integer")
		}
	case []any:
		is = []string{"array"}
	case map[string]any:
		is = []string{"object"}
	}
	switch x := tipo.(type) {
	case string:
		return slices.Contains(is, x)
	case []any:
		return slices.ContainsFunc(x, func(t any) bool { return esDeTipo(v, t) })
	}
	return true
}

// ---- Al pulsar ----

const (
	noSeSi  = "No sé si ha llegado a hacerse. Míralo antes de pedírmelo otra vez."
	maxHace = 90 * time.Second
)

// haceFrenadas hace lo que esperaba a un botón, después de volver a mirar si se puede. Es de un
// solo uso: antes de empezar se da por contestada, así que si se corta a mitad no se repite. Con
// error no se ha tocado nada y se puede volver a pulsar.
func (a *agent) haceFrenadas(ctx context.Context, c config, q filaAsk, si bool) (reply ops.ConfirmReply, outcome string, err error) {
	reply.Title = q.Titulo
	if !si {
		return reply, saidNotDone, nil
	}
	now, err := a.store.ahora(ctx)
	if err != nil {
		return reply, "", errRetry
	}
	// Con el reloj atrasado no se sabe cuánto hace: tampoco vale.
	if now.After(q.Caduca) || q.Caduca.Sub(now) > duraPregunta+time.Minute || len(q.Llamadas) == 0 || c.AppsUser == "" {
		return reply, saidGone, nil
	}
	a.mu.Lock()
	tools := map[string]tool{}
	for _, t := range a.tools {
		tools[t.def.Function.Name] = t
	}
	a.mu.Unlock()
	st := newTurnState(c.AllowDelete)
	for _, l := range q.Llamadas {
		t, ok := tools[l.Tool]
		if !ok { // sin leer aún, tras un reinicio, o su app no contesta
			return reply, "", errRetry
		}
		if t.app != "" && !slices.Contains(c.Apps, t.app) || st.refuse(tools, l.Tool, l.Args) != "" {
			return reply, saidNotDone, nil
		}
	}
	antes := q.askGuardada
	antes.Llamadas, antes.Fin = nil, noSeSi
	sealed, err := a.store.box.SealJSON(sealAsk, antes)
	if err != nil {
		return reply, "", err
	}
	tag, err := a.store.db.Exec(ctx, `UPDATE asks SET state = 'no', sealed = $2, resolved_at = now() WHERE id = $1 AND state = 'pendiente'`, q.ID, sealed)
	if err != nil {
		return reply, "", errRetry
	}
	if tag.RowsAffected() == 0 {
		return reply, saidGone, nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), maxHace)
	defer cancel()
	var mal []string
	hechas, dudosa := 0, false
	for i, l := range q.Llamadas {
		var call toolCall
		call.Function.Name, call.Function.Arguments = l.Tool, l.Args
		out, err := a.runToolErr(ctx, tools, call)
		if err == nil && strings.HasPrefix(out, `{"pendiente":`) { // una app que ahora pregunta por su cuenta
			err = errors.New("la app pide confirmarlo en su web")
		}
		if err == nil {
			hechas++
			continue
		}
		s := textx.Line(err.Error(), 300)
		if noSeSabe(err) {
			s, dudosa = "no sé si ha llegado a hacerse; míralo antes de pedírmelo otra vez", true
		}
		if len(q.Llamadas) > 1 {
			s = fmt.Sprintf("la %d, %s", i+1, s)
		}
		mal = append(mal, s)
	}
	reply.Tool = q.Llamadas[0].Tool
	switch {
	case len(mal) == 0:
		reply.Done = true
		return reply, "Hecho.", nil
	case len(q.Llamadas) == 1 && dudosa:
		return reply, noSeSi, nil
	case hechas > 0 || dudosa:
		return reply, fmt.Sprintf("Se han hecho %d de %d. No: %s.", hechas, len(q.Llamadas), strings.Join(mal, "; ")), nil
	}
	return reply, saidNotDone + " " + strings.Join(mal, "; "), nil
}

// retiraFrenada contesta a quien quiere quitar una que no sabe si ha llegado: puede que ya se haya
// pulsado. La fila la cierra retiraAsk.
func (a *agent) retiraFrenada(ctx context.Context, c config, id string) (reply ops.ConfirmReply, outcome string, err error) {
	list, err := a.store.asks(ctx, conversacion(c), c.AppsUser, `x.code_key = $3`, a.store.askKey(appPropia, id))
	reply.Done = err == nil && len(list) == 1 && list[0].Estado == askHecha
	return reply, saidNotDone, err
}

// resumen es lo que queda de una pregunta en el historial: entero está en su botón.
func (q ask) resumen() string {
	if len(q.llamadas) == 0 {
		return line(q.Text)
	}
	return acorta(line(q.Text))
}

func acorta(s string) string {
	if c := cutClean(s, 600); c != s {
		return c + "…"
	}
	return s
}

// ---- El nombre de lo que lleva un id ----

var errSinNombre = errors.New("sin nombre")

const pideNombre = "No se ha hecho: la persona lo tiene que confirmar con un botón, y no se sabe el nombre de lo que lleva el id %s. Búscalo con una consulta y repite la llamada con su id, o con su nombre si lo admite."

// buscado es de qué se quiere saber el nombre: el id que va en un campo de la llamada.
type buscado struct {
	campo, id string
	lista     string   // solo lo que cuelga de esta lista
	claves    []string // los campos donde puede estar el nombre
}

// deOtro son los campos cuyo id no es de lo mismo que la herramienta: de qué consultas sale, y en
// qué lista.
var deOtro = map[string][2]string{"vehiculo": {"coche_resumen", "vehiculos"}}

// lleva dice si el campo k de un resultado es el id que se busca. Los números se repiten de una
// cosa a otra (la serie 82 no es la 82 de TVmaze), así que cuenta de qué son; lo demás no.
func (b buscado) lleva(k string, v any) bool {
	if !esID(k) || fmt.Sprint(v) != b.id {
		return false
	}
	return !esNumero(b.id) || k == b.campo || k == "id" && b.campo != "tvmaze_id"
}

func esNumero(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
}

// nombreDeID busca cómo se llama lo que tiene ese id en lo que han contestado las consultas.
// Nunca se fía del modelo para esto.
func (v *vueltas) nombreDeID(ctx context.Context, f frase, campo, id string) (string, error) {
	b := buscado{campo: campo, id: id, claves: clavesNombre}
	if f.clave != "" {
		b.claves = strings.Fields(f.clave)
	}
	de := f.de
	if otro, ok := deOtro[campo]; ok {
		de, b.lista = otro[0], otro[1]
	}
	return v.enConsultas(ctx, de, func(args string, vals []any) (string, bool) {
		names, dates := map[string]bool{}, map[string]bool{}
		for _, x := range vals {
			b.mira(x, "", names, dates)
			// Leer una oferta no repite su id: es el que se le pasó.
			if pedido, _ := decodeJSON(args); len(names) == 0 && (campo == "posting_id" || campo == "paste_id") {
				if m, _ := first(pedido).(map[string]any); m != nil && fmt.Sprint(m[campo]) == id {
					b.apunta(x, names, dates)
				}
			}
		}
		if len(names) != 1 { // ninguno, o dos cosas distintas con el mismo número
			return "", false
		}
		s := entreComillas(unico(names))
		if len(dates) == 1 {
			s += " (" + unico(dates) + ")"
		}
		return s, true
	})
}

// nombreDeOferta es la de ese número en una búsqueda de Dossier.
func (v *vueltas) nombreDeOferta(ctx context.Context, busqueda, numero string) (string, error) {
	return v.enConsultas(ctx, "search_jobs more_jobs", func(_ string, vals []any) (string, bool) {
		names := map[string]bool{}
		for _, x := range vals {
			m, _ := x.(map[string]any)
			if m == nil || fmt.Sprint(m["search_id"]) != busqueda {
				continue
			}
			list, _ := m["postings"].([]any)
			for _, o := range list {
				if o, _ := o.(map[string]any); o != nil && fmt.Sprint(o["number"]) == numero {
					buscado{claves: clavesNombre}.apunta(o, names, map[string]bool{})
				}
			}
		}
		return entreComillas(unico(names)), len(names) == 1
	})
}

// enConsultas mira con busca lo que han contestado las herramientas que empiezan por de: las de
// este mensaje, enteras, y las guardadas de la conversación; lo último, primero.
func (v *vueltas) enConsultas(ctx context.Context, de string, busca func(args string, vals []any) (string, bool)) (string, error) {
	mira := func(tool, args, out string) (string, bool) {
		if !slices.ContainsFunc(strings.Fields(de), func(p string) bool { return strings.HasPrefix(tool, p) }) {
			return "", false
		}
		vals, _ := decodeJSON(out)
		return busca(args, vals)
	}
	for _, l := range slices.Backward(v.leidos) {
		if s, ok := mira(l.tool, l.args, l.out); ok {
			return v.nombreReal(ctx, s), nil
		}
	}
	if v.guardados == nil {
		var err error
		if v.guardados, err = v.a.store.resultados(ctx, v.t.Chat, `r.state = 'hecha'`); err != nil {
			return "", err
		}
	}
	for _, r := range v.guardados {
		if s, ok := mira(r.Tool, r.Args, r.Resultado); ok {
			return v.nombreReal(ctx, s), nil
		}
	}
	return "", errSinNombre
}

func (v *vueltas) nombreReal(ctx context.Context, s string) string {
	v.p.mu.Lock()
	defer v.p.mu.Unlock()
	return v.p.reveal(ctx, s)
}

func unico(m map[string]bool) string {
	for k := range m {
		return k
	}
	return ""
}

var clavesNombre = []string{"titulo", "nombre", "asunto", "title", "name", "role", "degree", "text", "citation"}

// mira recorre un resultado y apunta los nombres de lo que lleva el id. en es la lista de la que
// cuelga v.
func (b buscado) mira(v any, en string, names, dates map[string]bool) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			b.mira(e, en, names, dates)
		}
	case map[string]any:
		for k, e := range x {
			if (b.lista == "" || b.lista == en) && b.lleva(k, e) {
				b.apunta(x, names, dates)
				break
			}
		}
		for k, e := range x {
			b.mira(e, k, names, dates)
		}
	}
}

func (b buscado) apunta(v any, names, dates map[string]bool) {
	x, _ := v.(map[string]any)
	for _, n := range b.claves {
		if s, _ := x[n].(string); strings.TrimSpace(s) != "" {
			if c, _ := x["company"].(string); c != "" {
				s += ", " + c
			}
			names[textx.Line(s, 200)] = true
			if s, _ := x["inicio"].(string); s != "" {
				dates[enFecha(s)] = true
			}
			return
		}
	}
}

// esID dice si un argumento es el identificador de algo, que no se le puede enseñar tal cual.
func esID(campo string) bool {
	campo = seal.Fold(campo)
	return campo == "id" || campo == "ids" || campo == "ref" || campo == "responder_a" ||
		strings.HasSuffix(campo, "_id") && campo != "credential_id" && campo != "base_theme_id"
}

// parteDeApp es el nombre de una herramienta que no se conoce, en palabras.
func parteDeApp(t tool) string {
	name := t.def.Function.Name
	resto := cmp.Or(strings.TrimPrefix(name, t.app+"_"), name)
	return strings.ReplaceAll(resto, "_", " ")
}
