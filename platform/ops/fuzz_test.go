package ops_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/ops"
	"homeserver/platform/seal"
)

// Lo que llega de fuera sin que nadie lo haya mirado: el cuerpo, el cursor, el since y el
// If-None-Match.

func FuzzBody(f *testing.F) {
	for _, s := range []string{oneNote, `{"title":"x","amount_eur":1.5,"parts":[{"name":"y","price_eur":-0.01}]}`, `{"title":"x","amount_cents":1,"parts":[null]}`,
		`{"title":"x","title":"y"}`, `{"Title":"x"}`, "null", "[]", "", "{", `{"title":"x","amount_eur":1e999}`, `{"a":` + strings.Repeat("[", 11000), "{}{}", `{"detail":null,"title":"\ud800","amount_cents":0}`} {
		f.Add([]byte(s), false)
		f.Add([]byte(s), true)
	}
	f.Fuzz(func(t *testing.T, body []byte, agent bool) {
		in, raw, err := ops.ReadBody[createIn](body, agent)
		if err != nil {
			if !app.IsBad(err) {
				t.Fatalf("no es un error de quien llama: %v", err)
			}
			for _, s := range []string{"json", "ops_test", "Go "} {
				if strings.Contains(err.Error(), s) && !strings.Contains(string(body), s) {
					t.Fatalf("cuenta algo de dentro: %v", err)
				}
			}
			return
		}
		// Lo que vale es un objeto con sus nombres y lo obligatorio: encoding/json, que es
		// más laxo, lee lo mismo.
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields["title"] == nil || fields["amount_cents"] == nil || string(fields["title"]) == "null" {
			t.Fatalf("acepta %q", raw)
		}
		for k := range fields {
			if k != "title" && k != "amount_cents" && k != "parts" && k != "detail" {
				t.Fatalf("acepta el campo %q", k)
			}
		}
		// Leer lo ya leído da lo mismo, y su forma canónica no cambia: es lo que se compara
		// en un reintento y lo que se guarda en una confirmación.
		again, _, err := ops.ReadBody[createIn](raw, false)
		if err != nil || mustJSON(again) != mustJSON(in) {
			t.Fatalf("%q: %v", raw, err)
		}
		one, err := ops.Canonical(raw)
		if err != nil {
			t.Fatal(err)
		}
		if two, err := ops.Canonical(one); err != nil || string(two) != string(one) {
			t.Fatalf("%q → %q → %q", raw, one, two)
		}
		if other, _, err := ops.ReadBody[createIn](one, false); err != nil || mustJSON(other) != mustJSON(in) {
			t.Fatalf("la forma canónica dice otra cosa: %q %v", one, err)
		}
		if _, err := ops.ForAgent(in); err != nil {
			t.Fatal(err)
		}
	})
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func FuzzCursor(f *testing.F) {
	box, err := seal.Load("")
	if err != nil {
		f.Fatal(err)
	}
	r := ops.New(&app.Env{Name: "fake", Box: box}, time.Now, nil)
	c := ops.CallFor(r, "ana", "note.list")
	good, err := c.NextCursor("mes 12", "pos")
	if err != nil {
		f.Fatal(err)
	}
	for _, s := range []string{good, good[1:], good + "A", good + "=", "", "AQ", "\n" + good, strings.ToLower(good)} {
		f.Add(s, "mes 12")
	}
	f.Add(good, "mes 11")
	f.Fuzz(func(t *testing.T, cursor, scope string) {
		pos := "antes"
		err := c.OpenCursor(cursor, scope, &pos)
		switch {
		case cursor == "":
			if err != nil || pos != "antes" {
				t.Fatal(pos, err)
			}
		case cursor == good && scope == "mes 12":
			if err != nil || pos != "pos" {
				t.Fatal(pos, err)
			}
		case err == nil || !app.IsBad(err) || pos != "antes":
			t.Fatalf("abre %q con %q: %q %v", cursor, scope, pos, err)
		}
		// Ni con otra persona ni en otra operación, sea lo que sea.
		for _, other := range []*ops.Call{ops.CallFor(r, "luis", "note.list"), ops.CallFor(r, "ana", "note.other")} {
			if cursor != "" && other.OpenCursor(cursor, scope, &pos) == nil {
				t.Fatal("lo abre otra")
			}
		}
	})
}

func FuzzIfNoneMatch(f *testing.F) {
	const tag = `W/"0123456789abcdef"`
	for _, s := range []string{tag, tag[2:], `"a", ` + tag, `"a",,` + tag, "*", "", `"`, `W/`, `W/W/"0123456789abcdef"`, `"0123456789abcdef`, `x ` + tag} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, header string) {
		if ops.EtagMatches(header, tag) && !strings.Contains(header, tag[2:]) {
			t.Fatalf("%q", header)
		}
		// Detrás de una lista bien escrita, siempre la encuentra.
		clean := strings.Map(func(r rune) rune {
			if r == '"' {
				return -1
			}
			return r
		}, header)
		if !ops.EtagMatches(`"`+clean+`", W/"`+clean+`" , `+tag, tag) {
			t.Fatalf("no la encuentra detrás de %q", clean)
		}
	})
}

func FuzzSince(f *testing.F) {
	for _, s := range []string{"9c41d07be2a6f310.411.0", "9c41d07be2a6f310.0411.0", "9c41d07be2a6f310.+1.0", "..", "", "9c41d07be2a6f310.9223372036854775808.0"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if back, err := ops.ParseSince(s); err == nil && back != s {
			t.Fatalf("%q pasa a ser %q", s, back)
		} else if err != nil && !app.IsBad(err) {
			t.Fatal(err)
		}
	})
}
