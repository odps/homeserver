package agenda

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"

	sealpkg "homeserver/platform/seal"
)

// sealer cifra las credenciales del correo (contraseñas de aplicación y
// tokens de Outlook) con una clave que vive fuera de la base de datos, en la
// carpeta de datos de la app: un volcado de la base no las revela.
type sealer struct {
	aead cipher.AEAD
}

// loadSealer lee la clave de dir/clave-correo o la crea. Sin dir (tests), la
// clave solo dura lo que el proceso.
func loadSealer(dir string) (*sealer, error) {
	if dir == "" {
		key := make([]byte, 32)
		rand.Read(key)
		return newSealer(key)
	}
	path := filepath.Join(dir, "clave-correo")
	key, err := sealpkg.ReadKey(path)
	if errors.Is(err, os.ErrNotExist) {
		key, err = sealpkg.CreateKey(path)
	}
	if err != nil {
		return nil, err
	}
	return newSealer(key)
}

func newSealer(key []byte) (*sealer, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sealer{aead: aead}, nil
}

func (s *sealer) seal(plain string) []byte {
	nonce := make([]byte, s.aead.NonceSize())
	rand.Read(nonce)
	return s.aead.Seal(nonce, nonce, []byte(plain), nil)
}

func (s *sealer) open(b []byte) (string, error) {
	n := s.aead.NonceSize()
	if len(b) < n {
		return "", userErr("credencial dañada")
	}
	plain, err := s.aead.Open(nil, b[:n], b[n:], nil)
	if err != nil {
		return "", userErr("no se puede descifrar la credencial: vuelve a conectar la cuenta")
	}
	return string(plain), nil
}
