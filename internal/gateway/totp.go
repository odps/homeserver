package gateway

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"rsc.io/qr"

	"homeserver/platform/statefile"
)

// TOTP según RFC 6238: HMAC-SHA1, pasos de 30 s, 6 dígitos. Se acepta un paso
// de margen a cada lado y nunca el mismo paso dos veces (anti-repetición).
const totpStep = 30

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func newTOTPSecret() string {
	b := make([]byte, 20)
	rand.Read(b)
	return b32.EncodeToString(b)
}

func totpCode(secret []byte, counter uint64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	m := hmac.New(sha1.New, secret)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1_000_000)
}

var errSecreto = errors.New("la clave del código de verificación no es válida")

// leeSecreto lee un secreto en base32.
func leeSecreto(s string) ([]byte, error) {
	b, err := b32.DecodeString(strings.ToUpper(strings.TrimSpace(s)))
	if err != nil || len(b) < 10 {
		return nil, errSecreto
	}
	return b, nil
}

func pasoDe(now time.Time) uint64 { return uint64(max(now.Unix(), 0) / totpStep) }

// compruebaTOTP dice de qué paso es el código, si vale ahora y es posterior a ultimo.
func compruebaTOTP(secret []byte, code string, ultimo uint64, now time.Time) (paso uint64, ok bool) {
	code = sinEspacios(code)
	if len(code) != 6 || len(secret) == 0 {
		return 0, false
	}
	ahora := pasoDe(now)
	for _, s := range []uint64{ahora - 1, ahora, ahora + 1} {
		if s > ultimo && subtle.ConstantTimeCompare([]byte(totpCode(secret, s)), []byte(code)) == 1 {
			return s, true
		}
	}
	return 0, false
}

func sinEspacios(s string) string { return strings.Join(strings.Fields(s), "") }

// otpauthURI es lo que lleva el QR; cuenta es lo que enseña la app de códigos.
func otpauthURI(secret, cuenta string) string {
	q := url.Values{"secret": {secret}, "issuer": {"homeserver"}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	return "otpauth://totp/homeserver:" + url.PathEscape(cuenta) + "?" + q.Encode()
}

// qrText dibuja el QR con medios bloques Unicode (dos filas por línea), con
// margen blanco para que los lectores lo detecten en terminales oscuras.
func qrText(text string) (string, error) {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	const quiet = 2
	black := func(x, y int) bool {
		if x < 0 || y < 0 || x >= c.Size || y >= c.Size {
			return false
		}
		return c.Black(x, y)
	}
	var b strings.Builder
	for y := -quiet; y < c.Size+quiet; y += 2 {
		for x := -quiet; x < c.Size+quiet; x++ {
			top, bottom := black(x, y), black(x, y+1)
			switch {
			case top && bottom:
				b.WriteString(" ")
			case top:
				b.WriteString("▄")
			case bottom:
				b.WriteString("▀")
			default:
				b.WriteString("█")
			}
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

// recoveryStore guarda los hashes de los códigos de recuperación de Administración (y de
// la cuenta que la abre), de un solo uso, por si se pierde el móvil con la app de códigos.
// Los de las demás cuentas están con ellas (cuentas.go).
type recoveryStore struct {
	path string
	mu   sync.Mutex
}

// nCodigos son los de recuperación que se hacen de una vez.
const nCodigos = 8

// nuevosCodigos hace n códigos de 80 bits, xxxx-xxxx-xxxx-xxxx, y sus hashes.
func nuevosCodigos(n int) (codes, hashes []string) {
	for range n {
		b := make([]byte, 10)
		rand.Read(b)
		c := formaRecuperacion(b32.EncodeToString(b))
		codes, hashes = append(codes, c), append(hashes, hashRecovery(c))
	}
	return codes, hashes
}

// formaRecuperacion pone un código como se escribió al crearlo, que es lo que se hashea:
// en minúsculas y en grupos de cuatro. Vacío: no puede ser uno. Los de antes tienen 8
// letras, y valen hasta que se hagan otros.
func formaRecuperacion(code string) string {
	code = strings.ToLower(strings.ReplaceAll(sinEspacios(code), "-", ""))
	if len(code) != 8 && len(code) != 16 || strings.Trim(code, "abcdefghijklmnopqrstuvwxyz234567") != "" {
		return ""
	}
	var g []string
	for i := 0; i < len(code); i += 4 {
		g = append(g, code[i:i+4])
	}
	return strings.Join(g, "-")
}

// quitaRecuperacion da los hashes sin el de ese código, si está.
func quitaRecuperacion(hashes []string, code string) ([]string, bool) {
	h := hashRecovery(formaRecuperacion(code))
	out, ok := make([]string, 0, len(hashes)), false
	for _, stored := range hashes {
		if !ok && subtle.ConstantTimeCompare([]byte(stored), []byte(h)) == 1 {
			ok = true
			continue
		}
		out = append(out, stored)
	}
	return out, ok
}

func (s *recoveryStore) generate(n int) ([]string, error) {
	codes, hashes := nuevosCodigos(n)
	s.mu.Lock()
	defer s.mu.Unlock()
	soltar, err := statefile.Lock(candado(s.path))
	if err != nil {
		return nil, err
	}
	defer soltar()
	return codes, s.save(hashes)
}

// use consume el código si es válido. Si no se puede apuntar que está gastado, no vale.
func (s *recoveryStore) use(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	soltar, err := statefile.Lock(candado(s.path))
	if err != nil {
		return false
	}
	defer soltar()
	hashes, err := s.load()
	if err != nil {
		return false
	}
	quedan, ok := quitaRecuperacion(hashes, code)
	return ok && s.save(quedan) == nil
}

func (s *recoveryStore) remaining() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, _ := s.load()
	return len(h)
}

func (s *recoveryStore) load() ([]string, error) {
	var h []string
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return h, json.Unmarshal(b, &h)
}

func (s *recoveryStore) save(h []string) error {
	b, _ := json.Marshal(h)
	return guardarFichero(s.path, b)
}

func hashRecovery(code string) string {
	code = strings.ToLower(strings.TrimSpace(code))
	sum := sha256.Sum256([]byte("recovery:" + code))
	return hex.EncodeToString(sum[:])
}
