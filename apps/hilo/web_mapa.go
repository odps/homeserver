package hilo

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
	"homeserver/platform/ops"
	"homeserver/platform/ui"
)

// ---- El mapa ----

// node es un paso en el hilo de pie: su nudo, el trozo que baja al siguiente y lo que se lee al
// lado.
type node struct {
	Step stepDTO
	Knot knot
	In   string  // el primero: por dónde entra el hilo
	Out  *strand // hasta el siguiente
	// Capped es que espera a que haya dinero, y no solo su turno.
	Capped bool
}

// Before son los pasos que hay que leer antes: «paso 2», «pasos 2 y 3».
func (n node) Before() string {
	var list []string
	for _, x := range n.Step.After {
		list = append(list, strconv.Itoa(x))
	}
	switch len(list) {
	case 0:
		return ""
	case 1:
		return "paso " + list[0]
	}
	last := len(list) - 1
	return "pasos " + strings.Join(list[:last], ", ") + " y " + list[last]
}

type burrowView struct {
	burrowDTO
	Nodes  []node
	Thread *thread
	Next   *stepDTO // el que toca
	Capped bool     // lo siguiente está parado por el tope, o no ha salido y no queda para probar otra vez
}

// viewBurrow dibuja una madriguera como la dan burrow.get y burrow.list, con su camino.
func viewBurrow(b burrowDTO) burrowView {
	v := burrowView{burrowDTO: b}
	now := ""
	if i := nextIn(b.Steps); i >= 0 && b.State != stateDone {
		v.Next, now = &b.Steps[i], b.Steps[i].ID
	}
	for i, s := range b.Steps {
		x := strandX(b.Row, i)
		n := node{Step: s, Knot: knotOf(s, now, x, strandY)}
		if i == 0 {
			n.In = down(strandW-x, x, false)
		}
		if i+1 < len(b.Steps) {
			ok := walked(s, b.Steps[i+1])
			n.Out = &strand{down(x, strandX(b.Row, i+1), loopAt(b.Row, i, ok)), !ok}
		}
		v.Nodes = append(v.Nodes, n)
	}
	v.Thread = lay(b.Row, b.Steps, now, false)
	return v
}

// stuck mira si lo siguiente de una madriguera está parado por el tope. wait es cómo va, o nil.
func (v *burrowView) stuck(ctx context.Context, p person) (wait *waitView, err error) {
	if v.Path == workFailed {
		ok, err := p.canRetry(ctx, jobPath, v.Row)
		v.Capped = !ok
		return nil, err
	}
	b, err := p.burrow(ctx, v.Row)
	if err == nil {
		wait, err = p.waitBurrow(ctx, b)
	}
	v.Capped = wait != nil && wait.Capped
	for i := range v.Nodes {
		v.Nodes[i].Capped = v.Capped
	}
	return wait, err
}

type mapData struct {
	ui.Page
	Open, Paused, Done []burrowView
	Ideas              int  // las que ha aprendido aquí, en todas: las que ya sabía no cuentan
	One                bool // solo tiene una madriguera
	More               string
	Empty              *thread // sin nada leído, un hilo por andar
}

// Aside dice si lo dejado y lo entero caben al lado: con una sola abierta, que no llena la página.
func (d *mapData) Aside() bool { return len(d.Open) == 1 && len(d.Paused)+len(d.Done) > 0 }

func (w *web) mapPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	list, err := w.ops.burrowList.Do(r.Context(), who, listIn{ops.PageIn{Limit: 60, Cursor: r.URL.Query().Get("desde")}})
	if err != nil {
		return err
	}
	d := &mapData{Page: ui.Page{Title: "Mapa", Tab: "mapa"}, More: list.NextCursor}
	for _, b := range list.Items {
		v := viewBurrow(b)
		switch v.State {
		case stateOpen:
			d.Open = append(d.Open, v)
		case statePaused:
			d.Paused = append(d.Paused, v)
		default:
			d.Done = append(d.Done, v)
		}
	}
	if len(d.Open)+len(d.Paused)+len(d.Done) == 0 {
		d.Empty = lay(3, sampleSteps(stateClosed, stateClosed, stateClosed, stateClosed, stateClosed, stateClosed), "", false)
	}
	if err := w.ops.svc.read(r.Context(), who.User, func(p person) error {
		for i := range d.Open {
			if _, err := d.Open[i].stuck(r.Context(), p); err != nil {
				return err
			}
		}
		read, err := p.steps(r.Context(), `s.state = 'read'`)
		for _, s := range read {
			if s.Opinion != opinionKnown {
				d.Ideas += len(s.Explica)
			}
		}
		if err != nil {
			return err
		}
		return p.tx.QueryRow(r.Context(), `SELECT count(*) = 1 FROM burrows WHERE owner = $1 AND state <> 'offered'`, p.owner).Scan(&d.One)
	}); err != nil {
		return err
	}
	return w.Render(rw, r, "mapa.html", d)
}

// ---- Una madriguera ----

type burrowPageData struct {
	ui.Page
	Burrow burrowView
	Money  money
	Wait   *waitView // lo siguiente se está preparando
	Watch  *watch
}

func (w *web) burrowPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderBurrow(rw, r, who, nil)
}

func (w *web) renderBurrow(rw http.ResponseWriter, r *http.Request, who app.Identity, bad error) error {
	id, err := w.uid(r, who, burrowUID)
	if err != nil {
		return err
	}
	b, err := w.ops.burrowGet.Do(r.Context(), who, idIn{id})
	if err != nil {
		return err
	}
	d := &burrowPageData{Burrow: viewBurrow(b.Burrow)}
	if d.Burrow.State == stateOpen {
		if err := w.ops.svc.read(r.Context(), who.User, func(p person) (err error) {
			d.Wait, err = d.Burrow.stuck(r.Context(), p)
			return err
		}); err != nil {
			return err
		}
	}
	set, err := w.ops.settingsGet.Do(r.Context(), who, ops.Empty{})
	if err != nil {
		return err
	}
	d.Page = ui.Page{Title: d.Burrow.Big, Tab: "mapa", Error: bad}
	d.Money = moneyOf(set.Budget, dayOf(w.ops.svc.now()))
	if d.Wait != nil && !d.Wait.Capped {
		seconds := refreshWrite
		if working(d.Burrow.Path) {
			seconds = refreshSoon
		}
		d.Watch = w.watch(r, &d.Page, at("madriguera", d.Burrow.Row), seconds, len(d.Burrow.Nodes) == 0)
	}
	return w.Render(rw, r, "madriguera.html", d)
}

func working(state string) bool { return state == workQueued || state == workWriting }

func (w *web) onBurrow(rw http.ResponseWriter, r *http.Request, who app.Identity, to, ok string, do func(id string) error) error {
	id, err := w.uid(r, who, burrowUID)
	if err == nil {
		err = do(id)
	}
	if err != nil {
		return again(err, func(bad error) error { return w.renderBurrow(rw, r, who, bad) })
	}
	return httpx.Back(rw, r, to, ok)
}

func (w *web) pause(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.onBurrow(rw, r, who, at("madriguera", httpx.ID(r)), "dejada", func(id string) error {
		_, err := w.ops.burrowPause.Do(r.Context(), who, idIn{id})
		return err
	})
}

func (w *web) resume(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.onBurrow(rw, r, who, at("madriguera", httpx.ID(r)), "vuelta", func(id string) error {
		_, err := w.ops.burrowResume.Do(r.Context(), who, idIn{id})
		return err
	})
}

func (w *web) remove(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.onBurrow(rw, r, who, "/mapa", "borrada", func(id string) error {
		_, err := w.ops.burrowDelete.Do(r.Context(), who, deleteIn{ID: id})
		return err
	})
}

// ---- Las puertas ----

type doorsData struct {
	ui.Page
	Doors doorsView
	Watch *watch
}

// doorsView son las puertas y si se pueden abrir.
type doorsView struct {
	Items  []doorView
	Search string
	Day    string
	Money  money
	Full   bool      // tres madrigueras abiertas: no cabe otra
	Wait   *waitView // se están buscando
	Swap   bool      // se pueden pedir otras, y hay con qué escribir una
	Asked  bool      // hoy ya ha pedido otras
	New    string    // lo que tardaría la que se eligiera ahora, con lo que tiene delante
}

type doorView struct {
	doorDTO
	Wait *waitView // la que se está escribiendo sola
}

// Coming es la que se está escribiendo sin que la haya elegido nadie, o nil.
func (v doorsView) Coming() *doorView {
	for i := range v.Items {
		if v.Items[i].Wait != nil {
			return &v.Items[i]
		}
	}
	return nil
}

// First es la que ya está escrita, o nil.
func (v doorsView) First() *doorView {
	for i := range v.Items {
		if v.Items[i].Ready {
			return &v.Items[i]
		}
	}
	return nil
}

// When dice cuándo se podría leer lo de una puerta.
func (v doorsView) When(d doorView) string {
	switch {
	case d.Ready:
		return "Ya está escrita"
	case d.Wait != nil && d.Wait.Ready != "":
		return "Se está escribiendo: estará hacia las " + d.Wait.Ready
	case d.Wait != nil:
		return "Ya se está preparando"
	case v.Money.Opens():
		return "Lista en " + v.New
	case v.Money.CapCents == 0:
		return "Con el tope a 0 € no se escribe"
	}
	if !v.Money.Raises() {
		return "Se escribirá el " + v.Money.Back
	}
	return "Se escribirá el " + v.Money.Back + ", o si subes el tope"
}

// Ask dice cuántas hay: se buscan de tres en tres, y no se buscan otras hasta que se acaban.
func (v doorsView) Ask() string {
	switch len(v.Items) {
	case 1:
		return "Una pregunta que no exige saber nada."
	case 2:
		return "Dos preguntas que no exigen saber nada."
	}
	return "Tres preguntas que no exigen saber nada."
}

func (w *web) doorsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderDoors(rw, r, who, nil)
}

func (w *web) renderDoors(rw http.ResponseWriter, r *http.Request, who app.Identity, bad error) error {
	set, err := w.ops.settingsGet.Do(r.Context(), who, ops.Empty{})
	if err != nil {
		return err
	}
	if !set.Settings.Started {
		return httpx.Back(rw, r, "/", "")
	}
	doors, err := w.ops.doorList.Do(r.Context(), who, ops.Empty{})
	if err != nil {
		return err
	}
	v, err := w.viewDoors(r, who, doors, set.Budget)
	if err != nil {
		return err
	}
	d := &doorsData{Page: ui.Page{Title: "Puertas", Tab: "puertas", Error: bad}, Doors: v}
	if v.Coming() != nil {
		d.Watch = w.watch(r, &d.Page, "/puertas", refreshWrite, false)
	} else if v.Wait != nil && !v.Wait.Capped {
		d.Watch = w.watch(r, &d.Page, "/puertas", refreshSoon, true)
	}
	return w.Render(rw, r, "puertas.html", d)
}

func (w *web) viewDoors(r *http.Request, who app.Identity, doors doorsOut, b budgetDTO) (v doorsView, err error) {
	day := dayOf(w.ops.svc.now())
	v = doorsView{Search: doors.Search, Day: isoDay(&day), Money: moneyOf(b, day), Swap: doors.CanRefresh}
	for _, d := range doors.Items {
		v.Items = append(v.Items, doorView{doorDTO: d})
	}
	err = w.ops.svc.read(r.Context(), who.User, func(p person) error {
		n, err := p.openBurrows(r.Context())
		if err != nil {
			return err
		}
		v.Full = n >= maxOpen
		set, err := p.profile(r.Context())
		if err != nil {
			return err
		}
		v.Asked = isoDay(set.Refreshed) == v.Day
		line, err := p.line(r.Context())
		if err != nil {
			return err
		}
		v.New = aboutFor(ifChosen(line))
		if working(doors.Search) {
			wait, err := p.waitFor(r.Context(), jobDoors, 0, doors.Search)
			if err != nil {
				return err
			}
			v.Wait = &wait
		}
		mine, err := p.doors(r.Context(), `d.state = 'offered' AND d.burrow_id IS NOT NULL`)
		if err != nil {
			return err
		}
		for _, d := range mine {
			b, err := p.burrow(r.Context(), *d.BurrowID)
			if err != nil {
				return err
			}
			wait, err := p.waitBurrow(r.Context(), b)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(v.Items, func(x doorView) bool { return x.Row == d.ID })
			if i >= 0 && wait != nil && !wait.Capped {
				v.Items[i].Wait = wait
			}
		}
		return nil
	})
	return v, err
}

func (w *web) otherDoors(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	if _, err := w.ops.doorRefresh.Do(r.Context(), who, refreshIn{r.PostForm.Get("dia")}); err != nil {
		return again(err, func(bad error) error { return w.renderDoors(rw, r, who, bad) })
	}
	return httpx.Back(rw, r, "/puertas", "")
}

// choose abre la madriguera de una puerta y, si su lectura ya está escrita, la lectura.
func (w *web) choose(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	id, err := w.uid(r, who, doorUID)
	var out chooseOut
	if err == nil {
		out, err = w.ops.doorChoose.Do(r.Context(), who, idIn{id})
	}
	if err != nil {
		return again(err, func(bad error) error { return w.renderDoors(rw, r, who, bad) })
	}
	var s *step
	if err := w.ops.svc.read(r.Context(), who.User, func(p person) error {
		path, err := p.stepsOf(r.Context(), out.Burrow.Row)
		s = next(path)
		return err
	}); err != nil {
		return err
	}
	if s == nil || s.State != workReady {
		return httpx.Back(rw, r, at("madriguera", out.Burrow.Row), "")
	}
	if _, err := w.ops.stepOpen.Do(r.Context(), who, idIn{s.UID}); err != nil && !app.IsBad(err) {
		return err
	}
	return httpx.Back(rw, r, at("paso", s.ID), "")
}
