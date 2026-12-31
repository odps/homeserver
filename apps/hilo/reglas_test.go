package hilo

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/apps/hilo/telar"
	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/ops"
)

func same(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: %q, quiero %q", what, got, want)
	}
}

func refused(t *testing.T, what string, err error, says string) {
	t.Helper()
	if err == nil || !app.IsBad(err) || !strings.Contains(err.Error(), says) {
		t.Errorf("%s: %v, quiero «%s»", what, err, says)
	}
}

// Sin pulsar «Empezar» no se gasta nada, se haga lo que se haga.
func TestNothingBeforeStarting(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	if today := e.today("ana"); today.Started || len(today.Doors.Items) != 0 || today.Doors.CanRefresh || today.Budget.CapCents != 40_00 {
		t.Errorf("sin empezar: %+v", today)
	}
	_, err := e.ops.doorRefresh.Do(ctx, who("ana"), refreshIn{})
	refused(t, "pedir puertas", err, "tienes que empezar")
	s, err := e.ops.settingsGet.Do(ctx, who("ana"), ops.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ops.settingsPatch.Do(ctx, who("ana"), settingsIn{ID: s.Settings.ID, CapCents: 50_00}); err != nil {
		t.Error(err)
	}
	same(t, "trabajo sin empezar", e.work())
	for cents, says := range map[int64]string{-1: "de 0 a 100", 100_01: "de 0 a 100", 1: "Con menos de 2\u00a0€", 1_99: "Con menos de 2\u00a0€"} {
		_, err := e.ops.start.Do(ctx, who("ana"), startIn{cents})
		refused(t, "un tope que no vale", err, says)
	}
	if n := e.scan(`SELECT count(*) FROM jobs`); n != 0 {
		t.Errorf("%d trabajos sin haber empezado", n)
	}
}

// Al empezar salen tres puertas de campos distintos, una de pensar, y se escribe la primera. Y
// nada más, por muchos días que pasen: si no lee, no se gasta.
func TestStartWritesOneDoor(t *testing.T) {
	e := newTestApp(t)
	if _, err := e.ops.start.Do(t.Context(), who("ana"), startIn{40_00}); err != nil {
		t.Fatal(err)
	}
	if got := e.today("ana").Doors.Search; got != workQueued {
		t.Errorf("recién empezado: %s", got)
	}
	same(t, "al empezar", e.work(), "doors", "path", "guion 1", "escribe 1")
	today := e.today("ana")
	fields, thought := map[string]bool{}, 0
	for i, d := range today.Doors.Items {
		fields[d.Field] = true
		if d.Kind == "thought" {
			thought++
		}
		if d.Ready != (i == 0) {
			t.Errorf("puerta %d: lista %v", i, d.Ready)
		}
	}
	if len(today.Doors.Items) != 3 || len(fields) != 3 || thought != 1 {
		t.Errorf("las puertas: %+v", today.Doors.Items)
	}
	if today.Reading != nil || len(today.Preparing) != 0 {
		t.Errorf("la que se ha preparado sola sale como elegida: %+v", today)
	}
	if list, _ := e.ops.burrowList.Do(t.Context(), who("ana"), listIn{}); len(list.Items) != 0 {
		t.Error("y sale en el mapa")
	}
	// Empezar otra vez solo cambia el tope.
	if _, err := e.ops.start.Do(t.Context(), who("ana"), startIn{30_00}); err != nil {
		t.Fatal(err)
	}
	for range 40 {
		e.c.Add(24 * time.Hour)
		same(t, "sin leer", e.work())
	}
}

// Las tres de cada tanda son de campos distintos, y no se repite ni una semilla.
func TestSeedsAreSpread(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	for range 11 {
		e.c.Add(24 * time.Hour)
		if _, err := e.ops.doorRefresh.Do(t.Context(), who("ana"), refreshIn{}); err != nil {
			t.Fatal(err)
		}
		e.work()
	}
	var all []door
	e.tx("ana", func(p person) (err error) { all, err = p.doors(t.Context(), `true ORDER BY d.id`); return err })
	if len(all) != 36 {
		t.Fatalf("%d puertas", len(all))
	}
	titles, firsts := map[string]bool{}, 0
	for i := 0; i < len(all); i += 3 {
		fields, thought := map[string]bool{}, 0
		for j, d := range all[i : i+3] {
			if titles[d.Semilla.Titulo] {
				t.Errorf("se repite %s", d.Semilla.Titulo)
			}
			titles[d.Semilla.Titulo], fields[d.Semilla.Campo] = true, true
			if d.Semilla.Tipo == "pensar" {
				thought++
				if j == 0 {
					firsts++
				}
			}
			// 18 campos: hasta que salen todos no vuelve ninguno.
			for _, before := range all[max(0, i-6):i] {
				if before.Semilla.Campo == d.Semilla.Campo {
					t.Errorf("%s vuelve demasiado pronto", d.Semilla.Campo)
				}
			}
		}
		if len(fields) != 3 || thought != 1 {
			t.Errorf("tanda %d: %d campos y %d de pensar", i/3, len(fields), thought)
		}
	}
	if firsts == 12 {
		t.Error("la que se escribe sola es siempre de pensar")
	}
}

// Un paso se abre cuando se ha leído lo que necesita, y la siguiente se escribe al empezar esta.
func TestStepsOpenByIdeas(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	e.begin("ana")
	b := e.choose("ana", 0)
	if b.states() != "ready closed closed closed closed" {
		t.Fatalf("al elegirla: %s", b.states())
	}
	same(t, "elegir la que estaba lista", e.loom.took())
	if today := e.today("ana"); today.Reading == nil || today.Reading.Step.ID != b.Steps[0].ID || today.ReadToday {
		t.Errorf("hoy: %+v", today.Reading)
	}

	e.open("ana", b.Steps[0].ID)
	same(t, "al empezar a leer", e.work(), "guion 2", "escribe 2")
	if len(e.loom.last.Sabe) != 1 || e.loom.last.Sabe[0].ID != "idea-1" || e.loom.last.OtraPuerta == "" {
		t.Errorf("la segunda se escribe sin contar con la primera: %+v", e.loom.last)
	}
	// Escrita, pero aún no se entendería.
	second := b.Steps[1].ID
	full, err := e.ops.stepGet.Do(ctx, who("ana"), idIn{second})
	if err != nil || full.Step.State != "closed" || full.Reading != nil || !slices.Equal(full.Missing, []string{"Idea secreta 1."}) {
		t.Errorf("la segunda, antes de tiempo: %+v %v", full, err)
	}
	_, err = e.ops.stepOpen.Do(ctx, who("ana"), idIn{second})
	refused(t, "abrir la segunda", err, "aún no has leído")
	_, err = e.ops.stepFinish.Do(ctx, who("ana"), finishIn{second, opinionKnown})
	refused(t, "saltarse la segunda", err, "aún no has leído")

	e.finish("ana", b.Steps[0].ID, opinionLiked)
	if b = e.burrow("ana", b.ID); b.states() != "read ready closed closed closed" || b.Steps[0].Opinion != opinionLiked || b.Steps[0].ReadOn != "2026-11-09" {
		t.Errorf("tras leer la primera: %s %+v", b.states(), b.Steps[0])
	}
	same(t, "al acabarla", e.work()) // ya hay una esperando
	today := e.today("ana")
	if !today.ReadToday || today.Reading.Step.ID != second {
		t.Errorf("hoy, tras leer: %+v", today)
	}
	if full, err = e.ops.stepGet.Do(ctx, who("ana"), idIn{second}); err != nil || full.Reading == nil || full.Next == nil || full.Next.N != 3 {
		t.Fatalf("la segunda: %+v %v", full, err)
	}
	if s := full.Reading.Sections[0].Paragraphs[0].Sources; !slices.Equal(s, []int{1}) || !full.Reading.Sources[1].Check || full.Reading.Guess.Correct != 1 {
		t.Errorf("la lectura: %+v", full.Reading)
	}
	// Cambiar de opinión no la acaba otra vez.
	e.finish("ana", b.Steps[0].ID, opinionLost)
	if b = e.burrow("ana", b.ID); b.Steps[0].Opinion != opinionLost {
		t.Error("no cambia la opinión")
	}
	e.open("ana", second)
	e.work()
	if !slices.Equal(e.loom.last.Perdido, []string{"Lectura secreta 1"}) {
		t.Errorf("no se le dice que se ha perdido: %q", e.loom.last.Perdido)
	}

	// Hasta el final.
	for i := 1; i < 5; i++ {
		e.open("ana", b.Steps[i].ID)
		e.work()
		e.finish("ana", b.Steps[i].ID, "")
		e.work()
	}
	if b = e.burrow("ana", b.ID); b.State != stateDone || b.states() != "read read read read read" {
		t.Errorf("acabada: %s %s", b.State, b.states())
	}
	if n := e.scan(`SELECT count(*) FROM reviews`); n != 5 {
		t.Errorf("%d repasos", n)
	}
	_, err = e.ops.burrowPause.Do(ctx, who("ana"), idIn{b.ID})
	refused(t, "dejar una acabada", err, "la has acabado")
}

// Ninguna combinación de botones deja más de una lectura esperando en una madriguera, ni más de
// una puerta lista.
func TestNeverWritesAhead(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	check := func(when string) {
		t.Helper()
		if n := e.scan(`SELECT coalesce(max(n), 0) FROM (SELECT count(*) AS n FROM steps WHERE state IN ('queued', 'writing') OR state = 'ready' AND opened_at IS NULL GROUP BY burrow_id) x`); n > 1 {
			t.Errorf("%s: %d esperando en una madriguera", when, n)
		}
		if n := e.scan(`SELECT count(*) FROM burrows WHERE state = 'offered'`); n > 1 {
			t.Errorf("%s: %d puertas preparadas", when, n)
		}
	}
	e.begin("ana")
	b := e.choose("ana", 0)
	first := b.Steps[0].ID
	for range 3 { // el doble toque
		e.open("ana", first)
		check("abrir")
	}
	same(t, "abrirla tres veces", e.work(), "guion 2", "escribe 2")
	if _, err := e.ops.stepWrite.Do(ctx, who("ana"), idIn{first}); err != nil {
		t.Error(err)
	}
	same(t, "pedir la que ya está", e.work())
	e.finish("ana", first, "")
	e.finish("ana", first, opinionLiked)
	same(t, "acabarla dos veces", e.work())
	check("acabar")

	// Dejarla quita lo que espera turno; volver no pide lo que ya está.
	e.open("ana", b.Steps[1].ID)
	if _, err := e.ops.burrowPause.Do(ctx, who("ana"), idIn{b.ID}); err != nil {
		t.Fatal(err)
	}
	same(t, "dejarla antes de que se escriba la tercera", e.work())
	if b = e.burrow("ana", b.ID); b.State != statePaused || b.states() != "read ready closed closed closed" {
		t.Errorf("dejada: %s %s", b.State, b.states())
	}
	e.finish("ana", b.Steps[1].ID, "") // leer lo que quedó escrito se puede
	same(t, "leer en una dejada", e.work())
	_, err := e.ops.stepWrite.Do(ctx, who("ana"), idIn{b.Steps[2].ID})
	refused(t, "pedir en una dejada", err, "la has dejado")
	for range 2 {
		if _, err := e.ops.burrowResume.Do(ctx, who("ana"), idIn{b.ID}); err != nil {
			t.Fatal(err)
		}
		check("volver")
	}
	same(t, "volver", e.work(), "guion 3", "escribe 3")

	// Las otras puertas se escriben al elegirlas, y no caben más de tres abiertas.
	e.choose("ana", 0)
	e.choose("ana", 0)
	check("tres abiertas")
	if today := e.today("ana"); len(today.Doors.Items) != 0 || len(today.Others) != 2 || today.Doors.Search != workNone {
		t.Errorf("con tres abiertas: %+v", today)
	}
	// Ni se buscan otras, que se escribiría una que no se puede abrir.
	_, err = e.ops.doorRefresh.Do(ctx, who("ana"), refreshIn{})
	refused(t, "otras puertas con tres abiertas", err, "Deja una")
	if e.today("ana").Doors.CanRefresh {
		t.Error("ofrece buscar otras")
	}
	if _, err := e.ops.burrowPause.Do(ctx, who("ana"), idIn{b.ID}); err != nil {
		t.Fatal(err)
	}
	e.work() // al dejar una, sí
	if _, err := e.ops.burrowResume.Do(ctx, who("ana"), idIn{b.ID}); err != nil {
		t.Fatal(err)
	}
	_, err = e.ops.doorChoose.Do(ctx, who("ana"), idIn{e.today("ana").Doors.Items[0].ID})
	refused(t, "la cuarta", err, "tres madrigueras")
}

// Con una lectura esperando, volver a una madriguera no escribe además la que no salió.
func TestAgainDoesNotWriteAhead(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	e.open("ana", b.Steps[0].ID)
	e.work()
	e.finish("ana", b.Steps[0].ID, "")
	if _, err := e.env.DB.Exec(t.Context(), `UPDATE steps SET state = 'failed', unlocked = true WHERE n = 3`); err != nil {
		t.Fatal(err)
	}
	if s := e.burrow("ana", b.ID).states(); s != "read ready failed closed closed" {
		t.Fatal(s)
	}
	if _, err := e.ops.burrowResume.Do(t.Context(), who("ana"), idIn{b.ID}); err != nil {
		t.Fatal(err)
	}
	same(t, "volver a ella", e.work())
}

// «Ya lo sabía» sirve sin esperar a que esté escrita, y pide la siguiente.
func TestAlreadyKnown(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 1)
	e.finish("ana", b.Steps[0].ID, opinionKnown)
	if b = e.burrow("ana", b.ID); b.states() != "read queued closed closed closed" {
		t.Errorf("%s", b.states())
	}
	e.finish("ana", b.Steps[1].ID, opinionKnown) // aún en la cola
	same(t, "lo que se escribe", e.work(), "guion 3", "escribe 3")
	if n := e.scan(`SELECT count(*) FROM reviews`); n != 0 {
		t.Error("pregunta por lo que ya sabía")
	}
	e.open("ana", b.Steps[2].ID)
	e.finish("ana", b.Steps[2].ID, "")
	_, err := e.ops.stepFinish.Do(t.Context(), who("ana"), finishIn{b.Steps[3].ID, opinionLiked})
	refused(t, "gustarle una sin escribir", err, "no está escrita")
	_, err = e.ops.stepFinish.Do(t.Context(), who("ana"), finishIn{b.Steps[3].ID, "regular"})
	refused(t, "otra opinión", err, "liked, lost o known")
}

// Los repasos son a los 3, 10 y 30 días; quien no se acuerda lo vuelve a ver en tres.
func TestReviews(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	e.open("ana", b.Steps[0].ID)
	e.finish("ana", b.Steps[0].ID, "")
	start := e.c.Now()
	at := func(days int) *reviewDTO {
		e.c.Set(start.AddDate(0, 0, days))
		return e.today("ana").Review
	}
	answer := func(r *reviewDTO, ok bool) error {
		_, err := e.ops.reviewAnswer.Do(t.Context(), who("ana"), answerIn{r.ID, ok})
		return err
	}
	if at(2) != nil {
		t.Error("a los dos días ya pregunta")
	}
	r := at(3)
	if r == nil || r.Stage != 1 || r.Question == "" || r.Answer == "" || r.StepID != b.Steps[0].ID {
		t.Fatalf("a los tres: %+v", r)
	}
	if err := answer(r, true); err != nil {
		t.Fatal(err)
	}
	refused(t, "contestar dos veces", answer(r, true), "ya está contestado")
	if at(9) != nil {
		t.Error("a los nueve ya pregunta")
	}
	if r = at(10); r == nil || r.Stage != 2 {
		t.Fatalf("a los diez: %+v", r)
	}
	if err := answer(r, false); err != nil {
		t.Fatal(err)
	}
	if r = at(12); r != nil {
		t.Error("a los doce ya pregunta")
	}
	if r = at(13); r == nil || r.Stage != 2 {
		t.Fatalf("tras no acordarse: %+v", r)
	}
	if err := answer(r, true); err != nil {
		t.Fatal(err)
	}
	if at(32) != nil {
		t.Error("el tercero sale antes de tiempo")
	}
	if r = at(60); r == nil || r.Stage != 3 { // tarde, y solo uno
		t.Fatalf("el tercero: %+v", r)
	}
	if err := answer(r, true); err != nil {
		t.Fatal(err)
	}
	if at(500) != nil {
		t.Error("pregunta una cuarta vez")
	}
}

// «Otras puertas» es una vez al día, y tira la que se había preparado.
func TestRefreshOnceADay(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	e.begin("ana")
	old := e.today("ana").Doors
	if !old.CanRefresh {
		t.Error("no deja pedir otras")
	}
	_, err := e.ops.doorRefresh.Do(ctx, who("ana"), refreshIn{"2026-11-08"})
	refused(t, "las de ayer", err, "otro día")
	out, err := e.ops.doorRefresh.Do(ctx, who("ana"), refreshIn{"2026-11-09"})
	if err != nil || len(out.Items) != 0 || out.Search != workQueued || out.CanRefresh {
		t.Fatalf("%+v %v", out, err)
	}
	same(t, "otras", e.work(), "doors", "path", "guion 1", "escribe 1")
	_, err = e.ops.doorChoose.Do(ctx, who("ana"), idIn{old.Items[1].ID})
	refused(t, "una de las de antes", err, "Esa puerta ya no está")
	if strings.Contains(err.Error(), "otra") { // aún se están buscando: no hay ninguna otra que elegir
		t.Errorf("manda elegir otra: %v", err)
	}
	_, err = e.ops.doorRefresh.Do(ctx, who("ana"), refreshIn{})
	refused(t, "dos veces", err, "Mañana")
	e.c.Set(time.Date(2026, 11, 10, 0, 1, 0, 0, e.c.Now().Location()))
	if !e.today("ana").Doors.CanRefresh {
		t.Error("al día siguiente tampoco deja")
	}
}

// Sin con qué escribir otra no se cambian las puertas: se perdería la que ya está pagada. Tampoco por
// la API, y sin gastar la vez de hoy.
func TestRefreshNeedsMoney(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana") // 40 céntimos
	before := e.today("ana").Doors
	for cents, says := range map[int64]string{0: "el tope a 0\u00a0€", 30: "has llegado a los 0,30\u00a0€", 40 + 90: "Lo que queda este mes, 0,90\u00a0€, no llega para otra lectura."} {
		e.setCap("ana", cents)
		_, err := e.ops.doorRefresh.Do(t.Context(), who("ana"), refreshIn{})
		refused(t, "sin dinero", err, says)
		now := e.today("ana").Doors
		if now.CanRefresh || now.Search != workNone || len(now.Items) != 3 || now.Items[0] != before.Items[0] {
			t.Errorf("con %d céntimos: %+v", cents, now)
		}
	}
	// Para una lectura, sí; para buscar, trazar y escribir, no.
	need := newDoorCents()
	e.setCap("ana", 40+need-1)
	_, err := e.ops.doorRefresh.Do(t.Context(), who("ana"), refreshIn{})
	refused(t, "con 1,89 €", err, "Lo que queda este mes, 1,89\u00a0€, no llega para buscar otras puertas y escribir una.")
	if now := e.today("ana"); now.Budget.Reached || now.Doors.CanRefresh || now.Doors.Items[0] != before.Items[0] {
		t.Errorf("con 1,89 €: %+v", now)
	}
	e.setCap("ana", 40+need)
	if !e.today("ana").Doors.CanRefresh {
		t.Error("ha gastado la de hoy")
	}
	// Lo que se le ha pedido al modelo y no ha contestado también se va a pagar.
	if _, err := e.env.DB.Exec(t.Context(), `INSERT INTO jobs (owner, kind, burrow_id, state, run_at, created_at, asked)
		SELECT owner, 'path', id, 'running', $1, $1, jsonb_build_object('1', jsonb_build_object('at', $1::timestamptz, 'in', 35000, 'most', 100)) FROM burrows`, e.c.Now()); err != nil {
		t.Fatal(err)
	}
	if e.today("ana").Doors.CanRefresh {
		t.Error("no cuenta lo que está en marcha")
	}
	if _, err := e.env.DB.Exec(t.Context(), `DELETE FROM jobs`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ops.doorRefresh.Do(t.Context(), who("ana"), refreshIn{}); err != nil {
		t.Error(err)
	}
}

// El repaso sigue a la opinión: lo que ya sabía no se pregunta, y si se desdice, sí.
func TestReviewFollowsOpinion(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	id := b.Steps[0].ID
	e.open("ana", id)
	reviews := func(when string, want int64) {
		t.Helper()
		if n := e.scan(`SELECT count(*) FROM reviews WHERE done_at IS NULL`); n != want {
			t.Errorf("%s: %d repasos, quiero %d", when, n, want)
		}
	}
	e.finish("ana", id, opinionLiked)
	reviews("le ha gustado", 1)
	e.finish("ana", id, opinionKnown)
	reviews("ya lo sabía", 0)
	e.finish("ana", id, "") // sin opinión no cambia nada
	reviews("sin opinión", 0)
	e.finish("ana", id, opinionLost)
	reviews("se ha perdido", 1)
	due := e.scan(`SELECT id FROM reviews`)
	e.finish("ana", id, opinionLiked)
	reviews("le ha gustado otra vez", 1)
	if e.scan(`SELECT id FROM reviews`) != due {
		t.Error("cambia el repaso que ya tenía")
	}
	// El que ya se contestó del todo ni se borra ni vuelve.
	if _, err := e.env.DB.Exec(t.Context(), `UPDATE reviews SET done_at = now()`); err != nil {
		t.Fatal(err)
	}
	e.finish("ana", id, opinionKnown)
	e.finish("ana", id, opinionLiked)
	reviews("acabado", 0)
	if e.scan(`SELECT count(*) FROM reviews`) != 1 {
		t.Error("borra uno que ya está hecho")
	}
	// De lo que se dio por sabido sin escribirse no hay nada que preguntar.
	e.finish("ana", id, "")
	e.work()
	e.tx("ana", func(p person) error {
		_, err := p.tx.Exec(t.Context(), `UPDATE steps SET state = 'none', reading = NULL, written_at = NULL WHERE n = 2`)
		return err
	})
	e.finish("ana", b.Steps[1].ID, opinionKnown)
	e.finish("ana", b.Steps[1].ID, opinionLiked)
	reviews("sin lectura", 0)
}

// burrow.get da una sola madriguera con cada paso como está, y step.get, cómo va lo siguiente aunque
// aún no se entienda.
func TestBurrowGet(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	e.begin("ana")
	offered := e.scan(`SELECT id FROM burrows`)
	var uid string
	e.tx("ana", func(p person) error { b, err := p.burrow(ctx, offered); uid = b.UID; return err })
	if _, err := e.ops.burrowGet.Do(ctx, who("ana"), idIn{uid}); err != app.ErrNotFound {
		t.Errorf("una sin elegir: %v", err)
	}
	b := e.choose("ana", 0)
	get := func() burrowDTO {
		t.Helper()
		out, err := e.ops.burrowGet.Do(ctx, who("ana"), idIn{b.ID})
		if err != nil {
			t.Fatal(err)
		}
		return out.Burrow
	}
	next := func() stepDTO {
		t.Helper()
		out, err := e.ops.stepGet.Do(ctx, who("ana"), idIn{b.Steps[0].ID})
		if err != nil || out.Next == nil {
			t.Fatal(out.Next, err)
		}
		return *out.Next
	}
	now := get()
	if now.states() != "ready closed closed closed closed" || !slices.Equal(now.Steps[2].After, []int{2}) || now.Steps[0].After != nil {
		t.Errorf("%s, %v", now.states(), now.Steps[2].After)
	}
	if n := next(); n.N != 2 || n.State != stateClosed || n.Work != workNone {
		t.Errorf("antes de abrirla: %+v", n)
	}
	e.open("ana", b.Steps[0].ID)
	if n := next(); n.State != stateClosed || n.Work != workQueued {
		t.Errorf("en la cola: %+v", n)
	}
	e.loom.hold = func(string) {
		if n := next(); n.Work != workWriting {
			t.Errorf("escribiéndose: %+v", n)
		}
	}
	e.work()
	e.loom.hold = nil
	if n := next(); n.State != stateClosed || n.Work != workReady {
		t.Errorf("escrita: %+v", n)
	}
	e.finish("ana", b.Steps[0].ID, "")
	if s := get().states(); s != "read ready closed closed closed" {
		t.Error(s)
	}
	for state, want := range map[string]string{workNone: "open", workQueued: workQueued, workWriting: workWriting, workFailed: workFailed} {
		if _, err := e.env.DB.Exec(ctx, `UPDATE steps SET state = $1 WHERE n = 2`, state); err != nil {
			t.Fatal(err)
		}
		if got := get().Steps[1]; got.State != want || got.Work != state {
			t.Errorf("%s: %s, %s", state, got.State, got.Work)
		}
	}
	if _, err := e.ops.burrowGet.Do(ctx, who("luis"), idIn{b.ID}); err != app.ErrNotFound {
		t.Errorf("luis ve la de ana: %v", err)
	}
}

// El puente lleva a la puerta que se dio al escribirlo mientras siga ahí.
func TestBridge(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	e.begin("ana")
	first := e.choose("ana", 0)
	to := func(b burrowDTO) bridgeDTO {
		t.Helper()
		out, err := e.ops.stepGet.Do(ctx, who("ana"), idIn{b.Steps[0].ID})
		if err != nil || out.Reading == nil {
			t.Fatal(out.Reading, err)
		}
		return out.Reading.Bridge
	}
	door := e.today("ana").Doors.Items[0]
	if !strings.Contains(e.loom.last.OtraPuerta, door.Question) {
		t.Fatalf("se le da %q", e.loom.last.OtraPuerta)
	}
	if got := to(first); got.DoorID != door.ID || got.BurrowID != "" || got.Row != door.Row || got.Question == "" {
		t.Errorf("a una puerta que se puede elegir: %+v", got)
	}
	apptest.NoPlain(t, e.env.DB, "steps", door.ID, door.Question)
	second := e.choose("ana", 0)
	if got := to(first); got.BurrowID != second.ID || got.DoorID != "" || got.Row != second.Row {
		t.Errorf("a una puerta ya elegida: %+v", got)
	}
	third := e.choose("ana", 0) // sin más puertas, lleva a otra madriguera
	if got := to(third); got.BurrowID != second.ID && got.BurrowID != first.ID {
		t.Errorf("a otra madriguera: %+v", got)
	}
	gone := func(b burrowDTO) {
		t.Helper()
		if _, err := e.ops.burrowDelete.Do(ctx, who("ana"), deleteIn{ID: b.ID}); err != nil {
			t.Fatal(err)
		}
	}
	gone(second)
	if got := to(first); got.DoorID != "" || got.BurrowID != "" || got.Row != 0 || got.Question == "" {
		t.Errorf("a una borrada: %+v", got)
	}
	if got := to(third); got.BurrowID == second.ID {
		t.Errorf("a una borrada: %+v", got)
	}
}

// Lo que ya tiene algo escrito sigue con el puente que se le dio, aunque ahora haya otra puerta delante.
func TestBridgeSurvivesRetry(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	door := e.today("ana").Doors.Items[0]
	e.open("ana", b.Steps[0].ID)
	e.loom.hold = func(phase string) {
		if phase == "guion 2" { // esta sale; lo que falla es lo siguiente
			e.loom.mu.Lock()
			e.loom.fail = &statusError{"/interno/ia", http.StatusBadGateway}
			e.loom.mu.Unlock()
		}
	}
	e.work()
	given := e.loom.last.OtraPuerta
	e.loom.fail, e.loom.hold = nil, nil
	other := e.choose("ana", 0) // la de delante ya no es la misma
	e.c.Add(time.Hour)
	e.loom.took()
	same(t, "se repite", e.work(), "escribe 2")
	if e.loom.last.OtraPuerta != given || !strings.Contains(given, door.Question) {
		t.Errorf("ahora se le da %q, y antes %q", e.loom.last.OtraPuerta, given)
	}
	e.finish("ana", b.Steps[0].ID, "")
	out, err := e.ops.stepGet.Do(t.Context(), who("ana"), idIn{b.Steps[1].ID})
	if err != nil || out.Reading == nil || out.Reading.Bridge.BurrowID != other.ID {
		t.Errorf("%+v %v", out.Reading, err)
	}
}

// Borrar se lleva las lecturas, los repasos y de qué iba: solo queda el tema, para no ofrecerlo otra
// vez, y su pregunta no se le manda más al modelo.
func TestDeleteBurrow(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	other := e.choose("ana", 0) // su puente puede llevar a la primera
	e.tx("ana", func(p person) error {
		s, err := p.stepByUID(t.Context(), other.Steps[0].ID)
		if err != nil {
			return err
		}
		s.Bridge = bridge{Burrow: b.ID, Text: b.Question}
		return p.saveStepData(t.Context(), s.ID, s.stepData)
	})
	e.open("ana", b.Steps[0].ID)
	e.finish("ana", b.Steps[0].ID, "")
	if _, err := e.ops.burrowDelete.Do(t.Context(), who("ana"), deleteIn{ID: b.ID}); err != nil {
		t.Fatal(err)
	}
	same(t, "tras borrarla", e.work())
	if n := e.scan(`SELECT (SELECT count(*) FROM steps WHERE burrow_id = $1) + (SELECT count(*) FROM reviews) + (SELECT count(*) FROM jobs)`, b.Row); n != 0 {
		t.Errorf("quedan %d filas suyas", n)
	}
	e.tx("ana", func(p person) error {
		s, err := p.stepByUID(t.Context(), other.Steps[0].ID)
		if err != nil || s.Bridge != (bridge{}) {
			t.Errorf("el puente de la otra la guarda: %+v", s.Bridge)
		}
		doors, err := p.doors(t.Context(), `true ORDER BY d.id`)
		if len(doors) != 3 || doors[0].State != stateGone || doors[0].Semilla.Titulo == "" || doors[0].Puerta != (telar.Puerta{Campo: doors[0].Campo, Semilla: doors[0].Semilla}) {
			t.Errorf("su puerta: %+v", doors[0])
		}
		return err
	})
	if _, err := e.ops.doorRefresh.Do(t.Context(), who("ana"), refreshIn{}); err != nil {
		t.Fatal(err)
	}
	e.work()
	if seen := e.loom.seen; len(seen) != 2 || slices.Contains(seen, b.Question) || slices.Contains(seen, "") {
		t.Errorf("al modelo se le manda %q", seen)
	}
}

// El cuaderno de una persona no abre ni escribe nada de otra.
func TestNobodySeesOthers(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	e.open("ana", b.Steps[0].ID)
	e.finish("ana", b.Steps[0].ID, "")
	e.work()
	e.begin("luis")
	l := e.choose("luis", 0)
	if len(e.loom.last.Sabe) != 0 {
		t.Errorf("a luis se le escribe con lo que sabe ana: %+v", e.loom.last.Sabe)
	}
	if l.states() != "ready closed closed closed closed" {
		t.Errorf("luis: %s", l.states())
	}
	if list, _ := e.ops.burrowList.Do(t.Context(), who("luis"), listIn{}); len(list.Items) != 1 || list.Items[0].ID != l.ID {
		t.Errorf("el mapa de luis: %+v", list.Items)
	}
	if _, err := e.ops.stepGet.Do(t.Context(), who("luis"), idIn{b.Steps[0].ID}); err != app.ErrNotFound {
		t.Errorf("luis lee lo de ana: %v", err)
	}
	if ana, luis := e.today("ana").Budget.SpentCents, e.today("luis").Budget.SpentCents; ana != 60 || luis != 40 {
		t.Errorf("gasto: ana %d, luis %d", ana, luis)
	}
}

// Nada de lo que se lee queda en claro, tampoco a medio escribir.
func TestNoPlain(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	e.open("ana", b.Steps[0].ID)
	e.finish("ana", b.Steps[0].ID, opinionLost)
	secrets := []string{"Pregunta de prueba", "Pregunta grande", "Madriguera de prueba", "Paso de prueba", "secreta", "idea-1", "Borrador", "reloj", "sesenta", "lost", "historia", "mundo", "pensar"}
	e.loom.hold = func(phase string) {
		if phase == "escribe 2" {
			apptest.NoPlain(t, e.env.DB, "drafts", secrets...)
		}
	}
	if got := e.work(); !slices.Contains(got, "escribe 2") {
		t.Fatalf("no se ha mirado a medias: %q", got)
	}
	for _, table := range []string{"people", "burrows", "doors", "steps", "reviews", "spending", "changes"} {
		apptest.NoPlain(t, e.env.DB, table, secrets...)
	}
	// Ni en el registro, que tampoco dice de quién es.
	for _, s := range append(secrets, "ana") {
		if strings.Contains(e.logs.String(), s) {
			t.Errorf("el registro lleva %q: %s", s, e.logs)
		}
	}
}

func TestTodayTool(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	sess := apptest.Session(t, e.env.MCP, "ana")
	var out todayOut
	call := func() {
		t.Helper()
		out = todayOut{}
		if s := apptest.Call(t, sess, "hilo_hoy", nil, &out); s != "" {
			t.Fatal(s)
		}
	}
	if call(); out.Talk != nil {
		t.Error("cuenta una puerta que no ha elegido")
	}
	b := e.choose("ana", 0)
	if call(); out.Talk == nil || out.Talk.Read || !strings.Contains(out.Talk.Text, "Lectura secreta 1") {
		t.Errorf("la que toca: %+v", out.Talk)
	}
	e.open("ana", b.Steps[0].ID)
	e.work()
	e.finish("ana", b.Steps[0].ID, "")
	if call(); out.Talk == nil || !out.Talk.Read || !strings.Contains(out.Talk.Text, "Lectura secreta 1") {
		t.Errorf("la que acaba de leer: %+v", out.Talk)
	}
	if e.today("ana").Talk != nil {
		t.Error("la web también lo recibe")
	}
	// Lo más largo que puede ser cabe en la respuesta de una tool.
	e.tx("ana", func(p person) error {
		l := testReading(1)
		l.Apartados[0].Parrafos[0].Texto = strings.Repeat("Ñandú «así» y más. ", 1000)
		s, err := p.stepByUID(t.Context(), b.Steps[0].ID)
		if err != nil {
			return err
		}
		sealed, _ := p.box.SealJSON(sealReading, l)
		return p.one(t.Context(), `UPDATE steps SET reading = $3 WHERE owner = $1 AND id = $2`, s.ID, sealed)
	})
	if call(); !strings.HasSuffix(out.Talk.Text, "(sigue)") {
		t.Error("no dice que ha cortado")
	}
}

// La línea de los «Buenos días», y a quién se le da.
func TestInternalToday(t *testing.T) {
	e := newTestApp(t)
	line := func() string {
		t.Helper()
		lines, err := e.svc.todayLines(t.Context(), "ana")
		if err != nil || len(lines) > 1 {
			t.Fatal(lines, err)
		}
		return strings.Join(lines, "")
	}
	if line() != "" || e.scan(`SELECT count(*) FROM people`) != 0 {
		t.Error("habla de quien nunca ha entrado")
	}
	e.begin("ana")
	if got := line(); !strings.HasPrefix(got, "Una puerta nueva: ¿Pregunta de prueba") {
		t.Errorf("con una puerta: %q", got)
	}
	b := e.choose("ana", 0)
	if got := line(); got != "Hoy: "+b.Question+" (5 min)" {
		t.Errorf("con una lectura: %q", got)
	}
	e.open("ana", b.Steps[0].ID)
	e.finish("ana", b.Steps[0].ID, "")
	if got := line(); got != "" { // la siguiente se está escribiendo
		t.Errorf("escribiendo: %q", got)
	}
	e.c.Add(3 * 24 * time.Hour)
	if got := line(); got != "¿Te acuerdas? ¿Por qué era cómodo repartir en sesenta?" {
		t.Errorf("con un repaso: %q", got)
	}
	base := apptest.Serve(t, e.env)
	if code, _, _ := apptest.Do(t, "POST", base+"/interno/hoy", "ana", nil, "X-Forwarded-Prefix", "/hilo"); code != http.StatusForbidden {
		t.Errorf("a una persona: %d", code)
	}
	res, err := http.Post(base+"/interno/hoy", "application/json", strings.NewReader(`{"usuario":"ana"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("a la Agenda: %d", res.StatusCode)
	}
}

func TestPurge(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	e.choose("ana", 0)
	if _, err := e.ops.doorRefresh.Do(t.Context(), who("ana"), refreshIn{}); err != nil {
		t.Fatal(err)
	}
	e.work()
	if err := e.svc.purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := e.scan(`SELECT count(*) FROM doors`); n != 6 {
		t.Errorf("borra antes de tiempo: quedan %d", n)
	}
	e.c.Set(e.c.Now().AddDate(3, 0, 0))
	if err := e.svc.purge(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Se quedan la que lleva a su madriguera y las tres que aún se ofrecen.
	if doors, months := e.scan(`SELECT count(*) FROM doors`), e.scan(`SELECT count(*) FROM spending`); doors != 4 || months != 0 {
		t.Errorf("a los tres años: %d puertas y %d meses", doors, months)
	}
}

// Lo escrito a medias de algo que no salió se guarda para probar otra vez, pero no para siempre.
func TestPurgeDrafts(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	e.open("ana", b.Steps[0].ID)
	for _, c := range []struct {
		state string
		days  int
		left  int64
	}{{"running", 40, 1}, {"queued", 29, 1}, {"queued", 31, 0}, {"failed", 29, 1}, {"failed", 31, 0}} {
		if _, err := e.env.DB.Exec(t.Context(), `INSERT INTO drafts (job_id, phase, micros, sealed) SELECT id, 'guion', 1, 'x' FROM jobs ON CONFLICT DO NOTHING`); err != nil {
			t.Fatal(err)
		}
		if _, err := e.env.DB.Exec(t.Context(), `UPDATE jobs SET state = $1, run_at = $2`, c.state, e.c.Now().AddDate(0, 0, -c.days)); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.purge(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n := e.scan(`SELECT count(*) FROM drafts`); n != c.left {
			t.Errorf("%s, a los %d días: quedan %d", c.state, c.days, n)
		}
	}
}

// Apuntar un gasto cambia el rev de los ajustes, pero no es que alguien haya tocado el tope.
func TestSpendingIsNotAConflict(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	saw := e.setCap("ana", 30_00).Settings
	e.choose("ana", 1) // y gasta
	set := func(rev, cents int64) error {
		_, err := e.ops.settingsPatch.Do(t.Context(), who("ana"), settingsIn{ID: saw.ID, IfRev: ops.IfRev{Rev: rev}, CapCents: cents})
		return err
	}
	if err := set(saw.Rev, 0); err != nil {
		t.Error(err)
	}
	refused(t, "el tope ya es otro", set(saw.Rev, 20_00), "Ha cambiado")
}

// TestInternalErrors: un fallo no cuenta por qué, y el registro no lleva datos de nadie.
func TestInternalErrors(t *testing.T) {
	e := newTestApp(t)
	apptest.BrokenDatabase(t, e.env.DB, apptest.Serve(t, e.env)+"/", e.env.MCP, e.logs)
}
