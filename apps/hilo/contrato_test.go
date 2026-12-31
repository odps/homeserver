package hilo

import (
	"context"
	"testing"

	"homeserver/apps/hilo/telar"
	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/ops"
)

// TestContract es lo que cumple cualquier app con operaciones (platform/apptest). Aquí nadie crea
// una fila a mano: las madrigueras, los pasos, las puertas y los repasos salen de la cola. Así que
// el test pone las operaciones que las hacen, y da por empezada a la persona. Lo demás es la app
// tal cual.
func TestContract(t *testing.T) {
	apptest.Contract(t, func(t *testing.T) (*app.Env, *ops.Registry) {
		e := mount(t, started, addCreators)
		return e.env, e.ops.reg
	})
}

func started(s *service) func(context.Context, string) error {
	return func(ctx context.Context, owner string) error {
		if err := s.ready(ctx, owner); err != nil {
			return err
		}
		_, err := s.db.Exec(ctx, `UPDATE people SET started_at = created_at WHERE owner = $1 AND started_at IS NULL`, owner)
		return err
	}
}

type createIn struct {
	Question string `json:"question"`
}

func addCreators(e *testApp) {
	const secret = "Una pregunta inventada para la prueba"
	r := e.ops.reg
	door := func(q string) telar.Puerta {
		return telar.Puerta{Pregunta: q, PreguntaGrande: "¿Qué es el tiempo?", Porque: "Porque sí.", Campo: "historia", Semilla: telar.Semilla{Campo: "historia", Tipo: "mundo", Titulo: "Clock"}}
	}
	// burrow abre una con su camino, y deja las demás para no pasar de tres. Nada en la cola.
	burrow := func(ctx context.Context, p person, q string) (burrow, []step, error) {
		if _, err := p.tx.Exec(ctx, `UPDATE burrows SET state = 'paused' WHERE owner = $1 AND state = 'open'`, p.owner); err != nil {
			return burrow{}, nil, err
		}
		id, err := p.addBurrow(ctx, stateOpen, door(q))
		if err != nil {
			return burrow{}, nil, err
		}
		b, err := p.burrow(ctx, id)
		if err == nil {
			err = p.pathDone(ctx, b, testPath(b.Door))
		}
		if err == nil {
			_, err = p.dropJobs(ctx, `burrow_id = $2`, id)
		}
		if err != nil {
			return b, nil, err
		}
		path, err := p.stepsOf(ctx, id)
		if err == nil {
			b, err = p.burrow(ctx, id)
		}
		return b, path, err
	}
	ops.Add(r, ops.Op[createIn, burrowOut]{ID: "burrow.create", Title: "Prueba", Doc: "Prueba", Kind: ops.Command, Example: createIn{secret},
		Handle: func(ctx context.Context, c *ops.Call, in createIn) (burrowOut, error) {
			b, _, err := burrow(ctx, e.ops.in(c), in.Question)
			return burrowOut{burrowOf(b)}, err
		}})
	ops.Add(r, ops.Op[createIn, stepOut]{ID: "step.create", Title: "Prueba", Doc: "Prueba", Kind: ops.Command, Example: createIn{secret},
		Handle: func(ctx context.Context, c *ops.Call, in createIn) (stepOut, error) {
			_, path, err := burrow(ctx, e.ops.in(c), in.Question)
			if err != nil {
				return stepOut{}, err
			}
			return stepOut{stepOf(path[0])}, nil
		}})
	ops.Add(r, ops.Op[createIn, reviewOut]{ID: "review.create", Title: "Prueba", Doc: "Prueba", Kind: ops.Command, Example: createIn{secret},
		Handle: func(ctx context.Context, c *ops.Call, in createIn) (reviewOut, error) {
			p := e.ops.in(c)
			_, path, err := burrow(ctx, p, in.Question)
			if err == nil {
				err = p.addReview(ctx, path[0].ID, telar.Repaso{Pregunta: in.Question, Respuesta: "Porque sí."})
			}
			if err == nil {
				err = p.one(ctx, `UPDATE reviews SET due_on = $3 WHERE owner = $1 AND step_id = $2`, path[0].ID, p.day())
			}
			if err != nil {
				return reviewOut{}, err
			}
			v, err := first(p.reviews(ctx, `r.step_id = $2`, path[0].ID))
			return reviewOut{reviewOf(v)}, err
		}})
	ops.Add(r, ops.Op[createIn, struct {
		Door doorDTO `json:"door"`
	}]{ID: "door.create", Title: "Prueba", Doc: "Prueba", Kind: ops.Command, Example: createIn{secret},
		Handle: func(ctx context.Context, c *ops.Call, in createIn) (out struct {
			Door doorDTO `json:"door"`
		}, err error) {
			p := e.ops.in(c)
			id, err := p.addDoor(ctx, door(in.Question))
			if err != nil {
				return out, err
			}
			d, err := first(p.doors(ctx, `d.id = $2`, id))
			out.Door = doorOf(d)
			return out, err
		}})
	ops.Add(r, ops.Op[createIn, settingsOut]{ID: "settings.create", Title: "Prueba", Doc: "Prueba", Kind: ops.Command, Example: createIn{secret},
		Handle: func(ctx context.Context, c *ops.Call, _ createIn) (settingsOut, error) {
			p := e.ops.in(c)
			if err := p.touch(ctx); err != nil {
				return settingsOut{}, err
			}
			return e.ops.settings(ctx, p)
		}})
}
