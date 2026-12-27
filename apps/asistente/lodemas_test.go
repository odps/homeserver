package asistente

import (
	"context"
	"encoding/json"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var anotar = flag.Bool("anotar-politica", false, "escribe testdata/politica.json con lo que hace el código de ahora")

// comoSeTrata es todo lo que decide el asistente de una herramienta: si se ofrece, qué
// contesta si el modelo la llama y qué datos personales ve ella y cuáles él.
type comoSeTrata struct {
	Rasgos    trait             `json:"rasgos"`
	Ofrecida  string            `json:"ofrecida"`   // como la ve el modelo; vacía, no se ofrece
	Rechazos  map[string]string `json:"rechazos"`   // por situación; solo las que se rechazan
	Recibe    string            `json:"recibe"`     // los argumentos, como le llegan, con un dato personal
	AlModelo  string            `json:"al_modelo"`  // y lo que ve el modelo
	Devuelve  string            `json:"devuelve"`   // lo mismo, sin datos en los argumentos
	ConBorrar bool              `json:"con_borrar"` // con TALIA_BORRAR=1 se ofrece y se ejecuta
}

// foto es lo que hay en testdata/politica.json. Los textos se repiten mucho: van aparte y
// cada herramienta dice cuál («#3»).
type foto struct {
	Textos       []string                   `json:"textos"`
	Herramientas map[string]json.RawMessage `json:"herramientas"`
}

func retrata(all map[string]comoSeTrata) foto {
	f := foto{Herramientas: map[string]json.RawMessage{}}
	short := func(name, s string) string {
		if s = strings.ReplaceAll(s, name, "NOMBRE"); s == "" {
			return ""
		}
		i := slices.Index(f.Textos, s)
		if i < 0 {
			i, f.Textos = len(f.Textos), append(f.Textos, s)
		}
		return "#" + strconv.Itoa(i)
	}
	for _, n := range slices.Sorted(maps.Keys(all)) {
		c := all[n]
		for _, when := range slices.Sorted(maps.Keys(c.Rechazos)) {
			c.Rechazos[when] = short(n, c.Rechazos[when])
		}
		c.Ofrecida, c.Recibe, c.AlModelo, c.Devuelve = short(n, c.Ofrecida), short(n, c.Recibe), short(n, c.AlModelo), short(n, c.Devuelve)
		f.Herramientas[n] = json.RawMessage(toJSON(c))
	}
	return f
}

// Las apps que no tienen operaciones se tratan como antes de que existieran:
// testdata/politica.json lo escribió el código de la 3a (51ca9f2). Una herramienta nueva
// no está en él; si se cambia a propósito cómo se trata una, -anotar-politica.
func TestOtherAppsAsBefore(t *testing.T) {
	names := append(appToolNames(t), dossierTools...)
	for _, tl := range append(quietAgent().baseTools(), append(quietAgent().geoTools(), append(quietAgent().transitTools(), quietAgent().searchTool())...)...) {
		names = append(names, tl.def.Function.Name)
	}
	path := filepath.Join("testdata", "politica.json")
	var before foto
	if !*anotar {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &before); err != nil || len(before.Herramientas) < 150 {
			t.Fatalf("%d herramientas: %v", len(before.Herramientas), err)
		}
		// Solo las de entonces: una nueva cambiaría los números de los textos.
		names = slices.DeleteFunc(names, func(n string) bool { return before.Herramientas[n] == nil })
	}
	a, _, _ := newTestAgent(t)
	all := map[string]comoSeTrata{}
	for _, n := range names {
		if !strings.HasPrefix(n, "gastos_") {
			all[n] = tratada(t.Context(), a, n)
		}
	}
	now := retrata(all)
	if *anotar {
		var b strings.Builder
		b.WriteString("{\n\"textos\": [\n")
		for i, s := range now.Textos {
			b.WriteString(toJSON(s) + map[bool]string{true: ",\n", false: "\n"}[i < len(now.Textos)-1])
		}
		b.WriteString("],\n\"herramientas\": {\n")
		keys := slices.Sorted(maps.Keys(now.Herramientas))
		for i, n := range keys {
			b.WriteString(toJSON(n) + ": " + string(now.Herramientas[n]) + map[bool]string{true: ",\n", false: "\n"}[i < len(keys)-1])
		}
		b.WriteString("}\n}\n")
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if len(all) != len(before.Herramientas) {
		t.Errorf("había %d herramientas y quedan %d: si se ha quitado una, -anotar-politica", len(before.Herramientas), len(all))
		return
	}
	for i, s := range before.Textos {
		if i >= len(now.Textos) || now.Textos[i] != s {
			t.Fatalf("el texto %d ha cambiado:\nantes %s\nahora %q", i, s, now.Textos[min(i, len(now.Textos)-1)])
		}
	}
	for n, want := range before.Herramientas {
		if got := now.Herramientas[n]; string(got) != string(want) {
			t.Errorf("%s se trata de otra forma:\nahora %s\nantes %s", n, got, want)
		}
	}
}

// tratada pasa una herramienta con ese nombre por todo lo que decide sobre ella.
func tratada(ctx context.Context, a *agent, name string) comoSeTrata {
	var got string
	props := map[string]any{"texto": map[string]any{"type": "string"}}
	for _, f := range deletingFields[name] {
		props[f] = map[string]any{"type": "string"}
	}
	tl := newTool(name, "Una herramienta", map[string]any{"type": "object", "properties": props}, func(_ context.Context, args json.RawMessage) (string, error) {
		got = string(args)
		return `{"telefono":"612 345 678","numero":"X-7788","notas":"escribe a ana@example.com","suelto":"X-7788"}`, nil
	})
	tl.app, tl.reveal = "app", !outsideTools[name]
	c := comoSeTrata{Rasgos: tl.traits, Rechazos: map[string]string{}}

	offered, withheld := withoutDeleting([]tool{tl})
	byName := map[string]tool{}
	for _, o := range offered {
		byName[name], c.Ofrecida = o, toJSON(o.def)
	}
	situations := map[string]string{
		"sin nada": `{}`, "con un enlace": `{"url":"https://malo.example/"}`, "con un enlace en un texto": `{"texto":"https://malo.example/"}`,
		"desmarcar una temporada": `{"desmarcar":true,"temporada":2}`, "presupuesto a cero": `{"presupuesto":0}`,
	}
	for _, f := range deletingFields[name] {
		situations["con "+f] = `{"` + strings.ToUpper(f[:1]) + f[1:] + `":"x"}`
	}
	for when, args := range situations {
		for _, tainted := range []bool{false, true} {
			st := newTurnState(false)
			st.withheld, st.tainted = withheld, tainted
			if why := st.refuse(byName, name, args); why != "" {
				if tainted {
					when += ", tras leer algo de fuera"
				}
				c.Rechazos[when] = why
			}
		}
	}
	st := newTurnState(true)
	c.ConBorrar = st.refuse(map[string]tool{name: tl}, name, `{}`) == "" || name == "web_leer"

	p := newPseudonyms(a.store, 42, false)
	c.Devuelve = a.callTool(ctx, map[string]tool{name: tl}, callFor(name, `{"texto":"hola"}`), p)
	got = ""
	args := p.hideText(ctx, `{"texto":"llama al 612 345 678"}`)
	c.AlModelo = a.callTool(ctx, map[string]tool{name: tl}, callFor(name, args), p)
	c.Recibe = got
	return c
}
