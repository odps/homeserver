package ops

import (
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/app"
	"homeserver/platform/textx"
)

// Lo que borra y pide el asistente se pregunta antes a la persona: aquí queda guardado, y
// el asistente pinta un botón. El modelo no puede confirmar: el código del botón no está en
// el texto que recibe, no hay tool para usarlo, y a ConfirmPath solo llega el programa del
// asistente (internalCalls, en platform/app).

const (
	confirmFor        = 10 * time.Minute
	clockSlack        = time.Minute // que el reloj del móvil se atrase un poco no la caduca
	keepConfirmations = 24 * time.Hour
	maxAsk            = 600 // letras de Ask.Text
	maxPending        = 20  // sin contestar, de una persona
)

const errChanged = "Ha cambiado desde que te lo pregunté. Pídemelo otra vez."

// pending es lo que se guarda, cifrado. Al hacerse, solo quedan el título y el texto.
type pending struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	Rev   int64  `json:"rev,omitzero"`
	In    string `json:"in,omitempty"`
}

func (r *Registry) sealAsk() string { return r.env.Name + "/confirmations" }

// question pregunta a la app qué se va a hacer, sacado de lo guardado.
func question(ctx context.Context, c *Call, o *operation, in any) (Ask, error) {
	a, err := o.ask(ctx, c, in)
	if err != nil {
		return a, err
	}
	a.Text = textx.Line(a.Text, 1<<20) // una línea, sin nada que la haga leerse de otra forma
	if a.Text == "" {
		return a, errors.New("ops: " + o.id + ": Ask no dice nada")
	}
	if letters(a.Text) > maxAsk {
		// Recortado, la persona aceptaría algo que no ha leído.
		return a, app.Bad("Es demasiado largo para confirmarlo aquí: hazlo en la web.")
	}
	return a, nil
}

// askFirst guarda lo que se ha pedido sin hacerlo.
func (r *Registry) askFirst(ctx context.Context, c *Call, q *request) (*ConfirmMeta, error) {
	a, err := question(ctx, c, q.op, q.in)
	if err != nil {
		return nil, err
	}
	var waiting int
	if err := c.Tx.QueryRow(ctx, `SELECT count(*) FROM confirmations WHERE owner = $1 AND done_at IS NULL AND created_at > $2`,
		c.Owner(), c.Now.Add(-confirmFor)).Scan(&waiting); err != nil {
		return nil, err
	}
	if waiting >= maxPending {
		return nil, &Error{Code: codeRateLimited, Message: "Hay demasiadas cosas sin confirmar. Que la persona conteste a esas antes, o que lo haga en la web."}
	}
	sealed, err := r.env.Box.SealJSON(r.sealAsk(), pending{q.op.title, a.Text, a.Rev, string(q.raw)})
	if err != nil {
		return nil, err
	}
	id := rand.Text()
	if _, err := c.Tx.Exec(ctx, `INSERT INTO confirmations (id, owner, op, created_at, sealed) VALUES ($1, $2, $3, $4, $5)`,
		id, c.Owner(), q.op.id, c.Now, sealed); err != nil {
		return nil, err
	}
	return &ConfirmMeta{ID: id, Title: q.op.title, Text: a.Text, Kind: q.op.kind.String(), ExpiresAt: c.Now.Add(confirmFor)}, nil
}

// serveConfirm atiende ConfirmPath: la persona ha pulsado el botón.
func (r *Registry) serveConfirm(w http.ResponseWriter, req *http.Request) {
	start := time.Now()
	if !app.Internal(req) {
		http.Error(w, "solo para las apps del servidor", http.StatusForbidden)
		return
	}
	id := requestIDOf(req.Header)
	if id == "" {
		id = strings.ToLower(rand.Text()[:16])
	}
	var reply ConfirmReply
	op, err := "?", error(&Error{Code: codeInternal, Message: "Algo ha fallado. Prueba otra vez."})
	app.Safe(r.env.Log, "confirmar", func() {
		var in ConfirmRequest
		body, readErr := io.ReadAll(http.MaxBytesReader(w, req.Body, 4<<10))
		switch {
		case req.Method != http.MethodPost:
			err = errMethod
		case readErr != nil || json.Unmarshal(body, &in, json.RejectUnknownMembers(true)) != nil || !(app.Identity{User: in.User}).IsUser():
			err = Invalid("", "La petición no se entiende.")
		default:
			ctx, cancel := context.WithTimeout(req.Context(), callLimit)
			defer cancel()
			err = retry(func() (err error) {
				op, reply, err = r.confirm(ctx, in, r.now())
				return err
			})
		}
	})
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", mediaJSON)
	h.Set("X-Request-Id", id)
	status, body := http.StatusOK, []byte(nil)
	if err == nil {
		body, err = encode(reply)
	}
	if err != nil {
		e, inside := toError(err)
		if inside {
			r.logCause("confirmar", op, id, err)
		}
		status, body = e.Status(), errorBody(e, id)
	}
	w.WriteHeader(status)
	w.Write(body)
	r.logStatus(op, Agent, id, start, status)
}

// confirm hace lo que se preguntó, si es de esa persona, no ha caducado y todo sigue igual.
// Dos veces lo mismo contesta lo mismo y lo hace una.
func (r *Registry) confirm(ctx context.Context, in ConfirmRequest, now time.Time) (op string, reply ConfirmReply, err error) {
	op = "?"
	in.ID = textx.Line(in.ID, 64) // con el mismo se busca y se marca: si no, se haría dos veces
	gone := &Error{Code: codeNotFound, Message: "Ya no vale. Pídemelo otra vez."}
	changed := &Error{Code: codeConflict, Message: errChanged}
	var after []func()
	err = pgx.BeginFunc(ctx, r.env.DB, func(tx pgx.Tx) error {
		if err := lockOwner(ctx, tx, in.User); err != nil {
			return err
		}
		var created time.Time
		var done *time.Time
		var sealed []byte
		err := tx.QueryRow(ctx, `SELECT op, created_at, done_at, sealed FROM confirmations WHERE id = $1 AND owner = $2`, in.ID, in.User).
			Scan(&op, &created, &done, &sealed)
		if errors.Is(err, pgx.ErrNoRows) {
			return gone
		}
		if err != nil {
			return err
		}
		o := r.find(op)
		if o == nil || o.ask == nil {
			return gone // de otra versión
		}
		var p pending
		if err := r.env.Box.OpenJSON(r.sealAsk(), sealed, &p); err != nil {
			return err
		}
		reply = ConfirmReply{Done: true, Title: p.Title, Text: p.Text, Tool: o.tool}
		if done != nil {
			return nil
		}
		if in.Cancel {
			reply.Done = false
			_, err := tx.Exec(ctx, `DELETE FROM confirmations WHERE id = $1 AND owner = $2`, in.ID, in.User)
			return err
		}
		// Desde que se pidió, y no hasta una hora apuntada: si el reloj se atrasa dos horas,
		// el botón de borrar no puede valer dos horas más.
		if age := now.Sub(created); age < -clockSlack || age > confirmFor {
			return gone
		}
		args := o.newIn()
		if _, err := o.inShape.read([]byte(p.In), args, false); err != nil {
			return gone // la operación ya no se pide así
		}
		c := &Call{Who: app.Identity{User: in.User, Name: in.User}, Via: Agent, Now: now, Tx: tx, reg: r, op: o.id}
		defer func() { after = c.after }()
		a, err := question(ctx, c, o, args)
		if errors.Is(err, app.ErrNotFound) || app.IsBad(err) {
			return changed
		}
		if err != nil {
			return err
		}
		if a.Text != p.Text || a.Rev != p.Rev {
			return changed
		}
		if _, err := o.handle(ctx, c, args); errors.Is(err, app.ErrNotFound) {
			return changed
		} else if err != nil {
			return err
		}
		sealed, err = r.env.Box.SealJSON(r.sealAsk(), pending{Title: p.Title, Text: p.Text})
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE confirmations SET done_at = $3, sealed = $4 WHERE id = $1 AND owner = $2`, in.ID, in.User, now, sealed)
		return err
	})
	if err != nil {
		reply = ConfirmReply{}
		return op, reply, err
	}
	for _, do := range after {
		do()
	}
	return op, reply, nil
}
