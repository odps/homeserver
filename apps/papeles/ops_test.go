package papeles

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/db"
	"homeserver/platform/dbtest"
	"homeserver/platform/ops"
	"homeserver/platform/seal"
)

type obj = map[string]any

func TestContract(t *testing.T) {
	apptest.Contract(t, func(t *testing.T) (*app.Env, *ops.Registry) { e := newTestApp(t); return e.env, e.svc.reg })
}

// api llama a una operación y lee la respuesta en out.
func (e *testApp) api(user, op string, in any, want int, out any, header ...string) string {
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

// sube es file.add, con los campos que se digan.
func (e *testApp) sube(user string, values map[string]string, files ...upload) (int, string) {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range files { // delante: el orden de los campos da igual
		fw, _ := mw.CreateFormFile("file", f.name)
		fw.Write(f.raw)
	}
	for k, v := range values {
		mw.WriteField(k, v)
	}
	mw.Close()
	code, _, body := e.do("POST", "/api/v1/file.add", user, &buf, mw.FormDataContentType())
	return code, body
}

const fileID, otherFileID = "019b5a60-0000-7000-8000-0000000000f1", "019b5a60-0000-7000-8000-0000000000f2"

func TestOps(t *testing.T) {
	e := newTestApp(t)
	fa := newFakeAgenda(t)
	e.svc.agenda = fa.client()
	ctx := t.Context()

	var list docListOut
	e.api("ana", "doc.list", obj{}, 200, &list)
	if len(list.Docs) != 0 || len(list.Types) != len(docTypes) || list.SoonDays != soonDays {
		t.Fatalf("vacía: %+v", list)
	}
	var out docOut
	created := e.api("ana", "doc.create", obj{"title": " DNI de Ana ", "type": "dni", "holder": "Ana Pérez", "number": "12345678Z", "expires": "2027-01-10"}, 200, &out)
	dni := out.Doc
	if dni.Title != "DNI de Ana" || !dni.HasNumber || len(dni.Alerts) != 3 || dni.Files == nil || dni.NextExpires != "" {
		t.Fatalf("%+v", dni)
	}
	if sent := fa.sent(); len(sent) != 1 || !strings.Contains(sent[0], `"fecha":"2027-01-10"`) {
		t.Fatalf("a la Agenda: %v", sent)
	}
	e.api("ana", "doc.create", obj{"title": "Seguro", "type": "seguro_coche", "expires": "2026-11-20", "months": 12}, 200, &out)
	insurance := out.Doc
	e.api("ana", "doc.create", obj{"title": "Otro DNI", "type": "dni", "expires": "2026-12-01"}, 200, nil)
	e.api("ana", "doc.create", obj{"title": "DNI viejo", "type": "dni"}, 200, nil)

	// Por tipo; lo que caduca antes, primero, y lo que no caduca, al final.
	raw := e.api("ana", "doc.list", obj{}, 200, &list)
	var titles []string
	for _, d := range list.Docs {
		titles = append(titles, d.Title)
	}
	if got := strings.Join(titles, ", "); got != "Otro DNI, DNI de Ana, DNI viejo, Seguro" || list.Docs[3].NextExpires != "2027-11-20" {
		t.Fatalf("orden: %s, %+v", got, list.Docs[3])
	}

	// El número, solo por doc.number.
	ficha := e.api("ana", "doc.get", obj{"id": dni.ID}, 200, nil)
	for what, body := range map[string]string{"la lista": raw, "la ficha": ficha, "el alta": created, "changes": e.api("ana", "changes", obj{}, 200, nil),
		"renovar": e.api("ana", "doc.renew", obj{"id": dni.ID, "expires": "2037-01-10"}, 200, nil)} {
		if strings.Contains(body, "12345678Z") {
			t.Errorf("%s lleva el número: %s", what, body)
		}
	}
	if body := e.api("ana", "doc.number", obj{"id": dni.ID}, 200, nil); body != `{"number":"12345678Z"}` {
		t.Errorf("número: %s", body)
	}

	// Renovar solo toca la fecha, y repetirlo da lo mismo.
	d, _ := e.svc.store.one(ctx, "ana", insurance.ID)
	d.Notes, d.Issued = "Llamar antes", "2025-11-20"
	if _, err := e.svc.saveDoc(ctx, "ana", d); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		e.api("ana", "doc.renew", obj{"id": insurance.ID, "expires": "2027-11-20"}, 200, &out)
		if out.Doc.Expires != "2027-11-20" || out.Doc.Notes != "Llamar antes" || out.Doc.Months != 12 {
			t.Fatalf("renovado: %+v", out.Doc)
		}
	}
	if sent := fa.sent(); !strings.Contains(sent[len(sent)-1], `"fecha":"2027-11-20"`) {
		t.Errorf("a la Agenda: %s", sent[len(sent)-1])
	}
	for _, bad := range []obj{{"id": insurance.ID}, {"id": insurance.ID, "expires": "mañana"}, {"id": insurance.ID, "expires": "2020-01-01"}} {
		e.api("ana", "doc.renew", bad, 400, nil)
	}
	for _, bad := range []obj{{"title": "", "type": "dni"}, {"title": "x", "type": "nada"}, {"title": "x", "type": "dni", "expires": "2026-02-30"}, {"title": "x", "type": "dni", "months": 121}} {
		e.api("ana", "doc.create", bad, 400, nil)
	}
	apptest.NoPlain(t, e.env.DB, "docs", "DNI de Ana", "Ana Pérez", "12345678Z")
	apptest.NoPlain(t, e.env.DB, "idempotency", "DNI de Ana", "Ana Pérez", "12345678Z")
	if s := e.logs.String(); strings.Contains(s, "12345678Z") || strings.Contains(s, "Pérez") {
		t.Error("el registro lleva algo del documento")
	}
}

func TestAPIFiles(t *testing.T) {
	e := newTestApp(t)
	var out docOut
	e.api("ana", "doc.create", obj{"title": "DNI de Ana", "type": "dni"}, 200, &out)
	id, rev := out.Doc.ID, out.Doc.Rev
	e.api("ana", "doc.create", obj{"title": "Otro", "type": "otro"}, 200, &out)
	other := out.Doc.ID
	photo := upload{"dni-delante.jpg", testJPEG(t, 90, 60)}
	to := func(doc, file string) map[string]string { return map[string]string{"doc_id": doc, "id": file} }

	// Repetir con el mismo id no lo duplica, ni deja nada en el disco.
	for range 2 {
		code, body := e.sube("ana", to(id, fileID), photo)
		if json.Unmarshal([]byte(body), &out); code != 200 || len(out.Doc.Files) != 1 || out.Doc.Rev <= rev {
			t.Fatalf("subir: %d %s", code, body)
		}
	}
	if f := out.Doc.Files[0]; f.ID != fileID || f.Name != "dni-delante.jpg" || f.Kind != "image" || !f.Thumb || f.Width != 60 || f.Height != 90 {
		t.Fatalf("%+v", f)
	}
	if code, body := e.sube("ana", to(id, otherFileID), upload{"póliza.pdf", []byte(testPDF)}); code != 200 || !strings.Contains(body, `"kind":"pdf"`) {
		t.Fatalf("pdf: %d %s", code, body)
	}
	left, _ := fs.Glob(fsOf(e), "*")
	if len(left) != 3 { // la foto, su miniatura y el PDF
		t.Fatalf("en el disco: %v", left)
	}
	apptest.NoPlain(t, e.env.DB, "files", "dni-delante", "póliza")

	big := append([]byte("%PDF-"), make([]byte, maxFile)...)
	for name, c := range map[string]struct {
		user   string
		values map[string]string
		files  []upload
		code   int
		want   string
	}{
		"sin persona":         {"", to(id, fileID), []upload{photo}, 401, "unauthenticated"},
		"lo de otra persona":  {"luis", to(id, fileID), []upload{photo}, 404, "not_found"},
		"un documento que no": {"ana", to(fileID, fileID), []upload{photo}, 404, "not_found"},
		"sin documento":       {"ana", map[string]string{"id": fileID}, []upload{photo}, 404, "not_found"},
		"sin id":              {"ana", map[string]string{"doc_id": id}, []upload{photo}, 400, "UUID"},
		"en otro documento":   {"ana", to(other, fileID), []upload{photo}, 400, "otro documento"},
		"dos":                 {"ana", to(id, fileID), []upload{photo, photo}, 400, "de uno en uno"},
		"ninguno":             {"ana", to(id, fileID), nil, 400, "Elige un archivo"},
		"heic":                {"ana", to(id, fileID), []upload{{"f.heic", testHEIC}}, 400, "HEIC"},
		"enorme":              {"ana", to(id, fileID), []upload{{"f.pdf", big}}, 413, "payload_too_large"},
	} {
		if code, body := e.sube(c.user, c.values, c.files...); code != c.code || !strings.Contains(body, c.want) || !strings.HasPrefix(body, `{"error":{"code":`) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if after, _ := fs.Glob(fsOf(e), "*"); len(after) != len(left) {
		t.Errorf("lo que no vale deja algo en el disco: %v", after)
	}

	get := func(user, what string, header ...string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", e.url+"/api/v1/file/"+what, nil)
		if user != "" {
			req.Header.Set("X-Auth-User", user)
		}
		for i := 0; i < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r, string(b)
	}
	for what, typ := range map[string]string{"full/" + fileID: typeJPEG, "thumb/" + fileID: typeJPEG, "full/" + otherFileID: typePDF} {
		if r, _ := get("ana", what); r.StatusCode != 200 || r.Header.Get("Content-Type") != typ || r.Header.Get("Cache-Control") != "private, no-store" {
			t.Errorf("%s: %d %v", what, r.StatusCode, r.Header)
		}
		if r, body := get("luis", what); r.StatusCode != 404 || !strings.Contains(body, "not_found") {
			t.Errorf("luis, %s: %d %s", what, r.StatusCode, body)
		}
		if r, _ := get("", what); r.StatusCode != 401 {
			t.Errorf("sin persona, %s: %d", what, r.StatusCode)
		}
	}
	if r, body := get("ana", "full/"+otherFileID, "Range", "bytes=5-", "If-Range", `"`+otherFileID+`"`); r.StatusCode != http.StatusPartialContent || body != testPDF[5:] {
		t.Errorf("un trozo: %d %q", r.StatusCode, body)
	}
	for _, bad := range []string{"thumb/" + otherFileID, "full/" + id, "full/1", "full/no"} {
		if r, _ := get("ana", bad); r.StatusCode != 404 {
			t.Errorf("%s: %d", bad, r.StatusCode)
		}
	}

	// Lo que se borra en la web se ve: cambia el rev del documento.
	e.api("ana", "doc.get", obj{"id": id}, 200, &out)
	rev = out.Doc.Rev
	f, err := e.svc.store.fileByUID(t.Context(), "ana", fileID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.deleteFile(t.Context(), "ana", f.ID); err != nil {
		t.Fatal(err)
	}
	e.api("ana", "doc.get", obj{"id": id}, 200, &out)
	if len(out.Doc.Files) != 1 || out.Doc.FileCount != 1 || out.Doc.Rev <= rev {
		t.Errorf("tras borrar: %+v", out.Doc)
	}
}

func fsOf(e *testApp) fs.FS { return os.DirFS(e.svc.files.dir) }

// Lo que hay al actualizar sale por la API, y la versión anterior sigue pudiendo escribir.
func TestMigrarOperaciones(t *testing.T) {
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Como escribe la versión anterior: sin uid ni rev.
	write := func(d doc) {
		t.Helper()
		b, _ := box.SealJSON(sealDoc, d)
		m, _ := box.SealJSON(sealFile, fileMeta{Name: "escaneo.pdf", Type: typePDF, Size: 9})
		exec(`INSERT INTO docs (owner, sealed) VALUES ('ana', $1)`, b)
		exec(`INSERT INTO files (owner, doc_id, sealed) SELECT 'ana', max(id), $1 FROM docs`, m)
	}
	write(sampleDNI())
	var before, after string
	const cells = `SELECT string_agg(d.id::text || d.sealed::text || d.updated_at::text || f.sealed::text, ',' ORDER BY d.id) FROM docs d JOIN files f ON f.doc_id = d.id`
	pool.QueryRow(ctx, cells).Scan(&before)
	if err := db.Migrate(ctx, pool, schema, migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	if pool.QueryRow(ctx, cells).Scan(&after); before == "" || before != after {
		t.Error("la migración ha cambiado lo que había")
	}
	var synced int
	if pool.QueryRow(ctx, `SELECT count(*) FROM changes WHERE owner = 'ana' AND entity = 'doc' AND NOT deleted`).Scan(&synced); synced != 1 {
		t.Errorf("lo que ya había no entra en changes: %d", synced)
	}
	write(doc{Type: "itv", Title: "ITV", Expires: "2027-05-01"})
	exec(`UPDATE docs SET updated_at = now() WHERE id = 1`)

	st := store{pool, box}
	docs, err := st.docs(ctx, "ana")
	if err != nil || len(docs) != 2 {
		t.Fatalf("%v %v", docs, err)
	}
	for _, d := range docs {
		var seq int64
		if pool.QueryRow(ctx, `SELECT seq FROM changes WHERE owner = 'ana' AND entity_id = $1::uuid AND NOT deleted`, d.UID).Scan(&seq); seq == 0 || seq != d.Rev {
			t.Errorf("%s: changes dice %d, y su rev es %d", d.Title, seq, d.Rev)
		}
		if files, err := st.files(ctx, "ana", d.ID); err != nil || len(files) != 1 || !reUUID.MatchString(files[0].UID) {
			t.Errorf("%+v %v", files, err)
		}
	}
	exec(`DELETE FROM docs WHERE id = 1`)
	var gone int
	if pool.QueryRow(ctx, `SELECT count(*) FROM changes WHERE deleted`).Scan(&gone); gone != 1 {
		t.Errorf("lápidas: %d", gone)
	}
}

// Los ejemplos que leen también los tests de la app de Android.
func TestFixtures(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	photoSize := regexp.MustCompile(`"size":\d+,"thumb":true`) // depende de cómo comprima cada versión de Go
	fixture := func(name, body string) {
		t.Helper()
		apptest.Fixture(t, "papeles", name, photoSize.ReplaceAll([]byte(body), []byte(`"size":1843200,"thumb":true`)))
	}
	fixture("doc.list-vacia", e.api("ana", "doc.list", obj{}, 200, nil))

	// Los ids, siempre los mismos: la base los pone al azar.
	ids := 0
	fixed := regexp.MustCompile(`"id":"([0-9a-f-]{36})"`)
	add := func(d doc) string {
		t.Helper()
		id, err := e.svc.saveDoc(ctx, "ana", d)
		if err != nil {
			t.Fatal(err)
		}
		ids++
		uid := "019b5a60-0000-7000-8000-00000000000" + string(rune('0'+ids))
		if _, err := e.env.DB.Exec(ctx, `UPDATE docs SET uid = $1 WHERE id = $2`, uid, id); err != nil {
			t.Fatal(err)
		}
		return uid
	}
	dni := add(sampleDNI())
	insurance := add(doc{Type: "seguro_coche", Title: "Seguro del coche", Issuer: "Seguros de Prueba", Issued: "2025-11-20", Expires: "2026-11-20",
		Months: 12, Alerts: []int{30, 7}, Amount: amount(45050)})
	add(doc{Type: "itv", Title: "ITV", Expires: "2026-10-01", Alerts: []int{30, 7}})
	add(doc{Type: "garantia", Title: strings.Repeat("Garantía larguísima de la lavadora ", 3) + "nueva", Holder: "Una persona con un nombre muy largo, de los que no caben en una línea del móvil",
		Issuer: "Electrodomésticos y Menaje del Hogar de Prueba", Expires: "2028-03-15", Alerts: []int{30}})
	bare := add(doc{Type: "titulo", Title: "Título de grado"})
	e.sube("ana", map[string]string{"doc_id": dni, "id": fileID}, upload{"dni-delante.jpg", testJPEG(t, 90, 60)})
	_, added := e.sube("ana", map[string]string{"doc_id": dni, "id": otherFileID}, upload{"resguardo.pdf", []byte(testPDF)})

	fixture("doc.list", e.api("ana", "doc.list", obj{}, 200, nil))
	fixture("doc.get", e.api("ana", "doc.get", obj{"id": dni}, 200, nil))
	fixture("doc.get-minima", e.api("ana", "doc.get", obj{"id": bare}, 200, nil))
	fixture("doc.number", e.api("ana", "doc.number", obj{"id": dni}, 200, nil))
	fixture("doc.renew", e.api("ana", "doc.renew", obj{"id": insurance, "expires": "2027-11-20"}, 200, nil))
	fixture("file.add", added)
	_, missing := e.sube("ana", map[string]string{"doc_id": fileID, "id": fileID}, upload{"x.pdf", []byte(testPDF)})
	fixture("file.add-sin-documento", regexp.MustCompile(`"request_id":"[^"]*"`).ReplaceAllString(missing, `"request_id":"prueba"`))
	created := e.api("ana", "doc.create", obj{"title": "Pasaporte", "type": "pasaporte", "holder": "Ana Pérez", "number": "XYZ000000", "expires": "2034-06-30", "months": 120}, 200, nil)
	fixture("doc.create", fixed.ReplaceAllString(created, `"id":"019b5a60-0000-7000-8000-000000000009"`))
}
