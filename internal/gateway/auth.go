package gateway

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"homeserver/platform/statefile"
)

// Parámetros de argon2id recomendados por OWASP (19 MiB, 2 pasadas).
const (
	argonTime    = 2
	argonMemory  = 19 * 1024
	argonThreads = 1
	argonKeyLen  = 32
)

// argonSlots limita los cálculos simultáneos: cada uno reserva 19 MiB y una
// avalancha de intentos agotaría la RAM del móvil.
var argonSlots = make(chan struct{}, 2)

// hashPassword devuelve el formato estándar $argon2id$v=19$m=…,t=…,p=…$sal$hash.
func hashPassword(password string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	return formatHash(salt, argonKey(password, salt, argonTime, argonMemory, argonThreads, argonKeyLen))
}

// argonKey calcula argon2 y devuelve ya al sistema los 19 MB que usa. Si no, unos
// cuantos intentos seguidos dejaban la pasarela en 90 MB, y hasta cuatro minutos
// después no bajaba: el recolector, visto un montón así de grande, espera a que se
// llene otra vez.
func argonKey(password string, salt []byte, t, m uint32, p uint8, n uint32) []byte {
	key := argon2.IDKey([]byte(password), salt, t, m, p, n)
	debug.FreeOSMemory()
	return key
}

func formatHash(salt, key []byte) string {
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, enc.EncodeToString(salt), enc.EncodeToString(key))
}

var errBusy = errors.New("demasiados intentos simultáneos")

// checkPassword espera turno (hasta que venza ctx) antes de calcular argon2.
func checkPassword(ctx context.Context, encoded, password string) (bool, error) {
	select {
	case argonSlots <- struct{}{}:
		defer func() { <-argonSlots }()
	case <-ctx.Done():
		return false, errBusy
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, nil
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false, nil
	}
	enc := base64.RawStdEncoding
	salt, err1 := enc.DecodeString(parts[4])
	want, err2 := enc.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false, nil
	}
	got := argonKey(password, salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// Frenos de los intentos de contraseña. Un intento se apunta antes de calcular
// argon2 y se borra si resulta bueno: así, muchas peticiones a la vez no pasan
// todas el control antes de que se cuente la primera.

// maxKeys acota la memoria de cada freno: si alguien prueba desde miles de
// direcciones, se olvidan las más antiguas (y queda el límite del total).
const maxKeys = 2048

// limiter cuenta intentos por clave (una red, o "*" para el total) en una
// ventana deslizante.
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	tries  map[string][]time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, tries: map[string][]time.Time{}}
}

// delFuturo es de antes de que el reloj saltara atrás: contaría hasta volver a esa hora.
// Un poco adelante es normal, dos peticiones a la vez.
func delFuturo(t, now time.Time) bool { return t.Sub(now) > time.Minute }

// reserve apunta un intento, o dice que no cabe.
func (l *limiter) reserve(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	recent := slices.DeleteFunc(l.tries[key], func(t time.Time) bool { return now.Sub(t) >= l.window || delFuturo(t, now) })
	if len(recent) >= l.max {
		l.tries[key] = recent
		return false
	}
	if len(recent) == 0 {
		delete(l.tries, key)
		makeRoom(l.tries, func(ts []time.Time) time.Time { return ts[len(ts)-1] })
	}
	l.tries[key] = append(recent, now)
	return true
}

// lleno dice si no cabe otro, sin apuntarlo.
func (l *limiter) lleno(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, t := range l.tries[key] {
		if now.Sub(t) < l.window && !delFuturo(t, now) {
			n++
		}
	}
	return n >= l.max
}

// release borra un intento reservado que no era un fallo.
func (l *limiter) release(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := len(l.tries[key]); n > 1 {
		l.tries[key] = l.tries[key][:n-1]
	} else {
		delete(l.tries, key)
	}
}

// makeRoom deja sitio para una clave más quitando la usada hace más tiempo.
func makeRoom[T any](m map[string]T, last func(T) time.Time) {
	if len(m) < maxKeys {
		return
	}
	var oldest string
	var at time.Time
	for k, v := range m {
		if t := last(v); oldest == "" || t.Before(at) {
			oldest, at = k, t
		}
	}
	delete(m, oldest)
}

// backoff hace esperar cada vez más a quien falla con una clave (una cuenta
// desde una red). Al dueño, desde otra red, no le afecta.
type backoff struct {
	mu sync.Mutex
	m  map[string]backoffEntry
}

type backoffEntry struct {
	n    int
	last time.Time // último intento aceptado
	prev time.Time // el de antes, por si el último no se llega a comprobar
}

const (
	backoffFree   = 5 // intentos sin espera
	backoffMax    = 15 * time.Minute
	backoffForget = time.Hour // sin intentos, se empieza de cero
)

func newBackoff() *backoff { return &backoff{m: map[string]backoffEntry{}} }

// backoffDelay: 5 intentos seguidos, y luego 1, 2, 4, 8 y 15 minutos.
func backoffDelay(n int) time.Duration {
	if n < backoffFree {
		return 0
	}
	return min(time.Minute<<min(n-backoffFree, 10), backoffMax)
}

// reserve apunta un intento, o dice cuánto falta para el siguiente.
func (b *backoff) reserve(key string, now time.Time) (wait time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.m[key]
	if ok && now.Sub(e.last) > backoffForget {
		e = backoffEntry{}
	}
	if e.last.After(now) { // el reloj ha saltado atrás: la espera empieza ahora
		e.last = now
	}
	if wait = e.last.Add(backoffDelay(e.n)).Sub(now); e.n > 0 && wait > 0 {
		return wait
	}
	if !ok {
		makeRoom(b.m, func(e backoffEntry) time.Time { return e.last })
	}
	b.m[key] = backoffEntry{n: e.n + 1, last: now, prev: e.last}
	return 0
}

// release borra un intento reservado que no ha llegado a comprobarse. La espera
// ya cumplida no vuelve a empezar.
func (b *backoff) release(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e, ok := b.m[key]; ok && e.n > 1 {
		e.n--
		e.last = e.prev
		b.m[key] = e
	} else {
		delete(b.m, key)
	}
}

// forget olvida los fallos: la contraseña era buena.
func (b *backoff) forget(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.m, key)
}

// loginLimits son los frenos de un login. El del panel y el de las apps van
// aparte: atacar uno no cierra el otro.
type loginLimits struct {
	pair  *backoff // cuenta y red
	ip    *limiter // una red probando muchas cuentas
	total *limiter // ataques repartidos entre redes
	told  *limiter // para no apuntar cada bloqueo en la auditoría
}

const loginWindow = 15 * time.Minute

func newLoginLimits(perIP, total int) *loginLimits {
	return &loginLimits{pair: newBackoff(), ip: newLimiter(perIP, loginWindow), total: newLimiter(total, loginWindow), told: newLimiter(1, loginWindow)}
}

// attempt es un intento reservado: acaba con good (era correcto) o undo (no se
// ha llegado a comprobar). Si no se llama a ninguno, cuenta como fallo.
type attempt struct {
	l        *loginLimits
	pair, ip string
	total    bool // cuenta en el límite del total
}

// reserve apunta un intento. Si no cabe devuelve cuánto esperar y si conviene
// anotarlo (una vez por bloqueo y ventana). known: la cuenta tiene una sesión
// abierta en esa red; el límite del total, que otros pueden llenar, no la frena.
func (l *loginLimits) reserve(account, ip string, known bool, now time.Time) (a *attempt, wait time.Duration, tell bool) {
	a = &attempt{l: l, pair: account + "|" + ipKey(ip), ip: ipKey(ip)}
	if wait = l.pair.reserve(a.pair, now); wait > 0 {
		return nil, wait, l.told.reserve(a.pair, now)
	}
	if !l.ip.reserve(a.ip, now) {
		l.pair.release(a.pair)
		return nil, loginWindow, l.told.reserve("red|"+a.ip, now)
	}
	if a.total = l.total.reserve("*", now); !a.total && !known {
		l.pair.release(a.pair)
		l.ip.release(a.ip)
		return nil, loginWindow, l.told.reserve("total", now)
	}
	return a, 0, false
}

func (a *attempt) good() {
	a.l.pair.forget(a.pair)
	a.releaseShared()
}

func (a *attempt) undo() {
	a.l.pair.release(a.pair)
	a.releaseShared()
}

func (a *attempt) releaseShared() {
	a.l.ip.release(a.ip)
	if a.total {
		a.l.total.release("*")
	}
}

// ipKey es la red de una dirección para los frenos: en IPv6, el /64 entero, que
// es lo que tiene cualquier conexión de casa y daría direcciones sin fin.
func ipKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return "?"
	}
	if a = a.Unmap().WithZone(""); a.Is4() {
		return a.String()
	}
	p, _ := a.Prefix(64)
	return p.String()
}

// tokens son credenciales para el agente y los clientes MCP. En disco solo se
// guarda su SHA-256. Cada token vale para unas apps concretas ("*" = todas) y
// puede caducar. No dan acceso al panel.
type tokenStore struct {
	path  string
	mu    sync.Mutex // cambios
	leido leido[tokenEntry]
}

type tokenEntry struct {
	Hash     string     `json:"hash"`
	User     string     `json:"user,omitempty"` // cuenta de app en cuyo nombre actúa (opcional)
	Created  time.Time  `json:"created"`
	Apps     []string   `json:"apps"`
	Expires  *time.Time `json:"expires,omitempty"`
	LastUsed *time.Time `json:"last_used,omitempty"`
}

func (e tokenEntry) allows(app string, now time.Time) bool {
	if e.Expires != nil && now.After(*e.Expires) {
		return false
	}
	return slices.Contains(e.Apps, "*") || slices.Contains(e.Apps, app)
}

// load lee del disco una copia propia, para cambiarla y guardarla.
func (s *tokenStore) load() (map[string]tokenEntry, error) {
	m, _, err := leerJSON[tokenEntry](s.path)
	return m, err
}

// abre toma los candados para cambiar el fichero y lo lee.
func (s *tokenStore) abre() (m map[string]tokenEntry, soltar func(), err error) {
	s.mu.Lock()
	soltarFichero, err := statefile.Lock(candado(s.path))
	if err == nil {
		if m, err = s.load(); err == nil {
			return m, func() { soltarFichero(); s.mu.Unlock() }, nil
		}
		soltarFichero()
	}
	s.mu.Unlock()
	return nil, nil, err
}

func (s *tokenStore) save(m map[string]tokenEntry) error { return s.leido.guardar(s.path, m) }

func (s *tokenStore) list() (map[string]tokenEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

const (
	maxTokenDays = 3650
	tokenDay     = 24 * time.Hour
)

// tokenTTL lee los días de caducidad: 0 es «sin caducidad» a propósito. Lo que
// no se entiende es un error, nunca un token que no caduca.
func tokenTTL(days string) (time.Duration, error) {
	n, err := strconv.Atoi(strings.TrimSpace(days))
	if err != nil || n < 0 || n > maxTokenDays {
		return 0, fmt.Errorf("caducidad no válida: un número de días entre 0 (sin caducidad) y %d", maxTokenDays)
	}
	return time.Duration(n) * tokenDay, nil
}

// create genera un token nuevo y devuelve su valor, que no se vuelve a mostrar.
// ttl 0: sin caducidad.
func (s *tokenStore) create(name, user string, apps []string, ttl time.Duration) (string, error) {
	if !validTokenName(name) {
		return "", errors.New("nombre de token no válido (letras, números, - y _)")
	}
	if len(apps) == 0 {
		return "", errors.New("indica al menos una app (o * para todas)")
	}
	if ttl < 0 {
		return "", errors.New("caducidad no válida")
	}
	m, soltar, err := s.abre()
	if err != nil {
		return "", err
	}
	defer soltar()
	if _, dup := m[name]; dup {
		return "", fmt.Errorf("ya existe un token %q", name)
	}
	tok := "hs_" + randomToken(32)
	e := tokenEntry{Hash: hashToken(tok), User: user, Created: time.Now().UTC(), Apps: apps}
	if ttl > 0 {
		exp := e.Created.Add(ttl)
		e.Expires = &exp
	}
	m[name] = e
	return tok, s.save(m)
}

// prevToken es el nombre con el que sigue valiendo un rato un token renovado.
func prevToken(name string) string { return name + "-anterior" }

// renewGrace es lo que sigue valiendo el token viejo tras renovarlo.
const renewGrace = 24 * time.Hour

// renew cambia el token name por uno nuevo con los mismos permisos cuando a
// current (el que usa el programa) le queda menos de margin o no caduca. deliver
// guarda el nuevo donde lo lee el programa; el viejo sigue valiendo renewGrace,
// así que no hay corte. Si deliver falla, todo queda como estaba. Un token que
// no está (revocado) no se rehace.
func (s *tokenStore) renew(name, current string, ttl, margin time.Duration, now time.Time, deliver func(string) error) (bool, error) {
	m, soltar, err := s.abre()
	if err != nil {
		return false, err
	}
	defer soltar()
	// Con el nombre de antes: la pasarela se paró entre guardar el token nuevo
	// y entregarlo.
	e, ok := m[name]
	pending := false
	if h := hashToken(current); !ok || e.Hash != h {
		if e, ok = m[prevToken(name)]; !ok || e.Hash != h {
			return false, nil
		}
		pending = true
	}
	if !pending && e.Expires != nil && e.Expires.Sub(now) > margin {
		return false, nil
	}
	next := maps.Clone(m)
	tok, exp, end := "hs_"+randomToken(32), now.UTC().Add(ttl), now.UTC().Add(renewGrace)
	next[name] = tokenEntry{Hash: hashToken(tok), User: e.User, Created: now.UTC(), Apps: e.Apps, Expires: &exp}
	if e.Expires == nil || e.Expires.After(end) {
		e.Expires = &end
	}
	next[prevToken(name)] = e
	if err := s.save(next); err != nil {
		return false, err
	}
	if err := deliver(tok); err != nil {
		return false, errors.Join(err, s.save(m))
	}
	return true, nil
}

// revoke quita un token. Con el del asistente se va también el de antes de
// renovarlo, que si no seguiría valiendo hasta renewGrace.
func (s *tokenStore) revoke(name string) error {
	m, soltar, err := s.abre()
	if err != nil {
		return err
	}
	defer soltar()
	before := len(m)
	delete(m, name)
	if name == assistantToken {
		delete(m, prevToken(name))
	}
	if len(m) == before {
		return fmt.Errorf("no existe el token %q", name)
	}
	return s.save(m)
}

// revokeUser quita los tokens que actúan por una cuenta; con antes, solo los creados antes.
func (s *tokenStore) revokeUser(user string, antes time.Time) (n int, err error) {
	m, soltar, err := s.abre()
	if err != nil {
		return 0, err
	}
	defer soltar()
	for name, e := range m {
		if user != "" && e.User == user && (antes.IsZero() || e.Created.Before(antes)) {
			delete(m, name)
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	return n, s.save(m)
}

// check devuelve el nombre y los datos del token si es válido para la app.
func (s *tokenStore) check(tok, app string, now time.Time) (string, tokenEntry, bool) {
	m, err := s.leido.get(s.path)
	if err != nil {
		return "", tokenEntry{}, false
	}
	h := hashToken(tok)
	for name, e := range m {
		if subtle.ConstantTimeCompare([]byte(e.Hash), []byte(h)) == 1 {
			if !e.allows(app, now) {
				return name, e, false
			}
			// Registra el último uso como mucho una vez por hora.
			if e.LastUsed == nil || now.Sub(*e.LastUsed) > time.Hour {
				s.touch(name, e.Hash, now)
			}
			return name, e, true
		}
	}
	return "", tokenEntry{}, false
}

// touch apunta el uso sobre lo que haya ahora en el disco, para no deshacer un
// cambio hecho entretanto por consola (una revocación).
func (s *tokenStore) touch(name, hash string, now time.Time) {
	m, soltar, err := s.abre()
	if err != nil {
		return
	}
	defer soltar()
	if e, ok := m[name]; ok && e.Hash == hash && (e.LastUsed == nil || now.Sub(*e.LastUsed) > time.Hour) {
		t := now.UTC()
		e.LastUsed = &t
		m[name] = e
		s.save(m)
	}
}

func validTokenName(n string) bool {
	if n == "" || len(n) > 40 {
		return false
	}
	for _, c := range n {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func hashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}
