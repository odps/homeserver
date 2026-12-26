// Package proxykey es la clave compartida entre la pasarela y las apps.
//
// Las apps solo escuchan en 127.0.0.1, pero en Android cualquier app con
// permiso de Internet puede conectarse a esos puertos y mandar un X-Auth-User
// inventado. La pasarela añade a cada petición que reenvía la cabecera Header
// con esta clave, y las apps solo creen la identidad si la clave coincide o si
// viene firmada (platform/identidad), que es lo que la sustituirá: entonces dejará
// de viajar, pero seguirá haciendo falta para saber que la clave de la firma la da
// la pasarela. La clave vive en ~/srv/env/proxy.key (0600): los ficheros de Termux son
// privados, así que solo los procesos del servidor pueden leerla. La crea el
// updater (Ensure) antes de escribir los scripts de arranque.
package proxykey

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

const (
	// Header lleva la clave en cada petición de la pasarela a una app (y
	// entre apps por 127.0.0.1).
	Header = "X-HS-Proxy-Key"
	// EnvFile es la variable con la ruta del fichero de la clave, que el
	// updater pone en el script de arranque de cada app de Go.
	EnvFile = "HS_PROXY_KEY_FILE"
	// File es el nombre del fichero, dentro de ~/srv/env.
	File = "proxy.key"
)

const keyBytes = 32

// Load lee la clave del fichero: 64 caracteres hexadecimales.
func Load(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(b))
	if !valid(key) {
		return "", fmt.Errorf("%s: %w", path, errInvalid)
	}
	return key, nil
}

var errInvalid = errors.New("la clave no es válida")

func valid(key string) bool {
	if len(key) != 2*keyBytes {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil
}

// Ensure crea la clave si falta (o si el fichero no tiene una válida) y deja
// el fichero en 0600. Una clave válida no se cambia nunca. Dice si la ha
// creado: entonces hay que reiniciar la pasarela y las apps.
func Ensure(path string) (created bool, err error) {
	_, err = Load(path)
	switch {
	case err == nil:
		if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o077 != 0 {
			if err := os.Chmod(path, 0o600); err != nil {
				return false, err
			}
		}
		return false, nil
	case errors.Is(err, os.ErrNotExist), errors.Is(err, errInvalid):
		// Se crea (o se rehace un fichero vacío o roto).
	default:
		return false, err // no se puede leer: mejor no tocarla
	}
	b := make([]byte, keyBytes)
	if _, err := rand.Read(b); err != nil {
		return false, err
	}
	tmp := path + ".tmp"
	os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, err
	}
	_, werr := f.WriteString(hex.EncodeToString(b) + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(tmp)
		return false, werr
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return false, err
	}
	return true, nil
}

// Equal compara la clave recibida con la esperada en tiempo constante. Sin
// clave esperada no coincide nunca.
func Equal(got, want string) bool {
	return want != "" && len(got) == len(want) && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// Loopback dice si la URL apunta a la propia máquina: la clave solo se manda
// ahí, nunca a otro host aunque una variable de entorno lo pida.
func Loopback(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
