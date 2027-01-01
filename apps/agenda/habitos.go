package agenda

import (
	"context"
	"net/http"
	"slices"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/httpx"
)

// Los hábitos de hoy en la portada. Son de la app Hábitos (platform/juntas): se le piden al
// abrirla, se marcan en ella y aquí no se guarda nada.

const habitsApp = "habitos"

// habitsWait es lo más que los espera la portada.
const habitsWait = 1500 * time.Millisecond

// habitsDay es lo que contesta Hábitos en /interno/dia.
type habitsDay struct {
	Day    string      `json:"dia"`
	Any    bool        `json:"hay"` // tiene alguno, aunque hoy no toque
	Habits []habitView `json:"habitos"`
	Down   bool        `json:"-"` // no ha contestado
}

type habitView struct {
	ID     int64  `json:"id"`
	Name   string `json:"nombre"`
	Emoji  string `json:"emoji"`
	Letter string `json:"inicial"`
	How    string `json:"va"`
	Remind string `json:"aviso"`
	Step   string `json:"paso"` // lo que suma un toque; vacío, se marca y ya
	Done   bool   `json:"hecho"`
}

// Done son los que van hechos.
func (d habitsDay) Done() (n int) {
	for _, h := range d.Habits {
		if h.Done {
			n++
		}
	}
	return n
}

// habitsToday pide a Hábitos los de hoy. sign es env.SignTo("habitos").
func habitsToday(base string, sign func(*http.Request)) func(ctx context.Context, owner string) (habitsDay, error) {
	ask := appAsk(habitsApp, base+"/interno/dia", sign, habitsWait, 256<<10)
	return func(ctx context.Context, owner string) (out habitsDay, err error) {
		err = ask(ctx, owner, &out)
		return out, err
	}
}

// askHabits empieza a pedirlos y da la función que los espera: nil, si la cuenta no los tiene.
func (w *web) askHabits(r *http.Request, owner string) func() *habitsDay {
	if w.svc.habits == nil || !slices.Contains(httpx.Juntas(r), habitsApp) {
		return func() *habitsDay { return nil }
	}
	got := make(chan habitsDay, 1)
	go func() {
		day := habitsDay{Down: true}
		defer func() { got <- day }()
		app.Safe(w.svc.log, "hábitos de hoy", func() {
			d, err := w.svc.habits(r.Context(), owner)
			if err != nil {
				w.svc.log.Warn("hábitos de hoy", "fallo", errKind(err))
				return
			}
			day = d
		})
	}()
	return func() *habitsDay { d := <-got; return &d }
}

// HasHabits dice si la cuenta tiene Hábitos, para ofrecerlos al añadir.
func (d *pageData) HasHabits() bool { return slices.Contains(d.Juntas, habitsApp) }
