package telar

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"homeserver/platform/textx"
)

const (
	minPalabras, maxPalabras = 800, 1500
	maxMoldes                = 2
)

// parrafos son los del cuerpo y la objeción, los que llevan apoyos. Se pueden cambiar.
func parrafos(l Lectura) (out []*Parrafo) {
	for i := range l.Apartados {
		for j := range l.Apartados[i].Parrafos {
			out = append(out, &l.Apartados[i].Parrafos[j])
		}
	}
	for j := range l.Objecion.Parrafos {
		out = append(out, &l.Objecion.Parrafos[j])
	}
	return out
}

// cuerpoDe es el cuerpo ya llano, donde se buscan los términos del glosario.
func cuerpoDe(l Lectura) string {
	var b strings.Builder
	for _, p := range parrafos(l) {
		b.WriteString(" " + llano(p.Texto))
	}
	return b.String()
}

func palabrasDe(l Lectura) (n int) {
	for _, p := range parrafos(l) {
		n += len(strings.Fields(p.Texto))
	}
	return n
}

// comprueba dice, para el modelo, qué no cumple la lectura. Lo que el código puede arreglar
// solo, lo arregla: cuesta menos que pedirlo.
func comprueba(l *Lectura, fuentes []material, puerta bool) (mal []string) {
	di := func(f string, a ...any) { mal = append(mal, fmt.Sprintf(f, a...)) }
	if puerta {
		l.Antes = "" // una puerta no viene de nada
	} else if vacio(l.Antes) {
		di("falta «antes»: dos frases que recuerden el paso anterior")
	}
	faltan(*l, di)

	textos := make([]string, len(fuentes))
	deFuera := map[string]bool{}
	for i, f := range fuentes {
		textos[i] = " " + llano(f.Texto) + " "
		for _, n := range cifras(f.Texto) {
			deFuera[n] = true
		}
		for _, p := range strings.Fields(textos[i]) {
			if n, ok := enLetra[p]; ok {
				deFuera[strconv.Itoa(n)] = true
			}
		}
	}

	calculadas := map[string]bool{}
	cuerpo := cuerpoDe(*l)
	for _, p := range parrafos(*l) {
		if len(p.Apoyos) == 0 {
			di("párrafo sin ningún apoyo: «%s»", principio(p.Texto))
		}
		for i := range p.Apoyos {
			a := &p.Apoyos[i]
			cita := " " + llano(a.Cita) + " "
			esta := func(t string) bool { return cita != "  " && strings.Contains(t, cita) }
			if a.F >= 1 && a.F <= len(textos) && esta(textos[a.F-1]) {
				continue
			}
			// Literal, pero de otro: solo se ha equivocado de número.
			if otro := slices.IndexFunc(textos, esta); otro >= 0 {
				a.F = otro + 1
				continue
			}
			di("cita que no está en el artículo %d: «%s»", a.F, a.Cita)
		}
		propias := map[string]bool{}
		for _, c := range p.Calculos {
			if vacio(c.Cuenta) {
				di("el cálculo de «%s» no lleva la cuenta", c.Cifra)
				continue
			}
			for _, n := range cifras(c.Cifra) {
				propias[n], calculadas[n] = true, true
			}
		}
		for _, n := range cifras(p.Texto) {
			if !deFuera[n] && !propias[n] {
				di("cifra que no está en los artículos ni en «calculos»: %s, en «%s»", n, principio(p.Texto))
			}
		}
	}
	// Fuera del cuerpo no hay apoyos, pero se afirma igual. Las opciones de la pregunta no
	// cuentan, que dos son falsas; ni «antes», que habla de otra lectura.
	for _, f := range []struct{ donde, texto string }{
		{"titulo", l.Titulo}, {"entradilla", l.Entradilla}, {"pregunta_previa.por_que", l.Previa.PorQue}, {"repaso.respuesta", l.Repaso.Respuesta},
	} {
		for _, n := range cifras(f.texto) {
			if !deFuera[n] && !calculadas[n] {
				di("cifra que no está en los artículos ni en «calculos»: %s, en «%s»", n, f.donde)
			}
		}
	}
	for _, t := range visibles(*l) {
		if m, _ := nombraFuentes(t); m != "" {
			di("dice «%s», que el lector no ve, en «%s»", m, principio(t))
		}
	}
	for _, p := range l.Palabras {
		if vacio(p.Palabra) || vacio(p.Es) {
			di("hay una entrada de «palabras» vacía")
		} else if !sale(p.Palabra, cuerpo) {
			di("«%s» está en «palabras» y no sale en el texto", p.Palabra)
		}
	}
	if n := palabrasDe(*l); n < minPalabras || n > maxPalabras {
		di("mide %d palabras; tienen que ser de %d a %d", n, minPalabras, maxPalabras)
	}
	return mal
}

// faltan mira que esté todo lo que se va a enseñar.
func faltan(l Lectura, di func(string, ...any)) {
	for _, c := range []struct{ nombre, valor string }{
		{"titulo", l.Titulo}, {"entradilla", l.Entradilla}, {"en_tu_vida.texto", l.EnTuVida.Texto},
		{"hilos.mas_adentro", l.Hilos.MasAdentro.Pregunta}, {"hilos.la_contraria", l.Hilos.LaContraria.Pregunta}, {"hilos.puente", l.Hilos.Puente.Pregunta},
		{"repaso.pregunta", l.Repaso.Pregunta}, {"repaso.respuesta", l.Repaso.Respuesta}, {"pregunta_previa.pregunta", l.Previa.Pregunta},
	} {
		if vacio(c.valor) {
			di("falta «%s»", c.nombre)
		}
	}
	for i, a := range l.Apartados {
		if vacio(a.Titulo) || len(a.Parrafos) == 0 {
			di("el apartado %d no tiene título o no tiene párrafos", i+1)
		}
	}
	if len(l.Objecion.Parrafos) == 0 {
		di("falta «objecion»")
	}
	for _, p := range parrafos(l) {
		if vacio(p.Texto) {
			di("hay un párrafo vacío")
		}
	}
	distintas := map[string]bool{}
	for _, o := range l.Previa.Opciones {
		if !vacio(o) {
			distintas[strings.ToLower(strings.TrimSpace(o))] = true
		}
	}
	if len(l.Previa.Opciones) != 3 || len(distintas) != 3 {
		di("«pregunta_previa.opciones» tiene que llevar tres opciones distintas")
	}
	if l.Previa.Correcta < 0 || l.Previa.Correcta > 2 {
		di("«pregunta_previa.correcta» falta o no es 0, 1 ni 2")
	}
}

// visibles es todo lo que se lee en la lectura, menos los términos de «palabras».
func visibles(l Lectura) (out []string) {
	for _, t := range campos(&l) {
		out = append(out, *t)
	}
	return out
}

func campos(l *Lectura) []*string {
	out := []*string{&l.Titulo, &l.Entradilla, &l.Previa.Pregunta, &l.Previa.PorQue, &l.Antes, &l.EnTuVida.Texto, &l.Repaso.Pregunta, &l.Repaso.Respuesta, &l.Objecion.Titulo}
	for i := range l.Previa.Opciones {
		out = append(out, &l.Previa.Opciones[i])
	}
	for _, h := range []*Hilo{&l.Hilos.MasAdentro, &l.Hilos.LaContraria, &l.Hilos.Puente} {
		out = append(out, &h.Pregunta, &h.PorQue)
	}
	for i := range l.Apartados {
		out = append(out, &l.Apartados[i].Titulo)
	}
	for i := range l.Palabras {
		out = append(out, &l.Palabras[i].Es)
	}
	for _, p := range parrafos(*l) {
		out = append(out, &p.Texto)
	}
	return out
}

// nombraFuentes busca «las fuentes», «el artículo»… Con «de» detrás suele ser otra cosa: las
// fuentes del Nilo, la fuente de calor, los artículos de lujo. Cita es que se habla de ellas
// como de un texto; quiza, que también puede ser una fuente con agua o un paso de montaña.
func nombraFuentes(s string) (cita, quiza string) {
	for _, frase := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(".,;:?!()", r) }) {
		ps := textx.Words(frase)
		for i := 0; i+1 < len(ps); i++ {
			par, detras := ps[i]+" "+ps[i+1], ps[i+2:]
			if len(detras) > 0 && (detras[0] == "de" || detras[0] == "del") {
				continue
			}
			switch par {
			case "propia fuente", "esta lectura", "lo citado", "la objecion", "esta objecion", "esta madriguera":
				return par, ""
			case "el articulo", "los articulos":
				if len(detras) > 0 && detras[0][0] >= '0' && detras[0][0] <= '9' {
					continue // el de una ley
				}
			case "las fuentes", "la fuente", "este paso":
			default:
				continue
			}
			if i > 0 && (ps[i-1] == "segun" || slices.Contains(deCita, ps[i-1])) || citan(detras) {
				return par, ""
			}
			quiza = cmp.Or(quiza, par)
		}
	}
	return "", quiza
}

// deCita son los verbos con los que se cuenta lo que dice un texto.
var deCita = strings.Fields("dice dicen decia decian dijo cuenta cuentan explica explican senala senalan afirma afirman aclara aclaran menciona mencionan confirma confirman indica indican detalla detallan discrepa discrepan coincide coinciden")

// citan dice si lo que va detrás de «la fuente» es que cuenta algo: «no lo aclara», pero no
// «que dicen milagrosa» ni «cuenta con cuatro caños».
func citan(ps []string) bool {
	for i, p := range ps[:min(len(ps), 4)] {
		switch {
		case p == "que" || p == "donde" || p == "y":
			return false
		case slices.Contains(deCita, p):
			return !strings.HasPrefix(p, "cuenta") || i+1 == len(ps) || ps[i+1] != "con"
		}
	}
	return false
}

// moldes cuenta los «no es X, sino Y»: uno se lee bien; ocho en cinco minutos, no.
func moldes(l Lectura) (n int) {
	for _, s := range visibles(l) {
		for _, frase := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(".;:?!", r) }) {
			ps := textx.Words(frase)
			no := slices.Index(ps, "no")
			if si := slices.Index(ps, "sino"); no >= 0 && si > no {
				n++
			}
		}
	}
	return n
}

// estilo es lo que se pide arreglar, pero por lo que no se tira una lectura ya pagada.
func estilo(l Lectura) (mal []string) {
	if n := moldes(l); n > maxMoldes {
		mal = append(mal, fmt.Sprintf("hay %d frases con el molde «no es X, sino Y»: deja %d como mucho y di las demás en afirmativo", n, maxMoldes))
	}
	for _, s := range visibles(l) {
		if m := hablaUnTexto(s); m != "" {
			mal = append(mal, fmt.Sprintf("dice «%s», y el lector no ve ese texto: cuenta el hecho, o di quién lo dijo si importa (en «%s»)", m, principio(s)))
		}
		if _, m := nombraFuentes(s); m != "" {
			mal = append(mal, fmt.Sprintf("dice «%s», en «%s»: si es el material con el que escribes, el lector no lo ve, y se cuenta el hecho; si es otra cosa, déjalo", m, principio(s)))
		}
	}
	return mal
}

// hablaUnTexto busca «el propio texto dice», «un texto reciente cuenta»… Puede ser el Poema de
// Gilgamesh, así que esto no tira una lectura.
func hablaUnTexto(s string) string {
	ps := textx.Words(s)
	for i, p := range ps {
		if p != "texto" && p != "descripcion" && p != "resumen" {
			continue
		}
		for j := i + 1; j < min(i+4, len(ps)); j++ {
			switch ps[j] {
			case "dice", "cuenta", "llama", "presenta", "explica", "senala", "describe", "recoge", "afirma":
				return strings.Join(ps[i:j+1], " ")
			}
		}
	}
	return ""
}

// sale dice si una entrada del glosario está en el cuerpo, ya llano. Vale en plural o
// conjugada, y con sus palabras separadas.
func sale(entrada, cuerpo string) bool {
	e := llano(entrada)
	if strings.Contains(cuerpo, " "+e) {
		return true
	}
	alguna := false
	for _, p := range strings.Fields(e) {
		r := []rune(p)
		if len(r) < 4 {
			continue
		}
		alguna = true
		if !strings.Contains(cuerpo, " "+string(r[:max(4, len(r)-2)])) {
			return false
		}
	}
	return alguna
}

// Un espacio solo une cifras si separa miles: «en 1900 12 barcos» son dos números.
var esCifra = regexp.MustCompile(`\d{1,3}(?:[ \x{a0}\x{202f}]\d{3})+(?:[.,]\d+)?\b|\d+(?:[.,]\d+)*`)

// cifras son los números de un texto, escritos igual en español que en inglés: 3.600 y
// 3,600 son 3600; 33,3 y 33.3, 33.3.
func cifras(s string) (out []string) {
	for _, n := range esCifra.FindAllString(s, -1) {
		partes := strings.FieldsFunc(n, func(r rune) bool { return r < '0' || r > '9' })
		c := partes[0]
		for i, p := range partes[1:] {
			if len(p) != 3 && i == len(partes)-2 {
				c += "."
			}
			c += p
		}
		out = append(out, c)
	}
	return out
}

// enLetra son los números que un artículo en inglés suele escribir con palabras y una
// lectura en español, con cifras.
var enLetra = map[string]int{
	"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
	"eleven": 11, "twelve": 12, "thirteen": 13, "fourteen": 14, "fifteen": 15, "sixteen": 16, "seventeen": 17, "eighteen": 18, "nineteen": 19,
	"twenty": 20, "thirty": 30, "forty": 40, "fifty": 50, "sixty": 60, "seventy": 70, "eighty": 80, "ninety": 90, "hundred": 100, "thousand": 1000,
}

func principio(s string) string {
	if c := recorta(s, 70); c != s {
		return c + "…"
	}
	return s
}
