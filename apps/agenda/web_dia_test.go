package agenda

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Lo siguiente manda en la portada. Las rutinas no cuentan, y lo que pasa ahora va primero.
func TestNextUp(t *testing.T) {
	now := at("2026-12-30 07:50")
	ev := func(title, from, to string) entry {
		a, b := at(from), at(to)
		return entry{ID: 1, Kind: "evento", Title: title, Start: &a, End: &b}
	}
	work := ev("Trabajo", "2026-12-30 07:00", "2026-12-30 14:30")
	work.Routine = true
	breakfast := ev("Desayuno", "2026-12-30 08:15", "2026-12-30 08:50")
	one := ev("Comida", "2026-12-30 13:00", "2026-12-30 14:00")
	trip := ev("Tren", "2026-12-31 09:00", "2026-12-31 10:00")
	for _, c := range []struct {
		now                time.Time
		items              []entry
		title, when, after string
	}{
		{now, []entry{work, breakfast, one}, "Desayuno", "a las 8:15, en 25 min", ""},
		{now, []entry{work, one}, "Comida", "a la 13:00, en 5 h 10 min", ""},
		{at("2026-12-30 08:20"), []entry{breakfast, one}, "Desayuno", "Ahora, hasta las 8:50", "Después: Comida, a las 13:00, en 4 h 40 min"},
		{at("2026-12-30 20:00"), []entry{breakfast}, "Hoy no queda nada con hora", "Lo próximo: Tren, mañana a las 9:00", ""},
		{now, nil, "Hoy, sin horarios", "Lo próximo: Tren, mañana a las 9:00", ""},
		{now, []entry{work}, "Hoy, solo la rutina", "Lo próximo: Tren, mañana a las 9:00", ""},
	} {
		c.when = strings.Replace(c.when, "a la 13", "a las 13", 1)
		got := nextUp([]dayView{{Date: "2026-12-30", Today: true, Items: c.items}, {Date: "2026-12-31", Items: []entry{trip}}}, c.now)
		if got.Title != c.title || got.When != c.when || got.After != c.after {
			t.Errorf("%s: %+v", c.title, *got)
		}
	}
	if got := atText(at("2026-12-30 01:30")); got != "a la 1:30" {
		t.Error(got)
	}
}

// La raya de «ahora» va entre lo que ha empezado y lo que no; lo vencido, arriba y una vez;
// los días sin nada, juntos.
func TestArrange(t *testing.T) {
	now := at("2026-12-30 12:00")
	mk := func(id int64, kind, from string) entry {
		a := at(from)
		b := a.Add(time.Hour)
		return entry{ID: id, Kind: kind, Title: "x", Start: &a, End: &b, Calendar: "casa"}
	}
	late := mk(3, "tarea", "2026-12-30 09:00")
	late.Overdue = true
	d := pageData{From: "2026-12-30", Today: "2026-12-30", Tasks: []entry{late, {ID: 4, Kind: "tarea", Title: "suelta"}}, Colors: map[string]string{"casa": "#2f6f5eff"}}
	for i := range 5 {
		day := at("2026-12-30 00:00").AddDate(0, 0, i)
		d.Days = append(d.Days, dayView{Date: day.Format(time.DateOnly), Label: longDate(day), Today: i == 0})
	}
	d.Days[0].Items = []entry{mk(1, "evento", "2026-12-30 10:00"), late, mk(2, "evento", "2026-12-30 17:00")}
	d.Days[4].Items = []entry{mk(5, "evento", "2027-01-03 10:00")}
	d.arrange(now)
	if len(d.Late) != 1 || len(d.Loose) != 1 || len(d.Hoy.Rows) != 2 {
		t.Fatalf("vencidas %d, sueltas %d, hoy %d", len(d.Late), len(d.Loose), len(d.Hoy.Rows))
	}
	if a, b := d.Hoy.Rows[0], d.Hoy.Rows[1]; !a.Past || a.Now != "" || b.Past || b.Now != "12:00" || a.Color != "#2f6f5e" {
		t.Errorf("%+v\n%+v", a, b)
	}
	if len(d.Days) != 2 || d.Days[0].Free != "del jue 31 al sáb 2: nada" || len(d.Days[0].Dates) != 3 || len(d.Days[1].Rows) != 1 {
		t.Errorf("%+v", d.Days)
	}
}

func TestBackTo(t *testing.T) {
	for in, want := range map[string]string{
		"/#hoy":                          "/#hoy",
		"/?desde=2027-01-13#d2027-01-14": "/?desde=2027-01-13#d2027-01-14",
		"/tareas#t12":                    "/tareas#t12",
		"":                               "/tareas",
		"//example.com/#hoy":             "/#hoy",
		"https://example.com/x":          "/tareas",
		"/?desde=<script>#\"onload":      "/",
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(url.Values{"volver": {in}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if got := backTo(r); got != want {
			t.Errorf("%q: %q, quiero %q", in, got, want)
		}
	}
}

// Un error dice en qué campo está y no pierde lo escrito.
func TestErrorInField(t *testing.T) {
	svc := newTestService(t)
	body := ask(t, svc, "ana", "POST", "/evento", url.Values{"fecha": {"2026-11-05"}, "hora": {"10:00"}, "lugar": {"Aquí"}}).Body.String()
	for _, want := range []string{`aria-describedby="mal-titulo"`, `id="mal-titulo">falta el título`, `value="Aquí"`} {
		if !strings.Contains(body, want) {
			t.Errorf("al evento le falta %q", want)
		}
	}
	body = ask(t, svc, "ana", "POST", "/rutinas", url.Values{"dias": {"martes"}, "lugar": {"Aquí"}}).Body.String()
	if !strings.Contains(body, `id="mal-titulo"`) || !strings.Contains(body, `value="martes" checked`) || !strings.Contains(body, `value="Aquí"`) {
		t.Error("la rutina pierde lo escrito")
	}
}

// Borrar pregunta antes.
func TestDeleteAsks(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-12-24 09:00")
	id := p.putEvent("BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:Cena", "DTSTART:20261225T100000Z", "DTEND:20261225T110000Z", "END:VEVENT")
	page := "/evento/" + itoa(int(id))
	p.do("POST", page+"/borrar", "application/x-www-form-urlencoded", "")
	if !strings.Contains(p.getEvent(), "Cena") {
		t.Fatal("se ha borrado sin preguntar")
	}
	if !strings.Contains(p.do("GET", page+"?borrar=1", "", ""), `name="confirmar" value="1"`) {
		t.Fatal("no pregunta")
	}
	p.do("POST", page+"/borrar", "application/x-www-form-urlencoded", "confirmar=1")
	if _, err := p.svc.store.object(t.Context(), "ana", id); err == nil {
		t.Fatal("sigue ahí")
	}
}

func TestSpan(t *testing.T) {
	for from, want := range map[string]string{
		"2027-01-13": "del 13 al 26 de enero",
		"2027-01-27": "del 27 de enero al 9 de febrero",
		"2026-12-29": "del 29 de diciembre de 2026 al 11 de enero",
	} {
		if got := (&pageData{From: from}).Span(); got != want {
			t.Errorf("%s: %q", from, got)
		}
	}
}
