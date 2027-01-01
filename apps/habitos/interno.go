package habitos

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
)

// Lo que pide la Agenda, por 127.0.0.1 y sin pasar por la pasarela. La persona va en el cuerpo,
// no en la URL.

// internalToday es POST /interno/hoy: las líneas del resumen de la mañana.
func (w *web) internalToday(rw http.ResponseWriter, r *http.Request) {
	w.internal(rw, r, "resumen de hoy", func(ctx context.Context, owner string) (any, error) {
		lines, err := w.svc.todayLines(ctx, owner)
		if lines == nil {
			lines = []string{}
		}
		return map[string]any{"lineas": lines}, err
	})
}

// internalDay es POST /interno/dia: los hábitos de hoy, para marcarlos en la portada.
func (w *web) internalDay(rw http.ResponseWriter, r *http.Request) {
	w.internal(rw, r, "hábitos de hoy", func(ctx context.Context, owner string) (any, error) { return w.svc.day(ctx, owner) })
}

func (w *web) internal(rw http.ResponseWriter, r *http.Request, what string, answer func(ctx context.Context, owner string) (any, error)) {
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
	out, err := answer(r.Context(), in.User)
	if err != nil {
		w.svc.log.Warn(what, "err", app.Cause(err))
		http.Error(rw, "error", http.StatusInternalServerError)
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(out)
}

// agendaDay son los hábitos de hoy tal como se enseñan, con las mismas cuentas que en Hoy.
type agendaDay struct {
	Day    string        `json:"dia"`
	Any    bool          `json:"hay"` // tiene alguno, aunque hoy no toque
	Habits []agendaHabit `json:"habitos"`
}

type agendaHabit struct {
	ID     int64  `json:"id"`
	Name   string `json:"nombre"`
	Emoji  string `json:"emoji,omitempty"`
	Letter string `json:"inicial,omitempty"` // si no tiene emoji
	How    string `json:"va,omitempty"`      // «3 de 8 vasos», «1 de 3 esta semana»
	Remind string `json:"aviso,omitempty"`
	Step   string `json:"paso,omitempty"` // lo que suma un toque; vacío, se marca y ya
	Done   bool   `json:"hecho"`
}

func (s *service) day(ctx context.Context, owner string) (agendaDay, error) {
	v, err := s.load(ctx, owner)
	if err != nil {
		return agendaDay{}, err
	}
	out := agendaDay{Day: fmtes.ISODay(v.today), Any: len(v.habits) > 0, Habits: []agendaHabit{}}
	for _, h := range v.active() {
		row := rowOf(h, v.m(h), v.today, v.today)
		if !row.Scheduled && !row.Done {
			continue
		}
		d := agendaHabit{ID: h.ID, Name: h.Name, Emoji: h.Emoji, Remind: h.Remind, Step: row.Step, Done: row.Done}
		if d.Emoji == "" {
			d.Letter = row.Letter
		}
		switch {
		case row.Amount:
			d.How = row.Value + " de " + row.Goal
		case row.Weekly:
			d.How = row.Week
		}
		out.Habits = append(out.Habits, d)
	}
	return out, nil
}
