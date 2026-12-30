package leer

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

// Lo guardado antes de 003 sigue igual, con su uid, y lo que escribe el programa anterior
// encima también se apunta.
func TestSyncMigration(t *testing.T) {
	ctx := t.Context()
	schema, pool := dbtest.Schema(t)
	before := fstest.MapFS{}
	all, _ := fs.Glob(migrations, "migrations/*.sql")
	for _, p := range all {
		if b, _ := fs.ReadFile(migrations, p); !strings.Contains(p, "/003") {
			before[p] = &fstest.MapFile{Data: b}
		}
	}
	if err := db.Migrate(ctx, pool, schema, before, "migrations"); err != nil {
		t.Fatal(err)
	}
	box, err := seal.Load("")
	if err != nil {
		t.Fatal(err)
	}
	st := store{db: pool, box: box}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Las sentencias del programa anterior, tal cual.
	insert := func(owner, title string) {
		t.Helper()
		m := meta{URL: "https://medio.example/" + title, Title: title}
		sealed, _ := box.SealJSON(sealMeta, m)
		exec(`INSERT INTO articles (owner, url_token, tokens, sealed, created_at, fetched_at) VALUES ($1, $2, $3, $4, $5, $6)`,
			owner, st.urlToken(m.URL), st.tokens(m, nil), sealed, testNow(), nil)
	}
	text, _ := box.SealJSON(sealBody, []block{{Kind: "p", Text: "Un párrafo."}})
	insert("ana", "Uno")
	insert("ana", "Dos")
	insert("luis", "Tres")
	exec(`UPDATE articles SET state = 'ok', body = $1, fetched_at = $2, read = true, read_at = $2 WHERE id = 1`, text, testNow().Add(time.Hour))
	const old = `SELECT string_agg(concat_ws('|', id, owner, url_token, read, favorite, archived, state, attempts, created_at, fetched_at, read_at, tokens, sealed, body), E'\n' ORDER BY id) FROM articles`
	var was, is string
	if err := pool.QueryRow(ctx, old).Scan(&was); err != nil {
		t.Fatal(err)
	}

	if err := db.Migrate(ctx, pool, schema, migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, old).Scan(&is); err != nil || is != was {
		t.Fatalf("ha cambiado lo que había (%v):\n%s\n%s", err, was, is)
	}
	// noted son las líneas de changes que van con una fila, y las de filas borradas.
	noted := func() (live, dead int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE NOT c.deleted AND c.seq = a.rev AND c.owner = a.owner), count(*) FILTER (WHERE c.deleted AND a.id IS NULL)
			FROM changes c LEFT JOIN articles a ON a.uid = c.entity_id WHERE c.entity = 'item'`).Scan(&live, &dead); err != nil {
			t.Fatal(err)
		}
		return live, dead
	}
	if live, dead := noted(); live != 3 || dead != 0 {
		t.Fatalf("apuntados: %d y %d", live, dead)
	}

	a, err := st.get(ctx, "ana", 1)
	if err != nil || a.Title != "Uno" || a.UID == "" || a.Rev == 0 {
		t.Fatalf("el de antes: %+v %v", a, err)
	}
	insert("ana", "Cuatro")
	exec(`UPDATE articles SET read = false, read_at = NULL WHERE owner = 'ana' AND id = 1`)
	exec(`DELETE FROM articles WHERE owner = 'ana' AND id = 2`)
	if live, dead := noted(); live != 3 || dead != 1 {
		t.Fatalf("después del programa anterior: %d y %d", live, dead)
	}
	if b, err := st.getUID(ctx, "ana", a.UID); err != nil || b.Rev <= a.Rev || b.Read {
		t.Fatalf("cambiado: %+v %v", b, err)
	}
}
