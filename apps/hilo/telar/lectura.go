package telar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"sync"

	"homeserver/platform/app"
)

const (
	letrasArticulo = 60_000 // de cada artículo del paso
	letrasPedido   = 40_000 // y de los que pide el guion
	maxPedidos     = 4
	arreglos       = 2
	maxSabe        = 200 // ideas del cuaderno que se cuentan: las últimas
	porMinuto      = 190 // palabras que se leen en un minuto
	maxFuentes     = 12  // páginas del contraste que se enseñan
)

// material es una fuente con su texto, la que se manda al modelo y en la que se buscan sus
// citas.
type material struct{ Titulo, URL, Texto string }

// Previa sin «correcta» no es la primera opción: es que falta.
func (p *Previa) UnmarshalJSON(b []byte) error {
	type sin Previa
	v := sin{Correcta: -1}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*p = Previa(v)
	return nil
}

// Lectura escribe un paso. Tarda minutos. Si se corta, lo que ya se guardó no se repite.
func (t *Telar) Lectura(ctx context.Context, in LecturaIn) (Lectura, Gasto, error) {
	s := t.sesion()
	s.guardado, s.guarda = in.Guardado, in.Guarda
	l, err := s.lectura(ctx, in)
	if err != nil {
		l = Lectura{}
	}
	return l, s.gasto(), err
}

func (s *sesion) lectura(ctx context.Context, in LecturaIn) (Lectura, error) {
	i := slices.IndexFunc(in.Camino.Pasos, func(p Paso) bool { return p.N == in.N })
	if i < 0 {
		return Lectura{}, fmt.Errorf("telar: el camino no tiene paso %d", in.N)
	}
	puerta := i == 0
	arts, err := s.articulos(ctx, nil, in.Camino.Pasos[i].Articulos, letrasArticulo)
	if err != nil {
		return Lectura{}, err
	}
	if len(arts) == 0 {
		return Lectura{}, ErrSinArticulos
	}
	datos := texto(encargoDe(in, i))

	// Estas dos, y el lector, valen aunque el encargo cambie: entre dos intentos la persona puede
	// haber leído algo más, y no por eso se escribe otra vez.
	guion, err := hecha(s, "guion", "", func() (json.RawMessage, error) { return s.guion(ctx, paquete(datos, arts)) })
	if err != nil {
		return Lectura{}, err
	}
	var pide struct {
		Faltan []string `json:"faltan"`
	}
	// Un guion que no los dice bien no pide nada: se escribe con lo que hay.
	if json.Unmarshal(guion, &pide) == nil {
		if arts, err = s.articulos(ctx, arts, pide.Faltan[:min(len(pide.Faltan), maxPedidos)], letrasPedido); err != nil {
			return Lectura{}, err
		}
	}

	borrador, err := hecha(s, "escribe", "", func() (Lectura, error) {
		return s.escribe(ctx, "escribe", paquete(datos, arts)+"\n\nGUION:\n"+texto(guion))
	})
	if err != nil {
		return Lectura{}, err
	}
	fallos := append(comprueba(&borrador, arts, puerta), estilo(borrador)...)

	con, notas, err := s.revisa(ctx, borrador, arts, datos)
	if err != nil {
		return Lectura{}, err
	}

	// Las páginas que prueban algo entran como un artículo más, el último, con lo que de
	// verdad se leyó en ellas: citar lo que resume el juez no probaría nada.
	todo, citadas := arts, citadasEn(con)
	if len(citadas) > 0 {
		var b strings.Builder
		for _, p := range citadas {
			b.WriteString("== " + p.Titulo + " ==\n" + p.Texto + "\n\n")
		}
		todo = append(slices.Clip(arts), material{Titulo: "Contraste", Texto: b.String()})
	}
	revisado := "TU LECTURA:\n" + enJSON(borrador) + "\n\nHALLAZGOS:\n" + texto(append([]hallazgo{}, con.Hallazgos...))
	if len(citadas) == 0 {
		revisado += "\n(Esta vez no hay artículo con las pruebas del contraste.)"
	}
	revisado += "\n\nSOSPECHAS:\n" + texto(sinJuzgar(con)) + "\n\nNOTAS DEL LECTOR:\n" + texto(notas)
	if len(fallos) > 0 {
		revisado += "\n\nFALLOS QUE HA VISTO EL PROGRAMA:\n- " + strings.Join(fallos, "\n- ")
	}
	base := paquete(datos, todo) + "\n\n" + revisado
	l, err := hecha(s, "reescribe", revisado, func() (Lectura, error) { return s.escribe(ctx, "reescribe", base) })
	if err != nil {
		return Lectura{}, err
	}
	fallos = comprueba(&l, todo, puerta)
	// Reescribir también mete errores nuevos: otra pasada de la lupa, y lo grave se arregla.
	fs, entera, err := s.lupa(ctx, "relupa", l)
	if err != nil {
		return Lectura{}, err
	}
	con.Hecho = con.Hecho && entera
	fs = slices.DeleteFunc(fs, func(f frase) bool { return !f.grave() })
	feo := estilo(l)
	var buena *Lectura // la última que valía: un arreglo puede estropearla
	for n := 1; n <= arreglos && len(fallos)+len(fs)+len(feo) > 0; n++ {
		if len(fallos) == 0 {
			b := l
			buena = &b
		}
		mal := slices.Concat(fallos, feo)
		feo = nil // de lo feo se avisa una vez
		for _, f := range fs {
			mal = append(mal, fmt.Sprintf("«%s»: %s → %s", f.Frase, f.Realidad, f.Arreglo))
		}
		pide := "NUEVA VERSIÓN:\n" + enJSON(l) + "\n\n" + prompt("arregla") + "\n- " + strings.Join(mal, "\n- ")
		l, err = hecha(s, claveArreglo(n), pide, func() (Lectura, error) { return s.escribe(ctx, "arregla", base+"\n\n"+pide) })
		// Lo demás que falle se pasa solo, y al volver se sigue por aquí.
		if buena != nil && (errors.Is(err, ErrFiltro) || errors.Is(err, ErrIlegible)) {
			l, fallos = *buena, nil
			break
		}
		if err != nil {
			return Lectura{}, err
		}
		fallos = comprueba(&l, todo, puerta)
		// Una frase que sigue igual se vuelve a pedir. Si aun así se queda, se queda: la lupa
		// también se equivoca, y no va a tirar ella sola una lectura que el juez ha visto.
		dice := llano(strings.Join(visibles(l), " "))
		fs = slices.DeleteFunc(fs, func(f frase) bool { return !strings.Contains(dice, llano(f.Frase)) })
	}
	if len(fallos) > 0 && buena != nil {
		l, fallos = *buena, nil
	}
	if len(fallos) > 0 {
		// Los arreglos no valen: si se quedaran guardados, probar otra vez daría lo mismo.
		for n := 1; n <= arreglos; n++ {
			if err := s.apunta(claveArreglo(n), nil); err != nil {
				return Lectura{}, err
			}
		}
		return Lectura{}, &NoPasa{"la lectura", fallos}
	}
	if l, err = s.pule(ctx, l, func(p *Lectura) bool { return len(comprueba(p, todo, puerta)) == 0 }); err != nil {
		return Lectura{}, err
	}
	acaba(&l, arts, citadas, con)
	return l, nil
}

// sinJuzgar son las sospechas de peso que el juez no ha convertido en hallazgo: van a quien
// reescribe como duda, no como orden.
func sinJuzgar(con contraste) []sospecha {
	var fs []frase
	for _, f := range con.Frases {
		ya := slices.ContainsFunc(con.Hallazgos, func(h hallazgo) bool {
			return slices.ContainsFunc(append(h.TambienEn, h.Frase), func(x string) bool { return llano(x) == llano(f.Frase) })
		})
		if f.Importa >= 2 && !ya && len(fs) < maxAviso {
			fs = append(fs, f)
		}
	}
	return sospechas(fs)
}

func claveArreglo(n int) string { return fmt.Sprintf("arregla-%d", n) }

// encargo es lo que se cuenta del paso. Los nombres son los que usan los prompts.
type encargo struct {
	Madriguera     string   `json:"madriguera"`
	PreguntaGrande string   `json:"pregunta_grande"`
	Paso           Paso     `json:"paso"`
	Siguiente      string   `json:"siguiente,omitempty"`
	MasTarde       []string `json:"mas_tarde,omitempty"`
	OtraPuerta     string   `json:"otra_puerta,omitempty"`
	YaSabe         []string `json:"ya_sabe"`
	LlegaPor       string   `json:"llega_por"`
	SePerdio       []string `json:"se_perdio,omitempty"`
}

func encargoDe(in LecturaIn, i int) encargo {
	c := in.Camino
	e := encargo{Madriguera: c.Madriguera, PreguntaGrande: c.PreguntaGrande, Paso: c.Pasos[i], OtraPuerta: in.OtraPuerta, SePerdio: in.Perdido, LlegaPor: "es una puerta"}
	if i > 0 {
		e.LlegaPor = "acaba de leer el paso anterior: " + c.Pasos[i-1].Pregunta
	}
	// Lo de este camino, siempre: el cuaderno puede ser tan largo que no quepa entero.
	for _, p := range c.Pasos[:i] {
		e.YaSabe = append(e.YaSabe, ideas(p.Explica)...)
	}
	for _, idea := range ideas(in.Sabe) {
		if !slices.Contains(e.YaSabe, idea) {
			e.YaSabe = append(e.YaSabe, idea)
		}
	}
	for j, p := range c.Pasos[i+1:] {
		if j == 0 {
			e.Siguiente = p.Pregunta
		}
		e.MasTarde = append(e.MasTarde, p.Pregunta+" ("+strings.Join(ideas(p.Explica), "; ")+")")
	}
	return e
}

// paquete es el encargo con los artículos detrás, numerados desde 1.
func paquete(datos string, arts []material) string {
	var b strings.Builder
	b.WriteString(aviso + "\n\n" + datos)
	for i, a := range arts {
		b.WriteString("\n\n" + delimita("articulo", a.Texto, "n", fmt.Sprint(i+1), "titulo", a.Titulo))
	}
	return b.String()
}

// articulos añade a ya los que existan de esos títulos y no estén.
func (s *sesion) articulos(ctx context.Context, ya []material, titulos []string, letras int) ([]material, error) {
	if len(titulos) == 0 {
		return ya, nil
	}
	as, err := s.m.Articulos(ctx, titulos)
	if err != nil {
		return nil, fmt.Errorf("telar: leer los artículos: %w", err)
	}
	for _, a := range as {
		if !vacio(a.Texto) && !slices.ContainsFunc(ya, func(m material) bool { return m.Titulo == a.Titulo }) {
			ya = append(ya, material{a.Titulo, a.URL, recorta(a.Texto, letras)})
		}
	}
	return ya, nil
}

func (s *sesion) guion(ctx context.Context, usuario string) (json.RawMessage, error) {
	var guion json.RawMessage
	err := s.pide(ctx, "guion", usuario, func(b []byte) error {
		var v struct {
			Gancho    string            `json:"gancho"`
			Escalones []json.RawMessage `json:"escalones"`
		}
		if json.Unmarshal(b, &v) != nil || vacio(v.Gancho) || len(v.Escalones) == 0 {
			return errors.New("faltaba «gancho» o «escalones»")
		}
		guion = b
		return nil
	})
	return guion, err
}

func (s *sesion) escribe(ctx context.Context, fase, usuario string) (Lectura, error) {
	var l Lectura
	err := s.pide(ctx, fase, usuario, en(&l, func(l *Lectura) error {
		if len(parrafos(*l)) == 0 {
			return errors.New("faltaba «apartados», o venían sin párrafos")
		}
		// Esto lo pone el código al acabar.
		l.Fuentes, l.Minutos, l.Contrastada = nil, 0, false
		return nil
	}))
	return l, err
}

// revisa pasa el borrador por los dos lectores a la vez: uno mira si es verdad; el otro, si
// se entiende y dónde aburre. Si uno falla se espera al otro, que ya está pagado, y queda
// guardado para el siguiente intento.
func (s *sesion) revisa(ctx context.Context, l Lectura, arts []material, datos string) (con contraste, notas json.RawMessage, err error) {
	errCon, errLec := errPanico, errPanico
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		app.Safe(s.log, "contrastar una lectura", func() { con, errCon = s.contrasta(ctx, l, arts) })
	}()
	go func() {
		defer wg.Done()
		app.Safe(s.log, "leer una lectura como lector", func() {
			notas, errLec = hecha(s, "lector", "", func() (json.RawMessage, error) { return s.lee(ctx, l, datos) })
			if errors.Is(errLec, ErrFiltro) {
				notas, errLec = json.RawMessage(`{"notas":[]}`), nil
			}
		})
	}()
	wg.Wait()
	return con, notas, errors.Join(errCon, errLec)
}

func (s *sesion) lee(ctx context.Context, l Lectura, datos string) (json.RawMessage, error) {
	var notas json.RawMessage
	err := s.pide(ctx, "lector", datos+"\n\nLECTURA:\n"+soloTexto(l), func(b []byte) error {
		var v struct {
			Notas *[]json.RawMessage `json:"notas"`
		}
		if json.Unmarshal(b, &v) != nil || v.Notas == nil {
			return errors.New("faltaba «notas»")
		}
		notas = b
		return nil
	})
	return notas, err
}

// citadasEn son las páginas en las que se apoya algún hallazgo.
func citadasEn(con contraste) (out []pagina) {
	for _, p := range con.Paginas {
		if slices.ContainsFunc(con.Hallazgos, func(h hallazgo) bool { return h.PruebaURL == p.URL }) {
			out = append(out, p)
		}
	}
	return out
}

// acaba pone lo que no escribe el modelo. Al final, el número de cada apoyo es el de su
// fuente en l.Fuentes, también en lo que cita del contraste.
func acaba(l *Lectura, arts []material, citadas []pagina, con contraste) {
	l.Fuentes = nil
	for _, a := range arts {
		l.Fuentes = append(l.Fuentes, Fuente{Titulo: a.Titulo, URL: a.URL})
	}
	deContraste := slices.Clone(citadas)
	for _, p := range con.Paginas {
		if len(deContraste) >= maxFuentes {
			break
		}
		if !slices.ContainsFunc(deContraste, func(q pagina) bool { return q.URL == p.URL }) {
			deContraste = append(deContraste, p)
		}
	}
	for _, p := range deContraste {
		l.Fuentes = append(l.Fuentes, Fuente{Titulo: p.Titulo, URL: p.URL, Contraste: true})
	}
	for _, p := range parrafos(*l) {
		for i := range p.Apoyos {
			a := &p.Apoyos[i]
			if a.F == len(arts)+1 {
				en := slices.IndexFunc(citadas, func(p pagina) bool { return literal(a.Cita, p.Titulo+" "+p.Texto) })
				a.F += max(0, en)
			}
		}
	}
	l.Contrastada = con.Hecho
	l.Previa.baraja(l.Titulo)
	l.Minutos = max(1, (palabrasDe(*l)+porMinuto/2)/porMinuto)
}

// baraja mueve la respuesta buena: el modelo la pone casi siempre la primera. Sale del título,
// para que la misma lectura la tenga siempre en el mismo sitio.
func (p *Previa) baraja(titulo string) {
	if p.Correcta < 0 || p.Correcta >= len(p.Opciones) {
		return
	}
	h := fnv.New32a()
	h.Write([]byte(titulo))
	a := int(h.Sum32() % uint32(len(p.Opciones)))
	p.Opciones = slices.Clone(p.Opciones)
	p.Opciones[a], p.Opciones[p.Correcta] = p.Opciones[p.Correcta], p.Opciones[a]
	p.Correcta = a
}

// enJSON es la lectura como la escribe el modelo, sin los campos que pone el código.
func enJSON(l Lectura) string {
	return texto(struct {
		Lectura
		Fuentes     any `json:"fuentes,omitempty"`
		Minutos     any `json:"minutos,omitempty"`
		Contrastada any `json:"contrastada,omitempty"`
	}{Lectura: l})
}

// soloTexto es la lectura como la ve quien la lee, sin apoyos ni cuentas.
func soloTexto(l Lectura) string {
	type apartado struct {
		Titulo   string   `json:"titulo"`
		Parrafos []string `json:"parrafos"`
	}
	plano := func(a Apartado) apartado {
		out := apartado{Titulo: a.Titulo}
		for _, p := range a.Parrafos {
			out.Parrafos = append(out.Parrafos, p.Texto)
		}
		return out
	}
	v := struct {
		Titulo     string     `json:"titulo"`
		Entradilla string     `json:"entradilla"`
		Previa     Previa     `json:"pregunta_previa"`
		Antes      string     `json:"antes"`
		Apartados  []apartado `json:"apartados"`
		Objecion   apartado   `json:"objecion"`
		EnTuVida   any        `json:"en_tu_vida"`
		Palabras   []Palabra  `json:"palabras"`
		Hilos      Hilos      `json:"hilos"`
		Repaso     Repaso     `json:"repaso"`
	}{Titulo: l.Titulo, Entradilla: l.Entradilla, Previa: l.Previa, Antes: l.Antes, Objecion: plano(l.Objecion), EnTuVida: l.EnTuVida, Palabras: l.Palabras, Hilos: l.Hilos, Repaso: l.Repaso}
	for _, a := range l.Apartados {
		v.Apartados = append(v.Apartados, plano(a))
	}
	return texto(v)
}
