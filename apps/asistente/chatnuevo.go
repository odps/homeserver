package asistente

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/app"
)

// El chat nuevo: borrar la conversación y empezar en limpio, o solo empezar otra, como /nuevo. Lo
// pide la persona con su botón o con /borrar. El modelo no tiene herramienta para ello: una orden
// escondida en un correo no puede borrar nada.

var errOcupada = errPedido{http.StatusConflict, "ocupada", "Espera a que conteste, o páralo, y vuelve a probar."}

// chatNuevo borra la conversación; con guarda, solo empieza otra y lo de antes se sigue viendo.
// seq es el último evento que queda. Repetirlo no cambia nada.
//
// Se quedan los recuerdos guardados, las notas y el gasto. También los turnos, que no dicen nada:
// con ellos, un mensaje que el móvil repita no se hace otra vez.
func (a *agent) chatNuevo(ctx context.Context, c config, guarda bool) (seq int64, err error) {
	chat, q := conversacion(c), &a.piezas().cola
	q.entra.Lock()
	defer q.entra.Unlock()
	// Una confirmación a medias apuntaría al acabar qué era, ya en la conversación nueva.
	if !q.preguntas.TryLock() {
		return 0, errOcupada
	}
	defer q.preguntas.Unlock()
	if a.ocupada(chat) {
		return 0, errOcupada
	}
	dueno := c.AppsUser
	var pendientes []filaAsk
	err = pgx.BeginFunc(ctx, a.store.db, func(tx pgx.Tx) error {
		if err := cogeRecuerdos(ctx, tx, dueno); err != nil { // lo primero, como en enRecuerdos
			return err
		}
		if err := a.store.ponDueno(ctx, tx, chat, dueno); err != nil {
			return err
		}
		if dueno == "" { // por Telegram y sin cuenta elegida: la que tuviera el chat, que es el mismo
			if err := tx.QueryRow(ctx, `SELECT coalesce(owner, '') FROM chats WHERE chat_id = $1`, chat).Scan(&dueno); err != nil {
				return err
			}
		}
		var ultimo string
		var aMedias bool // uno que no se pudo cerrar: recoge contaría después cómo acabó
		if err := tx.QueryRow(ctx, `SELECT c.last_seq, coalesce(e.kind, ''),
				EXISTS (SELECT 1 FROM turns t WHERE t.chat_id = $1 AND t.owner = $2 AND t.state IN ('espera', 'en_curso'))
			FROM chats c LEFT JOIN events e ON e.chat_id = c.chat_id AND e.seq = c.last_seq AND e.owner = $2
			WHERE c.chat_id = $1`, chat, dueno).Scan(&seq, &ultimo, &aMedias); err != nil {
			return err
		}
		if aMedias {
			return errOcupada
		}
		if guarda {
			if t := tipoEvento(ultimo); t != evNueva && t != evBorrada {
				seq, err = a.store.empiezaOtra(ctx, tx, chat, dueno)
			}
			return err
		}
		if pendientes, err = a.store.borraConversacion(ctx, tx, chat, dueno); err != nil {
			return err
		}
		if tipoEvento(ultimo) != evBorrada {
			seq, err = a.store.publica(ctx, tx, chat, dueno, 0, evBorrada, struct{}{})
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	a.forgetFound(chat)
	if !guarda {
		a.mu.Lock()
		a.answered = nil
		a.mu.Unlock()
		q.olvidaOrdenes()
		if len(pendientes) > 0 {
			a.once("quitar preguntas", func(ctx context.Context) {
				// Primero en su app: si en Telegram no se puede quitar un botón, que ya no haga nada.
				for _, p := range pendientes {
					if p.App != appPropia && time.Now().Before(p.Caduca) {
						if _, _, err := a.confirmAny(ctx, c, p.App, p.Codigo, true); err != nil {
							a.log.Warn("retirar una pregunta", "app", p.App, "err", app.Cause(err))
						}
					}
				}
				for _, p := range pendientes {
					if c.TelegramToken != "" && p.TgMessage != 0 {
						a.quitaBotones(ctx, a.tg(c), chat, p.TgMessage, p.Texto+" — "+saidGone)
					}
				}
			})
		}
	}
	a.avisaPaginas(chat)
	return seq, nil
}

// borraConversacion borra lo que es de la cuenta: de los mensajes, lo de cuando el chat era de otra
// no lo ve nadie, y se va solo a los treinta días. Devuelve las preguntas que seguían pendientes.
func (s store) borraConversacion(ctx context.Context, tx pgx.Tx, chat int64, dueno string) (pendientes []filaAsk, err error) {
	rows, err := tx.Query(ctx, `DELETE FROM asks WHERE chat_id = $1 AND owner IN ($2, '') RETURNING state, coalesce(tg_message, 0), expires_at, sealed`, chat, dueno)
	if err != nil {
		return nil, err
	}
	todas, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (q filaAsk, err error) {
		var sealed []byte
		if err := r.Scan(&q.Estado, &q.TgMessage, &q.Caduca, &sealed); err != nil || q.Estado != askPendiente {
			return q, err
		}
		return q, s.box.OpenJSON(sealAsk, sealed, &q.askGuardada)
	})
	if err != nil {
		return nil, err
	}
	for _, q := range todas {
		if q.Estado == askPendiente {
			pendientes = append(pendientes, q)
		}
	}
	for _, q := range []string{
		`DELETE FROM messages x USING chats c WHERE ` + deEstaCuenta,
		`DELETE FROM events WHERE chat_id = $1 AND owner IN ($2, '')
			AND NOT (kind = '` + string(evBorrada) + `' AND seq = (SELECT last_seq FROM chats WHERE chat_id = $1))`,
	} {
		if _, err := tx.Exec(ctx, q, chat, dueno); err != nil {
			return nil, err
		}
	}
	for _, q := range []string{
		`DELETE FROM summaries WHERE chat_id = $1`,
		`DELETE FROM tool_results WHERE chat_id = $1`,
		`DELETE FROM pseudonyms WHERE chat_id = $1`,
		`DELETE FROM locations WHERE chat_id = $1`,
		`UPDATE chats SET reset_at = now() WHERE chat_id = $1`,
	} {
		if _, err := tx.Exec(ctx, q, chat); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO kv (key, value) VALUES ($1, (extract(epoch FROM clock_timestamp()) * 1000000)::bigint::text)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, claveBorrado(chat)); err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `DELETE FROM memories WHERE owner = $1 AND state = 'pendiente'`, dueno)
	return pendientes, err
}

// olvidaOrdenes quita lo que se contestó a las órdenes. Su id se queda: un /gasto que el móvil
// repita no se apunta dos veces. Con q.entra.
func (q *cola) olvidaOrdenes() {
	for i, o := range q.ordenes {
		n := ordenAtendida{id: o.id, seq: o.seq}
		if o.texto != "" { // solo lo lleva la ubicación
			n.texto = "Has borrado la conversación, y con ella tu ubicación. Compártela otra vez si quieres que la use."
		}
		q.ordenes[i] = n
	}
}

// ---- /borrar ----

const (
	botonBorra = "x:"
	borraTodo  = "b:" // y cuándo se preguntó
	borraNada  = "g:" // empezar sin borrar; ídem
	borraNo    = "n"
)

// ordenBorrar atiende /borrar. En la página y en la app la confirmación es la del botón, y no
// llega aquí salvo que sean de una versión anterior.
func (a *agent) ordenBorrar(ctx context.Context, v via, arg string) aviso {
	switch {
	case arg != "":
		return aviso{Texto: "Para borrar una nota, /borrarnota y su número, que sale en /notas. Para borrar la conversación, /borrar y nada más."}
	case v != viaTelegram:
		return aviso{Texto: "La conversación se borra con «Chat nuevo», arriba. Si no lo ves, carga otra vez la página o actualiza la app."}
	}
	now, err := a.store.ahora(ctx)
	if err != nil {
		return aviso{Texto: "Ahora no puedo. Prueba en un momento."}
	}
	cuando := strconv.FormatInt(now.UnixMicro(), baseMinima)
	return aviso{Texto: "¿Borro la conversación? Se borra de la web y de la app del móvil, y no se puede deshacer. Lo que recuerdo de ti y tus notas se quedan. Estos mensajes siguen en Telegram: aquí los borras tú.",
		Botones: []opcion{{"Borrar y empezar", botonBorra + borraTodo + cuando}, {"Empezar sin borrar", botonBorra + borraNada + cuando}, {"Cancelar", botonBorra + borraNo}}}
}

// pulsaBorrar atiende sus botones. Solo se llama con la persona ya comprobada.
func (a *agent) pulsaBorrar(ctx context.Context, c config, dato string) aviso {
	if dato == borraNo {
		return aviso{Texto: "Vale, no borro nada."}
	}
	s, guarda := strings.CutPrefix(dato, borraNada)
	if !guarda {
		s = strings.TrimPrefix(dato, borraTodo)
	}
	otraVez := func(texto string) aviso {
		return aviso{Texto: texto, Botones: []opcion{{"Volver a probar", botonBorra + dato}, {"Cancelar", botonBorra + borraNo}}}
	}
	us, err := strconv.ParseInt(s, baseMinima, 64)
	if err != nil {
		return aviso{Texto: saidGone}
	}
	now, err := a.store.ahora(ctx)
	if err == nil {
		// Un botón de hace días borraría lo que se haya hablado después.
		if cuando := time.UnixMicro(us); cuando.After(now) || now.After(cuando.Add(duraPregunta)) {
			return aviso{Texto: saidGone}
		}
		_, err = a.chatNuevo(ctx, c, guarda)
	}
	switch {
	case errors.Is(err, errOcupada):
		return otraVez(errOcupada.mensaje)
	case err != nil:
		a.log.Error("chat nuevo", "err", app.Cause(err))
		return otraVez("No he podido. Prueba en un momento.")
	case guarda:
		return aviso{Texto: "Conversación nueva. ¿En qué te ayudo?"}
	}
	return aviso{Texto: "Conversación borrada. ¿En qué te ayudo?"}
}

// deLoBorrado dice si un mensaje de Telegram es de antes de borrar la conversación. Las etiquetas de
// sus botones ya no son de nadie, o son de otro dato. Sin fecha es que es muy viejo.
func (s store) deLoBorrado(ctx context.Context, chat, fecha int64) (si bool) {
	s.db.QueryRow(ctx, `SELECT value::bigint > $2::bigint * 1000000 FROM kv WHERE key = $1`, claveBorrado(chat), fecha).Scan(&si)
	return si
}

// claveBorrado guarda en kv cuándo se borró la conversación. reset_at no vale: también lo mueve /nuevo.
func claveBorrado(chat int64) string { return "borrado:" + strconv.FormatInt(chat, 10) }

// ---- En la página ----

func (w chatWeb) vacia(rw http.ResponseWriter, r *http.Request) {
	var in struct {
		Guardar *bool `json:"guardar"`
	}
	c, ok := w.a.pideJSON(rw, r, &in)
	if !ok {
		return
	}
	if in.Guardar == nil {
		w.contestaErr(rw, noSeEntiende)
		return
	}
	seq, err := w.a.chatNuevo(r.Context(), c, *in.Guardar)
	if err != nil {
		w.contestaErr(rw, err)
		return
	}
	daJSON(rw, http.StatusOK, map[string]any{"seq": seq})
}

func (w chatWeb) formVacia(rw http.ResponseWriter, r *http.Request) {
	c, ok := w.formulario(rw, r)
	if !ok {
		return
	}
	que := r.PostForm.Get("que")
	if que != "borrar" && que != "guardar" {
		http.Error(rw, "error", http.StatusBadRequest)
		return
	}
	_, err := w.a.chatNuevo(r.Context(), c, que == "guardar")
	w.vuelve(rw, r, c, err)
}
