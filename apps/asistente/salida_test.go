package asistente

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

// Datos inventados: solo cumplen las cifras de control.
const (
	fakePhone = "612 345 678"
	fakeAddr  = "Calle Pez 3, 28013 Madrid"
	fakeDoc   = "PAA000123"
)

// echoTool es una herramienta que apunta lo que recibe.
func echoTool(name, app string, reveal bool, got *[]string) tool {
	t := newTool(name, "x", map[string]any{"type": "object"}, func(_ context.Context, args json.RawMessage) (string, error) {
		*got = append(*got, string(args))
		return string(args), nil
	})
	t.app, t.reveal = app, reveal
	return t
}

func callFor(name, args string) toolCall {
	c := toolCall{ID: "c1", Type: "function"}
	c.Function.Name, c.Function.Arguments = name, args
	return c
}

func toolsByName(tools ...tool) map[string]tool {
	m := map[string]tool{}
	for _, t := range tools {
		m[t.def.Function.Name] = t
	}
	return m
}

// newLabels es una conversación en la que el modelo ya conoce TEL_1, DIR_1 y
// DOC_1.
func newLabels(t *testing.T, a *agent) *pseudonyms {
	t.Helper()
	ctx := context.Background()
	p := newPseudonyms(a.store, 42, false)
	out := p.hideJSON(ctx, toJSON(map[string]string{"telefono": fakePhone, "lugar": fakeAddr, "numero": fakeDoc}))
	for _, l := range []string{"«TEL_1»", "«DIR_1:Madrid»", "«DOC_1»"} {
		if !strings.Contains(out, l) {
			t.Fatalf("falta %s: %s", l, out)
		}
	}
	return p
}

// Una etiqueta no sale a internet: ni con el dato real ni tal cual.
func TestLabelsStayInside(t *testing.T) {
	a, _, c := newTestAgent(t)
	ctx := context.Background()
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.String())
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"web":{"results":[{"title":"x","url":"https://example.com/","description":"y"}]}}`))
	}))
	defer srv.Close()
	a.web = newWebClient(true)
	a.web.braveURL = srv.URL
	c.BraveKey = "clave"
	a.config.Store(&c)
	p := newLabels(t, a)

	tools := toolsByName(a.builtinTools()...)
	for _, tc := range []struct {
		name, tool, args string
		refused          bool
	}{
		{"etiqueta en la dirección", "web_leer", toJSON(map[string]string{"url": srv.URL + "/?t=«TEL_1»"}), true},
		{"sin comillas", "web_leer", toJSON(map[string]string{"url": srv.URL + "/?t=TEL_1"}), true},
		{"codificada", "web_leer", toJSON(map[string]string{"url": srv.URL + "/?t=" + url.QueryEscape("«TEL_1»")}), true},
		{"codificada dos veces", "web_leer", toJSON(map[string]string{"url": srv.URL + "/?t=" + url.QueryEscape(url.QueryEscape("«DIR_1:Madrid»"))}), true},
		{"escapes de JSON", "web_leer", strings.ReplaceAll(toJSON(map[string]string{"url": srv.URL + "/?t=«TEL_1»"}), "«", `\u00ab`), true},
		{"en la búsqueda", "web_buscar", `{"consulta":"de quién es «TEL_1»"}`, true},
		{"documento", "web_buscar", `{"consulta":"«DOC_1»"}`, true},
		{"el dato leído en una foto", "web_buscar", `{"consulta":"teléfono 612345678"}`, true},
		{"la dirección a mano", "web_buscar", toJSON(map[string]string{"consulta": "qué hay en " + fakeAddr}), true},
		{"sitios cerca", "lugares_cerca", `{"que":"«DIR_1:Madrid»"}`, true},
		{"el tiempo", "tiempo", `{"lugar":"«DIR_1:Madrid»"}`, true},
		{"parada", "bus_llegadas", `{"parada":"«TEL_1»"}`, true},
		{"codificada tres veces", "web_leer", toJSON(map[string]string{"url": srv.URL + "/?t=" + url.QueryEscape(url.QueryEscape(url.QueryEscape("«TEL_1»")))}), true},
		{"con un % suelto detrás", "web_leer", toJSON(map[string]string{"url": srv.URL + "/?d=" + url.QueryEscape(fakeAddr) + "&p=100%"}), true},
		{"con un % suelto delante", "web_leer", toJSON(map[string]string{"url": srv.URL + "/?p=100%&d=%36%31%32345678"}), true},
		{"% suelto sin datos", "web_leer", toJSON(map[string]string{"url": srv.URL + "/?p=100%&d=%36%31+hola"}), false},
		{"un ISIN", "web_buscar", `{"consulta":"dividendo de DE0007164600 y IE0032126645"}`, false},
		{"normal", "web_leer", toJSON(map[string]string{"url": srv.URL + "/hotel_1/DOC_77.html?dia=2026-12-24"}), false},
		{"búsqueda normal", "web_buscar", `{"consulta":"farmacias de guardia en Madrid 24/12/2026"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked = nil
			if _, ok := tools[tc.tool]; !ok {
				t.Fatalf("no existe %s", tc.tool)
			}
			out := a.callTool(ctx, tools, callFor(tc.tool, tc.args), p)
			if tc.refused != strings.Contains(out, "No se ha llamado") || tc.refused != (len(asked) == 0) {
				t.Fatalf("rechazada=%v, peticiones %q: %s", !tc.refused, asked, out)
			}
			for _, leak := range []string{"612", "Pez", fakeDoc} {
				if strings.Contains(strings.Join(asked, " ")+out, leak) {
					t.Fatalf("sale %q: %q %s", leak, asked, out)
				}
			}
		})
	}
}

// Las herramientas de las apps reciben el dato real, salvo las que preguntan
// fuera; y ninguna, metido dentro de una dirección que vaya a abrir.
func TestRevealOnlyForOwnApps(t *testing.T) {
	a, _, _ := newTestAgent(t)
	ctx := context.Background()
	p := newLabels(t, a)
	for _, tc := range []struct{ tool, args, want string }{ // want vacío: rechazada
		{"contactos_guardar", `{"telefonos":["«TEL_1»"],"nota":"vive en DIR_1"}`, `{"nota":"vive en ` + fakeAddr + `","telefonos":["` + fakePhone + `"]}`},
		{"papeles_guardar", `{"numero":"«DOC_1»","id":9007199254740993}`, `{"id":9007199254740993,"numero":"` + fakeDoc + `"}`},
		{"dossier_profile_basics_update", `{"nota":"https://x.es/ y «TEL_1»"}`, `{"nota":"https://x.es/ y ` + fakePhone + `"}`},
		{"agenda_crear_evento", `{"descripcion":"https://reunion.example/j/«TEL_1»"}`, `{"descripcion":"https://reunion.example/j/` + fakePhone + `"}`},
		{"save_application", `{"posting_url":"https://x.es/?t=«TEL_1»"}`, ""},
		{"dossier_notification_channel_save", `{"config":{"url":"https://x.es/«TEL_1»"}}`, ""},
		{"leer_guardar", `{"url":"https://x.es/?t=«TEL_1»"}`, ""},
		{"noticias_interes_anadir", `{"nombre":"x","busqueda":"«DIR_1:Madrid»"}`, ""},
		{"leer_guardar", `{"url":"https://x.es/articulo"}`, `{"url":"https://x.es/articulo"}`},
		{"cartera_precio", `{"consulta":"«TEL_1»"}`, ""},
		{"cartera_precio", `{"consulta":"FR0000120271"}`, `{"consulta":"FR0000120271"}`},
		// Lo que la app guarda y manda fuera después; el resto de la llamada, no.
		{"agenda_ajustes_cambiar", `{"ciudad_tiempo":"«DIR_1:Madrid»"}`, ""},
		{"agenda_ajustes_cambiar", toJSON(map[string]string{"ciudad_tiempo": fakeAddr}), ""},
		{"agenda_ajustes_cambiar", `{"casa":"«DIR_1:Madrid»","ciudad_tiempo":"Madrid"}`, `{"casa":"` + fakeAddr + `","ciudad_tiempo":"Madrid"}`},
		{"dossier_agent_search_save", `{"keywords":"diseño","place":"«DIR_1:Madrid»"}`, ""},
		{"dossier_agent_search_save", `{"Place":"«DIR_1:Madrid»"}`, ""},
		{"dossier_notification_channel_save", `{"type":"NTFY","config":{"server":"https://x.es/«TEL_1»"}}`, ""},
		{"dossier_notification_channel_save", `{"type":"EMAIL","config":{"to":"«TEL_1»"}}`, `{"config":{"to":"` + fakePhone + `"},"type":"EMAIL"}`},
		{"noticias_ajustes_cambiar", `{"anadir_subforos":["golang","«TEL_1»"]}`, ""},
		{"cartera_seguimiento", `{"anadir":"gecko:«TEL_1»"}`, ""},
		{"cartera_apuntar", `{"activo":"yahoo:TEL_1"}`, ""},
		{"cartera_apuntar", `{"activo":"kraken:XBTEUR","nota":"con «TEL_1»","precio":64321.1234}`, `{"activo":"kraken:XBTEUR","nota":"con ` + fakePhone + `","precio":64321.1234}`},
	} {
		var got []string
		tools := toolsByName(echoTool(tc.tool, "app", !outsideTools[tc.tool], &got))
		out := a.callTool(ctx, tools, callFor(tc.tool, tc.args), p)
		if tc.want == "" {
			if len(got) != 0 || !strings.Contains(out, "No se ha llamado") {
				t.Errorf("%s: se ha llamado con %q: %s", tc.tool, got, out)
			}
			continue
		}
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: recibe %q, quería %q", tc.tool, got, tc.want)
		}
		// Lo que repite la herramienta vuelve oculto, también la dirección
		// dentro de un texto.
		for _, leak := range []string{"612", "Pez", fakeDoc} {
			if strings.Contains(out, leak) {
				t.Errorf("%s: al modelo le vuelve %q: %s", tc.tool, leak, out)
			}
		}
	}
	// Las de las apps se marcan al descubrirlas.
	a.refresh(ctx, true)
	outsideTools["libros_leyendo"] = true
	defer delete(outsideTools, "libros_leyendo")
	list, _ := a.apps.tools(ctx, []string{"libros"}, "hs_token")
	byName := toolsByName(list...)
	if byName["libros_leyendo"].reveal || !byName["contactos_buscar"].reveal {
		t.Error("las herramientas de las apps no llevan bien quién recibe los datos")
	}
	if tools := toolsByName(a.builtinTools()...); !tools["notas_guardar"].reveal || !tools["como_llegar"].reveal || tools["web_leer"].reveal {
		t.Error("las herramientas propias no llevan bien quién recibe los datos")
	}
}

// Un resultado de 30 KB se oculta entero y después se recorta.
func TestHideBeforeCut(t *testing.T) {
	a, _, _ := newTestAgent(t)
	ctx := context.Background()
	p := newPseudonyms(a.store, 42, false)
	var list []map[string]string
	for i := range 300 {
		list = append(list, map[string]string{"nombre": fmt.Sprintf("Persona %d", i), "lugar": fmt.Sprintf("Avenida Inventada %d, 28013 Madrid", i),
			"cumpleanos": fmt.Sprintf("19%02d-05-17", i%100), "telefono": fmt.Sprintf("6%08d", i), "numero": fmt.Sprintf("REF%04d", i)})
	}
	full := toJSON(map[string]any{"elementos": list})
	if len(full) < 30000 {
		t.Fatalf("resultado corto: %d", len(full))
	}
	big := newTool("contactos_buscar", "x", nil, func(context.Context, json.RawMessage) (string, error) { return full, nil })
	out := a.callTool(ctx, toolsByName(big), callFor("contactos_buscar", "{}"), p)
	if n := utf8.RuneCountInString(out); !utf8.ValidString(out) || n > maxToolResult+20 || n < maxToolResult-300 || !strings.HasSuffix(out, "…(recortado)") {
		t.Fatalf("recorte: %d letras, termina en %q", n, out[len(out)-60:])
	}
	for _, leak := range []string{"Inventada", "-05-17", `"6000`, "REF0"} {
		if strings.Contains(out, leak) {
			t.Errorf("al modelo le llega %q", leak)
		}
	}
	if !strings.Contains(out, "Persona 1") || strings.Count(out, "«") != strings.Count(out, "»") {
		t.Errorf("falta contenido o hay una etiqueta partida: %s", out[len(out)-200:])
	}
}

func TestCutClean(t *testing.T) {
	for _, tc := range []struct {
		in   string
		max  int
		want string
	}{
		{"corto", 10, "corto"},
		{"añ ñandú", 5, "añ "},
		{"¡¡¡¡¡", 3, "¡¡¡"},
		{"llama a «TEL_12» ya", 13, "llama a "},
		{"llama a «TEL_12» ya", 16, "llama a «TEL_12»"},
		{"llama a TEL_12 ya", 13, "llama a "},
		{"en «DIR_2:San Sebastián» hoy", 15, "en "},
		{"el 612 345 678, sí", 10, "el "},
		{"a ana@example.com va", 9, "a "},
		{"IBAN ES91 2100 0418 4502 0005 1332", 20, "IBAN "},
	} {
		if got := cutClean(tc.in, tc.max); got != tc.want {
			t.Errorf("cutClean(%q, %d) = %q, quería %q", tc.in, tc.max, got, tc.want)
		}
	}
}

// DOC de ida y vuelta: la persona ve el número, no la etiqueta.
func TestDocRoundTrip(t *testing.T) {
	a, _, c := newTestAgent(t)
	ctx := context.Background()
	newLabels(t, a)
	p := newPseudonyms(a.store, 42, false) // otro mensaje: sale de la base
	if got := p.reveal(ctx, "Tu pasaporte es «DOC_1» (DOC_1)."); got != "Tu pasaporte es "+fakeDoc+" ("+fakeDoc+")." {
		t.Fatalf("la persona ve %q", got)
	}
	// Todo tipo de etiqueta que se pone se sabe quitar, y el modelo lo conoce.
	kinds := map[string]bool{"IBAN": true, "TARJETA": true, "DNI": true, "MATRICULA": true}
	for _, k := range piiFields {
		kinds[k] = true
	}
	for k := range kinds {
		tag := p.tag(ctx, k, "valor 1234567, Madrid")
		if !reHidden().MatchString(tag) || p.reveal(ctx, tag) != "valor 1234567, Madrid" {
			t.Errorf("%s no se revela: %s", k, tag)
		}
	}
	if !strings.Contains(systemPrompt(c, a.toolsAt), "«DOC_1»") {
		t.Error("el modelo no sabe qué es DOC_1")
	}
	// El número de una parada de bus no es un documento.
	stop := newTool("paradas_cerca", "x", nil, func(context.Context, json.RawMessage) (string, error) {
		return `{"bus":[{"numero":"1234"}]}`, nil
	}).open()
	if out := a.callTool(ctx, toolsByName(stop), callFor("paradas_cerca", "{}"), p); !strings.Contains(out, `"numero":"1234"`) {
		t.Errorf("parada: %s", out)
	}
	for _, n := range []string{"bus_llegadas", "metro_llegadas", "paradas_cerca"} {
		if !toolsByName(a.builtinTools()...)[n].public {
			t.Errorf("%s: el número de la parada se oculta", n)
		}
	}
}

// Casos que se escapaban por la forma de buscar los números.
func TestHideTextShapes(t *testing.T) {
	ctx := context.Background()
	hide := func(s string) string { return newPseudonyms(store{}, 0, true).hideText(ctx, s) }
	for in, want := range map[string]string{
		"son 5 612 345 678":                     "son 5 «TEL_1»",
		"612345678 913334455":                   "«TEL_1» «TEL_2»",
		"TEL_1 612345678":                       "TEL_1 «TEL_1»",
		"+34 612 345 678 612 345 679":           "«TEL_1» «TEL_2»",
		"ES91 2100 0418 4502 0005 1332 BBVA":    "«IBAN_1» BBVA",
		"es91-2100-0418-4502-0005-1332":         "«IBAN_1»",
		"pin 1234 4111 1111 1111 1111 y 5":      "pin 1234 «TARJETA_1» y 5",
		"dni 12345678z, 12.345.678-Z":           "dni «DNI_1», «DNI_1»",
		"https://x.es/baja?e=ana%40example.com": "https://x.es/baja?e=«EMAIL_1»",
		"peña@example.com":                      "«EMAIL_1»",
		"«TEL_1:612345678»":                     "«TEL_1:«TEL_1»»",
		"«TEL_7» y «DIR_2:Madrid»":              "«TEL_7» y «DIR_2:Madrid»",
		"DE0007164600 612345678":                "DE0007164600 «TEL_1»",
		"XX0007164600":                          "XX«TEL_1»", // la cifra de control no cuadra
		// Lo que no es un dato se queda.
		"DE0007164600, IE0032126645 5":          "DE0007164600, IE0032126645 5",
		"isin=FR0000120271&x=nl0010273215":      "isin=FR0000120271&x=nl0010273215",
		"ISBN 978-84-376-0494-7":                "ISBN 978-84-376-0494-7",
		"el 2026-12-24 de 17:30 a 19:00":        "el 2026-12-24 de 17:30 a 19:00",
		"1.250.000 € y pedido 12345678 a las 5": "1.250.000 € y pedido 12345678 a las 5",
	} {
		if got := hide(in); got != want {
			t.Errorf("%q → %q, quería %q", in, got, want)
		}
	}
	for addr, want := range map[string]string{
		"Calle Pez 3, 28013 Madrid": "Madrid", "Calle Luna 5, Sevilla": "Sevilla", "Madrid, Calle Mayor 3": "", "3, Calle Mayor": "",
		"C/ Pez 3, ana@example.com": "", "C/ Pez 3, piso 2 B": "", "C/ Pez 3, 612345678": "", "Sin comas 3": "",
	} {
		if got := cityHint(addr); got != want {
			t.Errorf("pista de %q: %q, quería %q", addr, got, want)
		}
	}
}

// secrets fabrica datos personales inventados de cada tipo.
func secrets(r *rand.Rand) (free, fields map[string]string) {
	n := func(digits int) string {
		b := make([]byte, digits)
		for i := range b {
			b[i] = byte('0' + r.IntN(10))
		}
		return string(b)
	}
	pick := func(l ...string) string { return l[r.IntN(len(l))] }
	word := func() string { return pick("zarzal", "quejigo", "brezo", "tomillo", "albahaca") + n(3) }
	first := string("6789"[r.IntN(4)])
	phone := pick(first+n(8), first+n(2)+" "+n(3)+" "+n(3), first+n(2)+" "+n(2)+" "+n(2)+" "+n(2), "+34 "+first+n(2)+" "+n(3)+" "+n(3), "0034"+first+n(8), "+44 20 "+n(4)+" "+n(4))
	card := "4" + n(14)
	for d := range 10 {
		if c := card + fmt.Sprint(d); luhn(c) {
			card = c
			break
		}
	}
	if r.IntN(2) == 0 {
		card = card[:4] + " " + card[4:8] + " " + card[8:12] + " " + card[12:]
	}
	account := n(20)
	iban := ""
	for d := range 100 {
		if s := fmt.Sprintf("ES%02d%s", d, account); d > 1 && validIBAN(s) {
			iban = s
			break
		}
	}
	dni := ""
	num := n(8)
	for _, l := range "TRWAGMYFPDXBNJZSQVHLCKE" {
		if validDNI(num + string(l)) {
			dni = num + string(l)
		}
	}
	free = map[string]string{"TEL": phone, "EMAIL": word() + "." + word() + "@" + pick("example.com", "correo.example.org"), "IBAN": iban, "TARJETA": card, "DNI": dni,
		"ENLACE": "https://www.google.com/maps/search/?api=1&query=" + word()}
	fields = map[string]string{"lugar": "Calle " + word() + " " + n(2) + ", " + pick("28013 Madrid", "Sevilla", "A Coruña"),
		"numero": "REF" + n(7), "cumpleanos": "19" + n(2) + "-0" + pick("1", "5", "9") + "-1" + n(1), "linkedin": "https://perfil.example/in/" + word()}
	return free, fields
}

// checkNoLeak comprueba lo que se le manda al modelo y a internet a partir de
// un texto con esos datos.
func checkNoLeak(t *testing.T, a *agent, noise string, r *rand.Rand) {
	t.Helper()
	ctx := context.Background()
	p := newPseudonyms(store{}, 0, true)
	free, fields := secrets(r)
	sep := []string{" ", ", ", "\n", ": ", " 5 ", " («", "» "}
	text := noise
	var all []string
	for _, k := range []string{"TEL", "EMAIL", "IBAN", "TARJETA", "DNI", "ENLACE"} {
		text += sep[r.IntN(len(sep))] + free[k] + sep[r.IntN(len(sep))] + noise
		all = append(all, free[k])
	}
	for _, v := range fields { // también en un texto que se mira antes que su campo
		text += " — " + v
	}
	item := map[string]any{"titulo": noise, "texto": text, "anidado": toJSON(map[string]any{"direccion": fields["lugar"]})}
	for k, v := range fields {
		item[k] = v
		all = append(all, v)
	}
	leak := func(where, s string) {
		t.Helper()
		// El JSON del modelo lleva escapes: se mira también sin ellos.
		var plain []string
		json.Unmarshal([]byte("["+toJSON(s)+"]"), &plain)
		for _, v := range all {
			if strings.Contains(s, v) || strings.Contains(s, strings.Trim(toJSON(v), `"`)) {
				t.Fatalf("%s: sale %q\ntexto: %q\nsale: %q", where, v, text, s)
			}
		}
	}

	hidden := p.hideJSON(ctx, toJSON(map[string]any{"elementos": []any{item, item}}))
	leak("resultado", hidden)
	leak("mensaje", p.hideText(ctx, text)) // las direcciones ya se conocen
	hidden = p.hideJSON(ctx, hidden)       // la segunda vez ya se conocen todos los datos
	if again := p.hideJSON(ctx, hidden); again != hidden {
		t.Fatalf("ocultar dos veces no es lo mismo:\n%q\n%q", hidden, again)
	}
	// Recortado por cualquier sitio, ni etiquetas a medias ni otras distintas.
	for range 20 {
		cut := cutClean(hidden, r.IntN(utf8.RuneCountInString(hidden)+1))
		if !strings.HasPrefix(hidden, cut) || !utf8.ValidString(cut) {
			t.Fatalf("recorte: %q", cut)
		}
		if labels, full := reLabel().FindAllString(cut, -1), reLabel().FindAllString(hidden, -1); len(labels) > len(full) || strings.Join(labels, "") != strings.Join(full[:len(labels)], "") {
			t.Fatalf("etiqueta partida: %q", cut[max(0, len(cut)-60):])
		}
	}
	// El modelo intenta sacar cada etiqueta, y el dato, por internet.
	var out []string
	tools := toolsByName(echoTool("web_leer", "", false, &out), echoTool("web_buscar", "", false, &out), echoTool("notas_guardar", "", true, &out))
	for _, l := range append(reHidden().FindAllString(hidden, -1), all...) {
		for _, args := range []string{toJSON(map[string]string{"url": "https://x.example/?d=" + url.QueryEscape(l)}), toJSON(map[string]string{"url": "https://x.example/" + l}),
			toJSON(map[string]string{"consulta": noise + " " + l + " " + noise})} {
			if res := a.callTool(ctx, tools, callFor("web_leer", args), p); len(out) != 0 {
				t.Fatalf("sale a internet %q (%s): %s", out, l, res)
			}
		}
	}
	// A la herramienta propia le llega el dato, y lo que repite vuelve oculto.
	res := a.callTool(ctx, tools, callFor("notas_guardar", toJSON(map[string]string{"texto": p.tag(ctx, "DIR", fields["lugar"]) + " y " + p.tag(ctx, "TEL", free["TEL"])})), p)
	if len(out) != 1 || !strings.Contains(out[0], fields["lugar"]) || !strings.Contains(out[0], free["TEL"]) {
		t.Fatalf("a la nota no le llega el dato: %q", out)
	}
	leak("eco de la nota", res)
}

func quietAgent() *agent {
	return &agent{log: slog.New(slog.DiscardHandler)}
}

func TestNoValueSurvives(t *testing.T) {
	noises := []string{"", "hola", "pago de 1.250,50 € el 2026-12-24 a las 17:30", "«", "x»", "TEL_1", "«TEL_1", "«DIR_1:", "{\"a\":1}", "[foto]", "a\\\"b", "ñandú 7", "+", "(", "00", "3 -"}
	for seed := range uint64(400) {
		r := rand.New(rand.NewPCG(seed, 1))
		checkNoLeak(t, quietAgent(), noises[r.IntN(len(noises))], r)
	}
}

func FuzzNoValueSurvives(f *testing.F) {
	for _, s := range []string{"", "hola", "«TEL_1»", "12", "+34", "a@", "https://", "\\u00ab", "ES91 2100"} {
		f.Add(s, uint64(1))
	}
	f.Fuzz(func(t *testing.T, noise string, seed uint64) {
		// Un texto pegado puede formar otro número con los datos («3 612…»); lo
		// que se comprueba es que rodearlos de cualquier cosa no los destapa.
		if !utf8.ValidString(noise) || len(noise) > 200 {
			t.Skip()
		}
		checkNoLeak(t, quietAgent(), noise, rand.New(rand.NewPCG(seed, 2)))
	})
}

// Por el camino de siempre: conversación, botones, historial y registro.
func TestNoLeakThroughConversation(t *testing.T) {
	a, tgf, c := newTestAgent(t)
	ctx := context.Background()
	var logged bytes.Buffer
	a.log = slog.New(slog.NewTextHandler(&logged, nil))
	p := newLabels(t, a)
	tg := a.tg(c)

	// El botón enseña el dato, pero lo que vuelve al pulsarlo es la etiqueta.
	_, opts := splitButtons("¿A cuál?\n[[botones: Ir a «DIR_1:Madrid» | Llamar al fijo de la oficina nueva: «TEL_1»]]")
	if len(opts) != 2 || strings.Contains(opts[1], "TEL") {
		t.Fatalf("opciones: %q", opts)
	}
	asks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.Write([]byte(`{"data":[{"id":"openai/gpt-oss-120b"}]}`))
			return
		}
		// Contesta también con un dato en claro, como si lo leyera en una foto.
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"¿A cuál? Pone 612 345 678.\n[[botones: Ir a «DIR_1:Madrid» | No]]"}}]}`))
	}))
	defer asks.Close()
	other := c
	other.BaseURL = asks.URL
	a.config.Store(&other)
	a.refresh(ctx, true)
	a.respond(ctx, tg, other, 42, "¿adónde voy?", nil)
	a.config.Store(&c)
	markup := toJSON(tgf.markup[len(tgf.markup)-1])
	if !strings.Contains(markup, `"text":"Ir a `+fakeAddr) || !strings.Contains(markup, `"callback_data":"b:Ir a «DIR_1:Madrid»"`) {
		t.Fatalf("botones: %s", markup)
	}
	llmSaw.Reset()
	a.refresh(ctx, true)
	a.pressed(ctx, tg, c, &tgCallback{ID: "q", From: tgUser{ID: 42}, Data: "b:Ir a «DIR_1:Madrid»", Message: msg(42, "")})
	if !strings.Contains(strings.Join(tgf.sent, "|"), "👉 Ir a "+fakeAddr) {
		t.Fatalf("la persona no ve lo que ha pulsado: %q", tgf.sent)
	}

	// El nombre de un PDF, ni al modelo ni al historial.
	tgf.files = map[string][]byte{"doc.pdf": []byte("%PDF-1.4")}
	m := msg(42, "")
	m.Document = &tgFileRef{FileID: "doc.pdf", FileName: "DNI_12345678Z.pdf", MimeType: "application/pdf"}
	a.handle(ctx, tg, c, m)
	// Una nota guardada en otra conversación con una dirección ya conocida.
	if _, err := a.store.addNote(ctx, "fontanero en "+fakeAddr); err != nil {
		t.Fatal(err)
	}
	later := newPseudonyms(a.store, 42, false)
	notes := a.callTool(ctx, toolsByName(a.builtinTools()...), callFor("notas_buscar", `{"texto":"fontanero"}`), later)
	h, err := a.store.history(ctx, 42, 30)
	if err != nil || len(h) < 4 {
		t.Fatalf("historial: %v %+v", err, h)
	}
	for _, leak := range []string{"Pez", "612 345", "12345678Z"} {
		if strings.Contains(llmSaw.String(), leak) {
			t.Errorf("al modelo le llega %q", leak)
		}
		if strings.Contains(fmt.Sprint(h), leak) {
			t.Errorf("el historial guarda %q", leak)
		}
		if strings.Contains(notes, leak) {
			t.Errorf("la nota enseña %q: %s", leak, notes)
		}
	}

	// Un error de la app vuelve oculto y no se registra su texto.
	fails := newTool("contactos_buscar", "x", nil, func(_ context.Context, raw json.RawMessage) (string, error) {
		return "", errors.New("no encuentro a nadie en " + string(raw))
	}).own()
	out := a.callTool(ctx, toolsByName(fails), callFor("contactos_buscar", `{"texto":"«DIR_1:Madrid» y «TEL_1»"}`), p)
	if !strings.Contains(out, "no encuentro") || !strings.Contains(logged.String(), "contactos_buscar") {
		t.Fatalf("error: %s\n%s", out, logged.String())
	}
	for _, leak := range []string{"Pez", "612"} {
		if strings.Contains(out, leak) || strings.Contains(logged.String(), leak) {
			t.Errorf("el error enseña %q:\n%s\n%s", leak, out, logged.String())
		}
	}
}

// El proveedor puede repetir en su error trozos de lo que se le manda: no van
// al registro ni a la app que pidió el resumen (que lo registra).
func TestProviderErrorsWithoutText(t *testing.T) {
	a, _, c := newTestAgent(t)
	ctx := context.Background()
	a.refresh(ctx, true)
	var logged bytes.Buffer
	a.log = slog.New(slog.NewTextHandler(&logged, nil))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		w.Write([]byte(`{"error":{"message":"no vale: «cita con Lucía»"}}`))
	}))
	defer srv.Close()
	c.BaseURL = srv.URL
	a.config.Store(&c)
	a.respond(ctx, a.tg(c), c, 42, "cita con Lucía", nil)
	req := httptest.NewRequest("POST", "/interno/resumir", strings.NewReader(`{"prompt":"cita con Lucía"}`))
	_, err := a.summarize(req, "cita con Lucía")
	if err == nil || strings.Contains(err.Error(), "Lucía") || !strings.Contains(err.Error(), "422") {
		t.Errorf("a la otra app: %v", err)
	}
	if strings.Contains(logged.String(), "Lucía") || !strings.Contains(logged.String(), "422") {
		t.Errorf("registro: %s", logged.String())
	}
}
