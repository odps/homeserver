package compra

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	"homeserver/platform/seal"
)

type obj = map[string]any

const noID = "019b0000-0000-7000-8000-00000000abcd"

// op llama a una operación y exige ese estado. out puede ser nil.
func (e *testApp) op(user, op string, in any, want int, out any, header ...string) string {
	e.t.Helper()
	code, _, body := apptest.API(e.t, e.url, user, op, in, header...)
	if code != want {
		e.t.Fatalf("%s: %d, y no %d: %s", op, code, want, body)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(body), out); err != nil {
			e.t.Fatal(err)
		}
	}
	return body
}

func (e *testApp) list(user string) getOut {
	e.t.Helper()
	var out getOut
	e.op(user, "list.get", obj{}, 200, &out)
	return out
}

// add añade y da los ids, por orden.
func (e *testApp) add(user, text string) (ids []string) {
	e.t.Helper()
	var out addItemOut
	e.op(user, "item.add", obj{"text": text}, 200, &out)
	for _, a := range out.Added {
		ids = append(ids, a.Item.ID)
	}
	return ids
}

func dtoNames(list []itemDTO) string {
	var out []string
	for _, it := range list {
		s := it.Name
		if it.Qty != "" {
			s += " [" + it.Qty + "]"
		}
		if it.Done {
			s += " ✓"
		}
		out = append(out, s)
	}
	return strings.Join(out, " | ")
}

func (e *testApp) wantList(user, want string) {
	e.t.Helper()
	if got := dtoNames(e.list(user).Items); got != want {
		e.t.Fatalf("la lista de %s: %q, y no %q", user, got, want)
	}
}

func TestOpsAdd(t *testing.T) {
	e := newTestApp(t)
	e.op("", "item.add", obj{"text": "leche"}, 401, nil)
	var out addItemOut
	e.op("ana", "item.add", obj{"text": "Leche, 2 kg de patatas y pan (de pueblo)"}, 200, &out)
	if a := out.Added; len(a) != 3 || a[1].Item.Name != "patatas" || a[1].Item.Qty != "2 kg" || a[1].Item.Section != "fruta" || a[1].Result != "added" ||
		a[2].Item.Note != "de pueblo" || a[0].Item.By != "" || a[0].Item.Rev == 0 || len(a[0].Item.ID) != 36 {
		t.Fatalf("añadir: %+v", out)
	}
	potatoes := out.Added[1].Item
	// «done»: lo apuntado y tachado sin cobertura queda tachado, también lo que ya estaba.
	e.op("ana", "item.add", obj{"text": "patatas 500 g, leche, huevos", "done": true}, 200, &out)
	if a := out.Added; len(a) != 3 || a[0].Result != "merged" || a[1].Result != "already" || a[2].Result != "added" ||
		a[0].Item.ID != potatoes.ID || a[0].Item.Qty != "2,5 kg" || !a[0].Item.Done || !a[1].Item.Done || !a[2].Item.Done || a[0].Item.Rev <= potatoes.Rev {
		t.Fatalf("añadir tachado: %+v", out)
	}
	e.wantList("ana", "Leche ✓ | patatas [2,5 kg] ✓ | pan | huevos ✓")
	// Con «name» no se parte, y la misma cosa dos veces son dos resultados.
	if e.op("ana", "item.add", obj{"name": "sal y pimienta"}, 200, &out); len(out.Added) != 1 || out.Added[0].Item.Name != "sal y pimienta" {
		t.Fatalf("tal cual: %+v", out)
	}
	if e.op("ana", "item.add", obj{"text": "arroz, 2 kg de arroz"}, 200, &out); len(out.Added) != 2 || out.Added[0].Item != out.Added[1].Item {
		t.Fatalf("dos veces: %+v", out)
	}

	// Lo que no cabe se rechaza: en la app nadie ve que se ha cortado.
	before := dtoNames(e.list("ana").Items)
	many := make([]string, maxParts+1)
	for i := range many {
		many[i] = fmt.Sprintf("cosa %c%c", 'a'+i/26, 'a'+i%26)
	}
	for _, in := range []obj{{}, {"text": " , y "}, {"text": "7"}, {"name": "¿?"}, {"text": "leche", "name": "leche"},
		{"text": "leche, 2 kg"}, {"text": "leche, un kilo"}, {"name": strings.Repeat("a", maxName+1)}, {"text": "sal, " + strings.Repeat("a", maxName+1)},
		{"text": "sal: " + strings.Repeat("a", maxQty+1)}, {"text": "sal (" + strings.Repeat("a", maxNote+1) + ")"},
		{"text": "leche " + strings.Repeat("a", maxAddText)}, {"text": strings.Join(many, "\n")}} {
		e.op("ana", "item.add", in, 400, nil)
	}
	e.wantList("ana", before)
	e.add("ana", strings.Join(many[1:], ", ")) // 50 justas, sí
	e.add("eva", strings.Repeat("a", maxName)+": "+strings.Repeat("b", maxQty))
	e.op("eva", "item.delete", obj{"id": e.list("eva").Items[0].ID}, 200, nil)

	list := make([]parsed, maxItems)
	for i := range list {
		list[i] = parsed{Name: fmt.Sprint("cosa ", i)}
	}
	if _, err := e.svc.store.add(t.Context(), "eva", list, sourceWeb, e.clk.Now()); err != nil {
		t.Fatal(err)
	}
	if body := e.op("eva", "item.add", obj{"text": "otra"}, 400, nil); !strings.Contains(body, "La lista está llena") {
		t.Errorf("llena: %s", body)
	}
	if all := e.list("eva"); len(all.Items) != maxItems {
		t.Errorf("la lista no va entera: %d", len(all.Items))
	}
}

// Lo que ya estaba con otra cantidad u otra nota se queda como estaba, y lo que se pierde se dice.
func TestOpsAddLost(t *testing.T) {
	e := newTestApp(t)
	e.add("ana", "leche 1 l, pan (de pueblo), sal")
	for _, c := range []struct{ text, want string }{
		{"3 cajas de leche", "already 3 cajas/"},
		{"pan (integral)", "already /integral"},
		{"2 panes (integral)", "merged /integral"},
		{"pan (De Pueblo), 2 l de leche, sal", "already merged already"},
		{"arroz 2 kg, 3 bolsas de arroz", "added already 3 bolsas/"},
	} {
		var out addItemOut
		e.op("ana", "item.add", obj{"text": c.text}, 200, &out)
		var got []string
		for _, a := range out.Added {
			s := a.Result
			if a.Lost != nil {
				s += " " + a.Lost.Qty + "/" + a.Lost.Note
			}
			got = append(got, s)
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%q: %q, y no %q", c.text, s, c.want)
		}
	}
	e.wantList("ana", "leche [3 l] | pan [2] | sal | arroz [2 kg]")
}

// Repetir una petición con su clave, porque se perdió la respuesta, no la hace otra vez.
func TestOpsRepeat(t *testing.T) {
	e := newTestApp(t)
	key := []string{"Idempotency-Key", "prueba-0123456789"}
	first := e.op("ana", "item.add", obj{"text": "2 kg de patatas"}, 200, nil, key...)
	if again := e.op("ana", "item.add", obj{"text": "2 kg de patatas"}, 200, nil, key...); again != first {
		t.Fatalf("repetida: %s y %s", first, again)
	}
	e.op("ana", "item.add", obj{"text": "3 kg de patatas"}, 422, nil, key...)
	e.wantList("ana", "patatas [2 kg]")
	e.op("luis", "item.add", obj{"text": "pan"}, 200, nil, key...)
	e.wantList("luis", "pan")
}

func TestOpsMark(t *testing.T) {
	e := newTestApp(t)
	ids := e.add("ana", "leche, pan, huevos")
	// Lo que ha quitado otro, y lo que no es un id, se ignoran.
	e.op("ana", "item.delete", obj{"id": ids[2]}, 200, nil)
	ask := obj{"ids": append(slices.Clone(ids), noID, "no es un id", "\x00", ""), "done": true}
	e.op("ana", "item.mark", ask, 200, nil)
	e.wantList("ana", "leche ✓ | pan ✓")
	rev := e.list("ana").Items[0].Rev
	e.op("ana", "item.mark", ask, 200, nil)
	if got := e.list("ana").Items[0].Rev; got != rev {
		t.Error("tachar lo tachado cuenta como un cambio")
	}
	e.op("ana", "item.mark", obj{"ids": ids[:1], "done": false}, 200, nil)
	e.op("ana", "item.mark", obj{"ids": []string{}, "done": false}, 200, nil)
	e.wantList("ana", "leche | pan ✓")
	many := slices.Repeat([]string{noID}, maxIDs+1)
	e.op("ana", "item.mark", obj{"ids": many[1:], "done": true}, 200, nil)
	e.op("ana", "item.mark", obj{"ids": many, "done": true}, 400, nil)
	e.op("ana", "list.finish", obj{"ids": many, "day": "2026-11-03"}, 400, nil)
}

func TestOpsUpdateAndDelete(t *testing.T) {
	e := newTestApp(t)
	id := e.add("ana", "lejia")[0]
	edit := obj{"id": id, "name": "Lejía", "qty": "2 KG", "note": "con detergente", "section": "higiene"}
	var out updateItemOut
	e.op("ana", "item.update", edit, 200, &out)
	if it := out.Item; it.ID != id || it.Name != "Lejía" || it.Qty != "2 kg" || it.Note != "con detergente" || it.Section != "higiene" {
		t.Fatalf("cambiar: %+v", it)
	}
	if l := e.list("ana").Items; len(l) != 1 || l[0] != out.Item {
		t.Fatalf("la lista: %+v, y se contestó %+v", l, out.Item)
	}
	// Sin if_rev gana lo último; con él, no se pisa.
	old := obj{"id": id, "name": "x", "section": "otros", "if_rev": out.Item.Rev - 1}
	e.op("ana", "item.update", old, 409, nil)
	e.op("ana", "item.delete", obj{"id": id, "if_rev": out.Item.Rev - 1}, 409, nil)
	for _, bad := range []obj{{"name": " "}, {"name": "¿?"}, {"section": "ninguna"}, {"section": ""}} {
		in := obj{"id": id, "name": "Lejía", "section": "otros"}
		for k, v := range bad {
			in[k] = v
		}
		e.op("ana", "item.update", in, 400, nil)
	}
	for _, s := range []string{"\x00", "a\x00b", "\u202eoduter", strings.Repeat("👨‍👩‍👧", 900)} {
		if code, _, body := apptest.API(t, e.url, "ana", "item.update", obj{"id": id, "name": "x" + s, "qty": s, "note": s, "section": "otros"}); code >= 500 {
			t.Errorf("con %.20q: %d %s", s, code, body)
		}
		if code, _, body := apptest.API(t, e.url, "luis", "item.add", obj{"text": s}); code >= 500 {
			t.Errorf("añadir %.20q: %d %s", s, code, body)
		}
	}
	e.op("ana", "item.update", edit, 200, nil)
	e.op("ana", "item.delete", obj{"id": id}, 200, nil)
	e.op("ana", "item.delete", obj{"id": id}, 404, nil)
	e.op("ana", "item.update", edit, 404, nil)
	e.wantList("ana", "")
	// La sección que eligió vale para la próxima vez, como en la web.
	e.add("ana", "lejías")
	if it := e.list("ana").Items[0]; it.Section != "higiene" {
		t.Errorf("no recuerda la sección: %+v", it)
	}
}

func TestOpsFinish(t *testing.T) {
	e := newTestApp(t)
	history := func() map[string]histEntry {
		list, err := e.svc.store.history(t.Context(), "ana")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]histEntry{}
		for _, h := range list {
			out[h.Name] = h
		}
		return out
	}
	finish := func(ids []string, day string, want int) {
		t.Helper()
		var out finishListOut
		if e.op("ana", "list.finish", obj{"ids": ids, "day": day}, 200, &out); out.Count != want {
			t.Fatalf("terminar: %d, y no %d", out.Count, want)
		}
	}
	// Exactamente esas: el pan no llegó a tacharse aquí y se va; los huevos los ha tachado
	// otra pantalla mientras tanto y se quedan.
	ids := e.add("ana", "leche, pan, huevos, sal")
	e.op("ana", "item.mark", obj{"ids": []string{ids[0], ids[2]}, "done": true}, 200, nil)
	finish([]string{ids[0], ids[1], ids[1], noID, "x"}, "2026-10-27", 2)
	e.wantList("ana", "huevos ✓ | sal")
	finish([]string{ids[0], ids[1]}, "2026-10-27", 0)
	finish([]string{}, "2026-10-27", 0)
	if h := history(); len(h) != 2 || !h["leche"].Last.Equal(apptest.Day("2026-10-27")) || h["leche"].Times != 1 {
		t.Fatalf("historial: %+v", h)
	}
	// Una compra que llega tarde, de antes de la última, ni retrocede ni resta.
	finish(e.add("ana", "leche"), "2026-11-03", 1)
	finish(e.add("ana", "leche"), "2026-10-20", 1)
	if h := history()["leche"]; !h.Last.Equal(apptest.Day("2026-11-03")) || h.Times != 2 || h.AvgDays != 7 || h.Intervals != 1 {
		t.Fatalf("tras una de antes: %+v", h)
	}
	// Un reloj que va mal se acerca al límite.
	finish(e.add("ana", "aceite"), "2031-01-01", 1)
	finish(e.add("ana", "arroz"), "1970-01-01", 1)
	if h := history(); !h["aceite"].Last.Equal(apptest.Day("2026-11-03")) || !h["arroz"].Last.Equal(apptest.Day("2026-10-04")) {
		t.Fatalf("fuera de sitio: %+v", h)
	}
	for _, day := range []string{"", "ayer", "2026-13-01"} {
		e.op("ana", "list.finish", obj{"ids": ids, "day": day}, 400, nil)
	}
	e.wantList("ana", "huevos ✓ | sal")
	// A las 23:30 UTC, en Madrid ya es mañana.
	e.clk.Set(time.Date(2026, 11, 9, 23, 30, 0, 0, time.UTC))
	finish(e.add("ana", "queso"), "2026-11-10", 1)
	if h := history()["queso"]; !h.Last.Equal(apptest.Day("2026-11-10")) {
		t.Fatalf("de noche: %+v", h)
	}
}

// Lo de otra persona no se ve ni se toca, por ningún lado.
func TestOpsForeign(t *testing.T) {
	e := newTestApp(t)
	ids := e.add("ana", "leche, pan")
	e.op("ana", "item.mark", obj{"ids": ids[:1], "done": true}, 200, nil)
	before := e.op("ana", "list.get", obj{}, 200, nil)
	missing := e.op("luis", "item.delete", obj{"id": noID}, 404, nil)
	theirs := e.op("luis", "item.delete", obj{"id": ids[0]}, 404, nil)
	if cut := func(s string) string { return s[:strings.Index(s, "request_id")] }; cut(missing) != cut(theirs) {
		t.Errorf("lo ajeno no se dice igual que lo que no existe: %s %s", missing, theirs)
	}
	e.op("luis", "item.update", obj{"id": ids[0], "name": "x", "section": "otros"}, 404, nil)
	e.op("luis", "item.mark", obj{"ids": ids, "done": true}, 200, nil)
	if body := e.op("luis", "list.finish", obj{"ids": ids, "day": "2026-11-03"}, 200, nil); body != `{"count":0}` {
		t.Errorf("luis termina lo de ana: %s", body)
	}
	if after := e.op("ana", "list.get", obj{}, 200, nil); after != before {
		t.Errorf("luis ha tocado lo de ana: %s", after)
	}
	if body := e.op("luis", "changes", obj{}, 200, nil) + dtoNames(e.list("luis").Items); strings.Contains(body, "leche") || !strings.Contains(body, `"changes":[]`) {
		t.Errorf("luis ve lo de ana: %s", body)
	}
}

// La huella de list.get cambia con todo lo que sale en ella, también con lo que no pasa por
// changes: el orden de las secciones y las sugerencias.
func TestOpsETag(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	ask := func(tag string) (int, string) {
		code, h, _ := apptest.API(t, e.url, "ana", "list.get", obj{}, "If-None-Match", tag)
		return code, h.Get("ETag")
	}
	_, tag := ask("")
	id := e.add("ana", "leche")[0]
	for i, change := range []func(){
		func() {},
		func() { e.op("ana", "item.mark", obj{"ids": []string{id}, "done": true}, 200, nil) },
		func() { e.svc.store.setOrder(ctx, "ana", []string{"mascotas"}) },
		func() { buy(t, e.svc, "ana", "pan"); e.clk.Add(days(3)); buy(t, e.svc, "ana", "pan") },
		func() { e.clk.Add(days(3)) },
	} {
		change()
		code, now := ask(tag)
		if code != 200 || now == tag {
			t.Fatalf("cambio %d: %d con la misma huella", i, code)
		}
		if code, _ = ask(now); code != 304 {
			t.Fatalf("cambio %d, sin cambiar nada más: %d", i, code)
		}
		tag = now
	}
}

// Escriba quien escriba, sale en changes una vez y como está ahora.
func TestOpsChanges(t *testing.T) {
	e := newTestApp(t)
	type page struct {
		Changes []struct {
			Seq            int64
			Entity, ID, Op string
			Data           *itemDTO
		}
		Next string
	}
	var next string
	changed := func() string {
		t.Helper()
		var p page
		in := obj{}
		if next != "" {
			in["since"] = next
		}
		e.op("ana", "changes", in, 200, &p)
		next = p.Next
		var out []string
		for _, c := range p.Changes {
			s := c.Entity + " " + c.Op
			if c.Data != nil {
				s += " " + dtoNames([]itemDTO{*c.Data})
				if c.Data.Rev != c.Seq || c.Data.ID != c.ID {
					t.Errorf("el rev o el id no cuadran: %+v %+v", c, c.Data)
				}
			}
			out = append(out, s)
		}
		return strings.Join(out, ", ")
	}
	want := func(what string) {
		t.Helper()
		if got := changed(); got != what {
			t.Fatalf("changes: %q, y no %q", got, what)
		}
	}
	e.add("ana", "leche")
	want("item upsert leche")
	want("")
	list, _ := e.svc.store.items(t.Context(), "ana")
	apptest.Do(t, "POST", e.url+"/marcar", "ana", map[string][]string{"id": {fmt.Sprint(list[0].ID)}, "hecho": {"1"}})
	want("item upsert leche ✓")
	apptest.Call(t, apptest.Session(t, e.env.MCP, "ana"), "compra_anadir", obj{"texto": "pan"}, nil)
	want("item upsert pan")
	apptest.Do(t, "POST", e.url+"/terminar", "ana", map[string][]string{})
	want("item delete")
	e.svc.store.clear(t.Context(), "ana")
	want("item delete")
}

// Todo lo que escribe toma antes que nada el cerrojo del motor: el de los disparadores, que
// llega con la fila ya cogida, puede acabar en dos que se esperan una a la otra.
func TestOneLock(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	var list []item
	st, now := e.svc.store, e.clk.Now()
	for name, write := range map[string]func() error{
		"añadir":   func() error { _, err := e.svc.addText(ctx, "ana", "leche x2, sal", sourceWeb); return err },
		"tachar":   func() error { return st.setDone(ctx, "ana", list[0].ID, true) },
		"cambiar":  func() error { return st.update(ctx, "ana", list[0].ID, "Leche", "", "", "despensa", now) },
		"quitar":   func() error { return st.remove(ctx, "ana", list[1].ID) },
		"terminar": func() error { _, err := st.finish(ctx, "ana", now); return err },
		"vaciar":   func() error { _, err := st.clear(ctx, "ana"); return err },
		"ordenar":  func() error { return st.setOrder(ctx, "ana", nil) },
		"operación": func() error {
			if code, _, body := apptest.API(t, e.url, "ana", "item.add", obj{"text": "pan"}); code != 200 {
				return errors.New(body)
			}
			return nil
		},
		"limpieza": func() error {
			st.setPref(ctx, "ana", "tinte", "higiene", now.AddDate(-3, 0, 0))
			_, _, err := st.purge(ctx, now)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			st.clear(ctx, "ana")
			e.svc.addText(ctx, "ana", "leche, pan", sourceWeb)
			list, _ = st.items(ctx, "ana")
			done := make(chan error, 1)
			var waiting, rows int
			err := e.svc.reg.Write(ctx, "ana", func(_ context.Context, tx pgx.Tx) error {
				go func() { done <- write() }()
				for waiting == 0 { // con el plazo del test
					if err := tx.QueryRow(ctx, `SELECT count(DISTINCT w.pid), count(r.relation) FROM pg_locks h
						JOIN pg_locks w ON w.locktype = 'advisory' AND NOT w.granted AND (w.classid, w.objid, w.objsubid) = (h.classid, h.objid, h.objsubid)
						LEFT JOIN pg_locks r ON r.pid = w.pid AND r.mode = 'RowExclusiveLock'
							AND r.relation IN ('items'::regclass, 'history'::regclass, 'settings'::regclass, 'section_prefs'::regclass)
						WHERE h.locktype = 'advisory' AND h.granted AND h.pid = pg_backend_pid()`).Scan(&waiting, &rows); err != nil {
						return err
					}
					select {
					case err := <-done:
						done <- err
						return fmt.Errorf("ha escrito sin esperar: %v", err)
					default:
					}
				}
				return nil
			})
			if err != nil || rows != 0 {
				t.Fatalf("filas cogidas antes del cerrojo: %d, %v", rows, err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOpsPrivacy(t *testing.T) {
	e := newTestApp(t)
	ids := e.add("ana", "Yogur griego, 2 kg de patatas (para cocer)")
	e.op("ana", "item.update", obj{"id": ids[0], "name": "Yogur griego", "qty": "4 uds", "note": "natural", "section": "despensa"}, 200, nil)
	e.op("ana", "item.delete", obj{"id": ids[0]}, 200, nil)
	e.add("ana", "tomates")
	words := []string{"yogur", "Yogur", "griego", "patata", "cocer", "natural", "despensa", "tomate", "2 kg"}
	for _, table := range []string{"items", "changes", "idempotency"} {
		apptest.NoPlain(t, e.env.DB, table, words...)
	}
	e.op("ana", "item.add", obj{"text": "tomates " + strings.Repeat("a", maxAddText)}, 400, nil)
	for _, w := range words {
		if strings.Contains(e.logs.String(), w) {
			t.Errorf("en el log sale %q", w)
		}
	}
	// El motor tira lo caducado, con su tarea.
	e.clk.Add(days(40))
	e.svc.tasks.Pass(t.Context())
	var n int
	if err := e.env.DB.QueryRow(t.Context(), `SELECT count(*) FROM idempotency`).Scan(&n); err != nil || n != 0 {
		t.Errorf("quedan %d respuestas guardadas: %v", n, err)
	}
}

// TestMigrateOperations: una base de la versión anterior, con datos, pasa a la 002 y no cambia
// nada de lo que había; y el SQL de aquella versión sigue valiendo, que el updater puede
// volver a ella.
func TestMigrateOperations(t *testing.T) {
	ctx := t.Context()
	name, pool := dbtest.Schema(t)
	first, err := migrations.ReadFile("migrations/001_compra.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, pool, name, fstest.MapFS{"migrations/001_compra.sql": {Data: first}}, "migrations"); err != nil {
		t.Fatal(err)
	}
	box, err := seal.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	st := store{box: box}
	insert := func(owner, name string) (id int64) {
		t.Helper()
		b, _ := box.SealJSON(sealItem, itemData{Name: name, Qty: "2 kg", Section: "fruta", Added: day(2026, 11, 1)})
		if err := pool.QueryRow(ctx, `INSERT INTO items (owner, name_token, source, sealed) VALUES ($1, $2, $3, $4) RETURNING id`, owner, st.nameToken(name), "web", b).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insert("ana", "tomates")
	apples := insert("ana", "manzanas")
	insert("luis", "peras")
	pool.Exec(ctx, `UPDATE items SET done = true WHERE owner = $1 AND id = $2`, "ana", apples)
	dump := func() (out []string) {
		t.Helper()
		rows, _ := pool.Query(ctx, `SELECT concat_ws('|', id, owner, name_token, done, source, encode(sealed, 'hex')) FROM items ORDER BY id`)
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := dump()
	if err := db.Migrate(ctx, pool, name, migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	if after := dump(); len(after) != 3 || !slices.Equal(after, before) {
		t.Fatalf("la migración ha cambiado lo que había:\n%q\n%q", before, after)
	}
	st.db = pool
	line := func(it item) (seq int64, deleted bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT seq, deleted FROM changes WHERE owner = 'ana' AND entity = 'item' AND entity_id = $1::uuid`, it.UID).Scan(&seq, &deleted); err != nil {
			t.Fatalf("%s no está en changes: %v", it.Name, err)
		}
		return seq, deleted
	}
	check := func(want string) []item {
		t.Helper()
		list, err := st.items(ctx, "ana")
		if err != nil || names(list) != want {
			t.Fatalf("lista: %q %v", names(list), err)
		}
		for _, it := range list {
			if seq, dead := line(it); it.UID == "" || it.Rev == 0 || seq != it.Rev || dead {
				t.Fatalf("su línea no cuadra: %+v, %d %v", it, seq, dead)
			}
		}
		return list
	}
	check("tomates [2 kg] | manzanas [2 kg] ✓")

	// Lo que escribe la versión anterior, tal como lo escribe.
	insert("ana", "uvas")
	list := check("tomates [2 kg] | manzanas [2 kg] ✓ | uvas [2 kg]")
	if _, err := pool.Exec(ctx, `UPDATE items SET done = $3 WHERE owner = $1 AND id = $2`, "ana", list[0].ID, true); err != nil {
		t.Fatal(err)
	}
	b, _ := box.SealJSON(sealItem, itemData{Name: "uvas negras", Section: "fruta"})
	if _, err := pool.Exec(ctx, `UPDATE items SET sealed = $3, name_token = $4 WHERE owner = $1 AND id = $2`, "ana", list[2].ID, b, st.nameToken("uvas negras")); err != nil {
		t.Fatal(err)
	}
	if now := check("tomates [2 kg] ✓ | manzanas [2 kg] ✓ | uvas negras"); now[0].Rev <= list[0].Rev || now[2].Rev <= list[2].Rev || now[0].UID != list[0].UID {
		t.Fatalf("el rev no sube: %+v", now)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM items WHERE owner = $1 AND done`, "ana"); err != nil {
		t.Fatal(err)
	}
	check("uvas negras")
	if seq, dead := line(list[0]); !dead || seq <= list[0].Rev {
		t.Errorf("lo borrado no deja su lápida: %d %v", seq, dead)
	}
}

var uuids = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f-]{21}`)

// Los ejemplos que leen también los tests de la app de Android: una lista inventada.
func TestFixtures(t *testing.T) {
	e := newTestApp(t)
	// Los ids salen al azar: en los ejemplos, por el orden en que aparecen, y siempre el mismo
	// para la misma cosa.
	fixed := map[string]string{}
	save := func(name, op string, in any, code int) {
		t.Helper()
		body := e.op("ana", op, in, code, nil, "X-Request-Id", "prueba-compra")
		apptest.Fixture(t, "compra", name, []byte(uuids.ReplaceAllStringFunc(body, func(id string) string {
			if fixed[id] == "" {
				fixed[id] = fmt.Sprintf("019b5a60-3f1c-7d2a-8a51-%012d", len(fixed)+1)
			}
			return fixed[id]
		})))
	}
	save("list.get-vacia", "list.get", obj{}, 200)

	e.clk.Set(day(2026, 10, 6))
	buy(t, e.svc, "ana", "café, aceite de oliva, detergente")
	e.clk.Set(day(2026, 10, 20))
	buy(t, e.svc, "ana", "café, aceite de oliva, detergente, pasta")
	e.clk.Set(day(2026, 10, 31))
	buy(t, e.svc, "ana", "aceite de oliva, pasta")
	e.clk.Set(day(2026, 11, 3))
	e.svc.store.setOrder(t.Context(), "ana", []string{"fruta", "panaderia", "lacteos"})
	save("item.add", "item.add", obj{"text": "Leche, 2 kg de patatas y pan (de pueblo)"}, 200)
	save("item.add-junta", "item.add", obj{"text": "500 g de patatas, leche y tomates"}, 200)
	save("item.add-tachado", "item.add", obj{"text": "huevos", "done": true}, 200)
	save("item.add-rechazo", "item.add", obj{"text": " , y "}, 400)
	save("item.add-ya-estaba", "item.add", obj{"text": "3 bolsas de patatas, pan (integral)"}, 200)
	e.svc.addText(t.Context(), "ana", "yogures x4, lejía", sourceAssistant)
	ids := e.add("ana", "plátanos, atún en lata x3, servilletas")
	save("item.mark", "item.mark", obj{"ids": ids[:1], "done": true}, 200)
	save("item.update", "item.update", obj{"id": ids[2], "name": "Servilletas", "qty": "2 paquetes", "note": "De papel, de las blancas", "section": "limpieza"}, 200)
	save("list.get", "list.get", obj{}, 200)
	save("item.delete", "item.delete", obj{"id": ids[2]}, 200)
	save("list.finish", "list.finish", obj{"ids": ids[:2], "day": "2026-11-03"}, 200)
}
