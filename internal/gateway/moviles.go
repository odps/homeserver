package gateway

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"homeserver/internal/gateway/hub"
	"homeserver/platform/llave"
)

// Los móviles con la app de Android. La credencial es una clave que no sale del móvil: para
// pedir un token de acceso firma un reto, así que aquí no hay ningún secreto que robar ni que
// rotar. Dejan de valer cuando las llaves de acceso (llaves.go), con sus tokens y sus
// sesiones del navegador.
//
// Van en state/dispositivos.json. Los tokens, los retos y los códigos de un uso solo están en
// memoria: al reiniciar, la app pide otro.

const (
	maxMoviles  = 10 // por cuenta
	diasMovil   = 90 * 24 * time.Hour
	movilesSeal = "gateway/dispositivos"

	vidaRetoMovil = 2 * time.Minute
	vidaAcceso    = 30 * time.Minute
	vidaCodigoApp = time.Minute // el de unir un móvil y el de abrir una página

	// prefijoAcceso es como empieza un token de acceso de la app: solo se mira en la API.
	prefijoAcceso = "hsd_"

	// anotaUso es cada cuánto se guarda el último uso: en días basta, y es una escritura.
	anotaUso = time.Hour

	usoAlta = "alta"
	usoWeb  = "web"
)

// movil es un dispositivo unido a una cuenta.
type movil struct {
	ID      string    `json:"id"`
	Nombre  string    `json:"nombre"` // el modelo, con un número si hay otro igual
	Modelo  string    `json:"modelo"`
	SO      string    `json:"so,omitempty"`
	Clave   []byte    `json:"clave"` // la pública, SPKI
	Alta    time.Time `json:"alta"`
	Uso     time.Time `json:"uso"`
	Version string    `json:"version,omitempty"` // de la app

	SinAvisos bool `json:"sin_avisos,omitempty"` // la persona se los ha quitado en la web: la app no los renueva sola
}

// movilesDe son los de una cuenta, atados a su contraseña y su código como un llavero.
type movilesDe struct {
	Cred    string  `json:"cred"`
	Fac     string  `json:"fac"`
	Moviles []movil `json:"moviles"`
}

func (l movilesDe) atado() llavero { return llavero{Cred: l.Cred, Fac: l.Fac} }

func (l movilesDe) donde(id string) int {
	return slices.IndexFunc(l.Moviles, func(m movil) bool { return m.ID == id })
}

var (
	errMovilesRotos = errors.New("el fichero de los móviles con la app no se entiende")
	errMovilNoVale  = errors.New("ese móvil ya no vale")
	errMovilesLleno = errDe("Ya hay 10 móviles unidos a tu cuenta. Quita uno en Mi cuenta.")
)

// acceso es un token de la app; codigoApp, un código que se cambia una sola vez.
type (
	acceso struct {
		movil string
		vence time.Time
	}
	codigoApp struct {
		uso   string
		movil string // web: quién abre
		app   string
		ruta  string

		user, cuenta, cred, fac string // alta: a qué cuenta se une
		reto                    string // y el code_challenge de quien lo pidió
		vence                   time.Time
	}
)

type movilStore struct {
	mapaSellado[movilesDe]
	fecha   fechaFirme  // con cuentas.op
	avisada atomic.Bool // ya se ha dicho que no se puede leer

	memoMu  sync.Mutex
	fuera   map[string]bool // los quitados que siguen en el fichero, por si no se puede escribir
	accesos map[string]acceso
	codigos map[string]codigoApp // los dos, por su huella

	retos  *llave.Retos
	red    *limiter // lo que se pide sin token, por red
	fallos *limiter // y lo que no vale
	piden  *limiter // tokens, por móvil
	nuevos *limiter // altas, por cuenta
}

func newMovilStore(state, env string) *movilStore {
	return &movilStore{
		mapaSellado: mapaSellado[movilesDe]{f: ficheroSellado{filepath.Join(state, "dispositivos.json"), movilesSeal, &cajaAvisos{dir: env}}, roto: errMovilesRotos},
		fuera:       map[string]bool{}, accesos: map[string]acceso{}, codigos: map[string]codigoApp{},
		retos: llave.NuevosRetos(), red: newLimiter(maxAPI, ventanaAPI), fallos: newLimiter(20, loginWindow),
		piden: newLimiter(60, loginWindow), nuevos: newLimiter(maxMoviles, loginWindow),
	}
}

// ---- El fichero ----

// cambia quita lo que solo se había quitado en memoria, pasa f por lo que hay y lo guarda.
func (s *movilStore) cambia(f func(map[string]movilesDe) error) error {
	var fuera map[string]bool
	return s.cambiaCon(func(m map[string]movilesDe) error {
		s.memoMu.Lock()
		fuera = maps.Clone(s.fuera)
		s.memoMu.Unlock()
		for id, l := range m {
			l.Moviles = slices.DeleteFunc(l.Moviles, func(x movil) bool { return fuera[x.ID] })
			m[id] = l
		}
		return f(m)
	}, func(map[string]movilesDe) {
		s.memoMu.Lock()
		defer s.memoMu.Unlock()
		for id := range fuera {
			delete(s.fuera, id)
		}
	})
}

func (s *movilStore) quitado(id string) bool {
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	return s.fuera[id]
}

// de son los de una cuenta que valen ahora.
func (s *movilStore) de(e estadoCuenta, u appUser) (out []movil, err error) {
	m, _, err := s.lee()
	if err != nil {
		return nil, err
	}
	l, ok := m[e.id]
	if e.err != nil || e.id == "" || !ok || !l.atado().vale(credCuenta(u.Hash), e.f.id) {
		return nil, nil
	}
	for _, x := range l.Moviles {
		if !s.quitado(x.ID) {
			out = append(out, x)
		}
	}
	return out, nil
}

// pon une un móvil a una cuenta. El que tuviera esa misma clave se va, sea de quien sea: es
// el mismo móvil, que se une otra vez.
func (s *movilStore) pon(id, cred, fac string, n movil) (antes []string, err error) {
	err = s.cambia(func(m map[string]movilesDe) error {
		for k, l := range m {
			l.Moviles = slices.DeleteFunc(l.Moviles, func(x movil) bool {
				mismo := bytes.Equal(x.Clave, n.Clave)
				if mismo {
					antes = append(antes, x.ID)
				}
				return mismo
			})
			m[k] = l
		}
		l := m[id]
		if !l.atado().vale(cred, fac) {
			l = movilesDe{Cred: cred, Fac: fac}
		}
		if len(l.Moviles) >= maxMoviles {
			return errMovilesLleno
		}
		for i := 2; slices.ContainsFunc(l.Moviles, func(x movil) bool { return x.Nombre == n.Nombre }); i++ {
			n.Nombre = fmt.Sprintf("%s (%d)", n.Modelo, i)
		}
		l.Moviles = append(l.Moviles, n)
		m[id] = l
		return nil
	})
	return antes, err
}

// usa apunta que el móvil se ha usado, si hace rato que no se apunta.
func (s *movilStore) usa(cuenta string, x movil, version string, now time.Time) error {
	if d := now.Sub(x.Uso); d >= 0 && d < anotaUso && version == x.Version {
		return nil
	}
	return s.cambia(func(m map[string]movilesDe) error {
		l := m[cuenta]
		if i := l.donde(x.ID); i >= 0 {
			l.Moviles[i].Uso, l.Moviles[i].Version = now.UTC(), version
		}
		return nil
	})
}

// sinAvisos apunta si la persona le ha quitado los avisos a un móvil desde la web.
func (s *movilStore) sinAvisos(id string, si bool) error {
	return s.cambia(func(m map[string]movilesDe) error {
		for _, l := range m {
			if i := l.donde(id); i >= 0 {
				l.Moviles[i].SinAvisos = si
			}
		}
		return nil
	})
}

// quita uno. Deja de valer aunque no se pueda guardar.
func (s *movilStore) quita(id string) error {
	s.memoMu.Lock()
	s.fuera[id] = true
	maps.DeleteFunc(s.accesos, func(_ string, a acceso) bool { return a.movil == id })
	s.memoMu.Unlock()
	return s.cambia(func(map[string]movilesDe) error { return nil })
}

// quitaTodos quita los de una cuenta y dice cuántos había.
func (s *movilStore) quitaTodos(id string) (n int, err error) {
	m, _, err := s.lee()
	if err != nil || id == "" {
		return 0, err
	}
	if _, ok := m[id]; !ok {
		return 0, nil
	}
	err = s.cambia(func(m map[string]movilesDe) error {
		n = len(m[id].Moviles)
		delete(m, id)
		return nil
	})
	return n, err
}

// religa es la de las llaves: siguen valiendo tras cambiar la propia persona su contraseña o
// su código, si valían con los de antes.
func (s *movilStore) religa(id, cred, fac, credNueva, facNuevo string) error {
	return s.cambia(func(m map[string]movilesDe) error {
		if l, ok := m[id]; ok && l.atado().vale(cred, fac) {
			l.Cred, l.Fac = credNueva, facNuevo
			m[id] = l
		}
		return nil
	})
}

// ---- Lo que solo está en memoria ----

// sirve dice si algo que vence entonces, y duraba eso, vale ahora. Si el reloj ha saltado
// atrás, no.
func sirve(vence time.Time, vida time.Duration, now time.Time) bool {
	return now.Before(vence) && vence.Sub(now) <= vida+time.Minute
}

func (s *movilStore) daAcceso(id string, now time.Time) string {
	tok := prefijoAcceso + randomToken(32)
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	maps.DeleteFunc(s.accesos, func(_ string, a acceso) bool { return !sirve(a.vence, vidaAcceso, now) })
	makeRoom(s.accesos, func(a acceso) time.Time { return a.vence })
	s.accesos[hashSession(tok)] = acceso{id, now.Add(vidaAcceso)}
	return tok
}

// deAcceso es el móvil de un token.
func (s *movilStore) deAcceso(tok string, now time.Time) (id string, ok bool) {
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	a, ok := s.accesos[hashSession(tok)]
	return a.movil, ok && sirve(a.vence, vidaAcceso, now)
}

func (s *movilStore) daCodigo(c codigoApp, now time.Time) string {
	code := randomToken(32)
	c.vence = now.Add(vidaCodigoApp)
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	maps.DeleteFunc(s.codigos, func(_ string, c codigoApp) bool { return !sirve(c.vence, vidaCodigoApp, now) })
	makeRoom(s.codigos, func(c codigoApp) time.Time { return c.vence })
	s.codigos[hashSession(code)] = c
	return code
}

// tomaCodigo da lo que lleva un código, una sola vez.
func (s *movilStore) tomaCodigo(code, uso string, now time.Time) (codigoApp, bool) {
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	h := hashSession(code)
	c, ok := s.codigos[h]
	if !ok || c.uso != uso {
		return codigoApp{}, false
	}
	delete(s.codigos, h)
	return c, sirve(c.vence, vidaCodigoApp, now)
}

// miraCodigo es tomaCodigo sin gastarlo.
func (s *movilStore) miraCodigo(code, uso string, now time.Time) (codigoApp, bool) {
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	c, ok := s.codigos[hashSession(code)]
	return c, ok && c.uso == uso && sirve(c.vence, vidaCodigoApp, now)
}

// Los retos son los de las llaves de acceso, que viven más: la hora a la que se dan va
// delante, y firmada con ellos.
func (s *movilStore) daReto(id string, now time.Time) string {
	desde := strconv.FormatInt(now.UnixMilli(), 36)
	return desde + "." + s.retos.Da(usoRetoMovil(id, desde), now)
}

func (s *movilStore) gastaReto(reto, id string, now time.Time) bool {
	desde, reto, _ := strings.Cut(reto, ".")
	ms, err := strconv.ParseInt(desde, 36, 64)
	return err == nil && sirve(time.UnixMilli(ms).Add(vidaRetoMovil), vidaRetoMovil, now) && s.retos.Gasta(reto, usoRetoMovil(id, desde), now)
}

func usoRetoMovil(id, desde string) string { return "movil\x00" + desde + "\x00" + id }

// ---- La clave ----

var enB64 = base64.RawURLEncoding.Strict()

// leeClave lee la pública de un móvil: SPKI, P-256 y escrita de una sola forma.
func leeClave(s string) (der []byte, ok bool) {
	der, err := enB64.DecodeString(s)
	if err != nil || len(der) > 200 {
		return nil, false
	}
	k, ok := clavePublicaDe(der)
	if !ok {
		return nil, false
	}
	otra, err := x509.MarshalPKIXPublicKey(k)
	return der, err == nil && bytes.Equal(der, otra)
}

func clavePublicaDe(der []byte) (*ecdsa.PublicKey, bool) {
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, false
	}
	pub, ok := k.(*ecdsa.PublicKey)
	return pub, ok && pub.Curve == elliptic.P256()
}

func firmaBuena(der []byte, firmado, firma string) bool {
	k, ok := clavePublicaDe(der)
	b, err := enB64.DecodeString(firma)
	sum := sha256.Sum256([]byte(firmado))
	return ok && err == nil && ecdsa.VerifyASN1(k, sum[:], b)
}

// ---- Si vale ----

// movilVivo es un móvil que vale ahora, con su cuenta.
type movilVivo struct {
	movil
	cuenta, user string
	u            appUser
	f            codigoDe
}

func (m movilVivo) quien() quien {
	return quien{Cuenta: m.cuenta, User: m.user, Name: m.u.Name, Role: m.u.Role, Via: "app", AMR: []string{"hwk"}}
}

// vivo da un móvil si vale ahora. errMovilNoVale es que no, y con él la app borra lo suyo;
// cualquier otro error, que no se sabe.
func (g *gateway) vivo(id string) (movilVivo, error) {
	s := g.cuentas.moviles
	m, _, err := s.lee()
	if err != nil {
		return movilVivo{}, err
	}
	for cuenta, l := range m {
		i := l.donde(id)
		if i < 0 || s.quitado(id) {
			continue
		}
		cs, err := g.cuentas.lee()
		if err != nil {
			return movilVivo{}, err
		}
		users, hay, err := g.users.todas()
		if err != nil {
			return movilVivo{}, err
		}
		if !hay {
			return movilVivo{}, errSinUsuarios
		}
		c, ok := cs[cuenta]
		u, existe := users[c.User]
		if !ok || cuenta == clavePanel || !c.Deleted.IsZero() || !existe || u.Disabled || !u.Created.Equal(c.Created) {
			return movilVivo{}, errMovilNoVale
		}
		f := g.cuentas.factorDe(cuenta, c)
		if f.clave == clavePanel && f.id == "" { // gateway.env no se ha podido leer nunca
			return movilVivo{}, errors.New("no se sabe si la cuenta tiene código")
		}
		if !l.atado().vale(credCuenta(u.Hash), f.id) {
			return movilVivo{}, errMovilNoVale
		}
		return movilVivo{movil: l.Moviles[i], cuenta: cuenta, user: c.User, u: u, f: f}, nil
	}
	return movilVivo{}, errMovilNoVale
}

// conAcceso da el móvil de un token de la app.
func (g *gateway) conAcceso(r *http.Request) (movilVivo, error) {
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, ok := g.cuentas.moviles.deAcceso(tok, g.clock())
	if !ok {
		return movilVivo{}, errMovilNoVale
	}
	return g.vivo(id)
}

// entraMovil es quienEntra con un token de la app. Uno que no vale no se apunta: al reiniciar
// la pasarela le pasa a todos, y la app pide otro.
func (g *gateway) entraMovil(r *http.Request, app string) (*http.Request, pase) {
	m, err := g.conAcceso(r)
	if err != nil {
		return r, pase{}
	}
	p := pase{entraToken, "movil:" + m.ID}
	if !m.u.allows(app) {
		p.como = sinPermiso
		return r, p
	}
	return conQuien(r, m.quien()), p
}

// ---- Que no quede ninguno que no deba ----

// movilesDeCuenta son los de quien pide.
func (g *gateway) movilesDeCuenta(v visita) []movil {
	if v.Ses == nil || v.rotas {
		return nil
	}
	list, err := g.cuentas.moviles.de(estadoCuenta{id: v.Cuenta, f: v.f}, v.usuario)
	if err != nil {
		g.log.Error("móviles con la app", "err", err)
	}
	return list
}

// quitaMoviles va con quitaLlaves, y por lo mismo. Sus sesiones las cierra quien llama.
func (g *gateway) quitaMoviles(id, user, origen string) {
	n, err := g.cuentas.moviles.quitaTodos(id)
	if err != nil {
		g.log.Error("móviles con la app", "err", err)
		return
	}
	if n > 0 {
		g.audit.add("movil_quitado", "", map[string]string{"usuario": user, "cuantos": strconv.Itoa(n), "origen": origen})
		g.limpiaPushMoviles()
	}
}

// cierraMoviles cierra las sesiones que abrieron esos móviles. La de id keep, que es desde
// donde se quita, sigue sin él: quien está en ella acaba de dar el código.
func (g *gateway) cierraMoviles(user, keep string, now time.Time, ids ...string) int {
	return g.appSessions.repasa(now, func(s *session) bool {
		if s.User != user || s.Movil == "" || !slices.Contains(ids, s.Movil) {
			return false
		}
		if s.ID == keep && s.Hasta.IsZero() {
			s.Movil = ""
			return false
		}
		return true
	})
}

// saneaMoviles mira si el fichero se entiende, y lo dice una vez. Solo lo aparta quien va a
// unir uno: mientras esté, los móviles esperan (503) y restaurarlo de una copia los arregla;
// sin él son desconocidos, y la app borra lo suyo.
func (g *gateway) saneaMoviles(aparta bool) {
	s := g.cuentas.moviles
	_, _, err := s.lee()
	if err == nil {
		s.avisada.Store(false)
		return
	}
	if !s.avisada.Swap(true) {
		g.log.Error("móviles con la app: no se pueden leer", "err", err)
		if errors.Is(err, errMovilesRotos) {
			g.audit.add("moviles_rotos", "", nil)
		}
	}
	if aparta && errors.Is(err, errMovilesRotos) {
		if _, err := s.aparta(); err != nil {
			g.log.Error("móviles con la app", "err", err)
		}
	}
}

// repasoMoviles borra los que ya no valen y los que llevan 90 días sin usarse. Con
// cuentas.op tomado.
func (g *gateway) repasoMoviles(now time.Time) {
	s := g.cuentas.moviles
	g.saneaMoviles(false)
	m, _, err := s.lee()
	if err != nil {
		return
	}
	var sinUso time.Time // con el reloj adelantado se irían todos
	if s.fecha.firme(now) {
		sinUso = now.Add(-diasMovil)
	}
	viejo := func(x movil) bool { return x.Uso.Before(sinUso) }
	s.memoMu.Lock()
	hay := len(s.fuera) > 0
	s.memoMu.Unlock()
	for id, l := range m {
		_, si := g.muerto(id, l.atado())
		hay = hay || si || slices.ContainsFunc(l.Moviles, viejo)
	}
	if !hay {
		return
	}
	type baja struct{ user, origen string }
	bajas := map[baja]int{}
	err = s.cambia(func(m map[string]movilesDe) error {
		cs, _ := g.cuentas.lee()
		for id, l := range m {
			if user, si := g.muerto(id, l.atado()); si {
				bajas[baja{user, "la cuenta ha cambiado"}] += len(l.Moviles)
				delete(m, id)
				continue
			}
			antes := len(l.Moviles)
			l.Moviles = slices.DeleteFunc(l.Moviles, viejo)
			bajas[baja{cs[id].User, "90 días sin usarse"}] += antes - len(l.Moviles)
			m[id] = l
		}
		return nil
	})
	if err != nil {
		g.log.Error("móviles con la app", "err", err)
		return
	}
	for b, n := range bajas {
		if n > 0 {
			g.audit.add("movil_quitado", "", map[string]string{"usuario": b.user, "cuantos": strconv.Itoa(n), "origen": b.origen})
		}
	}
}

// sesionSinMovil es para el repaso de las sesiones: dice si la abrió un móvil que ya no está.
// Una que ha pasado por la versión anterior no dice cuál: también.
func (g *gateway) sesionSinMovil(sess *session, u appUser, e estadoCuenta) bool {
	if sess.Movil == "" {
		return sess.AMR == amrMovil
	}
	if e.err != nil {
		return false
	}
	list, err := g.cuentas.moviles.de(e, u)
	return err == nil && !slices.ContainsFunc(list, func(x movil) bool { return x.ID == sess.Movil })
}

// siguenMoviles va con siguenLlaves.
func (g *gateway) siguenMoviles(v visita, cred, fac string) string {
	if len(g.movilesDeCuenta(v)) == 0 {
		return ""
	}
	if err := g.cuentas.moviles.religa(v.Cuenta, credCuenta(v.usuario.Hash), v.f.id, cred, fac); err != nil {
		g.log.Error("móviles con la app", "err", err)
		return "No se ha podido guardar el cambio en tus móviles con la app: tendrás que unirlos otra vez."
	}
	return "Tus móviles con la app siguen unidos: si no conoces alguno, quítalo."
}

// ---- Mi cuenta ----

func (g *gateway) verMoviles(w http.ResponseWriter, r *http.Request, status int, aviso string, fallo error) {
	v, _ := g.visitaDe(r)
	d := &hub.Moviles{Marco: g.marco(r, "Móviles con la app"), SinCodigo: !v.Factor}
	now := g.clock()
	for _, m := range g.movilesDeCuenta(v) {
		d.Lista = append(d.Lista, hub.MovilVer{ID: m.ID, Nombre: m.Nombre, SO: m.SO, Alta: m.Alta.In(madrid).Format("02/01/2006"), Uso: usadaHace(m.Uso, now)})
	}
	if _, _, err := g.cuentas.moviles.lee(); err != nil && fallo == nil {
		fallo = errDe("Ahora mismo no se pueden leer. Si sigue así, une otra vez tu móvil: quita antes la cuenta en la app.")
	}
	d.Flash, d.Error = aviso, fallo
	g.pinta(w, r, status, kitHub(), "cuenta-moviles", d)
}

// quitaMiMovil es la acción device-remove.
func (g *gateway) quitaMiMovil(w http.ResponseWriter, r *http.Request, v visita) {
	id, now := r.PostFormValue("id"), g.clock()
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	if !slices.ContainsFunc(g.movilesDeCuenta(v), func(m movil) bool { return m.ID == id }) {
		g.verMoviles(w, r, http.StatusNotFound, "", errDe("Ese móvil ya no está."))
		return
	}
	if err := g.bajaMovil(r, v.User, id, v.Ses.ID, now); err != nil {
		g.verMoviles(w, r, http.StatusInternalServerError, "", errDe("No se ha podido guardar: mira si el servidor tiene espacio libre. El móvil ya no abre nada y se volverá a intentar, pero si el servidor se reinicia antes valdría otra vez."))
		return
	}
	g.verMoviles(w, r, http.StatusOK, "Móvil quitado. Se han cerrado las sesiones que había abierto.", nil)
}

// bajaMovil quita uno, con sus tokens, sus sesiones y sus avisos. Con cuentas.op tomado.
func (g *gateway) bajaMovil(r *http.Request, user, id, keep string, now time.Time) error {
	err := g.cuentas.moviles.quita(id)
	if err != nil {
		g.log.Error("móviles con la app", "err", err)
	}
	g.cierraMoviles(user, keep, now, id)
	g.limpiaPushMoviles()
	g.audit.add("movil_quitado", clientIP(r), map[string]string{"usuario": user})
	return err
}

// textoCorto limpia algo que dice el móvil de sí mismo.
func textoCorto(s string, n int) string {
	s = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) || c == unicode.ReplacementChar {
			return ' '
		}
		return c
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		s = strings.TrimSpace(string(r[:n]))
	}
	return s
}
