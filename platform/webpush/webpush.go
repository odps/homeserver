// Package webpush manda notificaciones a un navegador que las ha pedido: el cuerpo
// cifrado para él (RFC 8188 y 8291) y firmado con la clave de este servidor (VAPID,
// RFC 8292).
//
// Pasa por el servicio del fabricante del navegador, que no puede leer el cuerpo pero
// ve su tamaño: todos miden lo mismo. La dirección la trae el navegador y la petición
// la hace el servidor, así que solo vale la de los servicios conocidos. Es un secreto
// (quien la tenga puede molestar a ese navegador): ningún error de este paquete la lleva.
package webpush

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/platform/netguard"
)

// MaxCuerpo es lo que cabe en un envío: lo que queda en registro sin el delimitador ni
// la marca de AES-GCM.
const MaxCuerpo = registro - 1 - 16

const (
	plazo       = 10 * time.Second
	maxEndpoint = 2 << 10
	maxTTL      = 28 * 24 * time.Hour // lo que guarda Google; más, lo rechaza
	maxEspera   = 24 * time.Hour
)

var (
	// ErrBaja es que el navegador ya no quiere avisos o ya no existe: esa suscripción
	// no volverá a valer.
	ErrBaja = errors.New("webpush: la suscripción ya no existe")
	// ErrDestino es lo que devuelve Valida, con el motivo.
	ErrDestino = errors.New("webpush: el destino no vale")
)

// ErrEspera es un fallo del servicio o de la red: se puede volver a intentar.
type ErrEspera struct {
	Hasta  time.Duration // lo que pide esperar el servicio, desde ahora; 0, no lo dice
	motivo error
}

func (e *ErrEspera) Error() string {
	s := "webpush: ahora no se puede mandar: " + e.motivoSeguro().Error()
	if e.Hasta > 0 {
		s += " (pide esperar " + e.Hasta.String() + ")"
	}
	return s
}

func (e *ErrEspera) Unwrap() error { return e.motivo }

// motivoSeguro: otro paquete puede hacer un ErrEspera sin motivo (sus tests).
func (e *ErrEspera) motivoSeguro() error {
	if e.motivo == nil {
		return errors.New("el servicio no está disponible")
	}
	return e.motivo
}

// Destino es la suscripción de un navegador, con los nombres de PushSubscription.
type Destino struct {
	Endpoint string `json:"endpoint"`
	P256dh   string `json:"p256dh"`
	Auth     string `json:"auth"`
}

// String y GoString: un Destino que acabe en un log o en un error no dice nada.
func (Destino) String() string   { return "webpush.Destino{…}" }
func (Destino) GoString() string { return "webpush.Destino{…}" }

// Opciones de un envío.
type Opciones struct {
	TTL      time.Duration // lo que lo guarda el servicio si el navegador no está; 0, nada
	Urgencia string        // very-low, low, normal o high; vacía, normal
}

// Emisor manda con la clave de este servidor. Se puede usar desde varias goroutines.
type Emisor struct {
	clave   *ecdsa.PrivateKey
	publica string
	cliente *http.Client
}

// Abre usa la clave de dir/vapid.key, y la crea si no hay fichero. Si está dañado, da
// un error: con otra clave, todas las suscripciones dejarían de recibir sin avisar.
func Abre(dir string) (*Emisor, error) {
	k, err := leeClave(dir)
	if err != nil {
		return nil, err
	}
	pub, err := k.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	c := netguard.Client(netguard.Options{
		Hosts:   []string{"fcm.googleapis.com", "updates.push.services.mozilla.com", ".notify.windows.com", ".push.apple.com"},
		Timeout: plazo,
	})
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Emisor{clave: k, publica: b64.EncodeToString(pub), cliente: c}, nil
}

// Clave es la pública, como la quiere applicationServerKey: en base64url sin relleno.
func (e *Emisor) Clave() string { return e.publica }

// SoloTests hace que las peticiones vayan a rt y no a internet; el plazo y no seguir
// redirecciones se mantienen. Un test vigila que solo lo usen los tests.
func (e *Emisor) SoloTests(rt http.RoundTripper) { e.cliente.Transport = rt }

var b64 = base64.RawURLEncoding

// Valida dice si se puede mandar a ese destino, sin conectarse. Sus errores son
// ErrDestino y no llevan nada de él.
func Valida(d Destino) error {
	_, _, err := lee(d)
	return err
}

// receptor son las claves de un navegador.
type receptor struct {
	clave *ecdh.PublicKey
	auth  []byte
}

// lee comprueba el destino y devuelve su origen (el aud del JWT) y sus claves.
func lee(d Destino) (origen string, r receptor, err error) {
	mal := func(motivo string) (string, receptor, error) {
		return "", receptor{}, fmt.Errorf("%w: %s", ErrDestino, motivo)
	}
	if len(d.Endpoint) > maxEndpoint {
		return mal("la dirección es demasiado larga")
	}
	if strings.ContainsFunc(d.Endpoint, func(c rune) bool { return c <= ' ' || c > '~' }) {
		return mal("la dirección no está bien escrita")
	}
	u, perr := url.Parse(d.Endpoint)
	switch { // el error de url.Parse lleva la dirección
	case perr != nil || u.Opaque != "":
		return mal("la dirección no está bien escrita")
	case u.Scheme != "https":
		return mal("la dirección no es https://")
	case u.User != nil:
		return mal("la dirección lleva usuario")
	case strings.Contains(d.Endpoint, "#"):
		return mal("la dirección lleva fragmento")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Host), ":443")
	if strings.Contains(host, ":") {
		return mal("la dirección no va por el puerto 443")
	}
	if !servicio(host) {
		return mal("no es un servicio de notificaciones conocido")
	}
	pub, ok := decodifica(d.P256dh, 65)
	if !ok {
		return mal("la clave p256dh no tiene su forma")
	}
	if r.clave, err = ecdh.P256().NewPublicKey(pub); err != nil {
		return mal("la clave p256dh no es de P-256")
	}
	if r.auth, ok = decodifica(d.Auth, 16); !ok {
		return mal("auth no son 16 bytes")
	}
	return "https://" + host, r, nil
}

// servicio dice si el host es de los que usan los navegadores. Los de Microsoft y Apple
// reparten por subdominios.
func servicio(host string) bool {
	if host == "fcm.googleapis.com" || host == "updates.push.services.mozilla.com" {
		return true
	}
	for _, dominio := range []string{".notify.windows.com", ".push.apple.com"} {
		if sub, ok := strings.CutSuffix(host, dominio); ok {
			return !slices.ContainsFunc(strings.Split(sub, "."), func(s string) bool {
				return s == "" || strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789-") != ""
			})
		}
	}
	return false
}

// decodifica lee n bytes justos en base64url, con o sin relleno. La longitud se mira
// antes: base64 se salta los saltos de línea.
func decodifica(s string, n int) ([]byte, bool) {
	s = strings.TrimRight(s, "=")
	if len(s) != b64.EncodedLen(n) {
		return nil, false
	}
	b, err := b64.DecodeString(s)
	return b, err == nil && len(b) == n
}

// Manda cifra el cuerpo para ese destino y lo entrega a su servicio. Tarda como mucho
// diez segundos. Da ErrBaja si hay que olvidar la suscripción, *ErrEspera si se puede
// reintentar y ErrDestino si no pasa Valida; lo demás es un rechazo del servicio, que
// lleva su código.
func (e *Emisor) Manda(ctx context.Context, d Destino, cuerpo []byte, o Opciones) error {
	origen, r, err := lee(d)
	if err != nil {
		return err
	}
	if o.Urgencia == "" {
		o.Urgencia = "normal"
	}
	if !slices.Contains([]string{"very-low", "low", "normal", "high"}, o.Urgencia) {
		return errors.New("webpush: esa urgencia no existe")
	}
	sobre, err := cifraNuevo(r, cuerpo)
	if err != nil {
		return err
	}
	jwt, err := e.firma(origen, time.Now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.Endpoint, bytes.NewReader(sobre))
	if err != nil {
		return ErrDestino // el de net/http lleva la dirección
	}
	req.Header.Set("Authorization", "vapid t="+jwt+", k="+e.publica)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(min(max(o.TTL, 0), maxTTL)/time.Second)))
	req.Header.Set("Urgency", o.Urgencia)

	resp, err := e.cliente.Do(req)
	if err != nil {
		motivo := netguard.Reason(err) // sin la dirección, que sí va en err
		if errors.Is(motivo, context.Canceled) {
			return motivo // lo ha dejado quien llama: no es del servicio
		}
		return &ErrEspera{motivo: motivo}
	}
	// El cuerpo no se lee: basta el código, y podría repetir la dirección o no acabar.
	resp.Body.Close()

	switch c := resp.StatusCode; {
	case c >= 200 && c < 300:
		return nil
	case c == http.StatusNotFound || c == http.StatusGone:
		return ErrBaja
	case c == http.StatusTooManyRequests || c == http.StatusRequestTimeout || c >= 500:
		return &ErrEspera{Hasta: espera(resp.Header.Get("Retry-After"), time.Now()), motivo: rechazo(c)}
	default:
		return rechazo(c)
	}
}

func rechazo(codigo int) error {
	return fmt.Errorf("webpush: el servicio ha contestado %d", codigo)
}

// espera lee Retry-After, en segundos o como fecha. Lo raro cuenta como no decir nada.
func espera(s string, ahora time.Time) time.Duration {
	if n, err := strconv.ParseUint(s, 10, 32); err == nil {
		return min(time.Duration(n)*time.Second, maxEspera)
	}
	if t, err := http.ParseTime(s); err == nil {
		return min(max(t.Sub(ahora), 0), maxEspera)
	}
	return 0
}
