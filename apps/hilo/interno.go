package hilo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"homeserver/platform/app"
)

// internalToday es POST /interno/hoy, solo para la Agenda: la línea de los «Buenos días». El
// usuario va en el cuerpo, no en la dirección.
func (s *service) internalToday(rw http.ResponseWriter, r *http.Request) {
	if !app.Internal(r) {
		http.Error(rw, "solo para las apps del servidor", http.StatusForbidden)
		return
	}
	var in struct {
		User string `json:"usuario"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 4<<10)).Decode(&in); err != nil || in.User == "" {
		http.Error(rw, "petición no válida", http.StatusBadRequest)
		return
	}
	lines, err := s.todayLines(r.Context(), in.User)
	if err != nil {
		s.log.Warn("resumen de hoy", "err", app.Cause(err))
		http.Error(rw, "error", http.StatusInternalServerError)
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(map[string]any{"lineas": lines})
}

// todayLines es una línea, o ninguna: la lectura si está lista, y si no, el repaso o la puerta.
// Lo que se está escribiendo no se anuncia.
func (s *service) todayLines(ctx context.Context, owner string) ([]string, error) {
	lines := []string{}
	err := s.read(ctx, owner, func(p person) error {
		t, err := p.today(ctx)
		if errors.Is(err, app.ErrNotFound) { // nunca ha entrado
			return nil
		}
		if err != nil || !t.Started {
			return err
		}
		if t.Reading != nil && t.Reading.Step.State == workReady {
			lines = append(lines, "Hoy: "+t.Reading.Step.Question+minutes(t.Reading.Step.Minutes))
			return nil
		}
		if t.Review != nil {
			lines = append(lines, "¿Te acuerdas? "+t.Review.Question)
			return nil
		}
		if t.Reading != nil || len(t.Preparing) > 0 {
			return nil
		}
		for _, d := range t.Doors.Items {
			if d.Ready {
				lines = append(lines, "Una puerta nueva: "+d.Question)
				return nil
			}
		}
		return nil
	})
	return lines, err
}

func minutes(n int) string {
	if n == 0 {
		return ""
	}
	return " (" + strconv.Itoa(n) + " min)"
}
