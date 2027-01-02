package entreno

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

const painsShown = 100

// painPage es la página de las molestias: las últimas y el formulario.
type painPage struct {
	List    []painRow
	More    bool // hay más antiguas que no salen
	All     bool // se han pedido todas
	Form    painForm
	Zones   []painZone
	Confirm *painRow // la que se va a borrar
}

type painRow struct {
	UID, Date, Zone, Note string
	Level                 int
}

// painForm es lo escrito, para pintarlo otra vez si algo no vale.
type painForm struct{ Date, Zone, Side, Level, Note string }

// Levels son los valores de la escala.
func (painPage) Levels() []string {
	return []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "10"}
}

func (w *web) painsPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.renderPains(rw, r, who, pageData{}, painForm{Date: w.now().Format("2006-01-02")})
}

func (w *web) renderPains(rw http.ResponseWriter, r *http.Request, who app.Identity, d pageData, f painForm) {
	p := &painPage{Form: f, Zones: painZones, All: r.URL.Query().Get("todas") != ""}
	limit := painsShown + 1
	if p.All {
		limit = 0
	}
	list, err := w.svc.store.pains(r.Context(), who.User, time.Time{}, limit)
	if err != nil {
		w.fail(rw, r, "molestias", err)
		return
	}
	if p.More = !p.All && len(list) > painsShown; p.More {
		list = list[:painsShown]
	}
	row := func(x pain) painRow {
		z, _ := zoneOf(x.Zone)
		return painRow{x.UID, w.shortDate(x.Day), strings.TrimSpace(z.Label + " " + x.sideText()), x.Note, x.Level}
	}
	for _, x := range list {
		p.List = append(p.List, row(x))
	}
	if uid := r.URL.Query().Get("borrar"); uid != "" { // puede no estar entre las que salen
		x, err := w.svc.store.pain(r.Context(), who.User, uid)
		if errors.Is(err, errNotFound) {
			w.NotFound(rw, r)
			return
		}
		if err != nil {
			w.fail(rw, r, "molestias", err)
			return
		}
		p.Confirm = new(row(x))
	}
	d.Tab, d.Title, d.Pains = "cuerpo", "Molestias", p
	w.render(rw, r, "molestias.html", d)
}

func (w *web) painPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	if !httpx.Form(rw, r, 8<<10) {
		return
	}
	get := func(k string) string { return strings.TrimSpace(r.PostForm.Get(k)) }
	f := painForm{Date: get("fecha"), Zone: get("zona"), Side: get("lado"), Level: get("nivel"), Note: get("nota")}
	p := pain{Zone: f.Zone, Side: f.Side, Note: f.Note}
	var field string
	var err error
	if p.Day, err = w.atFor(f.Date); err != nil {
		field = "fecha"
	} else if f.Zone == "" {
		field, err = "zona", app.Bad("Elige la zona.")
	} else if p.Level, err = strconv.Atoi(f.Level); err != nil {
		field, err = "nivel", app.Bad("Elige cuánto, de 0 a 10.")
	} else {
		field, err = p.check()
	}
	if err != nil {
		w.renderPains(rw, r, who, pageData{Page: ui.Page{Error: app.Bad(sentence(err)), Field: field}}, f)
		return
	}
	if err := w.svc.store.addPain(r.Context(), who.User, p); err != nil {
		w.fail(rw, r, "molestias", err)
		return
	}
	httpx.Back(rw, r, "/molestias", "molestia")
}

func (w *web) painDelete(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	err := w.svc.store.deletePain(r.Context(), who.User, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		w.NotFound(rw, r)
		return
	}
	if err != nil {
		w.fail(rw, r, "molestias borrar", err)
		return
	}
	httpx.Back(rw, r, "/molestias", "molestia-borrada")
}
