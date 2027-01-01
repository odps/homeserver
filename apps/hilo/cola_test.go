package hilo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"homeserver/apps/hilo/telar"
	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/dbtest"
)

// crash hace que el proceso se «caiga» en mitad de una fase: el trabajo se queda apuntado como en
// marcha y nadie lo recoge.
func (e *testApp) crash(phase string) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(e.t.Context())
	reached := make(chan struct{})
	e.loom.hold = func(p string) {
		if p == phase {
			close(reached)
			<-ctx.Done()
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if did, err := e.svc.work(ctx); err != nil || !did {
				return
			}
		}
	}()
	select {
	case <-reached:
	case <-done:
		e.t.Fatalf("no llega a %s", phase)
	}
	// Como lo dejaría una caída: lo que se apunta al pararse bien no llega a la base.
	var id, attempts int64
	var run string
	if err := e.env.DB.QueryRow(e.t.Context(), `SELECT id, attempts, run::text FROM jobs WHERE state = 'running'`).Scan(&id, &attempts, &run); err != nil {
		e.t.Fatal(err)
	}
	cancel()
	<-done
	if _, err := e.env.DB.Exec(e.t.Context(), `UPDATE jobs SET state = 'running', attempts = $2, run = $3 WHERE id = $1`, id, attempts, run); err != nil {
		e.t.Fatal(err)
	}
	e.loom.hold = nil
	e.loom.took()
}

// Un trabajo a medias sigue tras reiniciar, sin pagar otra vez las fases que ya tenía.
func TestQueueSurvivesRestart(t *testing.T) {
	e := newTestApp(t)
	if _, err := e.ops.start.Do(t.Context(), who("ana"), startIn{40_00}); err != nil {
		t.Fatal(err)
	}
	e.crash("escribe 1")
	if n := e.scan(`SELECT count(*) FROM drafts`); n != 1 {
		t.Fatalf("%d fases guardadas", n)
	}
	before := e.scan(`SELECT micros FROM spending`)
	same(t, "sin recogerlo", e.work())

	again := newService(e.env, &fakeMotor{micros: oneAnswer}, e.loom.with, e.c.Now)
	again.reg = e.ops.reg
	if err := again.recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	same(t, "tras reiniciar", e.work(), "escribe 1")
	if string(e.loom.last.Guardado["guion"]) != `{"borrador":"Borrador secreto"}` {
		t.Errorf("lo guardado: %s", e.loom.last.Guardado["guion"])
	}
	if after := e.scan(`SELECT micros FROM spending`); after != before+oneAnswer {
		t.Errorf("cuesta %d más", after-before)
	}
	if !e.today("ana").Doors.Items[0].Ready {
		t.Error("no ha quedado lista")
	}
	if n := e.scan(`SELECT (SELECT count(*) FROM jobs) + (SELECT count(*) FROM drafts)`); n != 0 {
		t.Errorf("quedan %d filas de la cola", n)
	}
}

// Si es el trabajo el que tira el proceso, a la tercera se deja.
func TestCrashLoopEnds(t *testing.T) {
	e := newTestApp(t)
	if _, err := e.ops.start.Do(t.Context(), who("ana"), startIn{40_00}); err != nil {
		t.Fatal(err)
	}
	for range maxAttempts {
		e.crash("doors")
		if err := e.svc.recover(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	same(t, "tras tres caídas", e.work())
	if got := e.today("ana").Doors; got.Search != workFailed || !got.CanRefresh {
		t.Errorf("%+v", got)
	}
}

// Al parar se corta lo que se esté escribiendo, vuelve a la cola y ese intento no cuenta.
func TestStopDoesNotWait(t *testing.T) {
	e := newTestApp(t)
	if _, err := e.ops.start.Do(t.Context(), who("ana"), startIn{40_00}); err != nil {
		t.Fatal(err)
	}
	e.loom.hold = func(phase string) {
		if phase == "escribe 1" {
			e.svc.queue.stop()
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); e.svc.queue.run(t.Context()) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("sigue después de parar")
	}
	if n := e.scan(`SELECT count(*) FROM jobs WHERE state = 'queued' AND attempts = 0 AND run IS NULL`); n != 1 {
		t.Error("no ha vuelto a la cola como estaba")
	}
	if n := e.scan(`SELECT count(*) FROM drafts`); n != 1 {
		t.Error("ha perdido lo que ya estaba hecho")
	}
}

// La app entera, con un asistente que no contesta: para enseguida.
func TestServeStopsWhileWriting(t *testing.T) {
	asked := make(chan string, 10)
	assistant := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var in struct{ Model string }
		json.NewDecoder(r.Body).Decode(&in)
		asked <- r.URL.Path + " " + in.Model
		<-r.Context().Done()
	}))
	defer assistant.Close()
	dsn := dbtest.Database(t, "hilo")
	const addr = "127.0.0.1:18117"
	conf := map[string]string{"DATABASE_URL": dsn, "ADDR": addr, "DATA_DIR": t.TempDir(), "HS_DEV": "1", "ASISTENTE_URL": assistant.URL}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	logs := &apptest.Log{}
	done := make(chan error, 1)
	go func() { done <- app.Serve(ctx, Spec(), func(k string) string { return conf[k] }, logs.Logger()) }()
	var code int
	for range 100 {
		req, _ := http.NewRequest("POST", "http://"+addr+"/api/v1/hilo.start", strings.NewReader(`{"monthly_cap_cents":4000}`))
		for k, v := range map[string]string{"Content-Type": "application/json", "Idempotency-Key": "prueba-de-parada-1", "X-Auth-User": "ana"} {
			req.Header.Set(k, v)
		}
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
			code = res.StatusCode
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if code != http.StatusOK {
		t.Fatalf("empezar: %d\n%s", code, logs)
	}
	select {
	case got := <-asked:
		if got != "/interno/ia gpt-5.4" {
			t.Errorf("le pide %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no le pide nada al asistente\n%s", logs)
	}
	start := time.Now()
	stop()
	select {
	case err := <-done:
		if took := time.Since(start); err != nil || took > 3*time.Second {
			t.Errorf("tarda %s en parar: %v", took, err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no para")
	}
	pool, err := app.Connect(t.Context(), dsn, "hilo")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var state string
	var attempts int
	if err := pool.QueryRow(t.Context(), `SELECT state, attempts FROM jobs`).Scan(&state, &attempts); err != nil || state != "queued" || attempts != 0 {
		t.Errorf("queda %s, con %d intentos: %v\n%s", state, attempts, err, logs)
	}
	var micros int64
	if err := pool.QueryRow(t.Context(), `SELECT micros FROM spending`).Scan(&micros); err != nil || micros == 0 {
		t.Errorf("lo que se cortó también se paga: %d, %v", micros, err)
	}
}

// Lo que falla se repite dos veces, cada vez más tarde, y luego lo decide la persona. Lo gastado
// consta igual.
func TestRetries(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	e.open("ana", b.Steps[0].ID)
	spent := e.scan(`SELECT micros FROM spending`)
	e.loom.fail = &telar.NoPasa{Que: "la lectura", Fallos: []string{"cita secreta"}}
	state := func(want string) {
		t.Helper()
		e.tx("ana", func(p person) error {
			s, err := p.stepByUID(t.Context(), b.Steps[1].ID)
			if s.State != want {
				t.Errorf("está %s, quiero %s", s.State, want)
			}
			return err
		})
	}
	same(t, "la primera", e.work(), "guion 2")
	state(workQueued)
	e.c.Add(4 * time.Minute)
	same(t, "a los 4 minutos", e.work())
	e.c.Add(time.Minute)
	same(t, "a los 5", e.work(), "guion 2")
	e.c.Add(29 * time.Minute)
	same(t, "media hora casi", e.work())
	e.c.Add(time.Minute)
	same(t, "a la media hora", e.work(), "guion 2")
	state(workFailed)
	e.c.Add(1000 * time.Hour)
	same(t, "se rinde", e.work())
	if got := e.scan(`SELECT sum(micros) FROM spending`); got != spent+3*oneAnswer {
		t.Errorf("gastado %d, quiero %d", got-spent, 3*oneAnswer)
	}
	if strings.Contains(e.logs.String(), "secreta") {
		t.Error("el registro cita la lectura")
	}
	e.finish("ana", b.Steps[0].ID, "")
	same(t, "acabar la anterior no la repite sola", e.work())
	if s := e.today("ana").Reading.Step.State; s != workFailed {
		t.Errorf("hoy: %s", s)
	}
	e.loom.fail = nil
	if _, err := e.ops.stepWrite.Do(t.Context(), who("ana"), idIn{b.Steps[1].ID}); err != nil {
		t.Fatal(err)
	}
	same(t, "probar otra vez", e.work(), "guion 2", "escribe 2")
	state(workReady)
}

// Un pánico es un fallo más: ni tira la cola ni se queda a medias.
func TestPanicIsAFailure(t *testing.T) {
	e := newTestApp(t)
	e.loom.hold = func(string) { panic("de prueba") }
	e.begin("ana")
	if n := e.scan(`SELECT count(*) FROM jobs WHERE state = 'queued' AND attempts = 1`); n != 1 {
		t.Error("no vuelve a la cola")
	}
}

// Las puertas y el camino que no salen también se pueden pedir otra vez.
func TestFailedDoorsAndPath(t *testing.T) {
	e := newTestApp(t)
	e.loom.fail = errors.New("no ha salido")
	giveUp := func() {
		t.Helper()
		for range maxAttempts {
			e.work()
			e.c.Add(time.Hour)
		}
	}
	e.begin("ana")
	giveUp()
	if d := e.today("ana").Doors; d.Search != workFailed || !d.CanRefresh {
		t.Fatalf("%+v", d)
	}
	e.loom.fail = nil
	if _, err := e.ops.doorRefresh.Do(t.Context(), who("ana"), refreshIn{}); err != nil {
		t.Fatal(err)
	}
	e.work()
	if !e.today("ana").Doors.CanRefresh {
		t.Error("repetir la que no salió gasta la de hoy")
	}
	e.loom.fail = errors.New("no ha salido")
	door := e.today("ana").Doors.Items[1].ID
	if _, err := e.ops.doorChoose.Do(t.Context(), who("ana"), idIn{door}); err != nil {
		t.Fatal(err)
	}
	giveUp()
	if p := e.today("ana").Preparing; len(p) != 1 || p[0].Path != workFailed {
		t.Fatalf("%+v", p)
	}
	e.loom.fail = nil
	e.loom.took()
	if _, err := e.ops.doorChoose.Do(t.Context(), who("ana"), idIn{door}); err != nil {
		t.Fatal(err)
	}
	same(t, "elegirla otra vez", e.work(), "path", "guion 1", "escribe 1")
}

// setCap cambia el tope, en céntimos. Los que no se admiten de tan bajos se ponen a mano: es la forma
// corta de que quede poco.
func (e *testApp) setCap(user string, cents int64) settingsOut {
	e.t.Helper()
	if cents > 0 && cents < leastCap() {
		if _, err := e.env.DB.Exec(e.t.Context(), `UPDATE people SET cap_cents = $2 WHERE owner = $1`, user, cents); err != nil {
			e.t.Fatal(err)
		}
	}
	s, err := e.ops.settingsGet.Do(e.t.Context(), who(user), struct{}{})
	if err == nil && s.Settings.CapCents != cents {
		s, err = e.ops.settingsPatch.Do(e.t.Context(), who(user), settingsIn{ID: s.Settings.ID, CapCents: cents})
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// No se empieza nada para lo que no quede: un camino, con menos de 0,25 €, ni una lectura, con menos
// de 1,90. Con más dinero, o al mes siguiente, sigue lo que esperaba.
func TestCap(t *testing.T) {
	e := newTestApp(t)
	ctx := t.Context()
	if _, err := e.ops.start.Do(ctx, who("ana"), startIn{40_00}); err != nil {
		t.Fatal(err)
	}
	e.setCap("ana", 10+24) // cada respuesta son 10
	same(t, "con 24 céntimos no hay camino", e.work(), "doors")
	if b := e.today("ana").Budget; !b.Reached || b.SpentCents != 10 {
		t.Errorf("%+v", b)
	}
	e.begin("luis") // el tope es de cada uno
	if b := e.today("luis").Budget; b.Reached || b.SpentCents != 40 {
		t.Errorf("luis: %+v", b)
	}
	if nap, err := e.svc.nap(ctx); err != nil || nap != cappedNap {
		t.Errorf("con el tope duerme %s: %v", nap, err)
	}
	e.setCap("ana", 10+25)
	same(t, "con 25, sí", e.work(), "path")
	if s := e.setCap("ana", 20+159); !s.Budget.Reached {
		t.Errorf("con 1,59 €: %+v", s.Budget)
	}
	same(t, "con 1,59 € no hay lectura", e.work())
	if s := e.setCap("ana", 20+190); s.Budget.Reached {
		t.Errorf("con 1,90 €: %+v", s.Budget)
	}
	same(t, "con 1,90, sí", e.work(), "guion 1", "escribe 1")
	b := e.choose("ana", 0) // lo escrito se lee
	e.open("ana", b.Steps[0].ID)
	same(t, "otra vez en el tope", e.work())
	e.c.Set(time.Date(2026, 12, 1, 0, 1, 0, 0, e.c.Now().Location()))
	if b := e.today("ana").Budget; b.Reached || b.SpentCents != 0 {
		t.Errorf("en diciembre: %+v", b)
	}
	same(t, "en diciembre", e.work(), "guion 2", "escribe 2")
	e.setCap("ana", 0)
	e.finish("ana", b.Steps[0].ID, "")
	e.open("ana", b.Steps[1].ID)
	same(t, "con cero", e.work())
}

// De una lectura a medias solo hace falta que quede lo que le falta: si falla y se repite, lo que ya
// costaron sus fases no se vuelve a pedir. Con el tope a 0, no se acaba.
func TestHalfPaidGoesOn(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana") // 40
	b := e.choose("ana", 0)
	e.setCap("ana", 40+190)
	e.open("ana", b.Steps[0].ID)
	e.loom.hold = func(phase string) {
		if phase == "guion 2" { // esta sale; lo que falla es lo siguiente
			e.loom.mu.Lock()
			e.loom.fail = &statusError{"/interno/ia", http.StatusBadGateway}
			e.loom.mu.Unlock()
		}
	}
	same(t, "la primera", e.work(), "guion 2", "escribe 2")
	e.loom.fail, e.loom.hold = nil, nil
	e.c.Add(time.Hour)
	e.setCap("ana", 0)
	same(t, "con cero", e.work())
	e.setCap("ana", 60+179) // el guion fueron 10 céntimos, y falta casi todo
	same(t, "con 1,79 €", e.work())
	if s := e.setCap("ana", 60+180); !s.Budget.Reached {
		t.Errorf("%+v", s.Budget)
	}
	same(t, "con 1,80 €", e.work(), "escribe 2")
}

// «Dejar de escribir» no corta lo que está en marcha, no empieza nada más y guarda el tope que había.
func TestStopWriting(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	e.setCap("ana", 25_00)
	e.open("ana", b.Steps[0].ID)
	e.loom.hold = func(phase string) {
		if phase == "guion 2" {
			if s := e.setCap("ana", 0); s.Settings.CapCents != 0 || s.Settings.PrevCap != 25_00 {
				t.Errorf("parado: %+v", s.Settings)
			}
		}
	}
	same(t, "la que está en marcha se acaba", e.work(), "guion 2", "escribe 2")
	if s := e.burrow("ana", b.ID).Steps[1].Work; s != workReady {
		t.Errorf("queda %s", s)
	}
	e.finish("ana", b.Steps[0].ID, "")
	e.open("ana", b.Steps[1].ID)
	same(t, "y ninguna más", e.work())
	if s := e.setCap("ana", 0); s.Settings.PrevCap != 25_00 { // otra vez a 0 no lo pierde
		t.Errorf("parado dos veces: %+v", s.Settings)
	}
	e.setCap("ana", 25_00)
	same(t, "al volver", e.work(), "guion 3", "escribe 3")
}

// Un trabajo apunta cuándo empieza de verdad, y en la cola no ha empezado.
func TestStartedAt(t *testing.T) {
	e := newTestApp(t)
	if _, err := e.ops.start.Do(t.Context(), who("ana"), startIn{40_00}); err != nil {
		t.Fatal(err)
	}
	asked := e.c.Now()
	e.c.Add(7 * time.Minute)
	times := func(what string, started bool) {
		t.Helper()
		var at, created time.Time
		var began *time.Time
		if err := e.env.DB.QueryRow(t.Context(), `SELECT started_at, created_at, run_at FROM jobs`).Scan(&began, &created, &at); err != nil {
			t.Fatal(err)
		}
		if (began != nil) != started || started && !began.Equal(asked.Add(7*time.Minute)) || !created.Equal(asked) {
			t.Errorf("%s: empezado %v, pedido %v", what, began, created)
		}
	}
	times("en la cola", false)
	e.loom.fail = errors.New("no ha salido")
	e.loom.hold = func(string) { times("en marcha", true) }
	same(t, "las puertas", e.work(), "doors")
	times("a repetir", false)
}

// La puerta que se prepara sola no hace esperar a la que se ha elegido.
func TestChosenGoesFirst(t *testing.T) {
	e := newTestApp(t)
	if _, err := e.ops.start.Do(t.Context(), who("ana"), startIn{40_00}); err != nil {
		t.Fatal(err)
	}
	for range 2 { // las puertas y el camino de la primera; su lectura se queda en la cola
		if did, err := e.svc.work(t.Context()); err != nil || !did {
			t.Fatal(did, err)
		}
	}
	e.loom.took()
	e.c.Add(time.Minute)
	out, err := e.ops.doorChoose.Do(t.Context(), who("ana"), idIn{e.today("ana").Doors.Items[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	e.tx("ana", func(p person) error {
		line, err := p.line(t.Context())
		if err == nil && (len(line) != 2 || line[0].Spare || !line[1].Spare) {
			t.Errorf("la cola: %+v", line)
		}
		return err
	})
	for range 2 {
		if did, err := e.svc.work(t.Context()); err != nil || !did {
			t.Fatal(did, err)
		}
	}
	if got := e.burrow("ana", out.Burrow.ID).Steps[0].Work; got != workReady {
		t.Errorf("la elegida: %s", got)
	}
	if n := e.scan(`SELECT count(*) FROM jobs j JOIN burrows b ON b.id = j.burrow_id WHERE b.state = 'offered' AND j.state = 'queued'`); n != 1 {
		t.Errorf("la otra ya no espera: %d", n)
	}
}

// La cola se hace de mentira para saber cuánto falta.
func TestReadyIn(t *testing.T) {
	doors, path, write := measured[jobDoors].Takes, measured[jobPath].Takes, measured[jobWrite].Takes
	job := func(id int64, kind string) turn { return turn{ID: id, Kind: kind, Left: measured[kind].Takes} }
	spare := func(id int64, kind string) turn { return turn{id, kind, measured[kind].Takes, true} }
	for name, c := range map[string]struct {
		line []turn
		want time.Duration
	}{
		"sola":                         {[]turn{job(1, jobWrite)}, write},
		"en marcha, a mitad":           {[]turn{{ID: 1, Kind: jobWrite, Left: time.Minute}, job(2, jobWrite)}, time.Minute},
		"en marcha y tarde":            {[]turn{{ID: 1, Kind: jobWrite, Left: -time.Minute}}, -time.Minute},
		"detrás de otra":               {[]turn{{ID: 2, Kind: jobWrite, Left: time.Minute}, job(1, jobWrite), job(3, jobWrite)}, time.Minute + write},
		"detrás de una que va tarde":   {[]turn{{ID: 2, Kind: jobWrite, Left: -time.Hour}, job(1, jobWrite)}, write},
		"un camino y su lectura":       {[]turn{job(1, jobPath)}, path + write},
		"su lectura, detrás de otras":  {[]turn{job(1, jobPath), job(2, jobWrite)}, path + write + write},
		"detrás de un camino":          {[]turn{job(2, jobPath), job(1, jobWrite)}, path + write},
		"dos caminos":                  {[]turn{job(2, jobPath), job(1, jobPath)}, path + path + write + write},
		"la elegida, antes que otra":   {[]turn{job(1, jobPath), spare(2, jobWrite)}, path + write},
		"detrás de unas puertas":       {[]turn{job(2, jobDoors), job(1, jobWrite)}, doors + write},
		"la que se prepara sola":       {[]turn{job(2, jobPath), spare(1, jobWrite)}, path + write + write},
		"y la de unas puertas":         {[]turn{job(2, jobDoors), spare(1, jobWrite)}, doors + path + write},
		"unas puertas, tras una larga": {[]turn{{ID: 2, Kind: jobWrite, Left: time.Minute}, job(1, jobDoors)}, time.Minute + doors},
	} {
		if got := readyIn(c.line, 1); got != c.want {
			t.Errorf("%s: %s, quiero %s", name, got, c.want)
		}
	}
	if got := ifChosen([]turn{{ID: 1, Kind: jobWrite, Left: time.Minute}, job(2, jobWrite)}); got != time.Minute+path+write+write {
		t.Errorf("una puerta que se elige: %s", got)
	}
	if got := ifChosen([]turn{{ID: 1, Kind: jobWrite, Left: time.Minute}, spare(2, jobWrite)}); got != time.Minute+path+write {
		t.Errorf("una puerta que se elige, con otra que se prepara sola: %s", got)
	}
	for d, want := range map[time.Duration]string{doors: "medio minuto", write: "unos 20 minutos", path + write: "unos 25 minutos", time.Hour: "unos 60 minutos", 61 * time.Minute: "más de una hora"} {
		if got := aboutFor(d); got != want {
			t.Errorf("%s: %q", d, got)
		}
	}
	if got := ifChosen(nil); got != path+write {
		t.Errorf("sin nada delante: %s", got)
	}
}

// Lo que ya no quiere nadie se corta, y no se guarda.
func TestCutWhatNobodyWants(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 1)
	e.open("ana", b.Steps[0].ID)
	e.loom.hold = func(string) {
		if _, err := e.ops.burrowDelete.Do(t.Context(), who("ana"), deleteIn{ID: b.ID}); err != nil {
			t.Error(err)
		}
	}
	same(t, "borrada mientras se escribe", e.work(), "guion 2")
	e.loom.hold = nil
	if n := e.scan(`SELECT count(*) FROM jobs`); n != 0 {
		t.Errorf("quedan %d trabajos", n)
	}
	// Dejarla no corta lo que ya se está pagando: estará a la vuelta.
	b = e.choose("ana", 0)
	e.open("ana", b.Steps[0].ID)
	e.loom.hold = func(phase string) {
		if phase == "guion 2" {
			if _, err := e.ops.burrowPause.Do(t.Context(), who("ana"), idIn{b.ID}); err != nil {
				t.Error(err)
			}
		}
	}
	same(t, "dejada mientras se escribe", e.work(), "guion 2", "escribe 2")
	e.finish("ana", b.Steps[0].ID, "")
	if s := e.burrow("ana", b.ID).states(); s != "read ready closed closed closed" {
		t.Error(s)
	}
}

// Una respuesta que se paga y falla consta, y también lo que diga telar que no ha pasado por IA.
func TestMeter(t *testing.T) {
	e := newTestApp(t)
	e.today("ana")
	gone, cancel := context.WithCancel(t.Context())
	m := &meter{Motor: &fakeMotor{micros: 7, hold: func(string) { cancel() }}, s: e.svc, job: job{Owner: "ana"}}
	if _, err := m.IA(gone, telar.Peticion{}); err == nil {
		t.Fatal("no falla")
	}
	m.square(t.Context(), telar.Gasto{Micros: 10})
	m.square(t.Context(), telar.Gasto{Micros: 10})
	if n := e.scan(`SELECT micros FROM spending WHERE owner = 'ana'`); n != 10 || m.total() != 10 {
		t.Errorf("apuntado %d", n)
	}
}

// Si la base falla justo al apuntar cómo ha acabado un trabajo, no se queda «escribiéndose» hasta
// que se reinicie la app.
func TestQueueRecoversAfterDatabaseError(t *testing.T) {
	e := newTestApp(t)
	broken := false
	e.loom.hold = func(string) {
		if !broken {
			broken = true
			if _, err := e.env.DB.Exec(t.Context(), `ALTER TABLE jobs ADD CONSTRAINT rota CHECK (state <> 'queued') NOT VALID`); err != nil {
				t.Error(err)
			}
			panic("de prueba")
		}
	}
	if _, err := e.ops.start.Do(t.Context(), who("ana"), startIn{40_00}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.svc.queue.run(ctx) }()
	defer func() { cancel(); <-done }()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for range 200 {
			if ok() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s\n%s", what, e.logs)
	}
	wait("no falla la base", func() bool { return strings.Contains(e.logs.String(), "la cola no puede seguir") })
	if _, err := e.env.DB.Exec(t.Context(), `ALTER TABLE jobs DROP CONSTRAINT rota`); err != nil {
		t.Fatal(err)
	}
	e.svc.queue.poke()
	wait("nadie lo recoge", func() bool { d := e.today("ana").Doors.Items; return len(d) == 3 && d[0].Ready })
}

// Lo que falla en una madriguera que se ha dejado no se repite solo: a la vuelta se pide.
func TestPausedIsNotRetried(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	door := e.scan(`SELECT id FROM doors WHERE state = 'chosen'`)
	e.open("ana", b.Steps[0].ID)
	e.loom.fail = errors.New("no ha salido")
	e.loom.hold = func(string) {
		if _, err := e.ops.burrowPause.Do(t.Context(), who("ana"), idIn{b.ID}); err != nil {
			t.Error(err)
		}
	}
	same(t, "la que falla", e.work(), "guion 2")
	e.loom.fail, e.loom.hold = nil, nil
	e.c.Add(time.Hour)
	same(t, "una hora después", e.work())
	if s := e.burrow("ana", b.ID).states(); s != "ready closed closed closed closed" || e.scan(`SELECT count(*) FROM jobs WHERE state <> 'failed'`) != 0 {
		t.Errorf("queda %s", s)
	}
	// Elegir otra vez su puerta tampoco escribe nada; volver a ella, sí.
	e.tx("ana", func(p person) error {
		if _, err := p.tx.Exec(t.Context(), `UPDATE steps SET state = 'failed' WHERE n = 2 AND burrow_id IN (SELECT id FROM burrows WHERE state = 'paused')`); err != nil {
			return err
		}
		d, err := first(p.doors(t.Context(), `d.id = $2`, door))
		if err == nil {
			_, err = p.choose(t.Context(), d)
		}
		return err
	})
	same(t, "elegir la puerta de una dejada", e.work())
	if _, err := e.ops.burrowResume.Do(t.Context(), who("ana"), idIn{b.ID}); err != nil {
		t.Fatal(err)
	}
	same(t, "al volver", e.work(), "guion 2", "escribe 2")
}

// Probar otra vez lo que no salió porque el asistente no contestaba no paga de nuevo lo que ya
// estaba escrito. Si lo escrito es lo que no vale, se empieza de cero.
func TestTryAgainKeepsWhatIsPaid(t *testing.T) {
	for name, c := range map[string]struct {
		fail error
		want []string
	}{
		"el asistente no contesta": {&statusError{"/interno/ia", http.StatusBadGateway}, []string{"escribe 2"}},
		"el filtro la rechaza":     {&statusError{"/interno/ia", http.StatusUnprocessableEntity}, []string{"guion 2", "escribe 2"}},
		"no pasa":                  {&telar.NoPasa{Que: "la lectura"}, []string{"guion 2", "escribe 2"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTestApp(t)
			e.begin("ana")
			b := e.choose("ana", 0)
			e.open("ana", b.Steps[0].ID)
			e.loom.hold = func(phase string) {
				if phase == "guion 2" { // esta sale; lo que falla es lo siguiente
					e.loom.mu.Lock()
					e.loom.fail = c.fail
					e.loom.mu.Unlock()
				}
			}
			for range maxAttempts {
				e.work()
				e.c.Add(time.Hour)
			}
			if s := e.scan(`SELECT count(*) FROM jobs WHERE state = 'failed'`); s != 1 {
				t.Fatalf("no se ha rendido: %d", s)
			}
			e.loom.fail, e.loom.hold = nil, nil
			e.loom.took()
			e.finish("ana", b.Steps[0].ID, opinionLiked)
			if _, err := e.ops.stepWrite.Do(t.Context(), who("ana"), idIn{b.Steps[1].ID}); err != nil {
				t.Fatal(err)
			}
			same(t, "probar otra vez", e.work(), c.want...)
			if n := e.scan(`SELECT count(*) FROM drafts`); n != 0 {
				t.Errorf("quedan %d fases", n)
			}
		})
	}
}

// fails hace que falle, porque el asistente no contesta, lo que va detrás de una fase.
func (e *testApp) fails(after string) {
	e.loom.hold = func(phase string) {
		if phase == after {
			e.loom.mu.Lock()
			e.loom.fail = &statusError{"/interno/ia", http.StatusBadGateway}
			e.loom.mu.Unlock()
		}
	}
}

// Dejar una madriguera y volver no paga otra vez lo que ya se había escrito, ni si esperaba a repetirse
// ni si la dejan mientras falla.
func TestPauseKeepsWhatIsPaid(t *testing.T) {
	for _, during := range []bool{false, true} {
		e := newTestApp(t)
		e.begin("ana")
		b := e.choose("ana", 0)
		e.open("ana", b.Steps[0].ID)
		pause := func() {
			if _, err := e.ops.burrowPause.Do(t.Context(), who("ana"), idIn{b.ID}); err != nil {
				t.Fatal(err)
			}
		}
		e.fails("guion 2")
		if during {
			fail := e.loom.hold
			e.loom.hold = func(phase string) {
				if fail(phase); phase == "escribe 2" {
					pause()
				}
			}
		}
		e.work()
		e.loom.fail, e.loom.hold = nil, nil
		if !during {
			pause()
		}
		e.c.Add(time.Hour)
		same(t, "dejada", e.work())
		if w := e.burrow("ana", b.ID).Steps[1].Work; w != workNone {
			t.Errorf("dejada: %s", w)
		}
		if _, err := e.ops.burrowResume.Do(t.Context(), who("ana"), idIn{b.ID}); err != nil {
			t.Fatal(err)
		}
		same(t, "al volver", e.work(), "escribe 2")
	}
}

// Al parar la app no se aparca lo que se estaba acabando de una madriguera dejada: no ha fallado.
func TestStopIsNotAFailure(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	e.open("ana", b.Steps[0].ID)
	e.fails("guion 2")
	e.work()
	e.loom.fail = nil
	e.c.Add(time.Hour)
	e.loom.hold = func(phase string) {
		if phase == "escribe 2" { // el segundo intento
			if _, err := e.ops.burrowPause.Do(t.Context(), who("ana"), idIn{b.ID}); err != nil {
				t.Error(err)
			}
			e.svc.queue.stop()
		}
	}
	e.svc.queue.run(t.Context())
	if n := e.scan(`SELECT count(*) FROM jobs WHERE state = 'queued' AND attempts = 1`); n != 1 {
		t.Error("no ha vuelto a la cola")
	}
}

// Lo que ya se ha pagado y no se ha podido apuntar se debe: consta en cuanto la base vuelve, y hasta
// entonces no se empieza nada más.
func TestSpendingIsNotForgotten(t *testing.T) {
	e := newTestApp(t)
	e.begin("ana")
	b := e.choose("ana", 0)
	before := e.scan(`SELECT micros FROM spending`)
	alter := func(sql string) {
		t.Helper()
		if _, err := e.env.DB.Exec(t.Context(), `ALTER TABLE spending `+sql); err != nil {
			t.Fatal(err)
		}
	}
	alter(`ADD CONSTRAINT rota CHECK (false) NOT VALID`)
	e.open("ana", b.Steps[0].ID)
	if _, err := e.svc.work(t.Context()); err != nil {
		t.Fatal(err)
	}
	same(t, "con el gasto roto", e.loom.took(), "guion 2", "escribe 2")
	e.finish("ana", b.Steps[0].ID, "")
	e.open("ana", b.Steps[1].ID)
	if did, err := e.svc.work(t.Context()); did || err == nil {
		t.Errorf("empieza otra sin poder apuntarla: %v, %v", did, err)
	}
	alter(`DROP CONSTRAINT rota`)
	same(t, "al volver la base", e.work(), "guion 3", "escribe 3")
	if n := e.scan(`SELECT micros FROM spending`) - before; n != 4*oneAnswer {
		t.Errorf("constan %d", n)
	}
}

// Si el proceso se cae con algo pedido al modelo, lo cobran igual: al volver se apunta, una vez.
func TestCrashIsPaid(t *testing.T) {
	e := newTestApp(t)
	if _, err := e.ops.start.Do(t.Context(), who("ana"), startIn{40_00}); err != nil {
		t.Fatal(err)
	}
	in := telar.Peticion{Usuario: strings.Repeat("ñ", 3500), Salida: 40_000}
	flying := `SELECT count(*) FROM jobs WHERE asked <> '{}'`
	motor := &fakeMotor{micros: oneAnswer, hold: func(string) {
		if e.scan(flying) != 1 {
			t.Error("se pide sin apuntarlo antes")
		}
	}}
	j, ok, err := e.svc.claim(t.Context())
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := (&meter{Motor: motor, s: e.svc, job: j}).IA(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if e.scan(flying) != 0 {
		t.Error("contestada, y sigue pendiente")
	}
	for _, key := range []string{"2", "3"} { // y aquí se cae, con dos a la vez
		if err := e.svc.asking(t.Context(), j, key, in); err != nil {
			t.Fatal(err)
		}
	}
	e.c.Add(time.Minute)
	for range 2 {
		if err := e.svc.recover(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := e.scan(`SELECT micros FROM spending`), oneAnswer+2*lostCost(in, time.Minute); got != want {
		t.Errorf("constan %d, quiero %d", got, want)
	}
}

// La cola se despierta sola con lo nuevo.
func TestQueueWakes(t *testing.T) {
	e := newTestApp(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.svc.queue.run(ctx) }()
	if _, err := e.ops.start.Do(t.Context(), who("ana"), startIn{40_00}); err != nil {
		t.Fatal(err)
	}
	for range 200 {
		if d := e.today("ana").Doors.Items; len(d) == 3 && d[0].Ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	if got := e.loom.took(); !slices.Equal(got, []string{"doors", "path", "guion 1", "escribe 1"}) {
		t.Errorf("%q", got)
	}
}
