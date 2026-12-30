package agenda

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/emersion/go-ical"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	sealpkg "homeserver/platform/seal"
)

func done(t *testing.T, svc *service, user, body string, header ...string) int {
	t.Helper()
	r := httptest.NewRequest("POST", "/api/avisos/hecho", strings.NewReader(body))
	r.Header.Set("X-Auth-User", user)
	r.Header.Set("X-Auth-Role", "usuario")
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	webMux(t, svc, newDAV(svc.store, svc.log)).ServeHTTP(rec, r)
	if rec.Code == http.StatusOK && rec.Body.String() != "{}" {
		t.Errorf("contesta %s", rec.Body)
	}
	return rec.Code
}

func TestDoneFromNotice(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	for _, u := range []string{"ana", "luis"} {
		if err := svc.store.ensureUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	now := at("2026-11-02 08:00")
	svc.now = func() time.Time { return now }
	due, end := at("2026-11-03 10:00"), at("2026-11-03 11:00")
	add := func(comp, title, repeat string) entry {
		in := eventInput{Title: &title, AllDay: ptr(false), Alarms: &[]int{0}}
		if comp == ical.CompToDo {
			in.Due = &due
		} else {
			in.Start, in.End = &due, &end
		}
		if repeat != "" {
			in.Repeat = &repeat
		}
		e, err := svc.create(ctx, "ana", "", comp, in)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	task := add(ical.CompToDo, "Llamar al taller", "")
	series := add(ical.CompToDo, "Regar", "FREQ=DAILY")
	add(ical.CompEvent, "Dentista", "")
	now = due
	svc.fireAlarms(ctx)
	svc.store.addNotice(ctx, "ana", "resumen", "Buenos días", "", now)
	apptest.NoPlain(t, svc.store.db.(*pgxpool.Pool), "notices", "Llamar", "taller", "Regar", "Dentista")

	list, err := svc.store.takeNotices(ctx, "ana", now)
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string]notice{}
	for _, n := range list {
		first, _, _ := strings.Cut(n.Text, "\n")
		refs[first] = n
	}
	ref := refs["Recordatorio: Llamar al taller"].Done
	if len(list) != 4 || ref == "" || len(ref) > 100 {
		t.Fatalf("%+v", list)
	}
	for text, n := range refs {
		if n.Can != (text != "Buenos días") || (n.Done != "") != (n.Done == ref) {
			t.Errorf("%s: %+v", text, n)
		}
	}
	b, _ := json.Marshal(refs["Buenos días"])
	if string(b) != `{"tipo":"resumen","texto":"Buenos días"}` {
		t.Errorf("a quien no toca le llega algo más: %s", b)
	}

	// Ni un formulario, ni otra web, ni otra persona.
	good := `{"ref":"` + ref + `"}`
	for name, code := range map[string]int{
		"formulario": done(t, svc, "ana", good, "Content-Type", "application/x-www-form-urlencoded"),
		"texto":      done(t, svc, "ana", good, "Content-Type", "text/plain"),
		"otra web":   done(t, svc, "ana", good, "Sec-Fetch-Site", "cross-site"),
		"otro sitio": done(t, svc, "ana", good, "Sec-Fetch-Site", "same-site"),
	} {
		if code != http.StatusForbidden {
			t.Errorf("%s: %d", name, code)
		}
	}
	if rec := ask(t, svc, "ana", "GET", "/api/avisos/hecho", nil); rec.Code == http.StatusOK {
		t.Error("vale un GET")
	}
	if code := done(t, svc, "", good); code != http.StatusUnauthorized {
		t.Errorf("sin nadie: %d", code)
	}
	if code := done(t, svc, "ana", "{"); code != http.StatusBadRequest {
		t.Errorf("mal escrito: %d", code)
	}
	if code := done(t, svc, "luis", good); code != http.StatusNotFound {
		t.Errorf("Luis da por hecho lo de Ana: %d", code)
	}
	isDone := func(e entry) bool {
		t.Helper()
		got, err := svc.entry(ctx, "ana", e.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Done
	}
	if isDone(task) {
		t.Fatal("se ha marcado")
	}
	for range 2 { // marca, no alterna
		if code := done(t, svc, "ana", good); code != http.StatusOK || !isDone(task) {
			t.Fatalf("%d, hecha %v", code, isDone(task))
		}
	}
	// La que se repite no se cierra, ni con una referencia de cuando no se repetía.
	for _, bad := range []string{"t" + itoa(int(series.ID)), "t999999", "", "7", "t", "tx"} {
		if code := done(t, svc, "ana", `{"ref":"`+bad+`"}`); code != http.StatusNotFound {
			t.Errorf("%q: %d", bad, code)
		}
	}
	if isDone(series) {
		t.Error("se ha cerrado la serie")
	}
	if _, err := svc.remove(ctx, "ana", task.ID); err != nil {
		t.Fatal(err)
	}
	if code := done(t, svc, "ana", good); code != http.StatusNotFound {
		t.Errorf("borrada: %d", code)
	}
}

// Lo que hay al actualizar sale igual, y la versión anterior sigue pudiendo escribir.
func TestDoneRefMigration(t *testing.T) {
	ctx := context.Background()
	schema, pool := dbtest.Schema(t)
	box, _ := sealpkg.Load("")
	old := fstest.MapFS{}
	all, _ := fs.Glob(migrations, "migrations/*.sql")
	for _, p := range all {
		if path.Base(p) < "005" {
			b, _ := fs.ReadFile(migrations, p)
			old[p] = &fstest.MapFile{Data: b}
		}
	}
	if err := db.MigrateSteps(ctx, pool, schema, old, "migrations", steps(box)); err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO notices (owner, kind, sealed, created_at) VALUES ($1, $2, $3, $4)`,
			"ana", "recordatorio", box.SealString(sealNotice, text), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := (store{pool, box}).ensureUser(ctx, "ana"); err != nil {
		t.Fatal(err)
	}
	write("de antes")
	if err := db.MigrateSteps(ctx, pool, schema, migrations, "migrations", steps(box)); err != nil {
		t.Fatal(err)
	}
	write("de la versión anterior")
	list, err := store{pool, box}.takeNotices(ctx, "ana", time.Now().Add(time.Second))
	if err != nil || len(list) != 2 || list[0].Text != "de antes" || list[0].Done != "" || !list[1].Can {
		t.Fatalf("%+v %v", list, err)
	}
}
