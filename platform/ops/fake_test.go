package ops_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/dbtest"
	"homeserver/platform/fmtes"
	"homeserver/platform/hora"
	"homeserver/platform/ops"
	"homeserver/platform/seal"
)

// Una app de mentira con lo que puede tener una de verdad: dinero, una lista dentro de una
// fila, una tabla que se escribe con ON CONFLICT y algo que solo ve un programa.

const schema = `
CREATE TABLE owners (owner text PRIMARY KEY);
CREATE SEQUENCE change_seq;
CREATE TABLE changes (
    owner     text NOT NULL REFERENCES owners ON DELETE CASCADE,
    entity_id uuid NOT NULL,
    entity    text NOT NULL,
    seq       bigint NOT NULL,
    deleted   boolean NOT NULL,
    at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner, entity_id)
);
CREATE INDEX changes_seq ON changes (owner, seq);
CREATE TABLE sync_floor (owner text PRIMARY KEY REFERENCES owners ON DELETE CASCADE, seq bigint NOT NULL);
CREATE TABLE idempotency (
    owner      text NOT NULL REFERENCES owners ON DELETE CASCADE,
    key        text NOT NULL,
    op         text NOT NULL,
    req_token  bigint NOT NULL,
    created_at timestamptz NOT NULL,
    sealed     bytea NOT NULL,
    PRIMARY KEY (owner, key)
);
CREATE INDEX idempotency_age ON idempotency (created_at);
CREATE TABLE confirmations (
    id         text PRIMARY KEY,
    owner      text NOT NULL REFERENCES owners ON DELETE CASCADE,
    op         text NOT NULL,
    created_at timestamptz NOT NULL,
    done_at    timestamptz,
    sealed     bytea NOT NULL
);
CREATE INDEX confirmations_owner ON confirmations (owner);
CREATE FUNCTION note_change() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE
    r record;
BEGIN
    IF TG_OP = 'DELETE' THEN r := OLD; ELSE r := NEW; END IF;
    IF TG_WHEN = 'BEFORE' OR TG_OP = 'DELETE' THEN
        PERFORM pg_advisory_xact_lock(hashtextextended(TG_TABLE_SCHEMA || '|' || r.owner, 0));
        r.rev := nextval('change_seq');
    END IF;
    IF TG_WHEN = 'BEFORE' THEN
        RETURN r;
    END IF;
    INSERT INTO changes (owner, entity_id, entity, seq, deleted)
        SELECT o.owner, r.uid, TG_ARGV[0], r.rev, TG_OP = 'DELETE' FROM owners o WHERE o.owner = r.owner
        ON CONFLICT (owner, entity_id) DO UPDATE SET seq = excluded.seq, deleted = excluded.deleted, at = now();
    RETURN NULL;
END $$;
CREATE TABLE notes (
    uid    uuid PRIMARY KEY DEFAULT uuidv7(),
    owner  text NOT NULL REFERENCES owners ON DELETE CASCADE,
    rev    bigint NOT NULL DEFAULT 0,
    sealed bytea NOT NULL
);
CREATE TABLE extra (title text NOT NULL); -- solo la usa el fallo inClear
CREATE TABLE labels (
    uid    uuid NOT NULL DEFAULT uuidv7(),
    owner  text NOT NULL REFERENCES owners ON DELETE CASCADE,
    rev    bigint NOT NULL DEFAULT 0,
    name   text NOT NULL,
    uses   int NOT NULL DEFAULT 1,
    PRIMARY KEY (owner, name)
);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON notes FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON notes FOR EACH ROW EXECUTE FUNCTION note_change('note');
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON labels FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON labels FOR EACH ROW EXECUTE FUNCTION note_change('label');
`

type part struct {
	Name  string `json:"name" jsonschema:"qué es"`
	Cents int64  `json:"price_cents"`
}

type noteFields struct {
	Title  string `json:"title" jsonschema:"de qué es"`
	Cents  int64  `json:"amount_cents" jsonschema:"cuánto"`
	Parts  []part `json:"parts,omitempty"`
	Detail string `json:"detail,omitempty"`
}

type note struct {
	ID     string `json:"id"`
	Rev    int64  `json:"rev"`
	Secret string `json:"secret" agent:"-"` // algo que al modelo no le sirve
	noteFields
}

type label struct {
	ID   string `json:"id"`
	Rev  int64  `json:"rev"`
	Name string `json:"name"`
	Uses int64  `json:"uses"`
}

type (
	createIn struct{ noteFields }
	updateIn struct {
		ID string `json:"id"`
		ops.IfRev
		noteFields
	}
	deleteIn struct {
		ID string `json:"id" jsonschema:"el de fake_lista"`
		ops.IfRev
	}
	noteOut struct {
		Note note `json:"note"`
	}
	listIn struct {
		ops.PageIn
		Text string `json:"text,omitempty"`
	}
	listOut struct {
		ops.Page[note]
		Total int64 `json:"total_cents"`
	}
	labelIn struct {
		Name string `json:"name"`
	}
	labelOut struct {
		Label label `json:"label"`
	}
)

type fake struct {
	env    *app.Env
	clock  *apptest.Clock
	logs   *apptest.Log
	reg    *ops.Registry
	create *ops.Action[createIn, noteOut]
	update *ops.Action[updateIn, noteOut]
	calls  atomic.Int64          // veces que se ha escrito una nota, también las deshechas
	during func(context.Context) // dentro de Handle, con la transacción abierta
	broken string                // un fallo puesto a propósito, de los de TestContractCatches
}

// Lo que se puede hacer mal en una app sin que se note al usarla.
const (
	othersRows    = "una lista con las filas de todos"
	othersSum     = "una suma con lo de todos"
	blindExample  = "un Example que no encuentra nada"
	shownError    = "una lista que enseña el error de dentro"
	shownNoTool   = "lo mismo en una operación sin tool"
	inClear       = "un texto en claro en otra tabla"
	deletingWrite = "un borrado que dice ser un Command"
	askWithoutRev = "una pregunta sin el rev de la fila"
)

func (f *fake) box() *seal.Box { return f.env.Box }

func (f *fake) open(row pgx.CollectableRow) (n note, err error) {
	var sealed []byte
	if err = row.Scan(&n.ID, &n.Rev, &sealed); err == nil {
		err = f.box().OpenJSON("fake/notes", sealed, &n.noteFields)
	}
	n.Secret = "solo para programas"
	return n, err
}

func (f *fake) one(ctx context.Context, c *ops.Call, sql string, args ...any) (note, error) {
	rows, _ := c.Tx.Query(ctx, sql, args...)
	n, err := pgx.CollectExactlyOneRow(rows, f.open)
	if errors.Is(err, pgx.ErrNoRows) {
		err = app.ErrNotFound
	}
	return n, err
}

func (f *fake) get(ctx context.Context, c *ops.Call, id string) (note, error) {
	return f.one(ctx, c, `SELECT uid::text, rev, sealed FROM notes WHERE owner = $1 AND uid = $2`, c.Owner(), id)
}

func (n noteFields) check() error {
	if strings.TrimSpace(n.Title) == "" {
		return ops.Invalid("title", "Falta el título.")
	}
	return nil
}

func (n noteFields) ask() string {
	text := "«" + n.Title + "» · " + fmtes.Euros(float64(n.Cents)/100)
	for _, p := range n.Parts {
		text += " · «" + p.Name + "» " + fmtes.Euros(float64(p.Cents)/100)
	}
	if n.Detail != "" {
		text += " · «" + n.Detail + "»"
	}
	return text
}

func newRegistry(env *app.Env, f *fake) *ops.Registry {
	var ready func(context.Context, string) error
	now := time.Now
	if f.clock != nil {
		now = f.clock.Now
		ready = func(ctx context.Context, owner string) error {
			_, err := env.DB.Exec(ctx, `INSERT INTO owners VALUES ($1) ON CONFLICT DO NOTHING`, owner)
			return err
		}
	}
	r := ops.New(env, now, ready)
	example := noteFields{"Café con leche", 120, []part{{"Azúcar", 5}}, "En la barra"}
	const id = "019b5a60-3f1c-7d2a-8a51-0c9f6e2b7d14"

	f.create = ops.Add(r, ops.Op[createIn, noteOut]{ID: "note.create", Title: "Apuntar una nota", Doc: "Guarda una nota.", Kind: ops.Command, Tool: "fake_apuntar", Example: createIn{example},
		Ask: func(_ context.Context, _ *ops.Call, in createIn) (ops.Ask, error) {
			return ops.Ask{Text: in.ask()}, in.check()
		},
		Handle: func(ctx context.Context, c *ops.Call, in createIn) (out noteOut, err error) {
			f.calls.Add(1)
			if err := in.check(); err != nil {
				return out, err
			}
			if f.broken == inClear {
				c.Tx.Exec(ctx, `INSERT INTO extra VALUES ($1)`, strings.ReplaceAll(in.Title, "\x00", ""))
			}
			sealed, _ := f.box().SealJSON("fake/notes", in.noteFields)
			out.Note, err = f.one(ctx, c, `INSERT INTO notes (owner, sealed) VALUES ($1, $2) RETURNING uid::text, rev, sealed`, c.Owner(), sealed)
			if f.during != nil {
				f.during(ctx)
			}
			return out, err
		}})
	f.update = ops.Add(r, ops.Op[updateIn, noteOut]{ID: "note.update", Title: "Cambiar una nota", Doc: "Cambia una nota entera.", Kind: ops.Command, Example: updateIn{ID: id, noteFields: example},
		Handle: func(ctx context.Context, c *ops.Call, in updateIn) (out noteOut, err error) {
			old, err := f.get(ctx, c, in.ID)
			if f.broken == shownNoTool && err != nil && !errors.Is(err, app.ErrNotFound) {
				return out, ops.Invalid("title", err.Error())
			}
			if err == nil {
				err = in.Check(old.Rev, old)
			}
			if err == nil {
				err = in.check()
			}
			if err != nil {
				return out, err
			}
			sealed, _ := f.box().SealJSON("fake/notes", in.noteFields)
			out.Note, err = f.one(ctx, c, `UPDATE notes SET sealed = $3 WHERE owner = $1 AND uid = $2 RETURNING uid::text, rev, sealed`, c.Owner(), in.ID, sealed)
			return out, err
		}})
	deletes, exampleList := ops.Destructive, listIn{}
	switch f.broken {
	case deletingWrite:
		deletes = ops.Command
	case blindExample:
		exampleList.Text = "Té"
	}
	ops.Add(r, ops.Op[deleteIn, ops.Empty]{ID: "note.delete", Title: "Borrar una nota", Doc: "Borra una nota.", Kind: deletes, Tool: "fake_borrar", Example: deleteIn{ID: id},
		Ask: func(ctx context.Context, c *ops.Call, in deleteIn) (ops.Ask, error) {
			n, err := f.get(ctx, c, in.ID)
			if f.broken == askWithoutRev {
				n.Rev = 0
			}
			return ops.Ask{Text: n.ask(), Rev: n.Rev}, err
		},
		Handle: func(ctx context.Context, c *ops.Call, in deleteIn) (ops.Empty, error) {
			n, err := f.get(ctx, c, in.ID)
			if err == nil {
				err = in.Check(n.Rev, n)
			}
			if err == nil {
				_, err = c.Tx.Exec(ctx, `DELETE FROM notes WHERE owner = $1 AND uid = $2`, c.Owner(), in.ID)
			}
			return ops.Empty{}, err
		}})
	ops.Add(r, ops.Op[listIn, listOut]{ID: "note.list", Title: "Las notas", Doc: "Las notas, de la más nueva a la más antigua.", Tool: "fake_lista", Example: exampleList,
		Handle: func(ctx context.Context, c *ops.Call, in listIn) (out listOut, err error) {
			after := "ffffffff-ffff-ffff-ffff-ffffffffffff"
			if err := c.OpenCursor(in.Cursor, in.Text, &after); err != nil {
				return out, err
			}
			mine := `owner = $1`
			if f.broken == othersRows {
				mine = `$1 <> ''`
			}
			rows, _ := c.Tx.Query(ctx, `SELECT uid::text, rev, sealed FROM notes WHERE `+mine+` AND uid < $2 ORDER BY uid DESC`, c.Owner(), after)
			all, err := pgx.CollectRows(rows, f.open)
			if f.broken == shownError && err != nil {
				return out, app.Bad("No se ha podido: " + err.Error())
			}
			if err != nil {
				return out, err
			}
			all = slices.DeleteFunc(all, func(n note) bool { return !strings.Contains(n.Title, in.Text) })
			if len(all) > in.Size() {
				all = all[:in.Size()]
				if out.NextCursor, err = c.NextCursor(in.Text, all[len(all)-1].ID); err != nil {
					return out, err
				}
			}
			for _, n := range all {
				out.Total += n.Cents
			}
			if f.broken == othersSum {
				c.Tx.QueryRow(ctx, `SELECT 120 * count(*) FROM notes`).Scan(&out.Total)
			}
			out.Items = all
			return out, nil
		}})
	ops.Add(r, ops.Op[labelIn, labelOut]{ID: "label.create", Title: "Poner una etiqueta", Doc: "Pone una etiqueta, o cuenta otra vez la que ya está.", Kind: ops.Command, Example: labelIn{"bares"},
		Handle: func(ctx context.Context, c *ops.Call, in labelIn) (out labelOut, err error) {
			if strings.ContainsRune(in.Name, 0) || len(in.Name) > 1000 {
				return out, ops.Invalid("name", "Ese nombre no vale.")
			}
			l := &out.Label
			err = c.Tx.QueryRow(ctx, `INSERT INTO labels (owner, name) VALUES ($1, $2) ON CONFLICT (owner, name) DO UPDATE SET uses = labels.uses + 1
				RETURNING uid::text, rev, name, uses`, c.Owner(), in.Name).Scan(&l.ID, &l.Rev, &l.Name, &l.Uses)
			return out, err
		}})
	ops.AddEntity(r, "note", func(ctx context.Context, c *ops.Call, ids []string) (map[string]note, error) {
		rows, _ := c.Tx.Query(ctx, `SELECT uid::text, rev, sealed FROM notes WHERE owner = $1 AND uid = ANY($2::uuid[])`, c.Owner(), ids)
		return byID(pgx.CollectRows(rows, f.open))(func(n note) string { return n.ID })
	})
	ops.AddEntity(r, "label", func(ctx context.Context, c *ops.Call, ids []string) (map[string]label, error) {
		rows, _ := c.Tx.Query(ctx, `SELECT uid::text AS id, rev, name, uses::bigint FROM labels WHERE owner = $1 AND uid = ANY($2::uuid[])`, c.Owner(), ids)
		return byID(pgx.CollectRows(rows, pgx.RowToStructByPos[label]))(func(l label) string { return l.ID })
	})
	return r
}

func byID[T any](rows []T, err error) func(id func(T) string) (map[string]T, error) {
	return func(id func(T) string) (map[string]T, error) {
		out := map[string]T{}
		for _, r := range rows {
			out[id(r)] = r
		}
		return out, err
	}
}

func newFake(t *testing.T) *fake { t.Helper(); return newBrokenFake(t, "") }

func newBrokenFake(t *testing.T, broken string) *fake {
	t.Helper()
	_, pool := dbtest.Schema(t)
	if _, err := pool.Exec(context.Background(), schema); err != nil {
		t.Fatal(err)
	}
	box, err := seal.Load("")
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{broken: broken, clock: apptest.NewClock(time.Date(2026, 12, 27, 12, 0, 0, 0, hora.Madrid)), logs: &apptest.Log{}}
	f.env = &app.Env{Name: "fake", Title: "De mentira", DB: pool, Mux: http.NewServeMux(), Box: box,
		MCP: mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "test"}, nil), Log: slog.New(slog.NewTextHandler(f.logs, nil))}
	f.reg = newRegistry(f.env, f)
	f.reg.Mount()
	return f
}

// Con FALLO, la app lleva ese: así la llama TestContractCatches.
func TestContract(t *testing.T) {
	apptest.Contract(t, func(t *testing.T) (*app.Env, *ops.Registry) {
		f := newBrokenFake(t, os.Getenv("FALLO"))
		return f.env, f.reg
	})
}

// El contrato se da cuenta de cada uno de esos fallos. Como un test que falla no se puede
// comprobar desde dentro, cada uno va en otro proceso.
func TestContractCatches(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("sin TEST_DATABASE_URL")
	}
	for _, tc := range []struct{ broken, step, want string }{
		{othersRows, "ConsultasConLoDeOtra", "note.list cuenta lo de otra persona"},
		{othersRows, "ConsultasConLoDeOtra", "fake_lista cuenta lo de otra persona"},
		{othersSum, "ConsultasConLoDeOtra", "note.list cuenta lo de otra persona"},
		{blindExample, "ConsultasConLoDeOtra", "note.list no ve nada de lo que se ha creado"},
		{blindExample, "Paginas", "su Example tiene que encontrar lo que crea el de note.create"},
		{shownError, "BaseRota", "SQLSTATE"},
		{shownNoTool, "BaseRota", "SQLSTATE"},
		{inClear, "Repetir", "extra guarda «Café con leche» en claro"},
		{deletingWrite, "Cambios", "note.delete borra algo y es un Command"},
		{askWithoutRev, "BorrarConBoton", "fake_borrar, con otro rev"},
	} {
		t.Run(tc.broken+" en "+tc.step, func(t *testing.T) {
			t.Parallel()
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestContract$/^"+tc.step+"$")
			cmd.Env = append(os.Environ(), "FALLO="+tc.broken)
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "--- FAIL: TestContract/"+tc.step) || !strings.Contains(string(out), tc.want) {
				t.Errorf("no se da cuenta (%v): %.2000s", err, out)
			}
		})
	}
}
