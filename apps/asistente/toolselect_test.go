package asistente

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// fakeTools hace n herramientas de una app («» para las propias).
func fakeTools(app, prefix string, n int) []tool {
	var out []tool
	for i := 0; i < n; i++ {
		t := newTool(fmt.Sprintf("%s_%d", prefix, i), "x", map[string]any{"type": "object"}, nil)
		t.app = app
		out = append(out, t)
	}
	return out
}

func count(tools []tool) map[string]int {
	m := map[string]int{}
	for _, t := range tools {
		m[t.app]++
	}
	return m
}

func TestPickTools(t *testing.T) {
	var all []tool
	all = append(all, fakeTools("", "notas", 14)...)
	all = append(all, fakeTools("agenda", "agenda", 30)...)
	all = append(all, fakeTools("entreno", "entreno", 20)...)
	all = append(all, fakeTools("compra", "compra", 6)...)
	all = append(all, fakeTools("papeles", "papeles", 6)...)
	all = append(all, fakeTools("gastos", "gastos", 6)...)
	all = append(all, fakeTools("habitos", "habitos", 6)...)
	all = append(all, fakeTools("cartera", "cartera", 9)...)
	all = append(all, fakeTools("casa", "casa", 6)...)
	all = append(all, fakeTools("coche", "coche", 6)...)
	all = append(all, fakeTools("series", "series", 9)...)
	all = append(all, fakeTools("leer", "leer", 6)...)
	all = append(all, fakeTools("libros", "libros", 12)...)
	pick := func(texts ...string) (*seleccion, map[string]int) {
		s := newSeleccion(all)
		for _, x := range texts {
			if strings.Contains(x, "[Herramientas") {
				s.abrePorMarca(x)
			} else {
				s.abrePorTexto(x)
			}
		}
		return s, count(s.lista())
	}
	// Sin pistas, solo las propias: lo demás se abre cuando haga falta.
	if s, c := pick("vale, estupendo"); len(s.lista()) != 14 {
		t.Fatalf("sin pistas: %v", c)
	}
	// Se abre lo que se nombra, entero.
	if _, c := pick("¿Qué libro estoy leyendo?"); c["libros"] != 12 || c["casa"] != 0 {
		t.Fatalf("libros: %v", c)
	}
	if _, c := pick("He repostado 40 litros"); c["coche"] != 6 {
		t.Fatalf("coche: %v", c)
	}
	// Una clave corta no es el comienzo de cualquier palabra: «gas», «tie», «ver».
	if _, c := pick("He gastado 20 €, ¿tiene sentido este verano?"); c["gastos"] != 6 || c["casa"]+c["papeles"]+c["series"] != 0 {
		t.Fatalf("claves cortas: %v", c)
	}
	// Y lo usado en la charla («bórralo»).
	if _, c := pick("Hecho.\n[Herramientas: libros_3, texto_de_fuera]", "bórralo"); c["libros"] != 12 {
		t.Fatalf("usado hace poco: %v", c)
	}
	// Nunca pasa del máximo, y para hacer sitio cierra lo que no se ha usado.
	s := newSeleccion(append(all, fakeTools("dossier", "dossier", 60)...))
	s.abrePorMarca("Hecho.\n[Herramientas: agenda_1]")
	for _, g := range []string{"entreno", "compra", "papeles", "gastos", "habitos", "cartera", "dossier"} {
		if !s.abre(g) || len(s.lista()) > maxTools {
			t.Fatalf("al abrir %s: %d", g, len(s.lista()))
		}
	}
	if c := count(s.lista()); c["agenda"] != 30 || c["dossier"] != 60 || c["entreno"] != 0 {
		t.Fatalf("lo que queda abierto: %v", c)
	}
	// Con pocas, todas tal cual y nada que abrir.
	if s := newSeleccion(all[:50]); len(s.lista()) != 50 {
		t.Fatalf("pocas: %d", len(s.lista()))
	}
}

// El correo, los lugares y la agenda se abren por separado, y cada herramienta sigue siendo de
// su app para lo demás.
func TestGroups(t *testing.T) {
	for name, want := range map[string]string{"agenda_ver": "agenda", "tareas_crear": "agenda", "mapa_ruta": "agenda", "correo_leer": grupoCorreo, "contactos_buscar": grupoCorreo, "envios_ver": grupoCorreo} {
		tl := newTool(name, "x", nil, nil)
		tl.app = "agenda"
		if g := grupoDe(tl); g != want {
			t.Errorf("%s: %q", name, g)
		}
	}
	for name, want := range map[string]string{"tiempo": grupoLugares, "bus_llegadas": grupoLugares, "notas_guardar": "", "memoria_buscar": "", "partes": ""} {
		if g := grupoDe(newTool(name, "x", nil, nil)); g != want {
			t.Errorf("%s: %q", name, g)
		}
	}
	for n := range deLugares {
		if !slices.Contains(propias(), n) {
			t.Errorf("%s ya no existe", n)
		}
	}
}

// Dossier trae muchas herramientas (unas 50): entra entera cuando se habla
// de empleo, del currículum o del perfil, y si no, cede el sitio a las demás.
func TestPickToolsDossier(t *testing.T) {
	var all []tool
	all = append(all, fakeTools("", "notas", 14)...)
	all = append(all, fakeTools("agenda", "agenda", 30)...)
	all = append(all, fakeTools("entreno", "entreno", 20)...)
	all = append(all, fakeTools("compra", "compra", 6)...)
	all = append(all, fakeTools("papeles", "papeles", 6)...)
	all = append(all, fakeTools("gastos", "gastos", 6)...)
	all = append(all, fakeTools("libros", "libros", 12)...)
	all = append(all, fakeTools("dossier", "dossier", 45)...)
	// Las de upstream empiezan por un verbo en inglés, que no cuenta como clave.
	for _, prefix := range []string{"list", "get", "set", "search"} {
		all = append(all, fakeTools("dossier", prefix, 1)...)
	}
	pickTools := func(text string) []tool {
		s := newSeleccion(all)
		s.abrePorTexto(text)
		return s.lista()
	}
	for _, text := range []string{"Actualiza mi currículum con el puesto nuevo", "¿Qué pone mi perfil de LinkedIn?", "Sube mi salario esperado a 45.000", "Cambia el modelo de Dossier"} {
		if c := count(pickTools(text)); c["dossier"] != 49 {
			t.Errorf("%q: %v", text, c)
		}
	}
	if c := count(pickTools("Apunta leche en la lista de la compra")); c["dossier"] != 0 || c["compra"] != 6 {
		t.Errorf("compra: %v", c)
	}
}
