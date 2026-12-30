package agenda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-ical"
)

// Papeles: cada documento con fecha de caducidad es un evento de todo el día
// en el calendario «Vencimientos», con un aviso a las 9:00 de cada día de
// antelación (60, 30, 7…). Los avisos van a una hora fija, no relativos: así son a
// las 9:00 también si entre medias cambia la hora.
// Papeles manda solo el título y la fecha: nunca el número ni las notas.

const (
	deadlinesSlug   = "vencimientos"
	deadlinesPrefix = "papeles-"
	deadlinesMark   = "X-HOMESERVER-PAPELES"
	maxDeadlines    = 500
	alarmHour       = 9
)

// errPapeles: un vencimiento se cambia en Papeles. Cambiado aquí, la agenda diría otra fecha
// hasta que Papeles volviera a mandar la lista, que lo rehace (syncDeadlines).
var errPapeles = userErr("Se cambia en Papeles.")

func isDeadline(calendar, name string) bool {
	return calendar == deadlinesSlug && strings.HasPrefix(name, deadlinesPrefix)
}

// source es la app que manda este elemento, si solo se cambia en ella.
func (o object) source() string {
	if isDeadline(o.Calendar, o.Name) {
		return "papeles"
	}
	return ""
}

// deadlinePath es la página del documento de un vencimiento, por su nombre («papeles-7.ics»).
func deadlinePath(name string) string {
	id, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(name, deadlinesPrefix), ".ics"), 10, 64)
	if err != nil {
		return "/papeles/"
	}
	return fmt.Sprintf("/papeles/doc/%d", id)
}

// sameDeadline dice si dos versiones de un vencimiento dicen lo mismo en lo que es de Papeles. Lo
// demás (un aviso más, el color, un lugar) sí lo puede poner la persona, y keepOwn lo conserva.
func sameDeadline(old, cal *ical.Calendar) bool {
	theirs := func(cal *ical.Calendar) (out [4]string, ok bool) {
		m, err := master(cal)
		if err != nil || m.Name != ical.CompEvent || len(cal.Events()) != 1 || repeats(m) {
			return out, false
		}
		start, dur, allDay, _ := span(m)
		last := start.Add(dur - 12*time.Hour) // hay días de 23 horas y de 25
		return [4]string{text(m, ical.PropSummary), text(m, ical.PropDescription), start.Format(time.DateOnly), last.Format(time.DateOnly)}, allDay
	}
	a, okA := theirs(old)
	b, okB := theirs(cal)
	return okA && okB && a == b
}

// deadline es un vencimiento tal como lo manda Papeles.
type deadline struct {
	ID     int64  `json:"id"`
	Title  string `json:"titulo"`
	Date   string `json:"fecha"`  // AAAA-MM-DD
	Alarms []int  `json:"avisos"` // días de antelación
	day    time.Time
}

func (d *deadline) check() error {
	d.Title = strings.TrimSpace(d.Title)
	if d.ID <= 0 || d.Title == "" || utf8.RuneCountInString(d.Title) > 160 {
		return userErr("vencimiento no válido")
	}
	t, err := time.ParseInLocation("2006-01-02", d.Date, madrid)
	if err != nil || t.Year() < 2000 || t.Year() > 2200 {
		return userErr("fecha no válida")
	}
	d.day = t
	if len(d.Alarms) > 5 {
		return userErr("demasiados avisos")
	}
	for _, a := range d.Alarms {
		if a < 0 || a > 365 {
			return userErr("aviso no válido")
		}
	}
	slices.Sort(d.Alarms)
	d.Alarms = slices.Compact(d.Alarms)
	return nil
}

func (d deadline) mark() string {
	return fmt.Sprintf("1|%s|%s|%v", d.Title, d.Date, d.Alarms)
}

// deadlineEvent hace el evento: todo el día, con los avisos que aún no han
// pasado. El de hoy cuenta aunque ya haya sido su hora: Papeles pudo no llegar
// antes (deadlineSince).
func deadlineEvent(d deadline, now time.Time) (*ical.Calendar, error) {
	title := d.Title
	notes := "Vencimiento de Papeles. Los datos y los avisos se cambian allí."
	allDay := true
	end := d.day.AddDate(0, 0, 1)
	cal, err := newObject(ical.CompEvent, eventInput{Title: &title, Notes: &notes, Start: &d.day, End: &end, AllDay: &allDay, Alarms: &[]int{}}, now)
	if err != nil {
		return nil, err
	}
	m, _ := master(cal)
	m.Props.SetText(ical.PropUID, fmt.Sprintf("%s%d@homeserver", deadlinesPrefix, d.ID))
	for _, days := range d.Alarms {
		at := d.day.AddDate(0, 0, -days).Add(alarmHour * time.Hour)
		if at.Before(dayStart(now)) {
			continue
		}
		a := ical.NewComponent(ical.CompAlarm)
		a.Props.SetText(ical.PropAction, "DISPLAY")
		a.Props.SetText(ical.PropDescription, title)
		p := ical.NewProp(ical.PropTrigger)
		p.SetDateTime(at.UTC())
		p.Params.Set(ical.ParamValue, string(ical.ValueDateTime))
		a.Props.Set(p)
		m.Children = append(m.Children, a)
	}
	return cal, nil
}

// deadlineSince es desde cuándo cuentan los avisos de un vencimiento nuevo o rehecho: desde el
// principio de hoy, para que el de las 9:00 no se pierda si la lista llega a las 11:00. Los que
// hoy ya ha dado el de antes (old, o nil), también los que la persona le puso, no se repiten.
func deadlineSince(old *ical.Calendar, now time.Time) time.Time {
	since := dayStart(now)
	if old != nil {
		for _, f := range firing(old, since.Add(-time.Second), now) {
			if f.At.After(since) {
				since = f.At
			}
		}
	}
	return since
}

// deadlinesCalendar devuelve el calendario de vencimientos, y lo crea si no existe.
func (s *service) deadlinesCalendar(ctx context.Context, owner string) (collection, error) {
	c, err := s.store.collection(ctx, owner, "cal", deadlinesSlug)
	if !errors.Is(err, errNotFound) {
		return c, err
	}
	err = s.store.createCollection(ctx, collection{Owner: owner, Kind: "cal", Slug: deadlinesSlug, Name: "Vencimientos",
		Color: "#b5651d", Components: []string{ical.CompEvent}})
	if err != nil && !errors.Is(err, errConflict) {
		return c, err
	}
	return s.store.collection(ctx, owner, "cal", deadlinesSlug)
}

// syncDeadlines deja el calendario de vencimientos como dice Papeles.
func (s *service) syncDeadlines(ctx context.Context, owner string, list []deadline) (changed, removed int, err error) {
	if len(list) > maxDeadlines {
		return 0, 0, userErr("demasiados vencimientos")
	}
	events := map[string]extEvent{}
	for _, d := range list {
		if err := d.check(); err != nil {
			return 0, 0, err
		}
		events[fmt.Sprintf("%s%d.ics", deadlinesPrefix, d.ID)] = extEvent{mark: d.mark(),
			build: func(now time.Time) (*ical.Calendar, error) { return deadlineEvent(d, now) }, since: deadlineSince,
			same: sameDeadline} // los cambiados desde el móvil cuando aún se dejaba
	}
	c, err := s.deadlinesCalendar(ctx, owner)
	if err != nil {
		return 0, 0, err
	}
	return s.syncExternal(ctx, c.ID, deadlinesPrefix, deadlinesMark, events)
}

// deadlinesPost es POST /interno/papeles/vencimientos, solo desde Papeles.
func (w *web) deadlinesPost(rw http.ResponseWriter, r *http.Request) {
	var in struct {
		User string     `json:"usuario"`
		List []deadline `json:"vencimientos"`
	}
	if !w.internalJSON(rw, r, &in.User, &in) {
		return
	}
	changed, removed, err := w.svc.syncDeadlines(r.Context(), in.User, in.List)
	if err != nil {
		msg := explain(w.svc.log, "vencimientos de papeles", err)
		rw.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(rw).Encode(map[string]any{"error": msg})
		return
	}
	json.NewEncoder(rw).Encode(map[string]any{"agenda": true, "cambiados": changed, "quitados": removed})
}
