package telar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

// motorFalso contesta lo que diga cada test y apunta lo que se le pide.
type motorFalso struct {
	mu        sync.Mutex
	ia        func(p Peticion, vez int) (string, error) // vez, desde 1, es la de esa fase
	busca     func(q string) ([]Resultado, error)
	pagina    func(url string) (string, string, error)
	articulos []Articulo
	existen   func(t string) int
	pedidos   []Peticion
	buscados  []string
	leidas    []string
}

func (m *motorFalso) IA(_ context.Context, p Peticion) (Respuesta, error) {
	m.mu.Lock()
	m.pedidos = append(m.pedidos, p)
	pedidos := m.pedidos
	m.mu.Unlock()
	vez := len(de(p.Fase, pedidos))
	s, err := m.ia(p, vez)
	if err != nil {
		return Respuesta{}, err
	}
	return Respuesta{Texto: s, Micros: 10}, nil
}

func (m *motorFalso) deFase(f string) []Peticion {
	m.mu.Lock()
	defer m.mu.Unlock()
	return de(f, m.pedidos)
}

func de(f string, pedidos []Peticion) (out []Peticion) {
	for _, p := range pedidos {
		if p.Fase == f {
			out = append(out, p)
		}
	}
	return out
}

func (m *motorFalso) cuantas() string {
	n := map[string]int{}
	var orden []string
	for _, p := range m.pedidos {
		if n[p.Fase]++; n[p.Fase] == 1 {
			orden = append(orden, p.Fase)
		}
	}
	slices.Sort(orden)
	for i, f := range orden {
		orden[i] = fmt.Sprintf("%s:%d", f, n[f])
	}
	return strings.Join(orden, " ")
}

func (m *motorFalso) Busca(_ context.Context, q string) ([]Resultado, error) {
	m.buscados = append(m.buscados, q)
	if m.busca == nil {
		return nil, ErrSinBuscador
	}
	return m.busca(q)
}

func (m *motorFalso) Pagina(_ context.Context, url string) (string, string, error) {
	m.mu.Lock()
	m.leidas = append(m.leidas, url)
	m.mu.Unlock()
	if m.pagina == nil {
		return "", "", errors.New("no se puede leer")
	}
	return m.pagina(url)
}

func (m *motorFalso) Articulos(_ context.Context, titulos []string) (out []Articulo, _ error) {
	for _, t := range titulos {
		for _, a := range m.articulos {
			if a.Titulo == t {
				out = append(out, a)
			}
		}
	}
	return out, nil
}

func (m *motorFalso) Existen(_ context.Context, titulos []string) ([]int, error) {
	out := make([]int, len(titulos))
	for i, t := range titulos {
		out[i] = 9000
		if m.existen != nil {
			out[i] = m.existen(t)
		}
	}
	return out, nil
}

func nuevo(m *motorFalso) *Telar { return New(m, slog.New(slog.DiscardHandler)) }

// lee trae un ejemplo real de testdata: caminos y lecturas de la prueba previa.
func lee[T any](t *testing.T, nombre string) (v T) {
	t.Helper()
	b, err := os.ReadFile("testdata/" + nombre + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("%s: %v", nombre, err)
	}
	return v
}

// fuentesDe hace unos artículos en los que está todo lo que la lectura cita: los de verdad
// no están en el repositorio.
func fuentesDe(l Lectura) []material {
	var out []material
	for _, p := range parrafos(l) {
		for _, a := range p.Apoyos {
			for len(out) < a.F {
				out = append(out, material{Titulo: fmt.Sprintf("Artículo %d", len(out)+1), URL: fmt.Sprintf("https://en.wikipedia.org/w/index.php?oldid=%d", len(out)+1), Texto: "Nothing else."})
			}
			out[a.F-1].Texto += "\n" + a.Cita
		}
		calculadas := map[string]bool{}
		for _, c := range p.Calculos {
			for _, n := range cifras(c.Cifra) {
				calculadas[n] = true
			}
		}
		for _, n := range cifras(p.Texto) {
			if !calculadas[n] {
				out[0].Texto += "\nfigure " + n + "."
			}
		}
	}
	return out
}

func quiere(t *testing.T, mal []string, trozo string) {
	t.Helper()
	if !slices.ContainsFunc(mal, func(m string) bool { return strings.Contains(m, trozo) }) {
		t.Errorf("no sale el fallo %q; salen %q", trozo, mal)
	}
}
