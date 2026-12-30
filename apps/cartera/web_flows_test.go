package cartera

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestWebFlows(t *testing.T) {
	e := newTestApp(t)
	ctx := context.Background()
	if code, _ := e.get("/", ""); code != http.StatusUnauthorized {
		t.Fatalf("sin identidad: %d", code)
	}
	if code, body := e.get("/", "ana"); code != 200 || !strings.Contains(body, "No tienes nada en la cartera") {
		t.Fatalf("resumen vacío: %d", code)
	}
	for _, f := range []string{"app.css", "icon.svg"} {
		if code, _ := e.get("/static/"+f, "ana"); code != 200 {
			t.Fatalf("%s: %d", f, code)
		}
	}

	// Buscar (por POST: lo buscado no va en la URL) y añadir.
	code, _, body := e.post("/buscar", "ana", url.Values{"q": {"btc"}})
	if code != 200 || !strings.Contains(body, `name="ref" value="kraken:XBTEUR"`) {
		t.Fatalf("buscar: %d", code)
	}
	code, loc, _ := e.post("/activos/nuevo", "ana", url.Values{"ref": {"kraken:XBTEUR"}})
	if code != http.StatusSeeOther || !strings.HasPrefix(loc, "/activo/") {
		t.Fatalf("añadir: %d %q", code, loc)
	}
	btc := strings.TrimSuffix(strings.TrimPrefix(loc, "/activo/"), "?ok=anadido")
	if code, _, body = e.post("/activos/nuevo", "ana", url.Values{"ref": {"yahoo:../../x"}}); code != 200 || !strings.Contains(body, "no es válido") {
		t.Fatalf("referencia rara: %d", code)
	}
	if code, body = e.get("/activo/"+btc, "ana"); code != 200 || !strings.Contains(body, "60.000 €") || !strings.Contains(body, `class="line"`) {
		t.Fatalf("ficha: %d", code)
	}

	// Apuntar: con un error, se vuelve al formulario con lo escrito.
	op := url.Values{"tipo": {"compra"}, "activo": {btc}, "fecha": {"2026-10-01"}, "cantidad": {"0,1"}, "precio": {""}, "plataforma": {"kraken"}}
	if code, _, body = e.post("/operacion/nueva", "ana", op); code != 200 || !strings.Contains(body, "Falta el precio") || !strings.Contains(body, `value="0,1"`) {
		t.Fatalf("sin precio: %d", code)
	}
	op.Set("total", "4.000,50")
	if code, loc, _ = e.post("/operacion/nueva", "ana", op); code != http.StatusSeeOther || loc != "/activo/"+btc+"?ok=apuntada#operaciones" {
		t.Fatalf("apuntar: %d %q", code, loc)
	}
	ops, _ := e.svc.store.ops(ctx, "ana")
	if len(ops) != 1 || !near(ops[0].Price, 40005) || ops[0].Platform != "Kraken" || ops[0].Origin != "web" {
		t.Fatalf("guardada: %+v", ops)
	}
	opID := strconv.FormatInt(ops[0].ID, 10)
	if _, body = e.get("/", "ana"); !strings.Contains(body, "6.000,00 €") || !strings.Contains(body, "Posiciones") {
		t.Fatal("el resumen no la cuenta")
	}

	// Editar y borrar (con confirmación).
	op.Set("total", "")
	op.Set("precio", "39000")
	if code, loc, _ = e.post("/operacion/"+opID, "ana", op); code != http.StatusSeeOther || !strings.Contains(loc, "ok=guardado") {
		t.Fatalf("editar: %d %q", code, loc)
	}
	if _, loc, _ = e.post("/operacion/"+opID+"/borrar", "ana", nil); loc != "/operacion/"+opID+"?borrar=1#borrar" {
		t.Fatalf("borrar sin confirmar: %q", loc)
	}
	if _, body = e.get("/operacion/"+opID+"?borrar=1", "ana"); !strings.Contains(body, "¿Borrar esta operación?") {
		t.Fatal("no pide confirmación")
	}

	// Alertas desde la ficha y desde Alertas.
	if code, loc, _ = e.post("/alertas/nueva", "ana", url.Values{"activo": {btc}, "desde": {"ficha"}, "tipo": {"encima"}, "umbral": {"65.000"}, "repetir": {"1"}}); code != http.StatusSeeOther || loc != "/activo/"+btc+"?ok=alerta#alertas" {
		t.Fatalf("alerta: %d %q", code, loc)
	}
	if code, _, body = e.post("/alertas/nueva", "ana", url.Values{"activo": {"0"}, "tipo": {"caida"}, "umbral": {"10"}}); code != 200 || !strings.Contains(body, "solo vale para un activo") {
		t.Fatalf("caída de la cartera: %d", code)
	}
	if _, body = e.get("/alertas", "ana"); !strings.Contains(body, "BTC por encima de 65.000 € (cada vez)") {
		t.Fatal("no sale la alerta")
	}
	// Como ya se cumple (60.000 no, pero el precio sube), salta en cuanto se evalúa.
	e.fm.set(func(f *fakeMarket) { f.kraken["XBTEUR"] = [2]float64{66000, 64000} })
	q, _ := e.svc.market.krakenQuotes(ctx, []string{"XBTEUR"})
	id, _ := strconv.ParseInt(btc, 10, 64)
	e.svc.store.setQuote(ctx, "ana", id, q["XBTEUR"])
	if n, err := e.svc.checkAlerts(ctx, "ana"); err != nil || n != 1 {
		t.Fatalf("alerta al evaluar: %d %v", n, err)
	}

	// Otra persona no ve ni toca nada.
	if _, body = e.get("/activos", "bob"); strings.Contains(body, "/activo/"+btc) || strings.Contains(body, "Lo que tienes") {
		t.Fatal("bob ve los activos de ana")
	}
	alerts, _ := e.svc.store.alerts(ctx, "ana")
	alert := "/alerta/" + strconv.FormatInt(alerts[0].ID, 10)
	for _, p := range []string{"/activo/" + btc, "/operacion/" + opID, alert} {
		if code, _ = e.get(p, "bob"); code != 404 {
			t.Errorf("bob: GET %s = %d", p, code)
		}
	}
	for _, p := range []struct {
		path string
		form url.Values
	}{
		{"/activo/" + btc, url.Values{"nombre": {"robado"}}},
		{"/activo/" + btc + "/borrar", url.Values{"confirmar": {"1"}}},
		{"/operacion/" + opID, op},
		{"/operacion/" + opID + "/borrar", url.Values{"confirmar": {"1"}}},
		{alert + "/borrar", url.Values{"confirmar": {"1"}}},
		{alert + "/activar", url.Values{"on": {"0"}}},
		{"/seguimiento", url.Values{"id": {btc}, "seguir": {"1"}}},
	} {
		if code, _, _ = e.post(p.path, "bob", p.form); code != 404 {
			t.Errorf("bob: POST %s = %d", p.path, code)
		}
	}
	if code, _, _ = e.post("/operacion/nueva", "bob", url.Values{"tipo": {"compra"}, "activo": {btc}, "fecha": {"2026-10-01"}, "cantidad": {"1"}, "precio": {"1"}}); code != 200 {
		t.Errorf("bob apunta en un activo de ana: %d", code)
	}
	if code, _, body = e.post("/api/avisos", "bob", nil); code != 200 || strings.TrimSpace(body) != "[]" {
		t.Errorf("bob recibe avisos de ana: %s", body)
	}
	if ops, _ := e.svc.store.ops(ctx, "ana"); len(ops) != 1 {
		t.Fatal("bob ha cambiado algo")
	}

	// Borrar una alerta, en dos pasos.
	if _, loc, _ = e.post(alert+"/borrar", "ana", nil); loc != alert+"?borrar=1#borrar" {
		t.Fatalf("borrar alerta sin confirmar: %q", loc)
	}
	if code, body = e.get(alert+"?borrar=1", "ana"); code != 200 || !strings.Contains(body, "¿Borrar esta alerta?") {
		t.Fatalf("ficha de la alerta: %d", code)
	}
	if _, loc, _ = e.post(alert+"/borrar", "ana", url.Values{"confirmar": {"1"}}); loc != "/alertas?ok=alerta-borrada" {
		t.Fatalf("borrar alerta: %q", loc)
	}
	if alerts, _ = e.svc.store.alerts(ctx, "ana"); len(alerts) != 0 {
		t.Fatal("la alerta sigue")
	}

	// Borrar de verdad.
	if _, loc, _ = e.post("/operacion/"+opID+"/borrar", "ana", url.Values{"confirmar": {"1"}}); loc != "/activo/"+btc+"?ok=borrado#operaciones" {
		t.Fatalf("borrar: %q", loc)
	}
	if code, _, _ = e.post("/activos/manual", "ana", url.Values{"nombre": {"Fondo de ejemplo"}, "moneda": {"EUR"}, "precio": {"10,5"}, "tipo": {"fondo"}}); code != http.StatusSeeOther {
		t.Fatalf("activo a mano: %d", code)
	}
	if code, _, body = e.post("/activos/manual", "ana", url.Values{"nombre": {"Otro"}, "moneda": {"EURO"}}); code != 200 || !strings.Contains(body, "tres letras") {
		t.Fatalf("moneda mala: %d", code)
	}

	// Seguimiento.
	if _, loc, _ = e.post("/activos/nuevo", "ana", url.Values{"ref": {"coingecko:ejemplo-coin"}, "seguir": {"1"}}); loc != "/seguimiento?ok=siguiendo" {
		t.Fatalf("seguir: %q", loc)
	}
	if _, body = e.get("/seguimiento", "ana"); !strings.Contains(body, "EJC") || !strings.Contains(body, "0,1234 €") {
		t.Fatal("no sale en seguimiento")
	}

	// La pasarela recoge los avisos (una vez); la Agenda, las líneas de hoy.
	code, _, body = e.post("/api/avisos", "ana", nil)
	var list []notice
	json.Unmarshal([]byte(body), &list)
	if code != 200 || len(list) != 1 || list[0].Kind != "cartera" || !strings.Contains(list[0].Text, "BTC ha superado 65.000 €") {
		t.Fatalf("avisos: %d %s", code, body)
	}
	if _, _, body = e.post("/api/avisos", "ana", nil); strings.TrimSpace(body) != "[]" {
		t.Fatalf("avisos repetidos: %s", body)
	}
	call := func(gateway bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/interno/hoy", strings.NewReader(`{"usuario":"ana"}`))
		req.RemoteAddr = "127.0.0.1:5000"
		if gateway {
			req.Header.Set("X-Forwarded-Prefix", "/cartera")
		}
		rec := httptest.NewRecorder()
		(&web{svc: e.svc}).internalToday(rec, req)
		return rec
	}
	if rec := call(true); rec.Code != http.StatusForbidden {
		t.Fatalf("interno por la pasarela: %d", rec.Code)
	}
	if rec := call(false); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"lineas":`) {
		t.Fatalf("interno: %d %s", rec.Code, rec.Body)
	}

	// Borrar el activo, con confirmación.
	if _, loc, _ = e.post("/activo/"+btc+"/borrar", "ana", nil); loc != "/activo/"+btc+"?borrar=1#borrar" {
		t.Fatalf("borrar activo sin confirmar: %q", loc)
	}
	if _, loc, _ = e.post("/activo/"+btc+"/borrar", "ana", url.Values{"confirmar": {"1"}}); loc != "/activos?ok=borrado" {
		t.Fatalf("borrar activo: %q", loc)
	}
}

// TestEditKeepsNumbers: abrir una operación y guardarla sin tocar nada la deja igual.
func TestEditKeepsNumbers(t *testing.T) {
	e := newTestApp(t)
	_, loc, _ := e.post("/activos/nuevo", "ana", url.Values{"ref": {"kraken:XBTEUR"}})
	asset, _, _ := strings.Cut(strings.TrimPrefix(loc, "/activo/"), "?")
	for i, qty := range []float64{1500, 250000, 1234567, 1500.25, 0.125, 0.00012} {
		e.post("/operacion/nueva", "ana", url.Values{"tipo": {"compra"}, "activo": {asset}, "fecha": {"2026-10-01"},
			"cantidad": {strings.ReplaceAll(strconv.FormatFloat(qty, 'f', -1, 64), ".", ",")}, "precio": {"1.250,5"}, "comision": {"1.000"}})
		id := strconv.Itoa(i + 1)
		_, page := e.get("/operacion/"+id, "ana")
		form := url.Values{"tipo": {"compra"}, "activo": {asset}, "fecha": {"2026-10-01"}, "nota": {"solo cambia la nota"}}
		for _, m := range regexp.MustCompile(`name="(cantidad|precio|total|comision)" value="([^"]*)"`).FindAllStringSubmatch(page, -1) {
			form.Set(m[1], m[2])
		}
		form.Del("cambiar") // los botones de los tipos: no se pulsan
		if code, _, _ := e.post("/operacion/"+id, "ana", form); code != http.StatusSeeOther {
			t.Fatalf("%v: %d %v", qty, code, form)
		}
		ops, err := e.svc.store.ops(t.Context(), "ana")
		if err != nil || len(ops) != i+1 {
			t.Fatal(len(ops), err)
		}
		for _, o := range ops {
			if strconv.FormatInt(o.ID, 10) == id && (!near(o.Qty, qty) || !near(o.Price, 1250.5) || !near(o.Fee, 1000) || o.Note == "") {
				t.Errorf("con %v unidades quedan %v a %v, comisión %v (el campo decía %q)", qty, o.Qty, o.Price, o.Fee, form.Get("cantidad"))
			}
		}
	}
}

// TestOpForms: el formulario de cada tipo guarda lo mismo que el de antes, que los pedía
// todos.
func TestOpForms(t *testing.T) {
	e := newTestApp(t)
	_, loc, _ := e.post("/activos/nuevo", "ana", url.Values{"ref": {"kraken:XBTEUR"}})
	asset, _, _ := strings.Cut(strings.TrimPrefix(loc, "/activo/"), "?")
	for _, c := range []struct {
		kind  string
		write map[string]string
		all   url.Values
	}{
		{opBuy, map[string]string{"cantidad": "0,5", "precio": "40.000", "comision": "2"}, url.Values{"cantidad": {"0,5"}, "precio": {"40.000"}, "comision": {"2"}}},
		{opSell, map[string]string{"cantidad": "0,1", "precio": "50.000", "comision": "1"}, url.Values{"cantidad": {"0,1"}, "precio": {"50.000"}, "comision": {"1"}}},
		{opDividend, map[string]string{"total": "12,5", "comision": "2,5"}, url.Values{"total": {"12,5"}, "comision": {"2,5"}}},
		{opReward, map[string]string{"cantidad": "0,01", "precio": "45.000"}, url.Values{"cantidad": {"0,01"}, "precio": {"45.000"}}},
		{opTransfer, map[string]string{"cantidad": "0,2", "plataforma": "Kraken", "destino": "Binance"}, url.Values{"cantidad": {"0,2"}, "plataforma": {"Kraken"}, "destino": {"Binance"}}},
		{opFee, map[string]string{"total": "3"}, url.Values{"total": {"3"}}},
	} {
		_, page := e.get("/operacion/nueva?activo="+asset+"&tipo="+c.kind, "ana")
		form := url.Values{"activo": {asset}}
		for _, m := range regexp.MustCompile(`name="(\w+)" value="([^"]*)"`).FindAllStringSubmatch(page, -1) {
			form.Set(m[1], m[2])
		}
		form.Del("cambiar") // los botones de los tipos: no se pulsan
		for k, v := range c.write {
			if !strings.Contains(page, `name="`+k+`"`) {
				t.Fatalf("%s: no pide %s", c.kind, k)
			}
			form.Set(k, v)
		}
		for k, v := range map[string]string{"tipo": c.kind, "activo": asset, "fecha": form.Get("fecha"), "hora": "", "moneda": "EUR", "plataforma": "Kraken", "nota": ""} {
			if !c.all.Has(k) {
				c.all.Set(k, v)
			}
		}
		for _, f := range []url.Values{form, c.all} {
			if code, loc, _ := e.post("/operacion/nueva", "ana", f); code != http.StatusSeeOther || !strings.Contains(loc, "ok=apuntada") {
				t.Fatalf("%s: %d %q %v", c.kind, code, loc, f)
			}
		}
		ops, err := e.svc.store.ops(t.Context(), "ana")
		if err != nil {
			t.Fatal(err)
		}
		a, b := ops[len(ops)-2], ops[len(ops)-1]
		if a.ID, b.ID = 0, 0; a != b || a.Kind != c.kind {
			t.Errorf("%s: %+v y %+v", c.kind, a, b)
		}
	}
}

// TestKeepsWhatWasTyped: ni cambiar de tipo de operación ni un error borran lo escrito.
func TestKeepsWhatWasTyped(t *testing.T) {
	e := newTestApp(t)
	_, loc, _ := e.post("/activos/nuevo", "ana", url.Values{"ref": {"kraken:XBTEUR"}})
	asset, _, _ := strings.Cut(strings.TrimPrefix(loc, "/activo/"), "?")
	form := url.Values{"tipo": {opBuy}, "cambiar": {opSell}, "activo": {asset}, "cantidad": {"0,37"}, "precio": {"no sé"}, "nota": {"mía"}}
	code, _, page := e.post("/operacion/nueva", "ana", form)
	for _, want := range []string{`name="tipo" value="venta"`, `name="cantidad" value="0,37"`, `name="precio" value="no sé"`, `name="nota" value="mía"`} {
		if code != http.StatusOK || !strings.Contains(page, want) {
			t.Errorf("al cambiar de tipo falta %s (%d)", want, code)
		}
	}
	if ops, err := e.svc.store.ops(t.Context(), "ana"); err != nil || len(ops) != 0 {
		t.Fatalf("cambiar de tipo ha guardado: %d %v", len(ops), err)
	}
	form.Del("cambiar")
	form.Set("precio", "40.000")
	form.Set("fecha", "2026-01-05")
	if code, loc, _ = e.post("/operacion/nueva", "ana", form); code != http.StatusSeeOther {
		t.Fatalf("apuntar: %d %q", code, loc)
	}
	ops, err := e.svc.store.ops(t.Context(), "ana")
	if err != nil || len(ops) != 1 {
		t.Fatal(len(ops), err)
	}
	form.Set("cambiar", opReward)
	path := "/operacion/" + idStr(ops[0].ID)
	if code, _, _ = e.post(path, "ana", form); code != http.StatusOK {
		t.Errorf("cambiar de tipo al editar: %d", code)
	}
	if code, _, _ = e.post(path, "eva", form); code != http.StatusNotFound {
		t.Errorf("la operación de otra persona: %d", code)
	}
	_, _, page = e.post("/activo/"+asset, "ana", url.Values{"nombre": {"Mi oro digital"}, "tipo": {"cripto"}, "isin": {"NOVALE"}, "nota": {"en la caja"}})
	for _, want := range []string{`value="Mi oro digital"`, `value="NOVALE"`, `value="en la caja"`} {
		if !strings.Contains(page, want) {
			t.Errorf("al corregir la ficha falta %s", want)
		}
	}
}
