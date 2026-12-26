package identidad

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"homeserver/platform/proxykey"
)

const (
	// Ruta es donde la pasarela da su clave pública, solo por 127.0.0.1.
	Ruta = "/_hs/identidad"

	plazoClave = 2 * time.Second
	// entreIntentos: quien mande firmas falsas no puede hacer que se pregunte sin parar.
	entreIntentos = time.Second
	// fallosSeguidos sin conseguir la clave, y ya no se espera por ella: la pasarela está
	// en otro puerto, o el suyo lo tiene otro. Se sigue probando, sin parar a nadie.
	fallosSeguidos = 3
)

// Comprobador comprueba las identidades que le llegan a una app. Es de una app, no del
// proceso.
//
// Pide la clave pública con la primera firma y otra vez cuando una no cuadra: o es falsa,
// o la pasarela ha reiniciado y firma con otra. Para distinguirlo, la firma espera a un
// intento que empiece después de ella, y solo entonces se da por mala. Así, reiniciar la
// pasarela no echa a nadie.
type Comprobador struct {
	url, proxyKey string
	http          *http.Client

	mu     sync.Mutex
	clave  ed25519.PublicKey // la última buena
	ultimo *intento
	inicio time.Time // de ultimo
	hechos int       // intentos que ya han empezado
	fallos int       // seguidos
}

// intento es una petición de la clave, para todas las firmas que esperan por ella.
type intento struct {
	num   int // el orden en que empieza
	fin   chan struct{}
	clave ed25519.PublicKey // cuando fin se cierra; nil, no se ha conseguido
}

// NuevoComprobador da el de una app; direccion es la de la pasarela, http://127.0.0.1:8100.
func NuevoComprobador(direccion, proxyKey string) *Comprobador {
	return &Comprobador{url: strings.TrimRight(direccion, "/") + Ruta, proxyKey: proxyKey, http: &http.Client{
		Timeout: plazoClave,
		// Sin proxy ni conexiones guardadas: se pregunta muy de vez en cuando, y la que
		// quedara abierta sería con la pasarela de antes.
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Comprueba da la identidad de la cabecera si es buena, para aud y de ahora. Si no,
// ErrMala, o ErrSinClave cuando no hay con qué saberlo; si quien pide se va antes, el
// error de ctx.
func (c *Comprobador) Comprueba(ctx context.Context, cabecera, aud string, now time.Time) (Quien, error) {
	datos, firma, ok := separa(cabecera)
	if !ok || len(firma) != ed25519.SignatureSize {
		return Quien{}, ErrMala // ninguna clave la haría buena: ni se pregunta
	}
	c.mu.Lock()
	clave, antes := c.clave, c.hechos
	c.mu.Unlock()
	if comprueba(clave, datos, firma) {
		return lee(datos, aud, now)
	}
	for {
		it, esperar := c.pide()
		if !esperar {
			return Quien{}, ErrSinClave
		}
		select {
		case <-it.fin:
		case <-ctx.Done():
			return Quien{}, ctx.Err()
		}
		if comprueba(it.clave, datos, firma) {
			return lee(datos, aud, now)
		}
		if it.num <= antes {
			continue // había empezado antes que esta firma: puede ser la clave de antes
		}
		if it.clave == nil {
			return Quien{}, ErrSinClave
		}
		return Quien{}, ErrMala
	}
}

// pide da el intento en marcha o uno nuevo. esperar es false si ya se sabe que la
// pasarela no contesta: el intento queda pedido para las siguientes.
func (c *Comprobador) pide() (it *intento, esperar bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	esperar = c.fallos < fallosSeguidos
	if c.ultimo != nil {
		select {
		case <-c.ultimo.fin:
		default:
			return c.ultimo, esperar
		}
	}
	it = &intento{num: c.hechos + 1, fin: make(chan struct{})}
	c.ultimo = it
	go c.intenta(it)
	return it, esperar
}

// intenta no va con el contexto de ninguna petición: la clave es para todas. Acaba sola:
// como mucho, entreIntentos y plazoClave.
func (c *Comprobador) intenta(it *intento) {
	var clave ed25519.PublicKey
	defer func() {
		recover() // un pánico aquí se llevaría a todas las apps del proceso: es no conseguirla
		c.mu.Lock()
		if it.clave = clave; clave != nil {
			c.clave, c.fallos = clave, 0
		} else {
			c.fallos++
		}
		c.mu.Unlock()
		close(it.fin)
	}()
	c.mu.Lock()
	espera := entreIntentos - time.Since(c.inicio)
	c.mu.Unlock()
	time.Sleep(espera)
	c.mu.Lock()
	c.hechos, c.inicio = it.num, time.Now()
	c.mu.Unlock()
	clave, _ = c.trae()
}

var errClave = errors.New("la pasarela no ha dado una clave pública que valga")

func (c *Comprobador) trae() (ed25519.PublicKey, error) {
	u, err := url.Parse(c.url)
	if err != nil || !proxykey.Loopback(u) {
		return nil, errClave
	}
	b := make([]byte, nonceBytes)
	rand.Read(b)
	nonce := hex.EncodeToString(b)
	resp, err := c.http.Get(c.url + "?n=" + nonce)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r respuesta
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, maxRespuesta)).Decode(&r) != nil {
		return nil, errClave
	}
	clave, ok := r.abre(c.proxyKey, nonce)
	if !ok {
		return nil, errClave
	}
	return clave, nil
}
