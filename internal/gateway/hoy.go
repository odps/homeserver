package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"homeserver/internal/gateway/hub"
)

// La franja «Hoy» del inicio: tres líneas como mucho de lo que las apps ya dan por su API, pedido
// en nombre de quien mira. El inicio no depende de ellas: se les pregunta a la vez, se espera
// topeHoy entre todas y la que no llega no sale. Lo que tarda más se queda para la próxima visita.
//
// Aquí no entran Cartera, Papeles, Gastos ni Dossier: el inicio se ve de pasada, y con gente al lado.

const (
	topeHoy   = 300 * time.Millisecond // lo que espera la página, a todas juntas
	plazoHoy  = 3 * time.Second        // lo que se le da a cada una, ya sin nadie esperando
	vidaHoy   = time.Minute            // lo que vale una respuesta; solo está en memoria
	vidaFallo = 15 * time.Second       // lo que se deja en paz a la que ha fallado
	maxHoy    = 4 << 20
	lineasHoy = 3
)

// Por orden de lo que menos puede esperar.
const (
	hoyCita = iota
	hoyVencidas
	hoyRutina
	hoyHabitos
	hoyLibro
)

// dePapeles es como empiezan las notas de los vencimientos que Papeles pone en la Agenda
// (deadlineEvent, en apps/agenda/papeles.go): su título es el nombre de un documento. Los de
// ahora lo dicen con source; las notas quedan por si la suite aún es la de antes.
const dePapeles = "Vencimiento de Papeles."

type lineaHoy struct {
	puesto int
	hub.LineaHoy
}

var appsHoy = []struct {
	app, op string
	lee     func(b []byte, now time.Time) ([]lineaHoy, error)
}{
	{"agenda", "today.get", hoyAgenda},
	{"entreno", "today.get", hoyEntreno},
	{"habitos", "today.get", hoyHabito},
	{"libros", "library.get", hoyLibros},
}

// hoyGuardado son las respuestas de cada cuenta. Solo las líneas ya hechas, no lo que mandó la app.
type hoyGuardado struct {
	mu sync.Mutex
	m  map[claveHoy]*consultaHoy
}

type claveHoy struct{ cuenta, user, app string }

// consultaHoy es una respuesta, o que se está pidiendo. Lo demás, solo con listo cerrado.
type consultaHoy struct {
	desde  time.Time
	listo  chan struct{}
	lineas []lineaHoy
	hasta  time.Time
}

func (c *consultaHoy) vieja(now time.Time) bool {
	select {
	case <-c.listo:
		return !now.Before(c.hasta)
	default:
		return false
	}
}

// llega la espera hasta topeHoy desde que se pidió: la que ya hizo esperar a una visita no hace
// esperar a la siguiente.
func (c *consultaHoy) llega(ctx context.Context) bool {
	tope := time.NewTimer(time.Until(c.desde.Add(topeHoy)))
	defer tope.Stop()
	select {
	case <-c.listo:
		return true
	case <-ctx.Done():
	case <-tope.C:
	}
	select {
	case <-c.listo:
		return true
	default:
		return false
	}
}

// pide da la que haya, o la empieza. Nunca hay dos a la vez de lo mismo: una app colgada no junta
// una petición por visita.
func (h *hoyGuardado) pide(k claveHoy, now time.Time, busca func() ([]lineaHoy, time.Time)) *consultaHoy {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.m[k]; c != nil && !c.vieja(now) {
		return c
	}
	if h.m == nil {
		h.m = map[claveHoy]*consultaHoy{}
	}
	maps.DeleteFunc(h.m, func(_ claveHoy, c *consultaHoy) bool { return c.vieja(now) })
	c := &consultaHoy{desde: time.Now(), listo: make(chan struct{})}
	h.m[k] = c
	go func() {
		defer close(c.listo)
		defer func() { recover() }() // sin líneas y ya vieja: es un adorno, y la pasarela, la puerta de todo
		c.lineas, c.hasta = busca()
	}()
	return c
}

// olvida es que esa persona acaba de cambiar algo en la app: al volver al inicio se pregunta otra vez.
func (h *hoyGuardado) olvida(user, app string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	maps.DeleteFunc(h.m, func(k claveHoy, _ *consultaHoy) bool { return k.user == user && k.app == app })
}

// franjaHoy son las líneas del inicio. Los fallos no salen en ningún sitio: de una app caída ya
// avisa la ronda.
func (g *gateway) franjaHoy(r *http.Request, v visita) (out []hub.LineaHoy) {
	now := g.clock()
	var pedidas []*consultaHoy
	for _, a := range appsHoy {
		spec, hay := g.apps[a.app]
		if !hay || spec.Hidden || !v.usuario.allows(a.app) {
			continue
		}
		ctx := context.WithoutCancel(r.Context()) // la espera es de la página; la respuesta sirve igual
		pedidas = append(pedidas, g.hoy.pide(claveHoy{v.Cuenta, v.User, a.app}, now, func() ([]lineaHoy, time.Time) {
			b, err := g.preguntaHoy(ctx, spec, a.op, v.quien)
			ahora, lineas := g.clock(), []lineaHoy(nil)
			if err == nil {
				lineas, err = a.lee(b, ahora.In(madrid))
			}
			if err != nil {
				return nil, ahora.Add(vidaFallo)
			}
			return lineas, ahora.Add(vidaHoy)
		}))
	}
	var list []lineaHoy
	for _, c := range pedidas {
		if c.llega(r.Context()) {
			list = append(list, c.lineas...)
		}
	}
	slices.SortStableFunc(list, func(a, b lineaHoy) int { return cmp.Compare(a.puesto, b.puesto) })
	for _, l := range list[:min(lineasHoy, len(list))] {
		l.App = g.appTitle(l.App)
		out = append(out, l.LineaHoy)
	}
	return out
}

func (g *gateway) preguntaHoy(ctx context.Context, a appSpec, op string, q quien) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, plazoHoy)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/v1/%s", a.Port, op), strings.NewReader("{}"))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-Prefix", "/"+a.Name)
	g.firmar(req.Header, a.Name, q)
	c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxHoy+1))
	switch {
	case err != nil:
		return nil, err
	case resp.StatusCode != http.StatusOK || len(b) > maxHoy || !bytes.HasPrefix(b, []byte("{")):
		return nil, errors.New("no contesta lo que se le pide")
	}
	return b, nil
}

// ---- Lo de cada una ----

// enlaceHoy es una ruta que da una app, si es de ella; si no, su portada.
func enlaceHoy(app, ruta string) string {
	if base := "/" + app + "/"; !strings.HasPrefix(ruta, base) || safeNext(ruta) != ruta {
		return base
	}
	return ruta
}

func lineaDe(puesto int, app, cuando, texto, ruta string) lineaHoy {
	return lineaHoy{puesto, hub.LineaHoy{App: app, Cuando: cuando, Texto: truncateRunes(texto, 120), Href: enlaceHoy(app, ruta)}}
}

// hoyAgenda: lo siguiente, que es una cita o una tarea con hora, y lo que se ha pasado. Lo de
// todos los días (el trabajo) no es noticia.
func hoyAgenda(b []byte, now time.Time) (out []lineaHoy, err error) {
	var d struct {
		Days []struct {
			Day     string `json:"day"`
			Entries []struct {
				Title   string `json:"title"`
				Day     string `json:"day"`
				LastDay string `json:"last_day"`
				Start   string `json:"start"`
				End     string `json:"end"`
				Routine bool   `json:"routine"`
				Notes   string `json:"notes"`
				Source  string `json:"source"`
				Path    string `json:"path"`
			} `json:"entries"`
		} `json:"days"`
		Tasks []struct {
			Title string `json:"title"`
			Day   string `json:"day"`
			Time  string `json:"time"`
			Done  bool   `json:"done"`
			Path  string `json:"path"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	hoy, hora := now.Format(time.DateOnly), now.Format("15:04")
	manana := time.Date(now.Year(), now.Month(), now.Day()+1, 12, 0, 0, 0, madrid).Format(time.DateOnly)

	// Gana lo que aún no ha empezado hoy; después lo que está pasando, lo de todo el día y lo de mañana.
	const (
		luego = iota
		ahora
		todoElDia
		mananaConHora
		mananaEntero
		nada
	)
	mejor, mejorHora, cita := nada, "", lineaHoy{}
	pon := func(rango int, h, titulo, ruta string) {
		if rango > mejor || rango == mejor && h >= mejorHora {
			return
		}
		cuando, corta := "hoy", strings.TrimPrefix(h, "0")
		switch rango {
		case luego:
			cuando = corta
		case ahora:
			cuando = "ahora"
		case mananaConHora:
			las := ", a las "
			if strings.HasPrefix(corta, "1:") {
				las = ", a la "
			}
			cuando, titulo = "mañana", titulo+las+corta
		case mananaEntero:
			cuando = "mañana"
		}
		mejor, mejorHora, cita = rango, h, lineaDe(hoyCita, "agenda", cuando, titulo, ruta)
	}
	for _, dia := range d.Days {
		for _, e := range dia.Entries {
			fin := e.End
			if fin == "00:00" { // acaba con el día
				fin = "24:00"
			}
			switch {
			case e.Routine || e.Title == "" || e.Source == "papeles" || strings.HasPrefix(e.Notes, dePapeles): // sin título: es de otra versión
			case dia.Day == hoy && e.Start == "":
				pon(todoElDia, "", e.Title, e.Path)
			case dia.Day == hoy && e.Day == hoy && e.Start >= hora:
				pon(luego, e.Start, e.Title, e.Path)
			case dia.Day == hoy && (e.LastDay > hoy || fin > hora):
				pon(ahora, e.Start, e.Title, e.Path)
			case dia.Day == manana && e.Day == manana && e.Start == "":
				pon(mananaEntero, "", e.Title, e.Path)
			case dia.Day == manana && e.Day == manana:
				pon(mananaConHora, e.Start, e.Title, e.Path)
			}
		}
	}
	vencidas, una := 0, lineaHoy{}
	for _, t := range d.Tasks {
		switch {
		case t.Done || t.Day == "" || t.Title == "":
		case t.Day < hoy || t.Day == hoy && t.Time != "" && t.Time < hora:
			vencidas++
			una = lineaDe(hoyVencidas, "agenda", "vencida", t.Title, t.Path)
		case t.Day == hoy && t.Time == "":
			pon(todoElDia, "", t.Title, t.Path)
		case t.Day == hoy:
			pon(luego, t.Time, t.Title, t.Path)
		}
	}
	if mejor != nada {
		out = append(out, cita)
	}
	if vencidas > 1 {
		una = lineaDe(hoyVencidas, "agenda", "", strconv.Itoa(vencidas)+" tareas vencidas", "")
	}
	if vencidas > 0 {
		una.Mal = true
		out = append(out, una)
	}
	return out, nil
}

func hoyEntreno(b []byte, now time.Time) ([]lineaHoy, error) {
	var d struct {
		Day  string `json:"day"`
		Week []struct {
			RoutineID string `json:"routine_id"`
		} `json:"week"`
		Routines []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"routines"`
		Session *struct {
			FinishedAt string `json:"finished_at"`
		} `json:"session"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	const gimnasio = "/entreno/gimnasio"
	switch {
	case d.Day != now.Format(time.DateOnly) || d.Session != nil && d.Session.FinishedAt != "":
	case d.Session != nil:
		return []lineaHoy{lineaDe(hoyRutina, "entreno", "ahora", "Entreno a medias", gimnasio)}, nil
	case len(d.Week) > 0:
		for _, r := range d.Routines {
			if r.ID != "" && r.Name != "" && r.ID == d.Week[0].RoutineID {
				return []lineaHoy{lineaDe(hoyRutina, "entreno", "hoy", "Toca "+r.Name, gimnasio)}, nil
			}
		}
	}
	return nil, nil
}

// hoyHabito cuenta como la app: de los de tantas veces por semana, solo el que ya no puede esperar
// a otro día.
func hoyHabito(b []byte, now time.Time) ([]lineaHoy, error) {
	var d struct {
		Today  string `json:"today"`
		Habits []struct {
			Name     string  `json:"name"`
			Archived bool    `json:"archived"`
			Kind     string  `json:"kind"`
			Target   float64 `json:"target"`
			Freq     string  `json:"freq"`
			Weekdays []int   `json:"weekdays"`
			Times    int     `json:"times"`
			WeekDone int     `json:"week_done"`
			Marks    []struct {
				Day    string  `json:"day"`
				Amount float64 `json:"amount"`
			} `json:"marks"`
		} `json:"habits"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	hoy, dia := now.Format(time.DateOnly), (int(now.Weekday())+6)%7+1 // 1, lunes
	if d.Today != hoy {
		return nil, nil
	}
	total, faltan := 0, []string{}
	for _, h := range d.Habits {
		meta := 1.0
		if h.Kind == "amount" && h.Target > 0 {
			meta = h.Target
		}
		hecho := false
		for _, m := range h.Marks {
			hecho = hecho || m.Day == hoy && m.Amount >= meta-1e-6
		}
		toca := true
		switch h.Freq {
		case "weekdays":
			toca = slices.Contains(h.Weekdays, dia)
		case "weekly":
			quedan := max(h.Times, 1) - h.WeekDone
			toca = hecho || quedan > 0 && quedan >= 8-dia
		}
		if h.Archived || h.Name == "" || !toca {
			continue
		}
		total++
		if !hecho {
			faltan = append(faltan, h.Name)
		}
	}
	n := len(faltan)
	if n == 0 {
		return nil, nil
	}
	texto := "Falta " + faltan[0]
	switch {
	case n == 2:
		texto = "Faltan " + faltan[0] + " y " + faltan[1]
	case n > 2:
		texto = fmt.Sprintf("Faltan %s, %s y %d más", faltan[0], faltan[1], n-2)
	}
	return []lineaHoy{lineaDe(hoyHabitos, "habitos", fmt.Sprintf("%d de %d", total-n, total), texto, "")}, nil
}

// hoyLibros es el último que se ha leído, si está empezado.
func hoyLibros(b []byte, _ time.Time) ([]lineaHoy, error) {
	var d struct {
		Reading []struct {
			Title    string `json:"title"`
			Path     string `json:"path"`
			Progress *struct {
				Fraction float64 `json:"fraction"`
			} `json:"progress"`
		} `json:"reading"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	if len(d.Reading) == 0 || d.Reading[0].Title == "" || d.Reading[0].Progress == nil {
		return nil, nil
	}
	l, pct := d.Reading[0], int(math.Round(d.Reading[0].Progress.Fraction*100))
	if pct < 1 || pct > 99 {
		return nil, nil
	}
	return []lineaHoy{lineaDe(hoyLibro, "libros", strconv.Itoa(pct)+" %", l.Title, l.Path)}, nil
}
