package webpush

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

const (
	// registro es lo que mide cifrado cualquier cuerpo, con su relleno.
	registro = 256
	// maxRegistro es el tamaño que se declara. La RFC 8291 pide que sea mayor que lo que
	// se manda, siempre en un solo registro.
	maxRegistro = 4096
)

// cifraNuevo cifra con una clave y una sal de un solo uso, rellenando hasta registro.
func cifraNuevo(r receptor, cuerpo []byte) ([]byte, error) {
	if len(cuerpo) > MaxCuerpo {
		return nil, errors.New("webpush: el cuerpo no cabe en un envío")
	}
	efimera, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	sal := make([]byte, 16)
	rand.Read(sal)
	return cifra(r, efimera, sal, cuerpo, MaxCuerpo-len(cuerpo))
}

// cifra es aes128gcm (RFC 8188) con las claves de Web Push (RFC 8291): la cabecera, con
// la sal y la clave pública de este envío, y un único registro.
func cifra(r receptor, efimera *ecdh.PrivateKey, sal, cuerpo []byte, relleno int) ([]byte, error) {
	comun, err := efimera.ECDH(r.clave)
	if err != nil {
		return nil, err
	}
	pub := efimera.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, comun, r.auth, "WebPush: info\x00"+string(r.clave.Bytes())+string(pub), 32)
	if err != nil {
		return nil, err
	}
	clave, err := hkdf.Key(sha256.New, ikm, sal, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, sal, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	bloque, err := aes.NewCipher(clave)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(bloque)
	if err != nil {
		return nil, err
	}
	claro := make([]byte, len(cuerpo)+1+relleno)
	copy(claro, cuerpo)
	claro[len(cuerpo)] = 2 // el delimitador del último registro; detrás, ceros

	out := append([]byte(nil), sal...)
	out = binary.BigEndian.AppendUint32(out, maxRegistro)
	out = append(out, byte(len(pub)))
	out = append(out, pub...)
	return gcm.Seal(out, nonce, claro, nil), nil
}
