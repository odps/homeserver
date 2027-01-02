package entreno

import (
	"context"
	"math"
	"net/url"
	"strings"
	"testing"
	"time"

	"homeserver/platform/fmtes"
	"homeserver/platform/ui"
)

// Datos inventados, como en el resto de tests.

func madDay(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, madrid) }

func TestParseRange(t *testing.T) {
	today := madDay(2026, 12, 8) // martes
	from, to, by, err := parseRange(today, "", "", "")
	if err != nil || !to.Equal(today) || fmtes.ISODay(from) != "2026-09-21" || by != byWeek {
		t.Fatalf("por defecto: %s %s %s %v", fmtes.ISODay(from), fmtes.ISODay(to), by, err)
	}
	if _, _, by, _ := parseRange(today, "2026-01-01", "", ""); by != byMonth {
		t.Fatalf("un año, automático: %s", by)
	}
	if _, _, by, _ := parseRange(today, "2026-01-01", "", "semana"); by != byWeek {
		t.Fatalf("un año por semanas: %s", by)
	}
	if _, _, by, _ := parseRange(today, "2022-01-01", "", "semana"); by != byMonth {
		t.Fatalf("demasiadas semanas: %s", by)
	}
	if _, to, _, _ := parseRange(today, "2026-12-01", "2027-01-01", ""); !to.Equal(today) {
		t.Fatalf("hasta en el futuro: %s", fmtes.ISODay(to))
	}
	for _, c := range [][3]string{{"2026-12-05", "2026-12-01", ""}, {"ayer", "", ""}, {"", "8/12/2026", ""}, {"2015-01-01", "", ""}, {"", "", "año"}} {
		if _, _, _, err := parseRange(today, c[0], c[1], c[2]); err == nil {
			t.Errorf("acepta %q", c)
		}
	}
}

func TestPeriodsOf(t *testing.T) {
	w := periodsOf(madDay(2026, 11, 4), madDay(2026, 11, 18), byWeek) // de miércoles a miércoles
	if len(w) != 3 || fmtes.ISODay(w[0].To) != "2026-11-08" || fmtes.ISODay(w[1].From) != "2026-11-09" || fmtes.ISODay(w[2].To) != "2026-11-18" || w[0].Label != "2 nov" {
		t.Fatalf("semanas: %+v", w)
	}
	m := periodsOf(madDay(2026, 10, 15), madDay(2026, 12, 8), byMonth)
	if len(m) != 3 || fmtes.ISODay(m[0].To) != "2026-10-31" || fmtes.ISODay(m[2].From) != "2026-12-01" || m[1].Label != "nov 2026" {
		t.Fatalf("meses: %+v", m)
	}
}

// analysisSessions: press de banca subiendo 2,5 kg por semana, sentadilla con
// calentamiento, un ejercicio con carga por lado y uno propio sin carga.
func analysisSessions() []session {
	var list []session
	for wk := 0; wk < 4; wk++ {
		kg := 70 + 2.5*float64(wk)
		list = append(list, session{ID: int64(wk + 1), Day: time.Date(2026, 11, 2+7*wk, 0, 0, 0, 0, time.UTC), Exercises: []exerciseLog{
			{Key: "bench_press", Sets: []setLog{{Reps: 10, Kg: 40}, {Reps: 5, Kg: kg}, {Reps: 5, Kg: kg}, {Reps: 5, Kg: kg}}},
			{Key: "u7", Name: "Blorpo", Sets: []setLog{{Reps: 10 + wk}, {Reps: 10}}},
		}})
	}
	list = append(list, session{ID: 9, Day: time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC), Exercises: []exerciseLog{
		{Key: "back_squat", Sets: []setLog{{Reps: 5, Kg: 60}, {Reps: 5, Kg: 100}, {Reps: 5, Kg: 100}}},
		{Key: "dumbbell_row", PerSide: true, Sets: []setLog{{Reps: 1, Kg: 20}}},
	}})
	// Del periodo anterior (para comparar) y de antes (no cuenta).
	list = append(list, session{ID: 20, Day: time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC), Exercises: []exerciseLog{
		{Key: "bench_press", Sets: []setLog{{Reps: 5, Kg: 65}, {Reps: 5, Kg: 65}}}}})
	list = append(list, session{ID: 21, Day: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), Exercises: []exerciseLog{
		{Key: "bench_press", Sets: []setLog{{Reps: 5, Kg: 200}}}}})
	return list
}

func TestAnalyze(t *testing.T) {
	a := analyze(analysisSessions(), madDay(2026, 11, 2), madDay(2026, 11, 29), byWeek, map[string]customData{"u7": {Name: "Blorpo propio"}})
	if len(a.Spans) != 4 || a.Total.Sessions != 5 || a.SpanSess[0] != 2 {
		t.Fatalf("sesiones: %d %v", a.Total.Sessions, a.SpanSess)
	}
	if a.Prev.Sessions != 1 || a.Prev.Sets != 2 || fmtes.ISODay(a.PrevFrom) != "2026-10-05" || fmtes.ISODay(a.PrevTo) != "2026-11-01" {
		t.Fatalf("anterior: %+v %s–%s", a.Prev, fmtes.ISODay(a.PrevFrom), fmtes.ISODay(a.PrevTo))
	}
	by := map[string]exerciseStats{}
	for _, s := range a.Exercises {
		by[s.Key] = s
	}
	b := by["bench_press"]
	// Sin el calentamiento de 40 kg: 3 series de 5 cada semana.
	if b.Total.Sessions != 4 || b.Total.Sets != 12 || b.Total.Reps != 60 || b.Total.Volume != 15*(70+72.5+75+77.5) {
		t.Fatalf("press: %+v", b.Total)
	}
	if ch, ok := b.Change(); !ok || b.First != e1RM(setLog{Reps: 5, Kg: 70}) || b.Last != e1RM(setLog{Reps: 5, Kg: 77.5}) || ch < 10 || ch > 11 {
		t.Fatalf("progresión del press: %v %v → %v (%v)", ch, b.First, b.Last, ok)
	}
	if b.Spans[3].E1RM != e1RM(setLog{Reps: 5, Kg: 77.5}) || b.Spans[0].Sets != 3 {
		t.Fatalf("press por semana: %+v", b.Spans)
	}
	sq := by["back_squat"]
	if sq.Total.Sets != 2 || sq.Total.Volume != 1000 {
		t.Fatalf("sentadilla: %+v", sq.Total)
	}
	if _, ok := sq.Change(); ok {
		t.Fatal("una sola vez no es progresión")
	}
	if f := by["dumbbell_row"]; f.Total.Volume != 40 {
		t.Fatalf("por lado: %v", f.Total.Volume)
	}
	own := by["u7"]
	if ch, ok := own.Change(); own.Name != "Blorpo propio" || !ok || own.Unit != markReps || own.First != 10 || own.Last != 13 || math.Round(ch) != 30 {
		t.Fatalf("propio sin carga: %+v %v", own, ch)
	}
	if a.Exercises[0].Key != "bench_press" && a.Exercises[0].Key != "u7" {
		t.Fatalf("orden: %s", a.Exercises[0].Key)
	}
	var pecho, otros int
	for _, m := range a.Muscles {
		switch m.Key {
		case "pecho":
			pecho = m.Total
		case "":
			otros = m.Total
		}
	}
	if pecho != 12 || otros != 8 {
		t.Fatalf("grupos: pecho %d, otros %d", pecho, otros)
	}

	// Para Talia: con filtro, solo ese ejercicio.
	out := analysisToOut(a, "bench_press")
	if len(out.Ejercicios) != 1 || out.Ejercicios[0].CambioPct == nil || len(out.Ejercicios[0].PorFranjas) != 4 || out.Sesiones != 5 || len(out.Franjas) != 4 {
		t.Fatalf("tool: %+v", out)
	}
	if all := analysisToOut(a, ""); len(all.Ejercicios) != 4 || all.Anterior.Sesiones != 1 {
		t.Fatalf("tool sin filtro: %+v", all)
	}
}

// analysisRenderCases son las páginas para TestWebRender (y la vista previa).
func analysisRenderCases(t *testing.T, w *web) ([]renderCase, map[string][]string) {
	a := analyze(analysisSessions(), madDay(2026, 11, 2), madDay(2026, 11, 29), byWeek, map[string]customData{"u7": {Name: "Blorpo propio"}})
	p := w.analysisOf(a)
	p.CSV = "./analisis.csv?desde=2026-11-02"
	p.Presets = w.analysisPresets(".", madDay(2026, 12, 8), madDay(2026, 6, 1), p.Desde, p.Hasta)
	empty := w.analysisOf(analyze(nil, madDay(2026, 11, 2), madDay(2026, 11, 29), byWeek, nil))
	bad := &analysisPage{Desde: "2026-12-05", Hasta: "2026-12-01", Err: "«desde» va después de «hasta»"}
	return []renderCase{
		{"analisis", "analisis.html", pageData{Page: ui.Page{Tab: "inicio", Title: "Análisis"}, Analysis: p}},
		{"analisis-vacio", "analisis.html", pageData{Page: ui.Page{Tab: "inicio", Title: "Análisis"}, Analysis: empty}},
		{"analisis-error", "analisis.html", pageData{Page: ui.Page{Tab: "inicio", Title: "Análisis"}, Analysis: bad}},
	}, map[string][]string{
		"analisis":       {"Del 2 nov 2026 al 29 nov 2026 · por semanas", "Press de banca", "Blorpo propio", "30 %</strong>", "Descargar CSV", "Series por grupo muscular", "frente al periodo anterior", "23 nov"},
		"analisis-vacio": {"No hay sesiones de gimnasio en este periodo"},
		"analisis-error": {"va después de"},
	}
}

// Por HTTP, con la base de datos: la página, el CSV y que cada uno ve lo suyo.
func TestAnalysisWeb(t *testing.T) {
	e := newWebEnv(t)
	ctx := context.Background()
	for _, x := range analysisSessions() {
		if _, err := e.svc.store.saveSession(ctx, "ana", x.Day.Add(18*time.Hour), "web", nil, x.Exercises); err != nil {
			t.Fatal(err)
		}
	}
	q := "?" + url.Values{"desde": {"2026-10-01"}, "hasta": {"2026-11-03"}, "agrupar": {"mes"}}.Encode()
	code, _, body := e.do("GET", "/analisis"+q, "ana", nil, "")
	if code != 200 || !strings.Contains(body, "Press de banca") || !strings.Contains(body, "por meses") || !strings.Contains(body, "oct 2026") {
		t.Fatalf("página: %d\n%s", code, body)
	}
	if code, _, body := e.do("GET", "/analisis"+q, "luis", nil, ""); code != 200 || !strings.Contains(body, "No hay sesiones") {
		t.Fatalf("luis ve lo de ana: %d", code)
	}
	if code, _, body := e.do("GET", "/analisis?desde=2026-12-05&hasta=2026-12-01", "ana", nil, ""); code != 200 || !strings.Contains(body, "va después de") {
		t.Fatalf("fechas al revés: %d", code)
	}
	code, _, csvBody := e.do("GET", "/analisis.csv"+q, "ana", nil, "")
	lines := strings.Split(strings.TrimSpace(csvBody), "\n")
	if code != 200 || !strings.HasPrefix(csvBody, string([]byte{0xEF, 0xBB, 0xBF})) || !strings.Contains(lines[0], "desde;hasta;franja;ejercicio") || !strings.Contains(csvBody, "todo el periodo") ||
		!strings.Contains(csvBody, "Press de banca") || !strings.Contains(csvBody, ";1050;70;81,7;") {
		t.Fatalf("csv: %d\n%s", code, csvBody)
	}
	if code, _, _ := e.do("GET", "/analisis.csv?desde=mal", "ana", nil, ""); code != 400 {
		t.Fatalf("csv con fecha mala: %d", code)
	}
	if code, _, _ := e.do("GET", "/analisis", "", nil, ""); code == 200 {
		t.Fatal("sin identidad")
	}
}
