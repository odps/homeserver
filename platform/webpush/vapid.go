package webpush

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"time"

	"homeserver/platform/statefile"
)

const (
	ficheroClave = "vapid.key"
	// caducidad es lo que vale una firma: la RFC 8292 no admite más de un día.
	caducidad = 12 * time.Hour
	// contacto es obligatorio, pero lo ve el servicio de push: no es de nadie.
	contacto = "mailto:avisos@example.com"
)

// leeClave lee la clave de este servidor, o la crea si no hay fichero.
func leeClave(dir string) (*ecdsa.PrivateKey, error) {
	path := filepath.Join(dir, ficheroClave)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		b, err = creaClave(path)
	}
	if err != nil {
		return nil, err
	}
	danada := errors.New("la clave de los avisos (" + path + ") está dañada: restáurala de una copia")
	p, _ := pem.Decode(b)
	if p == nil {
		return nil, danada
	}
	k, err := x509.ParsePKCS8PrivateKey(p.Bytes)
	if err != nil {
		return nil, danada
	}
	priv, ok := k.(*ecdsa.PrivateKey)
	if !ok || priv.Curve != elliptic.P256() {
		return nil, danada
	}
	// x509 calcula la pública y no mira la que hay escrita: con un byte cambiado en la
	// privada saldría otra clave sin error. Al escribirla otra vez no coincidiría.
	if otra, err := codifica(priv); err != nil || !bytes.Equal(otra, b) {
		return nil, danada
	}
	return priv, nil
}

func creaClave(path string) ([]byte, error) {
	soltar, err := statefile.Lock(path + ".lock")
	if err != nil {
		return nil, err
	}
	defer soltar()
	if b, err := os.ReadFile(path); !errors.Is(err, os.ErrNotExist) {
		return b, err // la acaba de crear otro
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	b, err := codifica(k)
	if err != nil {
		return nil, err
	}
	return b, statefile.Write(path, b)
}

func codifica(k *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// firma hace el JWT (ES256) que dice a ese servicio que el envío es de este servidor.
func (e *Emisor) firma(origen string, ahora time.Time) (string, error) {
	datos, err := json.Marshal(map[string]any{"aud": origen, "exp": ahora.Add(caducidad).Unix(), "sub": contacto})
	if err != nil {
		return "", err
	}
	s := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(datos)
	h := sha256.Sum256([]byte(s))
	r, ese, err := ecdsa.Sign(rand.Reader, e.clave, h[:])
	if err != nil {
		return "", err
	}
	// JWT quiere los dos números seguidos, de 32 bytes cada uno, y no ASN.1.
	var f [64]byte
	r.FillBytes(f[:32])
	ese.FillBytes(f[32:])
	return s + "." + b64.EncodeToString(f[:]), nil
}
