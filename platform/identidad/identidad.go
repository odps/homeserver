// Package identidad es la identidad firmada que la pasarela manda a las apps, y la de
// las llamadas entre apps.
//
// La clave compartida (platform/proxykey) dice que una petición viene de la pasarela,
// pero no para qué app era ni desde cuándo, y va entera en cada petición. Aquí la
// pasarela firma con una clave que solo ella tiene (Firmante) quién es la persona, para
// qué app y hasta cuándo, y la app lo comprueba con la pública (Comprobador).
//
// Una cabecera es v1.<datos>.<firma>: los datos, en JSON, y las dos partes en base64url
// sin relleno. La firma se comprueba siempre antes de leer los datos.
package identidad

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	// Header lleva la identidad de quien pide, de la pasarela a una app.
	Header = "HS-Identity"
	// HeaderInterna dice qué app llama a cuál (interna.go).
	HeaderInterna = "HS-Interna"
)

const (
	version = "v1"
	// vida es lo que vale una firma: se hace al reenviar la petición, y la app la mira
	// al recibirla.
	vida = 60 * time.Second
	// margen es lo que se perdona por si el reloj del móvil se corrige entre medias.
	margen = 30 * time.Second
	// maxCabecera: una identidad ocupa unos 300 bytes. Lo que pase de aquí no es una.
	maxCabecera = 16 << 10
	// contexto va delante de lo que se firma: una firma hecha para otra cosa con la
	// misma clave no vale como identidad.
	contexto = "hs-identidad v1\x00"
)

var (
	// ErrMala: la cabecera no vale. No está bien escrita, no la ha firmado la pasarela,
	// es para otra app o no es de ahora.
	ErrMala = errors.New("la identidad no vale")
	// ErrSinClave: no se puede saber, porque la pasarela no da su clave pública.
	ErrSinClave = errors.New("no hay clave pública con la que comprobar la identidad")
)

// Quien es lo que va firmado.
type Quien struct {
	Aud  string `json:"aud"`           // la app para la que vale
	Sub  string `json:"sub,omitempty"` // id de la cuenta; vacío en un token de servicio
	Usr  string `json:"usr"`           // el dueño de los datos en las apps; token:<nombre>, de servicio
	Name string `json:"name,omitempty"`
	Role string `json:"role"`
	// AMR es cómo ha demostrado quién es (pwd, otp, rec, token), y AuthTime, cuándo fue
	// lo último; cero en un token.
	AMR      []string `json:"amr,omitempty"`
	AuthTime int64    `json:"auth_time,omitempty"`
	Via      string   `json:"via"` // web, token, dav, avisos
	Iat      int64    `json:"iat"`
	Exp      int64    `json:"exp"`
}

// b64 no admite dos formas de escribir lo mismo.
var b64 = base64.RawURLEncoding.Strict()

// junta escribe la cabecera.
func junta(datos, firma []byte) string {
	return version + "." + b64.EncodeToString(datos) + "." + b64.EncodeToString(firma)
}

// separa saca los datos y la firma, sin creerse nada de lo que digan.
func separa(cabecera string) (datos, firma []byte, ok bool) {
	if len(cabecera) > maxCabecera {
		return nil, nil, false
	}
	resto, ok := strings.CutPrefix(cabecera, version+".")
	if !ok {
		return nil, nil, false
	}
	d, f, ok := strings.Cut(resto, ".")
	// El decodificador se salta los saltos de línea: serían otra forma de escribir lo mismo.
	if !ok || strings.ContainsAny(resto, "\r\n") {
		return nil, nil, false
	}
	datos, err := b64.DecodeString(d)
	if err != nil {
		return nil, nil, false
	}
	firma, err = b64.DecodeString(f)
	return datos, firma, err == nil
}

// vigente dice si now cae dentro de lo que vale.
func vigente(iat, exp int64, now time.Time) bool {
	if iat <= 0 || exp < iat || exp-iat > int64(vida/time.Second) {
		return false
	}
	t, m := now.Unix(), int64(margen/time.Second)
	return t >= iat-m && t-m <= exp
}

// comprueba dice si la firma de los datos es de esa clave.
func comprueba(clave ed25519.PublicKey, datos, firma []byte) bool {
	return len(clave) == ed25519.PublicKeySize && len(firma) == ed25519.SignatureSize &&
		ed25519.Verify(clave, append([]byte(contexto), datos...), firma)
}

// lee saca la identidad de unos datos cuya firma ya es buena.
func lee(datos []byte, aud string, now time.Time) (Quien, error) {
	var q Quien
	if json.Unmarshal(datos, &q) != nil || q.Aud == "" || q.Aud != aud || !vigente(q.Iat, q.Exp, now) {
		return Quien{}, ErrMala
	}
	return q, nil
}
