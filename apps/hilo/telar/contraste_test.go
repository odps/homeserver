package telar

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func (m *motorFalso) paraBuscar(t *testing.T, n int, arts []material) ([]pagina, error) {
	t.Helper()
	var qs []string
	for i := range n {
		qs = append(qs, fmt.Sprintf("minute hands clocks %d", i+1))
	}
	s := nuevo(m).sesion()
	return s.busca(t.Context(), qs, arts)
}

func TestIndependiente(t *testing.T) {
	for in, quiero := range map[string]bool{
		"https://www.museo.example/a": true, "https://notwikipedia.org.example/": true, "https://linux.com/x": true,
		"https://es.wikipedia.org/wiki/Hora": false, "https://WWW.Wikiwand.com/en/Hour": false, "https://kids.kiddle.co/Hour": false,
		"https://x.com/alguien": false, "http://museo.example/": false, "ftp://museo.example/": false, "nada": false, "": false,
	} {
		if _, ok := independiente(in); ok != quiero {
			t.Errorf("%s: %v", in, ok)
		}
	}
}

func TestBuscaEligePaginas(t *testing.T) {
	m := &motorFalso{
		busca: func(q string) ([]Resultado, error) {
			if strings.HasSuffix(q, "2") {
				return nil, errors.New("esta falla")
			}
			return []Resultado{
				{"w", "https://en.wikipedia.org/wiki/Hour", "x"}, {"a", "https://a.example/1", "x"}, {"a2", "https://a.example/2", "x"},
				{"b", "https://b.example/", "resumen de b"}, {"c", "https://c.example/" + q[len(q)-1:], "x"}, {"d", "https://d.example/", "x"},
			}, nil
		},
		pagina: func(u string) (string, string, error) {
			switch {
			case u == "https://b.example/":
				return "", "", errors.New("no se deja")
			case strings.HasPrefix(u, "https://c."):
				return "C", "Aquí no se habla de eso.", nil
			}
			return "A", "Old clocks had no minute hands.", nil
		},
	}
	ps, err := m.paraBuscar(t, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range ps {
		got = append(got, fmt.Sprint(p.URL, p.De, p.Texto))
	}
	quiero := []string{"https://a.example/1[1 3]Old clocks had no minute hands.", "https://b.example/[1 3]resumen de b", "https://c.example/1[1]x", "https://c.example/3[3]x"}
	if !slices.Equal(got, quiero) {
		t.Errorf("páginas:\n%q\nquiero\n%q", got, quiero)
	}
}

func TestBuscaNoSePasa(t *testing.T) {
	m := &motorFalso{
		busca: func(q string) (rs []Resultado, _ error) {
			for i := range 5 {
				rs = append(rs, Resultado{"t", fmt.Sprintf("https://s%d.example/%s", i, strings.ReplaceAll(q, " ", "-")), "x"})
			}
			return rs, nil
		},
		pagina: func(string) (string, string, error) {
			return "T", strings.Repeat("clocks had no minute hands ñ ", 2000), nil
		},
	}
	ps, err := m.paraBuscar(t, maxBusquedas, nil)
	total := 0
	con := map[int]bool{}
	for _, p := range ps {
		n := len([]rune(p.Texto))
		if n > maxPagina || n < maxPagina/2 {
			t.Errorf("una página de %d letras", n)
		}
		total += n
		con[p.De[0]] = true
	}
	if err != nil || total > maxPaginas || total < maxPaginas-2*maxPagina || len(con) != maxBusquedas {
		t.Errorf("%d letras de %d búsquedas, %v", total, len(con), err)
	}
	if len(m.leidas) >= maxBusquedas*maxResultados {
		t.Error("lee páginas que ya no caben")
	}
}

func TestBuscaTiraLasCopias(t *testing.T) {
	articulo := "The hour was once a variable part of the day, and minute hands came much later to the clocks that people had in their homes and towers across Europe."
	arts := []material{{Texto: "Intro. " + articulo + " More."}}
	copia := "Portal de relojes. " + articulo
	m := &motorFalso{
		busca: func(string) ([]Resultado, error) {
			return []Resultado{{"t", "https://espejo.example/", "resumen"}}, nil
		},
		pagina: func(string) (string, string, error) { return "T", copia, nil },
	}
	if ps, err := m.paraBuscar(t, 1, arts); err != nil || len(ps) != 0 {
		t.Errorf("se queda con una copia: %+v %v", ps, err)
	}
	// Citar un trozo no es copiar.
	copia += strings.Repeat(" The museum keeps clocks with minute hands and tells another story altogether, with its own words and dates.", 3)
	copia += " And so the curators disagree about who paid for the first public dial in town, and why nobody complained about it until the winter came and the bells froze."
	copia = strings.Replace(copia, "and minute hands came much later to the clocks that people had in their homes and towers across Europe.", "", 1)
	if ps, err := m.paraBuscar(t, 1, arts); err != nil || len(ps) != 1 {
		t.Errorf("tira una página propia: %+v %v", ps, err)
	}
}

func TestBuscaCortada(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	m := &motorFalso{busca: func(string) ([]Resultado, error) { cancel(); return nil, errors.New("cortado") }}
	if _, err := nuevo(m).sesion().busca(ctx, []string{"a", "b"}, nil); !errors.Is(err, context.Canceled) || len(m.buscados) != 1 {
		t.Errorf("%v, %d búsquedas", err, len(m.buscados))
	}
}

func TestCriba(t *testing.T) {
	pags := []pagina{{URL: "https://a.example/x", Texto: "Minute hands were rare. People did not need them at all."}}
	h := func(gravedad, url, prueba string) hallazgo {
		return hallazgo{Frase: "f", Problema: "p", Arreglo: "a", Gravedad: gravedad, PruebaURL: url, Prueba: prueba}
	}
	sinArreglo := h("falso", "", "2+2=4")
	sinArreglo.Arreglo = ""
	for nombre, c := range map[string]struct {
		h      hallazgo
		quiero string // vacío, se tira
	}{
		"con su prueba":        {h("falso", "https://a.example/x", "minute hands were rare"), "falso"},
		"con puntos":           {h("Engañoso", "https://a.example/x/", "Minute hands … did not need them"), "enganoso"},
		"prueba que no está":   {h("falso", "https://a.example/x", "minute hands were everywhere"), "dudoso"},
		"sin prueba":           {h("falso", "https://a.example/x", ""), "dudoso"},
		"dirección inventada":  {h("falso", "https://b.example/", "minute hands were rare"), ""},
		"una cuenta":           {h("falso", " ", "3 × 60 = 180"), "falso"},
		"lo sabe, sin página":  {h("falso", "", "Sin página: lo dice cualquier manual"), "dudoso"},
		"gravedad desconocida": {h("grave", "", "3 × 60 = 180"), "dudoso"},
		"sin arreglo":          {sinArreglo, ""},
	} {
		got := criba([]hallazgo{c.h}, pags)
		switch {
		case c.quiero == "" && len(got) != 0:
			t.Errorf("%s: se queda %+v", nombre, got)
		case c.quiero != "" && (len(got) != 1 || got[0].Gravedad != c.quiero):
			t.Errorf("%s: %+v, quiero %s", nombre, got, c.quiero)
		}
	}
}

func TestAlrededor(t *testing.T) {
	relleno := strings.Repeat("palabras que no vienen a cuento ñoñas ", 100)
	s := relleno + "The first minute hands on clocks." + relleno
	got := alrededor(s, terminos("the minute hands of clocks"), 2500)
	if !strings.Contains(got, "The first minute hands on clocks.") || len([]rune(got)) > 2500 {
		t.Errorf("%d letras: %.200s", len([]rune(got)), got)
	}
	for _, p := range strings.Fields(got) {
		if !strings.Contains(s, p) || strings.HasPrefix(p, "alabras") {
			t.Errorf("palabra partida: %q", p)
		}
	}
	if got := alrededor(relleno+"clocks", terminos("minute hands clocks"), 2500); got != "" {
		t.Errorf("con un solo término no habla de eso: %q", got)
	}
}

func TestContrastadaALaMitad(t *testing.T) {
	for nombre, c := range map[string]struct {
		con    int
		quiero bool
	}{"una de tres": {1, false}, "dos de tres": {2, true}, "ninguna": {0, false}} {
		m := &motorFalso{ia: func(p Peticion, _ int) (string, error) {
			if p.Fase == "juez" {
				return `{"hallazgos":[]}`, nil
			}
			return `{"frases":[{"frase":"a","juicio":"enganoso","importa":2,"busqueda":"1"},{"frase":"b","juicio":"falso","importa":2,"busqueda":"2"},{"frase":"c","juicio":"sin_saber","importa":2,"busqueda":"3"}]}`, nil
		}, busca: func(q string) ([]Resultado, error) {
			if int(q[0]-'0') > c.con {
				return nil, nil
			}
			return []Resultado{{"t", "https://a.example/" + q, "resumen"}}, nil
		}}
		got, err := nuevo(m).sesion().contrasta(t.Context(), Lectura{}, nil)
		if err != nil || got.Hecho != c.quiero {
			t.Errorf("%s: %+v %v", nombre, got, err)
		}
	}
}

// «para» lleva a la sospecha de cada página, aunque alguna de antes no traiga búsqueda.
func TestParaEsLaSospecha(t *testing.T) {
	m := &motorFalso{ia: func(p Peticion, _ int) (string, error) {
		if p.Fase == "juez" {
			return `{"hallazgos":[]}`, nil
		}
		return `{"frases":[{"frase":"a","juicio":"falso","importa":3},{"frase":"b","juicio":"falso","importa":2,"busqueda":"minute hands"}]}`, nil
	}, busca: func(string) ([]Resultado, error) {
		return []Resultado{{"t", "https://a.example/", "resumen"}}, nil
	}}
	con, err := nuevo(m).sesion().contrasta(t.Context(), Lectura{}, nil)
	if err != nil || !con.Hecho || len(m.buscados) != 1 {
		t.Fatalf("%+v, %d búsquedas, %v", con, len(m.buscados), err)
	}
	if u := m.deFase("juez")[0].Usuario; !strings.Contains(u, `{"n":2,"frase":"b"`) || !strings.Contains(u, `para="2"`) {
		t.Errorf("la página no dice de qué sospecha es: %s", u)
	}
}
