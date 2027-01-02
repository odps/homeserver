package entreno

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"homeserver/platform/apptest"
)

func sets(typ string, n, reps int, kg float64, rir ...int) (out []setLog) {
	for range n {
		st := setLog{Reps: reps, Kg: kg, Type: typ}
		if len(rir) > 0 {
			st.RIR = rirP(rir[0])
		}
		out = append(out, st)
	}
	return out
}

func join(l ...[]setLog) (out []setLog) {
	for _, s := range l {
		out = append(out, s...)
	}
	return out
}

// El 1RM no sale de series de más de 12 repeticiones (15 con las que quedaban), ni de las de
// aproximación; sin él, la mejor es la de más carga.
func TestBestSet(t *testing.T) {
	for _, c := range []struct {
		st   setLog
		want float64
	}{
		{setLog{Reps: 1, Kg: 100}, 100}, {setLog{Reps: 12, Kg: 60}, 84}, {setLog{Reps: 10, Kg: 60, RIR: rirP(2)}, 84},
		{setLog{Reps: 10, Kg: 60, RIR: rirP(3)}, 86}, {setLog{Reps: 12, Kg: 60, RIR: rirP(4)}, 0}, {setLog{Reps: 13, Kg: 60}, 0}, {setLog{Reps: 50, Kg: 45}, 0}, {setLog{Reps: 5}, 0}, {setLog{Kg: 50, Seconds: 30}, 0},
		{setLog{Reps: 5, Kg: 60, Type: setRamp}, 0}, {setLog{Reps: 5, Kg: 60, Type: setWork}, 70},
	} {
		if got := e1RM(c.st); got != c.want {
			t.Errorf("%+v: %v, y no %v", c.st, got, c.want)
		}
	}
	for _, c := range []struct {
		name string
		sets []setLog
		want setLog
		rm   float64
	}{
		{"la que lo tiene", join(sets("", 1, 20, 80), sets("", 1, 8, 60)), setLog{Reps: 8, Kg: 60}, 76},
		{"si no, la de más carga", join(sets("", 1, 20, 45), sets("", 1, 15, 50), sets("", 1, 16, 50)), setLog{Reps: 16, Kg: 50}, 0},
		{"sin carga", join(sets("", 1, 20, 0), sets("", 1, 25, 0)), setLog{Reps: 25}, 0},
		{"sin las de aproximación", join(sets(setRamp, 1, 30, 90), sets("", 1, 8, 60)), setLog{Reps: 8, Kg: 60}, 76},
		{"solo de aproximación", sets(setRamp, 2, 5, 60), setLog{}, 0},
		{"nada", nil, setLog{}, 0},
	} {
		if st, rm := best(exerciseLog{Sets: c.sets}); st != c.want || rm != c.rm {
			t.Errorf("%s: %+v %v", c.name, st, rm)
		}
	}
}

// Lo dicho de cada serie manda; sin decir, el 80 % de siempre, y la carga más alta no la pone una
// de aproximación.
func TestWorkingSets(t *testing.T) {
	bench, _ := byKey("bench_press")
	pullUp, _ := byKey("pull_up")
	for _, c := range []struct {
		name string
		ex   exercise
		sets []setLog
		n    int
	}{
		{"como siempre", bench, join(sets("", 1, 10, 40), sets("", 3, 5, 80), sets("", 1, 8, 64)), 4},
		{"de aproximación, aunque pese", bench, join(sets(setRamp, 2, 3, 78), sets("", 3, 5, 80)), 3},
		{"de trabajo, aunque baje", bench, join(sets("", 3, 5, 80), sets(setWork, 2, 15, 40)), 5},
		{"una de aproximación más pesada no echa a las demás", bench, join(sets(setRamp, 1, 1, 120), sets("", 3, 5, 80)), 3},
		{"solo de aproximación", bench, sets(setRamp, 3, 5, 80), 0},
		{"peso corporal", pullUp, join(sets(setRamp, 1, 5, 0), sets("", 2, 8, 0), sets("", 1, 5, 10)), 3},
		{"nada", bench, nil, 0},
	} {
		if n := countedSets(exerciseLog{Sets: c.sets}, c.ex); n != c.n {
			t.Errorf("%s: %d, y no %d", c.name, n, c.n)
		}
	}
	e := exerciseLog{Sets: join(sets(setRamp, 1, 3, 90), sets("", 2, 8, 60), sets(setWork, 1, 12, 50))}
	if w := working(e); len(w) != 2 || w[0].Kg != 60 {
		t.Errorf("para la progresión: %+v", w)
	}
	// La propuesta sale de las de trabajo.
	it := routineItem{Key: "bench_press", Min: 6, Max: 8, RIR: 2}
	if got, _, _ := progress(it, bench, []done{{Entry: e}}); got.Kg != 62.5 {
		t.Errorf("propuesta: %+v", got)
	}
	if got, _, _ := progress(it, bench, []done{{Entry: exerciseLog{Sets: sets(setRamp, 3, 3, 90)}}}); got.Kg != 0 || got.Reps != 6 {
		t.Errorf("propuesta tras solo aproximación: %+v", got)
	}
}

// El volumen de un ejercicio que se carga por lado cuenta los dos, se escribiera o no; y el
// análisis compara cargas cuando no hay 1RM.
func TestAnalysisSides(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 10, d, 0, 0, 0, 0, madrid) }
	curl := func(d int, side bool, st []setLog) session {
		return session{Day: day(d), Exercises: []exerciseLog{{Key: "dumbbell_curl", PerSide: side, Sets: st}}}
	}
	list := []session{
		curl(5, false, join(sets(setRamp, 1, 10, 9), sets("", 2, 15, 10))),
		curl(12, true, sets("", 2, 15, 12)),
		{Day: day(13), Exercises: []exerciseLog{{Key: "bench_press", Sets: sets("", 2, 10, 50)}, {Key: "plank", Sets: []setLog{{Seconds: 40}}}, {Key: "back_squat", Sets: sets(setRamp, 2, 5, 60)}}},
	}
	a := analyze(list, day(1), day(31), byMonth, nil)
	got := map[string]exerciseStats{}
	for _, s := range a.Exercises {
		got[s.Key] = s
	}
	c := got["dumbbell_curl"]
	if c.Total.Volume != 2*(2*15*10+2*15*12) || c.Total.Sets != 4 || c.Total.E1RM != 0 || c.Total.TopKg != 12 {
		t.Errorf("curl: %+v", c.Total)
	}
	if ch, ok := c.Change(); !ok || c.Unit != markKg || ch < 19.9 || ch > 20.1 || bestText(c.Total) != "12 kg de carga" {
		t.Errorf("cambio: %v %v %v %q", ch, ok, c.Unit, bestText(c.Total))
	}
	if b := got["bench_press"]; b.Total.Volume != 1000 || b.Total.Sets != 2 {
		t.Errorf("press: %+v", b.Total)
	}
	if p := got["plank"]; bestText(p.Total) != "" {
		t.Errorf("plancha: %q", bestText(p.Total))
	}
	if s := got["back_squat"]; s.Total.Sets != 0 || s.Total.Volume != 0 || s.Total.TopKg != 0 || bestText(s.Total) != "" {
		t.Errorf("solo aproximación: %+v", s.Total)
	}
	if s := summarize(exerciseLog{Key: "dumbbell_curl", Sets: sets("", 2, 8, 10)}); s != "2×8 · 10 kg por lado" {
		t.Errorf("texto: %q", s)
	}
}

// Las planchas y los paseos de antes se guardaron como repeticiones: se leen en su medida, también
// los propios, y lo guardado no cambia.
func TestOldKinds(t *testing.T) {
	e := newWebEnv(t)
	ctx, now := t.Context(), e.svc.clock()
	own, err := e.svc.store.addCustom(ctx, "ana", "Banco isométrico", "time")
	if err != nil {
		t.Fatal(err)
	}
	var first int64
	for i, reps := range []int{40, 45, 60} {
		id, err := e.svc.store.saveSession(ctx, "ana", now.AddDate(0, 0, i-9), "web", nil, []exerciseLog{{Key: "plank", Name: "Plancha", Sets: sets("", 3, reps, 0)},
			{Key: own, Name: "Banco isométrico", Sets: sets("", 2, reps, 0)}, {Key: "farmer_carry", Name: "Paseo", Sets: sets("", 2, 30, 20)}})
		if err != nil {
			t.Fatal(err)
		}
		if first == 0 {
			first = id
		}
	}
	if _, err := e.svc.record(ctx, "ana", "Plancha 3x30\nBanco isométrico 2x30\nFarmer carry 2x30 20kg", now, "web"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"plank", own} {
		if _, body := e.get("/ejercicio/"+key, "ana"); !strings.Contains(body, "60 s (") || !strings.Contains(body, "×45 s") || !strings.Contains(body, "Evolución de 4 sesiones") {
			t.Errorf("%s:\n%s", key, body)
		}
	}
	var out historyOut
	if msg := apptest.Call(t, apptest.Session(t, e.env.MCP, "ana"), "entreno_historial", map[string]any{"ejercicio": "Plancha"}, &out); msg != "" || len(out.Veces) != 4 || out.Veces[3].Series != "3×40 s" {
		t.Errorf("Talia: %q %+v", msg, out)
	}
	list, err := e.svc.store.sessions(ctx, "ana", time.Time{}, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	custom, _ := e.svc.store.customs(ctx, "ana")
	for _, s := range analyze(list, dayOf(now).AddDate(0, 0, -20), dayOf(now), byWeek, custom).Exercises {
		if s.Total.Sessions != 4 || s.Total.Reps != 0 || s.Total.Volume != 0 || s.Total.TopReps != 0 {
			t.Errorf("análisis de %s: %+v", s.Name, s.Total)
		}
	}
	// Al corregirla se ve lo guardado.
	if x, err := e.svc.store.session(ctx, "ana", first); err != nil || x.Exercises[0].Sets[0].Reps != 40 {
		t.Errorf("guardado: %+v %v", x, err)
	}
	if _, body := e.get("/sesion/"+strconv.FormatInt(first, 10), "ana"); !strings.Contains(body, `name="reps"`) || strings.Contains(body, "3×40 s") {
		t.Errorf("sesión:\n%s", body)
	}
	st := setLog{Reps: 30, Seconds: 5}
	if got := (exerciseLog{Sets: []setLog{st}}).inKind("distance").Sets[0]; got != st {
		t.Errorf("con su unidad no se toca: %+v", got)
	}
}

// Una marca corta de una sesión no tapa la progresión de las demás.
func TestChangeKeepsData(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 10, d, 0, 0, 0, 0, madrid) }
	var list []session
	for i, st := range [][]setLog{sets("", 1, 15, 40), sets("", 1, 8, 50), sets("", 1, 15, 50)} {
		list = append(list, session{Day: day(5 + i), Exercises: []exerciseLog{{Key: "bench_press", Sets: st}}})
	}
	s := analyze(list, day(1), day(31), byMonth, nil).Exercises[0]
	if ch, ok := s.Change(); !ok || s.Unit != markKg || s.First != 40 || s.Last != 50 || ch != 25 {
		t.Errorf("%v %v %+v", ch, ok, s.firstLast)
	}
	// La gráfica, igual: con una sola sesión con 1RM, la carga.
	var hist []done
	for _, x := range list {
		hist = append(hist, done{Day: x.Day, Entry: x.Exercises[0]})
	}
	if mt := pickMetric(hist); mt.label != "Carga máxima" {
		t.Errorf("gráfica: %s", mt.label)
	}
	if mt := pickMetric(hist[:2]); mt.label != "1RM estimado" {
		t.Errorf("gráfica, la mitad: %s", mt.label)
	}
}

// Un nombre que solo se parece no se apunta: la web y Talia lo preguntan, y lo que se contesta
// queda para esa persona.
func TestLikelyAsks(t *testing.T) {
	e := newWebEnv(t)
	ctx := t.Context()
	const text = "Press banca 3x8 60kg\nRotación interna hombro mancuerna 3x12 5kg\nGlorbix 2x8"
	form := url.Values{"texto": {text}, "fecha": {"2026-11-03"}}
	code, _, body := e.post("/apuntar", "ana", form)
	if code != 200 || !strings.Contains(body, "Faltan 2 ejercicios") || !strings.Contains(body, "«Rotación interna hombro mancuerna»") || strings.Count(body, "¿Es este?") != 1 ||
		strings.Count(body, " selected>") != 1 || !strings.Contains(body, `<option value="">No apuntar</option>`) {
		t.Fatalf("apuntar: %d\n%s", code, body)
	}
	e.wantDone("ana", "bench_press: 8×60 8×60 8×60")
	key := between(body, `<option value="`, `" selected>`)
	if _, ok := lookup(key); !ok {
		t.Fatalf("sugiere %q", key)
	}
	sid := reSessionLink.FindStringSubmatch(body)[1]
	form.Set("parcial", "1")
	form.Set("sesion", sid)
	form.Set("n_0", "Rotación interna hombro mancuerna")
	form.Set("m_0", key)
	if code, _, _ = e.post("/alias", "ana", form); code != http.StatusSeeOther {
		t.Fatalf("confirmar: %d", code)
	}
	e.wantDone("ana", "bench_press: 8×60 8×60 8×60 | "+key+": 12×5 12×5 12×5")
	// Ya es suyo, y de nadie más.
	for who, n := range map[string]int{"ana": 1, "luis": 0} {
		res, err := e.svc.record(ctx, who, "Rotación interna hombro mancuerna 3x12 5kg", e.svc.clock().AddDate(0, 0, -1), "web")
		if len(res.Saved) != n || (n == 0) != (err != nil) || len(res.Likely) != 1-n {
			t.Errorf("%s: %+v %v", who, res, err)
		}
	}
	apptest.NoPlain(t, e.env.DB, "aliases", "otación", "mancuerna")

	// Talia: con algo apuntado, lo demás vuelve con su sugerencia; sin nada, como pregunta.
	sess := apptest.Session(t, e.env.MCP, "eva")
	var out recordOut
	if msg := apptest.Call(t, sess, "entreno_registrar", map[string]any{"texto": text}, &out); msg != "" || len(out.SinReconocer) != 2 || len(out.Parecidos) != 1 || out.Parecidos[0].Key != key || out.Parecidos[0].Exercise == "" {
		t.Fatalf("registrar: %q %+v", msg, out)
	}
	if msg := apptest.Call(t, sess, "entreno_registrar", map[string]any{"texto": "Flexión de cuello 3x12"}, nil); !strings.Contains(msg, "se parece a «") {
		t.Errorf("registrar solo un parecido: %q", msg)
	}
	for _, tool := range []string{"entreno_historial", "entreno_ficha", "entreno_analisis"} {
		if msg := apptest.Call(t, sess, tool, map[string]any{"ejercicio": "sentadilla con salto"}, nil); !strings.Contains(msg, "Se parece a «") {
			t.Errorf("%s: %q", tool, msg)
		}
		if msg := apptest.Call(t, sess, tool, map[string]any{"ejercicio": "bench_press"}, nil); msg != "" {
			t.Errorf("%s por la clave: %q", tool, msg)
		}
	}
	e.wantDone("eva", "bench_press: 8×60 8×60 8×60")
}

func between(s, a, b string) string {
	i := strings.Index(s, b)
	if i < 0 {
		return ""
	}
	return s[strings.LastIndex(s[:i], a)+len(a) : i]
}

// Lo que se sugiere puede ser un ejercicio propio, y se puede elegir: al importar y con Talia.
func TestLikelyOwn(t *testing.T) {
	e := newWebEnv(t)
	ctx := t.Context()
	own, err := e.svc.store.addCustom(ctx, "ana", "Maquinón raro", "reps")
	if err != nil {
		t.Fatal(err)
	}
	const chat = "## 5 May 2026\n\n[19:00] **You:** Press banca 3x8 60kg\nMaquinón raro azul 2x30\n"
	_, _, body := e.upload("/importar", "ana", "chat.md", chat)
	if !strings.Contains(body, "Se parece a «Maquinón raro»") || !strings.Contains(body, `<optgroup label="Tus ejercicios">`) {
		t.Errorf("página:\n%s", body)
	}
	page := "/importar/" + reImportForm.FindStringSubmatch(body)[1]
	if code, _, body := e.post(page, "ana", url.Values{"m_0": {"u99999"}}); code != 200 || !strings.Contains(body, "Ese ejercicio no existe") || !strings.Contains(body, `<optgroup label="Tus ejercicios">`) {
		t.Errorf("uno que no existe: %d", code)
	}
	if code, loc, _ := e.post(page, "ana", url.Values{"m_0": {own}}); code != http.StatusSeeOther || loc != "/importar?hechas=1&ya=0" {
		t.Errorf("elegir el propio: %d %s", code, loc)
	}

	sess := apptest.Session(t, e.env.MCP, "ana")
	var out recordOut
	if msg := apptest.Call(t, sess, "entreno_registrar", map[string]any{"texto": "Press banca 3x8 60kg\nMaquinón raro verde 2x30"}, &out); msg != "" || len(out.Parecidos) != 1 || out.Parecidos[0].Key != own {
		t.Fatalf("registrar: %q %+v", msg, out)
	}
	alias := map[string]any{"nombre": "Maquinón raro verde", "ejercicio": own}
	if msg := apptest.Call(t, sess, "entreno_alias", alias, nil); msg != "" {
		t.Errorf("alias: %q", msg)
	}
	if msg := apptest.Call(t, sess, "entreno_registrar", map[string]any{"texto": "Maquinón raro verde 2x30"}, &out); msg != "" || len(out.Apuntados) != 1 {
		t.Errorf("registrar después: %q %+v", msg, out)
	}
	if msg := apptest.Call(t, apptest.Session(t, e.env.MCP, "luis"), "entreno_alias", alias, nil); !strings.Contains(msg, "no es una clave del catálogo") {
		t.Errorf("el de otra persona: %q", msg)
	}
}

// Al importar, lo parecido se dice pero no se elige solo; y al decir qué es, se mide como él.
func TestImportLikely(t *testing.T) {
	e := newWebEnv(t)
	ctx := t.Context()
	own, err := e.svc.store.addCustom(ctx, "ana", "Banco isométrico", "time")
	if err != nil {
		t.Fatal(err)
	}
	const chat = "## 5 May 2026\n\n[19:00] **You:** Press banca 3x8 60kg\nPlancha con rotación 2x30\nQuixtal 2x25\n"
	if _, _, body := e.upload("/importar", "ana", "chat.md", chat); !strings.Contains(body, "Se parece a «Plancha abdominal»") || strings.Count(body, `<option value="" selected>No importar</option>`) != 2 {
		t.Errorf("página:\n%s", body)
	}
	p, err := e.svc.previewImport(ctx, "ana", chat)
	if err != nil || len(p.Unknown) != 2 || len(p.Likely) != 1 || p.Likely[0].Key != "plank" {
		t.Fatalf("vista previa: %+v %v", p, err)
	}
	if n, _, err := e.svc.confirmImport(ctx, "ana", p.ID, map[string]string{"Plancha con rotación": "plank", "Quixtal": own}); err != nil || n != 1 {
		t.Fatalf("importar: %d %v", n, err)
	}
	l, err := e.svc.store.sessions(ctx, "ana", time.Time{}, e.svc.clock(), 0)
	if err != nil || len(l) != 1 || len(l[0].Exercises) != 3 {
		t.Fatalf("%+v %v", l, err)
	}
	if a, b := summarize(l[0].Exercises[1]), summarize(l[0].Exercises[2]); a != "2×30 s" || b != "2×25 s" {
		t.Errorf("medidas: %q %q", a, b)
	}
}

// El tipo de una serie se escribe, se ve, se cambia al corregirla y no se pierde si no se dice.
func TestSetType(t *testing.T) {
	e := newWebEnv(t)
	ctx, now := t.Context(), e.svc.clock()
	res, err := e.svc.record(ctx, "ana", "Press banca 1x8 40kg aprox, 2x5 70kg", now, "web")
	if err != nil {
		t.Fatal(err)
	}
	sets := func() []setDTO { return e.today("ana").Session.Exercises[0].Sets }
	types := func() string {
		var out []string
		for _, s := range sets() {
			if s.Type == nil {
				out = append(out, "-")
			} else {
				out = append(out, *s.Type)
			}
		}
		return strings.Join(out, " ")
	}
	want := func(when, w string) {
		t.Helper()
		if got := types(); got != w {
			t.Fatalf("%s: %q, y no %q", when, got, w)
		}
	}
	want("al escribirla", "ramp - -")
	page := "/sesion/" + strconv.FormatInt(res.SessionID, 10)
	_, body := e.get(page, "ana")
	if !strings.Contains(body, "40 kg · aproximación") || !strings.Contains(body, `8 × 40 kg <span class="muted">aproximación</span>`) || !strings.Contains(body, "2 series") || strings.Count(body, `<option value="aproximacion" selected>`) != 1 {
		t.Fatalf("sesión:\n%s", body)
	}

	edit := func(id string, more ...string) int {
		t.Helper()
		f := url.Values{"key": {"bench_press"}, "sesion": {strconv.FormatInt(res.SessionID, 10)}, "reps": {"6"}, "kg": {"70"}, "accion": {"guardar"}}
		for i := 0; i < len(more); i += 2 {
			f.Set(more[i], more[i+1])
		}
		code, _, _ := e.post("/serie/"+id, "ana", f)
		return code
	}
	ids := sets()
	edit(ids[1].ID, "tipo", setWork)
	want("de trabajo", "ramp work -")
	edit(ids[0].ID) // sin el campo, como está
	want("sin decirlo", "ramp work -")
	edit(ids[0].ID, "tipo", "")
	want("quitado", "- work -")
	if code := edit(ids[0].ID, "tipo", "otra"); code == http.StatusSeeOther {
		t.Error("acepta un tipo que no existe")
	}
	// Con lo que se veía por delante: si cambió solo el tipo, tampoco se pisa.
	edit(ids[1].ID, "tipo", setRamp, "antes", setLog{Reps: 6, Kg: 70}.seen())
	want("cambiada por otro lado", "- work -")
	edit(ids[1].ID, "tipo", setRamp, "antes", setLog{Reps: 6, Kg: 70, Type: setWork}.seen())
	want("viéndola bien", "- ramp -")

	// Por la API: se dice, se calla y se quita.
	save := func(typ any, code int) {
		t.Helper()
		s := obj{"id": setB, "reps": 5, "seconds": 0, "meters": 0, "kg": 70}
		if typ != nil {
			s["type"] = typ
		}
		e.op("ana", "set.save", obj{"exercise": "bench_press", "at": atNow, "set": s}, code, nil)
	}
	save("ramp", 200)
	want("nueva", "- ramp - ramp")
	save(nil, 200)
	want("corregida sin tipo", "- ramp - ramp")
	save("work", 200)
	want("de trabajo", "- ramp - work")
	save("", 200)
	want("sin tipo", "- ramp - -")
	save("otra", 400)
	if code, _, _ := e.post("/serie/"+ids[2].ID, "luis", url.Values{"key": {"bench_press"}, "reps": {"1"}, "tipo": {setRamp}}); code != http.StatusSeeOther {
		t.Errorf("otra persona: %d", code)
	}
	want("otra persona no la toca", "- ramp - -")
	apptest.NoPlain(t, e.env.DB, "entries", setRamp, setWork)

	// Lo guardado antes, sin tipo, no cambia al releerlo.
	if raw, _ := json.Marshal(setLog{Reps: 5, Kg: 70}); strings.Contains(string(raw), "tip") {
		t.Errorf("una serie sin tipo lo guarda: %s", raw)
	}
}

// Los récords no los marca una serie larga ni una de aproximación, y la página de un ejercicio
// que solo tiene de esas no se queda en blanco.
func TestLongSetsShow(t *testing.T) {
	e := newWebEnv(t)
	ctx, now := t.Context(), e.svc.clock()
	for i, text := range []string{"Press banca 3x8 60kg", "Press banca 3x50 45kg\nCurl de bíceps con mancuernas 3x20 10kg", "Press banca 1x3 90kg aprox\nCurl de bíceps con mancuernas 3x20 12kg"} {
		if _, err := e.svc.record(ctx, "ana", text, now.AddDate(0, 0, i-3), "web"); err != nil {
			t.Fatal(err)
		}
	}
	_, body := e.get("/ejercicio/bench_press", "ana")
	if !strings.Contains(body, "76 kg") || strings.Contains(body, "120 kg") || strings.Contains(body, "99 kg") {
		t.Errorf("press:\n%s", body)
	}
	if _, body = e.get("/ejercicio/dumbbell_curl", "ana"); !strings.Contains(body, "Carga máxima") || !strings.Contains(body, "<polyline") || !strings.Contains(body, "12 kg por lado") {
		t.Errorf("curl:\n%s", body)
	}
	for _, p := range []string{"/", "/progreso", "/analisis", "/analisis.csv", "/ejercicios"} {
		if code, body := e.get(p, "ana"); code != 200 || strings.Contains(body, "NaN") || strings.Contains(body, "Inf") {
			t.Errorf("%s: %d", p, code)
		}
	}
	var out historyOut
	if msg := apptest.Call(t, apptest.Session(t, e.env.MCP, "ana"), "entreno_historial", map[string]any{"ejercicio": "Press banca"}, &out); msg != "" || out.Record != "76 kg" || len(out.Veces) != 3 {
		t.Errorf("Talia: %q %+v", msg, out)
	}
}
