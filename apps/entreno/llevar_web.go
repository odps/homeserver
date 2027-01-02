package entreno

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// Página /llevar: qué historial se baja la persona, entre qué días y en qué formato. Y /ia, el
// texto para pedirle un plan a una IA de fuera (llevar_ia.go). Ninguna manda nada a nadie.

type takePage struct {
	From, To string
	Presets  []presetLink
	Main     []takePart // salen marcadas
	Personal []takePart // salen sin marcar
	CSV      bool
}

type takePart struct {
	Key, Label, Help string
	On               bool
}

// takePageOf es la página con lo que diga la dirección; sin nada, lo de serie.
func (w *web) takePageOf(r *http.Request, who app.Identity) (*takePage, error) {
	q, today := r.URL.Query(), dayOf(w.now())
	pick := q["con"]
	if pick == nil && len(q["formato"]) == 0 { // al bajarlo siempre va el formato: sin nada marcado es sin nada
		pick = []string{pickSessions, pickCardio}
	}
	part := func(key, label, help string) takePart {
		return takePart{key, label, help, slices.Contains(pick, key)}
	}
	p := &takePage{From: q.Get("desde"), To: q.Get("hasta"), CSV: q.Get("formato") == "csv",
		Main: []takePart{part(pickSessions, "Sesiones", "cada serie, con su carga y su RIR"), part(pickCardio, "Cardio", "")},
		Personal: []takePart{part(pickWeight, "Peso y grasa", ""), part(pickMeasures, "Medidas", ""), part(pickFood, "Nutrición", "lo que has comido, con sus valores"),
			part(pickNotes, "Notas", "lo que has escrito en lo que marques")},
	}
	if p.To == "" {
		p.To = isoDay(today)
	}
	if p.From == "" {
		p.From = isoDay(weeksAgo(today, 4))
	}
	first, err := w.svc.store.firstDay(r.Context(), who.User)
	if err != nil {
		return nil, err
	}
	link := func(label string, from time.Time) {
		v := url.Values{"desde": {isoDay(from)}, "hasta": {isoDay(today)}}
		for _, k := range []string{"con", "formato"} {
			if q[k] != nil {
				v[k] = q[k]
			}
		}
		p.Presets = append(p.Presets, presetLink{label, httpx.Base(r) + "/llevar?" + v.Encode(), p.From == isoDay(from) && p.To == isoDay(today)})
	}
	link("4 semanas", weeksAgo(today, 4))
	link("12 semanas", weeksAgo(today, 12))
	link("Un año", today.AddDate(-1, 0, 1))
	if first != nil && !first.After(today) {
		link("Todo", *first)
	}
	return p, nil
}

// weeksAgo es el primero de los n × 7 días que acaban en today.
func weeksAgo(today time.Time, n int) time.Time { return today.AddDate(0, 0, 1-7*n) }

func (w *web) takePage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	w.renderTake(rw, r, who, ui.Page{})
}

func (w *web) renderTake(rw http.ResponseWriter, r *http.Request, who app.Identity, page ui.Page) {
	p, err := w.takePageOf(r, who)
	if err != nil {
		w.fail(rw, r, "llevar", err)
		return
	}
	page.Tab, page.Title = "rutinas", "Llevarte el historial"
	w.render(rw, r, "llevar.html", pageData{Page: page, Take: p})
}

// takeFile es el fichero. Lo que no vale vuelve al formulario, con lo elegido.
func (w *web) takeFile(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	q := r.URL.Query()
	bad := func(field, msg string) { w.renderTake(rw, r, who, ui.Page{Error: app.Bad(msg), Field: field}) }
	from, err := time.ParseInLocation(time.DateOnly, q.Get("desde"), madrid)
	if err != nil {
		bad("desde", "«Desde» no es una fecha.")
		return
	}
	to, err := time.ParseInLocation(time.DateOnly, q.Get("hasta"), madrid)
	if err != nil {
		bad("hasta", "«Hasta» no es una fecha.")
		return
	}
	if to.Before(from) {
		bad("hasta", "«Hasta» va antes que «Desde».")
		return
	}
	pick := map[string]bool{}
	for _, k := range q["con"] {
		pick[k] = true
	}
	format := "json"
	if q.Get("formato") == "csv" {
		if format = "csv"; !pick[pickSessions] {
			bad("con", "El CSV solo lleva las sesiones: márcalas, o elige JSON.")
			return
		}
		pick = map[string]bool{pickSessions: true, pickNotes: pick[pickNotes]}
	}
	if len(pick) == 0 {
		bad("con", "Marca qué quieres llevarte.")
		return
	}
	if pick[pickNotes] && len(q["con"]) == 1 {
		bad("con", "Las notas van con lo demás: marca también de qué.")
		return
	}
	h, err := w.svc.store.takeHistory(r.Context(), who.User, from, to, pick)
	if err != nil {
		w.fail(rw, r, "llevar", err)
		return
	}
	if h.empty() {
		bad("con", "No hay nada de lo marcado entre esas fechas.")
		return
	}
	var body []byte
	if format == "json" {
		if body, err = outJSON(h); err != nil {
			w.fail(rw, r, "llevar", err)
			return
		}
	}
	head := rw.Header()
	head.Set("Cache-Control", "no-store")
	head.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="entreno-historial-%s_%s.%s"`, h.From, h.To, format))
	if format == "json" {
		head.Set("Content-Type", "application/json; charset=utf-8")
		rw.Write(body)
		return
	}
	head.Set("Content-Type", "text/csv; charset=utf-8")
	h.csv(rw)
}

type aiPage struct {
	Plan     string // el que se sigue; vacío, ninguno
	WithPlan bool
	Weeks    int // de historial; 0, sin él
	Text     string
	Letters  string
}

// aiPage es el texto para una IA. Sin marcar nada no lleva más que el formato, el catálogo y
// los nombres de los ejercicios propios.
func (w *web) aiPage(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	q := r.URL.Query()
	p := &aiPage{WithPlan: q.Get("plan") == "1"}
	switch q.Get("historial") {
	case "4":
		p.Weeks = 4
	case "8":
		p.Weeks = 8
	case "12":
		p.Weeks = 12
	}
	if err := w.svc.store.aiText(r.Context(), who.User, dayOf(w.now()), p); err != nil {
		w.fail(rw, r, "ia", err)
		return
	}
	w.render(rw, r, "ia.html", pageData{Page: ui.Page{Tab: "rutinas", Title: "Copiar para una IA", Script: "ia.js"}, AI: p})
}
