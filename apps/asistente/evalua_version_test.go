package asistente

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Lo que la evaluación necesita saber de esta versión del asistente. La de la anterior está
// en testdata/evaluacion/antes/.

const evVersion = "nueva"

// evPonHora le da la hora del escenario.
func evPonHora(a *agent, ahora func() time.Time) { a.piezas().ahora = ahora }

func evPonRecuerdos(ctx context.Context, a *agent, c config, textos []string) error {
	for _, s := range textos {
		if _, err := a.store.apuntaRecuerdo(ctx, c.AppsUser, recuerdo{Texto: s, Categoria: categoriaDe(""), Delicado: esDelicado(s), Estado: recuerdoGuardado}); err != nil {
			return err
		}
	}
	return nil
}

func evRecuerdos(ctx context.Context, a *agent, c config) (out []string) {
	list, _ := a.store.recuerdos(ctx, c.AppsUser)
	for _, m := range list {
		out = append(out, m.Texto)
	}
	return out
}

// evPonTurno deja en el historial un mensaje y su respuesta, dichos en ese momento.
func evPonTurno(ctx context.Context, a *agent, c config, dice, talia string, cuando time.Time) error {
	chat := conversacion(c)
	return pgx.BeginFunc(ctx, a.store.db, func(tx pgx.Tx) error {
		if err := a.store.ponDueno(ctx, tx, chat, c.AppsUser); err != nil {
			return err
		}
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO turns (chat_id, owner, via, state, said_at) VALUES ($1, $2, 'telegram', 'hecho', $3) RETURNING id`, chat, c.AppsUser, cuando).Scan(&id); err != nil {
			return err
		}
		if _, err := a.store.ponMensaje(ctx, tx, chat, id, "user", dice, cuando, false); err != nil {
			return err
		}
		_, err := a.store.ponMensaje(ctx, tx, chat, id, "assistant", talia, cuando, false)
		return err
	})
}

// evDestino recoge lo que se le contesta a la página.
type evDestino struct{ evWeb }

func (d *evDestino) empieza(context.Context, turno) func() { return func() {} }

func (d *evDestino) contesta(_ context.Context, _ turno, r respuesta) error {
	d.textos = append(d.textos, r.Texto)
	for _, x := range r.Avisos {
		d.textos = append(d.textos, x.Texto)
	}
	for _, o := range r.Opciones {
		d.opciones = append(d.opciones, o.Texto)
	}
	for _, q := range r.Preguntas {
		d.preguntas = append(d.preguntas, q.Title+": "+q.Text)
	}
	return nil
}

func (d *evDestino) falla(_ context.Context, _ turno, texto string, avisos []aviso) {
	d.textos = append(d.textos, texto)
	for _, x := range avisos {
		d.textos = append(d.textos, x.Texto)
	}
}

// evPorLaWeb lo manda como la página: sin pasar por Telegram.
func evPorLaWeb(ctx context.Context, a *agent, c config, texto string, escrito time.Time, n int64) (evWeb, error) {
	d := &evDestino{evWeb{hay: true}}
	r, err := a.recibe(ctx, c, entrada{Texto: texto, Dicho: escrito, Via: viaWeb, IDCliente: fmt.Sprintf("evaluacion-%d", n)}, d)
	if err != nil {
		return evWeb{}, err
	}
	select {
	case <-r.Fin:
		return d.evWeb, nil
	case <-ctx.Done():
		return evWeb{}, ctx.Err()
	}
}
