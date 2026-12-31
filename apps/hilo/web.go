package hilo

import (
	"context"
	"embed"
	"html/template"
	"math"
	"net/http"
	"strconv"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ops"
	"homeserver/platform/ui"
)

// Las páginas se hacen en el servidor y funcionan sin JavaScript. En las direcciones van ids,
// nunca lo que lee la persona. Lo que se puede hacer lo hacen las operaciones (ops.go): aquí solo
// se llama y se pinta. Lo que escribe el modelo es texto de fuera: sale siempre escapado.

//go:embed web
var webFS embed.FS

type web struct {
	*httpx.Site
	ops *operations
}

// piecePage es lo que recibe una pieza de hilo.html: lo suyo y dónde está la app, para sus enlaces.
type piecePage struct {
	Base string
	V    any
}

// inPage es la función «en»: from es la página, o la pieza que lleva dentro a otra.
func inPage(from, v any) piecePage {
	switch from := from.(type) {
	case ui.Data:
		return piecePage{from.Shell().Base, v}
	case piecePage:
		return piecePage{from.Base, v}
	}
	return piecePage{V: v}
}

func addWeb(env *app.Env, o *operations) error {
	site, err := httpx.New(env, ui.App{
		Title:  "Hilo",
		Accent: ui.Accent{Light: "#ac1986", Dark: "#ff7fd0"},
		Tabs: []ui.Tab{
			{Key: "hoy", Label: "Hoy", Path: "/", Icon: `<path d="M4 5.5c3-1 5.5-.6 8 1.3 2.5-1.9 5-2.3 8-1.3v12.8c-3-1-5.5-.6-8 1.3-2.5-1.9-5-2.3-8-1.3z"/><path d="M12 6.8v12.8"/>`},
			{Key: "mapa", Label: "Mapa", Path: "/mapa", Icon: `<path d="M7.5 6c5 0 9 .5 9 3.5S7.5 12 7.5 15s4 3 6.5 3"/><circle cx="5.3" cy="6" r="2"/><circle cx="16.5" cy="18" r="2.3"/>`},
			{Key: "puertas", Label: "Puertas", Path: "/puertas", Icon: `<path d="M6 20V5a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v15"/><path d="M3.5 20h17"/><path d="M14.5 12h.01"/>`},
			{Key: "ajustes", Label: "Ajustes", Path: "/ajustes", Icon: `<path d="M4 8h9M18.5 8H20M4 16h2M11.5 16H20"/><circle cx="15.7" cy="8" r="2.3"/><circle cx="8.7" cy="16" r="2.3"/>`},
		},
		Foot: "Lo que lees, cifrado en tu servidor.",
		Web:  webFS,
		Flashes: map[string]string{
			"apuntado": "Apuntado.",
			"leida":    "Leída.",
			"sabida":   "Dada por leída.",
			"olvidado": "Apuntado. Te lo vuelvo a preguntar en tres días.",
			"dejada":   "Ahí se queda. Vuelve cuando quieras.",
			"vuelta":   "Abierta otra vez.",
			"borrada":  "Borrada.",
			"tope":     "Tope cambiado.",
			"parado":   "Hecho. No se empieza nada más; si se está escribiendo algo, se acaba.",
		},
		Funcs: template.FuncMap{"en": inPage, "junto": tidy, "boca": mouth, "tarda": about},
		JS:    true,
	})
	if err != nil {
		return err
	}
	w := &web{site, o}
	w.Get("/{$}", w.todayPage)
	w.Post("/empezar", w.start)
	w.Post("/repaso/{id}", w.answer)

	w.Get("/paso/{id}", w.stepPage)
	w.Post("/paso/{id}/leer", w.openStep)
	w.Post("/paso/{id}/escribir", w.writeStep)
	w.Post("/paso/{id}/acabar", w.finishStep)
	w.Post("/paso/{id}/seguir", w.follow)

	w.Get("/mapa", w.mapPage)
	w.Get("/madriguera/{id}", w.burrowPage)
	w.Post("/madriguera/{id}/dejar", w.pause)
	w.Post("/madriguera/{id}/volver", w.resume)
	w.Delete("/madriguera/{id}", w.remove)

	w.Get("/puertas", w.doorsPage)
	w.Post("/puertas/otras", w.otherDoors)
	w.Post("/puerta/{id}", w.choose)

	w.Get("/ajustes", w.settingsPage)
	w.Post("/ajustes", w.saveSettings)
	w.Post("/ajustes/parar", w.stopWriting)
	return nil
}

// again vuelve a pintar la página con lo que no se ha podido hacer, si es algo que puede arreglar
// la persona.
func again(err error, page func(bad error) error) error {
	if app.IsBad(err) {
		return page(err)
	}
	return err
}

func at(kind string, id int64) string { return "/" + kind + "/" + strconv.FormatInt(id, 10) }

// uid es el id de fuera, el que usan las operaciones, de la fila que dice la dirección. Lo de otra
// persona no está.
func (w *web) uid(r *http.Request, who app.Identity, find func(ctx context.Context, p person, id int64) (string, error)) (uid string, err error) {
	err = w.ops.svc.read(r.Context(), who.User, func(p person) (err error) {
		uid, err = find(r.Context(), p, httpx.ID(r))
		return err
	})
	return uid, err
}

func stepUID(ctx context.Context, p person, id int64) (string, error) {
	s, err := p.step(ctx, id)
	return s.UID, err
}

func burrowUID(ctx context.Context, p person, id int64) (string, error) {
	b, err := p.burrow(ctx, id)
	return b.UID, err
}

func doorUID(ctx context.Context, p person, id int64) (string, error) {
	d, err := first(p.doors(ctx, `d.id = $2`, id))
	if err == nil && d.State == stateGone { // de una página vieja; puede que ya no quede otra que elegir
		err = app.Bad("Esa puerta ya no está.")
	}
	return d.UID, err
}

func reviewUID(ctx context.Context, p person, id int64) (string, error) {
	r, err := first(p.reviews(ctx, `r.id = $2`, id))
	return r.UID, err
}

// ---- El dinero ----

// defaultCapCents es el tope que se propone al empezar, el mismo que pone la tabla people.
const defaultCapCents = 40_00

// readingsFor son las lecturas para las que da un dinero, con lo que cuestan de media.
func readingsFor(cents int64) int64 { return max(0, cents) / measured[jobWrite].Cents }

// inEuros es una cantidad como se escribe en un formulario.
func inEuros(cents int64) string { return fmtes.Input(float64(cents)/100, 2) }

// money es el tope y lo gastado, como se cuentan.
type money struct {
	budgetDTO
	Back string // cuándo se vuelve a escribir: «1 de diciembre»
}

func moneyOf(b budgetDTO, day time.Time) money {
	return money{b, "1 de " + fmtes.Month(fmtes.AddMonths(fmtes.MonthOf(day), 1, 1))}
}

func (m money) Cap() string   { return euros(m.CapCents) }
func (m money) Spent() string { return euros(m.SpentCents) }

// Left son las lecturas que aún caben este mes.
func (m money) Left() int64 { return readingsFor(m.left()) }

// Opens dice si queda para abrir una puerta: su camino y su primera lectura.
func (m money) Opens() bool { return m.left() >= measured[jobPath].Cents+measured[jobWrite].Cents }

// Raises dice si el tope se puede subir.
func (m money) Raises() bool { return m.CapCents < maxCapCents }

// Fill es cuánto se llena la barra, de 0 a 100.
func (m money) Fill() int64 {
	if m.CapCents == 0 {
		return 100
	}
	return min(100, m.SpentCents*100/m.CapCents)
}

func euros(cents int64) string {
	if cents%100 == 0 {
		return fmtes.Num(float64(cents/100), 0) + "\u00a0€"
	}
	return fmtes.Num(float64(cents)/100, 2) + "\u00a0€"
}

// capOf lee el tope de un formulario, en euros.
func capOf(r *http.Request) (int64, error) {
	v, err := fmtes.ParseMoney(r.PostForm.Get("tope"))
	if err != nil || math.Abs(v) > 1e6 {
		return 0, ops.Invalid("tope", "El tope es un número de euros, de 0 a 100.")
	}
	return int64(math.Round(v * 100)), nil
}

type settingsData struct {
	ui.Page
	Money money
	Form  string // lo escrito, o el tope de ahora
	Busy  bool   // se está escribiendo algo, que se acaba aunque el tope sea 0
}

func (w *web) settingsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	return w.renderSettings(rw, r, who, "", nil)
}

func (w *web) renderSettings(rw http.ResponseWriter, r *http.Request, who app.Identity, form string, bad error) error {
	s, err := w.ops.settingsGet.Do(r.Context(), who, ops.Empty{})
	if err != nil {
		return err
	}
	if !s.Settings.Started {
		return httpx.Back(rw, r, "/", "")
	}
	if bad == nil {
		form = inEuros(s.Budget.CapCents)
		if s.Budget.CapCents == 0 { // para volver a escribir se propone el que tenía
			form = inEuros(s.Settings.PrevCap)
		}
	}
	busy := false
	if err := w.ops.svc.read(r.Context(), who.User, func(p person) error {
		running, err := p.jobs(r.Context(), `state = 'running'`)
		busy = len(running) > 0
		return err
	}); err != nil {
		return err
	}
	return w.Render(rw, r, "ajustes.html", &settingsData{ui.Page{Title: "Ajustes", Tab: "ajustes", Error: bad, Field: "tope"}, moneyOf(s.Budget, dayOf(w.ops.svc.now())), form, busy})
}

func (w *web) saveSettings(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	cents, err := capOf(r)
	if err == nil {
		err = w.setCap(r, who, cents)
	}
	if err != nil {
		return again(err, func(bad error) error { return w.renderSettings(rw, r, who, r.PostForm.Get("tope"), bad) })
	}
	if cents == 0 {
		return httpx.Back(rw, r, "/ajustes", "parado")
	}
	return httpx.Back(rw, r, "/ajustes", "tope")
}

func (w *web) stopWriting(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
	if err := w.setCap(r, who, 0); err != nil {
		return err
	}
	return httpx.Back(rw, r, "/ajustes", "parado")
}

func (w *web) setCap(r *http.Request, who app.Identity, cents int64) error {
	s, err := w.ops.settingsGet.Do(r.Context(), who, ops.Empty{})
	if err == nil {
		_, err = w.ops.settingsPatch.Do(r.Context(), who, settingsIn{ID: s.Settings.ID, CapCents: cents})
	}
	return err
}
