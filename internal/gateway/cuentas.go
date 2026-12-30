package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"homeserver/platform/statefile"
)

// Lo que cada cuenta tiene además de lo de gateway-users.json, que sigue siendo quien
// manda en el nombre, la contraseña, las apps, el rol y si está desactivada: un id que no
// cambia, el código de verificación, los de recuperación, los dispositivos conocidos y
// cuál abre Administración.
//
// Va en un fichero aparte porque la versión 2c reescribe gateway-users.json en cada
// entrada y tira los campos que no conoce. Este ni lo lee ni lo toca: volver a ella y otra
// vez aquí no pierde nada.

// cuenta es una entrada. La de clavePanel no es una cuenta: lleva el último paso usado del
// código de gateway.env, haya o no una vinculada, y los dispositivos que entran por /login.
type cuenta struct {
	User    string    `json:"user,omitempty"`
	Created time.Time `json:"created,omitzero"` // copia de la de gateway-users.json
	Panel   bool      `json:"panel,omitempty"`  // la vinculada: abre Administración
	// Deleted: la cuenta ya no está. Su nombre no lo estrena otra persona sin querer.
	Deleted time.Time `json:"deleted,omitzero"`

	Factor   *factorGuardado `json:"factor,omitempty"` // nunca en la vinculada
	LastStep uint64          `json:"last_step,omitempty"`
	StepOf   string          `json:"step_of,omitempty"`  // de qué factor es LastStep
	Recovery []string        `json:"recovery,omitempty"` // hashes
	Devices  []string        `json:"devices,omitempty"`  // hashes; el usado más tarde, al final
}

type factorGuardado struct {
	ID     string    `json:"id"`
	Sealed []byte    `json:"sealed"`
	Since  time.Time `json:"since"`
}

// clavePanel no se confunde con un id, que empieza por acc_.
const clavePanel = "panel"

const maxDispositivos = 20

var (
	// errCuentasRotas: el fichero no se entiende, o falta y debería estar. No se rehace
	// solo: quitaría los códigos de verificación sin decirlo.
	errCuentasRotas = errors.New("las cuentas necesitan una reparación")
	errVinculada    = errors.New("esa cuenta abre Administración: antes, en el móvil, «gateway cuenta desvincular»")
	errNombreUsado  = errors.New("ese nombre ya fue de otra cuenta y heredaría sus datos: marca «Es la misma persona» si lo es")
)

type cuentaStore struct {
	path  string
	clave string // la que cifra los códigos de verificación (caja)
	panel *factorPanel

	llaves  *llaveStore // las llaves de acceso, en su fichero (llaves.go)
	moviles *movilStore // y los móviles con la app (moviles.go)

	confirmar *confirmaStore // quién pide confirmar para abrir unas apps (confirmar_apps.go)

	op      sync.Mutex // operaciones de varios ficheros y el repaso, de una en una
	avisada bool       // ya se ha dicho que están rotas; con op

	mu     sync.Mutex // cambios
	leido  leido[cuenta]
	memoMu sync.Mutex
	memo   map[string]cuenta // lo que no se ha podido escribir la primera vez

	pasoMu sync.Mutex
	pasos  map[string]pasoUsado // por id de factor
}

func newCuentaStore(state, env, secreto string) *cuentaStore {
	return &cuentaStore{
		path: filepath.Join(state, "gateway-accounts.json"), clave: filepath.Join(env, claveCuentas),
		panel: nuevoFactorPanel(filepath.Join(env, "gateway.env"), secreto), pasos: map[string]pasoUsado{},
		llaves: newLlaveStore(state, env), moviles: newMovilStore(state, env), confirmar: newConfirmaStore(state),
	}
}

func nuevoIDCuenta() string {
	b := make([]byte, 10)
	rand.Read(b)
	return "acc_" + strings.ToLower(b32.EncodeToString(b))
}

// lee da lo que hay ahora. Lo comparten las peticiones: no se modifica.
func (s *cuentaStore) lee() (map[string]cuenta, error) {
	m, err := s.leido.get(s.path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errCuentasRotas, err)
	}
	if _, ok := m[clavePanel]; ok {
		return m, nil
	}
	if len(m) > 0 { // está siempre: sin ella no es un fichero entero
		return nil, errCuentasRotas
	}
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	if s.memo != nil {
		return s.memo, nil
	}
	return nil, errCuentasRotas
}

func (s *cuentaStore) enMemoria() bool {
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	return s.memo != nil
}

// primeraVez dice si el fichero no está y nunca ha estado. Con la clave sí ha estado.
func (s *cuentaStore) primeraVez() bool {
	_, err := os.Lstat(s.path)
	_, errClave := os.Lstat(s.clave)
	return errors.Is(err, os.ErrNotExist) && errors.Is(errClave, os.ErrNotExist)
}

// cambia lee el fichero del disco, le pasa f y lo guarda. f cambia el mapa y sustituye lo
// que lleve dentro, sin tocar lo que ya había: puede ser lo que otros están leyendo.
func (s *cuentaStore) cambia(f func(map[string]cuenta) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	soltar, err := statefile.Lock(candado(s.path))
	if err != nil {
		return err
	}
	defer soltar()
	m, _, err := leerJSON[cuenta](s.path)
	if err != nil {
		return fmt.Errorf("%w: %w", errCuentasRotas, err)
	}
	if _, ok := m[clavePanel]; !ok {
		s.memoMu.Lock()
		memo := s.memo
		s.memoMu.Unlock()
		if len(m) > 0 || memo == nil {
			return errCuentasRotas
		}
		m = maps.Clone(memo)
	}
	if err := f(m); err != nil {
		return err
	}
	return s.guarda(m)
}

func (s *cuentaStore) guarda(m map[string]cuenta) error {
	if err := s.leido.guardar(s.path, m); err != nil {
		return err
	}
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	s.memo = nil
	return nil
}

// suya es la entrada de una cuenta que existe: mismo nombre y misma fecha de alta.
func suya(m map[string]cuenta, user string, created time.Time) (string, cuenta, bool) {
	for id, c := range m {
		if id != clavePanel && c.User == user && c.Created.Equal(created) {
			return id, c, true
		}
	}
	return "", cuenta{}, false
}

// estadoCuenta es lo que hace falta de una cuenta en cada petición.
type estadoCuenta struct {
	id  string // vacío: aún no la ha visto el repaso, y no puede tener código
	c   cuenta
	f   codigoDe
	err error // las cuentas están rotas: no se sabe si tiene código
}

func (s *cuentaStore) de(user string, u appUser) estadoCuenta {
	m, err := s.lee()
	if err != nil {
		return estadoCuenta{err: err}
	}
	id, c, ok := suya(m, user, u.Created)
	if !ok {
		return estadoCuenta{}
	}
	return estadoCuenta{id: id, c: c, f: s.factorDe(id, c)}
}

// vinculada dice si la cuenta abre Administración. Que tenga el vínculo no basta: desde
// 2c se la puede haber desactivado o quitado el rol.
func (e estadoCuenta) vinculada(u appUser) bool {
	return e.err == nil && e.c.Panel && !u.Disabled && u.Role == "admin"
}

// credCuenta es la huella de la contraseña de una cuenta, para sus sesiones.
func credCuenta(hash string) string {
	sum := sha256.Sum256([]byte("cred-app\x00" + hash))
	return hex.EncodeToString(sum[:8])
}

// ---- Repaso ----

// evento es algo que hay que apuntar en la auditoría.
type evento struct {
	nombre  string
	detalle map[string]string
}

// crea hace el fichero la primera vez (o al repararlo): un id para cada cuenta y, si solo
// hay una de administrador activa, el vínculo. Con ninguna o varias no se adivina.
func crea(users map[string]appUser) (map[string]cuenta, []evento) {
	m := map[string]cuenta{clavePanel: {}}
	var admins []string
	for name, u := range users {
		m[nuevoIDCuenta()] = cuenta{User: name, Created: u.Created}
		if u.Role == "admin" && !u.Disabled {
			admins = append(admins, name)
		}
	}
	if len(admins) != 1 {
		return m, nil
	}
	id, c, _ := suya(m, admins[0], users[admins[0]].Created)
	c.Panel = true
	m[id] = c
	return m, []evento{{"cuenta_vinculada", map[string]string{"usuario": admins[0], "origen": "sola"}}}
}

// primera hace el fichero. Si no se puede escribir, se trabaja en memoria y se reintenta.
func (s *cuentaStore) primera(users map[string]appUser) ([]evento, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	soltar, err := statefile.Lock(candado(s.path))
	if err == nil {
		defer soltar()
	}
	if !s.primeraVez() { // la consola lo ha hecho entretanto
		return nil, nil
	}
	var evs []evento
	s.memoMu.Lock()
	m := s.memo
	s.memoMu.Unlock()
	if m == nil {
		m, evs = crea(users)
	}
	if err == nil {
		err = s.guarda(m)
	}
	if err != nil {
		s.memoMu.Lock()
		s.memo = m
		s.memoMu.Unlock()
	}
	return evs, err
}

// casa pone de acuerdo el fichero con las cuentas que hay: un id para las nuevas y una
// lápida para las que ya no están. Lo hecho desde 2c llega por aquí.
func (s *cuentaStore) casa(users map[string]appUser, now time.Time) (evs []evento, err error) {
	m, err := s.lee()
	if err != nil {
		return nil, err
	}
	if _, hay := casan(maps.Clone(m), users, now); !hay {
		return nil, nil
	}
	err = s.cambia(func(m map[string]cuenta) error { evs, _ = casan(m, users, now); return nil })
	return evs, err
}

func casan(m map[string]cuenta, users map[string]appUser, now time.Time) (evs []evento, cambia bool) {
	for name, u := range users {
		if id, c, ok := suya(m, name, u.Created); ok {
			if !c.Deleted.IsZero() { // ha vuelto: gateway-users.json es de una copia
				c.Deleted = time.Time{}
				m[id], cambia = c, true
			}
			continue
		}
		for _, c := range m {
			if c.User == name {
				evs = append(evs, evento{"cuenta_recreada", map[string]string{"usuario": name}})
				break
			}
		}
		m[nuevoIDCuenta()], cambia = cuenta{User: name, Created: u.Created}, true
	}
	for id, c := range m {
		if id == clavePanel || !c.Deleted.IsZero() {
			continue
		}
		if u, ok := users[c.User]; !ok || !u.Created.Equal(c.Created) {
			c.Deleted = now.UTC()
			m[id], cambia = c, true
		}
	}
	return evs, cambia
}

// tokensDeAntes quita los de las cuentas que se borraron y se crearon otra vez desde 2c,
// que los deja: no son de la cuenta nueva.
func tokensDeAntes(evs []evento, users map[string]appUser, tokens *tokenStore) {
	for _, e := range evs {
		if name := e.detalle["usuario"]; e.nombre == "cuenta_recreada" {
			tokens.revokeUser(name, users[name].Created)
		}
	}
}

// repasoCuentas es la primera parte del repaso. Con las cuentas ilegibles, o si faltan
// cuando las había, no se toca nada: sería dar a todas por borradas.
func (g *gateway) repasoCuentas(now time.Time) {
	users, hay, err := g.users.todas()
	if err != nil {
		return
	}
	s := g.cuentas
	var evs []evento
	switch m, errLee := s.lee(); {
	case s.primeraVez():
		evs, err = s.primera(users)
	case errLee != nil:
		if !s.avisada {
			s.avisada = true
			g.audit.add("cuentas_rotas", "", nil)
			g.log.Error("cuentas: el fichero no vale. Entra por /login y repáralas en Administración, Seguridad, o con «gateway cuenta reparar»", "err", errLee)
		}
		return
	case !hay && len(m) > 1:
		return
	default:
		evs, err = s.casa(users, now)
	}
	s.avisada = false
	tokensDeAntes(evs, users, g.tokens)
	for _, e := range evs {
		g.audit.add(e.nombre, "", e.detalle)
	}
	if err != nil {
		g.log.Error("cuentas", "err", err)
	}
}

// repaso pone en orden el estado: al arrancar, antes de atender, y cada minuto. Nunca
// cierra una sesión por la fecha: con el reloj adelantado se las llevaría todas.
func (g *gateway) repaso(now time.Time) {
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	g.repasoCuentas(now)
	g.repasoLlaves()
	g.repasoMoviles(now)
	g.repasoConfirmar()
	g.repasoSesiones(now)
	g.repasoAvisos(now)
	if err := g.cuentas.guardaPasos(); err != nil && !errors.Is(err, errCuentasRotas) {
		g.log.Error("cuentas: el último código usado", "err", err)
	}
	g.sessions.reintenta(now)
	g.appSessions.reintenta(now)
	g.audit.repaso(now)
	g.guardaAperturas(now)
}

// repasoSesiones completa las que vienen de 2c y quita del fichero las que ya no valen:
// 2c no mira nada de eso en las de las cuentas, y una cerrada por consola reviviría allí.
func (g *gateway) repasoSesiones(now time.Time) {
	// Las cuentas se leen con las sesiones ya paradas: si no, una cuenta recién creada que
	// entre ahora parecería borrada.
	var users map[string]appUser
	leidas, valen := false, false
	estados := map[string]estadoCuenta{}
	sinSuLlave := g.llavesDeSesion()
	g.appSessions.repasa(now, func(sess *session) bool {
		if !leidas {
			var hay bool
			var err error
			users, hay, err = g.users.todas()
			leidas, valen = true, hay && err == nil
		}
		if sess.pasada(now) {
			return true
		}
		if !valen {
			return false
		}
		u, ok := users[sess.User]
		if !ok || u.Disabled {
			return true
		}
		e, visto := estados[sess.User]
		if !visto {
			e = g.cuentas.de(sess.User, u)
			estados[sess.User] = e
		}
		if sess.AMR == "" && e.err == nil {
			if sess.Cred == "" {
				sess.Cred = credCuenta(u.Hash)
			}
			sess.Fac, sess.AMR = e.f.id, amr2c
		}
		return !cuadra(sess, credCuenta(u.Hash), e) || sinSuLlave(sess, u, e) || g.sesionSinMovil(sess, u, e)
	})
	f := g.cuentas.panel.actual()
	g.sessions.repasa(now, func(sess *session) bool {
		if sess.AMR == "" && f.id != "" {
			sess.Fac, sess.AMR = f.id, amr2c
		}
		return sess.pasada(now) || !cuadraPanel(sess, f)
	})
}

// cuadra dice si la sesión es de la contraseña y del código que tiene ahora la cuenta.
func cuadra(sess *session, cred string, e estadoCuenta) bool {
	if sess.Cred != "" && sess.Cred != cred {
		return false
	}
	return e.err != nil || sess.AMR == "" || sess.Fac == e.f.id
}

func cuadraPanel(sess *session, f factor) bool {
	return f.id == "" || sess.AMR == "" || sess.Fac == f.id
}

// ---- Dispositivos ----

// dispositivo apunta que esa cuenta ha entrado con el dispositivo de hash h y dice si ya
// lo conocía.
func (s *cuentaStore) dispositivo(clave, h string) (conocido bool) {
	m, err := s.lee()
	if err != nil {
		return false
	}
	if c, ok := m[clave]; ok {
		if conocido = slices.Contains(c.Devices, h); conocido && c.Devices[len(c.Devices)-1] == h {
			return true
		}
	}
	s.cambia(func(m map[string]cuenta) error {
		c, ok := m[clave]
		if !ok {
			return errCuentasRotas
		}
		d := append(slices.DeleteFunc(slices.Clone(c.Devices), func(x string) bool { return x == h }), h)
		c.Devices = d[max(0, len(d)-maxDispositivos):]
		m[clave] = c
		return nil
	})
	return conocido
}

// esDispositivo dice si es el de alguna cuenta.
func (s *cuentaStore) esDispositivo(h string) bool {
	m, _ := s.lee()
	for _, c := range m {
		if slices.Contains(c.Devices, h) {
			return true
		}
	}
	return false
}

// ---- Para la consola y Administración ----

// ponFactor da a una cuenta un código nuevo, ya comprobado en paso, y sus códigos de
// recuperación: todo en una escritura.
func (s *cuentaStore) ponFactor(id string, secreto string, paso uint64, hashes []string, now time.Time) (string, error) {
	box, err := s.caja(true)
	if err != nil {
		return "", err
	}
	b := make([]byte, 4)
	rand.Read(b)
	f := &factorGuardado{ID: hex.EncodeToString(b), Sealed: box.SealString(sellado(id), secreto), Since: now.UTC()}
	err = s.cambia(func(m map[string]cuenta) error {
		c, ok := m[id]
		if !ok || c.Panel || !c.Deleted.IsZero() {
			return errors.New("la cuenta ha cambiado entretanto")
		}
		c.Factor, c.LastStep, c.StepOf, c.Recovery = f, paso, f.ID, hashes
		m[id] = c
		return nil
	})
	if err != nil {
		return "", err
	}
	s.estrena(id, f.ID, paso)
	return f.ID, nil
}

// sinFactor quita el código de una cuenta.
func (s *cuentaStore) sinFactor(id string) error {
	return s.cambia(func(m map[string]cuenta) error {
		c, ok := m[id]
		if !ok {
			return errCuentasRotas
		}
		if c.Panel {
			return errors.New("su código es el que abre Administración: se cambia con «gateway totp»")
		}
		m[id] = sinCodigo(c)
		return nil
	})
}

func sinCodigo(c cuenta) cuenta {
	c.Factor, c.LastStep, c.StepOf, c.Recovery = nil, 0, "", nil
	return c
}

// vincula hace que esa cuenta, y ninguna otra, abra Administración. tenia dice si pierde
// un código propio: desde ahora el suyo es el del panel.
func (s *cuentaStore) vincula(user string, u appUser) (antes string, tenia bool, err error) {
	if u.Role != "admin" || u.Disabled {
		return "", false, errors.New("tiene que ser una cuenta activa con rol admin")
	}
	err = s.cambia(func(m map[string]cuenta) error {
		id, c, ok := suya(m, user, u.Created)
		if !ok {
			return errCuentasRotas
		}
		if c.Panel {
			return fmt.Errorf("%s ya abre Administración", user)
		}
		antes, _ = desvincula(m)
		tenia = c.Factor != nil
		c = sinCodigo(c)
		c.Panel = true
		m[id] = c
		return nil
	})
	return antes, tenia, err
}

func desvincula(m map[string]cuenta) (user string, habia bool) {
	for id, c := range m {
		if c.Panel {
			c.Panel = false
			m[id] = c
			user, habia = c.User, true
		}
	}
	return user, habia
}

func (s *cuentaStore) desvincula() (user string, err error) {
	err = s.cambia(func(m map[string]cuenta) error {
		var habia bool
		if user, habia = desvincula(m); !habia {
			return errors.New("ninguna cuenta abre Administración")
		}
		return nil
	})
	return user, err
}

var (
	errSanas       = errors.New("las cuentas están bien: no hay nada que reparar")
	errSinUsuarios = errors.New("falta state/gateway-users.json: restáuralo antes de una copia, porque las cuentas se rehacen a partir de él. Si nunca ha habido cuentas, aparta state/gateway-accounts.json y se hará de nuevo")
)

// repara aparta el fichero roto y lo rehace. Los códigos de verificación que hubiera en él
// se pierden, y lo dice: el de la vinculada no, que está en gateway.env. hay dice si está
// el fichero de los usuarios: sin él se reharían para nadie, y al volver tendrían otro id.
func (s *cuentaStore) repara(users map[string]appUser, hay bool, now time.Time) (sinCodigo []string, evs []evento, err error) {
	if _, err := s.lee(); err == nil {
		return nil, nil, errSanas
	}
	if !hay {
		return nil, nil, errSinUsuarios
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	soltar, err := statefile.Lock(candado(s.path))
	if err != nil {
		return nil, nil, err
	}
	defer soltar()
	if _, err := statefile.Aside(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	m, evs := crea(users)
	// Los códigos que se hayan podido usar ya no valen.
	if f := s.panel.actual(); f.id != "" {
		m[clavePanel] = cuenta{LastStep: pasoDe(now), StepOf: f.id}
	}
	if err := s.guarda(m); err != nil {
		return nil, nil, err
	}
	for id, c := range m {
		if id != clavePanel && !c.Panel {
			sinCodigo = append(sinCodigo, c.User)
		}
	}
	slices.Sort(sinCodigo)
	return sinCodigo, append(evs, evento{"cuentas_reparadas", nil}), nil
}

// cuentaVista es una cuenta como se enseña.
type cuentaVista struct {
	ID, Usuario       string
	Vinculada, Factor bool
	Quedan            int // códigos de recuperación
	Borrada           bool
}

func (g *gateway) cuentaDe(usuario string) (cuentaVista, error) {
	u, ok := g.users.get(usuario)
	if !ok {
		return cuentaVista{}, fmt.Errorf("no existe el usuario «%s»", usuario)
	}
	e := g.cuentas.de(usuario, u)
	if e.err != nil {
		return cuentaVista{Usuario: usuario}, e.err
	}
	return cuentaVista{ID: e.id, Usuario: usuario, Vinculada: e.c.Panel, Factor: e.f.id != "", Quedan: g.quedan(e.f.clave)}, nil
}

// estadoCuentas dice qué cuenta abre Administración y qué hay que arreglar, si algo.
// reparable es que lo arregla «Reparar las cuentas» (reparaCuentas), y nada más lo arregla.
func (g *gateway) estadoCuentas() (vinculada, problema string, reparable bool) {
	_, hay, errUsuarios := g.users.todas()
	m, err := g.cuentas.lee()
	if errUsuarios != nil || !hay && (err != nil || len(m) > 1) {
		return "", "El fichero de los usuarios (state/gateway-users.json) falta o está dañado: restáuralo de una copia. Mientras tanto nadie puede usar sus apps ni entrar en ellas.", false
	}
	if err != nil {
		return "", "Las cuentas necesitan una reparación: su fichero no se entiende. Mientras tanto se puede usar lo que ya está abierto, pero no entrar.", true
	}
	for id, c := range m {
		if c.Factor != nil && c.Deleted.IsZero() && g.cuentas.secretoDe(id) == nil {
			problema = "Falta la clave que cifra los códigos de verificación (env/" + claveCuentas + ") o no es la suya: restáurala de una copia. Quien tenga código solo puede entrar con uno de recuperación."
		}
		if u, ok := g.users.get(c.User); c.Panel && c.Deleted.IsZero() && ok && !u.Disabled && u.Role == "admin" {
			vinculada = c.User
		}
	}
	switch {
	case problema != "":
	case g.cuentas.panel.actual().id == "":
		problema = "Falta el código de verificación de Administración. En el móvil: «gateway totp»."
	case vinculada == "":
		problema = "Ninguna cuenta abre Administración. En el móvil: «gateway cuenta vincular <usuario>»."
	case g.cuentas.enMemoria() || g.sessions.sinGuardar() || g.appSessions.sinGuardar():
		problema = "No se han podido guardar las cuentas o las sesiones: mira el espacio libre."
	}
	return vinculada, problema, false
}

// altaCuenta crea una cuenta con una contraseña temporal. El nombre de una borrada solo
// vale para la misma persona, que recupera su id: las apps guardan los datos por nombre.
func (g *gateway) altaCuenta(usuario, nombre string, apps []string, rol string, mismaPersona bool) (clave string, err error) {
	s := g.cuentas
	s.op.Lock()
	defer s.op.Unlock()
	usuario = strings.ToLower(strings.TrimSpace(usuario))
	g.repasoCuentas(g.clock()) // las borradas desde 2c, con su lápida
	m, err := s.lee()
	if err != nil {
		return "", err
	}
	var id string // la última que lo tuvo
	for k, c := range m {
		if k != clavePanel && c.User == usuario && !c.Deleted.IsZero() && (id == "" || c.Deleted.After(m[id].Deleted)) {
			id = k
		}
	}
	if id != "" && !mismaPersona {
		return "", errNombreUsado
	}
	if _, ya := g.users.get(usuario); !ya {
		if _, err := g.tokens.revokeUser(usuario, time.Time{}); err != nil { // de otra época, y valdrían otra vez
			return "", err
		}
	}
	if clave, err = g.users.create(usuario, nombre, apps, rol); err != nil {
		return "", err
	}
	u, _ := g.users.get(usuario)
	if err := s.cambia(func(m map[string]cuenta) error {
		c := cuenta{User: usuario}
		if id == "" {
			id = nuevoIDCuenta()
		} else {
			c = sinCodigo(m[id])
		}
		c.Created, c.Deleted, c.Panel = u.Created, time.Time{}, false
		m[id] = c
		return nil
	}); err != nil {
		g.log.Error("cuentas: el id lo pondrá el repaso", "err", err)
	}
	return clave, nil
}

// sueltaDe da un error si esa cuenta es la que abre Administración, o si no se sabe.
func (s *cuentaStore) sueltaDe(user string, u appUser) error {
	e := s.de(user, u)
	if e.err == nil && e.c.Panel {
		return errVinculada
	}
	return e.err
}

// cambiaCuenta cambia lo de una cuenta. La que abre Administración no se puede desactivar
// ni bajar de rol: se quedaría cerrada.
func (g *gateway) cambiaCuenta(usuario string, f func(*appUser) error) error {
	err := g.users.update(usuario, func(u *appUser) error {
		antes := *u
		if err := f(u); err != nil {
			return err
		}
		if u.Disabled && !antes.Disabled || u.Role != "admin" && antes.Role == "admin" {
			return g.cuentas.sueltaDe(usuario, antes)
		}
		return nil
	})
	if u, ok := g.users.get(usuario); err == nil && ok && u.Disabled {
		g.appSessions.revokeUser(usuario, g.clock())
	}
	return err
}

// claveNueva pone una contraseña temporal, cierra sus sesiones y quita sus llaves de acceso;
// si es la que abre Administración, también las sesiones del panel.
func (g *gateway) claveNueva(usuario string) (clave string, err error) {
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	if clave, err = g.users.resetPassword(usuario); err != nil {
		return "", err
	}
	now := g.clock()
	g.appSessions.revokeUser(usuario, now)
	u, _ := g.users.get(usuario)
	e := g.cuentas.de(usuario, u)
	if e.c.Panel {
		g.sessions.revoke("", now)
	}
	g.quitaLlaves(e.id, usuario, "administración")
	return clave, nil
}

// bajaCuenta borra una cuenta. Primero sus tokens: si se quedaran, valdrían otra vez para
// quien estrenara el nombre.
func (g *gateway) bajaCuenta(usuario string) error {
	s := g.cuentas
	s.op.Lock()
	defer s.op.Unlock()
	u, ok := g.users.get(usuario)
	if !ok {
		return fmt.Errorf("no existe el usuario «%s»", usuario)
	}
	if err := s.sueltaDe(usuario, u); err != nil {
		return err
	}
	id := s.de(usuario, u).id
	if _, err := g.tokens.revokeUser(usuario, time.Time{}); err != nil {
		return err
	}
	if err := g.users.delete(usuario); err != nil {
		return err
	}
	now := g.clock()
	g.appSessions.revokeUser(usuario, now)
	g.quitaLlaves(id, usuario, "administración")
	err := s.cambia(func(m map[string]cuenta) error {
		if id, c, ok := suya(m, usuario, u.Created); ok {
			m[id] = cuenta{User: c.User, Created: c.Created, Deleted: now.UTC()}
		}
		return nil
	})
	if err != nil { // la lápida la pone también el repaso
		g.log.Error("cuentas", "err", err)
	}
	return nil
}

// quitaCodigo deja a una cuenta sin código de verificación ni llaves de acceso, y cierra sus
// sesiones.
func (g *gateway) quitaCodigo(usuario string) error {
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	u, ok := g.users.get(usuario)
	if !ok {
		return fmt.Errorf("no existe el usuario «%s»", usuario)
	}
	e := g.cuentas.de(usuario, u)
	if e.err != nil {
		return e.err
	}
	if e.c.Factor == nil && !e.c.Panel {
		return fmt.Errorf("%s no tiene código de verificación", usuario)
	}
	if err := g.cuentas.sinFactor(e.id); err != nil {
		return err
	}
	g.appSessions.revokeUser(usuario, g.clock())
	g.quitaLlaves(e.id, usuario, "administración")
	g.audit.add("codigo_quitado", "", map[string]string{"usuario": usuario, "origen": "administración"})
	return nil
}

// reparaCuentas rehace el fichero de cuentas roto. Dice quién se queda sin código: no se
// puede saber quién lo tenía.
func (g *gateway) reparaCuentas() (sinCodigo []string, err error) {
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	users, hay, err := g.users.todas()
	if err != nil {
		return nil, err
	}
	sinCodigo, evs, err := g.cuentas.repara(users, hay, g.clock())
	for _, e := range evs {
		g.audit.add(e.nombre, "", e.detalle)
	}
	if err == nil {
		g.cuentas.avisada = false
		g.repasoLlaves() // las cuentas tienen otro id
		g.repasoMoviles(g.clock())
		g.repasoSesiones(g.clock())
	}
	return sinCodigo, err
}

// sesionesDe son las abiertas de quien pide; las del panel también, si es la cuenta que
// abre Administración.
func (g *gateway) sesionesDe(v visita) (out []session) {
	if v.Ses == nil {
		return nil
	}
	now := g.clock()
	for _, s := range g.appSessions.list(now) {
		if s.User == v.Ses.User {
			out = append(out, s)
		}
	}
	if v.Vinculada {
		out = append(out, g.sessions.list(now)...)
	}
	return out
}
