package asistente

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/ops"
	"homeserver/platform/seal"
)

// Contestar un turno: se monta lo que se le manda al modelo, se dan las vueltas de
// herramientas que hagan falta y se cierra. Un fallo también se guarda y se cuenta.

// Cuánto razona el modelo. Lo decide el código, una vez por mensaje: cambiarlo a mitad puede
// hacer que el proveedor no reutilice nada.
const (
	esfuerzoNada  = "none"
	esfuerzoPoco  = "low"
	esfuerzoMedio = "medium"
)

// salidaDe son los tokens de salida como mucho, con los de razonar.
var salidaDe = map[string]int{esfuerzoNada: 2000, esfuerzoPoco: 5000, esfuerzoMedio: 9000}

const (
	topeTurno       = 60_000  // millonésimas de euro por mensaje
	topeTurnoTokens = 200_000 // si no se sabe el precio del modelo
	plazoTurno      = 4 * time.Minute
	lecturasALaVez  = 4
)

var (
	saludos = sync.OnceValue(func() map[string]bool {
		return conjunto(`hola buenas buenos dias tardes noches gracias muchas mil adios chao hasta luego genial perfecto estupendo guay jaja jajaja ok vale okey hey ey que tal`)
	})
	// verbos de encargo, por su comienzo.
	encargos  = strings.Fields(`apunt anad anot pon crea mira busca dime dame borra quita cambia mueve guard recuerda avisa manda prepara marca tacha resum compara reserva calcula registra comprueba organiza planifica cancela completa actualiza`)
	planifica = []string{"organiza", "planifica", "conviene", "compara", "comparame", "prioriza", "reparte"}
)

// esfuerzoDe elige cuánto razonar por la forma del mensaje. grupos son las apps que nombra;
// espera, si lo último que se le dijo a la persona fue una pregunta.
func esfuerzoDe(text string, grupos int, espera bool) string {
	ws := seal.Words(text)
	if len(ws) <= 3 && !espera && !slices.ContainsFunc(ws, func(w string) bool { return !saludos()[w] }) {
		return esfuerzoNada
	}
	flat := " " + strings.Join(ws, " ") + " "
	has := func(phrases ...string) bool {
		return slices.ContainsFunc(phrases, func(p string) bool { return strings.Contains(flat, " "+p+" ") })
	}
	points := 0
	cond := has("si no", "a menos que", "en caso de", "salvo que", "siempre que", "excepto si") || condicion(text, ws)
	if cond {
		points++
	}
	verbs := map[string]bool{}
	for _, w := range ws {
		for _, v := range encargos {
			if strings.HasPrefix(w, v) {
				verbs[v] = true
			}
		}
	}
	if len(verbs) >= 3 || cond && len(verbs) >= 2 {
		points++
	}
	if grupos >= 2 {
		points++
	}
	if grupos >= 3 && len(verbs) >= 2 {
		points++
	}
	if len([]rune(text)) > 280 {
		points++
	}
	if has(planifica...) || has("mejor dia", "que me conviene", "cual me conviene", "me da tiempo", "me cabe") {
		points++
	}
	if len(ws) > 2 && ws[0] == "no" && has("ademas", "y tambien", "y anade", "y pon", "y cambia") {
		points++
	}
	if points >= 2 {
		return esfuerzoMedio
	}
	return esfuerzoPoco
}

// condicion dice si hay un «si…» que no sea un «sí».
func condicion(text string, ws []string) bool {
	if strings.Contains(strings.ToLower(text), "sí") && !strings.Contains(strings.ToLower(text), "si ") {
		return false
	}
	for i, w := range ws {
		if w == "si" && i+1 < len(ws) && !(i == 0 && len(ws) <= 3) {
			return true
		}
	}
	return false
}

// ---- Un turno ----

// resuelve contesta un turno: monta lo que se le manda al modelo, da las vueltas que hagan
// falta, lo guarda (acabaTurno) y lo entrega. La llama la cola, de una en una por
// conversación. No devuelve nada: un fallo también se guarda y se cuenta. Si se cancela ctx
// con errParado, lo ha parado la persona; si no, se está parando el programa y el turno se
// queda en_curso para que recupera lo dé por interrumpido.
func (a *agent) resuelve(ctx context.Context, c config, t turno, d destino) {
	para := sync.OnceFunc(d.empieza(ctx, t))
	defer para() // también si entra en pánico: si no, seguiría escribiendo siempre
	v := &vueltas{a: a, c: c, t: t, p: newPseudonyms(a.store, t.Chat, false), st: newTurnState(c.AllowDelete), e: &enTurno{turno: t}}
	reply, err := v.contesta(ctx)
	para()
	if err != nil && ctx.Err() != nil && context.Cause(ctx) != error(errParado) {
		return // se está parando el programa
	}
	// Lo contestado se guarda y se entrega aunque se pulse «Parar» ahora: en la página ya sale.
	// Si se para el programa, no se espera.
	ctx = a.piezas().directo.hastaParar(context.WithoutCancel(ctx))
	v.e.mu.Lock()
	avisos := slices.Clone(v.e.avisos)
	v.e.mu.Unlock()
	cerca, mes := "", ""
	if err == nil {
		if cerca, mes = a.avisaTope(ctx, c); cerca != "" {
			avisos = append(avisos, aviso{Texto: cerca})
		}
	}
	f := cierre{Estado: turnoHecho, Usadas: v.usadas, Fuera: v.st.outside(), Avisos: avisos, Gasto: v.g}
	if err != nil {
		a.fallaTurno(context.WithoutCancel(ctx), c, t, d, v, f, err)
		return
	}
	text, opts := splitButtons(reply)
	r := respuesta{Texto: a.webLinks(c, v.p.revealAnswer(ctx, text)), Preguntas: v.st.asked, Avisos: avisos}
	f.Texto = v.p.hideText(ctx, text) // lo que haya leído en una foto viene en claro
	for _, o := range opts {
		o = v.p.hideText(ctx, o)
		f.Opciones = append(f.Opciones, opcion{o, o}) // al pulsarlo vuelve la etiqueta, no el dato
		r.Opciones = append(r.Opciones, opcion{v.p.reveal(ctx, o), o})
	}
	err = a.acabaTurno(ctx, t, f, v.st.asked)
	if err != nil {
		a.sueltaAsks(v.st.asked)
	}
	if err := d.contesta(ctx, t, r); err != nil {
		a.log.Warn("enviar", "err", err)
	}
	if err != nil { // a Telegram ya ha llegado; la web solo tiene lo guardado
		a.log.Warn("guardar la respuesta: se insiste", "err", app.Cause(err))
		err = a.cierraTurno(ctx, t, f, v.st.asked)
		a.olvidaSueltas(ctx, t.Chat, v.st.asked, err == nil)
		if err != nil {
			a.log.Error("guardar la respuesta", "err", app.Cause(err))
			return
		}
	}
	if cerca != "" {
		if err := a.store.ponAvisoTope(ctx, mes); err != nil {
			a.log.Warn("apuntar el aviso del tope", "err", app.Cause(err))
		}
	}
	a.resume(ctx, c, t.Chat)
}

// fallaTurno cierra un turno que no ha acabado. Lo que ya se hizo se queda, y se dice; lo que
// había preguntado y aún no se ha enseñado se retira.
func (a *agent) fallaTurno(ctx context.Context, c config, t turno, d destino, v *vueltas, f cierre, err error) {
	var tope errTope
	var pe providerError
	var bad badToolCall
	f.Texto = "No he podido responder: " + chatErr(err) + "."
	switch {
	case errors.Is(err, errParado):
		f.Codigo, f.Texto = codCancelado, textoDeCodigo(codCancelado)
	case errors.Is(err, errFiltro) && v.filtrado:
		f.Codigo = codFiltro
	case errors.As(err, &tope):
		f.Codigo = codPresupuesto
	case errors.Is(err, errPasos):
		f.Codigo = codDemasiadosPasos
	case errors.As(err, &pe), errors.As(err, &bad), errors.Is(err, errRateLimited), errors.Is(err, errNoCabe), v.enModelo:
		f.Codigo = codProveedor
	default:
		f.Codigo = codInterno
	}
	f.Estado = turnoFallido
	if f.Codigo == codCancelado {
		f.Estado = turnoParado
	} else {
		a.log.Warn("responder", "err", modelErr(err))
	}
	for _, q := range v.st.asked {
		var err error
		if q.app == appPropia {
			_, _, err = a.confirmaRecuerdo(ctx, c, q.ID, true)
		} else {
			_, _, err = a.confirm(ctx, c, q.app, q.ID, true)
		}
		if err != nil { // caduca sola
			a.log.Warn("retirar una confirmación", "app", q.app, "err", toolErr(err))
		}
	}
	f.Hecho = a.yaHecho(ctx, t.ID)
	f.Texto += a.dudoso(ctx, t.ID)
	if len(t.Partes) > 0 && f.Codigo != codCancelado {
		f.Texto += noSeGuarda(t.Etiqueta)
	}
	if err := a.acabaTurno(ctx, t, f, nil); err != nil {
		a.log.Warn("guardar un fallo: se insiste", "err", app.Cause(err))
		defer func() { // después de decirlo en Telegram
			if err := a.cierraTurno(ctx, t, f, nil); err != nil {
				a.log.Error("guardar un fallo", "err", app.Cause(err))
			}
		}()
	}
	said := f.Texto
	if len(f.Hecho) > 0 {
		said += " Antes sí quedó hecho: " + strings.Join(f.Hecho, "; ") + "."
	}
	d.falla(ctx, t, said, f.Avisos)
}

// noSeGuarda dice qué hacer con el fichero de un turno que ha fallado: no se puede reintentar.
func noSeGuarda(etiqueta string) string {
	if strings.HasPrefix(etiqueta, "[PDF") {
		return " El PDF no se guarda: vuelve a mandarlo."
	}
	return " La foto no se guarda: vuelve a mandarla."
}

const (
	errPasos  = said("la pregunta necesitaba demasiados pasos; prueba a concretarla")
	errNoCabe = said("la respuesta no me cabía; pídemelo por partes")
)

// vueltas es lo que se lleva mientras se contesta un turno.
type vueltas struct {
	a  *agent
	c  config
	t  turno
	p  *pseudonyms
	st *turnState
	e  *enTurno // lo que ven las herramientas propias

	l        llm
	sel      *seleccion
	byName   map[string]tool
	defs     []toolDef
	msgs     []chatMessage
	guia     int
	esfuerzo string
	enModelo bool          // el fallo es del modelo, no nuestro
	filtrado bool          // lo que no pasa el filtro es el mensaje, no lo de alrededor
	suelto   []chatMessage // lo mismo sin la conversación, por si es ella la que no pasa el filtro

	usadas  []string // para la marca del historial
	hechas  int      // llamadas que han contestado algo
	leido   bool     // y alguna no era de la memoria (enTurno.Leido)
	escrito []string // las que han escrito bien, y las que no
	fallos  []string
	previas []resultado // de un intento anterior de este mismo turno
	avisada map[string]bool
	partes  bool // ya ha dado cuenta de las partes
	encargo bool // tiene varias: hay que pedírselo
	cond    condiciones
	g       gasto
	r       *reserva

	vuelta    int            // para juntar en un botón las llamadas iguales de una (freno.go)
	leidos    []leido        // lo que han dado las consultas de este mensaje
	guardados []resultado    // y las de antes, si ha hecho falta mirarlo
	sinNombre map[string]int // en qué vuelta se paró cada una por no saber cómo se llama algo
}

// contesta da la respuesta, con etiquetas.
func (v *vueltas) contesta(ctx context.Context) (string, error) {
	a, c, t := v.a, v.c, v.t
	if c.BaseURL == "" || c.APIKey == "" {
		return "", said("falta configurar el modelo en Administración, Talia")
	}
	if v.l = a.llm(c); v.l.model == "" {
		return "", said("falta elegir el modelo en Administración, Talia")
	}
	var err error
	if v.r, err = a.aparta(ctx, c, topeDe(v.l.model)); err != nil {
		return "", err
	}
	defer v.r.suelta()
	a.mu.Lock()
	tools := a.tools
	a.mu.Unlock()
	if !v.st.allowDelete {
		tools, v.st.withheld = withoutDeleting(tools)
	}
	v.sel = newSeleccion(tools)

	x := paraMontar{c: c, t: t, ahora: a.ahora()}
	if x.resumen, err = a.resumenDe(ctx, t.Chat); err != nil {
		return "", err
	}
	if x.hilo, err = a.store.hilo(ctx, t, x.resumen); err != nil {
		return "", err
	}
	if x.result, err = a.store.resultados(ctx, t.Chat, `r.turn_id <> $2 AND (r.state = 'hecha' OR r.state = 'empezada' AND r.writes)`, t.ID); err != nil {
		return "", err
	}
	if t.Intento > 1 {
		if v.previas, err = a.store.resultadosDe(ctx, t.Chat, t.ID); err != nil {
			return "", err
		}
		slices.Reverse(v.previas)
		x.hecho = v.previas
	}
	var before []string
	waiting := false
	for i := len(x.hilo) - 1; i >= 0 && len(before) < 3; i-- {
		if m := x.hilo[i]; m.Role == "user" {
			before = append(before, m.Texto)
		} else if i == len(x.hilo)-1 {
			waiting = strings.Contains(m.Texto, "?") || strings.Contains(m.Texto, "(Opciones: ") || strings.Contains(m.Texto, "(Pendiente")
		}
	}
	x.memoria = a.recuerdosPara(ctx, v.p, t.Dueno, t.Oculto, before, tokensMemoria)
	v.esfuerzo = esfuerzoDe(t.Texto, len(v.sel.nombra(t.Oculto)), waiting)
	if len(t.Partes) > 0 { // primero hay que ver qué es
		v.esfuerzo = esfuerzoPoco
	}
	v.encargo = v.esfuerzo == esfuerzoMedio
	if v.cond.hay = t.Etiqueta == "" && pideCondicion(t.Texto); v.cond.hay && len(t.Partes) == 0 {
		v.esfuerzo = esfuerzoMedio
	}
	x.encargo, x.condicion = v.encargo, v.cond.hay

	// Lo que cuenta para lo que se le deja hacer (politica.go).
	if t.Etiqueta != buttonLabel { // el texto de un botón lo escribió el modelo
		v.st.wrote(t.Oculto)
	}
	v.st.byButton = t.Etiqueta == buttonLabel
	v.st.tainted = v.st.byButton
	if v.st.byButton {
		ajeno, err := a.store.botonAjeno(ctx, t)
		if err != nil {
			return "", err
		}
		if ajeno { // lo puso una respuesta con algo de fuera, aunque ya no esté a la vista
			v.st.readOutside()
		}
	}
	if len(t.Partes) > 0 || reFileLabel().MatchString(t.Etiqueta) {
		v.st.readOutside() // una foto, un PDF y lo reenviado también son de otro
	}
	pr := montaPrompt(x, v.sel)
	for _, d := range pr.dichos {
		v.st.wrote(d)
	}
	if pr.fuera {
		v.st.readOutside()
	}
	a.foundBefore(t.Chat, v.st)
	v.msgs, v.guia = pr.msgs, pr.guia
	if len(x.hilo)+len(x.result) > 0 || x.resumen.Texto != "" || x.memoria != "" {
		pending := sinCerrar(x.hilo, x.result)
		x.hilo, x.result, x.resumen, x.memoria = nil, nil, resumenHilo{}, ""
		v.suelto = append(montaPrompt(x, v.sel).msgs, chatMessage{Role: "system", Content: "La conversación de antes y lo que recuerdas no se te pueden enseñar esta vez. Si el mensaje se refiere a ello, dilo y pide que te lo repita." + pending})
	}
	v.ofrece()
	if !v.sel.todas {
		a.log.Info("herramientas elegidas", "total", len(tools), "enviadas", len(v.defs), "apps", strings.Join(v.sel.abiertos, ","))
	}
	ctx, cancel := context.WithTimeout(ctx, plazoTurno)
	defer cancel()
	reply, err := v.corre(ctx)
	if err != nil && context.Cause(ctx) == error(errParado) {
		err = errParado
	}
	return reply, err
}

// ofrece pone las herramientas de los grupos abiertos.
func (v *vueltas) ofrece() {
	v.byName, v.defs = map[string]tool{}, nil
	for _, t := range v.sel.lista() {
		v.byName[t.def.Function.Name] = t
		v.defs = append(v.defs, t.def)
	}
}

func (v *vueltas) system(s string) {
	v.msgs = append(v.msgs, chatMessage{Role: "system", Content: s})
}

// pregunta es una petición al modelo, contada.
func (v *vueltas) pregunta(ctx context.Context, eleccion, esfuerzo string) (chatMessage, string, error) {
	v.enModelo = true
	reply, fin, u, err := v.l.pide(ctx, v.msgs, v.defs, peticion{eleccion, esfuerzo, salidaDe[esfuerzo]})
	v.enModelo = err != nil
	cost := v.r.apunta(ctx, v.l, v.msgs, v.defs, u, err)
	v.g.Esfuerzo = v.esfuerzo
	v.g.Vueltas++
	v.g.Entrada += int64(u.PromptTokens)
	v.g.EnCache += int64(u.PromptDetails.Cached)
	v.g.Salida += int64(u.CompletionTokens)
	v.g.Razonando += int64(u.CompletionDetails.Reasoning)
	v.g.Micros += cost
	return reply, fin, err
}

// topeDe es lo que puede gastar un mensaje con ese modelo, en millonésimas de euro.
func topeDe(model string) int64 {
	if _, known := precios[model]; known {
		return topeTurno
	}
	n, _ := micros(model, llmUsage{PromptTokens: topeTurnoTokens})
	return n
}

// caro dice si el mensaje ya ha gastado lo que puede.
func (v *vueltas) caro() bool {
	if _, known := precios[v.l.model]; !known {
		return v.g.Entrada+v.g.Salida >= topeTurnoTokens
	}
	return v.g.Micros >= topeTurno
}

func (v *vueltas) corre(ctx context.Context) (string, error) {
	fixed, short, leido := false, false, false
	nudged := map[string]bool{}
	limit := maxRounds
	if v.esfuerzo == esfuerzoMedio {
		limit = maxRoundsHard
	}
	esfuerzo := v.esfuerzo
	for round := 0; round < limit; round++ {
		if round > 0 {
			if err := v.a.overBudget(ctx, v.c); err != nil {
				return "", err
			}
		}
		// En la última vuelta ya no hay más herramientas: contesta con lo que tenga.
		choice := "auto"
		if round == limit-1 || round > 0 && v.caro() {
			choice = "none"
			v.system("No puedes usar más herramientas: responde ya con lo que has averiguado y di qué no has podido comprobar o hacer.")
		}
		reply, fin, err := v.pregunta(ctx, choice, esfuerzo)
		var bad badToolCall
		if errors.As(err, &bad) && !fixed {
			// Una vez por mensaje: se le explica el error y lo vuelve a intentar.
			fixed = true
			v.a.log.Warn("llamada a herramienta rechazada")
			v.system("Tu última llamada a una herramienta no era válida y no se ejecutó: " + bad.msg + "\nRevisa el esquema de parámetros y vuelve a llamarla bien.")
			continue
		}
		if errors.Is(err, errFiltro) && round < limit-1 {
			// No dice qué es lo que no le gusta. Lo que se ha dicho antes o lo que se acaba de
			// leer se quita, una vez; si es el mensaje, no hay más que hacer.
			if round == 0 && v.suelto != nil {
				v.a.log.Warn("el filtro del proveedor no deja pasar la conversación")
				v.msgs, v.suelto = v.suelto, nil
				continue
			}
			v.filtrado = round == 0
			if round > 0 && !leido && v.tapaLeido() {
				v.a.log.Warn("el filtro del proveedor no deja pasar lo que se ha leído")
				leido = true
				continue
			}
		}
		if err != nil {
			return "", err
		}
		if len(reply.ToolCalls) > 0 && choice != "none" {
			if err := v.herramientas(ctx, reply); err != nil {
				return "", err
			}
			continue
		}
		out := sinMomento(stripToolsMark(v.l.text(reply)))
		if out == "" && fin == "length" {
			// Se le ha ido todo en razonar: otra vez, sin ello.
			if short {
				return "", errNoCabe
			}
			short, esfuerzo = true, esfuerzoNada
			if round == limit-1 {
				limit++
			}
			continue
		}
		if why, text := v.repasa(out); choice != "none" && why != "" && !nudged[why] {
			nudged[why] = true
			v.a.log.Warn("respuesta por repasar", "motivo", why)
			v.msgs = append(v.msgs, chatMessage{Role: "assistant", Content: out})
			v.system(text + " La persona no ha visto esa respuesta: escríbele la buena entera, sin disculparte ni decir que corriges.")
			continue
		}
		if out == "" {
			out = "(sin respuesta)"
		}
		return out, nil
	}
	return "", errPasos
}

// sinCerrar dice, solo con nombres de herramientas, lo que quedó hecho o a medias en mensajes
// que no se llegaron a contestar: sin saberlo, lo haría otra vez.
func sinCerrar(hilo []mensaje, rs []resultado) string {
	answered := map[int64]bool{}
	for _, m := range hilo {
		if m.Role == "assistant" {
			answered[m.Turno] = true
		}
	}
	var names []string
	for _, r := range rs {
		if r.Escribe && !answered[r.Turno] && !slices.Contains(names, r.Tool) {
			names = append(names, r.Tool)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return " En un mensaje anterior que no se llegó a contestar ya se usó, o pudo usarse: " + strings.Join(names, ", ") + ". Si te pide lo mismo, compruébalo antes de repetirlo."
}

// tapaLeido quita lo que han contestado las herramientas en la última vuelta, menos si alguna
// ha escrito: eso el modelo tiene que saberlo. false, si no hay nada que quitar.
func (v *vueltas) tapaLeido() bool {
	v.msgs = slices.Clone(v.msgs)
	n, last := 0, len(v.msgs)-1
	for last >= 0 && v.msgs[last].Role != "assistant" {
		last--
	}
	if last < 0 {
		return false
	}
	reads := map[string]bool{}
	for _, call := range v.msgs[last].ToolCalls {
		reads[call.ID] = soloLee[call.Function.Name]
	}
	for i := last + 1; i < len(v.msgs); i++ {
		if m := &v.msgs[i]; m.Role == "tool" && reads[m.ToolCallID] {
			m.Content = toJSON(map[string]string{"aviso": "La herramienta ha contestado, pero el filtro de contenido del proveedor del modelo no deja que lo leas. Dilo; no lo des por vacío ni la repitas igual."})
			n++
		}
	}
	return n > 0
}

// repasa mira si una respuesta cuadra con lo que se ha hecho; motivo vacío, sí.
func (v *vueltas) repasa(out string) (motivo, text string) {
	switch {
	case v.hechas == 0 && claimsAction(out):
		// Copia el «apuntado» de turnos anteriores.
		return "sin herramientas", nudgeNoTools
	case daPorHecho(out) && len(v.previas) == 0 && len(v.st.asked) == 0 &&
		!slices.ContainsFunc(v.usadas, func(n string) bool { return !soloLee[n] }):
		return "solo ha consultado", "En este mensaje solo has consultado: no has apuntado, añadido, cambiado ni quitado nada, y tu respuesta dice que sí. Si te lo ha pedido, llama ahora a la herramienta. Si cuentas algo que ya estaba hecho de antes, dilo así."
	case len(v.fallos) > 0 && !reNiega().MatchString(out):
		return "calla un fallo", "No ha salido bien: " + strings.Join(v.fallos, ", ") + ". Tu respuesta no lo dice. Dilo con claridad, sin darlo por hecho; si puedes arreglarlo, hazlo antes."
	case v.encargo && !v.partes && v.byName[toolPartes].run != nil && (v.hechas > 0 || !strings.Contains(out, "?")):
		return "sin partes", "Antes de contestar, llama a partes con cada parte de lo que ha pedido y cómo ha quedado; si falta alguna, hazla."
	}
	return "", ""
}

// reHechoAhora es dar algo por hecho en este momento: «he añadido», «queda apuntado», o la
// frase que empieza por ello. «Tienes apuntado el dentista» no lo es.
var reHechoAhora = lazyRe(`(?i)(?:(?:^|[^\p{L}])(?:he|queda|quedan|dejo)\s+(?:\p{L}+\s+)?|(?:^|[\n.!:;])[\s•✅]*(?:(?:listo|hecho|vale|ok|perfecto)[,.:]?\s+)?)(?:apuntad|anotad|guardad|registrad|tachad|borrad|cambiad|movid|cread|quitad|añadid|actualizad|marcad|programad)[oa]s?(?:[^\p{L}]|$)`)

// daPorHecho dice si una respuesta cuenta algo como hecho ahora. «No he añadido nada» no.
func daPorHecho(s string) bool {
	for _, at := range reHechoAhora().FindAllStringIndex(s, -1) {
		before := s[:at[0]]
		if i := strings.LastIndexAny(before, ".\n;:!?"); i >= 0 {
			before = before[i+1:]
		}
		ws := seal.Words(before + " " + s[at[0]:at[1]])
		if !slices.ContainsFunc(ws, func(w string) bool { return w == "no" || w == "tampoco" || w == "ni" || w == "si" || w == "cuando" }) {
			return true
		}
	}
	return false
}

var reNiega = lazyRe(`(?i)(?:^|[^\p{L}])(?:no|sin|falta|falló|fallado|error|tampoco|imposible|pendiente)(?:[^\p{L}]|$)`)

// ---- Las llamadas ----

// hecho es cómo ha acabado una llamada.
type hecho struct {
	out string
	err error
	got *ops.ConfirmMeta
}

// herramientas hace las llamadas de una vuelta. Si todas consultan, hasta cuatro a la vez; si
// alguna escribe, de una en una y en su orden.
func (v *vueltas) herramientas(ctx context.Context, reply chatMessage) error {
	if reply.Content == "" {
		reply.Content = nil
	}
	calls := reply.ToolCalls
	v.msgs = append(v.msgs, chatMessage{Role: "assistant", Content: reply.Content, ToolCalls: calls})
	answer := func(call toolCall, out string) {
		v.msgs = append(v.msgs, chatMessage{Role: "tool", ToolCallID: call.ID, Content: out})
	}
	fail := func(call toolCall, why string) { answer(call, toJSON(map[string]string{"error": why})) }
	v.e.Fuera, v.e.Leido = v.st.tainted, v.leido
	v.vuelta++

	var names []string
	reading := len(calls) > 1
	for _, call := range calls {
		name := call.Function.Name
		_, offered := v.byName[name]
		if offered && !delBucle[name] {
			names = append(names, name)
		}
		reading = reading && offered && soloLee[name] && !delBucle[name]
	}
	if len(names) > 0 {
		v.a.progreso(v.t, evHerrInicio, names)
		defer v.a.progreso(v.t, evHerrFin, names)
	}

	done := make([]*hecho, len(calls))
	if reading {
		var wg sync.WaitGroup
		slot := make(chan struct{}, lecturasALaVez)
		for i, call := range calls {
			if v.st.refuse(v.byName, call.Function.Name, call.Function.Arguments) != "" {
				continue // se dice abajo, en su orden
			}
			done[i] = &hecho{}
			wg.Go(func() {
				slot <- struct{}{}
				defer func() { <-slot }()
				if !app.Safe(v.a.log, "herramienta", func() { *done[i] = v.ejecuta(ctx, call) }) {
					*done[i] = hecho{out: toJSON(map[string]string{"error": "ha fallado"}), err: errors.New("pánico")}
				}
			})
		}
		wg.Wait()
	}
	frenada := false
	v.cond.miraHoras(calls)
	for i, call := range calls {
		name, args := call.Function.Name, call.Function.Arguments
		if err := ctx.Err(); err != nil {
			return err
		}
		if done[i] == nil {
			if t, closed := v.sel.busca(name); closed && v.byName[name].run == nil && v.sel.abre(grupoDe(t)) {
				v.reabre()
				fail(call, "No tenías abierta esa app. Ya lo está: repite la llamada.")
				continue
			}
			if why := v.st.refuse(v.byName, name, args); why != "" {
				v.a.log.Warn("herramienta no permitida", "nombre", name)
				if !soloLee[name] {
					v.apuntaFallo(name)
				}
				fail(call, why)
				continue
			}
			if v.byName[name].app != "" && !soloLee[name] {
				if why := v.cond.frena(name, args); why != "" {
					v.a.log.Info("escritura frenada", "nombre", name)
					frenada = true
					v.apuntaFallo(name)
					fail(call, why)
					continue
				}
			}
			if delBucle[name] && v.byName[name].run != nil {
				answer(call, v.propia(ctx, name, args))
				continue
			}
			if t := v.byName[name]; v.frenada(t, name, args) {
				if !slices.Contains(v.usadas, name) {
					v.usadas = append(v.usadas, name)
				}
				answer(call, v.pideBoton(ctx, t, call))
				continue
			}
		}
		v.a.log.Info("herramienta", "nombre", name)
		t, exists := v.byName[name]
		// Solo las que existen: un nombre inventado, con un «]», rompería la marca del
		// historial, y con ella se olvidaría que se ha leído algo de fuera.
		if exists && !slices.Contains(v.usadas, name) {
			v.usadas = append(v.usadas, name)
		}
		h := done[i]
		if h == nil {
			one, err := v.ejecutaApuntando(ctx, call)
			if err != nil {
				return err
			}
			h = &one
		} else if h.err == nil {
			v.guarda(ctx, call, h.out)
		}
		if h.got != nil {
			v.st.asked = append(v.st.asked, ask{app: cmp.Or(t.app, appPropia), call: name + args, byButton: v.st.byButton,
				deSuyo: t.app == "" && !v.st.tainted && !v.leido, ConfirmMeta: *h.got})
		}
		if exists && h.err == nil && h.got == nil {
			v.leidos = append(v.leidos, leido{name, args, h.out})
		}
		out := cutMarked(h.out, maxToolResult)
		v.st.done(t, name, out)
		if t.traits&(pages|gives) != 0 {
			v.a.rememberFound(foundKey{v.t.Chat, t.traits&pages != 0}, out)
		}
		if exists && !sinContar[name] {
			v.hechas++
			v.leido = v.leido || !strings.HasPrefix(name, "memoria_")
		}
		if name == "agenda_huecos" && h.err == nil {
			v.cond.apuntaHuecos(args, h.out, v.t.Dicho)
		}
		answer(call, out)
	}
	if frenada && v.cond.estado == condFalla {
		v.cond.avisado = true
	}
	v.st.nextRound()
	return nil
}

// sinContar son las propias que no cuentan como haber hecho o leído algo.
var sinContar = map[string]bool{"fechas_calcular": true}

func (v *vueltas) ejecuta(ctx context.Context, call toolCall) hecho {
	q := &asking{outside: v.st.tainted}
	out, err := v.a.llama(withAsking(conTurno(ctx, v.e), q), v.byName, call, v.p)
	return hecho{out, err, q.got}
}

func (v *vueltas) deFuera(name string) bool {
	return v.byName[name].traits&untrusted != 0 || v.st.outside()
}

func (v *vueltas) apuntaFallo(name string) {
	if !slices.Contains(v.fallos, name) {
		v.fallos = append(v.fallos, name)
	}
}

// guarda apunta lo que ha dado una consulta, para poder hablar de ello después.
func (v *vueltas) guarda(ctx context.Context, call toolCall, out string) {
	name := call.Function.Name
	if soloAqui[name] {
		return
	}
	r := v.fila(ctx, call)
	r.Estado, r.Resultado = resHecha, podaJSON(out, maxResultado)
	if _, err := v.a.store.empiezaResultado(ctx, r); err != nil && ctx.Err() == nil {
		v.a.log.Warn("guardar un resultado", "err", app.Cause(err))
	}
}

func (v *vueltas) fila(ctx context.Context, call toolCall) resultado {
	name, args := call.Function.Name, call.Function.Arguments
	v.p.mu.Lock()
	defer v.p.mu.Unlock()
	return resultado{Turno: v.t.ID, Tool: name, Escribe: !soloLee[name], Clave: v.a.store.claveLlamada(name, args), Fuera: v.deFuera(name),
		resultadoCifrado: resultadoCifrado{Args: podaJSON(v.p.hideJSON(ctx, args), maxResultado/3)}}
}

// ejecutaApuntando hace una llamada suelta. Si escribe, lo apunta antes y después: si se corta
// en medio, al reintentar se sabe que pudo hacerse. Sin poder apuntarlo, no se hace. Con error,
// el turno se acaba.
func (v *vueltas) ejecutaApuntando(ctx context.Context, call toolCall) (hecho, error) {
	name := call.Function.Name
	if _, exists := v.byName[name]; !exists || soloLee[name] || soloAqui[name] {
		h := v.ejecuta(ctx, call)
		if h.err == nil && exists {
			v.guarda(ctx, call, h.out)
		}
		return h, nil
	}
	r := v.fila(ctx, call)
	if out, again := v.repetida(name, r.Clave); again {
		return hecho{out: out}, nil
	}
	r.Estado = resEmpezada
	id, err := v.a.store.empiezaResultado(ctx, r)
	if err != nil {
		return hecho{}, err
	}
	h := v.ejecuta(ctx, call)
	switch {
	case h.got != nil || strings.HasPrefix(h.out, `{"pendiente":`):
		r.Estado = resFaltaBoton
	case h.err == nil:
		r.Estado = resHecha
		v.escrito = append(v.escrito, name)
		// Ha salido bien a la segunda: ya no hay fallo que contar.
		v.fallos = slices.DeleteFunc(v.fallos, func(n string) bool { return n == name })
	case noSeSabe(h.err): // se queda en «empezada»
		v.apuntaFallo(name)
	default:
		r.Estado = resError
		v.apuntaFallo(name)
	}
	r.Resultado, r.Fuera = podaJSON(h.out, maxResultado), v.deFuera(name)
	if err := v.a.store.acabaResultado(context.WithoutCancel(ctx), id, r); err != nil {
		v.a.log.Error("apuntar lo que se ha hecho", "err", app.Cause(err))
	}
	return h, nil
}

// repetida dice si una llamada ya se hizo en un intento anterior de este turno, y qué se
// contesta. Lo mismo con los mismos datos no se repite; con otros, se pregunta una vez.
func (v *vueltas) repetida(name string, clave int64) (out string, again bool) {
	other := false
	for i, r := range v.previas {
		if r.Tool != name || !r.Escribe {
			continue
		}
		switch {
		case r.Clave == clave && r.Estado == resHecha:
			v.previas = slices.Delete(slices.Clone(v.previas), i, i+1) // dos iguales eran dos
			return r.Resultado, true
		case r.Clave == clave && r.Estado == resEmpezada:
			v.apuntaFallo(name)
			return toJSON(map[string]string{"error": "Esto ya se intentó antes de que se cortara y no se sabe si llegó a hacerse. No lo repitas: compruébalo con una consulta y dile a la persona que lo mire."}), true
		case r.Estado == resHecha || r.Estado == resEmpezada:
			other = true
		}
	}
	if other && !v.avisada[name] {
		if v.avisada == nil {
			v.avisada = map[string]bool{}
		}
		v.avisada[name] = true
		return toJSON(map[string]string{"error": "En el intento anterior ya se usó " + name + " con otros datos (lo tienes arriba). Si esto es lo mismo, no lo repitas; si es otra cosa, repite la llamada."}), true
	}
	return "", false
}

// reabre pone al día las herramientas y las guías tras abrir una app a mitad.
func (v *vueltas) reabre() {
	v.ofrece()
	v.msgs = slices.Clone(v.msgs)
	v.msgs[v.guia].Content = guiasDe(v.sel)
}

// ---- Las que contesta el bucle ----

const (
	toolApps       = "apps_abrir"
	toolResultados = "resultados_ver"
	toolPartes     = "partes"
)

// delBucle son las herramientas que cambian o miran el turno: no corren como las demás.
var delBucle = map[string]bool{toolApps: true, toolResultados: true, toolPartes: true, toolCondiciones: true}

// hiloTools son las herramientas propias de la conversación.
func (a *agent) hiloTools() []tool {
	inside := func(context.Context, json.RawMessage) (string, error) {
		return "", said("solo vale dentro de una conversación")
	}
	list := func(desc string, items any) map[string]any {
		return map[string]any{"type": "array", "description": desc, "items": items}
	}
	cond := condicionesTool()
	cond.run = inside
	return []tool{
		a.fechasTool(),
		cond,
		newTool(toolApps, "Abre las herramientas de una o varias apps del catálogo cuando te falten. Después, úsalas.",
			object([]string{"apps"}, map[string]map[string]any{"apps": list("Los nombres, como salen en el catálogo.", map[string]any{"type": "string"})}), inside),
		newTool(toolResultados, "Da entero un resultado guardado de una consulta anterior, por su número (los del PRESENTE o los del hilo). Puede haber cambiado desde entonces.",
			object([]string{"numero"}, map[string]map[string]any{"numero": integer("El número, sin #.")}), inside),
		newTool(toolPartes, "Da cuenta de cada parte de un encargo antes de contestar. Solo cuando el PRESENTE lo pida.",
			object([]string{"partes"}, map[string]map[string]any{"partes": list("Una por cada cosa que ha pedido, también las que dependían de una condición que no se cumple.", map[string]any{
				"type": "object", "required": []string{"que", "estado"}, "properties": map[string]any{
					"que":    str("Qué pedía, en pocas palabras."),
					"estado": map[string]any{"type": "string", "enum": []string{parteHecha, parteNo, parteBoton, partePregunta}, "description": "hecha; no_hecha; falta_boton: espera a que pulse el botón; pregunta: hace falta que conteste algo."},
					"motivo": str("Si no está hecha, por qué."),
				}})}), inside),
	}
}

const (
	parteHecha    = "hecha"
	parteNo       = "no_hecha"
	parteBoton    = "falta_boton"
	partePregunta = "pregunta"
)

func (v *vueltas) propia(ctx context.Context, name, args string) string {
	switch name {
	case toolApps:
		return v.abreApps(args)
	case toolResultados:
		return v.verResultado(ctx, args)
	case toolCondiciones:
		return v.cond.comprueba(args)
	}
	return v.cuentaPartes(args)
}

func (v *vueltas) abreApps(args string) string {
	var in struct{ Apps []string }
	json.Unmarshal([]byte(args), &in)
	var opened, tools, no []string
	for _, g := range in.Apps {
		g = strings.TrimSpace(seal.Fold(g))
		if !v.sel.abre(g) {
			no = append(no, cutClean(g, 40))
			continue
		}
		opened = append(opened, g)
		for _, t := range v.sel.grupos[g] {
			tools = append(tools, t.def.Function.Name)
		}
	}
	if len(opened) > 0 {
		v.reabre()
	}
	out := map[string]any{"abiertas": opened, "herramientas": tools}
	if len(no) > 0 || len(opened) == 0 {
		out["no_hay"] = no
	}
	return toJSON(out)
}

func (v *vueltas) verResultado(ctx context.Context, args string) string {
	var in struct{ Numero json.Number }
	json.Unmarshal([]byte(args), &in)
	n, _ := strconv.ParseInt(in.Numero.String(), 10, 64)
	rs, err := v.a.store.resultados(ctx, v.t.Chat, `r.id = $2 AND r.state = 'hecha'`, n)
	if err != nil || len(rs) == 0 {
		return `{"error":"Ese resultado ya no está guardado: consulta otra vez."}`
	}
	if rs[0].Fuera { // lo que lea ahora es de fuera, aunque esta herramienta sea nuestra
		v.st.reading = true
	}
	v.hechas++
	v.leido = true
	return rs[0].paraModelo()
}

// cuentaPartes contrasta lo que dice el modelo de cada parte con lo que ha pasado. Una vez: la
// segunda vale como venga.
func (v *vueltas) cuentaPartes(args string) string {
	var in struct {
		Partes []struct{ Que, Estado, Motivo string }
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil || len(in.Partes) == 0 {
		return `{"error":"Di cada parte con «que» y «estado»."}`
	}
	again := v.partes
	v.partes = true
	n := map[string]int{}
	writes := 0
	for _, p := range in.Partes {
		n[p.Estado]++
		if p.Estado == parteHecha && (claimsAction(p.Que) || pideEscribir(p.Que)) {
			writes++
		}
	}
	var wrong []string
	if len(v.st.asked) > 0 && n[parteBoton] == 0 {
		wrong = append(wrong, "hay algo esperando a que la persona pulse su botón: esa parte es falta_boton, no hecha")
	}
	if len(v.fallos) > 0 && n[parteNo]+n[partePregunta]+n[parteBoton] == 0 {
		wrong = append(wrong, "no ha salido bien: "+strings.Join(v.fallos, ", "))
	}
	if len(v.escrito) > 0 && writes > len(v.escrito) && len(v.previas) == 0 {
		wrong = append(wrong, fmt.Sprintf("das por hechas %d cosas que se apuntan o cambian y solo han salido bien estas llamadas: %s; mira si falta alguna", writes, strings.Join(v.escrito, ", ")))
	}
	if writes > 0 && len(v.escrito) == 0 && len(v.previas) == 0 && !slices.ContainsFunc(v.usadas, func(n string) bool { return !soloLee[n] }) {
		wrong = append(wrong, "das por hecho algo que hay que apuntar o cambiar y no has llamado a ninguna herramienta que lo haga")
	}
	if len(wrong) > 0 && !again {
		return toJSON(map[string]string{"corrige": strings.Join(wrong, "; ") + ". Haz lo que falte y contesta diciendo cómo ha quedado cada parte."})
	}
	return `{"ok":true,"ahora":"Contesta a la persona: qué está hecho, qué no y por qué, y qué falta."}`
}

// pideEscribir dice si el nombre de una parte es apuntar o cambiar algo.
func pideEscribir(s string) bool {
	for _, w := range seal.Words(s) {
		for _, stem := range []string{"apunt", "anad", "anot", "crea", "borr", "quit", "cambi", "mov", "guard", "marc", "tach", "registr"} {
			if strings.HasPrefix(w, stem) {
				return true
			}
		}
	}
	return false
}
