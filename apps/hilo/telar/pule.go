package telar

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

type cambio struct {
	Antes   string `json:"antes"`
	Despues string `json:"despues"`
}

// pule es la última mano, solo de estilo: quien escribe con las citas delante deja relleno. Da
// cambios de frases y no otra lectura, así que los apoyos no se tocan. Si no sale, o lo pulido
// no pasa las comprobaciones, se queda como estaba: ya valía.
func (s *sesion) pule(ctx context.Context, l Lectura, vale func(*Lectura) bool) (Lectura, error) {
	usuario := "LECTURA:\n" + soloTexto(l)
	cs, err := hecha(s, "pule", usuario, func() ([]cambio, error) {
		var r struct {
			Cambios []cambio `json:"cambios"`
		}
		err := s.pide(ctx, "pule", usuario, func(b []byte) error { return json.Unmarshal(b, &r) })
		return append([]cambio{}, r.Cambios...), err
	})
	if errors.Is(err, ErrFiltro) || errors.Is(err, ErrIlegible) {
		return l, nil
	}
	if err != nil {
		return Lectura{}, err
	}
	var p Lectura
	if err := json.Unmarshal([]byte(texto(l)), &p); err != nil { // una copia: comparten los párrafos
		return Lectura{}, err
	}
	for _, c := range cs {
		p.cambia(c)
	}
	p.Palabras = slices.DeleteFunc(p.Palabras, func(x Palabra) bool { return !sale(x.Palabra, cuerpoDe(p)) })
	if !vale(&p) {
		return l, nil
	}
	return p, nil
}

// cambia hace un cambio si está claro dónde va, no toca ninguna cifra y no deja un hueco.
func (l *Lectura) cambia(c cambio) {
	if vacio(c.Antes) {
		return
	}
	for i := range l.Palabras {
		if p := &l.Palabras[i]; p.Palabra == c.Antes && !vacio(c.Despues) {
			p.Palabra = c.Despues
			return
		}
	}
	var en *string
	for _, t := range campos(l) {
		switch strings.Count(*t, c.Antes) {
		case 0:
			continue
		case 1:
			if en == nil {
				en = t
				continue
			}
		}
		return // está en dos sitios
	}
	if en == nil || !slices.Equal(cifras(c.Antes), cifras(c.Despues)) {
		return
	}
	era := *en
	*en = strings.Join(strings.Fields(strings.Replace(era, c.Antes, c.Despues, 1)), " ")
	if vacio(*en) || palabrasDe(*l) < minPalabras {
		*en = era
	}
}
