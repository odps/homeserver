package hilo

import (
	"net/http"
	"slices"
	"strconv"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
	"homeserver/platform/ops"
	"homeserver/platform/ui"
)

// ---- Antes de empezar ----

type welcomeData struct {
	ui.Page
	Form   string
	Thread *thread
	Usual  string // el tope que se propone
	Many   int64  // y para cuántas lecturas da
}

func (w *web) renderWelcome(rw http.ResponseWriter, r *http.Request, form string, bad error) error {
	steps := sampleSteps(stateRead, stateRead, stateRead, workReady, stateClosed, stateClosed)
	return w.Render(rw, r, "bienvenida.html", &welcomeData{ui.Page{Tabs: []ui.Tab{}, Error: bad, Field: "tope"}, form, lay(3, steps, "3", true), inEuros(defaultCapCents), readingsFor(defaultCapCents)})
}

// sampleSteps son los pasos de un hilo cualquiera, para dibujarlo.
func sampleSteps(states ...string) (out []stepDTO) {
	for i, state := range states {
		out = append(out, stepDTO{ID: strconv.Itoa(i), N: i + 1, State: state})
	}
	return out
}

func (w *web) start(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	cents, err := capOf(r)
	if err == nil {
		_, err = w.ops.start.Do(r.Context(), who, startIn{cents})
	}
	if err != nil {
		return again(err, func(bad error) error { return w.renderWelcome(rw, r, r.PostForm.Get("tope"), bad) })
	}
	return httpx.Back(rw, r, "/", "")
}

// ---- Hoy ----

// Lo que manda en la página de hoy.
const (
	heroRead    = "leer"
	heroWait    = "escribiendo"
	heroAsk     = "pedir"
	heroFailed  = "fallo"
	heroPath    = "camino"
	heroNoPath  = "sin camino"
	heroDoor    = "puerta"
	heroChoose  = "elegir"
	heroSearch  = "buscando"
	heroNoDoors = "sin puertas"
	heroNothing = "nada"
)

type todayData struct {
	ui.Page
	Today  todayOut
	Hero   string
	Capped bool // lo que manda está parado por el tope, o no ha salido y no queda para probar otra vez
	Money  money
	Lead   string
	Of     int
	Thread *thread
	Door   *doorView // la que manda, si es una puerta
	Review *reviewView
	Doors  doorsView   // las que se ven debajo
	New    []newView   // las recién elegidas, aún sin camino, que no son lo que manda
	Left   []burrowDTO // sin nada abierto, las últimas que dejó
	Paused int         // y cuántas son
	Wait   *waitView   // lo que manda se está escribiendo
	Last   *stepDTO    // qué releer mientras
	Watch  *watch
}

// Big dice si las puertas van en grande: solo cuando lo que toca es elegir una. Si no, son unas
// filas, para no competir con lo que manda.
func (d *todayData) Big() bool { return d.Hero == heroChoose }

// Aside dice si hay algo que poner al lado.
func (d *todayData) Aside() bool {
	return d.Review != nil || len(d.Today.Others) > 0 || len(d.New) > 0 || len(d.Doors.Items) > 0 && !d.Big()
}

type newView struct {
	burrowDTO
	Capped bool // parada por el tope
}

type reviewView struct {
	reviewDTO
	Step int64 // dónde se leyó
}

func (w *web) todayPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderToday(rw, r, who, nil)
}

func (w *web) renderToday(rw http.ResponseWriter, r *http.Request, who app.Identity, bad error) error {
	t, err := w.ops.today.Do(r.Context(), who, ops.Empty{})
	if err != nil {
		return err
	}
	if !t.Started {
		return w.renderWelcome(rw, r, inEuros(defaultCapCents), nil)
	}
	d := &todayData{Page: ui.Page{Title: "Hoy", Tab: "hoy", Error: bad}, Today: t}
	if d.Doors, err = w.viewDoors(r, who, t.Doors, t.Budget); err != nil {
		return err
	}
	d.Money = d.Doors.Money
	d.pick()
	if err := w.fill(r, who, d); err != nil {
		return err
	}
	if seconds := d.wait(); seconds > 0 && !d.Capped {
		d.Watch = w.watch(r, &d.Page, "/", seconds, !d.Aside() && !d.Big())
	}
	return w.Render(rw, r, "hoy.html", d)
}

// pick decide qué manda: la lectura de hoy; si no hay, el camino que se está trazando, y si no, una
// puerta.
func (d *todayData) pick() {
	t := d.Today
	switch {
	case t.Reading != nil:
		switch t.Reading.Step.State {
		case workReady:
			d.Hero = heroRead
		case workFailed:
			d.Hero = heroFailed
		case stateOpen:
			d.Hero, d.Capped = heroAsk, t.Budget.Reached
		default:
			d.Hero = heroWait
		}
	case len(t.Preparing) > 0:
		d.Hero = heroPath
		if t.Preparing[0].Path == workFailed {
			d.Hero = heroNoPath
		}
	case d.Doors.First() != nil:
		d.Hero, d.Door = heroDoor, d.Doors.First()
		d.Doors.Items = slices.DeleteFunc(slices.Clone(d.Doors.Items), func(x doorView) bool { return x.ID == d.Door.ID }) // ya está arriba
	case len(t.Doors.Items) > 0:
		d.Hero = heroChoose
	case working(t.Doors.Search):
		d.Hero, d.Capped = heroSearch, d.Doors.Wait.Capped
	case t.Doors.Search == workFailed:
		d.Hero = heroNoDoors
	default:
		d.Hero = heroNothing
	}
}

func (d *todayData) wait() int {
	switch d.Hero {
	case heroWait:
		return refreshWrite
	case heroPath, heroSearch:
		return refreshSoon
	case heroChoose:
		if d.Doors.Coming() != nil {
			return refreshWrite
		}
	}
	return 0
}

// fill pone lo que today.get no dice: la entradilla, el trozo de hilo, para cuándo estará, lo que
// dejó y dónde se leyó lo del repaso.
func (w *web) fill(r *http.Request, who app.Identity, d *todayData) error {
	if d.Hero == heroRead {
		full, err := w.ops.stepGet.Do(r.Context(), who, idIn{d.Today.Reading.Step.ID})
		if err != nil {
			return err
		}
		if full.Reading != nil {
			d.Lead = full.Reading.Lead
		}
	}
	return w.ops.svc.read(r.Context(), who.User, func(p person) error {
		if t := d.Today.Reading; t != nil {
			path, err := p.stepsOf(r.Context(), t.Burrow.Row)
			if err != nil {
				return err
			}
			d.Of, d.Thread = len(path), lay(t.Burrow.Row, dtos(path), t.Step.ID, true)
			if d.Hero == heroWait {
				wait, err := p.waitFor(r.Context(), jobWrite, t.Step.Row, t.Step.State)
				if err != nil {
					return err
				}
				d.Wait, d.Capped, d.Last = &wait, wait.Capped, lastRead(path)
			}
		}
		if d.Hero == heroFailed {
			ok, err := p.canRetry(r.Context(), jobWrite, d.Today.Reading.Step.Row)
			if err != nil {
				return err
			}
			d.Capped = !ok
		}
		for i, b := range d.Today.Preparing {
			wait, err := p.waitFor(r.Context(), jobPath, b.Row, b.Path)
			if err != nil {
				return err
			}
			switch {
			case i > 0 || d.Today.Reading != nil:
				d.New = append(d.New, newView{b, wait.Capped})
			case d.Hero == heroNoPath:
				ok, err := p.canRetry(r.Context(), jobPath, b.Row)
				if err != nil {
					return err
				}
				d.Capped = !ok
			default:
				d.Wait, d.Capped = &wait, wait.Capped
			}
		}
		if d.Hero == heroNothing {
			left, err := p.burrows(r.Context(), `b.state = 'paused' ORDER BY b.touched_at DESC, b.id DESC`)
			if err != nil {
				return err
			}
			d.Paused = len(left)
			for _, b := range left[:min(3, len(left))] {
				d.Left = append(d.Left, burrowOf(b))
			}
		}
		if v := d.Today.Review; v != nil {
			s, err := p.stepByUID(r.Context(), v.StepID)
			if err != nil {
				return err
			}
			d.Review = &reviewView{*v, s.ID}
		}
		return nil
	})
}

func (w *web) answer(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	id, err := w.uid(r, who, reviewUID)
	remembered := r.PostForm.Get("me_acordaba") == "1"
	if err == nil {
		_, err = w.ops.reviewAnswer.Do(r.Context(), who, answerIn{id, remembered})
	}
	if err != nil {
		return again(err, func(bad error) error { return w.renderToday(rw, r, who, bad) })
	}
	ok := "olvidado"
	if remembered {
		ok = "apuntado"
	}
	return httpx.Back(rw, r, "/", ok)
}
