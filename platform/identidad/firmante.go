package identidad

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// Firmante firma las identidades. Su clave se hace al arrancar la pasarela y no sale de
// su memoria: no hay fichero que robar ni que rotar, y al reiniciar las apps piden la
// pública otra vez (Comprobador).
type Firmante struct {
	privada ed25519.PrivateKey
	publica string // en base64, como la da Respuesta
}

func NuevoFirmante() (*Firmante, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Firmante{priv, base64.StdEncoding.EncodeToString(pub)}, nil
}

// Firma da la cabecera Header. Iat y Exp los pone ella.
func (f *Firmante) Firma(q Quien, now time.Time) string {
	q.Iat, q.Exp = now.Unix(), now.Add(vida).Unix()
	datos, _ := json.Marshal(q) // cadenas y números: no puede fallar
	return junta(datos, ed25519.Sign(f.privada, append([]byte(contexto), datos...)))
}

// respuesta es lo que contesta la pasarela a quien pide su clave pública.
type respuesta struct {
	Clave  string `json:"clave"`
	Prueba string `json:"prueba"`
}

// maxRespuesta: son unos 120 bytes.
const maxRespuesta = 1 << 10

var errPregunta = errors.New("la petición de la clave pública no se entiende")

// Respuesta da la clave pública a una app, con la prueba de que la da quien conoce la
// clave compartida: en Android, mientras la pasarela reinicia, otra app del móvil puede
// quedarse con su puerto y dar la suya. nonce es de la app y cambia cada vez, así que
// una respuesta guardada de antes no sirve.
func (f *Firmante) Respuesta(proxyKey, nonce string) ([]byte, error) {
	if b, err := hex.DecodeString(nonce); err != nil || len(b) != nonceBytes {
		return nil, errPregunta
	}
	if proxyKey == "" {
		return nil, ErrSinClave
	}
	return json.Marshal(respuesta{f.publica, prueba(proxyKey, nonce, f.publica)})
}

const nonceBytes = 16

func prueba(proxyKey, nonce, clave string) string {
	return base64.StdEncoding.EncodeToString(sello([]byte(proxyKey), "hs-clave-publica\x00"+nonce+"\x00"+clave))
}

func sello(clave []byte, texto string) []byte {
	m := hmac.New(sha256.New, clave)
	m.Write([]byte(texto))
	return m.Sum(nil)
}

// abre saca la clave pública de la respuesta a nonce, si la prueba es buena.
func (r respuesta) abre(proxyKey, nonce string) (ed25519.PublicKey, bool) {
	if proxyKey == "" || !hmac.Equal([]byte(r.Prueba), []byte(prueba(proxyKey, nonce, r.Clave))) {
		return nil, false
	}
	k, err := base64.StdEncoding.Strict().DecodeString(r.Clave)
	return k, err == nil && len(k) == ed25519.PublicKeySize
}
