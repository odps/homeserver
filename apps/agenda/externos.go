package agenda

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-ical"

	"homeserver/platform/app"
)

// Eventos que mandan otras apps del servidor (las rutinas de Entreno, los
// vencimientos de Papeles). Cada app manda siempre su lista completa; aquí
// se crea, cambia o borra un evento por elemento, con nombre fijo
// («<prefijo><id>.ics»). Un evento cuya huella (la propiedad mark) no ha
// cambiado no se toca, para no perder lo retocado en el móvil (salvo same).

// extEvent es un evento que manda otra app.
type extEvent struct {
	mark  string                                        // huella de lo mandado
	build func(now time.Time) (*ical.Calendar, error)   // el evento nuevo
	carry func(old *ical.Component, cal *ical.Calendar) // lo que se conserva del viejo, además de keepOwn (nil: nada)
	// same dice si el guardado sigue diciendo lo que manda la otra app; si no, se rehace aunque la
	// huella sea la misma. Sin ella, basta la huella.
	same func(old, cal *ical.Calendar) bool
	// since es desde cuándo cuentan sus avisos, con el evento viejo (nil si no lo hay). Sin
	// ella, desde ahora.
	since func(old *ical.Calendar, now time.Time) time.Time
}

// keepOwn pasa al evento rehecho lo que la persona le había añadido y la otra
// app no manda: los avisos «N minutos antes» (los de Papeles van todos a una
// hora fija) y las propiedades que el nuevo no trae (el lugar, el color, las
// del móvil). Las fechas y repeticiones las decide siempre la otra app.
func keepOwn(old *ical.Component, cal *ical.Calendar) {
	m, err := master(cal)
	if err != nil {
		return
	}
	theirs := []string{ical.PropDateTimeStart, ical.PropDateTimeEnd, ical.PropDuration, ical.PropRecurrenceRule,
		ical.PropExceptionDates, ical.PropRecurrenceDates, ical.PropRecurrenceID}
	for name, props := range old.Props {
		if _, ok := m.Props[name]; !ok && !slices.Contains(theirs, name) {
			m.Props[name] = props
		}
	}
	for _, a := range old.Children {
		if al, ok := alarmOf(a); ok && al.At.IsZero() {
			m.Children = append(m.Children, a)
		}
	}
}

// syncExternal deja los eventos «prefix*» del calendario collID como want.
func (s *service) syncExternal(ctx context.Context, collID int64, prefix, markProp string, want map[string]extEvent) (changed, removed int, err error) {
	objs, err := s.store.listObjects(ctx, collID)
	if err != nil {
		return 0, 0, err
	}
	have := map[string]object{}
	for _, o := range objs {
		if strings.HasPrefix(o.Name, prefix) {
			have[o.Name] = o
		}
	}
	now := s.now()
	for name, ev := range want {
		cal, err := ev.build(now)
		if err != nil {
			return changed, removed, err
		}
		if m, err := master(cal); err == nil {
			m.Props.SetText(markProp, ev.mark)
		}
		var before *ical.Calendar
		ifMatch, create := "", true
		if o, ok := have[name]; ok {
			ifMatch, create = o.ETag, false
			if old, err := decodeCal(o.Data); err == nil {
				if m, err := master(old); err == nil {
					if text(m, markProp) == ev.mark && (ev.same == nil || ev.same(old, cal)) {
						continue // igual que estaba
					}
					before = old
					keepOwn(m, cal)
					if ev.carry != nil {
						ev.carry(m, cal)
					}
				}
			}
		}
		since := now
		if ev.since != nil {
			since = ev.since(before, now)
		}
		if _, err := s.store.putObjectSince(ctx, collID, name, cal, ifMatch, create, now, since); err != nil {
			return changed, removed, err
		}
		changed++
	}
	for name := range have {
		if _, ok := want[name]; !ok {
			if err := s.store.deleteObject(ctx, collID, name, ""); err != nil && !errors.Is(err, errNotFound) {
				return changed, removed, err
			}
			removed++
		}
	}
	return changed, removed, nil
}

// notInternal contesta a otra app del servidor, que no quiere una página.
func notInternal(rw http.ResponseWriter, status int, why string) { http.Error(rw, why, status) }

// internalJSON lee una petición /interno/… de otra app: solo desde dentro,
// con un usuario que ya use la agenda (no se crea cuenta por esto). Si
// devuelve false, la respuesta ya está escrita.
func (w *web) internalJSON(rw http.ResponseWriter, r *http.Request, user *string, in any) bool {
	if !app.Internal(r) {
		notInternal(rw, http.StatusForbidden, "solo para las apps del servidor")
		return false
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(in); err != nil || *user == "" {
		notInternal(rw, http.StatusBadRequest, "petición no válida")
		return false
	}
	rw.Header().Set("Content-Type", "application/json")
	users, err := w.svc.store.users(r.Context())
	if err != nil {
		notInternal(rw, http.StatusInternalServerError, "error")
		return false
	}
	if !slices.Contains(users, *user) {
		json.NewEncoder(rw).Encode(map[string]any{"agenda": false})
		return false
	}
	return true
}
