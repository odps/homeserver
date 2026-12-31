package telar

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"homeserver/platform/version"
)

// wiki monta una Wikipedia de mentira. No espera: apunta lo que habría esperado.
func wiki(t *testing.T, h http.HandlerFunc) (*Wikipedia, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	w, esperas := NewWikipedia(), &[]time.Duration{}
	w.api = srv.URL
	w.espera = func(ctx context.Context, d time.Duration) error {
		*esperas = append(*esperas, d)
		return ctx.Err()
	}
	return w, esperas
}

const bloque = `{"batchcomplete":true,"query":{"normalized":[{"from":"dog behavior","to":"Dog behavior"}],"redirects":[{"from":"Dog behavior","to":"Dog behaviour"},{"from":"Canine ways","to":"Dog behaviour"}],
"pages":[{"ns":0,"title":"Dog behaviour","length":48000,"lastrevid":5},{"ns":0,"title":"Nada","missing":true},{"ns":0,"title":"Mercury","length":9000,"pageprops":{"disambiguation":""}},{"ns":14,"title":"Category:Dogs","length":800}]}}`

func TestWikipediaExisten(t *testing.T) {
	var q url.Values
	w, _ := wiki(t, func(rw http.ResponseWriter, r *http.Request) {
		q = r.URL.Query()
		if r.Header.Get("User-Agent") != version.UserAgent {
			t.Errorf("User-Agent %q", r.Header.Get("User-Agent"))
		}
		rw.Write([]byte(bloque))
	})
	n, err := w.Existen(t.Context(), []string{"dog behavior", "Nada", "Canine ways", "Mercury", "Category:Dogs", "A|B", "", " dog behavior "})
	if err != nil || !slices.Equal(n, []int{48000, 0, 48000, 0, 0, 0, 0, 48000}) {
		t.Fatalf("%v %v", n, err)
	}
	if q.Get("maxlag") != "5" || q.Get("redirects") != "1" || q.Get("titles") != "dog behavior|Nada|Canine ways|Mercury|Category:Dogs" {
		t.Errorf("consulta %v", q)
	}
}

func TestWikipediaBloques(t *testing.T) {
	var bloques []int
	w, _ := wiki(t, func(rw http.ResponseWriter, r *http.Request) {
		ts := strings.Split(r.URL.Query().Get("titles"), "|")
		bloques = append(bloques, len(ts))
		var out struct {
			Query struct {
				Pages []map[string]any `json:"pages"`
			} `json:"query"`
		}
		for _, t := range ts {
			out.Query.Pages = append(out.Query.Pages, map[string]any{"title": t, "length": len(t)})
		}
		json.NewEncoder(rw).Encode(out)
	})
	var ts []string
	for i := range 120 {
		ts = append(ts, strings.Repeat("a", i+1))
	}
	n, err := w.Existen(t.Context(), ts)
	if err != nil || !slices.Equal(bloques, []int{50, 50, 20}) || n[0] != 1 || n[119] != 120 {
		t.Errorf("bloques %v, %v, %v", bloques, n, err)
	}
}

func TestWikipediaArticulos(t *testing.T) {
	extractos := 0
	w, _ := wiki(t, func(rw http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Query().Get("prop"), "extracts") {
			rw.Write([]byte(bloque))
			return
		}
		extractos++
		rw.Write([]byte(`{"query":{"pages":[{"ns":0,"title":"Dog behaviour","lastrevid":77,"extract":"Dogs sniff.\n\n\n== Smell ==\nA lot.\n\n\n== See also ==\nCats"}]}}`))
	})
	as, err := w.Articulos(t.Context(), []string{"Nada", "Canine ways", "dog behavior"})
	quiero := []Articulo{{"Dog behaviour", "https://en.wikipedia.org/w/index.php?oldid=77&title=Dog+behaviour", "Dogs sniff.\n\n\n== Smell ==\nA lot."}}
	if err != nil || !slices.Equal(as, quiero) || extractos != 1 {
		t.Errorf("%q, %d extractos, %v", as, extractos, err)
	}
}

func TestWikipediaFrena(t *testing.T) {
	const bien = `{"query":{"pages":[{"title":"A","length":10}]}}`
	for nombre, c := range map[string]struct {
		codigo      int
		retry, sale string
		quiero      time.Duration
	}{
		"429 con segundos":   {429, "7", "", 7 * time.Second},
		"503 sin decirlo":    {503, "", "", 20 * time.Second},
		"pide media hora":    {429, "1800", "", 90 * time.Second},
		"un número enorme":   {429, "99999999999", "", 90 * time.Second},
		"cero":               {429, "0", "", wikiPausa},
		"maxlag, con un 200": {200, "5", `{"error":{"code":"maxlag","info":"x"}}`, 5 * time.Second},
	} {
		t.Run(nombre, func(t *testing.T) {
			veces := 0
			w, esperas := wiki(t, func(rw http.ResponseWriter, r *http.Request) {
				if veces++; veces > 1 {
					rw.Write([]byte(bien))
					return
				}
				if c.retry != "" {
					rw.Header().Set("Retry-After", c.retry)
				}
				rw.WriteHeader(c.codigo)
				rw.Write([]byte(c.sale))
			})
			n, err := w.Existen(t.Context(), []string{"A"})
			if err != nil || n[0] != 10 || len(*esperas) != 2 || (*esperas)[1] != c.quiero {
				t.Errorf("%v %v, esperas %v", n, err, *esperas)
			}
		})
	}
	veces := 0
	w, _ := wiki(t, func(rw http.ResponseWriter, r *http.Request) { veces++; rw.WriteHeader(429) })
	if _, err := w.Existen(t.Context(), []string{"A"}); !errors.Is(err, errWikiFrena) || veces != wikiIntentos {
		t.Errorf("no se rinde: %d veces, %v", veces, err)
	}
	ahora := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if d := cuantoEspera("Thu, 01 Jan 2026 00:00:30 GMT", ahora); d != 30*time.Second {
		t.Errorf("con una fecha: %v", d)
	}
}

func TestWikipediaRitmo(t *testing.T) {
	dentro := make(chan struct{}, 1)
	var juntas atomic.Bool
	w, esperas := wiki(t, func(rw http.ResponseWriter, r *http.Request) {
		select {
		case dentro <- struct{}{}:
			time.Sleep(5 * time.Millisecond)
			<-dentro
		default:
			juntas.Store(true)
		}
		rw.Write([]byte(`{"query":{"pages":[]}}`))
	})
	otra := *w // dos clientes comparten el turno: es de todo el proceso
	fin := make(chan error, 6)
	for i := range 6 {
		go func() {
			_, err := []*Wikipedia{w, &otra}[i%2].Existen(t.Context(), []string{"A"})
			fin <- err
		}()
	}
	for range 6 {
		if err := <-fin; err != nil {
			t.Error(err)
		}
	}
	if juntas.Load() {
		t.Error("dos peticiones a la vez")
	}
	for i, d := range (*esperas)[1:] {
		if d < time.Second || d > wikiPausa {
			t.Errorf("espera %d: %v", i+1, d)
		}
	}
	// Quien se cansa de esperar su turno no lo estropea.
	ultima := <-wikiTurno
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.Existen(ctx, []string{"A"}); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	wikiTurno <- ultima
	if _, err := w.Existen(t.Context(), []string{"A"}); err != nil {
		t.Error(err)
	}
}

func TestWikipediaFalla(t *testing.T) {
	for nombre, sale := range map[string]string{
		"roto": `{"query":`, "sin páginas": `{"batchcomplete":true}`, "error": `{"error":{"code":"badvalue","info":"Tema secreto"}}`,
	} {
		w, _ := wiki(t, func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte(sale)) })
		if _, err := w.Existen(t.Context(), []string{"Tema secreto"}); err == nil || strings.Contains(err.Error(), "secreto") {
			t.Errorf("%s: %v", nombre, err)
		}
	}
	w, _ := wiki(t, func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(500) })
	if _, err := w.Existen(t.Context(), []string{"A"}); err == nil {
		t.Error("un 500 es un error")
	}
	// Sin red, el error de Go lleva la dirección, y en ella, lo que se lee.
	w.api = "http://127.0.0.1:1"
	if _, err := w.Existen(t.Context(), []string{"Tema secreto"}); err == nil || strings.Contains(err.Error(), "ecreto") {
		t.Errorf("sin red: %v", err)
	}
}

// Existen se pregunta con el camino ya pagado: un corte no lo tira. Lo que no se pasa solo no se
// repite, y si la persona ya no lo quiere, tampoco.
func TestWikipediaReintenta(t *testing.T) {
	for nombre, c := range map[string]struct {
		malas, codigo, veces int
		vale                 bool
	}{
		"un 502 y vuelve":      {1, 502, 2, true},
		"dos cortes y vuelve":  {2, 0, 3, true},
		"a medias y vuelve":    {1, 200, 2, true},
		"no vuelve":            {9, 500, 3, false},
		"no es de los que van": {9, 404, 1, false},
	} {
		var veces atomic.Int32
		w, _ := wiki(t, func(rw http.ResponseWriter, _ *http.Request) {
			switch n := int(veces.Add(1)); {
			case n > c.malas:
				rw.Write([]byte(bloque))
			case c.codigo == 0:
				panic(http.ErrAbortHandler) // cierra la conexión sin contestar
			case c.codigo == 200:
				rw.Header().Set("Content-Length", "9999")
				rw.Write([]byte(bloque)[:40])
			default:
				rw.WriteHeader(c.codigo)
			}
		})
		// Con conexiones nuevas: en una usada, net/http ya repite por su cuenta.
		w.cliente.Transport = &http.Transport{DisableKeepAlives: true}
		n, err := w.Existen(t.Context(), []string{"Dog behaviour"})
		if vale := err == nil && slices.Equal(n, []int{48000}); vale != c.vale || int(veces.Load()) != c.veces {
			t.Errorf("%s: %v, %v, en %d veces", nombre, n, err, veces.Load())
		}
	}
	ctx, corta := context.WithCancel(t.Context())
	var veces atomic.Int32
	w, _ := wiki(t, func(rw http.ResponseWriter, _ *http.Request) { veces.Add(1); corta(); rw.WriteHeader(502) })
	if _, err := w.Existen(ctx, []string{"A"}); err == nil || veces.Load() != 1 {
		t.Errorf("cortada: %v, en %d veces", err, veces.Load())
	}
}
