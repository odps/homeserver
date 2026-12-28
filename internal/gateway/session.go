package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"homeserver/platform/statefile"
)

// Las sesiones viven en el servidor: la cookie solo lleva un identificador
// aleatorio y en disco se guarda su hash. Así se pueden listar y cerrar.
// Panel: 30 días como máximo desde que se abrió y 7 sin uso. Cuentas: 90 días como
// máximo, se usen o no, y 30 sin uso; las abiertas por una versión anterior, que no
// ponía ese segundo límite, siguen sin él hasta que acaben.
const (
	sessionTTL        = 30 * 24 * time.Hour
	sessionIdle       = 7 * 24 * time.Hour
	appSessionTTL     = 90 * 24 * time.Hour
	appSessionIdle    = 30 * 24 * time.Hour
	appSessionIdleOld = 90 * 24 * time.Hour
)

// maxSesiones es cuántas puede tener abiertas una cuenta. Con una llave de acceso se entra sin
// esperar, y el fichero se reescribe entero cada vez: al pasarse, se cierra la que lleva más
// tiempo sin usarse.
const maxSesiones = 100

const (
	// graciaCookie es lo que sigue valiendo una cookie después de cambiarla por otra:
	// lo que esté a medias, o una respuesta que no llega. Solo con lo que ya podía.
	graciaCookie = 10 * time.Minute
	// cadaCookie es cada cuánto se vuelve a mandar la misma, como mucho.
	cadaCookie = 24 * time.Hour
)

// guardarUso es cada cuánto se guarda, como mucho, el último uso de las sesiones.
// Un apagón solo pierde esos minutos.
const guardarUso = 5 * time.Minute

type session struct {
	ID       string    `json:"id"`             // identificador corto para el panel (no es la cookie)
	User     string    `json:"user,omitempty"` // cuenta de app; vacío en las del panel
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"last_seen"`
	IP       string    `json:"ip"`
	Agent    string    `json:"agent"`
	CSRF     string    `json:"csrf"`
	// Cred es la huella de la contraseña con la que se abrió: la del panel (keepCred) o
	// la de la cuenta (credCuenta). Si ya no es la de ahora, la sesión no vale.
	Cred string `json:"cred,omitempty"`

	// Lo que sigue no lo conoce la versión 2c, que al reescribir el fichero lo tira: una
	// sesión sin AMR viene de allí (repaso).

	// Fac es el id del código de verificación que tenía la cuenta; vacío, ninguno. Va
	// aparte de Cred porque 2c cierra las del panel cuya Cred no conoce.
	Fac string `json:"fac,omitempty"`
	// AMR es cómo se entró: amrPwd, amrOTP, amrRec, amrLlave o amr2c. La 4c no conoce
	// amrLlave: allí es una sesión sin código, y lo pide.
	AMR string `json:"amr,omitempty"`
	// FactorAt es cuándo se dio el último código. Solo vale para esta sesión.
	FactorAt time.Time `json:"factor_at,omitzero"`
	// Llave es la llave de acceso (su id corto) con la que se entró o, si fue sin código,
	// con la que se confirmó: al quitarla, la sesión se cierra.
	Llave string `json:"llave,omitempty"`
	// Movil es el móvil con la app desde el que se abrió: al quitarlo, se cierra.
	Movil string `json:"movil,omitempty"`
	// Renovada es cuándo se mandó la cookie por última vez.
	Renovada time.Time `json:"renovada,omitzero"`
	// Hasta: la cookie se cambió por otra, y esta deja de valer entonces.
	Hasta time.Time `json:"hasta,omitzero"`
}

const (
	amrPwd = "pwd"     // solo con la contraseña
	amrOTP = "pwd+otp" // y el código de la app
	amrRec = "pwd+rec" // o uno de recuperación
	amr2c  = "2c"      // la abrió la versión anterior, o ha pasado por ella

	// Una llave de acceso que ha pedido la huella, la cara o el PIN: vale por las dos cosas.
	amrLlave = "llave"

	// La abrió la app de un móvil unido. Es completa, pero no ha dado el código: nunca es
	// reciente. Para la versión anterior es una sin código.
	amrMovil = "movil"
)

// conCodigo dice si en esta sesión se ha dado alguna vez el código. La de un móvil cuenta:
// para unirlo hubo que darlo.
func (s *session) conCodigo() bool {
	return s.AMR == amrOTP || s.AMR == amrRec || s.AMR == amrLlave || s.AMR == amrMovil
}

// reciente dice si el código se dio hace poco. Un minuto de margen hacia delante, por
// si el reloj se corrige; si salta más atrás, se vuelve a pedir.
func (s *session) reciente(now time.Time) bool {
	hace := now.Sub(s.FactorAt)
	return s.conCodigo() && hace >= -time.Minute && hace <= codigoReciente
}

type sessionStore struct {
	path      string
	ttl       time.Duration // máximo absoluto, desde que se abrió
	idle      time.Duration
	idleOld   time.Duration // para las de 2c; 0, la misma
	cred      string        // la que llevan las sesiones nuevas del panel (keepCred)
	mu        sync.Mutex
	byHash    map[string]*session
	lastFlush time.Time
	pendiente bool // la última vez no se pudo guardar
	roto      bool // hay un fichero que no se entiende y no se ha podido apartar: no se escribe encima
	// alCerrar recibe los ids de las que se cierran, no de las que caducan ni de las que
	// cambian de cookie: a esos navegadores se les quitan los avisos (push.go). Se llama
	// sin mu.
	alCerrar func(ids []string)
}

// cerradas avisa de las sesiones que se cierran; se difiere antes de tomar mu.
func (s *sessionStore) cerradas(ids *[]string) {
	if s.alCerrar != nil && len(*ids) > 0 {
		s.alCerrar(*ids)
	}
}

// sinCookie deja los ids de los que ya no queda ninguna cookie. Con mu tomado.
func (s *sessionStore) sinCookie(ids []string) []string {
	for _, sess := range s.byHash {
		ids = slices.DeleteFunc(ids, func(id string) bool { return id == sess.ID })
	}
	return ids
}

// errNotSaved: las sesiones están bien en memoria, pero no se han podido
// escribir (el almacenamiento lleno, por ejemplo). No es motivo para no arrancar:
// se vuelve a intentar con el uso.
var errNotSaved = errors.New("no se han podido guardar las sesiones")

// openSessions abre las del panel y las de las cuentas y cierra las del panel de otra
// contraseña. Un fichero que no se entiende se aparta y se empieza sin sesiones: hay que
// volver a entrar, pero se puede. rotas dice cuáles.
func openSessions(state, passwordHash string, log *slog.Logger) (panel, apps *sessionStore, rotas []string) {
	open := func(name string, ttl, idle time.Duration) *sessionStore {
		s, err := newSessionStore(filepath.Join(state, name), ttl, idle)
		if err != nil {
			log.Error("sesiones", "fichero", name, "err", err)
		}
		if err != nil && !errors.Is(err, errNotSaved) {
			rotas = append(rotas, name)
			s.apartar()
		}
		return s
	}
	panel = open("gateway-sessions.json", sessionTTL, sessionIdle)
	apps = open("gateway-app-sessions.json", appSessionTTL, appSessionIdle)
	apps.idleOld = appSessionIdleOld
	closed, err := panel.keepCred(passwordHash, time.Now())
	if err != nil {
		log.Error("sesiones", "fichero", "gateway-sessions.json", "err", err)
	}
	if closed > 0 {
		log.Info("la contraseña del panel ha cambiado: sesiones cerradas", "número", closed)
	}
	return panel, apps, rotas
}

// apartar quita de en medio un fichero que no se ha podido leer. Mientras no se pueda
// (el disco, por ejemplo), las sesiones solo están en memoria.
func (s *sessionStore) apartar() {
	s.byHash = map[string]*session{}
	_, err := statefile.Aside(s.path)
	s.roto = err != nil && !errors.Is(err, os.ErrNotExist)
}

// reintenta guarda lo que antes no se pudo.
func (s *sessionStore) reintenta(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.roto {
		if _, err := statefile.Aside(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return
		}
		s.roto, s.pendiente = false, true
	}
	if s.pendiente {
		s.flushLocked(now)
	}
}

func newSessionStore(path string, ttl, idle time.Duration) (*sessionStore, error) {
	s := &sessionStore{path: path, ttl: ttl, idle: idle, byHash: map[string]*session{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s.byHash); err != nil {
		return s, err
	}
	if s.byHash == nil { // el fichero dice «null»
		s.byHash = map[string]*session{}
	}
	// Una sesión sin fecha de creación empieza a contar ahora, en vez de darse
	// por caducada; se guarda ya, o cada arranque volvería a empezar.
	now, changed := time.Now(), false
	for h, sess := range s.byHash {
		if sess == nil {
			delete(s.byHash, h)
			changed = true
		} else if sess.Created.IsZero() {
			sess.Created, changed = now, true
		}
	}
	if changed {
		if err := s.flushLocked(now); err != nil {
			return s, fmt.Errorf("%w: %w", errNotSaved, err)
		}
	}
	return s, nil
}

// keepCred cierra las sesiones abiertas con otra contraseña: la del panel se
// cambia por consola con la pasarela en marcha («gateway passwd» y reiniciar),
// así que se comprueba al arrancar. Las de antes de guardar la huella se dan
// por buenas y se quedan con la actual.
func (s *sessionStore) keepCred(passwordHash string, now time.Time) (closed int, err error) {
	sum := sha256.Sum256([]byte("cred:" + passwordHash))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cred = hex.EncodeToString(sum[:8])
	changed := false
	for h, sess := range s.byHash {
		switch sess.Cred {
		case s.cred:
		case "":
			sess.Cred, changed = s.cred, true
		default:
			delete(s.byHash, h)
			closed++
		}
	}
	if changed || closed > 0 {
		if err = s.flushLocked(now); err != nil {
			err = fmt.Errorf("%w: %w", errNotSaved, err)
		}
	}
	return closed, err
}

func randomToken(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashSession(cookie string) string {
	sum := sha256.Sum256([]byte("session:" + cookie))
	return hex.EncodeToString(sum[:])
}

// taparCSRF escribe el token de los formularios distinto en cada página: una
// máscara al azar y el token cambiado con ella. Así, aunque la página vaya
// comprimida, su tamaño no dice nada del token (BREACH, comprimir.go).
func taparCSRF(token string) string {
	b := []byte(token)
	mask := make([]byte, len(b))
	rand.Read(mask)
	subtle.XORBytes(b, b, mask)
	return base64.RawURLEncoding.EncodeToString(append(mask, b...))
}

// csrfOK dice si got es el token de la sesión, tapado o tal cual (el de una
// página abierta antes de actualizar la pasarela).
func (s *session) csrfOK(got string) bool {
	if s == nil || s.CSRF == "" {
		return false
	}
	if b, err := base64.RawURLEncoding.DecodeString(got); err == nil && len(b) == 2*len(s.CSRF) {
		n := len(s.CSRF)
		subtle.XORBytes(b[n:], b[n:], b[:n])
		return subtle.ConstantTimeCompare(b[n:], []byte(s.CSRF)) == 1
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.CSRF)) == 1
}

// abre empieza una sesión con lo que ya se sepa de ella (de quién es, cómo se ha entrado)
// y devuelve el valor de su cookie.
// Un error es que no se ha guardado: hasta que se pueda, vale en memoria.
func (s *sessionStore) abre(sess session, now time.Time) (string, *session, error) {
	cookie := randomToken(32)
	sess.ID, sess.CSRF, sess.Agent = randomToken(6), randomToken(24), truncate(sess.Agent, 160)
	sess.Created, sess.LastSeen, sess.Renovada = now, now, now
	var ids []string
	defer s.cerradas(&ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.Cred == "" {
		sess.Cred = s.cred
	}
	if sess.User != "" {
		ids = s.hazSitio(sess.User)
	}
	s.byHash[hashSession(cookie)] = &sess
	copia := sess
	return cookie, &copia, s.flushLocked(now)
}

// hazSitio deja que esa cuenta abra otra sesión sin pasar de maxSesiones, y da los ids de las
// que cierra. Con mu tomado.
func (s *sessionStore) hazSitio(user string) (ids []string) {
	for {
		var vieja *session
		n := 0
		for _, sess := range s.byHash {
			if sess.User == user && sess.Hasta.IsZero() {
				if n++; vieja == nil || sess.LastSeen.Before(vieja.LastSeen) {
					vieja = sess
				}
			}
		}
		if n < maxSesiones {
			return ids
		}
		ids = append(ids, vieja.ID)
		maps.DeleteFunc(s.byHash, func(_ string, sess *session) bool { return sess.User == user && sess.ID == vieja.ID })
	}
}

// cambia da a una sesión otra cookie, y lo que f le cambie es solo de la nueva: quien se
// hubiera hecho con la de antes no gana nada. La de antes vale un rato más, tal como
// estaba. Sigue siendo la misma sesión: su id, sus formularios y su fecha de apertura.
//
// De una sesión solo hay una cookie sin fecha de fin. Si una que ya se cambió se cambia otra
// vez, la que salió de ella deja de valer: o no llegó, o la tiene otro. Con dos vivas y el
// mismo id, la del otro ni saldría en la lista ni la cerraría «Cerrar las demás».
func (s *sessionStore) cambia(cookie string, now time.Time, f func(*session)) (string, *session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vieja, ok := s.byHash[hashSession(cookie)]
	if !ok || s.expired(vieja, now) {
		return "", nil, false
	}
	nueva := *vieja
	nueva.LastSeen, nueva.Renovada, nueva.Hasta = now, now, time.Time{}
	f(&nueva)
	if vieja.Hasta.IsZero() {
		vieja.Hasta = now.Add(graciaCookie)
	} else {
		for h, sess := range s.byHash {
			if sess != vieja && sess.ID == vieja.ID && sess.User == vieja.User {
				delete(s.byHash, h)
			}
		}
	}
	otra := randomToken(32)
	s.byHash[hashSession(otra)] = &nueva
	s.flushLocked(now)
	copia := nueva
	return otra, &copia, true
}

// toca dice si hay que volver a mandar la cookie, y lo apunta. Una vez al día: en cada
// página, la respuesta de una lenta pondría la de antes encima de una recién cambiada.
func (s *sessionStore) toca(cookie string, now time.Time) (sess session, manda bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	guardada, ok := s.byHash[hashSession(cookie)]
	if !ok || !guardada.Hasta.IsZero() || now.Sub(guardada.Renovada) < cadaCookie {
		return session{}, false
	}
	guardada.Renovada = now
	return *guardada, true
}

// repasa pasa f por todas: quita la sesión si f devuelve true, y f puede completarla.
func (s *sessionStore) repasa(now time.Time, f func(*session) bool) (quitadas int) {
	var ids []string
	defer s.cerradas(&ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	cambiado := false
	for h, sess := range s.byHash {
		antes := *sess
		if f(sess) {
			delete(s.byHash, h)
			quitadas++
			if !s.expired(sess, now) {
				ids = append(ids, sess.ID)
			}
		} else if *sess != antes {
			cambiado = true
		}
	}
	ids = s.sinCookie(ids)
	if cambiado || quitadas > 0 {
		s.flushLocked(now)
	}
	return quitadas
}

// get valida la cookie y actualiza el último uso.
func (s *sessionStore) get(cookie, ip string, now time.Time) (*session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := hashSession(cookie)
	sess, ok := s.byHash[h]
	if !ok {
		return nil, false
	}
	if s.expired(sess, now) {
		delete(s.byHash, h)
		s.flushLocked(now)
		return nil, false
	}
	sess.LastSeen, sess.IP = now, ip
	// No escribe en disco en cada petición: el último uso solo cuenta en días.
	if now.Sub(s.lastFlush) > guardarUso {
		s.flushLocked(now)
	}
	copy := *sess
	return &copy, true
}

// mira valida la cookie sin que cuente como uso.
func (s *sessionStore) mira(cookie string, now time.Time) (*session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.byHash[hashSession(cookie)]
	if !ok || s.expired(sess, now) {
		return nil, false
	}
	copia := *sess
	return &copia, true
}

func (s *sessionStore) list(now time.Time) []session {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []session
	vistas := map[string]bool{}
	for _, sess := range s.byHash {
		// Las que se han cambiado por otra son la misma, y ya sale la nueva.
		if !s.expired(sess, now) && sess.Hasta.IsZero() && !vistas[sess.ID] {
			vistas[sess.ID] = true
			out = append(out, *sess)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out
}

func (s *sessionStore) expired(sess *session, now time.Time) bool {
	idle := s.idle
	if s.idleOld > 0 && (sess.AMR == "" || sess.AMR == amr2c) {
		idle = s.idleOld
	}
	return now.Sub(sess.Created) > s.ttl || now.Sub(sess.LastSeen) > idle || sess.pasada(now)
}

// pasada: era la cookie de antes y se ha acabado su rato.
func (s *session) pasada(now time.Time) bool { return !s.Hasta.IsZero() && now.After(s.Hasta) }

// caduca es cuándo deja de valer la sesión como muy tarde, se use lo que se use.
func (s *sessionStore) caduca(sess *session) time.Time { return sess.Created.Add(s.ttl) }

// knownIP dice si la cuenta tiene una sesión abierta usada por última vez desde
// esa red.
func (s *sessionStore) knownIP(user, ip string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.byHash {
		if sess.User == user && !s.expired(sess, now) && ipKey(sess.IP) == ipKey(ip) {
			return true
		}
	}
	return false
}

// revokeUser cierra todas las sesiones de una cuenta de app.
func (s *sessionStore) revokeUser(user string, now time.Time) int {
	return s.revokeOthers(user, "", now)
}

// revokeOthers cierra las sesiones de una cuenta menos la del ID keep. De esa, también
// las cookies que se cambiaron por otra.
func (s *sessionStore) revokeOthers(user, keep string, now time.Time) int {
	var ids []string
	defer s.cerradas(&ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, sess := range s.byHash {
		if sess.User == user && (keep == "" || sess.ID != keep || !sess.Hasta.IsZero()) {
			delete(s.byHash, h)
			ids = append(ids, sess.ID)
			n++
		}
	}
	ids = s.sinCookie(ids)
	s.flushLocked(now)
	return n
}

// revokeSuya cierra la sesión con ese ID corto solo si es de esa cuenta.
func (s *sessionStore) revokeSuya(user, id string, now time.Time) bool {
	var ids []string
	defer s.cerradas(&ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, sess := range s.byHash {
		if sess.User == user && sess.ID == id && id != "" {
			delete(s.byHash, h)
			n++
		}
	}
	if n > 0 {
		ids = []string{id}
		s.flushLocked(now)
	}
	return n > 0
}

// cierraLlave cierra las de una cuenta que se abrieron con esa llave de acceso, y la de ID
// keep, que es quien la quita, se queda sin ella. También las que no se sabe con cuál se
// abrieron: han pasado por la 4c, que no lo guarda, o el fichero de las llaves se perdió.
func (s *sessionStore) cierraLlave(user, llave, keep string, now time.Time) (n int) {
	var ids []string
	defer s.cerradas(&ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	for h, sess := range s.byHash {
		if sess.User != user || sess.Llave != llave && !(sess.AMR == amrLlave && sess.Llave == "") {
			continue
		}
		if sess.ID == keep && sess.Hasta.IsZero() {
			sess.Llave = ""
			continue
		}
		delete(s.byHash, h)
		if sess.Hasta.IsZero() {
			n++
		}
		ids = append(ids, sess.ID)
	}
	ids = s.sinCookie(ids)
	s.flushLocked(now)
	return n
}

// revoke cierra la sesión con ese ID corto; con "" las cierra todas.
func (s *sessionStore) revoke(id string, now time.Time) int {
	var ids []string
	defer s.cerradas(&ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, sess := range s.byHash {
		if id == "" || sess.ID == id {
			delete(s.byHash, h)
			ids = append(ids, sess.ID)
			n++
		}
	}
	s.flushLocked(now)
	return n
}

// revokeCookie cierra la sesión de esa cookie, con las demás cookies que haya tenido, y
// dice si la había.
func (s *sessionStore) revokeCookie(cookie string, now time.Time) bool {
	var ids []string
	defer s.cerradas(&ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	esta, ok := s.byHash[hashSession(cookie)]
	if !ok {
		return false
	}
	id, user := esta.ID, esta.User
	ids = []string{id}
	for h, sess := range s.byHash {
		if sess.ID == id && sess.User == user {
			delete(s.byHash, h)
		}
	}
	s.flushLocked(now)
	return true
}

func (s *sessionStore) flushLocked(now time.Time) error {
	s.lastFlush = now
	if s.roto {
		return errNotSaved
	}
	b, err := json.Marshal(s.byHash)
	if err == nil {
		err = guardarFichero(s.path, b)
	}
	s.pendiente = err != nil
	return err
}

// sinGuardar dice si lo último no ha llegado al disco.
func (s *sessionStore) sinGuardar() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.roto || s.pendiente
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
