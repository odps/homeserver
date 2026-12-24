package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"filippo.io/age"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/hkdf"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

// pedirFrase pregunta una frase de paso.
type pedirFrase func(pregunta string) (string, error)

func fraseTerminal(pregunta string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("la frase de paso solo se puede escribir a mano: abre PowerShell o Terminal de Windows y repite la orden ahí")
	}
	fmt.Fprint(os.Stderr, pregunta)
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	return string(b), err
}

// clavePorDefecto es la que crea «release claves» (cmd/release).
func clavePorDefecto() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(home, ".homeserver", "copias.age")
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("no hay clave en %s (la crea «release claves»): di cuál es con -clave", p)
	}
	return p, nil
}

// leerIdentidades abre un fichero de clave privada: de age, de age cifrado con
// una frase de paso o de SSH (ed25519).
func leerIdentidades(ruta string, frase pedirFrase) ([]age.Identity, error) {
	b, err := os.ReadFile(ruta)
	if err != nil {
		return nil, err
	}
	switch {
	case bytes.HasPrefix(b, []byte("age-encryption.org/v1")):
		p, err := frase("Frase de paso de " + filepath.Base(ruta) + ": ")
		if err != nil {
			return nil, err
		}
		id, err := age.NewScryptIdentity(p)
		if err != nil {
			return nil, err
		}
		r, err := age.Decrypt(bytes.NewReader(b), id)
		if err != nil {
			return nil, errors.New("la frase de paso no es esa")
		}
		if b, err = io.ReadAll(io.LimitReader(r, 1<<20)); err != nil {
			return nil, err
		}
	case bytes.HasPrefix(bytes.TrimSpace(b), []byte("-----BEGIN ")):
		return identidadSSH(b, ruta, frase)
	}
	ids, err := age.ParseIdentities(bytes.NewReader(b))
	if err != nil {
		// Sin el detalle: puede llevar un trozo de la línea que no entiende.
		return nil, errors.New("la clave no es válida: no es una clave de age (AGE-SECRET-KEY-1…) ni una clave SSH")
	}
	return ids, nil
}

func identidadSSH(pem []byte, ruta string, frase pedirFrase) ([]age.Identity, error) {
	k, err := ssh.ParseRawPrivateKey(pem)
	var falta *ssh.PassphraseMissingError
	if errors.As(err, &falta) {
		p, ferr := frase("Frase de paso de " + filepath.Base(ruta) + ": ")
		if ferr != nil {
			return nil, ferr
		}
		if k, err = ssh.ParseRawPrivateKeyWithPassphrase(pem, []byte(p)); err != nil {
			return nil, errors.New("la frase de paso no es esa")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("clave SSH: %w", err)
	}
	var priv ed25519.PrivateKey
	switch k := k.(type) {
	case *ed25519.PrivateKey:
		priv = *k
	case ed25519.PrivateKey:
		priv = k
	default:
		return nil, errors.New("clave SSH: solo valen las ed25519")
	}
	id, err := newSSHIdentity(priv)
	return []age.Identity{id}, err
}

// sshIdentity abre lo que age cifró para una clave pública SSH ed25519
// (destinatario «ssh-ed25519»). Es lo mismo que hace filippo.io/age/agessh, que no
// se usa porque arrastra otra dependencia (filippo.io/edwards25519) solo para
// cifrar, que aquí no hace falta. Un test lo compara con una copia cifrada con
// age de verdad.
type sshIdentity struct {
	secret, public []byte // la clave, pasada a curve25519
	wire           []byte // la clave pública en el formato de SSH
	tag            string
}

const sshLabel = "age-encryption.org/v1/ssh-ed25519"

func newSSHIdentity(key ed25519.PrivateKey) (*sshIdentity, error) {
	pub, err := ssh.NewPublicKey(key.Public())
	if err != nil {
		return nil, err
	}
	h := sha512.Sum512(key.Seed())
	i := &sshIdentity{secret: h[:curve25519.ScalarSize], wire: pub.Marshal()}
	if i.public, err = curve25519.X25519(i.secret, curve25519.Basepoint); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(i.wire)
	i.tag = base64.RawStdEncoding.EncodeToString(sum[:4])
	return i, nil
}

func (i *sshIdentity) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	for _, s := range stanzas {
		if s.Type != "ssh-ed25519" || len(s.Args) != 2 || s.Args[0] != i.tag {
			continue
		}
		return i.unwrap(s)
	}
	return nil, age.ErrIncorrectIdentity
}

func (i *sshIdentity) unwrap(s *age.Stanza) ([]byte, error) {
	ephemeral, err := base64.RawStdEncoding.Strict().DecodeString(s.Args[1])
	if err != nil || len(ephemeral) != curve25519.PointSize {
		return nil, errors.New("cabecera de la copia dañada")
	}
	shared, err := curve25519.X25519(i.secret, ephemeral)
	if err != nil {
		return nil, err
	}
	tweak := make([]byte, curve25519.ScalarSize)
	if _, err := io.ReadFull(hkdf.New(sha256.New, nil, i.wire, []byte(sshLabel)), tweak); err != nil {
		return nil, err
	}
	if shared, err = curve25519.X25519(tweak, shared); err != nil {
		return nil, err
	}
	salt := append(append([]byte{}, ephemeral...), i.public...)
	key := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(hkdf.New(sha256.New, shared, salt, []byte(sshLabel)), key); err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, err
	}
	fileKey, err := aead.Open(nil, make([]byte, chacha20poly1305.NonceSize), s.Body, nil)
	if err != nil {
		return nil, errors.New("la cabecera de la copia no se abre con esta clave SSH")
	}
	return fileKey, nil
}
