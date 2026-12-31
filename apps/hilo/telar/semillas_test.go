package telar

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func dado(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, 1)) }

func pensares(list []Semilla) (n int) {
	for _, s := range list {
		if s.Tipo == tipoPensar {
			n++
		}
	}
	return n
}

func TestSemillas(t *testing.T) {
	if len(semillasCSV) > 60<<10 {
		t.Errorf("semillas.csv pesa %d bytes: 60 KB como mucho", len(semillasCSV))
	}
	if !strings.HasPrefix(semillasCSV, "campo;tipo;titulo\n") {
		t.Error("falta la cabecera")
	}
	// Una línea mal hecha se salta al leer: aquí se ve.
	if rows := strings.Count(semillasCSV, "\n") - 1; rows != len(semillas()) {
		t.Errorf("%d líneas y %d semillas", rows, len(semillas()))
	}
	titles := map[string]bool{}
	count := map[string]map[string]int{tipoMundo: {}, tipoPensar: {}}
	for _, s := range semillas() {
		if s.Titulo == "" || strings.TrimSpace(s.Titulo) != s.Titulo || strings.ContainsAny(s.Titulo, "_|#[]") {
			t.Errorf("título raro: %q", s.Titulo)
		}
		if titles[s.Titulo] {
			t.Errorf("%q está dos veces", s.Titulo)
		}
		titles[s.Titulo] = true
		if familias[s.Campo] == "" {
			t.Errorf("%q: el campo %q no tiene familia", s.Titulo, s.Campo)
		}
		if count[s.Tipo] == nil {
			t.Fatalf("%q: tipo %q", s.Titulo, s.Tipo)
		}
		count[s.Tipo][s.Campo]++
	}
	for field := range familias {
		if n := count[tipoMundo][field]; n < 30 || n > 50 {
			t.Errorf("%s: %d de mundo, y tienen que ir a la par", field, n)
		}
		if n := count[tipoPensar][field]; n < 8 {
			t.Errorf("%s: solo %d de pensar", field, n)
		}
	}
}

func TestEligeTres(t *testing.T) {
	recent := []string{"universo", "comida", "mente"}
	first := 0
	for seed := range uint64(300) {
		got := Elige(3, nil, recent, dado(seed))
		if len(got) != 3 || pensares(got) != 1 {
			t.Fatalf("con %d: %v", seed, got)
		}
		families := map[string]bool{}
		for _, s := range got {
			families[familias[s.Campo]] = true
			if slices.Contains(recent, s.Campo) {
				t.Errorf("con %d sale %s, que es de los últimos", seed, s.Campo)
			}
		}
		if len(families) != 3 {
			t.Errorf("con %d, campos que se parecen: %v", seed, got)
		}
		if got[0].Tipo == tipoPensar {
			first++
		}
		if again := Elige(3, nil, recent, dado(seed)); !reflect.DeepEqual(got, again) {
			t.Fatalf("con %d da %v y luego %v", seed, got, again)
		}
	}
	// La primera es la que se escribe sola.
	if first < 60 || first > 140 {
		t.Errorf("la de pensar va la primera %d veces de 300", first)
	}
}

func TestEligeDeUnaEnUna(t *testing.T) {
	rnd := dado(7)
	var seen []Semilla
	for range 30 {
		seen = append(seen, Elige(1, seen, nil, rnd)...)
	}
	if len(seen) != 30 || pensares(seen) != 10 {
		t.Errorf("%d de pensar en %d", pensares(seen), len(seen))
	}
}

// Con todos los campos entre los últimos, toca el que hace más que no sale.
func TestEligeElMasAntiguo(t *testing.T) {
	var recent []string
	for _, s := range semillas() {
		if !slices.Contains(recent, s.Campo) {
			recent = append(recent, s.Campo)
		}
	}
	recent = append(recent, recent[0]) // el primero ha vuelto a salir
	for seed := range uint64(20) {
		if got := Elige(1, nil, recent, dado(seed)); got[0].Campo != recent[1] {
			t.Errorf("sale %s y no %s", got[0].Campo, recent[1])
		}
	}
}

// Hasta la última, sin repetir y sin quedarse corto cuando se acaba un tipo.
func TestEligeHastaElFinal(t *testing.T) {
	rnd := dado(3)
	var seen []Semilla
	titles := map[string]bool{}
	for len(seen) < len(semillas()) {
		got := Elige(3, seen, nil, rnd)
		if want := min(3, len(semillas())-len(seen)); len(got) != want {
			t.Fatalf("con %d vistas da %d y no %d", len(seen), len(got), want)
		}
		for _, s := range got {
			if titles[s.Titulo] {
				t.Fatalf("repite %q", s.Titulo)
			}
			titles[s.Titulo] = true
		}
		seen = append(seen, got...)
	}
	if got := Elige(3, seen, nil, rnd); len(got) != 0 {
		t.Errorf("no queda ninguna y da %v", got)
	}
}

// El campo de una semilla puede cambiar de una versión a otra: sigue siendo la misma.
func TestEligeMiraElTitulo(t *testing.T) {
	var seen []Semilla
	for _, s := range semillas()[1:] {
		seen = append(seen, Semilla{Campo: "otro", Titulo: s.Titulo})
	}
	if got := Elige(3, seen, nil, dado(1)); len(got) != 1 || got[0] != semillas()[0] {
		t.Errorf("da %v", got)
	}
}
