package avisos

import (
	"context"
	"strings"
	"testing"
	"time"

	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

// Entregar es todo o nada: lo que no llega a salir sigue pendiente.
func TestTake(t *testing.T) {
	ctx := context.Background()
	_, pool := dbtest.Schema(t)
	box, _ := seal.Load("")
	run := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	run(`CREATE TABLE notices (id bigserial PRIMARY KEY, owner text, kind text, sealed bytea, created_at timestamptz, delivered_at timestamptz)`)
	now := time.Date(2026, 11, 9, 9, 0, 0, 0, time.UTC)
	add := func(owner, text string, ago time.Duration) {
		t.Helper()
		run(`INSERT INTO notices (owner, kind, sealed, created_at) VALUES ($1, 'k', $2, $3)`, owner, box.SealString("uso", text), now.Add(-ago))
	}
	c := Caja{DB: pool, Box: box, Use: "uso", Fresh: 24 * time.Hour, Cols: `kind, 'ref'`}
	take := func(want string) {
		t.Helper()
		list, err := c.Take(ctx, "ana", now)
		var got []string
		for _, a := range list {
			got = append(got, a.Text)
		}
		if err != nil || strings.Join(got, "|") != want {
			t.Fatalf("%q %v, quería %q", got, err, want)
		}
	}
	add("ana", "segundo", time.Minute)
	add("ana", "primero", time.Hour)
	add("ana", "de ayer", 25*time.Hour)
	add("ana", "de hace una semana", 8*24*time.Hour)
	add("luis", "de luis", 0)

	// La pasarela ya no espera, o falla cualquiera de los pasos: no consta como entregado.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Take(gone, "ana", now); err == nil {
		t.Fatal("entrega a quien ya no está")
	}
	run(`CREATE FUNCTION falla() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'falla'; END $$`)
	for _, op := range []string{"UPDATE", "DELETE"} {
		run(`CREATE TRIGGER falla BEFORE ` + op + ` ON notices EXECUTE FUNCTION falla()`)
		if list, err := c.Take(ctx, "ana", now); err == nil || list != nil {
			t.Fatalf("falla el %s y entrega %+v", op, list)
		}
		run(`DROP TRIGGER falla ON notices`)
	}
	take("primero|segundo")
	take("")
	var n int
	if pool.QueryRow(ctx, `SELECT count(*) FROM notices WHERE created_at < $1`, now.Add(-7*24*time.Hour)).Scan(&n); n != 0 {
		t.Error("no borra lo viejo")
	}

	// Uno que no se descifra no se lleva por delante a los demás, ni se calla.
	run(`INSERT INTO notices (owner, kind, sealed, created_at) VALUES ('ana', 'k', 'roto', $1)`, now)
	add("ana", "bueno", 0)
	take("bueno")
	if _, err := c.Take(ctx, "ana", now); err == nil {
		t.Error("no dice que hay uno que no se lee")
	}
}
