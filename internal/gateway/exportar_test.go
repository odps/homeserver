package gateway

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/platform/identidad"
)

type conClave struct {
	*instalacion
	clave string // la que comparten la pasarela y sus apps
}

// appExportable contesta como platform/app: lo de quien viene firmado y, detrás, cuántas filas.
func appExportable(t *testing.T, i conClave, name string) int {
	return portOf(t, atiende(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != RutaExportar || r.Header.Get("Cookie") != "" {
			t.Errorf("%s: %s %s %v", name, r.Method, r.URL.Path, r.Header)
		}
		q, err := identidad.NuevoComprobador(i.gw.URL, i.clave).Comprueba(r.Context(), r.Header.Get(identidad.Header), name, time.Now())
		if err != nil || q.Via != ViaExportar {
			t.Errorf("%s: %+v %v", name, q, err)
		}
		w.Header().Set("Trailer", FilasExportar+", "+IlegiblesExportar)
		io.WriteString(w, `{"de": "`+q.Usr+`", "app": "`+name+`"}`)
		w.Header().Set(FilasExportar, "1234")
		w.Header().Set(IlegiblesExportar, map[bool]string{true: "2", false: "0"}[name == "leer"])
	}))
}

// deLuis es una instalación en la que luis tiene esas apps y código de verificación.
func deLuis(t *testing.T, conApps ...string) (conClave, *persona) {
	t.Helper()
	i := de2c(t)
	var users map[string]map[string]any
	if err := json.Unmarshal([]byte(i.lee("gateway-users.json")), &users); err != nil {
		t.Fatal(err)
	}
	users["luis"]["apps"] = conApps
	b, _ := json.Marshal(users)
	if err := os.WriteFile(i.fichero("gateway-users.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	i.arranca()
	clave := conFirma(t, i.harness)
	secreto, _ := i.conCodigo("luis")
	luis := i.persona()
	i.entra(luis, "luis", "clave-de-luis-2c", secreto)
	return conClave{i, clave}, luis
}

func leeZip(t *testing.T, r contesta) map[string]string {
	t.Helper()
	z, err := zip.NewReader(strings.NewReader(r.texto), int64(len(r.texto)))
	if err != nil {
		t.Fatalf("%d, no es un ZIP: %v: %.300s", r.StatusCode, err, r.texto)
	}
	out := map[string]string{}
	for _, f := range z.File {
		rd, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rd)
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func TestExportar(t *testing.T) {
	i, luis := deLuis(t, "gastos", "leer", "vieja", "caida", "ajena", "dossier", "oculta")
	var logs bytes.Buffer
	i.g.log = slog.New(slog.NewTextHandler(&logs, nil))
	contesta := func(status int) int {
		return portOf(t, atiende(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "x", status) }))
	}
	const nadie = 1
	i.g.apps = map[string]appSpec{
		"gastos":  {Name: "gastos", Title: "Gastos", Port: appExportable(t, i, "gastos")},
		"leer":    {Name: "leer", Title: "Leer después", Port: appExportable(t, i, "leer")},
		"casa":    {Name: "casa", Title: "Casa", Port: contesta(500)}, // no la tiene: no se le pide
		"vieja":   {Name: "vieja", Port: contesta(404)},
		"ajena":   {Name: "ajena", Port: contesta(403)},
		"caida":   {Name: "caida", Port: nadie},
		"oculta":  {Name: "oculta", Port: nadie, Hidden: true},
		"dossier": {Name: "dossier", Port: nadie, Kind: "node"},
	}
	pag := luis.get(rutaCuentaExportar)
	if pag.StatusCode != 200 || !strings.Contains(pag.texto, `value="gastos"`) || !strings.Contains(pag.texto, "Dossier se exporta en sus ajustes") || strings.Contains(pag.texto, `value="casa"`) || strings.Contains(pag.texto, `value="oculta"`) || strings.Contains(pag.texto, `value="dossier"`) {
		t.Fatalf("%d %s", pag.StatusCode, pag.texto)
	}
	if !strings.Contains(luis.get("/_cuenta").texto, rutaCuentaExportar) {
		t.Error("no se llega desde Mi cuenta")
	}
	r := luis.envia(rutaCuentaExportar, "/_cuenta", url.Values{"action": {"export"}, "app": {""}})
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "application/zip" || r.Header.Get("Cache-Control") != "no-store" ||
		r.Header.Get("Content-Disposition") != `attachment; filename="mis-datos-`+i.reloj.now().In(madrid).Format(time.DateOnly)+`.zip"` {
		t.Fatalf("%d %v", r.StatusCode, r.Header)
	}
	z := leeZip(t, r)
	if z["gastos.json"] != `{"de": "luis", "app": "gastos"}` || z["leer.json"] == "" || z["FALTA-vieja.txt"] == "" || z["FALTA-caida.txt"] == "" || z["LEEME.txt"] == "" || len(z) != 5 {
		t.Errorf("%v", z)
	}
	for _, want := range []string{"- Gastos: 1.234 filas.\r\n", "- Leer después: 1.234 filas. No se han podido abrir: 2", "- Ajena: nada de esta cuenta.", "- Caida: FALTA. "} {
		if !strings.Contains(z["LEEME.txt"], want) {
			t.Errorf("LEEME sin %q:\n%s", want, z["LEEME.txt"])
		}
	}
	if una := leeZip(t, luis.envia(rutaCuentaExportar, "/_cuenta", url.Values{"action": {"export"}, "app": {"leer"}})); una["leer.json"] == "" || len(una) != 2 {
		t.Errorf("una sola: %v", una)
	}
	if strings.Contains(logs.String(), "luis") {
		t.Error("en el registro:", logs.String())
	}
	var ev auditEvent
	for _, e := range i.g.audit.recientes(1000) {
		if e.Event == "datos_exportados" && e.Detail["apps"] != "leer" {
			ev = e
		}
	}
	if ev.Detail["usuario"] != "luis" || ev.Detail["apps"] != "ajena,caida,gastos,leer,vieja" || textoSeguridad("datos_exportados") == "" {
		t.Errorf("auditoría: %+v", ev)
	}

	// La de otro no se da, ni una que no se exporta.
	for _, app := range []string{"casa", "dossier", "oculta", "../x"} {
		if r := luis.envia(rutaCuentaExportar, "/_cuenta", url.Values{"action": {"export"}, "app": {app}}); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d", app, r.StatusCode)
		}
	}
	// De una en una, y no muchas seguidas.
	i.g.exportando.Lock()
	if r := luis.envia(rutaCuentaExportar, "/_cuenta", url.Values{"action": {"export"}}); r.StatusCode != http.StatusConflict || !strings.Contains(r.texto, "otra descarga") {
		t.Errorf("dos a la vez: %d", r.StatusCode)
	}
	i.g.exportando.Unlock()
	hay := 0
	for ; hay < 50; hay++ {
		if r := luis.envia(rutaCuentaExportar, "/_cuenta", url.Values{"action": {"export"}, "app": {"leer"}}); r.StatusCode == http.StatusTooManyRequests {
			break
		}
	}
	if hay == 50 {
		t.Error("sin límite de descargas")
	}

	// El segundo factor, recién dado: ni la página ni el envío valen con uno de hace un rato.
	csrf := reCSRF.FindStringSubmatch(luis.get(rutaCuentaExportar).texto)[1]
	i.reloj.pasa(codigoReciente + time.Second)
	const confirmar = "/_confirmar?next=%2F_cuenta%2Fexportar"
	luis.quiere(luis.get(rutaCuentaExportar), http.StatusSeeOther, confirmar)
	luis.quiere(luis.post("/_cuenta", url.Values{"action": {"export"}, "csrf": {csrf}}), http.StatusSeeOther, confirmar)
	if r := luis.post("/_cuenta", url.Values{"action": {"export"}, "csrf": {"otro"}}); r.StatusCode == 200 || strings.HasPrefix(r.texto, "PK") {
		t.Error("sin el token del formulario")
	}
}

// Con «confirmar para abrir Cartera y Papeles», exportarlas no se lo salta: ni desde la página,
// ni mandando el formulario, ni pidiéndole a la app su ruta.
func TestExportarConConfirmar(t *testing.T) {
	i, luis := deLuis(t, "cartera", "papeles")
	i.g.apps = map[string]appSpec{
		"cartera": {Name: "cartera", Port: appExportable(t, i, "cartera")}, "papeles": {Name: "papeles", Port: appExportable(t, i, "papeles")},
	}
	if r := luis.envia("/_cuenta/confirmar", "/_cuenta", url.Values{"action": {"ask-on"}}); !strings.Contains(r.texto, "Hecho: ") {
		t.Fatalf("%d %.600s", r.StatusCode, r.texto)
	}
	csrf := reCSRF.FindStringSubmatch(luis.get(rutaCuentaExportar).texto)[1]
	i.reloj.pasa(codigoReciente + time.Second)
	const confirmar = "/_confirmar?next=%2F_cuenta%2Fexportar"
	luis.quiere(luis.get(rutaCuentaExportar), http.StatusSeeOther, confirmar)
	// Desde el menú de Papeles, la pregunta es por la cuenta, no «para abrir Papeles».
	luis.quiere(luis.get("/papeles"+rutaCuentaExportar), http.StatusSeeOther, "/papeles/_confirmar?next=%2Fpapeles%2F_cuenta%2Fexportar")
	if r := luis.get("/papeles/_confirmar?next=%2Fpapeles%2F_cuenta%2Fexportar"); r.StatusCode != http.StatusOK || strings.Contains(r.texto, "Para abrir") {
		t.Errorf("%d %.900s", r.StatusCode, r.texto)
	}
	for _, app := range []string{"", "cartera", "papeles"} {
		luis.quiere(luis.post("/_cuenta", url.Values{"action": {"export"}, "app": {app}, "csrf": {csrf}}), http.StatusSeeOther, confirmar)
		if r := luis.post("/papeles"+RutaExportar, url.Values{"app": {app}}); r.StatusCode != http.StatusNotFound {
			t.Errorf("la ruta de la app: %d %.300s", r.StatusCode, r.texto)
		}
	}
	if slices.Contains(i.eventos(), "datos_exportados") {
		t.Error("se ha exportado sin confirmar")
	}
}

// Sin código de verificación no hay segundo factor que dar: antes, activarlo.
func TestExportarSinCodigo(t *testing.T) {
	i := de2c(t)
	n := i.persona()
	i.entra(n, "luis", "clave-de-luis-2c", nil)
	if r := n.get(rutaCuentaExportar); r.StatusCode != 200 || !strings.Contains(r.texto, "/_cuenta/codigo") || strings.Contains(r.texto, `value="export"`) {
		t.Errorf("%d %s", r.StatusCode, r.texto)
	}
	if r := n.envia("/_cuenta", "/_cuenta", url.Values{"action": {"export"}}); r.StatusCode != http.StatusForbidden || slices.Contains(i.eventos(), "datos_exportados") {
		t.Errorf("%d", r.StatusCode)
	}
}

// pideExportar es la petición, para leer la respuesta poco a poco.
func pideExportar(p *persona) *http.Request {
	csrf := reCSRF.FindStringSubmatch(p.get(rutaCuentaExportar).texto)[1]
	req, _ := http.NewRequest("POST", p.base+"/_cuenta", strings.NewReader(url.Values{"action": {"export"}, "csrf": {csrf}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", p.base)
	for k, v := range p.galleta {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	return req
}

// Una app que se corta a medias corta la descarga: un ZIP que se abre está entero.
func TestExportarAMedias(t *testing.T) {
	i, luis := deLuis(t, "gastos", "leer")
	i.g.apps = map[string]appSpec{
		"gastos": {Name: "gastos", Port: portOf(t, atiende(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"datos":`) }))},
		"leer":   {Name: "leer", Port: appExportable(t, i, "leer")},
	}
	resp, err := http.DefaultTransport.RoundTrip(pideExportar(luis))
	if err == nil {
		defer resp.Body.Close()
		_, err = io.ReadAll(resp.Body)
	}
	if err == nil {
		t.Error("la descarga acaba como si estuviera entera")
	}
	if !i.g.exportando.TryLock() {
		t.Error("no deja hacer otra")
	}
}

// Un móvil que se queda sin cobertura a mitad no puede tener ocupado, para todos, lo de una a
// la vez hasta que se acabe el plazo entero.
func TestExportarSinLeer(t *testing.T) {
	i, luis := deLuis(t, "gastos")
	p := plazosNormales
	p.escritura = 300 * time.Millisecond
	i.g.plazos = &p
	soltada := make(chan struct{})
	i.g.apps = map[string]appSpec{"gastos": {Name: "gastos", Port: portOf(t, atiende(t, func(w http.ResponseWriter, _ *http.Request) {
		defer close(soltada)
		b := make([]byte, 64<<10)
		for err := error(nil); err == nil; _, err = w.Write(b) {
			rand.Read(b) // que no se quede en nada al comprimir
		}
	}))}}
	resp, err := (&http.Transport{}).RoundTrip(pideExportar(luis))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	select {
	case <-soltada:
	case <-time.After(10 * time.Second):
		t.Fatal("quien no lee la deja ocupada")
	}
	i.g.exportando.Lock() // también la pasarela
	defer i.g.exportando.Unlock()
}
