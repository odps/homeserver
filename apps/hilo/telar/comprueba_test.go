package telar

import (
	"slices"
	"strings"
	"testing"
)

func TestLecturasDeVerdad(t *testing.T) {
	for nombre, quiero := range map[string][]string{
		"lectura-tiempo-1": nil,
		"lectura-tiempo-2": nil,
		// Este se le escapó a la prueba.
		"lectura-animales-1": {"«área de uso» está en «palabras» y no sale en el texto"},
	} {
		l := lee[Lectura](t, nombre)
		if mal := comprueba(&l, fuentesDe(l), strings.HasSuffix(nombre, "-1")); !slices.Equal(mal, quiero) {
			t.Errorf("%s: %q, quiero %q", nombre, mal, quiero)
		}
	}
}

// Cada comprobación, con una lectura buena a la que se le estropea una sola cosa.
func TestCompruebaLectura(t *testing.T) {
	for nombre, c := range map[string]struct {
		rompe func(*Lectura)
		fallo string
	}{
		"cita inventada":     {func(l *Lectura) { l.Apartados[0].Parrafos[0].Apoyos[0].Cita = "the hour was invented in Madrid" }, "cita que no está"},
		"cita vacía":         {func(l *Lectura) { l.Apartados[0].Parrafos[0].Apoyos[0].Cita = " … " }, "cita que no está"},
		"cita a medias":      {func(l *Lectura) { l.Apartados[0].Parrafos[0].Apoyos[0].Cita = "ne hour of time is divided" }, "cita que no está"},
		"sin apoyo":          {func(l *Lectura) { l.Apartados[1].Parrafos[0].Apoyos = nil }, "sin ningún apoyo"},
		"cifra nueva":        {func(l *Lectura) { l.Apartados[0].Parrafos[0].Texto += " Son 7.777 pasos." }, "cifra que no está en los artículos ni en «calculos»: 7777"},
		"cifra sin decimal":  {func(l *Lectura) { l.Apartados[0].Parrafos[0].Texto += " Son 77,7 pasos." }, ": 77.7"},
		"cálculo sin cuenta": {func(l *Lectura) { l.Apartados[0].Parrafos[0].Calculos[0].Cuenta = "" }, "no lleva la cuenta"},
		"cifra en repaso":    {func(l *Lectura) { l.Repaso.Respuesta += " En 1789." }, "1789, en «repaso.respuesta»"},
		"nombra las fuentes": {func(l *Lectura) { l.Apartados[0].Parrafos[0].Texto += " Las fuentes no lo aclaran." }, "dice «las fuentes»"},
		"nombra el artículo": {func(l *Lectura) { l.Hilos.Puente.PorQue = "Lo cuenta el artículo." }, "dice «el articulo»"},
		"corta":              {func(l *Lectura) { l.Apartados = l.Apartados[:2] }, "tienen que ser de 800 a 1500"},
		"larga": {func(l *Lectura) {
			l.Apartados[0].Parrafos[0].Texto += strings.Repeat(" más", 700)
		}, "tienen que ser de 800 a 1500"},
		"glosario que sobra":  {func(l *Lectura) { l.Palabras = append(l.Palabras, Palabra{"clepsidra", "reloj de agua"}) }, "«clepsidra» está en «palabras»"},
		"glosario vacío":      {func(l *Lectura) { l.Palabras[0].Es = "" }, "«palabras» vacía"},
		"dos opciones":        {func(l *Lectura) { l.Previa.Opciones = l.Previa.Opciones[:2] }, "tres opciones"},
		"opciones iguales":    {func(l *Lectura) { l.Previa.Opciones[1] = l.Previa.Opciones[0] }, "tres opciones"},
		"correcta fuera":      {func(l *Lectura) { l.Previa.Correcta = 3 }, "pregunta_previa.correcta"},
		"sin título":          {func(l *Lectura) { l.Titulo = " " }, "falta «titulo»"},
		"sin puente":          {func(l *Lectura) { l.Hilos.Puente.Pregunta = "" }, "falta «hilos.puente»"},
		"sin repaso":          {func(l *Lectura) { l.Repaso = Repaso{} }, "falta «repaso.respuesta»"},
		"sin objeción":        {func(l *Lectura) { l.Objecion = Apartado{} }, "falta «objecion»"},
		"sin en tu vida":      {func(l *Lectura) { l.EnTuVida.Texto = "" }, "falta «en_tu_vida.texto»"},
		"apartado sin título": {func(l *Lectura) { l.Apartados[1].Titulo = "" }, "el apartado 2"},
		"párrafo vacío":       {func(l *Lectura) { l.Apartados[1].Parrafos[0].Texto = "" }, "párrafo vacío"},
	} {
		t.Run(nombre, func(t *testing.T) {
			l := lee[Lectura](t, "lectura-tiempo-1")
			fuentes := fuentesDe(l)
			c.rompe(&l)
			quiere(t, comprueba(&l, fuentes, true), c.fallo)
		})
	}
}

func TestAntes(t *testing.T) {
	l := lee[Lectura](t, "lectura-tiempo-2")
	fuentes := fuentesDe(l)
	l.Antes = ""
	quiere(t, comprueba(&l, fuentes, false), "falta «antes»")
	l.Antes = "Ayer vimos otra cosa."
	if mal := comprueba(&l, fuentes, true); len(mal) > 0 || l.Antes != "" {
		t.Errorf("en una puerta se quita: %q, %q", mal, l.Antes)
	}
}

// Si la cita es literal pero de otro artículo, se corrige el número sin volver a pagar.
func TestApoyoConOtroNumero(t *testing.T) {
	l := lee[Lectura](t, "lectura-tiempo-1")
	fuentes := fuentesDe(l)
	a := &l.Apartados[0].Parrafos[0].Apoyos[0]
	era := a.F
	for _, f := range []int{0, era + 1, 99} {
		a.F = f
		if mal := comprueba(&l, fuentes, true); len(mal) > 0 || a.F != era {
			t.Errorf("con f=%d: %q, queda %d", f, mal, a.F)
		}
	}
}

func TestCifras(t *testing.T) {
	for in, quiero := range map[string][]string{
		"Son 3.600 o 3,600 o 3 600":     {"3600", "3600", "3600"},
		"33,3 y 33.3":                   {"33.3", "33.3"},
		"1.234,5 y 1,234.5":             {"1234.5", "1234.5"},
		"30, 20, 15. Fin":               {"30", "20", "15"},
		"en 1900 12 barcos y 3:23:17":   {"1900", "12", "3", "23", "17"},
		"en 1900 123 barcos":            {"1900", "123"},
		"0,125 y 12.345.678":            {"0125", "12345678"},
		"siglo XVI, ninguna":            nil,
		"30.000 millones, el 5 % de 12": {"30000", "5", "12"},
	} {
		if got := cifras(in); !slices.Equal(got, quiero) {
			t.Errorf("cifras(%q) = %q, quiero %q", in, got, quiero)
		}
	}
	// El artículo lo dice con letras.
	l := lee[Lectura](t, "lectura-tiempo-1")
	fuentes := fuentesDe(l)
	l.Apartados[0].Parrafos[0].Texto += " Hay 90 barcos."
	quiere(t, comprueba(&l, fuentes, true), "90")
	fuentes[0].Texto += " Ninety ships."
	if mal := comprueba(&l, fuentes, true); len(mal) > 0 {
		t.Errorf("con el número en letra: %q", mal)
	}
}

func TestNombraFuentes(t *testing.T) {
	for in, quiero := range map[string]string{
		"Las fuentes discrepan.":              "las fuentes",
		"según la propia fuente":              "propia fuente",
		"Los ARTÍCULOS no lo dicen":           "los articulos",
		"Buscó las fuentes del Nilo":          "",
		"El Sol es la fuente de casi todo":    "",
		"una fuente con agua, varios relojes": "",
		"Lo cuenta el artículo.":              "el articulo",
		"Según la fuente, llovía":             "la fuente",
		"Las fuentes antiguas no lo aclaran":  "las fuentes",
		"La fuente no dice cuándo":            "la fuente",
		// Una de agua, uno de una ley y uno de montaña.
		"El artículo 19 de la Constitución lo permite":          "",
		"Según el artículo 1.902 del Código Civil":              "",
		"Según los artículos 19 y 20, dice el juez":             "",
		"Bebió de la fuente y enfermó. Dicen que no fue ella":   "",
		"La fuente que dicen milagrosa cuenta con cuatro caños": "",
		"La fuente cuenta con cuatro caños":                     "",
		"Duchamp firmó La fuente y la mandó":                    "",
		"Cruzaron este paso con mulas":                          "",
	} {
		if got, _ := nombraFuentes(in); got != quiero {
			t.Errorf("%q: %q, quiero %q", in, got, quiero)
		}
	}
}

func TestSale(t *testing.T) {
	cuerpo := " " + llano("Los perros sobremarcan. En las escrituras posicionales el valor cambia.")
	for in, quiero := range map[string]bool{"sobremarcar": true, "Escritura posicional": true, "marcar": false, "escritura cuneiforme": false, "pez": false} {
		if got := sale(in, cuerpo); got != quiero {
			t.Errorf("%q: %v", in, got)
		}
	}
}

func TestEstilo(t *testing.T) {
	l := Lectura{Titulo: "No es una hora, sino dos", Entradilla: "No pasa nada. Sino al revés; no importa.", Antes: "No quería ir, sino volver."}
	if n := moldes(l); n != 2 || estilo(l) != nil {
		t.Errorf("%d moldes, %q", n, estilo(l))
	}
	l.Repaso.Respuesta = "No sale del cielo, sino de una cuenta."
	quiere(t, estilo(l), "hay 3 frases")
	for in, quiero := range map[string]string{
		"El propio texto dice que no.": "texto dice", "Un texto reciente cuenta otra cosa.": "texto reciente cuenta",
		"El texto la llama tóxica.": "texto la llama", "Un texto de barro.": "",
	} {
		if got := hablaUnTexto(in); got != quiero {
			t.Errorf("%q: %q", in, got)
		}
	}
	quiere(t, estilo(Lectura{Entradilla: "El propio texto dice que no."}), "el lector no ve ese texto")
	// Lo que puede ser otra cosa se avisa, sin tirar nada; el artículo de una ley, ni eso.
	quiere(t, estilo(Lectura{Entradilla: "En las fuentes no hay nada."}), "«las fuentes»")
	if mal := estilo(Lectura{Entradilla: "El artículo 19 lo permite, y la fuente de la plaza sigue."}); mal != nil {
		t.Errorf("%q", mal)
	}
}
