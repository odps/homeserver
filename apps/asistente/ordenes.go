package asistente

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"homeserver/platform/fmtes"
	"homeserver/platform/textx"
)

// /gasto, /compra y /hoy hablan con las apps sin el modelo. Las ha escrito la persona, así que no
// pasan por el freno aunque en la conversación se haya leído algo de fuera.

const (
	comoGasto  = "Dime cuánto y en qué: /gasto 3,20 café"
	comoCompra = "Dime qué hay que comprar: /compra leche y pan"
)

// ordenEscribe dice si una orden apunta algo en una app: repetirla lo apuntaría dos veces.
func ordenEscribe(texto string) bool {
	cmd, resto := parteOrden(texto)
	cmd, _, _ = strings.Cut(cmd, "@")
	return resto != "" && (cmd == "/gasto" || cmd == "/compra")
}

// primeraVez apunta una orden que escribe antes de hacerla; false, ya se había atendido.
func (a *agent) primeraVez(id string) bool {
	q := &a.piezas().cola
	q.entra.Lock()
	defer q.entra.Unlock()
	if _, ya := q.ordenDe(id); ya {
		return false
	}
	q.apuntaOrden(ordenAtendida{id: id})
	return true
}

var errAppNo = errors.New("la cuenta no tiene esa app")

// pideApp llama a una herramienta de una app en nombre de la persona y lee lo que contesta.
func (a *agent) pideApp(ctx context.Context, c config, app, tool string, args map[string]any, out any) error {
	if c.AppsUser == "" || c.AppsToken == "" || !slices.Contains(c.Apps, app) {
		return errAppNo
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	q := &asking{} // lo pide ella: no se ha leído nada de fuera
	b, _ := json.Marshal(args)
	res, err := a.apps.caller(app, tool, c.AppsToken)(withAsking(ctx, q), b)
	switch {
	case err != nil:
		a.log.Warn("orden", "herramienta", tool, "err", toolErr(err))
		return err
	case q.got != nil:
		return errors.New("Gastos pide que lo confirmes en su web")
	case json.Unmarshal([]byte(res), out) != nil:
		// Contestó, así que lo ha hecho, pero no se entiende: que no lo repita sin mirar.
		return sinRespuesta{errors.New("respuesta ilegible")}
	}
	return nil
}

// noHaPodido cuenta un fallo de una orden que apunta algo.
func noHaPodido(err error, app string) string {
	switch {
	case errors.Is(err, errAppNo):
		return "No se ha apuntado: no tengo permiso para usar " + app + ". Se cambia en Administración, Talia."
	case noSeSabe(err):
		return "No sé si se ha apuntado, porque " + app + " no ha contestado. Míralo antes de repetirlo."
	}
	return "No se ha apuntado: " + textx.Line(err.Error(), 300) + "."
}

func (a *agent) ordenGasto(ctx context.Context, c config, arg string) string {
	importe, concepto, ok := leeGasto(arg)
	if !ok {
		return comoGasto
	}
	var out struct {
		Movement struct {
			Concept  string
			Category string
			Amount   float64 `json:"amount_eur"`
		}
		Budget *struct {
			Category string
			Left     float64 `json:"left_eur"`
			Over     bool
		}
	}
	if err := a.pideApp(ctx, c, "gastos", "gastos_apuntar", map[string]any{"amount_eur": importe, "concept": concepto}, &out); err != nil {
		return noHaPodido(err, "Gastos")
	}
	m := out.Movement
	s := "Apuntado: " + textx.Line(cmp.Or(m.Concept, concepto), 200) + ", " + fmtes.Euros(cmp.Or(m.Amount, importe))
	if m.Category != "" {
		s += ", en " + textx.Line(m.Category, 60)
	}
	s += "."
	if b := out.Budget; b != nil && b.Over {
		s += " Te has pasado " + fmtes.Euros(math.Abs(b.Left)) + " del presupuesto."
	} else if b != nil {
		s += " Te quedan " + fmtes.Euros(b.Left) + " este mes."
	}
	return s
}

// leeGasto parte «3,20 café» o «café 3,20 €» en importe y concepto. Si hay un número en cada punta
// y ninguno parece más dinero que el otro, no se adivina.
func leeGasto(s string) (importe float64, concepto string, ok bool) {
	var ws []string
	for _, w := range strings.Fields(s) {
		// «3,20 €» y «3,20 euros»: la moneda se pega a su número.
		if f := textx.Fold(w); len(ws) > 0 && (f == "€" || f == "euros" || f == "euro" || f == "eur") {
			if _, num := esImporte(ws[len(ws)-1]); num {
				ws[len(ws)-1] += "€"
				continue
			}
		}
		ws = append(ws, w)
	}
	if len(ws) < 2 {
		return 0, "", false
	}
	n := len(ws) - 1
	delante, ok1 := esImporte(ws[0])
	detras, ok2 := esImporte(ws[n])
	if ok1 && ok2 {
		dinero := func(w string) bool { return strings.ContainsAny(w, ",.€") }
		if dinero(ws[0]) == dinero(ws[n]) {
			return 0, "", false
		}
		ok1 = dinero(ws[0])
	}
	switch {
	case ok1:
		importe, ws = delante, ws[1:]
		if len(ws) > 1 && (ws[0] == "de" || ws[0] == "en") {
			ws = ws[1:]
		}
	case ok2:
		importe, ws = detras, ws[:n]
	default:
		return 0, "", false
	}
	return importe, strings.Join(ws, " "), true
}

func esImporte(w string) (float64, bool) {
	f, err := fmtes.ParseMoney(w)
	// Con más de dos decimales, o sin ser positivo, no es un importe.
	return f, err == nil && f > 0 && math.Abs(f*100-math.Round(f*100)) < 1e-6
}

func (a *agent) ordenCompra(ctx context.Context, c config, arg string) string {
	if arg == "" {
		return comoCompra
	}
	type cosa struct{ Nombre, Cantidad string }
	var out struct {
		Anadidas, Juntadas []cosa
		YaEstaban          []cosa `json:"ya_estaban"`
	}
	if err := a.pideApp(ctx, c, "compra", "compra_anadir", map[string]any{"texto": arg}, &out); err != nil {
		return noHaPodido(err, "Compra")
	}
	lista := func(l []cosa) string {
		names := make([]string, len(l))
		for i, x := range l {
			if names[i] = textx.Line(x.Nombre, 100); x.Cantidad != "" {
				names[i] += " (" + textx.Line(x.Cantidad, 40) + ")"
			}
		}
		return strings.Join(names, ", ")
	}
	var parts []string
	for _, p := range []struct {
		que string
		l   []cosa
	}{{"En la lista: ", out.Anadidas}, {"Ya estaba, y he sumado la cantidad: ", out.Juntadas}, {"Ya estaba: ", out.YaEstaban}} {
		if len(p.l) > 0 {
			parts = append(parts, p.que+lista(p.l)+".")
		}
	}
	return cmp.Or(strings.Join(parts, "\n"), "No he entendido qué hay que comprar. "+comoCompra)
}

// ordenHoy es el día sin IA: lo que queda en la agenda, las tareas y los hábitos sin marcar.
func (a *agent) ordenHoy(ctx context.Context, c config) string {
	now := a.ahora().In(madrid)
	hoy := now.Format(time.DateOnly)
	var out struct {
		Elementos []struct {
			Tipo, Titulo, Lugar, Inicio string
			TodoElDia                   bool `json:"todo_el_dia"`
			Hecha, Vencida              bool
		}
	}
	var habitos struct {
		Habitos []struct {
			Nombre, Unidad         string
			Toca, Hecho, Archivado bool
			Cantidad, Objetivo     float64
		}
	}
	errA := a.pideApp(ctx, c, "agenda", "agenda_ver", map[string]any{"desde": hoy, "hasta": hoy}, &out)
	errH := a.pideApp(ctx, c, "habitos", "habitos_hoy", map[string]any{}, &habitos)
	if errors.Is(errA, errAppNo) && errors.Is(errH, errAppNo) {
		return "No tengo permiso para ver tu agenda ni tus hábitos. Se cambia en Administración, Talia."
	}
	dia := fmtes.LongDate(now, now)
	b := []string{strings.ToUpper(dia[:1]) + dia[1:]}
	var agenda, tareas []string
	for _, e := range out.Elementos {
		t, err := time.Parse(time.RFC3339, e.Inicio)
		if e.Hecha {
			continue
		}
		s := textx.Line(e.Titulo, 200)
		if hora := t.In(madrid); err == nil && !e.TodoElDia && !e.Vencida {
			s = hora.Format("15:04") + " " + s
			if hora.Format(time.DateOnly) < hoy {
				s = "Sigue: " + textx.Line(e.Titulo, 200)
			}
		}
		if e.Lugar != "" {
			s += ", en " + textx.Line(e.Lugar, 120)
		}
		if e.Tipo == "tarea" || e.Vencida {
			if e.Vencida {
				s += " (atrasada)"
			}
			tareas = append(tareas, s)
		} else {
			agenda = append(agenda, s)
		}
	}
	pon := func(titulo string, l []string) {
		if len(l) > 0 {
			b = append(b, "", titulo+":")
			for _, s := range l {
				b = append(b, "• "+s)
			}
		}
	}
	switch {
	case errA != nil && !errors.Is(errA, errAppNo):
		b = append(b, "", "La agenda no contesta ahora. Prueba en un momento.")
	case errA == nil && len(agenda)+len(tareas) == 0:
		b = append(b, "", "No te queda nada en la agenda.")
	}
	pon("Agenda", agenda)
	pon("Tareas", tareas)
	var faltan []string
	for _, h := range habitos.Habitos {
		if h.Toca && !h.Hecho && !h.Archivado {
			s := textx.Line(h.Nombre, 100)
			if h.Objetivo > 1 {
				s += fmt.Sprintf(" (%s de %s %s)", fmtes.Trim(h.Cantidad, 2), fmtes.Trim(h.Objetivo, 2), textx.Line(h.Unidad, 30))
			}
			faltan = append(faltan, s)
		}
	}
	pon("Hábitos sin marcar", faltan)
	if errH != nil && !errors.Is(errH, errAppNo) {
		b = append(b, "", "Hábitos no contesta ahora.")
	}
	return strings.Join(b, "\n")
}
