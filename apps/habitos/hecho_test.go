package habitos

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	"homeserver/platform/fmtes"
	"homeserver/platform/seal"
)

func (e *testApp) hecho(user, body string, header ...string) int {
	e.t.Helper()
	req, _ := http.NewRequest("POST", e.url+"/api/avisos/hecho", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if user != "" {
		req.Header.Set("X-Auth-User", user)
		req.Header.Set("X-Auth-Role", "usuario")
	}
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if b, _ := io.ReadAll(resp.Body); resp.StatusCode == http.StatusOK && string(b) != "{}" {
		e.t.Errorf("contesta %s", b)
	}
	return resp.StatusCode
}

func TestHechoDesdeElAviso(t *testing.T) {
	e := newTestApp(t)
	ctx := context.Background()
	mk := func(in habitInput) habit {
		t.Helper()
		h, err := e.svc.createHabit(ctx, "ana", in)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	e.c.Set(at(8, 0))
	med := mk(habitInput{Name: "Meditar", Remind: "23:30"})
	agua := mk(habitInput{Name: "Beber agua", Kind: kindAmount, Target: 8, Unit: "vasos", Remind: "23:30"})
	e.svc.saveSettings(ctx, "ana", settingsData{Nudge: true, NudgeTime: "23:30"})
	e.c.Set(at(23, 40))
	if n, err := e.svc.remind(ctx); err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
	apptest.NoPlain(t, e.svc.store.db, "notices", "Meditar", "Beber agua")
	_, _, body := e.do("POST", "/api/avisos", "ana", nil)
	var list []notice
	json.Unmarshal([]byte(body), &list)
	if len(list) != 3 || list[0].Done == "" || list[1].Done == "" || list[2].Done != "" || !list[0].Can || !list[1].Can || !list[2].Can {
		t.Fatalf("%s", body)
	}
	refMed, refAgua := `{"ref":"`+list[0].Done+`"}`, `{"ref":"`+list[1].Done+`"}`

	for name, code := range map[string]int{
		"formulario": e.hecho("ana", refMed, "Content-Type", "application/x-www-form-urlencoded"),
		"otra web":   e.hecho("ana", refMed, "Sec-Fetch-Site", "cross-site"),
	} {
		if code != http.StatusForbidden {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code := e.hecho("", refMed); code != http.StatusUnauthorized {
		t.Errorf("sin nadie: %d", code)
	}
	if code := e.hecho("luis", refMed); code != http.StatusNotFound {
		t.Errorf("Luis marca lo de Ana: %d", code)
	}
	if m, _ := e.svc.store.marks(ctx, "ana"); len(m) != 0 {
		t.Fatalf("se ha marcado: %v", m)
	}

	// Pasada la medianoche cuenta en el día del aviso.
	hoy, manana := fmtes.ISODay(testNow()), fmtes.ISODay(testNow().Add(24*time.Hour))
	e.c.Set(at(23, 40).Add(40 * time.Minute))
	quiere := func(h habit, want float64) {
		t.Helper()
		m, err := e.svc.store.habitMarks(ctx, "ana", h.ID)
		if err != nil || m[hoy] != want || m[manana] != 0 {
			t.Fatalf("%s: %v %v, quiero %v", h.Name, m, err, want)
		}
	}
	for range 2 {
		if code := e.hecho("ana", refMed); code != http.StatusOK {
			t.Fatalf("%d", code)
		}
		quiere(med, 1)
	}
	e.svc.setAmount(ctx, "ana", agua, fmtes.Day(testNow()), 3, "web")
	e.hecho("ana", refAgua)
	quiere(agua, 8)
	e.svc.setAmount(ctx, "ana", agua, fmtes.Day(testNow()), 11, "web") // no baja a la meta
	if code := e.hecho("ana", refAgua); code != http.StatusOK {
		t.Fatalf("%d", code)
	}
	quiere(agua, 11)

	for _, bad := range []string{"", "x", "1", "1/ayer", "999999/" + hoy} {
		if code := e.hecho("ana", `{"ref":"`+bad+`"}`); code != http.StatusNotFound {
			t.Errorf("%q: %d", bad, code)
		}
	}
	e.svc.store.deleteHabit(ctx, "ana", med.ID)
	if code := e.hecho("ana", refMed); code != http.StatusNotFound {
		t.Errorf("borrado: %d", code)
	}
}

// Las cantidades se guardan con tres decimales: una meta con más también tiene que quedar hecha.
func TestHechoConDecimales(t *testing.T) {
	e := newTestApp(t)
	ctx := context.Background()
	in := habitInput{Name: "Correr", Kind: kindAmount, Target: 1.6094, Unit: "km"}
	h, err := e.svc.createHabit(ctx, "ana", in)
	if err != nil {
		t.Fatal(err)
	}
	vieja := h
	vieja.Target = in.Target // guardada antes de redondearla
	if err := e.svc.store.updateHabit(ctx, "ana", vieja); err != nil {
		t.Fatal(err)
	}
	dia := fmtes.Day(testNow())
	if code := e.hecho("ana", `{"ref":"`+doneRef(h.ID, dia)+`"}`); code != http.StatusOK {
		t.Fatalf("%d", code)
	}
	m, err := e.svc.store.habitMarks(ctx, "ana", h.ID)
	if err != nil || h.Target != 1.609 || !h.done(m, dia) || !vieja.done(m, dia) {
		t.Fatalf("meta %v, marcas %v %v", h.Target, m, err)
	}
	in.Target = 0.0004
	if _, err := checkHabit(in); err == nil {
		t.Error("una meta que se queda en cero")
	}
}

// Lo que hay al actualizar sale igual, y la versión anterior sigue pudiendo escribir.
func TestMigrarAvisos(t *testing.T) {
	ctx := context.Background()
	schema, pool := dbtest.Schema(t)
	box, _ := seal.Load("")
	old := fstest.MapFS{}
	all, _ := fs.Glob(migrations, "migrations/*.sql")
	for _, p := range all {
		if path.Base(p) < "002" {
			b, _ := fs.ReadFile(migrations, p)
			old[p] = &fstest.MapFile{Data: b}
		}
	}
	if err := db.Migrate(ctx, pool, schema, old, "migrations"); err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO notices (owner, created_at, sealed) VALUES ($1, $2, $3)`,
			"ana", testNow(), box.SealString(sealNotice, text)); err != nil {
			t.Fatal(err)
		}
	}
	write("de antes")
	if err := db.Migrate(ctx, pool, schema, migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	write("de la versión anterior")
	list, err := store{db: pool, box: box}.takeNotices(ctx, "ana", testNow())
	if err != nil || len(list) != 2 || list[0].Text != "de antes" || list[0].Done != "" || !list[1].Can {
		t.Fatalf("%+v %v", list, err)
	}
}
