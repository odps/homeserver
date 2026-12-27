package asistente

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Lo que han devuelto las herramientas, siete días. Sirve para dos cosas: que «el segundo» o
// «ese» tengan a qué referirse, y que un turno que se reintenta no haga dos veces lo que ya
// hizo. Va cifrado y con los datos personales como etiquetas.

const sealResult = "asistente/tool_results"

const (
	resEmpezada   = "empezada" // y no se sabe cómo acabó
	resHecha      = "hecha"
	resError      = "error"
	resFaltaBoton = "falta_boton"
)

const (
	maxResultado  = 6000 // letras que se guardan de uno
	tokensGuardar = 1500 // de resultados enteros que se le vuelven a dar al modelo
	maxIndice     = 8    // y cuántos, además, solo se nombran
)

// resultado es una fila de tool_results.
type resultado struct {
	ID, Turno int64
	Tool      string
	Escribe   bool
	Estado    string
	Clave     int64
	Fuera     bool
	Dicho     time.Time // cuándo se pidió
	resultadoCifrado
}

type resultadoCifrado struct {
	Args      string `json:"args"`
	Resultado string `json:"resultado"`
}

// claveLlamada es la huella de una llamada: la misma con los argumentos en otro orden.
func (s store) claveLlamada(name, args string) int64 {
	if vals, ok := decodeJSON(args); ok && len(vals) == 1 {
		args = toJSON(vals[0])
	}
	return s.box.Token("llamada", name+"\x00"+args)
}

// empiezaResultado apunta que se va a hacer algo que escribe. Sin poder apuntarlo, no se hace.
func (s store) empiezaResultado(ctx context.Context, r resultado) (id int64, err error) {
	sealed, err := s.box.SealJSON(sealResult, r.resultadoCifrado)
	if err != nil {
		return 0, err
	}
	err = s.db.QueryRow(ctx, `INSERT INTO tool_results (chat_id, turn_id, tool, writes, state, call_key, outside, sealed)
		SELECT chat_id, id, $2, $3, $4, $5, $6, $7 FROM turns WHERE id = $1 RETURNING id`,
		r.Turno, r.Tool, r.Escribe, r.Estado, r.Clave, r.Fuera, sealed).Scan(&id)
	return id, err
}

func (s store) acabaResultado(ctx context.Context, id int64, r resultado) error {
	sealed, err := s.box.SealJSON(sealResult, r.resultadoCifrado)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `UPDATE tool_results SET state = $2, outside = $3, sealed = $4 WHERE id = $1`, id, r.Estado, r.Fuera, sealed)
	return err
}

// resultados da los cuarenta últimos de una conversación desde el último /nuevo, del más nuevo
// al más viejo.
func (s store) resultados(ctx context.Context, chat int64, where string, args ...any) ([]resultado, error) {
	return s.leeResultados(ctx, chat, where, "LIMIT 40", args...)
}

// resultadosDe da todos los de un turno: al reintentarlo, uno que faltara se haría otra vez.
func (s store) resultadosDe(ctx context.Context, chat, turno int64) ([]resultado, error) {
	return s.leeResultados(ctx, chat, `r.turn_id = $2`, "", turno)
}

// La versión anterior no los borra al empezar de nuevo: por eso se mira aquí.
func (s store) leeResultados(ctx context.Context, chat int64, where, limite string, args ...any) ([]resultado, error) {
	rows, err := s.db.Query(ctx, `SELECT r.id, r.turn_id, r.tool, r.writes, r.state, r.call_key, r.outside, coalesce(t.said_at, r.created_at), r.sealed
		FROM tool_results r LEFT JOIN turns t ON t.id = r.turn_id LEFT JOIN chats c ON c.chat_id = r.chat_id
		WHERE r.chat_id = $1 AND r.created_at > coalesce(c.reset_at, '-infinity') AND r.created_at > now() - interval '7 days' AND `+where+`
		ORDER BY r.id DESC `+limite, append([]any{chat}, args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (r resultado, err error) {
		var sealed []byte
		if err := row.Scan(&r.ID, &r.Turno, &r.Tool, &r.Escribe, &r.Estado, &r.Clave, &r.Fuera, &r.Dicho, &sealed); err != nil {
			return r, err
		}
		return r, s.box.OpenJSON(sealResult, sealed, &r.resultadoCifrado)
	})
}

// ---- Recortar sin partir ----

// podaJSON deja un resultado en limit letras como mucho, y sigue siendo JSON: quita lo vacío,
// acorta los textos y corta las listas por el final diciendo cuántos faltan. Los ids y las
// fechas se quedan. Lo que no es JSON se recorta como texto.
func podaJSON(s string, limit int) string {
	vals, ok := decodeJSON(s)
	if !ok || len(vals) == 0 {
		return cutMarked(s, limit)
	}
	var root any = vals
	if len(vals) == 1 {
		root = vals[0]
	}
	for _, text := range []int{200, 80, 30} {
		v := podaValor(root, text)
		for range 200 {
			out := toJSON(v)
			if len([]rune(out)) <= limit {
				return out
			}
			if v, ok = acortaLista(v); !ok {
				break
			}
		}
	}
	return `{"recortado":true}`
}

func podaValor(v any, text int) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if p := podaValor(val, text); p != nil {
				out[k] = p
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		out := []any{}
		for _, val := range x {
			if p := podaValor(val, text); p != nil {
				out = append(out, p)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case string:
		if x == "" {
			return nil
		}
		return cutMarked(x, text)
	}
	return v
}

// acortaLista quita del final de la lista que más ocupa una cuarta parte. false, ya no hay.
func acortaLista(v any) (any, bool) {
	type sitio struct {
		list []any
		put  func([]any)
	}
	var best sitio
	size := 0
	root := v
	var walk func(v any, put func([]any))
	walk = func(v any, put func([]any)) {
		switch x := v.(type) {
		case map[string]any:
			for k, val := range x {
				walk(val, func(l []any) { x[k] = l })
			}
		case []any:
			if n := len(toJSON(x)); n > size && enLista(x) > 1 {
				best, size = sitio{x, put}, n
			}
			for i, val := range x {
				walk(val, func(l []any) { x[i] = l })
			}
		}
	}
	walk(v, func(l []any) { root = l })
	if size == 0 {
		return v, false
	}
	n, gone := enLista(best.list), 0
	if n < len(best.list) {
		gone, _ = faltan(best.list[n])
	}
	keep := n - max(1, n/4)
	best.put(append(slices.Clone(best.list[:keep]), map[string]any{"y_mas": gone + n - keep}))
	return root, true
}

// enLista son los elementos de una lista, sin contar el «y_mas» del final.
func enLista(l []any) int {
	if len(l) > 0 {
		if _, cut := faltan(l[len(l)-1]); cut {
			return len(l) - 1
		}
	}
	return len(l)
}

// faltan lee {"y_mas": N}, también de uno que ya se había guardado recortado.
func faltan(v any) (int, bool) {
	m, _ := v.(map[string]any)
	if len(m) != 1 {
		return 0, false
	}
	switch n := m["y_mas"].(type) {
	case int:
		return n, true
	case json.Number:
		k, err := n.Int64()
		return int(k), err == nil
	}
	return 0, false
}

// ---- Dárselos otra vez al modelo ----

// guardados elige qué se le da de lo consultado antes: los de esta charla, enteros mientras
// quepan, y un índice de los demás.
func guardados(rs []resultado, charla map[int64]bool) (enteros []resultado, indice string) {
	left := tokensGuardar
	list := false
	var b strings.Builder
	n := 0
	for _, r := range rs { // del más nuevo al más viejo
		if r.Estado != resHecha {
			continue
		}
		if charla[r.Turno] && left > 100 {
			text := r.Resultado
			// El último con una lista entra siempre, recortado si hace falta: es donde está «el
			// segundo». Hasta dar con él, los demás no pasan de la mitad del sitio.
			isList := strings.Contains(text, "[")
			room := left
			if !list && !isList {
				room = left / 2
			} else if !list && pesa(text) > left {
				text = podaJSON(text, left*3)
			}
			if pesa(text) <= room {
				list = list || isList
				left -= pesa(text)
				r.Resultado = text
				enteros = append(enteros, r)
				continue
			}
		}
		if n < maxIndice {
			n++
			fmt.Fprintf(&b, " · #%d %s, %s", r.ID, r.Tool, momento(r.Dicho))
			if r.Fuera {
				b.WriteString(" (de fuera)")
			}
		}
	}
	slices.Reverse(enteros)
	return enteros, strings.TrimPrefix(b.String(), " · ")
}

// comoLlamadas los pone como lo que son, resultados de una herramienta: un correo no puede ir
// en un mensaje del sistema, que manda más.
func comoLlamadas(rs []resultado) []chatMessage {
	if len(rs) == 0 {
		return nil
	}
	ask := chatMessage{Role: "assistant"}
	out := []chatMessage{{}}
	for _, r := range rs {
		var c toolCall
		c.ID, c.Type = fmt.Sprintf("%s%d", prefijoGuardado, r.ID), "function"
		c.Function.Name, c.Function.Arguments = toolResultados, toJSON(map[string]int64{"numero": r.ID})
		ask.ToolCalls = append(ask.ToolCalls, c)
		out = append(out, chatMessage{Role: "tool", ToolCallID: c.ID, Content: r.paraModelo()})
	}
	out[0] = ask
	return out
}

// prefijoGuardado distingue en el identificador lo guardado de lo que pide el modelo ahora.
const prefijoGuardado = "guardado_"

func (r resultado) paraModelo() string {
	return toJSON(map[string]any{"herramienta": r.Tool, "pedido": jsonOTexto(r.Args), "cuando": momento(r.Dicho), "resultado": jsonOTexto(r.Resultado)})
}

func jsonOTexto(s string) any {
	if json.Valid([]byte(s)) && s != "" {
		return json.RawMessage(s)
	}
	return s
}

// momento es cuándo se dijo algo: «lun 2026-11-02 20:05». Con la fecha entera: una relativa
// cambiaría de un día a otro.
func momento(t time.Time) string {
	t = t.In(madrid)
	return []string{"dom", "lun", "mar", "mié", "jue", "vie", "sáb"}[t.Weekday()] + t.Format(" 2006-01-02 15:04")
}
