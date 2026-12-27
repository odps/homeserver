package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// hs openapi escribe la descripción de la API de cada app que la tiene (App.API), o la
// compara con la de otra versión. No abre la base, ni la configuración, ni la red.
//
//	go run ./cmd/hs openapi -w api/openapi        un <app>.json por app
//	go run ./cmd/hs openapi -contra <carpeta>     sale con 1 si algo de allí se ha perdido
//
// Está en cmd/hs porque es quien sabe qué apps hay. Importar aquí una app, o platform/ops,
// cambiaría la huella de todos los programas (cmd/release/builds.go).

func openAPI(args []string) (func() int, error) {
	fs := flag.NewFlagSet("hs openapi", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	to, against := fs.String("w", "", ""), fs.String("contra", "", "")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 || (*to == "") == (*against == "") {
		return nil, errors.New("es -w <carpeta> o -contra <carpeta>")
	}
	return func() int {
		docs, err := describeAll()
		if err == nil && *to != "" {
			err = writeAll(*to, docs)
		}
		if err == nil && *against != "" {
			var lost []string
			if lost, err = compareAll(*against, docs); err == nil && len(lost) > 0 {
				err = fmt.Errorf("rompe a quien ya usa la API:\n  %s", strings.Join(lost, "\n  "))
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "hs openapi:", err)
			return 1
		}
		return 0
	}, nil
}

// describeAll es la descripción de cada app que tiene API, por su nombre.
func describeAll() (map[string][]byte, error) {
	docs := map[string][]byte{}
	for name, spec := range apps {
		describe := spec().API
		if describe == nil {
			continue
		}
		b, err := describe()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		docs[name] = b
	}
	return docs, nil
}

func writeAll(dir string, docs map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, b := range docs {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func compareAll(dir string, docs map[string][]byte) (lost []string, err error) {
	if _, err := os.Stat(dir); err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		old, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		if docs[name] == nil {
			lost = append(lost, name+": ya no tiene API")
			continue
		}
		l, err := incompatible(old, docs[name])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, s := range l {
			lost = append(lost, name+": "+s)
		}
	}
	return lost, nil
}

// incompatible dice qué de old ya no se puede hacer con now. Lo que se añade no rompe, salvo que
// quien no lo conoce pierda algo:
//   - en lo que se manda, un campo que ahora hace falta, y uno nuevo en un «update» que no
//     admite null: allí lo que no viene se vacía, y un cliente viejo lo borraría sin saberlo;
//   - en lo que se recibe, uno que ya no viene siempre, o que ahora puede venir null.
func incompatible(old, now []byte) ([]string, error) {
	var a, b openDoc
	if err := errors.Join(json.Unmarshal(old, &a.raw), json.Unmarshal(now, &b.raw)); err != nil {
		return nil, err
	}
	var lost []string
	say := func(where, what string) { lost = append(lost, where+": "+what) }
	paths := asMap(a.raw["paths"])
	if len(paths) == 0 {
		return nil, errors.New("no describe ninguna operación")
	}
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		op := p[strings.LastIndex(p, "/")+1:]
		if dig(b.raw, "paths", p, "post") == nil {
			say(op, "ya no está")
			continue
		}
		before, after := asMap(dig(a.raw, "paths", p, "post")), asMap(dig(b.raw, "paths", p, "post"))
		body := []string{"requestBody", "content", "application/json", "schema"}
		c := comparison{old: a, now: b, say: say}
		c.input = true
		c.update = strings.HasSuffix(op, ".update")
		c.compare(op+", lo que se manda", dig(before, body...), dig(after, body...), 0)
		c.input, c.update = false, false
		body = []string{"responses", "200", "content", "application/json", "schema"}
		c.compare(op+", lo que contesta", dig(before, body...), dig(after, body...), 0)
	}
	c := comparison{old: a, now: b, say: say}
	c.compare("los errores", dig(a.raw, "components", "schemas", "Error"), dig(b.raw, "components", "schemas", "Error"), 0)
	slices.Sort(lost)
	return slices.Compact(lost), nil
}

type openDoc struct{ raw map[string]any }

type comparison struct {
	old, now      openDoc
	input, update bool
	say           func(where, what string)
}

// node es un esquema, con las referencias resueltas y «esto o null» en una sola cosa.
type node struct {
	types    []string // vacío: cualquier cosa
	props    map[string]any
	required []string
	items    any
	enum     []string
}

func (d openDoc) node(v any) node {
	m := asMap(v)
	null := false
	for range 10 {
		if ref, ok := m["$ref"].(string); ok {
			m = asMap(dig(d.raw, strings.Split(strings.TrimPrefix(ref, "#/"), "/")...))
			continue
		}
		any, ok := m["anyOf"].([]any)
		if !ok || len(any) != 2 || asMap(any[1])["type"] != "null" {
			break
		}
		m, null = asMap(any[0]), true
	}
	n := node{props: asMap(m["properties"]), required: texts(m["required"]), items: m["items"], enum: texts(m["enum"])}
	if s, ok := m["type"].(string); ok {
		n.types = []string{s}
	} else {
		n.types = texts(m["type"])
	}
	if null && !slices.Contains(n.types, "null") {
		n.types = append(n.types, "null")
	}
	return n
}

func (c comparison) compare(where string, before, after any, depth int) {
	if depth > 20 { // los tipos de las operaciones no se contienen a sí mismos
		return
	}
	a, b := c.old.node(before), c.now.node(after)
	// Lo que se manda puede ensancharse; lo que se recibe, estrecharse.
	narrow, wide := a, b
	if !c.input {
		narrow, wide = b, a
	}
	if len(wide.types) > 0 && (len(narrow.types) == 0 || !subset(narrow.types, wide.types)) {
		c.say(where, fmt.Sprintf("era %s y ahora es %s", typeText(a.types), typeText(b.types)))
		return
	}
	if len(a.enum) > 0 && !subset(a.enum, b.enum) && (len(b.enum) > 0 || !c.input) {
		c.say(where, "falta algún valor de "+strings.Join(a.enum, ", "))
	}
	for _, name := range slices.Sorted(maps.Keys(a.props)) {
		here := where + ", " + name
		if b.props[name] == nil {
			c.say(here, "ya no está")
			continue
		}
		c.compare(here, a.props[name], b.props[name], depth+1)
		was, is := slices.Contains(a.required, name), slices.Contains(b.required, name)
		if c.input && is && !was {
			c.say(here, "ahora es obligatorio")
		} else if !c.input && was && !is {
			c.say(here, "ya no viene siempre")
		}
	}
	if c.input && a.props != nil {
		for _, name := range slices.Sorted(maps.Keys(b.props)) {
			if a.props[name] != nil {
				continue
			}
			if slices.Contains(b.required, name) {
				c.say(where+", "+name, "es nuevo y obligatorio")
			} else if types := c.now.node(b.props[name]).types; c.update && !slices.Contains(types, "null") {
				c.say(where+", "+name, "es nuevo y no admite null: un cliente que no lo conoce lo vaciaría (que sea un puntero, y nil, no tocarlo)")
			}
		}
	}
	if a.items != nil {
		c.compare(where+", cada uno", a.items, b.items, depth+1)
	}
}

func typeText(types []string) string {
	if len(types) == 0 {
		return "cualquier cosa"
	}
	return strings.Join(types, " o ")
}

func subset(a, b []string) bool {
	return !slices.ContainsFunc(a, func(s string) bool { return !slices.Contains(b, s) })
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

func dig(v any, path ...string) any {
	for _, p := range path {
		v = asMap(v)[p]
	}
	return v
}

func texts(v any) (out []string) {
	list, _ := v.([]any)
	for _, x := range list {
		out = append(out, fmt.Sprint(x))
	}
	return out
}
