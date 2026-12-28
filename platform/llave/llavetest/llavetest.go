// Package llavetest es un autenticador de mentira para los tests: crea llaves de acceso
// de verdad (ES256 y RS256) y firma como lo haría un navegador. No va en ningún binario.
package llavetest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"slices"

	"homeserver/platform/llave"
)

// Las marcas de authenticatorData, para cambiar Llave.Marcas.
const (
	UP = 1 << 0
	UV = 1 << 2
	BE = 1 << 3
	BS = 1 << 4
	AT = 1 << 6
	ED = 1 << 7
)

// Llave es una llave de acceso con su parte privada. Los campos se pueden cambiar entre
// una ceremonia y otra para hacer lo que un autenticador bueno no haría.
type Llave struct {
	Sitio   llave.Sitio
	ID      []byte
	Usuario []byte // el user.id del alta; nil, no lo dice
	Privada crypto.Signer
	AAGUID  [16]byte
	Medios  []string
	Marcas  byte // UP y UV, y las que se añadan; AT la pone Alta
	// Cuenta es el contador. Cada Firma lo sube, salvo que sea 0: así son las
	// sincronizadas.
	Cuenta uint32
}

// NuevaES256 crea una llave de curva elíptica, que es lo que hacen casi todos.
func NuevaES256(s llave.Sitio, usuario string) *Llave {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return nueva(s, usuario, k, err)
}

// NuevaRS256 crea una llave RSA de 2048 bits, como las de Windows Hello.
func NuevaRS256(s llave.Sitio, usuario string) *Llave {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	return nueva(s, usuario, k, err)
}

func nueva(s llave.Sitio, usuario string, k crypto.Signer, err error) *Llave {
	if err != nil {
		panic(err)
	}
	l := &Llave{Sitio: s, ID: make([]byte, 32), Privada: k, Marcas: UP | UV, Medios: []string{"internal"}}
	rand.Read(l.ID)
	if usuario != "" {
		l.Usuario = []byte(usuario)
	}
	return l
}

// Alta contesta a navigator.credentials.create: el JSON que manda la página.
func (l *Llave) Alta(reto string) []byte {
	return JSON(l.RespuestaAlta(l.Cliente("webauthn.create", reto), l.DatosAlta()))
}

// Firma contesta a navigator.credentials.get: el JSON que manda la página.
func (l *Llave) Firma(reto string) []byte {
	if l.Cuenta != 0 {
		l.Cuenta++
	}
	return JSON(l.RespuestaFirma(l.Cliente("webauthn.get", reto), l.Datos()))
}

// Cliente es clientDataJSON, sin codificar.
func (l *Llave) Cliente(tipo, reto string) []byte {
	return JSON(map[string]any{"type": tipo, "challenge": reto, "origin": l.Sitio.Origen, "crossOrigin": false})
}

// Datos es authenticatorData al entrar, sin codificar.
func (l *Llave) Datos() []byte {
	rp := sha256.Sum256([]byte(l.Sitio.RP))
	return binary.BigEndian.AppendUint32(append(rp[:], l.Marcas), l.Cuenta)
}

// DatosAlta es authenticatorData al dar de alta, con la clave, sin codificar.
func (l *Llave) DatosAlta() []byte {
	b := l.Datos()
	b[sha256.Size] |= AT
	b = append(b, l.AAGUID[:]...)
	b = binary.BigEndian.AppendUint16(b, uint16(len(l.ID)))
	return slices.Concat(b, l.ID, l.COSE())
}

// COSE es la clave pública como la escribe un autenticador.
func (l *Llave) COSE() []byte {
	switch k := l.Privada.Public().(type) {
	case *ecdsa.PublicKey:
		p, err := k.Bytes() // 4, x, y
		if err != nil {
			panic(err)
		}
		return slices.Concat([]byte{0xa5, 1, 2, 3, 0x26, 0x20, 1, 0x21, 0x58, 32}, p[1:33], []byte{0x22, 0x58, 32}, p[33:])
	case *rsa.PublicKey:
		n := k.N.Bytes()
		b := binary.BigEndian.AppendUint16([]byte{0xa4, 1, 3, 3, 0x39, 1, 0, 0x20, 0x59}, uint16(len(n)))
		return slices.Concat(b, n, []byte{0x21, 0x43, 1, 0, 1})
	}
	panic("llavetest: clave que no se conoce")
}

// RespuestaAlta junta los campos del alta. Se pueden cambiar antes de pasarla por JSON.
func (l *Llave) RespuestaAlta(cliente, datos []byte) map[string]any {
	return map[string]any{
		"id": B64(l.ID), "clientDataJSON": B64(cliente), "authenticatorData": B64(datos), "transports": l.Medios,
	}
}

// RespuestaFirma firma esos datos tal como están y junta los campos.
func (l *Llave) RespuestaFirma(cliente, datos []byte) map[string]any {
	c := sha256.Sum256(cliente)
	h := sha256.Sum256(slices.Concat(datos, c[:]))
	firma, err := l.Privada.Sign(rand.Reader, h[:], crypto.SHA256)
	if err != nil {
		panic(err)
	}
	m := map[string]any{
		"id": B64(l.ID), "clientDataJSON": B64(cliente), "authenticatorData": B64(datos), "signature": B64(firma), "userHandle": nil,
	}
	if l.Usuario != nil {
		m["userHandle"] = B64(l.Usuario)
	}
	return m
}

// B64 es base64url sin relleno, como va todo.
func B64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// JSON escribe v.
func JSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
