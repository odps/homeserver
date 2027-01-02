package entreno

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
)

// Agenda: las rutinas con días fijos van al calendario «Rutinas» de la
// Agenda (que las sincroniza con el móvil y las tiene en cuenta al buscar
// huecos), y el resumen de la mañana de la Agenda pide aquí lo de hoy. Las
// dos apps hablan por 127.0.0.1, sin pasar por la pasarela.

type agendaClient struct {
	base string
	http *http.Client
	sign func(*http.Request) // env.SignTo("agenda")
}

func newAgenda(base string, sign func(*http.Request)) *agendaClient {
	return &agendaClient{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 10 * time.Second}, sign: sign}
}

// agendaRoutine es lo que se manda de cada rutina: el nombre, los días y la
// hora. Los ejercicios no salen de Entreno.
type agendaRoutine struct {
	ID      int64  `json:"id"`
	Name    string `json:"nombre"`
	Days    []int  `json:"dias"`
	Start   string `json:"hora,omitempty"`
	Minutes int    `json:"minutos,omitempty"`
}

// agendaResult es lo que contesta la Agenda.
type agendaResult struct {
	Agenda  bool   `json:"agenda"` // false: la persona no usa la Agenda
	Changed int    `json:"cambiadas"`
	Removed int    `json:"quitadas"`
	Error   string `json:"error"`
}

var errNoAgenda = errors.New("la agenda no responde")

func (a *agendaClient) push(ctx context.Context, owner string, list []agendaRoutine) (agendaResult, error) {
	var res agendaResult
	if list == nil {
		list = []agendaRoutine{}
	}
	body, _ := json.Marshal(map[string]any{"usuario": owner, "rutinas": list})
	req, err := http.NewRequestWithContext(ctx, "POST", a.base+"/interno/entreno/rutinas", strings.NewReader(string(body)))
	if err != nil {
		return res, err
	}
	req.Header.Set("Content-Type", "application/json")
	a.sign(req)
	resp, err := a.http.Do(req)
	if err != nil {
		return res, errNoAgenda
	}
	defer resp.Body.Close()
	derr := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&res)
	// Lo que cuente la Agenda queda en res.Error, no en el error, que acaba en
	// el log: podría repetir algo de lo que se le ha mandado.
	if resp.StatusCode != http.StatusOK {
		return res, fmt.Errorf("la agenda respondió %d", resp.StatusCode)
	}
	if derr != nil {
		return res, errors.New("la agenda ha respondido algo que no se entiende")
	}
	return res, nil
}

// agendaRoutines son las rutinas que van al calendario: las que deciden lo que toca. De un plan,
// las sesiones de esta semana en sus días, que son los suyos aunque alguna se haya retrasado: la
// Agenda solo sabe de días de la semana. Los de antes de empezar no se ponen.
func agendaRoutines(pr program, now time.Time) []agendaRoutine {
	out := []agendaRoutine{}
	for _, r := range pr.mine {
		if t := pr.turn; t != nil {
			if len(r.on(*t).Items) == 0 {
				continue
			}
			wait := fmtes.DaysBetween(dayOf(now), t.start(1))
			r.Days = slices.DeleteFunc(slices.Clone(r.Days), func(d int) bool {
				return (d-int(now.In(madrid).Weekday())+7)%7 < wait
			})
		}
		if len(r.Days) == 0 || r.NoAgenda {
			continue
		}
		out = append(out, agendaRoutine{ID: r.ID, Name: r.Name, Days: r.Days, Start: r.Hour, Minutes: r.Minutes})
	}
	return out
}

// syncAgenda manda a la Agenda las rutinas de la persona tal como están.
func (s *service) syncAgenda(ctx context.Context, owner string) (agendaResult, error) {
	if s.agenda == nil {
		return agendaResult{}, errNoAgenda
	}
	pr, err := s.program(ctx, owner, s.now())
	if err != nil {
		return agendaResult{}, err
	}
	return s.agenda.push(ctx, owner, agendaRoutines(pr, s.now()))
}

// syncAgendaQuiet es syncAgenda tras guardar o borrar una rutina: si la
// Agenda falla, queda en el log y se repite en un rato (syncAll).
func (s *service) syncAgendaQuiet(ctx context.Context, owner string) {
	if s.agenda == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := s.syncAgenda(ctx, owner); err != nil {
		s.log.Warn("rutinas a la agenda", "err", err)
		s.agendaJob.Soon(agendaRetry)
	}
}

const agendaRetry = 10 * time.Minute

// syncAll manda a la Agenda las rutinas de todos, una vez al día, por si no estaba cuando se
// guardaron. Que falle lo de uno no deja a los demás sin lo suyo.
func (s *service) syncAll(ctx context.Context) error {
	if s.agenda == nil {
		return nil
	}
	owners, err := s.store.routineOwners(ctx)
	for _, owner := range owners {
		_, oerr := s.syncAgenda(ctx, owner)
		err = errors.Join(err, oerr)
	}
	return err
}

// ---- Resumen de la mañana ----

const maxTodayItems = 8

// todayLines son las líneas de Entreno para el resumen de la mañana: la
// rutina de hoy (solo si tiene hoy como día fijo, o es día de plan) con lo propuesto, y la
// comida de ayer frente a los objetivos. Sin nada que decir, ninguna.
func (s *service) todayLines(ctx context.Context, owner string, now time.Time) ([]string, error) {
	var lines []string
	pr, err := s.program(ctx, owner, now)
	if err != nil {
		return nil, err
	}
	var today []routine
	if pr.turn == nil {
		i := slices.IndexFunc(pr.mine, func(r routine) bool { return r.falls(now.In(madrid)) })
		if i >= 0 {
			today = pr.mine[i : i+1]
		}
	} else if pr.turn.state != planWaiting {
		d, err := s.planDue(ctx, owner, pr, now)
		if err != nil {
			return nil, err
		}
		if d.days[0] != nil && !d.free {
			today = []routine{*d.days[0]}
		}
	}
	for _, r := range today {
		items, err := s.plan(ctx, owner, r, now)
		if err != nil {
			return nil, err
		}
		head := "Toca " + r.Name
		if r.Hour != "" {
			head += " a las " + r.Hour
		}
		if r.turn != nil {
			head += " (" + r.turn.text(now) + ")"
		}
		lines = append(lines, head+":")
		for i, it := range items {
			if i == maxTodayItems {
				lines = append(lines, fmt.Sprintf("• y %d más", len(items)-i))
				break
			}
			line := "• " + it.Name + ": " + it.Goal
			if it.Stalled {
				line += " (estancado: semana de descarga)"
			}
			lines = append(lines, line)
		}
	}

	g, err := s.store.goals(ctx, owner)
	if err != nil {
		return nil, err
	}
	yesterday := dayOf(now).AddDate(0, 0, -1)
	meals, err := s.store.meals(ctx, owner, yesterday, yesterday)
	if err != nil {
		return nil, err
	}
	goal := func() string {
		var parts []string
		if g.Kcal > 0 {
			parts = append(parts, thousands(g.Kcal)+" kcal")
		}
		if g.Prot > 0 {
			parts = append(parts, trimNum(g.Prot)+" g de proteína")
		}
		return strings.Join(parts, " y ")
	}
	switch {
	case len(meals) > 0:
		t := dayOfFood(yesterday, meals).Total
		line := fmt.Sprintf("Ayer comiste %s kcal y %s g de proteína", thousands(t.Kcal), trimNum(t.Prot))
		if g.Kcal > 0 || g.Prot > 0 {
			line += " (objetivo: " + goal() + ")"
		}
		lines = append(lines, line+".")
	case g.Kcal > 0 || g.Prot > 0:
		lines = append(lines, "Objetivo de hoy: "+goal()+".")
	}
	return lines, nil
}

// internalToday es POST /interno/hoy, solo para la Agenda.
func (w *web) internalToday(rw http.ResponseWriter, r *http.Request) {
	if !app.Internal(r) {
		http.Error(rw, "solo para las apps del servidor", http.StatusForbidden)
		return
	}
	var in struct {
		User string `json:"usuario"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in); err != nil || in.User == "" {
		http.Error(rw, "petición no válida", http.StatusBadRequest)
		return
	}
	lines, err := w.svc.todayLines(r.Context(), in.User, w.now())
	if err != nil {
		w.svc.log.Warn("resumen de hoy", "err", err)
		http.Error(rw, "error", http.StatusInternalServerError)
		return
	}
	if lines == nil {
		lines = []string{}
	}
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(map[string]any{"lineas": lines})
}

// agendaPost es el botón «Pasar a la Agenda» de Rutinas.
func (w *web) agendaPost(rw http.ResponseWriter, r *http.Request, who app.Identity) {
	res, err := w.svc.syncAgenda(r.Context(), who.User)
	switch {
	case err != nil:
		w.svc.log.Warn("rutinas a la agenda", "err", err)
		httpx.Back(rw, r, "/rutinas", "agenda-error")
	case !res.Agenda:
		httpx.Back(rw, r, "/rutinas", "agenda-no")
	default:
		httpx.Back(rw, r, "/rutinas", "agenda")
	}
}
