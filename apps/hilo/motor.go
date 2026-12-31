package hilo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"homeserver/apps/hilo/telar"
)

// motor es el telar.Motor de verdad: el modelo, el buscador y el lector de páginas son los del
// asistente, que tiene las claves, y los artículos los da Wikipedia. Ni a uno ni a otros se les
// dice para quién es.
type motor struct {
	*telar.Wikipedia
	base   string
	sign   func(*http.Request)
	client *http.Client
	pause  func(context.Context, time.Duration) error // en los tests no se espera

	turn     chan struct{} // las búsquedas, de una en una
	searched time.Time     // cuándo acabó la última; de quien tiene el turno
}

const (
	// searchGap es lo que se deja entre dos búsquedas: el buscador admite una por segundo, y la clave
	// es también la de Talia.
	searchGap   = 1200 * time.Millisecond
	searchTries = 3
	// El asistente corta al modelo a los 10 minutos, y antes puede tener otras peticiones delante.
	modelWait = 12 * time.Minute
	webWait   = time.Minute
	// maxAnswer es de sobra para lo más largo que devuelve, una lectura con sus citas.
	maxAnswer = 4 << 20
	maxQuery  = 400 // letras: el buscador no admite más
)

func newMotor(base string, sign func(*http.Request)) *motor {
	return &motor{Wikipedia: telar.NewWikipedia(), pause: pause, turn: make(chan struct{}, 1), base: strings.TrimRight(base, "/"), sign: sign, client: &http.Client{
		// Va firmada, y con lo que se está leyendo: a otra dirección, no.
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("el asistente no redirige") },
	}}
}

func pause(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// errNoRoom es que al modelo no le ha cabido la respuesta. Está pagada entera, y no se puede usar.
var errNoRoom = fmt.Errorf("el modelo se ha quedado sin sitio antes de acabar: %w", telar.ErrIlegible)

// noAnswer es que la petición se mandó y no se sabe qué ha sido de ella.
type noAnswer struct{ error }

func (e noAnswer) Unwrap() error { return e.error }

// statusError es que el asistente ha dicho que no. Lo que cuenta en el cuerpo ya lo ha registrado
// él, y puede citar lo que se le pidió: aquí no se repite.
type statusError struct {
	path string
	code int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("el asistente contesta %d a %s", e.code, e.path)
}

// ask le pide algo al asistente y deja en out lo que contesta, también con un error.
func (m *motor) ask(ctx context.Context, wait time.Duration, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.base+path, bytes.NewReader(body))
	if err != nil {
		return errors.New("la dirección del asistente no vale (ASISTENTE_URL)")
	}
	req.Header.Set("Content-Type", "application/json")
	m.sign(req)
	res, err := m.client.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		// Sin conexión no la ha recibido nadie.
		if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "dial" {
			return fmt.Errorf("el asistente no responde: %w", err)
		}
		return noAnswer{fmt.Errorf("el asistente no responde: %w", err)}
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return noAnswer{fmt.Errorf("la respuesta del asistente no ha llegado entera: %w", err)}
	}
	bad := json.Unmarshal(b, out) != nil
	if res.StatusCode != http.StatusOK {
		return &statusError{path, res.StatusCode}
	}
	if bad {
		return fmt.Errorf("no se entiende lo que contesta el asistente a %s", path)
	}
	return nil
}

func (m *motor) IA(ctx context.Context, p telar.Peticion) (telar.Respuesta, error) {
	in := struct {
		Model     string `json:"model"`
		Effort    string `json:"effort"`
		MaxOutput int    `json:"max_output"`
		System    string `json:"system"`
		User      string `json:"user"`
	}{p.Modelo, p.Esfuerzo, p.Salida, p.Sistema, p.Usuario}
	var out struct {
		Text   string `json:"text"`
		Micros int64  `json:"micros"` // también si falla
		Finish string `json:"finish"`
	}
	if err := ctx.Err(); err != nil {
		return telar.Respuesta{}, err
	}
	start := time.Now()
	err := m.ask(ctx, modelWait, "/interno/ia", in, &out)
	if err == nil && out.Finish == "length" {
		err = errNoRoom
	}
	if se, ok := errors.AsType[*statusError](err); ok && se.code == http.StatusUnprocessableEntity {
		err = fmt.Errorf("%w: %w", telar.ErrFiltro, err)
	}
	if _, lost := errors.AsType[noAnswer](err); lost {
		out.Micros = lostCost(p, time.Since(start))
	}
	if err != nil {
		return telar.Respuesta{Micros: out.Micros}, err
	}
	return telar.Respuesta{Texto: out.Text, Micros: out.Micros}, nil
}

// lostCost estima lo que cuesta una petición que se ha cortado, al parar o porque ya no hace falta:
// el proveedor la cobra, y nadie dice cuánto. Son los precios de gpt-5.4 en micros de euro por token,
// 3,5 letras por token y los 115 tokens por segundo que se midieron al probar. Mejor de más: el tope
// es una promesa.
func lostCost(p telar.Peticion, took time.Duration) int64 {
	return costUntil(letters(p), p.Salida, took)
}

func costUntil(letters int64, most int, took time.Duration) int64 {
	out := min(max(0, took.Seconds())*115, float64(most))
	return int64(math.Ceil(float64(letters)/3.5*2.15 + out*12.9))
}

// letters son las letras de lo que se manda.
func letters(p telar.Peticion) int64 {
	return int64(utf8.RuneCountInString(p.Sistema) + utf8.RuneCountInString(p.Usuario))
}

// Busca va a un ritmo que el buscador admita. Sin eso rechazaría casi todas las de un contraste, que
// van seguidas, y la lectura saldría sin contrastar sin que nada fallase.
func (m *motor) Busca(ctx context.Context, q string) ([]telar.Resultado, error) {
	select {
	case m.turn <- struct{}{}:
		defer func() { <-m.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var out struct {
		Results []struct{ Title, URL, Text string }
	}
	var err error
	for try := range searchTries {
		if err := m.pause(ctx, searchGap*time.Duration(1+2*try)-time.Since(m.searched)); err != nil {
			return nil, err
		}
		// En inglés: así se pide en los prompts, y hay más con qué contrastar.
		err = m.ask(ctx, webWait, "/interno/buscar", map[string]string{"q": clipLetters(q, maxQuery), "lang": "en"}, &out)
		m.searched = time.Now()
		if se, ok := errors.AsType[*statusError](err); !ok || se.code != http.StatusTooManyRequests {
			break
		}
	}
	if se, ok := errors.AsType[*statusError](err); ok && se.code == http.StatusServiceUnavailable {
		return nil, telar.ErrSinBuscador // no hay clave: se escribe igual, y se dice
	}
	if err != nil {
		return nil, err
	}
	list := make([]telar.Resultado, len(out.Results))
	for i, r := range out.Results {
		list[i] = telar.Resultado{Titulo: r.Title, URL: r.URL, Texto: r.Text}
	}
	return list, nil
}

func (m *motor) Pagina(ctx context.Context, address string) (title, text string, err error) {
	var out struct{ Title, Text string }
	err = m.ask(ctx, webWait, "/interno/pagina", map[string]string{"url": address}, &out)
	return out.Title, out.Text, err
}

func clipLetters(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}
