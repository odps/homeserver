package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"homeserver/platform/seal"
	"homeserver/platform/statefile"
)

// El segundo factor de cada cuenta, que en pantalla es siempre «código de verificación».
//
// El de la cuenta vinculada, la que abre Administración, es el que ya tenía el panel:
// GATEWAY_TOTP_SECRET, en env/gateway.env. No se copia a otro sitio porque la versión 2c
// lo lee de ahí: con una sola fuente, volver a ella y otra vez aquí no puede dejar dos
// secretos distintos. El de las demás va cifrado con su cuenta (cuentas.go).

// codigoReciente es lo que vale haber dado el código para lo delicado: Administración,
// cambiar la contraseña o el código. Cuenta desde que se da; usarlo no lo alarga.
const codigoReciente = 10 * time.Minute

const claveTOTP = "GATEWAY_TOTP_SECRET"

// factor es el código de verificación de una cuenta.
type factor struct {
	id      string // vacío: no tiene
	secreto []byte // solo el del panel; el de las demás se abre al usarlo (secretoDe)
}

// idFactor es el id del secreto del panel. Sale de él: así se nota que ha cambiado lo
// haya cambiado quien lo haya cambiado, también la consola de la versión 2c.
func idFactor(secreto []byte) string {
	sum := sha256.Sum256([]byte("factor\x00" + b32.EncodeToString(secreto)))
	return hex.EncodeToString(sum[:4])
}

// factorPanel es el secreto de gateway.env. Se mira en cada uso: «gateway totp» vale
// desde la petición siguiente.
type factorPanel struct {
	path string

	mu   sync.Mutex
	f    factor
	mod  time.Time
	size int64
}

// nuevoFactorPanel empieza con el de la variable de entorno, que es lo que hay cuando el
// fichero no se puede leer.
func nuevoFactorPanel(path, secreto string) *factorPanel {
	p := &factorPanel{path: path}
	if s, err := leeSecreto(secreto); err == nil {
		p.f = factor{idFactor(s), s}
	}
	return p
}

// actual da el factor de ahora; con id vacío, ninguno. Si el fichero no se puede leer, no
// tiene la línea o no se entiende, vale el último conocido: nunca «sin código».
func (p *factorPanel) actual() factor {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, err := os.Stat(p.path)
	if err != nil || st.ModTime().Equal(p.mod) && st.Size() == p.size {
		return p.f
	}
	b, err := os.ReadFile(p.path)
	if err != nil {
		return p.f
	}
	if s, err := leeSecreto(valorEnv(b, claveTOTP)); err == nil {
		p.f = factor{idFactor(s), s}
	}
	// El secreto nuevo mide lo mismo que el de antes, y dos escrituras seguidas pueden
	// tener la misma fecha (leido.go).
	if time.Since(st.ModTime()) > recienEscrito {
		p.mod, p.size = st.ModTime(), st.Size()
	}
	return p.f
}

// valorEnv es el valor de key en un fichero .env, con o sin comillas. El último, que es
// el que ve sh.
func valorEnv(b []byte, key string) (v string) {
	for line := range bytes.Lines(b) {
		s := strings.TrimSpace(string(line))
		if val, ok := strings.CutPrefix(strings.TrimPrefix(s, "export "), key+"="); ok {
			v = strings.Trim(val, `'"`)
		}
	}
	return v
}

// ---- El último paso usado ----

// gasta comprueba un código de la app de códigos y lo da por usado. clave es la entrada
// de la cuenta en el fichero, o clavePanel. Si no se puede guardar, vale en memoria
// (con el disco lleno hay que poder entrar a hacer sitio) y lo guarda el repaso.
func (s *cuentaStore) gasta(clave string, f factor, code string, now time.Time) bool {
	s.pasoMu.Lock()
	ultimo := s.ultimoPaso(clave, f.id, now)
	paso, ok := compruebaTOTP(f.secreto, code, ultimo, now)
	if ok {
		s.pasos[f.id] = pasoUsado{clave, paso}
	}
	s.pasoMu.Unlock()
	if !ok {
		return false
	}
	s.guardaPasos()
	return true
}

// pasoUsado es el último paso de un factor en esta ejecución, y de quién es.
type pasoUsado struct {
	clave string
	paso  uint64
}

// ultimoPaso es el último usado de ese factor. El de otro secreto no cuenta: con el reloj
// mal puesto, uno futuro impediría estrenar el secreto con el que se quiere arreglar. Con
// pasoMu tomado.
func (s *cuentaStore) ultimoPaso(clave, id string, now time.Time) uint64 {
	u, conocido := s.pasos[id]
	m, err := s.lee()
	if err != nil && !conocido {
		// No se sabe cuál fue: ninguno de los que ya se han podido usar.
		u = pasoUsado{clave, pasoDe(now)}
		s.pasos[id] = u
	}
	if c := m[clave]; err == nil && c.StepOf == id {
		return max(u.paso, c.LastStep)
	}
	return u.paso
}

// estrena es para un factor nuevo: el código con el que se ha comprobado ya está usado.
func (s *cuentaStore) estrena(clave, id string, paso uint64) {
	s.pasoMu.Lock()
	defer s.pasoMu.Unlock()
	s.pasos[id] = pasoUsado{clave, paso}
}

// guardaPasos lleva al fichero los que aún no están.
func (s *cuentaStore) guardaPasos() error {
	m, err := s.lee()
	if err != nil {
		return err
	}
	s.pasoMu.Lock()
	faltan := map[string]pasoUsado{}
	for id, u := range s.pasos {
		if c, ok := m[u.clave]; ok && s.esSuyo(u.clave, c, id) && (c.StepOf != id || c.LastStep < u.paso) {
			faltan[id] = u
		}
	}
	s.pasoMu.Unlock()
	if len(faltan) == 0 {
		return nil
	}
	return s.cambia(func(m map[string]cuenta) error {
		for id, u := range faltan {
			c, ok := m[u.clave]
			if ok && s.esSuyo(u.clave, c, id) && (c.StepOf != id || c.LastStep < u.paso) {
				c.LastStep, c.StepOf = u.paso, id
				m[u.clave] = c
			}
		}
		return nil
	})
}

// esSuyo dice si ese factor es el que tiene ahora la cuenta: el paso de uno que ya se ha
// cambiado no se guarda encima del nuevo.
func (s *cuentaStore) esSuyo(clave string, c cuenta, id string) bool {
	if clave == clavePanel {
		return s.panel.actual().id == id
	}
	return c.Factor != nil && c.Factor.ID == id
}

// ---- Comprobar un código ----

// codigoDe es de quién es el código que se pide: la entrada de la cuenta, o clavePanel si
// su factor es el del panel, y el factor.
type codigoDe struct {
	clave string
	factor
}

// prueba comprueba un código de la app o de recuperación y lo gasta. how es amrOTP o
// amrRec; vacío, no vale.
func (g *gateway) prueba(c codigoDe, code string, now time.Time) (how string) {
	if c.id == "" {
		return ""
	}
	if formaRecuperacion(code) == "" {
		if g.cuentas.gasta(c.clave, g.conSecreto(c), code, now) {
			return amrOTP
		}
		return ""
	}
	if c.clave == clavePanel {
		if g.recovery.use(code) {
			return amrRec
		}
		return ""
	}
	err := g.cuentas.cambia(func(m map[string]cuenta) error {
		e := m[c.clave]
		quedan, ok := quitaRecuperacion(e.Recovery, code)
		if !ok {
			return errCodigo
		}
		e.Recovery = quedan
		m[c.clave] = e
		return nil
	})
	if err != nil {
		return ""
	}
	return amrRec
}

var errCodigo = errors.New("el código no vale")

// conSecreto es el factor con su secreto a mano.
func (g *gateway) conSecreto(c codigoDe) factor {
	if c.clave != clavePanel {
		c.secreto = g.cuentas.secretoDe(c.clave)
	}
	return c.factor
}

// yaUsado dice si es un código bueno que ya se ha gastado y pronto valdrá otro. Con el
// reloj atrás no: ninguno vale hasta pasar del último.
func (s *cuentaStore) yaUsado(clave string, f factor, code string, now time.Time) bool {
	if _, ok := compruebaTOTP(f.secreto, code, 0, now); !ok {
		return false
	}
	s.pasoMu.Lock()
	defer s.pasoMu.Unlock()
	return s.ultimoPaso(clave, f.id, now) <= pasoDe(now)+1
}

// textoCodigoMal es lo que se dice cuando un código no vale. Lleva la hora del servidor
// porque, si está mal, ninguno valdrá y no hay otra forma de saberlo. El que ya se ha
// usado, no: es lo que pasa al entrar en el móvil y en el PC a la vez.
func (g *gateway) textoCodigoMal(c codigoDe, code string, now time.Time) string {
	if formaRecuperacion(code) != "" {
		return "Ese código de recuperación no vale, o ya se ha usado."
	}
	if g.cuentas.yaUsado(c.clave, g.conSecreto(c), code, now) {
		return "Ese código ya se ha usado. Espera a que salga el siguiente: cambia cada medio minuto."
	}
	return "Ese código no vale. En el servidor son las " + now.In(madrid).Format("15:04:05") +
		"; si no coincide con tu móvil, usa un código de recuperación."
}

// quedan son los códigos de recuperación sin usar.
func (g *gateway) quedan(clave string) int {
	if clave == clavePanel {
		return g.recovery.remaining()
	}
	m, _ := g.cuentas.lee()
	return len(m[clave].Recovery)
}

// ---- Frenos ----

const (
	codigosVentana = 15 * time.Minute
	codigosMax     = 10 // por cuenta y ventana, en cada cubo
	codigosAviso   = 5  // fallos de una cuenta en un día con los que se avisa
)

// limiteCodigos frena los intentos de acertar un código. No vale loginLimits: su total es
// de todas las cuentas juntas, así que una gastaría el de otra, y las redes conocidas se
// lo saltan, cuando quien tenga una cookie robada hace conocida la red que quiera.
//
// Aquí el total es de cada cuenta y nadie se lo salta. Son dos cubos, el de las redes con
// una sesión abierta de la cuenta y el de las demás: el dueño, en su casa, no paga lo que
// gaste otro por ahí.
type limiteCodigos struct {
	red               *backoff // cuenta y red
	conocidas, nuevas *limiter // cuenta
	told              *limiter // para no apuntar cada bloqueo

	mu     sync.Mutex
	fallos map[string][]time.Time // por cuenta, en 24 h, desde donde sea
	aviso  map[string]time.Time
}

func newLimiteCodigos() *limiteCodigos {
	return &limiteCodigos{
		red: newBackoff(), conocidas: newLimiter(codigosMax, codigosVentana), nuevas: newLimiter(codigosMax, codigosVentana),
		told: newLimiter(1, codigosVentana), fallos: map[string][]time.Time{}, aviso: map[string]time.Time{},
	}
}

// intentoCodigo es uno ya apuntado. Si no se llama a bien, cuenta como fallo.
type intentoCodigo struct {
	l     *limiteCodigos
	cubo  *limiter
	clave string
	red   string
}

func (l *limiteCodigos) reserve(clave, ip string, conocida bool, now time.Time) (i *intentoCodigo, wait time.Duration, tell bool) {
	i = &intentoCodigo{l: l, cubo: l.nuevas, clave: clave, red: clave + "|" + ipKey(ip)}
	if conocida {
		i.cubo = l.conocidas
	}
	if wait = l.red.reserve(i.red, now); wait > 0 {
		return nil, wait, l.told.reserve(i.red, now)
	}
	if !i.cubo.reserve(clave, now) {
		l.red.release(i.red)
		return nil, codigosVentana, l.told.reserve(clave, now)
	}
	return i, 0, false
}

func (i *intentoCodigo) bien() {
	i.l.red.forget(i.red)
	i.cubo.release(i.clave)
}

// falla apunta un código mal y dice si hay que avisar: al quinto de una cuenta en un día,
// desde donde sea, una vez al día. Contarlos por intento de entrar no vale: con cuatro y
// volver a empezar no se enteraría nadie.
func (l *limiteCodigos) falla(clave string, now time.Time) (avisa bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	dia := func(t time.Time) bool { return now.Sub(t) >= 24*time.Hour || delFuturo(t, now) }
	l.fallos[clave] = append(slices.DeleteFunc(l.fallos[clave], dia), now)
	if len(l.fallos[clave]) < codigosAviso {
		return false
	}
	l.fallos[clave] = l.fallos[clave][1:] // con los justos basta
	if t, ok := l.aviso[clave]; ok && !dia(t) {
		return false
	}
	l.aviso[clave] = now
	return true
}

// ---- La clave que cifra los de las demás cuentas ----

const claveCuentas = "clave-cuentas"

func sellado(id string) string { return "cuenta/" + id + "/factor" }

// caja abre la clave. Con crear, la hace si no está y no hay nada cifrado con ella.
func (s *cuentaStore) caja(crear bool) (*seal.Box, error) {
	key, err := seal.ReadKey(s.clave)
	if errors.Is(err, os.ErrNotExist) && crear {
		m, errM := s.lee()
		if errM != nil {
			return nil, errM
		}
		for _, c := range m {
			if c.Factor != nil {
				return nil, fmt.Errorf("falta %s y hay códigos cifrados con ella: restáurala de una copia", filepath.Base(s.clave))
			}
		}
		if s.enMemoria() {
			// Con la clave y sin el fichero de cuentas, al arrancar parecería que falta.
			return nil, errNotSaved
		}
		key, err = seal.CreateKey(s.clave)
	}
	if err != nil {
		return nil, err
	}
	return seal.New(key)
}

// factorDe es el factor de una cuenta. Se mira en cada petición: no lo descifra.
func (s *cuentaStore) factorDe(id string, c cuenta) codigoDe {
	if c.Panel {
		return codigoDe{clavePanel, s.panel.actual()}
	}
	if c.Factor == nil {
		return codigoDe{clave: id}
	}
	return codigoDe{id, factor{id: c.Factor.ID}}
}

// secretoDe descifra el de una cuenta. nil: no se puede, y quedan los de recuperación.
func (s *cuentaStore) secretoDe(id string) []byte {
	m, err := s.lee()
	if err != nil || m[id].Factor == nil {
		return nil
	}
	box, err := s.caja(false)
	if err != nil {
		return nil
	}
	txt, err := box.OpenString(sellado(id), m[id].Factor.Sealed)
	if err != nil {
		return nil
	}
	b, _ := leeSecreto(txt)
	return b
}

// candado es el que comparten la pasarela y sus órdenes de consola para cambiar las
// cuentas, los tokens, los códigos y gateway.env: state/gateway.lock.
func candado(path string) string {
	dir := filepath.Dir(path)
	if filepath.Base(dir) == "env" {
		dir = filepath.Join(filepath.Dir(dir), "state")
	}
	return filepath.Join(dir, "gateway.lock")
}

// setEnv sustituye o añade KEY=valor en un fichero .env con permisos 600. El
// valor va entre comillas simples porque el hash lleva caracteres «$». Lo demás se queda
// igual: si no se puede leer entero, no se toca, o se perdería la contraseña del panel.
func setEnv(path, key, value string) error {
	soltar, err := statefile.Lock(candado(path))
	if err != nil {
		return err
	}
	defer soltar()
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var out bytes.Buffer
	for line := range bytes.Lines(b) {
		if line = bytes.TrimRight(line, "\r\n"); !bytes.HasPrefix(line, []byte(key+"=")) {
			out.Write(line)
			out.WriteByte('\n')
		}
	}
	fmt.Fprintf(&out, "%s='%s'\n", key, value)
	return guardarFichero(path, out.Bytes())
}
