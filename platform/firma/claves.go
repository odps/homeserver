package firma

import (
	"crypto/ed25519"
	"encoding/base64"
)

// Claves públicas de quien aprueba los despliegues. Las crea «release claves» en
// el PC, que dice qué copiar aquí; las privadas no salen de él. Van en base64 (32
// bytes). No son secretas.
//
// Hay dos huecos para poder cambiar de clave sin quedarse fuera: el móvil acepta
// la actual y la siguiente, así que si se pierde la primera se firma con la
// segunda (docs/despliegue.md).
//
// Con los dos vacíos no se exige firma: es la transición, hasta que la persona
// cree sus claves. En cuanto haya algo escrito en uno, una release sin firma no se
// instala.
const (
	claveActual    = "pvpkaYdaP175NZ/NuVhFJ79hkybGc0O8VaZoKYhD6c8="
	claveSiguiente = "Usl+wFR3Oykb7uFntu90fICUC30ImZNLe/+qfR6G21E="
)

// PublicKey es una de las claves con las que se admite una firma.
type PublicKey struct {
	Name string // «actual» o «siguiente»
	Key  ed25519.PublicKey
}

// PublicKeys son las claves de este binario. Vacía, todavía no se exige firma.
func PublicKeys() []PublicKey { return ParseKeys(claveActual, claveSiguiente) }

// ParseKeys lee las dos claves tal como se escriben en este fichero.
func ParseKeys(actual, siguiente string) []PublicKey {
	var keys []PublicKey
	for _, k := range []struct{ name, text string }{{"actual", actual}, {"siguiente", siguiente}} {
		if k.text == "" {
			continue
		}
		b, err := base64.StdEncoding.Strict().DecodeString(k.text)
		if err != nil || len(b) != ed25519.PublicKeySize {
			// Mal copiada: ocupa su sitio, para que se siga exigiendo firma, pero
			// no da ninguna por buena (Verify la salta).
			b = nil
		}
		keys = append(keys, PublicKey{Name: k.name, Key: b})
	}
	return keys
}

// Encode es como se escribe una clave pública en este fichero.
func (k PublicKey) Encode() string { return base64.StdEncoding.EncodeToString(k.Key) }
