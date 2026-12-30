package papeles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"homeserver/platform/textx"
)

// Agenda: los avisos de vencimiento los manda la Agenda, como eventos de todo
// el día en su calendario «Vencimientos» con recordatorios. Tras cada cambio
// (y con el botón de la web) se le manda la lista completa de caducidades de
// la persona, y una vez al día la de todos, por si la Agenda no estaba. Las dos
// apps hablan por 127.0.0.1, sin pasar por la pasarela.
// Solo sale el título y el titular: nunca el número ni las notas.

type agendaClient struct {
	base string
	http *http.Client
	sign func(*http.Request) // env.SignTo("agenda")
	turn chan struct{}       // de una en una: va la lista entera, y una vieja no puede llegar la última
}

func newAgenda(base string, sign func(*http.Request)) *agendaClient {
	return &agendaClient{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 10 * time.Second}, sign: sign, turn: make(chan struct{}, 1)}
}

// expiry es lo que se manda de cada documento con caducidad.
type expiry struct {
	ID     int64  `json:"id"`
	Title  string `json:"titulo"`
	Date   string `json:"fecha"`
	Alerts []int  `json:"avisos"`
}

// agendaResult es lo que contesta la Agenda.
type agendaResult struct {
	Agenda  bool   `json:"agenda"` // false: la persona no usa la Agenda
	Changed int    `json:"cambiados"`
	Removed int    `json:"quitados"`
	Error   string `json:"error"`
}

var errNoAgenda = errors.New("la agenda no responde")

func (a *agendaClient) push(ctx context.Context, owner string, list []expiry) (agendaResult, error) {
	var res agendaResult
	if list == nil {
		list = []expiry{}
	}
	body, err := json.Marshal(map[string]any{"usuario": owner, "vencimientos": list})
	if err != nil {
		return res, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", a.base+"/interno/papeles/vencimientos", bytes.NewReader(body))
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
	// el log: podría repetir algo de los documentos que se le han mandado.
	if resp.StatusCode != http.StatusOK {
		return res, fmt.Errorf("la agenda respondió %d", resp.StatusCode)
	}
	if derr != nil {
		return res, errors.New("agenda: respuesta no válida")
	}
	if res.Error != "" {
		return res, errors.New("la agenda no ha aceptado los vencimientos")
	}
	return res, nil
}

// La Agenda no admite un título más largo ni una fecha anterior, y rechaza la lista entera: por
// un documento se quedarían todos sin aviso.
const (
	maxExpiryTitle = 160
	firstExpiry    = "2000-01-01"
)

// expiries son los documentos con caducidad, por fecha.
func expiries(list []doc) []expiry {
	out := []expiry{}
	for _, d := range list {
		if d.Expires < firstExpiry { // o sin ella
			continue
		}
		title := "Caduca: " + d.Title
		if d.Holder != "" {
			title += " (" + d.Holder + ")"
		}
		alerts := d.Alerts
		if alerts == nil {
			alerts = []int{}
		}
		out = append(out, expiry{ID: d.ID, Title: textx.Line(title, maxExpiryTitle), Date: d.Expires, Alerts: alerts})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// syncAgenda manda a la Agenda las caducidades de la persona tal como están.
func (s *service) syncAgenda(ctx context.Context, owner string) (agendaResult, error) {
	if s.agenda == nil {
		return agendaResult{}, errNoAgenda
	}
	select {
	case s.agenda.turn <- struct{}{}:
		defer func() { <-s.agenda.turn }()
	case <-ctx.Done():
		return agendaResult{}, errNoAgenda
	}
	list, err := s.store.docs(ctx, owner)
	if err != nil {
		return agendaResult{}, err
	}
	return s.agenda.push(ctx, owner, expiries(list))
}

// syncAgendaQuiet es syncAgenda tras un cambio: si la Agenda falla, queda en
// el log (sin datos) y se repite en un rato (syncAll).
func (s *service) syncAgendaQuiet(ctx context.Context, owner string) {
	if s.agenda == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := s.syncAgenda(ctx, owner); err != nil {
		s.log.Warn("vencimientos a la agenda", "err", err)
		s.agendaJob.Soon(agendaRetry)
	}
}

const agendaRetry = 10 * time.Minute

// syncAll manda a la Agenda las caducidades de todos. Que falle lo de uno no deja a los demás
// sin lo suyo.
func (s *service) syncAll(ctx context.Context) error {
	if s.agenda == nil {
		return nil
	}
	owners, err := s.store.owners(ctx)
	for _, owner := range owners {
		_, oerr := s.syncAgenda(ctx, owner)
		err = errors.Join(err, oerr)
	}
	return err
}
