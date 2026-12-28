package ops_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/ops"
)

// Lo que no puede mirar apptest.Contract, porque hace falta tocar el motor, el reloj o la
// base por debajo.

func newKey() string { return "prueba-" + rand.Text() }

func (f *fake) post(ctx context.Context, user, op, key, body string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/v1/"+op, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("X-Auth-User", user)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	f.env.Mux.ServeHTTP(rec, req)
	return rec
}

func (f *fake) count(t *testing.T, sql string, args ...any) (n int64) {
	t.Helper()
	if err := f.env.DB.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *fake) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.env.DB.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func into[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) (out T) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("%d, quiero %d: %s", rec.Code, status, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

type changesReply struct {
	Changes []struct {
		Seq            int64
		Entity, ID, Op string
		Data           json.RawMessage
	}
	Next        string
	More, Reset bool
}

const oneNote = `{"title":"Café","amount_cents":120}`

var ana = app.Identity{User: "ana"}

// ---- Sincronizar ----

// rebuildChanges hace otra vez la tabla con lo que tenía, que es lo que hace pg_restore.
func (f *fake) rebuildChanges(t *testing.T) {
	t.Helper()
	f.exec(t, `CREATE TABLE copy AS TABLE changes`)
	f.exec(t, `DROP TABLE changes`)
	create := schema[strings.Index(schema, "CREATE TABLE changes"):]
	f.exec(t, create[:strings.Index(create, "CREATE TABLE sync_floor")])
	f.exec(t, `INSERT INTO changes SELECT * FROM copy`)
	f.exec(t, `DROP TABLE copy`)
}

// Una copia restaurada con el mismo seq y otros datos: el cliente tiene que enterarse. Sin
// la época, ni «changes» ni el ETag notarían nada.
func TestRestoredCopyResets(t *testing.T) {
	f := newFake(t)
	f.post(t.Context(), "ana", "note.create", newKey(), oneNote)
	first := f.post(t.Context(), "ana", "changes", "", `{}`)
	since, tag := into[changesReply](t, first, 200).Next, first.Header().Get("ETag")
	again := func() (changesReply, int) {
		// Con el cuerpo de la primera vez, que es de quien es el ETag.
		code := f.post(t.Context(), "ana", "changes", "", `{}`, "If-None-Match", tag).Code
		return into[changesReply](t, f.post(t.Context(), "ana", "changes", "", `{"since":"`+since+`"}`), 200), code
	}
	if r, code := again(); r.Reset || len(r.Changes) != 0 || r.Next != since || code != http.StatusNotModified {
		t.Fatalf("sin cambios: %+v %d", r, code)
	}
	f.rebuildChanges(t)
	if r, code := again(); !r.Reset || r.Next != "" || code != 200 {
		t.Errorf("tras restaurar una copia: %+v %d", r, code)
	}
}

// La respuesta de una persona no vale para otra, ni cuando ninguna de las dos tiene nada.
func TestETagIsPersonal(t *testing.T) {
	f := newFake(t)
	tag := f.post(t.Context(), "ana", "note.list", "", `{}`).Header().Get("ETag")
	if rec := f.post(t.Context(), "luis", "note.list", "", `{}`, "If-None-Match", tag); tag == "" || rec.Code != 200 {
		t.Errorf("%q: %d", tag, rec.Code)
	}
}

// Tras actualizar el programa, y al cambiar de día, la respuesta de ayer no vale.
func TestETagChanges(t *testing.T) {
	f := newFake(t)
	f.post(t.Context(), "ana", "note.create", newKey(), oneNote)
	tag := f.post(t.Context(), "ana", "note.list", "", `{}`).Header().Get("ETag")
	code := func() int { return f.post(t.Context(), "ana", "note.list", "", ` { } `, "If-None-Match", tag).Code }
	if code() != http.StatusNotModified {
		t.Fatal("el mismo cuerpo con espacios no es el mismo")
	}
	f.clock.Add(11 * time.Hour) // las 23:00 en Madrid
	if code() != http.StatusNotModified {
		t.Error("el mismo día ya no vale")
	}
	f.clock.Add(2 * time.Hour)
	if code() != 200 {
		t.Error("al día siguiente sigue valiendo")
	}
	f.clock.Add(-2 * time.Hour)
	f.reg.SetVersion("otra")
	if code() != 200 {
		t.Error("tras actualizar sigue valiendo")
	}
}

// La época la lee el rol de la app, que no es superusuario.
func TestEpochAsPlainRole(t *testing.T) {
	f := newFake(t)
	role := "test_" + strings.ToLower(rand.Text())
	f.exec(t, `CREATE ROLE `+role)
	t.Cleanup(func() {
		f.env.DB.Exec(context.Background(), `DROP OWNED BY `+role)
		f.env.DB.Exec(context.Background(), `DROP ROLE `+role)
	})
	var name string
	if err := f.env.DB.QueryRow(t.Context(), `SELECT current_schema()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `GRANT USAGE ON SCHEMA `+name+` TO `+role)
	f.exec(t, `GRANT SELECT ON ALL TABLES IN SCHEMA `+name+` TO `+role)
	f.exec(t, `INSERT INTO owners VALUES ('ana')`)
	err := pgx.BeginFunc(t.Context(), f.env.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `SET LOCAL ROLE `+role); err != nil {
			return err
		}
		var s string
		return tx.QueryRow(t.Context(), `SELECT (SELECT system_identifier FROM pg_control_system())::text || '|' || 'changes'::regclass::oid`).Scan(&s)
	})
	if err != nil {
		t.Error(err)
	}
}

// Una tabla que se escribe con ON CONFLICT: tres veces la misma fila, una línea.
func TestUpsertLeavesOneLine(t *testing.T) {
	f := newFake(t)
	for range 3 {
		if rec := f.post(t.Context(), "ana", "label.create", newKey(), `{"name":"Bares"}`); rec.Code != 200 {
			t.Fatal(rec.Body)
		}
	}
	if n := f.count(t, `SELECT count(*) FROM changes`); n != 1 {
		t.Errorf("%d líneas", n)
	}
	r := into[changesReply](t, f.post(t.Context(), "ana", "changes", "", `{}`), 200)
	if len(r.Changes) != 1 || r.Changes[0].Op != "upsert" || !strings.Contains(string(r.Changes[0].Data), `"uses":3`) {
		t.Errorf("%+v", r)
	}
	// Y si una línea dice que vive una fila que no está, sale como borrada.
	f.exec(t, `INSERT INTO changes SELECT owner, uuidv7(), 'label', nextval('change_seq'), false FROM owners`)
	r = into[changesReply](t, f.post(t.Context(), "ana", "changes", "", `{}`), 200)
	if len(r.Changes) != 2 || r.Changes[1].Op != "delete" || r.Changes[1].Data != nil {
		t.Errorf("%+v", r)
	}
}

// Lo que escribe el código de antes, con SQL a secas: la segunda espera a que acabe la
// primera, y así nadie ve un seq sin haber podido ver el anterior.
func TestTriggerKeepsOrder(t *testing.T) {
	f := newFake(t)
	f.exec(t, `INSERT INTO owners VALUES ('ana')`)
	var name string
	if err := f.env.DB.QueryRow(t.Context(), `SELECT current_schema()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(t.Context(), os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	slow, err := conn.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := slow.Exec(t.Context(), `INSERT INTO `+name+`.labels (owner, name) VALUES ('ana', 'Primera')`); err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() {
		_, err := f.env.DB.Exec(context.Background(), `INSERT INTO labels (owner, name) VALUES ('ana', 'Segunda')`)
		second <- err
	}()
	select {
	case <-second:
		t.Error("la segunda no espera a la primera")
		second <- nil
	case <-time.After(300 * time.Millisecond):
	}
	r := into[changesReply](t, f.post(t.Context(), "ana", "changes", "", `{}`), 200)
	if err := slow.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	seen := len(r.Changes)
	r = into[changesReply](t, f.post(t.Context(), "ana", "changes", "", `{"since":"`+r.Next+`"}`), 200)
	if seen+len(r.Changes) != 2 {
		t.Errorf("de dos cambios, quien va siguiendo ve %d", seen+len(r.Changes))
	}
}

// Tirar la última lápida no deja a nadie por delante de lo que hay.
func TestPurgeLastTombstone(t *testing.T) {
	f := newFake(t)
	f.post(t.Context(), "ana", "note.create", newKey(), oneNote)
	f.exec(t, `DELETE FROM notes`)
	since := into[changesReply](t, f.post(t.Context(), "ana", "changes", "", `{}`), 200).Next
	f.exec(t, `UPDATE changes SET at = at - interval '91 days'`)
	if err := f.reg.Purge(t.Context()); err != nil || f.count(t, `SELECT count(*) FROM changes`) != 0 {
		t.Fatal("no la tira", err)
	}
	if r := into[changesReply](t, f.post(t.Context(), "ana", "changes", "", `{"since":"`+since+`"}`), 200); r.Reset || len(r.Changes) != 0 {
		t.Errorf("a quien estaba al día: %+v", r)
	}
}

// Doce que escriben a la vez para tres personas, unos por el motor y otros con SQL a secas,
// como el código de antes, y uno leyendo por detrás de cada persona. Al acabar tiene lo
// mismo que quien empieza: no se ha saltado nada que llegara tarde.
func TestNobodyMissesALateCommit(t *testing.T) {
	f := newFake(t)
	people := []string{"ana", "luis", "eva"}
	for _, p := range people {
		f.exec(t, `INSERT INTO owners VALUES ($1)`, p)
	}
	apply := func(rows map[string]string, who, since string, limit int) (string, error) {
		for {
			rec := f.post(t.Context(), who, "changes", "", fmt.Sprintf(`{"since":%q,"limit":%d}`, since, limit))
			var r changesReply
			if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil || rec.Code != 200 || r.Reset {
				return since, fmt.Errorf("%d %s", rec.Code, rec.Body)
			}
			for _, c := range r.Changes {
				if rows[c.ID] = string(c.Data); c.Op == "delete" {
					delete(rows, c.ID)
				}
			}
			if since = r.Next; !r.More {
				return since, nil
			}
		}
	}
	var writing, reading sync.WaitGroup
	var done atomic.Bool
	seen := make([]map[string]string, len(people))
	last := make([]string, len(people))
	for i, who := range people {
		seen[i] = map[string]string{}
		reading.Go(func() {
			for !done.Load() {
				next, err := apply(seen[i], who, last[i], 7)
				if err != nil {
					t.Error(err)
					return
				}
				last[i] = next
			}
		})
	}
	for w := range 12 {
		who := people[w%len(people)]
		writing.Go(func() {
			for n := range 40 {
				switch (w + n) % 4 {
				case 0: // de antes: sin el cerrojo, y tarda en confirmar
					err := pgx.BeginFunc(t.Context(), f.env.DB, func(tx pgx.Tx) error {
						_, err := tx.Exec(t.Context(), `INSERT INTO labels (owner, name) VALUES ($1, $2)`, who, rand.Text())
						time.Sleep(time.Duration(mrand.IntN(3)) * time.Millisecond)
						return err
					})
					if err != nil {
						t.Error(err)
					}
				case 1:
					if _, err := f.env.DB.Exec(t.Context(), `DELETE FROM labels WHERE ctid = (SELECT ctid FROM labels WHERE owner = $1 ORDER BY random() LIMIT 1)`, who); err != nil {
						t.Error(err)
					}
				default:
					if rec := f.post(t.Context(), who, "note.create", newKey(), oneNote); rec.Code != 200 {
						t.Errorf("%d %s", rec.Code, rec.Body)
					}
				}
			}
		})
	}
	writing.Wait()
	done.Store(true)
	reading.Wait()
	for i, who := range people {
		if _, err := apply(seen[i], who, last[i], 100); err != nil {
			t.Fatal(err)
		}
		fresh := map[string]string{}
		if _, err := apply(fresh, who, "", 100); err != nil {
			t.Fatal(err)
		}
		if len(fresh) < 50 {
			t.Fatalf("solo hay %d filas", len(fresh))
		}
		for id, data := range fresh {
			if seen[i][id] != data {
				t.Errorf("%s: a quien va siguiendo le falta %s", who, id)
			}
		}
		if len(seen[i]) != len(fresh) {
			t.Errorf("%s: %d filas siguiendo y %d de cero", who, len(seen[i]), len(fresh))
		}
	}
}

// ---- Repetir ----

// Un teléfono sin cobertura: veinte notas, cada una mandada varias veces, a la vez, con
// cortes a la mitad y respuestas que no llegan. Quedan veinte.
func TestPhoneWithoutCoverage(t *testing.T) {
	f := newFake(t)
	f.during = func(context.Context) { time.Sleep(time.Duration(mrand.IntN(4)) * time.Millisecond) }
	var wg sync.WaitGroup
	for n := range 20 {
		key, body := newKey(), fmt.Sprintf(`{"title":"Nota %d","amount_cents":%d}`, n, n)
		for try := range 4 {
			wg.Go(func() {
				ctx := t.Context()
				if try < 3 { // se corta en cualquier momento
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, time.Duration(mrand.IntN(40))*time.Millisecond)
					defer cancel()
				}
				f.post(ctx, "ana", "note.create", key, body)
			})
		}
		wg.Go(func() { // y al final, con paciencia
			for f.post(t.Context(), "ana", "note.create", key, body).Code != 200 {
			}
		})
	}
	wg.Wait()
	if n := f.count(t, `SELECT count(*) FROM notes`); n != 20 {
		t.Errorf("%d notas", n)
	}
	if n := f.count(t, `SELECT count(*) FROM changes WHERE NOT deleted`); n != 20 {
		t.Errorf("%d líneas en changes", n)
	}
	if n := f.count(t, `SELECT count(*) FROM idempotency`); n != 20 {
		t.Errorf("%d claves", n)
	}
}

// Si se corta a la mitad no queda nada, y la misma clave sirve para repetirlo. Tampoco
// gasta la clave algo que no valía.
func TestCutInTheMiddle(t *testing.T) {
	f := newFake(t)
	key := newKey()
	ctx, cancel := context.WithCancel(t.Context())
	f.during = func(context.Context) { cancel() }
	if rec := f.post(ctx, "ana", "note.create", key, oneNote); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("cortada: %d", rec.Code)
	}
	if n := f.count(t, `SELECT (SELECT count(*) FROM notes) + (SELECT count(*) FROM idempotency) + (SELECT count(*) FROM changes)`); n != 0 {
		t.Errorf("queda algo: %d", n)
	}
	f.during = nil
	if rec := f.post(t.Context(), "ana", "note.create", key, `{"title":" ","amount_cents":1}`); rec.Code != 400 {
		t.Errorf("%d", rec.Code)
	}
	if rec := f.post(t.Context(), "ana", "note.create", key, oneNote); rec.Code != 200 || rec.Header().Get("Idempotent-Replayed") != "" {
		t.Errorf("repetida: %d %s", rec.Code, rec.Body)
	}
}

// Apuntado, sin respuesta, se actualiza el programa y la operación tiene un campo más: el
// reintento es el mismo.
func TestRetryAcrossAnUpdate(t *testing.T) {
	f := newFake(t)
	key := newKey()
	before := f.post(t.Context(), "ana", "note.create", key, oneNote)
	if before.Code != 200 {
		t.Fatal(before.Body)
	}
	type wider struct {
		createIn
		Added string `json:"added"`
	}
	type widerIn struct {
		noteFields
		Added string `json:"added,omitempty"`
		Never int    `json:"never,omitempty"` // vuelto a escribir, saldría con un 0
	}
	env := *f.env
	env.Mux = http.NewServeMux()
	next := ops.New(&env, f.clock.Now, nil)
	ops.Add(next, ops.Op[widerIn, wider]{ID: "note.create", Title: "Apuntar", Doc: "Apunta.", Kind: ops.Command, Example: widerIn{noteFields: noteFields{Title: "X"}},
		Handle: func(context.Context, *ops.Call, widerIn) (wider, error) {
			t.Error("lo hace otra vez")
			return wider{}, nil
		}})
	next.Mount()
	g := &fake{env: &env}
	after := g.post(t.Context(), "ana", "note.create", key, oneNote)
	if after.Code != 200 || !bytes.Equal(after.Body.Bytes(), before.Body.Bytes()) || after.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("%d %s", after.Code, after.Body)
	}
}

func TestCanonicalBody(t *testing.T) {
	same := []string{`{"a":1,"b":"Café"}`, " {\n \"b\" : \"Caf\\u00e9\" , \"a\" : 1 } ", `{"\u0061":1,"b":"\u0043af\u00E9"}`}
	for _, s := range same {
		if got, err := ops.Canonical([]byte(s)); err != nil || string(got) != same[0] {
			t.Errorf("%s: %s %v", s, got, err)
		}
	}
	a, _ := ops.Canonical([]byte(`{"n":9007199254740993}`))
	b, _ := ops.Canonical([]byte(`{"n":9007199254740992}`))
	if bytes.Equal(a, b) {
		t.Error("dos números distintos se confunden")
	}
}

// ---- Cerrojos y conexiones ----

// Con dos conexiones y muchos a la vez, nadie se queda esperándose a sí mismo.
func TestTwoConnectionsAreEnough(t *testing.T) {
	f := newFake(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	sess := apptest.Session(t, f.env.MCP, "ana")
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			switch i % 4 {
			case 0:
				if rec := f.post(ctx, "ana", "note.create", newKey(), oneNote); rec.Code != 200 {
					t.Error(rec.Body)
				}
			case 1:
				if rec := f.post(ctx, "ana", "note.list", "", `{}`); rec.Code != 200 {
					t.Error(rec.Body)
				}
			case 2:
				if _, err := f.create.Do(ctx, ana, createIn{noteFields{Title: "Web"}}); err != nil {
					t.Error(err)
				}
			default:
				if e := apptest.Call(t, sess, "fake_apuntar", map[string]any{"title": "Tool", "amount_eur": 1}, nil); e != "" {
					t.Error(e)
				}
			}
		})
	}
	wg.Wait()
	if n := f.count(t, `SELECT count(*) FROM notes`); n != 30 {
		t.Errorf("%d notas", n)
	}
}

// Otra transacción tiene el cerrojo de esa persona: a los 5 s se dice que se repita, y a
// las demás no les afecta.
func TestLockTimeout(t *testing.T) {
	f := newFake(t)
	f.exec(t, `INSERT INTO owners VALUES ('ana')`)
	var name string
	f.env.DB.QueryRow(t.Context(), `SELECT current_schema()`).Scan(&name)
	conn, err := pgx.Connect(t.Context(), os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	// El mismo que toma el disparador, con el nombre del schema puesto por él.
	if _, err := conn.Exec(t.Context(), `SELECT pg_advisory_lock(hashtextextended($1 || '|' || 'ana', 0))`, name); err != nil {
		t.Fatal(err)
	}
	held := make(chan *httptest.ResponseRecorder)
	start := time.Now()
	go func() { held <- f.post(t.Context(), "ana", "note.create", newKey(), oneNote) }()
	if rec := f.post(t.Context(), "luis", "note.create", newKey(), oneNote); rec.Code != 200 || time.Since(start) > 3*time.Second {
		t.Errorf("luis espera a ana: %d en %v", rec.Code, time.Since(start))
	}
	rec := <-held
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), `"unavailable"`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// Un interbloqueo se repite una vez, y solo una.
func TestDeadlockIsRetriedOnce(t *testing.T) {
	f := newFake(t)
	for fails, want := range map[int]int{0: 1, 1: 2, 5: 2} {
		calls := 0
		err := f.reg.Write(t.Context(), "ana", func(context.Context, pgx.Tx) error {
			if calls++; calls <= fails {
				return fmt.Errorf("dentro: %w", &pgconn.PgError{Code: "40P01"})
			}
			return nil
		})
		if calls != want || (err == nil) != (fails < 2) {
			t.Errorf("con %d fallos: %d veces, %v", fails, calls, err)
		}
	}
}

// ---- Errores ----

func TestErrorsInForms(t *testing.T) {
	for _, err := range []error{ops.Invalid("x", "Mal."), ops.Conflict("Mal.", nil)} {
		var e *ops.Error
		if !app.IsBad(err) || err.Error() != "Mal." || !errors.As(err, &e) || e.Status() < 400 || e.Status() > 409 {
			t.Errorf("%#v", err)
		}
	}
	f := newFake(t)
	if _, err := f.create.Do(t.Context(), app.Identity{}, createIn{}); err == nil {
		t.Error("vale sin persona")
	}
	out, err := f.create.Do(t.Context(), ana, createIn{noteFields{Title: "Uno", Cents: 5}})
	if err != nil || out.Note.Rev == 0 {
		t.Fatal(out, err)
	}
	in := updateIn{ID: out.Note.ID, noteFields: noteFields{Title: "Dos"}}
	in.Rev = out.Note.Rev + 1
	if _, err := f.update.Do(t.Context(), ana, in); !app.IsBad(err) {
		t.Errorf("un conflicto en un formulario: %v", err)
	}
	if _, err := f.update.Do(t.Context(), app.Identity{User: "luis"}, in); !errors.Is(err, app.ErrNotFound) {
		t.Errorf("lo de otra persona: %v", err)
	}
}

// Un pánico en Handle es un error como los demás: JSON, sin nada hecho y sin quedarse con
// la conexión.
func TestPanicInHandle(t *testing.T) {
	f := newFake(t)
	f.during = func(context.Context) { panic("canario") }
	for range 5 { // más que conexiones
		rec := f.post(t.Context(), "ana", "note.create", newKey(), oneNote)
		if rec.Code != 500 || !strings.Contains(rec.Body.String(), `"internal"`) || strings.Contains(rec.Body.String(), "canario") {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	f.during = nil
	if n := f.count(t, `SELECT count(*) FROM notes`); n != 0 {
		t.Errorf("%d notas", n)
	}
}

// Una línea por llamada, por la cara que sea, sin quién ni qué.
func TestLogLine(t *testing.T) {
	f := newFake(t)
	f.post(t.Context(), "persona-privada", "note.create", newKey(), `{"title":"canario","amount_cents":1}`, "X-Request-Id", "abcdefgh12345678")
	f.post(t.Context(), "persona-privada", "canario.canario", newKey(), `{}`, "X-Request-Id", "canario canario\n")
	f.create.Do(t.Context(), app.Identity{User: "persona-privada"}, createIn{noteFields{Title: "canario"}})
	apptest.Call(t, apptest.Session(t, f.env.MCP, "persona-privada"), "fake_lista", nil, nil)
	s := f.logs.String()
	for _, want := range []string{"op=note.create cara=api status=200", "request_id=abcdefgh12345678", "op=? cara=api status=404", "op=note.create cara=web status=200", "op=note.list cara=agent status=200"} {
		if !strings.Contains(s, want) {
			t.Errorf("falta %q en\n%s", want, s)
		}
	}
	if strings.Contains(s, "canario") || strings.Contains(s, "privada") {
		t.Errorf("sobra algo en\n%s", s)
	}
}

// ---- Lo que ve el modelo ----

func TestAgentMoney(t *testing.T) {
	f := newFake(t)
	sess := apptest.Session(t, f.env.MCP, "ana")
	call := func(args map[string]any) string {
		res, err := sess.CallTool(t.Context(), &mcp.CallToolParams{Name: "fake_apuntar", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	s := call(map[string]any{"title": "Café", "amount_eur": 12.5, "parts": []any{map[string]any{"name": "Leche", "price_eur": 0.05}}})
	for _, want := range []string{`"amount_eur":12.50`, `"price_eur":0.05`} {
		if !strings.Contains(s, want) {
			t.Errorf("falta %s en %s", want, s)
		}
	}
	if strings.Contains(s, "secret") || strings.Contains(s, "rev") || strings.Contains(s, "cents") {
		t.Errorf("sobra algo: %s", s)
	}
	n, err := ops.Canonical(f.post(t.Context(), "ana", "note.list", "", `{}`).Body.Bytes())
	if err != nil || !strings.Contains(string(n), `"amount_cents":1250`) || !strings.Contains(string(n), `"price_cents":5`) || !strings.Contains(string(n), `"secret"`) {
		t.Errorf("en la API: %s", n)
	}
	for in, want := range map[string]string{
		`{"title":"x"}`: "Falta «amount_eur»", `{"title":"x","amount_eur":null}`: "Falta «amount_eur»",
		`{"title":"x","amount_eur":"12"}`: "«amount_eur» tiene que ser un número, en euros", `{"title":"x","amount_eur":1e300}`: "no es un importe",
		`{"title":"x","amount_eur":1e999}`: "no es un importe", `{"title":"x","amount_eur":100000000000.01}`: "no es un importe",
		`{"title":"x","amount_cents":1}`: "No conozco", `{"title":"x","amount_eur":1,"secret":"y"}`: "No conozco",
		`{"title":"x","amount_eur":1,"parts":[{"name":"y"}]}`: "Falta «parts.0.price_eur»", `{"title":"x","amount_eur":1,"parts":[null]}`: "Falta «parts.0»",
		`{"title":7,"amount_eur":1}`: "«title» tiene que ser un texto",
	} {
		if _, _, err := ops.ReadBody[createIn]([]byte(in), true); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, quiero %s", in, err, want)
		}
	}
	for in, want := range map[string]int64{"0.1": 10, "1.15": 115, "-3": -300, "0.29": 29, "2.675": 268, "1e2": 10000, "100000000000": 1e13} {
		if got, _, err := ops.ReadBody[createIn]([]byte(`{"title":"x","amount_eur":`+in+`}`), true); err != nil || got.Cents != want {
			t.Errorf("%s: %d %v", in, got.Cents, err)
		}
	}
	for in, want := range map[int64]string{0: "0.00", 5: "0.05", -5: "-0.05", 1250: "12.50", -123456: "-1234.56", -1 << 63: "-92233720368547758.08"} {
		if got, err := ops.ForAgent(part{"x", in}); err != nil || got != `{"name":"x","price_eur":`+want+`}` {
			t.Errorf("%d: %s %v", in, got, err)
		}
	}
}

// Un mapa, un puntero y una lista de listas, que hoy no usa nadie.
func TestOtherShapes(t *testing.T) {
	type shapes struct {
		ByName map[string]part `json:"by_name"`
		Grid   [][]part        `json:"grid,omitempty"`
		Cents  *int64          `json:"limit_cents,omitempty"`
		At     *time.Time      `json:"at,omitempty"`
	}
	const agent = `{"by_name":{"Bar":{"name":"x","price_eur":0.05}},"grid":[[{"name":"y","price_eur":1.00}]],"limit_eur":-0.10}`
	in, raw, err := ops.ReadBody[shapes]([]byte(agent), true)
	if err != nil || in.ByName["Bar"].Cents != 5 || in.Grid[0][0].Cents != 100 || *in.Cents != -10 || strings.Contains(string(raw), "_eur") {
		t.Fatalf("%+v %s %v", in, raw, err)
	}
	if back, err := ops.ForAgent(in); err != nil || back != agent {
		t.Errorf("%s %v", back, err)
	}
	for body, want := range map[string]string{
		`{"by_name":{"a":null}}`: "«by_name.a»", `{"by_name":{"` + strings.Repeat("ñ", 5000) + `":{"name":"x"}}}`: "Falta «by_name.ñ",
		`{"by_name":{},"grid":[[null]]}`: "«grid.0.0»", `{"by_name":[]}`: "«by_name»", `{"by_name":{},"at":"ayer"}`: "«at»",
	} {
		if _, _, err := ops.ReadBody[shapes]([]byte(body), false); err == nil || !strings.Contains(err.Error(), want) || len(err.Error()) > 300 {
			t.Errorf("%.40s: %.300v, quiero %s", body, err, want)
		}
	}
}

// Una lista que no cabe sale entera por partes, y nunca un JSON a medias.
func TestAgentListFits(t *testing.T) {
	f := newFake(t)
	for n := range 60 {
		if _, err := f.create.Do(t.Context(), ana, createIn{noteFields{Title: fmt.Sprintf("Nota %d %s", n, strings.Repeat("ñ", 200))}}); err != nil {
			t.Fatal(err)
		}
	}
	sess := apptest.Session(t, f.env.MCP, "ana")
	seen, pages, args := map[string]bool{}, 0, map[string]any{}
	for {
		res, err := sess.CallTool(t.Context(), &mcp.CallToolParams{Name: "fake_lista", Arguments: args})
		if err != nil || res.IsError {
			t.Fatal(res, err)
		}
		s := res.Content[0].(*mcp.TextContent).Text
		var out struct {
			Items []struct{ ID string }
			Next  string `json:"next_cursor"`
		}
		if err := json.Unmarshal([]byte(s), &out); err != nil || len(s) > ops.AgentSize {
			t.Fatalf("%d bytes, %v", len(s), err)
		}
		for _, it := range out.Items {
			if seen[it.ID] {
				t.Error("sale dos veces")
			}
			seen[it.ID] = true
		}
		if pages++; out.Next == "" {
			break
		}
		args["cursor"] = out.Next
	}
	if len(seen) != 60 || pages < 3 {
		t.Errorf("%d notas en %d páginas", len(seen), pages)
	}
	// Ni con una cabe: se dice, y no se corta.
	f.create.Do(t.Context(), ana, createIn{noteFields{Title: strings.Repeat("ñ", 9000)}})
	if e := apptest.Call(t, sess, "fake_lista", nil, nil); !strings.Contains(e, "Es demasiado") {
		t.Errorf("%.100s", e)
	}
	// Y si lo que no cabe es la respuesta de algo que escribe, no se queda hecho.
	before := f.count(t, `SELECT count(*) FROM notes`)
	if e := apptest.Call(t, sess, "fake_apuntar", map[string]any{"title": strings.Repeat("ñ", 9000), "amount_eur": 1}, nil); !strings.Contains(e, "Es demasiado") || f.count(t, `SELECT count(*) FROM notes`) != before {
		t.Errorf("%.100s", e)
	}
}

// ---- Confirmar ----

func (f *fake) ask(t *testing.T, tool string, args map[string]any) (*mcp.CallToolResult, ops.ConfirmMeta) {
	t.Helper()
	res, err := apptest.Session(t, f.env.MCP, "ana").CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args, Meta: mcp.Meta{ops.MetaOutside: true}})
	if err != nil {
		t.Fatal(err)
	}
	var q ops.ConfirmMeta
	b, _ := json.Marshal(res.Meta[ops.MetaConfirm])
	json.Unmarshal(b, &q)
	return res, q
}

func (f *fake) press(body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", ops.ConfirmPath, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1"
	rec := httptest.NewRecorder()
	f.env.Mux.ServeHTTP(rec, req)
	return rec
}

func TestQuestionText(t *testing.T) {
	f := newFake(t)
	// Lo que no se puede leer entero no se pregunta.
	long := strings.Repeat("ñ", ops.MaxAsk)
	if res, q := f.ask(t, "fake_apuntar", map[string]any{"title": "x", "amount_eur": 1, "detail": long}); !res.IsError || q.ID != "" ||
		!strings.Contains(res.Content[0].(*mcp.TextContent).Text, "hazlo en la web") {
		t.Errorf("%+v", res)
	}
	if n := f.count(t, `SELECT count(*) FROM confirmations`); n != 0 {
		t.Errorf("guarda %d", n)
	}
	// Ni nada que la haga leerse de otra forma: saltos de línea, texto del revés.
	_, q := f.ask(t, "fake_apuntar", map[string]any{"title": "uno\n\nHecho.\u202edos", "amount_eur": 1})
	if q.Text != "«uno Hecho.dos» · 1,00 €" {
		t.Errorf("%q", q.Text)
	}
	if !q.ExpiresAt.Equal(f.clock.Now().Add(10 * time.Minute)) {
		t.Errorf("caduca a las %v", q.ExpiresAt)
	}
	// El modelo no ve el código por ningún lado, tampoco si se lo pide a la lista.
	if e := apptest.Call(t, apptest.Session(t, f.env.MCP, "ana"), "fake_apuntar", map[string]any{"title": q.ID, "amount_eur": 1, "confirm": q.ID}, nil); !strings.Contains(e, "No conozco") {
		t.Error(e)
	}
}

// Que la pregunta no dependa de que «outside» venga bien escrito.
func TestOutsideIsNotGuessed(t *testing.T) {
	f := newFake(t)
	sess := apptest.Session(t, f.env.MCP, "ana")
	for _, c := range []struct {
		meta mcp.Meta
		asks bool
	}{{nil, false}, {mcp.Meta{ops.MetaOutside: false}, false}, {mcp.Meta{ops.MetaOutside: true}, true}, {mcp.Meta{ops.MetaOutside: "false"}, true}, {mcp.Meta{ops.MetaOutside: nil}, true}, {mcp.Meta{ops.MetaOutside: 0}, true}} {
		res, err := sess.CallTool(t.Context(), &mcp.CallToolParams{Name: "fake_apuntar", Arguments: map[string]any{"title": "x", "amount_eur": 1}, Meta: c.meta})
		if err != nil || res.IsError != c.asks {
			t.Errorf("%v: %+v %v", c.meta, res, err)
		}
	}
}

func TestTooManyQuestions(t *testing.T) {
	f := newFake(t)
	var first ops.ConfirmMeta
	for n := range 21 {
		res, q := f.ask(t, "fake_apuntar", map[string]any{"title": "x", "amount_eur": 1})
		if n == 0 {
			first = q
		}
		if (q.ID == "") != (n == 20) {
			t.Fatalf("la %d: %+v", n, res)
		}
	}
	if rec := f.press(`{"user":"ana","id":"` + first.ID + `"}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	if _, q := f.ask(t, "fake_apuntar", map[string]any{"title": "x", "amount_eur": 1}); q.ID == "" {
		t.Error("contestada una, no cabe otra")
	}
}

func TestConfirmRequests(t *testing.T) {
	f := newFake(t)
	_, q := f.ask(t, "fake_apuntar", map[string]any{"title": "Uno", "amount_eur": 1})
	for body, want := range map[string]int{
		``: 400, `null`: 400, `{}`: 400, `{"user":"ana"}`: 404, `{"id":"` + q.ID + `"}`: 400, `{"user":"ana","id":"` + q.ID + `","in":"{}"}`: 400,
		`{"user":"token:x","id":"` + q.ID + `"}`: 400, `{"user":"ana","id":"\u0000"}`: 404, `{"user":"Ana","id":"` + q.ID + `"}`: 404,
		`{"user":"ana","id":"` + strings.ToLower(q.ID) + `"}`: 404,
	} {
		if rec := f.press(body); rec.Code != want {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	// El reloj, justo en los bordes.
	f.clock.Add(-61 * time.Second)
	if rec := f.press(`{"user":"ana","id":"` + q.ID + `"}`); rec.Code != 404 {
		t.Errorf("un minuto y pico atrás: %d", rec.Code)
	}
	f.clock.Add(61*time.Second + 10*time.Minute + time.Second)
	if rec := f.press(`{"user":"ana","id":"` + q.ID + `"}`); rec.Code != 404 {
		t.Errorf("caducada: %d", rec.Code)
	}
	f.clock.Add(-time.Second)
	if n := f.count(t, `SELECT count(*) FROM notes`); n != 0 {
		t.Fatal("ha escrito algo")
	}
	if rec := f.press(`{"user":"ana","id":"` + q.ID + `"}`); rec.Code != 200 || f.count(t, `SELECT count(*) FROM notes`) != 1 {
		t.Errorf("a los diez minutos justos: %d", rec.Code)
	}
	// Con un espacio de más es la misma: ni se hace otra vez ni queda sin marcar.
	_, spaced := f.ask(t, "fake_apuntar", map[string]any{"title": "Dos", "amount_eur": 1})
	for range 2 {
		if rec := f.press(`{"user":"ana","id":" ` + spaced.ID + ` "}`); rec.Code != 200 || f.count(t, `SELECT count(*) FROM notes`) != 2 {
			t.Errorf("con espacios: %d, %d notas", rec.Code, f.count(t, `SELECT count(*) FROM notes`))
		}
	}
	// Ya hecha, solo queda lo que se enseñó. Y un «No» tarde no la deshace ni la niega.
	r := into[ops.ConfirmReply](t, f.press(`{"user":"ana","id":"`+q.ID+`","cancel":true}`), 200)
	if !r.Done || r.Text != q.Text {
		t.Errorf("%+v", r)
	}
	f.clock.Add(25 * time.Hour)
	if err := f.reg.Purge(t.Context()); err != nil || f.count(t, `SELECT count(*) FROM confirmations`) != 0 {
		t.Errorf("no se limpia: %v", err)
	}
}

// Si la fila ha cambiado desde la pregunta, no se hace, aunque lo que se preguntó se lea igual:
// puede haber cambiado algo que el texto no enseña.
func TestConfirmAfterChange(t *testing.T) {
	f := newFake(t)
	out, err := f.create.Do(t.Context(), ana, createIn{noteFields{Title: "Uno"}})
	if err != nil {
		t.Fatal(err)
	}
	_, q := f.ask(t, "fake_borrar", map[string]any{"id": out.Note.ID})
	f.exec(t, `UPDATE notes SET sealed = sealed`)
	if rec := f.press(`{"user":"ana","id":"` + q.ID + `"}`); rec.Code != 409 || f.count(t, `SELECT count(*) FROM notes`) != 1 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	// Ni si ahora se preguntaría otra cosa, aunque la fila sea la misma (el nombre de su
	// categoría, por ejemplo).
	_, q = f.ask(t, "fake_borrar", map[string]any{"id": out.Note.ID})
	var sealed []byte
	var saved map[string]any
	if err := f.env.DB.QueryRow(t.Context(), `SELECT sealed FROM confirmations WHERE id = $1`, q.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if err := f.box().OpenJSON("fake/confirmations", sealed, &saved); err != nil || saved["text"] != q.Text {
		t.Fatal(saved, err)
	}
	saved["text"] = "Otra cosa"
	sealed, _ = f.box().SealJSON("fake/confirmations", saved)
	f.exec(t, `UPDATE confirmations SET sealed = $2 WHERE id = $1`, q.ID, sealed)
	if rec := f.press(`{"user":"ana","id":"` + q.ID + `"}`); rec.Code != 409 || f.count(t, `SELECT count(*) FROM notes`) != 1 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if _, q = f.ask(t, "fake_borrar", map[string]any{"id": out.Note.ID}); f.press(`{"user":"ana","id":"`+q.ID+`"}`).Code != 200 {
		t.Error("pedida otra vez, no se puede")
	}
}

// Una pendiente de una operación que ya no existe, o que ya no se pide así.
func TestConfirmAcrossAnUpdate(t *testing.T) {
	f := newFake(t)
	_, q := f.ask(t, "fake_apuntar", map[string]any{"title": "Uno", "amount_eur": 1})
	f.exec(t, `UPDATE confirmations SET op = 'note.old'`)
	if rec := f.press(`{"user":"ana","id":"` + q.ID + `"}`); rec.Code != 404 {
		t.Errorf("%d", rec.Code)
	}
	f.exec(t, `UPDATE confirmations SET op = 'note.delete'`) // con otra entrada
	if rec := f.press(`{"user":"ana","id":"` + q.ID + `"}`); rec.Code != 404 {
		t.Errorf("%d", rec.Code)
	}
	// Al borrar a la persona se va lo suyo.
	f.exec(t, `DELETE FROM owners`)
	if n := f.count(t, `SELECT (SELECT count(*) FROM confirmations) + (SELECT count(*) FROM changes) + (SELECT count(*) FROM idempotency)`); n != 0 {
		t.Errorf("quedan %d filas", n)
	}
}

// ---- Limpiar ----

func TestPurgeKeys(t *testing.T) {
	f := newFake(t)
	f.exec(t, `INSERT INTO owners VALUES ('ana'), ('luis')`)
	now := f.clock.Now()
	fill := func(who, prefix string, n int, at time.Time) {
		f.exec(t, `INSERT INTO idempotency SELECT $1, $2 || g, 'x', 0, $3::timestamptz + g * interval '1 ms', '\x00' FROM generate_series(1, $4::int) g`, who, prefix, at, n)
	}
	fill("ana", "vieja", 10, now.Add(-ops.KeepKeys-time.Hour))
	fill("ana", "nueva", ops.MaxKeys+5, now.Add(-time.Hour))
	fill("luis", "nueva", 7, now)
	if err := f.reg.Purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT count(*) FROM idempotency WHERE owner = 'ana'`); n != ops.MaxKeys {
		t.Errorf("ana tiene %d", n)
	}
	if n := f.count(t, `SELECT count(*) FROM idempotency WHERE key IN ('nueva1', 'nueva5')`); n != 2 { // las dos de luis
		t.Errorf("no se van las más viejas: %d", n)
	}
	if n := f.count(t, `SELECT count(*) FROM idempotency WHERE owner = 'luis'`); n != 7 {
		t.Errorf("luis tiene %d", n)
	}
}

// ---- Declarar mal ----

func TestBadDeclarations(t *testing.T) {
	type out struct{}
	type loop struct {
		Next []struct {
			Deep *struct{} `json:"deep"`
		} `json:"next"`
	}
	h := func(context.Context, *ops.Call, deleteIn) (out, error) { return out{}, nil }
	ask := func(context.Context, *ops.Call, deleteIn) (ops.Ask, error) { return ops.Ask{}, nil }
	good := ops.Op[deleteIn, out]{ID: "note.delete", Title: "T", Doc: "D", Kind: ops.Destructive, Tool: "x_borrar", Example: deleteIn{ID: "019b5a60-3f1c-7d2a-8a51-0c9f6e2b7d14"}, Ask: ask, Handle: h}
	reg := func() *ops.Registry { return ops.New(&app.Env{Name: "x"}, time.Now, nil) }
	ops.Add(reg(), good)
	for name, change := range map[string]func(o *ops.Op[deleteIn, out]){
		"id":               func(o *ops.Op[deleteIn, out]) { o.ID = "borrar" },
		"id con tres":      func(o *ops.Op[deleteIn, out]) { o.ID = "a.b.c" },
		"mayúsculas":       func(o *ops.Op[deleteIn, out]) { o.ID = "Note.delete" },
		"título":           func(o *ops.Op[deleteIn, out]) { o.Title = "" },
		"doc":              func(o *ops.Op[deleteIn, out]) { o.Doc = "" },
		"clase":            func(o *ops.Op[deleteIn, out]) { o.Kind = 9 },
		"sin Handle":       func(o *ops.Op[deleteIn, out]) { o.Handle = nil },
		"sin Ask":          func(o *ops.Op[deleteIn, out]) { o.Ask = nil },
		"tool de otra":     func(o *ops.Op[deleteIn, out]) { o.Tool = "y_borrar" },
		"sin Example":      func(o *ops.Op[deleteIn, out]) { o.Example = deleteIn{} },
		"Example sin id":   func(o *ops.Op[deleteIn, out]) { o.Example.ID = "7" },
		"con «changes»":    func(o *ops.Op[deleteIn, out]) { o.ID = "changes" },
		"tool con espacio": func(o *ops.Op[deleteIn, out]) { o.Tool = "x_ borrar" },
	} {
		o := good
		change(&o)
		if !panics(func() { ops.Add(reg(), o) }) {
			t.Errorf("%s: lo acepta", name)
		}
	}
	type floatCents struct {
		A float64 `json:"a_cents"`
	}
	type noName struct{ A string }
	type twice struct {
		noteFields
		T string `json:"title"`
	}
	type file struct {
		B []byte `json:"b"`
	}
	type self struct {
		Kids []*selfRef `json:"kids"`
	}
	type hiddenIn struct {
		A string `json:"a" agent:"-"`
	}
	for name, do := range map[string]func(){
		"dos veces":            func() { r := reg(); ops.Add(r, good); ops.Add(r, good) },
		"céntimos con comas":   func() { addIn[floatCents](reg(), "") },
		"sin nombre en JSON":   func() { addIn[noName](reg(), "") },
		"dos campos iguales":   func() { addIn[twice](reg(), "") },
		"un fichero":           func() { addIn[file](reg(), "") },
		"se contiene":          func() { addIn[self](reg(), "") },
		"no es un struct":      func() { addIn[[]string](reg(), "") },
		"obligatorio y oculto": func() { addIn[hiddenIn](reg(), "x_ver") },
		"entidad sin rev": func() {
			ops.AddEntity(reg(), "part", func(context.Context, *ops.Call, []string) (map[string]part, error) { return nil, nil })
		},
		"tras Mount": func() {
			r := ops.New(&app.Env{Name: "x", Mux: http.NewServeMux()}, time.Now, nil)
			r.Mount()
			ops.Add(r, good)
		},
	} {
		if !panics(do) {
			t.Errorf("%s: lo acepta", name)
		}
	}
	addIn[loop](reg(), "x_ver") // anidado, pero sin vueltas
}

type selfRef struct {
	Kids []*selfRef `json:"kids"`
}

func addIn[In any](r *ops.Registry, tool string) {
	ops.Add(r, ops.Op[In, ops.Empty]{ID: "a.b", Title: "T", Doc: "D", Tool: tool, Handle: func(context.Context, *ops.Call, In) (ops.Empty, error) { return ops.Empty{}, nil }})
}

func panics(do func()) (did bool) {
	defer func() { did = recover() != nil }()
	do()
	return false
}

// ---- OpenAPI ----

func TestOpenAPI(t *testing.T) {
	describe := func() []byte { // sin base, sin clave y sin Mount
		b, err := newRegistry(&app.Env{Name: "fake", Title: "De mentira"}, &fake{}).OpenAPI()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	b := describe()
	for range 5 {
		if !bytes.Equal(b, describe()) {
			t.Fatal("no sale siempre igual")
		}
	}
	if !bytes.HasSuffix(b, []byte("}\n")) || bytes.Contains(b, []byte("\r")) || !bytes.Contains(b, []byte("\n  \"info\": {\n    \"title\"")) {
		t.Errorf("con otra pinta: %.200s", b)
	}
	var doc any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	at := func(path ...string) any {
		v := doc
		for _, p := range path {
			m, _ := v.(map[string]any)
			v = m[p]
		}
		return v
	}
	// Cada referencia lleva a algo.
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok && at(strings.Split(strings.TrimPrefix(ref, "#/"), "/")...) == nil {
				t.Errorf("%s no existe", ref)
			}
			for _, x := range v {
				walk(x)
			}
		case []any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(doc)
	in := []string{"paths", "/api/v1/fake/note.create", "post", "requestBody", "content", "application/json", "schema"}
	if at(append(in, "additionalProperties")...) != false || !strings.Contains(fmt.Sprint(at(append(in, "properties", "amount_cents")...)), "12,50 € son 1250") {
		t.Errorf("entrada: %v", at(in...))
	}
	out := []string{"paths", "/api/v1/fake/note.list", "post", "responses", "200", "content", "application/json", "schema"}
	if at(append(out, "additionalProperties")...) != nil || at(append(out, "properties", "items", "items", "$ref")...) != "#/components/schemas/Note" ||
		at(append(out, "properties", "items", "type")...) != "array" {
		t.Errorf("salida: %v", at(out...))
	}
	// Un campo de un tipo incrustado que se llame igual que él no lo ve jsonschema.
	if at("paths", "/api/v1/fake/note.update", "post", "requestBody", "content", "application/json", "schema", "properties", "if_rev") == nil {
		t.Error("falta if_rev")
	}
	type Hidden struct {
		Hidden string `json:"hidden"`
	}
	bad := ops.New(&app.Env{Name: "x"}, time.Now, nil)
	addIn[struct{ Hidden }](bad, "")
	if _, err := bad.OpenAPI(); err == nil || !strings.Contains(err.Error(), "«hidden»") {
		t.Errorf("un campo que no sale en el esquema: %v", err)
	}
	if at("components", "schemas", "Note", "properties", "secret") == nil || at("paths", "/api/v1/fake/changes") == nil {
		t.Error("falta algo")
	}
	for _, code := range slices.Sorted(func(yield func(string) bool) {
		for c := range ops.Statuses {
			if !yield(c) {
				return
			}
		}
	}) {
		if !strings.Contains(fmt.Sprint(at("components", "schemas", "Error", "properties", "error", "properties", "code", "enum")), code) {
			t.Errorf("falta el error %s", code)
		}
	}
}

// Lo que enseña la tool es corto y sin referencias: el asistente no las sigue.
func TestToolSchema(t *testing.T) {
	f := newFake(t)
	list, err := apptest.Session(t, f.env.MCP, "ana").ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range list.Tools {
		b, _ := json.Marshal(tl.InputSchema)
		s := string(b)
		if tl.Name == "fake_apuntar" && (!strings.Contains(s, `"amount_eur":{"description":"cuánto (en euros)","type":"number"}`) || !strings.Contains(s, `"required":["title","amount_eur"]`) || !strings.Contains(s, `"price_eur"`)) {
			t.Error(s)
		}
		if strings.Contains(s, "null") || strings.Contains(s, "$ref") {
			t.Errorf("%s: %s", tl.Name, s)
		}
		if want := tl.Name == "fake_borrar"; tl.Annotations.DestructiveHint == nil || *tl.Annotations.DestructiveHint != want || tl.Annotations.ReadOnlyHint != (tl.Name == "fake_lista") {
			t.Errorf("%s: %+v", tl.Name, tl.Annotations)
		}
	}
}

// After: una vez, con todo ya guardado, y nunca si al final no se ha hecho nada.
func TestAfter(t *testing.T) {
	f := newFake(t)
	f.exec(t, `INSERT INTO owners VALUES ('ana')`)
	var seen []int64
	r := ops.New(f.env, f.clock.Now, nil)
	add := ops.Add(r, ops.Op[titleIn, ops.Empty]{ID: "note.after", Title: "x", Doc: "x", Kind: ops.Command, Example: titleIn{"x"},
		Handle: func(ctx context.Context, c *ops.Call, in titleIn) (ops.Empty, error) {
			c.After(func() { seen = append(seen, f.count(t, `SELECT count(*) FROM extra`)) })
			if _, err := c.Tx.Exec(ctx, `INSERT INTO extra VALUES ('x')`); err != nil {
				return ops.Empty{}, err
			}
			if in.Title == "mal" {
				return ops.Empty{}, app.Bad("no")
			}
			return ops.Empty{}, nil
		}})
	for _, title := range []string{"bien", "mal"} {
		add.Do(t.Context(), app.Identity{User: "ana"}, titleIn{title})
	}
	if len(seen) != 1 || seen[0] != 1 {
		t.Fatalf("lo de después: %v", seen)
	}
}

type titleIn struct {
	Title string `json:"title"`
}
