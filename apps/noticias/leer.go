package noticias

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/textx"
)

// «Guardar» manda el titular a la app leer (Guardados), que es quien lo guarda: aquí no queda copia.
// Las dos apps hablan por 127.0.0.1, sin pasar por la pasarela.

type leerClient struct {
	base string
	http *http.Client
	sign func(*http.Request) // env.SignTo("leer")
}

const (
	// savedWait es lo que espera la página para saber qué hay guardado: sin eso sale igual.
	savedWait = 1500 * time.Millisecond
	saveWait  = 5 * time.Second
	// maxAsk son los enlaces por los que deja preguntar Leer de una vez.
	maxAsk = 300
)

const errLeerDown = app.Bad("Guardados no responde. Prueba otra vez dentro de un rato.")

// call hace una petición a Leer. Un error app.Bad es de los que se le pueden enseñar a la
// persona; los demás no llevan nada de lo que se ha mandado.
func (l *leerClient) call(ctx context.Context, path string, in, out any) error {
	body, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, "POST", l.base+path, bytes.NewReader(body))
	if err != nil {
		return errors.New("la dirección de Leer no vale")
	}
	req.Header.Set("Content-Type", "application/json")
	l.sign(req)
	resp, err := l.http.Do(req)
	if err != nil {
		return errors.New("no responde")
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode == http.StatusUnprocessableEntity {
		var no struct{ Error string }
		if dec.Decode(&no) == nil && no.Error != "" {
			return app.Bad(textx.Line(no.Error, 300))
		}
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("respondió %d", resp.StatusCode)
	}
	if dec.Decode(out) != nil {
		return errors.New("ha respondido algo que no se entiende")
	}
	return nil
}

// save guarda un titular y dice si ya estaba.
func (l *leerClient) save(ctx context.Context, user string, it digestItem) (already bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, saveWait)
	defer cancel()
	var out struct{ Estado string }
	err = l.call(ctx, "/interno/guardar", map[string]string{"usuario": user, "url": it.Link, "titulo": it.Title}, &out)
	return out.Estado == "ya", err
}

// saved son los enlaces que la persona tiene ya en Leer.
func (l *leerClient) saved(ctx context.Context, user string, links []string) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(ctx, savedWait)
	defer cancel()
	have := map[string]bool{}
	for some := range slices.Chunk(links, maxAsk) {
		var out struct{ Guardados []string }
		if err := l.call(ctx, "/interno/guardados", map[string]any{"usuario": user, "urls": some}, &out); err != nil {
			return have, err
		}
		for _, u := range out.Guardados {
			have[u] = true
		}
	}
	return have, nil
}
