package compra

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/jobs"
	"homeserver/platform/ops"
	"homeserver/platform/textx"
)

type service struct {
	store store
	log   *slog.Logger
	now   func() time.Time
	tasks *jobs.Loop
	reg   *ops.Registry
}

func newService(env *app.Env, now func() time.Time) *service {
	s := &service{store: store{db: env.DB, box: env.Box}, log: env.Log, now: now}
	s.reg = newOps(env, s)
	s.store.write = s.reg.Write
	s.tasks = jobs.New(env.Log, now, &jobs.Job{Name: "borrar lo antiguo", Do: s.purge, Every: 12 * time.Hour},
		&jobs.Job{Name: "lo caducado", Do: s.reg.Purge})
	return s
}

const errNothing = app.Bad("no he entendido nada que añadir")

// addText interpreta el texto («leche, 2 kg de patatas y pan») y lo añade.
func (s *service) addText(ctx context.Context, owner, text, source string) ([]addResult, error) {
	list := parseAdd(text)
	if len(list) == 0 {
		return nil, errNothing
	}
	return s.store.add(ctx, owner, list, source, s.now())
}

// addName añade una cosa tal cual (una sugerencia), sin partir el nombre.
func (s *service) addName(ctx context.Context, owner, name, source string) ([]addResult, error) {
	name = textx.Clip(name, maxName)
	if name == "" || nameKey(name) == "" {
		return nil, errNothing
	}
	return s.store.add(ctx, owner, []parsed{{Name: name}}, source, s.now())
}

const (
	errNoName  = app.Bad("Ponle un nombre.")
	errSection = app.Bad("Esa sección no existe.")
)

// cleanItem deja lo que se escribe al cambiar una cosa como se guarda, o dice qué le falta.
func cleanItem(name, qty, note, sec string) (itemData, error) {
	d := itemData{Name: textx.Clip(name, maxName), Qty: textx.Clip(qty, maxQty), Note: textx.Clip(note, maxNote), Section: sec}
	if q, ok := parseQty(d.Qty); ok {
		d.Qty = q.String()
	}
	switch {
	case !validSection(sec):
		return d, errSection
	case d.Name == "" || nameKey(d.Name) == "":
		return d, errNoName
	}
	return d, nil
}

// ---- Sugerencias, sin IA ----

type suggestion struct {
	Name    string
	Times   int
	AvgDays float64
	Since   int // días desde la última compra
	token   int64
}

const maxSuggest = 8

// suggestions son «se te estará acabando» (lo que, por su intervalo medio,
// toca comprar ya) y «lo de siempre» (lo más comprado). Nada de lo que ya
// está en la lista, y nada repetido entre las dos.
func (s *service) suggestions(ctx context.Context, owner string, inList []item) (running, usual []suggestion, err error) {
	hist, err := s.store.history(ctx, owner)
	if err != nil {
		return nil, nil, err
	}
	have := map[int64]bool{}
	for _, it := range inList {
		have[it.token] = true
	}
	today := fmtes.Day(s.now())
	type due struct {
		suggestion
		ratio float64
	}
	var dues []due
	taken := map[int64]bool{}
	for _, h := range hist {
		if have[h.token] || h.Intervals < 1 || h.AvgDays < 1 {
			continue
		}
		since := int(math.Round(today.Sub(h.Last).Hours() / 24))
		if float64(since) >= math.Round(h.AvgDays) {
			dues = append(dues, due{suggestion{Name: h.Name, Times: h.Times, AvgDays: h.AvgDays, Since: since, token: h.token}, float64(since) / h.AvgDays})
		}
	}
	sort.SliceStable(dues, func(i, j int) bool { return dues[i].ratio > dues[j].ratio })
	for _, d := range dues {
		if len(running) == maxSuggest {
			break
		}
		running = append(running, d.suggestion)
		taken[d.token] = true
	}
	for _, h := range hist {
		if len(usual) == maxSuggest {
			break
		}
		if have[h.token] || taken[h.token] || h.Times < 2 {
			continue
		}
		since := int(math.Round(today.Sub(h.Last).Hours() / 24))
		usual = append(usual, suggestion{Name: h.Name, Times: h.Times, AvgDays: h.AvgDays, Since: since})
	}
	return running, usual, nil
}

// ---- Buscar por nombre (Talia) ----

var errAmbiguous = errors.New("hay varias")

// findByName busca en la lista por el nombre normalizado: primero igual y,
// si no, las que contengan todas sus palabras. wantDone filtra por estado
// (nil: cualquiera).
func (s *service) findByName(ctx context.Context, owner, name string, wantDone *bool) ([]item, error) {
	list, err := s.store.items(ctx, owner)
	if err != nil {
		return nil, err
	}
	key := nameKey(name)
	if key == "" {
		return nil, app.ErrNotFound
	}
	ok := func(it item) bool { return wantDone == nil || it.Done == *wantDone }
	var exact, partial []item
	words := strings.Fields(key)
	for _, it := range list {
		if !ok(it) {
			continue
		}
		k := nameKey(it.Name)
		if k == key {
			exact = append(exact, it)
			continue
		}
		have := map[string]bool{}
		for _, w := range strings.Fields(k) {
			have[w] = true
		}
		all := true
		for _, w := range words {
			if !have[w] {
				all = false
				break
			}
		}
		if all {
			partial = append(partial, it)
		}
	}
	switch {
	case len(exact) > 0:
		return exact, nil
	case len(partial) == 1:
		return partial, nil
	case len(partial) > 1:
		return partial, errAmbiguous
	}
	return nil, app.ErrNotFound
}

// ---- Tarea periódica ----

// purge borra lo que ya no hay que guardar.
func (s *service) purge(ctx context.Context) error {
	h, p, err := s.store.purge(ctx, s.now())
	if h+p > 0 {
		s.log.Info("borrado lo antiguo", "historial", h, "secciones", p)
	}
	return err
}
