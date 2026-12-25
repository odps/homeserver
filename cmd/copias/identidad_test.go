package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"io"
	"path/filepath"
	"testing"

	"filippo.io/age"
	"golang.org/x/crypto/ssh"
)

// Cifrado con filippo.io/age/agessh v1.2.1 para una clave SSH hecha solo para
// esto; de ella se guarda la semilla.
const (
	semillaSSH = "01106671e85e5fa505d3f3e16318b76e02b882e9f0fc504cd5decef31b076379"
	cifradoSSH = "YWdlLWVuY3J5cHRpb24ub3JnL3YxCi0+IHNzaC1lZDI1NTE5IFdqY1p5QSB5SVBQU1JQbklFcGtXS09Dd0huRnFnM3pSUjFaR2ZiQ2cwVWRNV2Y5bVJvCnZoQWhSQmc3d1BoMmRKMVJzQk1OQk1pYXBJbUF6aiswcldPUjFwdTl5cGcKLS0tIDRhbmlzejdBOUxWZ0x5bE4vQVNEb0FESlNzcldBaXBzRUJoYmhLWjBuNm8KeIvKed41hVwUYFkSLlphwsKUmGqCGDH8og5FYB3JIJI0WffnhcJyRvTVcBwAwbw2CXlq/hTXyYTC"
)

func pemSSH(t *testing.T, k any, frase string) []byte {
	t.Helper()
	var b *pem.Block
	var err error
	if frase == "" {
		b, err = ssh.MarshalPrivateKey(k, "")
	} else {
		b, err = ssh.MarshalPrivateKeyWithPassphrase(k, "", []byte(frase))
	}
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(b)
}

func TestIdentidadSSH(t *testing.T) {
	dir := t.TempDir()
	semilla, _ := hex.DecodeString(semillaSSH)
	k := ed25519.NewKeyFromSeed(semilla)
	cifrado, _ := base64.StdEncoding.DecodeString(cifradoSSH)
	probar := func(ruta string, frase pedirFrase) error {
		ids, err := leerIdentidades(ruta, frase)
		if err != nil {
			return err
		}
		r, err := age.Decrypt(bytes.NewReader(cifrado), ids...)
		if err != nil {
			return err
		}
		if b, err := io.ReadAll(r); err != nil || string(b) != "cifrado con age de verdad" {
			t.Fatalf("%q %v", b, err)
		}
		return nil
	}
	if err := probar(guardar(t, filepath.Join(dir, "id"), pemSSH(t, k, "")), sinFrase); err != nil {
		t.Fatal(err)
	}
	conFrase := guardar(t, filepath.Join(dir, "id-frase"), pemSSH(t, k, "una frase"))
	if err := probar(conFrase, func(string) (string, error) { return "una frase", nil }); err != nil {
		t.Fatal(err)
	}
	quiereError(t, probar(conFrase, func(string) (string, error) { return "otra", nil }), "no es esa")

	_, otra, _ := ed25519.GenerateKey(nil)
	quiereError(t, probar(guardar(t, filepath.Join(dir, "otra"), pemSSH(t, otra, "")), sinFrase), "did not match any of the recipients")
	r, _ := rsa.GenerateKey(rand.Reader, 2048)
	quiereError(t, probar(guardar(t, filepath.Join(dir, "rsa"), pemSSH(t, r, "")), sinFrase), "solo valen las ed25519")
}

// La que crea «release claves»: el fichero de age, cifrado con una frase de paso.
func TestIdentidadConFrase(t *testing.T) {
	dir := t.TempDir()
	id, _ := age.GenerateHybridIdentity()
	//lint:ignore SA1019 la de antes, que «release claves -rotar-copias» deja detrás de la nueva
	vieja, _ := age.GenerateX25519Identity()
	p, _ := age.NewScryptRecipient("una frase de paso")
	p.SetWorkFactor(10)
	clave := guardar(t, filepath.Join(dir, "copias.age"), cifrar(t, p, []byte("# clave\n"+id.String()+"\n\n# de antes\n"+vieja.String()+"\n")))
	ids, err := leerIdentidades(clave, func(string) (string, error) { return "una frase de paso", nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []age.Recipient{id.Recipient(), vieja.Recipient()} {
		if _, err := age.Decrypt(bytes.NewReader(cifrar(t, r, []byte("x"))), ids...); err != nil {
			t.Fatal(err)
		}
	}
	_, err = leerIdentidades(clave, func(string) (string, error) { return "otra", nil })
	quiereError(t, err, "no es esa")

	// Un fichero que no es una clave: el error no enseña lo que lleva.
	_, err = leerIdentidades(guardar(t, filepath.Join(dir, "x"), []byte("mi secreto\n")), sinFrase)
	quiereError(t, err, "no es válida")
	if bytes.Contains([]byte(err.Error()), []byte("secreto")) {
		t.Fatal("el error enseña el contenido")
	}
}
