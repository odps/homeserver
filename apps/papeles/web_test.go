package papeles

import (
	"bytes"
	"fmt"
	"image/jpeg"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/ui"
)

// samplePage es una página con datos de ejemplo y lo que tiene que decir.
type samplePage struct {
	file, tmpl string
	data       pageData
	want       []string
}

// get la pide como lo haría la pasarela.
func (p samplePage) get(w *web) string {
	r := httptest.NewRequest("GET", "/", nil)
	if p.data.Confirm {
		r.URL.RawQuery = "borrar=1"
	}
	r.Header.Set("X-Auth-User", "ana")
	r.Header.Set("X-Auth-Name", "Ana")
	r.Header.Set("X-Forwarded-Prefix", "/papeles")
	rec := httptest.NewRecorder()
	w.render(rec, r, p.tmpl, p.data)
	return rec.Body.String()
}

// samplePages son todas las páginas con datos realistas y sus casos límite, sin base de
// datos.
func samplePages(t *testing.T) (*web, []samplePage) {
	t.Helper()
	w, err := newWeb(&app.Env{Log: slog.New(slog.DiscardHandler), Mux: http.NewServeMux()}, &service{now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}
	docs := []doc{
		{ID: 1, Type: "dni", Title: "DNI", Number: "12345678Z", Issuer: "Policía Nacional", Issued: "2021-03-01", Expires: "2031-03-01", Alerts: []int{60, 30, 7}, Files: 2},
		{ID: 2, Type: "dni", Title: "DNI de Leo", Holder: "Leo Pérez", Expires: "2026-11-20", Alerts: []int{60, 30, 7}},
		{ID: 3, Type: "pasaporte", Title: "Pasaporte", Number: "PAX123456", Expires: "2026-10-01", Alerts: []int{60, 30, 7}, Files: 1},
		{ID: 4, Type: "itv", Title: "ITV del coche familiar con un título bastante largo para ver cómo se parte en el móvil", Issuer: "Estación ITV Ejemplo", Expires: "2026-11-05", Months: 12, Alerts: []int{30, 7}},
		{ID: 5, Type: "seguro_coche", Title: "Seguro del coche", Issuer: "Seguro Ejemplo", Number: "POL-998877", Expires: "2027-01-15", Months: 12, Alerts: []int{30, 7}, Amount: amount(45050)},
		{ID: 6, Type: "garantia", Title: "Garantía del portátil", Issuer: "Tienda Ejemplo", Issued: "2025-12-01", Expires: "2028-12-01", Alerts: []int{30}},
		{ID: 7, Type: "factura", Title: "Factura de la nevera", Issuer: "Tienda Ejemplo", Amount: amount(64900), Alerts: []int{}},
		{ID: 8, Type: "carne", Title: "Carné de conducir", Expires: "2026-11-04", Alerts: []int{60, 30, 7}},
		{ID: 9, Type: "seguro_hogar", Title: "Seguro de la casa", Expires: "2025-03-01", Months: 12, Alerts: []int{30, 7}},
	}
	byID := map[int64]doc{}
	for _, d := range docs {
		byID[d.ID] = d
	}
	homeData := func(q string) pageData { return w.homeData(docs, q) }
	ids := func(rows []docRow) (out []int64) {
		for _, x := range rows {
			out = append(out, x.ID)
		}
		return out
	}
	// Manda lo caducado, de lo reciente a lo viejo, y luego lo que caduca pronto. En la lista no se repite nada de eso.
	if d := homeData(""); d.Fine || d.First.ID != 3 || !slices.Equal(ids(d.Sheets), []int64{9, 8, 4, 2, 5}) || !slices.Equal(ids(d.Docs), []int64{6, 1, 7}) {
		t.Fatalf("inicio: %+v", d)
	}
	if d := homeData("seguro"); !slices.Equal(ids(d.Docs), []int64{9, 5}) || d.First != nil || d.Sheets != nil || d.Title != "Buscar" {
		t.Fatalf("buscar: %+v", d)
	}
	fine := w.homeData([]doc{docs[6], docs[0]}, "")
	if !fine.Fine || fine.First.ID != 1 || len(fine.Docs) != 2 {
		t.Fatalf("en regla: %+v", fine)
	}
	files := []fileView{
		{ID: 11, Name: "dni-delante.jpg", Kind: "Imagen", Size: "412 KB", Mini: true, W: 1600, H: 1000, MiniW: 400, Big: true},
		{ID: 12, Name: "dni-detras-con-un-nombre-de-archivo-largo-de-verdad.jpg", Kind: "Imagen", Size: "388 KB", Mini: true},
		{ID: 13, Name: "escritura.pdf", Kind: "PDF", Size: "2,3 MB"},
	}
	ten := make([]fileView, 10)
	for i := range ten {
		ten[i] = fileView{ID: int64(20 + i), Name: "pagina-" + strconv.Itoa(i+1) + ".pdf", Kind: "PDF", Size: "120 KB"}
	}
	full := func(id int64, fs []fileView) pageData {
		return pageData{Page: ui.Page{Title: byID[id].Title, Class: "ficha"}, Doc: w.view(byID[id]), Files: fs}
	}
	docConfirm := full(1, files)
	docConfirm.Confirm = true
	docQuitar := full(1, files)
	docQuitar.ConfirmFile = &docQuitar.Files[2]
	docErrPage := full(4, nil)
	docErrPage.Error, docErrPage.Field = errHEIC, "archivo"
	editForm := formOf(byID[5])
	badForm := formOf(byID[1])
	badForm.Expires = "2020-01-01"
	empty := pageData{}

	return w, []samplePage{
		{"inicio", "inicio.html", withFlash(homeData(""), "Guardado."), []string{"Hoy", "Carné de conducir", "Pasaporte", "Hace", ">34<",
			"Falta<", ">1<", "DNI de Leo", "Leo Pérez", "Tienda Ejemplo", "No caduca", "Poner al día los avisos", `action="/papeles/agenda"`,
			`name="q"`, "2 archivos", "Garantía", "1 mar 2031", `href="/papeles/doc/nuevo"`}},
		{"inicio-en-regla", "inicio.html", fine, []string{"Todo en regla", "Lo primero en caducar: DNI, el 1 de marzo de 2031"}},
		{"inicio-sin-fechas", "inicio.html", w.homeData(docs[6:7], ""), []string{"Ninguno caduca", "Factura de la nevera"}},
		{"inicio-busqueda", "inicio.html", homeData("seguro"), []string{"«seguro»", "Seguro del coche", "Seguro de la casa", "Caducado", "Ver todos"}},
		{"inicio-sin-resultados", "inicio.html", homeData("zzz"), []string{"No hay nada con «zzz»"}},
		{"inicio-vacio", "inicio.html", empty, []string{"antes de que caduquen", `href="/papeles/doc/nuevo"`}},
		{"doc", "doc.html", withFlash(full(1, files), "Archivo guardado."), []string{"12345678Z", "Policía Nacional", "1 mar 2021", "Vigente", "60, 30 y 7 días antes",
			"/papeles/archivo/11/mini", "/papeles/archivo/13", ">PDF<", `accept="image/*,application/pdf"`, `enctype="multipart/form-data"`, "¿Ya no lo necesitas?", "Renovar", `/papeles/archivo/11 1600w`,
			`name="archivo" accept="image/*,application/pdf" multiple >`, `name="archivo" accept="image/*" capture="environment">`}},
		{"doc-renovar-periodo", "doc.html", full(5, nil), []string{"Caduca pronto", "Faltan", ">72<", "cada año", "15 ene 2028", "450,50 €", "Ponle una foto"}},
		{"doc-caducado", "doc.html", full(3, files[2:]), []string{"Caducado", `<span class="ya caducado">Caducó el 1 oct 2026</span>`, "Hace", "Caducó el 1 de octubre de 2026"}},
		{"doc-sin-caducidad", "doc.html", full(7, nil), []string{"No caduca", "Ponle una foto", "649 €"}},
		{"doc-borrar", "doc.html", docConfirm, []string{"¿Borrar este papel?", "sus archivos (3)", `action="/papeles/doc/1/borrar"`, `name="confirmar" value="1"`}},
		{"doc-quitar", "doc.html", docQuitar, []string{"¿Quitar «escritura.pdf»?", `action="/papeles/archivo/13/borrar"`}},
		{"doc-lleno", "doc.html", full(6, ten), []string{"Ya tiene 10 archivos"}},
		{"doc-error", "doc.html", docErrPage, []string{"HEIC", "Falta", ">1<", "día<", `id="mal-archivo"`}},
		{"nuevo", "form.html", pageData{Page: ui.Page{Title: "Un papel nuevo"}, Form: &docForm{Type: "dni"}, Types: typeOpts()}, []string{"Un papel nuevo", `action="/papeles/doc/0/archivo"`, "Hacer foto", "Más datos", `value="dni" selected`, "Título o certificado académico", "sin avisos"}},
		{"editar", "form.html", pageData{Page: ui.Page{Title: "Editar"}, Form: editForm, Types: typeOpts()}, []string{`action="/papeles/doc/5"`, `value="seguro_coche" selected`, `value="POL-998877"`, `value="450,50"`, `value="30, 7"`, `value="12"`}},
		{"editar-error", "form.html", pageData{Page: ui.Page{Title: "Editar", Error: app.Bad("La caducidad no puede ser anterior a la emisión."), Field: "caducidad"}, Form: badForm, Types: typeOpts()}, []string{"anterior a la emisión", `value="2020-01-01"`}},
	}
}

func TestWebRender(t *testing.T) {
	w, cases := samplePages(t)
	for _, p := range cases {
		t.Run(p.file, func(t *testing.T) {
			out := p.get(w)
			for _, bad := range []string{"Error 500", "ZgotmplZ", "<no value>", "style=", "<script"} {
				if strings.Contains(out, bad) {
					t.Errorf("contiene %q", bad)
				}
			}
			if regexp.MustCompile(`\son[a-z]+=`).MatchString(out) {
				t.Error("tiene un manejador de eventos")
			}
			for _, want := range p.want {
				if !strings.Contains(out, want) {
					t.Errorf("falta %q", want)
				}
			}
		})
	}
}

// TestSee enseña la app en un navegador (apptest.See), vacía, y en /ver/<caso>, las
// páginas de ejemplo.
func TestSee(t *testing.T) {
	e := newTestApp(t)
	w, cases := samplePages(t)
	for _, p := range cases {
		e.env.Mux.HandleFunc("GET /ver/"+p.file, func(rw http.ResponseWriter, _ *http.Request) { io.WriteString(rw, p.get(w)) })
	}
	apptest.See(t, "/papeles", "Ana", e.env.Mux)
}

func withFlash(d pageData, msg string) pageData {
	d.Flash = msg
	return d
}

// ---- Flujos por HTTP con la base de datos de pruebas ----

// do hace una petición como user ("" sin identidad) y devuelve el estado,
// la redirección, las cabeceras y el cuerpo.
func (e *testApp) doH(method, path, user string, body io.Reader, ctype string) (int, string, http.Header, string) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.url+path, body)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if user != "" {
		req.Header.Set("X-Auth-User", user)
		req.Header.Set("X-Auth-Name", user)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Location"), resp.Header, string(b)
}

func (e *testApp) do(method, path, user string, body io.Reader, ctype string) (int, string, string) {
	e.t.Helper()
	code, loc, _, b := e.doH(method, path, user, body, ctype)
	return code, loc, b
}

func (e *testApp) get(path, user string) (int, string) {
	e.t.Helper()
	code, _, body := e.do("GET", path, user, nil, "")
	return code, body
}

func (e *testApp) post(path, user string, form url.Values) (int, string, string) {
	e.t.Helper()
	return e.do("POST", path, user, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded")
}

func (e *testApp) upload(path, user, name string, content []byte) (int, string, string) {
	e.t.Helper()
	return e.uploadAll(path, user, upload{name, content})
}

func (e *testApp) uploadAll(path, user string, files ...upload) (int, string, string) {
	e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, f := range files {
		fw, _ := mw.CreateFormFile("archivo", f.name)
		fw.Write(f.raw)
	}
	mw.Close()
	return e.do("POST", path, user, &buf, mw.FormDataContentType())
}

var (
	reDocLoc  = regexp.MustCompile(`^/doc/(\d+)\?ok=guardado$`)
	reMiniSrc = regexp.MustCompile(`/archivo/(\d+)/mini`)
	reFileSrc = regexp.MustCompile(`/archivo/(\d+)"`)
)

func TestWebFlows(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()

	if code, _ := e.get("/", ""); code != http.StatusUnauthorized {
		t.Fatalf("sin identidad: %d", code)
	}
	if code, _, _ := e.post("/doc/0", "", url.Values{"tipo": {"dni"}, "titulo": {"x"}}); code != http.StatusUnauthorized {
		t.Fatalf("guardar sin identidad: %d", code)
	}
	if code, body := e.get("/", "ana"); code != 200 || !strings.Contains(body, "antes de que caduquen") {
		t.Fatalf("inicio vacío: %d", code)
	}
	if code, _ := e.get("/static/app.css", "ana"); code != 200 {
		t.Fatalf("css: %d", code)
	}
	if code, body := e.get("/doc/nuevo?tipo=itv", "ana"); code != 200 || !strings.Contains(body, `value="itv" selected`) {
		t.Fatalf("nuevo: %d", code)
	}

	// Crear: los avisos vacíos son los del tipo.
	form := url.Values{"tipo": {"dni"}, "titulo": {"DNI de Ana"}, "titular": {"Ana Pérez"}, "numero": {"12345678Z"}, "emisor": {"Policía Nacional"},
		"emision": {"2021-03-01"}, "caducidad": {"2026-12-01"}, "avisos": {""}, "importe": {""}, "notas": {"Renovar en comisaría"}}
	code, loc, _ := e.post("/doc/0", "ana", form)
	m := reDocLoc.FindStringSubmatch(loc)
	if code != http.StatusSeeOther || m == nil {
		t.Fatalf("crear: %d %q", code, loc)
	}
	id := m[1]
	code, body := e.get(loc, "ana")
	if code != 200 || !strings.Contains(body, "12345678Z") || !strings.Contains(body, "Guardado.") || !strings.Contains(body, "60, 30 y 7 días antes") ||
		!strings.Contains(body, "Caduca pronto") || !strings.Contains(body, ">27<") {
		t.Fatalf("ficha: %d\n%s", code, body)
	}
	// Un error vuelve al formulario con lo escrito.
	bad := url.Values{"tipo": {"dni"}, "titulo": {"DNI de Ana"}, "numero": {"12345678Z"}, "emision": {"2021-03-01"}, "caducidad": {"2020-03-01"}}
	if code, _, body := e.post("/doc/"+id, "ana", bad); code != 200 || !strings.Contains(body, "anterior a la emisión") || !strings.Contains(body, `value="2020-03-01"`) {
		t.Fatalf("error: %d", code)
	}
	if code, _, body := e.post("/doc/0", "ana", url.Values{"tipo": {"dni"}, "titulo": {"X"}, "avisos": {"mañana"}}); code != 200 || !strings.Contains(body, "separados por comas") {
		t.Fatalf("avisos malos: %d", code)
	}
	// Editar.
	if code, body := e.get("/doc/"+id+"/editar", "ana"); code != 200 || !strings.Contains(body, `value="12345678Z"`) || !strings.Contains(body, `value="60, 30, 7"`) {
		t.Fatalf("editar: %d", code)
	}
	form.Set("cada_meses", "120")
	form.Set("avisos", "15")
	form.Set("importe", "12,5")
	if code, loc, _ := e.post("/doc/"+id, "ana", form); code != http.StatusSeeOther || loc != "/doc/"+id+"?ok=guardado" {
		t.Fatalf("guardar cambios: %d %q", code, loc)
	}
	if _, body := e.get("/doc/"+id, "ana"); !strings.Contains(body, "15 días antes") || !strings.Contains(body, "12,50 €") || !strings.Contains(body, "cada 10 años") {
		t.Fatal("no se ven los cambios")
	}

	// Inicio y buscador.
	e.post("/doc/0", "ana", url.Values{"tipo": {"seguro_hogar"}, "titulo": {"Póliza de la casa"}, "emisor": {"Seguro Ejemplo"}})
	_, body = e.get("/", "ana")
	if !strings.Contains(body, ">27<") || !strings.Contains(body, "Póliza de la casa") || !strings.Contains(body, "Seguro del hogar") {
		t.Fatalf("inicio:\n%s", body)
	}
	if _, body = e.get("/?q=POLIZA", "ana"); !strings.Contains(body, "Póliza de la casa") || strings.Contains(body, "DNI de Ana") {
		t.Fatal("buscar sin tildes")
	}
	if _, body = e.get("/?q=perez", "ana"); !strings.Contains(body, "DNI de Ana") || strings.Contains(body, "Póliza") {
		t.Fatal("buscar por titular")
	}

	// Renovar: con cada_meses, avanza; con fecha, esa.
	if code, loc, _ := e.post("/doc/"+id+"/renovar", "ana", url.Values{"fecha": {""}}); code != http.StatusSeeOther || loc != "/doc/"+id+"?ok=renovado" {
		t.Fatalf("renovar: %d %q", code, loc)
	}
	d, _ := e.svc.store.doc(ctx, "ana", mustID(t, id))
	if d.Expires != "2036-12-01" {
		t.Fatalf("renovado: %s", d.Expires)
	}
	e.post("/doc/"+id+"/renovar", "ana", url.Values{"fecha": {"2037-01-15"}})
	if d, _ = e.svc.store.doc(ctx, "ana", mustID(t, id)); d.Expires != "2037-01-15" {
		t.Fatalf("renovado con fecha: %s", d.Expires)
	}
	if code, _, body := e.post("/doc/"+id+"/renovar", "ana", url.Values{"fecha": {"2001-01-01"}}); code != 200 || !strings.Contains(body, "anterior a la emisión") {
		t.Fatalf("renovar mal: %d", code)
	}

	// Archivos: una foto con EXIF y un PDF.
	code, loc, _ = e.upload("/doc/"+id+"/archivo", "ana", "dni-delante.jpg", testJPEG(t, 90, 60))
	if code != http.StatusSeeOther || loc != "/doc/"+id+"?ok=archivo#archivos" {
		t.Fatalf("subir: %d %q", code, loc)
	}
	e.upload("/doc/"+id+"/archivo", "ana", "escritura.pdf", []byte(testPDF))
	_, body = e.get("/doc/"+id, "ana")
	mini := reMiniSrc.FindStringSubmatch(body)
	if mini == nil || !strings.Contains(body, "dni-delante.jpg") || !strings.Contains(body, "escritura.pdf") {
		t.Fatalf("ficha con archivos:\n%s", body)
	}
	jpgID := mini[1]
	var pdfID string
	for _, m := range reFileSrc.FindAllStringSubmatch(body, -1) {
		if m[1] != jpgID {
			pdfID = m[1]
		}
	}
	code, _, h, img := e.doH("GET", "/archivo/"+jpgID, "ana", nil, "")
	if code != 200 || h.Get("Content-Type") != "image/jpeg" || h.Get("Cache-Control") != "private, no-store" || h.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.HasPrefix(h.Get("Content-Disposition"), "inline") || strings.Contains(img, "Exif") || strings.Contains(img, "GPS") {
		t.Fatalf("imagen: %d %v", code, h)
	}
	if cfg, err := jpeg.DecodeConfig(strings.NewReader(img)); err != nil || cfg.Width != 60 || cfg.Height != 90 {
		t.Fatalf("imagen girada: %+v %v", cfg, err)
	}
	if code, _, h, _ := e.doH("GET", "/archivo/"+jpgID+"/mini", "ana", nil, ""); code != 200 || h.Get("Cache-Control") != "private, no-store" || h.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("miniatura: %d %v", code, h)
	}
	code, _, h, pdf := e.doH("GET", "/archivo/"+pdfID, "ana", nil, "")
	if code != 200 || pdf != testPDF || h.Get("Content-Type") != "application/pdf" || h.Get("Cache-Control") != "private, no-store" || h.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.HasPrefix(h.Get("Content-Disposition"), "attachment") || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("pdf: %d %v", code, h)
	}
	if code, _ := e.get("/archivo/"+pdfID+"/mini", "ana"); code != http.StatusNotFound {
		t.Fatalf("miniatura de un pdf: %d", code)
	}
	// Lo que no se admite, con un mensaje claro.
	for name, c := range map[string]struct {
		raw  []byte
		want string
	}{
		"foto.heic":  {testHEIC, "HEIC"},
		"nota.txt":   {[]byte("texto"), "Solo se admiten PDF"},
		"enorme.pdf": {append([]byte("%PDF-"), make([]byte, maxFile+10)...), "15 MB"},
	} {
		if code, _, body := e.upload("/doc/"+id+"/archivo", "ana", name, c.raw); code != 200 || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d sin «%s»", name, code, c.want)
		}
	}
	if d, _ := e.svc.store.doc(ctx, "ana", mustID(t, id)); d.Files != 2 {
		t.Fatalf("archivos: %d", d.Files)
	}

	// Otro no ve ni toca nada de ana.
	for _, p := range []string{"/doc/" + id, "/doc/" + id + "/editar", "/archivo/" + jpgID, "/archivo/" + jpgID + "/mini", "/archivo/" + pdfID} {
		if code, body := e.get(p, "luis"); code != http.StatusNotFound || strings.Contains(body, "12345678Z") {
			t.Errorf("luis GET %s: %d", p, code)
		}
	}
	form.Set("confirmar", "1")
	for _, p := range []string{"/doc/" + id, "/doc/" + id + "/borrar", "/doc/" + id + "/renovar", "/archivo/" + jpgID + "/borrar"} {
		if code, _, _ := e.post(p, "luis", form); code != http.StatusNotFound {
			t.Errorf("luis POST %s: %d", p, code)
		}
	}
	if code, _, _ := e.upload("/doc/"+id+"/archivo", "luis", "x.pdf", []byte(testPDF)); code != http.StatusNotFound {
		t.Errorf("luis sube: %d", code)
	}
	if _, body := e.get("/?q=dni", "luis"); strings.Contains(body, "DNI de Ana") {
		t.Error("luis ve el DNI de ana")
	}
	if d, _ := e.svc.store.doc(ctx, "ana", mustID(t, id)); d.Title != "DNI de Ana" || d.Files != 2 {
		t.Fatalf("luis ha cambiado algo: %+v", d)
	}

	// Quitar un archivo (con confirmación) y borrar el documento.
	if _, body := e.get("/doc/"+id+"?quitar="+pdfID, "ana"); !strings.Contains(body, "¿Quitar «escritura.pdf»?") {
		t.Fatal("falta la confirmación del archivo")
	}
	if code, loc, _ := e.post("/archivo/"+pdfID+"/borrar", "ana", nil); code != http.StatusSeeOther || loc != "/doc/"+id+"?ok=archivo-borrado#archivos" {
		t.Fatalf("quitar: %d %q", code, loc)
	}
	if _, err := os.Stat(e.svc.files.path(mustID(t, pdfID), false)); !os.IsNotExist(err) {
		t.Fatal("el pdf sigue en el disco")
	}
	if _, body := e.get("/doc/"+id+"?borrar=1", "ana"); !strings.Contains(body, "¿Borrar este papel?") {
		t.Fatal("falta la confirmación")
	}
	if _, loc, _ := e.post("/doc/"+id+"/borrar", "ana", nil); loc != "/doc/"+id+"?borrar=1#borrar" {
		t.Fatalf("borra sin confirmar: %q", loc)
	}
	form.Set("confirmar", "1")
	if code, loc, _ := e.post("/doc/"+id+"/borrar", "ana", form); code != http.StatusSeeOther || loc != "/?ok=borrado" {
		t.Fatalf("borrar: %d %q", code, loc)
	}
	if code, _ := e.get("/doc/"+id, "ana"); code != http.StatusNotFound {
		t.Fatal("sigue tras borrarlo")
	}
	if left, _ := os.ReadDir(e.svc.files.dir); len(left) != 0 {
		t.Fatalf("quedan ficheros: %v", left)
	}
	for _, p := range []string{"/doc/abc", "/doc/-1", "/archivo/x"} {
		if code, _ := e.get(p, "ana"); code != http.StatusNotFound {
			t.Errorf("GET %s: %d", p, code)
		}
	}
}

// Varios archivos a la vez, y dos campos (elegir y cámara) de los que uno puede
// ir vacío.
func TestUploadSeveral(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	_, loc, _ := e.post("/doc/0", "ana", url.Values{"tipo": {"dni"}, "titulo": {"DNI de Ana"}})
	m := reDocLoc.FindStringSubmatch(loc)
	if m == nil {
		t.Fatalf("crear: %q", loc)
	}
	to, id := "/doc/"+m[1]+"/archivo", mustID(t, m[1])
	photo, pdf, empty := testJPEG(t, 90, 60), []byte(testPDF), upload{}
	has := func(want int) {
		t.Helper()
		if d, err := e.svc.store.doc(ctx, "ana", id); err != nil || d.Files != want {
			t.Fatalf("hay %d archivos, quería %d (%v)", d.Files, want, err)
		}
	}

	if code, loc, _ := e.uploadAll(to, "ana", upload{"delante.jpg", photo}, upload{"detras.jpg", photo}, empty); code != http.StatusSeeOther || loc != "/doc/"+m[1]+"?ok=archivos#archivos" {
		t.Fatalf("dos: %d %q", code, loc)
	}
	has(2)
	if code, loc, _ := e.uploadAll(to, "ana", empty, upload{"camara.jpg", photo}); code != http.StatusSeeOther || loc != "/doc/"+m[1]+"?ok=archivo#archivos" {
		t.Fatalf("solo la cámara: %d %q", code, loc)
	}
	has(3)
	if code, _, body := e.uploadAll(to, "ana", empty, empty); code != 200 || !strings.Contains(body, "Elige un archivo.") {
		t.Fatalf("ninguno: %d", code)
	}

	// Uno malo no se lleva por delante a los demás, y se dice cuál es.
	code, _, body := e.uploadAll(to, "ana", upload{"uno.pdf", pdf}, upload{"nota.txt", []byte("texto")}, upload{"dos.pdf", pdf})
	if code != 200 || !strings.Contains(body, "Guardados 2 de 3. No se ha podido con «nota.txt»: Solo se admiten PDF") {
		t.Fatalf("con uno malo: %d\n%s", code, body)
	}
	has(5)

	// El tope de todos juntos: no se guarda ninguno.
	big := append([]byte("%PDF-"), make([]byte, 11<<20)...)
	if code, _, body := e.uploadAll(to, "ana", upload{"a.pdf", big}, upload{"b.pdf", big}); code != 200 || !strings.Contains(body, "Entre todos pasan de 20 MB") {
		t.Fatalf("demasiado grandes: %d", code)
	}
	has(5)

	// Nadie más, y como mucho 10 por documento.
	if code, _, _ := e.uploadAll(to, "luis", upload{"x.pdf", pdf}, upload{"y.pdf", pdf}); code != http.StatusNotFound {
		t.Fatalf("luis sube: %d", code)
	}
	six := make([]upload, 6)
	for i := range six {
		six[i] = upload{fmt.Sprintf("n%d.pdf", i), pdf}
	}
	if code, _, body := e.uploadAll(to, "ana", six...); code != 200 || !strings.Contains(body, "Guardados 5 de 6. No se ha podido con «n5.pdf»: Este documento ya tiene 10 archivos") {
		t.Fatalf("más de 10: %d", code)
	}
	has(10)
}

// El alta con sus fotos, en un solo envío.
func TestNewWithFiles(t *testing.T) {
	e := newTestApp(t)
	add := func(form url.Values, files ...upload) (int, string, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for _, f := range files { // como en la página: los archivos van delante
			fw, _ := mw.CreateFormFile("archivo", f.name)
			fw.Write(f.raw)
		}
		for k, v := range form {
			mw.WriteField(k, v[0])
		}
		mw.Close()
		return e.do("POST", "/doc/0/archivo", "ana", &buf, mw.FormDataContentType())
	}
	docs := func() []doc {
		list, err := e.svc.store.docs(t.Context(), "ana")
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	photo, notes := testJPEG(t, 90, 60), strings.Repeat("nota ", 200)

	// Sin título, el del tipo; con titular, también el suyo. Las notas llegan enteras.
	code, loc, _ := add(url.Values{"tipo": {"dni"}, "titular": {"Leo Pérez"}, "caducidad": {"2031-03-01"}, "notas": {notes}}, upload{"delante.jpg", photo}, upload{"detras.jpg", photo})
	if code != http.StatusSeeOther || !reDocLoc.MatchString(loc) {
		t.Fatalf("alta: %d %q", code, loc)
	}
	if d := docs(); len(d) != 1 || d[0].Title != "DNI de Leo Pérez" || d[0].Files != 2 || d[0].Expires != "2031-03-01" || d[0].Notes != strings.TrimSpace(notes) {
		t.Fatalf("alta: %+v", d)
	}
	if code, loc, _ := add(url.Values{"tipo": {"itv"}}, upload{}); code != http.StatusSeeOther || !reDocLoc.MatchString(loc) {
		t.Fatalf("sin archivos: %d %q", code, loc)
	}

	// Lo que no vale vuelve con lo escrito y sin guardar nada.
	for name, c := range map[string]struct {
		form url.Values
		file upload
		want []string
	}{
		"otro sin título": {url.Values{"tipo": {"otro"}, "numero": {"N-7"}}, upload{"a.jpg", photo}, []string{"Falta el título.", "elige otra vez los archivos", `id="mal-titulo"`, `value="N-7"`, `mas" open`}},
		"heic":            {url.Values{"tipo": {"dni"}, "numero": {"N-7"}}, upload{"a.heic", testHEIC}, []string{"HEIC", `id="mal-archivo"`, `value="N-7"`}},
		"enorme":          {url.Values{"tipo": {"dni"}, "numero": {"N-7"}}, upload{"a.pdf", append([]byte("%PDF-"), make([]byte, maxFile)...)}, []string{"15 MB", `id="mal-archivo"`, `value="N-7"`}},
		"fechas":          {url.Values{"tipo": {"dni"}, "emision": {"2026-01-01"}, "caducidad": {"2025-01-01"}}, upload{}, []string{"anterior a la emisión", `id="mal-caducidad"`}},
	} {
		code, _, body := add(c.form, c.file)
		for _, want := range c.want {
			if code != 200 || !strings.Contains(body, want) {
				t.Errorf("%s: %d sin %q", name, code, want)
			}
		}
	}
	if _, _, body := add(url.Values{"tipo": {"dni"}}, upload{"a.jpg", photo}, upload{"b.txt", []byte("hola")}); !strings.Contains(body, "«b.txt»: Solo se admiten") || !strings.Contains(body, "elige otra vez los archivos") || !strings.Contains(body, `id="mal-archivo"`) {
		t.Error("con varios, no dice cuál no vale")
	}
	if d := docs(); len(d) != 2 {
		t.Fatalf("se ha guardado algo: %+v", d)
	}

	// Una foto que solo se ve rota al abrirla: el papel se guarda, y se dice en su ficha.
	_, loc, _ = add(url.Values{"tipo": {"carne"}}, upload{"rota.jpg", photo[:40]})
	if !strings.HasSuffix(loc, "?falta=archivo") || len(docs()) != 3 {
		t.Fatalf("rota: %q", loc)
	}
	if _, body := e.get(loc, "ana"); !strings.Contains(body, "sin alguno de sus archivos") || !strings.Contains(body, `id="mal-archivo"`) {
		t.Fatal("no dice que falta el archivo")
	}
}

func mustID(t *testing.T, s string) int64 {
	t.Helper()
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
