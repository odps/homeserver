package gateway

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"homeserver/internal/gateway/hub"
	"homeserver/platform/llave"
	"homeserver/platform/statefile"
)

// Las llaves de acceso de las cuentas (passkeys): una puerta más, nunca la única. Una
// cuenta sin código de verificación no puede tener. Lo que manda el navegador lo comprueba
// platform/llave; aquí está de quién son, dónde se guardan y cuándo dejan de valer.
//
// Van en state/llaves.json, aparte de gateway-accounts.json: la versión 4c reescribe ese y
// tira los campos que no conoce.

const (
	maxLlaves  = 10 // por cuenta
	maxUsos    = 20 // entradas y confirmaciones de una cuenta con llave, por ventana
	llavesSeal = "gateway/llaves"

	// Los formularios que repite repiteConCodigo llevan la llave en su propio campo, como
	// campoCodigo.
	campoLlave = "_llave"

	paraEntrar    = "entrar"
	paraConfirmar = "confirmar"
	paraAlta      = "alta"

	llaveNoEntra    = "Esa llave de acceso no vale aquí. Entra con tu contraseña."
	llaveNoConfirma = "Esa llave de acceso no vale aquí. Usa el código."
	llavePuesta     = "Llave añadida. La próxima vez, pulsa «Entrar con llave de acceso»."
	llaveHuerfana   = " No se ha añadido, y la que ha creado tu dispositivo no sirve: bórrala de él."

	// Dos motivos de llaveBuena que se tratan aparte.
	noSeEntiende = "no se entiende"
	demasiadas   = "demasiadas"

	// maxCuerpoLlave es lo que puede medir un formulario con una: la de una clave RSA con
	// un id de los más largos no llega a la mitad.
	maxCuerpoLlave = 16 << 10
)

// llaveGuardada es una llave de una cuenta. Corto es su id para las páginas, las sesiones y
// los formularios: el de verdad no sale de aquí más que hacia el navegador que la usa.
type llaveGuardada struct {
	llave.Llave
	Corto  string    `json:"corto"`
	Nombre string    `json:"nombre"`
	Alta   time.Time `json:"alta"`
	Uso    time.Time `json:"uso,omitzero"`
}

// llavero son las de una cuenta, por su id. Lleva la contraseña y el código que tenía (sus
// huellas): si ya no son los de ahora, y no los ha cambiado ella misma en Mi cuenta
// (religa), no vale ninguna. Así caen también con lo que se haga desde la 4c, que no sabe
// que existen, y con un cambio que se queda a medias.
type llavero struct {
	Cred   string          `json:"cred"`
	Fac    string          `json:"fac"`
	Llaves []llaveGuardada `json:"llaves"`
}

func (l llavero) vale(cred, fac string) bool { return fac != "" && l.Fac == fac && l.Cred == cred }

var (
	errLlavesRotas = errors.New("el fichero de las llaves de acceso no se entiende")
	errSinEsaLlave = errDe("Esa llave ya no está.")
	errLlavesLleno = errDe("No caben más llaves de acceso. Quita una que ya no uses.")
	errLlaveYaEsta = errDe("Esa llave de acceso ya está dada de alta.")
)

// usoLlave es el último uso en esta ejecución: el contador de firmas y cuándo.
type usoLlave struct {
	cuenta   uint32
	uso      time.Time
	guardado bool
}

type llaveStore struct {
	f  ficheroSellado
	mu sync.Mutex // cambios

	leidoMu sync.Mutex
	m       map[string]llavero // compartido: no se modifica
	mod     time.Time
	size    int64

	// Lo que vale aunque el disco esté lleno.
	memoMu sync.Mutex
	usos   map[string]usoLlave // por Corto
	fuera  map[string]string   // las quitadas que siguen en el fichero: Corto y cuenta

	avisada atomic.Bool // ya se ha dicho que no se puede leer

	retos   *llave.Retos
	red     *backoff // llaves malas, por red y, al confirmar, por sesión
	buenas  *limiter // las que sí valen, por cuenta
	nuevas  *limiter // altas, por cuenta
	apuntes *limiter // para no apuntar cada bloqueo
}

func newLlaveStore(state, env string) *llaveStore {
	return &llaveStore{
		f:    ficheroSellado{filepath.Join(state, "llaves.json"), llavesSeal, &cajaAvisos{dir: env}},
		usos: map[string]usoLlave{}, fuera: map[string]string{},
		retos: llave.NuevosRetos(), red: newBackoff(), buenas: newLimiter(maxUsos, loginWindow), nuevas: newLimiter(maxLlaves, loginWindow), apuntes: newLimiter(1, loginWindow),
	}
}

// ---- El fichero ----

// leeDisco lee el fichero entero, sin apartarlo si está mal. st nil: no está.
func (s *llaveStore) leeDisco() (m map[string]llavero, st fs.FileInfo, err error) {
	f, err := os.Open(s.f.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]llavero{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	if st, err = f.Stat(); err != nil {
		return nil, nil, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, err
	}
	if ok, err := s.f.descifra(b, &m); err != nil {
		return nil, nil, err
	} else if !ok || m == nil {
		return nil, nil, errLlavesRotas
	}
	return m, st, nil
}

// lee da lo que hay ahora, también lo que acabe de hacer la consola. hay dice si está el
// fichero: sin él no se sabe qué llaves había.
func (s *llaveStore) lee() (m map[string]llavero, hay bool, err error) {
	s.leidoMu.Lock()
	defer s.leidoMu.Unlock()
	st, err := os.Stat(s.f.path)
	if err == nil && s.m != nil && st.ModTime().Equal(s.mod) && st.Size() == s.size {
		return s.m, true, nil
	}
	s.m = nil
	m, st, err = s.leeDisco()
	if err != nil {
		return nil, false, err
	}
	if st != nil && time.Since(st.ModTime()) > recienEscrito { // leido.go
		s.m, s.mod, s.size = m, st.ModTime(), st.Size()
	}
	return m, st != nil, nil
}

// cambia relee el fichero con el candado que comparte con la consola, le pone lo que solo
// estaba en memoria, le pasa f y lo guarda.
func (s *llaveStore) cambia(f func(map[string]llavero) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	soltar, err := statefile.Lock(candado(s.f.path))
	if err != nil {
		return err
	}
	defer soltar()
	m, _, err := s.leeDisco()
	if err != nil {
		return err
	}
	usos, fuera := s.vuelca(m)
	if err := f(m); err != nil {
		return err
	}
	s.leidoMu.Lock()
	s.m = nil
	err = s.f.guarda(m)
	s.leidoMu.Unlock()
	if err != nil {
		return err
	}
	s.guardado(m, usos, fuera)
	return nil
}

// vuelca pone en m los usos y las bajas que no han llegado al disco.
func (s *llaveStore) vuelca(m map[string]llavero) (usos map[string]usoLlave, fuera map[string]string) {
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	usos, fuera = maps.Clone(s.usos), maps.Clone(s.fuera)
	for id, l := range m {
		l.Llaves = slices.DeleteFunc(l.Llaves, func(k llaveGuardada) bool { _, no := fuera[k.Corto]; return no })
		for i := range l.Llaves {
			l.Llaves[i].alDia(usos)
		}
		m[id] = l
	}
	return usos, fuera
}

// guardado olvida lo que ya está en el disco.
func (s *llaveStore) guardado(m map[string]llavero, usos map[string]usoLlave, fuera map[string]string) {
	estan := map[string]bool{}
	for _, l := range m {
		for _, k := range l.Llaves {
			estan[k.Corto] = true
		}
	}
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	for corto := range fuera {
		delete(s.fuera, corto)
	}
	for corto, u := range usos {
		if !estan[corto] {
			delete(s.usos, corto)
		} else if s.usos[corto] == u {
			// Se queda en memoria: quien estuviera comprobando otra firma con lo leído
			// antes tiene que ver este contador.
			u.guardado = true
			s.usos[corto] = u
		}
	}
}

func (k *llaveGuardada) alDia(usos map[string]usoLlave) {
	if u, ok := usos[k.Corto]; ok {
		k.Cuenta = max(k.Cuenta, u.cuenta)
		if u.uso.After(k.Uso) {
			k.Uso = u.uso
		}
	}
}

// pendiente dice si hay algo en memoria que no está en el disco.
func (s *llaveStore) pendiente() bool {
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	for _, u := range s.usos {
		if !u.guardado {
			return true
		}
	}
	return len(s.fuera) > 0
}

// aparta quita de en medio un fichero que no se entiende. Lo vuelve a mirar con el candado
// puesto: puede que ya lo haya arreglado otro.
func (s *llaveStore) aparta() (apartado bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	soltar, err := statefile.Lock(candado(s.f.path))
	if err != nil {
		return false, err
	}
	defer soltar()
	if _, _, err := s.leeDisco(); !errors.Is(err, errLlavesRotas) {
		return false, err
	}
	s.leidoMu.Lock()
	defer s.leidoMu.Unlock()
	s.m = nil
	_, err = statefile.Aside(s.f.path)
	return err == nil, err
}

// de son las llaves de una cuenta que valen ahora. Es una copia, con los últimos usos.
func (s *llaveStore) de(e estadoCuenta, u appUser) ([]llaveGuardada, error) {
	m, _, err := s.lee()
	if err != nil {
		return nil, err
	}
	l, ok := m[e.id]
	if e.err != nil || e.id == "" || !ok || !l.vale(credCuenta(u.Hash), e.f.id) {
		return nil, nil
	}
	s.memoMu.Lock()
	defer s.memoMu.Unlock()
	var out []llaveGuardada
	for _, k := range l.Llaves {
		if _, no := s.fuera[k.Corto]; !no {
			k.alDia(s.usos)
			out = append(out, k)
		}
	}
	return out, nil
}

// pon da de alta una llave. La misma no está dos veces, ni en dos cuentas. Si ya hay otra
// con ese nombre, lleva un número: hay que saber cuál se quita.
func (s *llaveStore) pon(id, cred, fac string, n llaveGuardada) error {
	return s.cambia(func(m map[string]llavero) error {
		for _, l := range m {
			if slices.ContainsFunc(l.Llaves, func(k llaveGuardada) bool { return bytes.Equal(k.ID, n.ID) }) {
				return errLlaveYaEsta
			}
		}
		l := m[id]
		if !l.vale(cred, fac) {
			l = llavero{Cred: cred, Fac: fac}
		}
		if len(l.Llaves) >= maxLlaves {
			return errLlavesLleno
		}
		nombre := n.Nombre
		for i := 2; slices.ContainsFunc(l.Llaves, func(k llaveGuardada) bool { return k.Nombre == n.Nombre }); i++ {
			n.Nombre = fmt.Sprintf("%s (%d)", nombre, i)
		}
		l.Llaves = append(l.Llaves, n)
		m[id] = l
		return nil
	})
}

// usa apunta que se ha entrado con una llave, y dice si el contador sigue valiendo: de dos
// firmas a la vez, la que llega tarde con un contador más bajo, no. Con el disco lleno
// queda en memoria, que hay que poder entrar a hacer sitio.
func (s *llaveStore) usa(corto string, cuenta uint32, now time.Time) (ok bool, err error) {
	s.memoMu.Lock()
	if antes, hay := s.usos[corto]; hay && (antes.cuenta > 0 || cuenta > 0) && cuenta <= antes.cuenta {
		s.memoMu.Unlock()
		return false, nil
	}
	s.usos[corto] = usoLlave{cuenta: cuenta, uso: now.UTC()}
	s.memoMu.Unlock()
	return true, s.cambia(func(map[string]llavero) error { return nil })
}

// quita una llave de una cuenta. Deja de valer aunque no se pueda guardar.
func (s *llaveStore) quita(id, corto string) error {
	s.memoMu.Lock()
	s.fuera[corto] = id
	s.memoMu.Unlock()
	return s.cambia(func(map[string]llavero) error { return nil }) // la quita vuelca
}

// quitaTodas quita las de una cuenta y dice cuántas había.
func (s *llaveStore) quitaTodas(id string) (n int, err error) {
	m, _, err := s.lee()
	if err != nil || id == "" {
		return 0, err
	}
	if _, ok := m[id]; !ok {
		return 0, nil
	}
	return n, s.cambia(func(m map[string]llavero) error {
		n = len(m[id].Llaves)
		delete(m, id)
		return nil
	})
}

// religa deja que sigan valiendo tras cambiar la propia persona su contraseña o su código.
// Solo si valían con los de antes.
func (s *llaveStore) religa(id, cred, fac, credNueva, facNuevo string) error {
	m, _, err := s.lee()
	if l, ok := m[id]; err != nil || !ok || !l.vale(cred, fac) {
		return err
	}
	return s.cambia(func(m map[string]llavero) error {
		if l, ok := m[id]; ok && l.vale(cred, fac) {
			l.Cred, l.Fac = credNueva, facNuevo
			m[id] = l
		}
		return nil
	})
}

// ---- Que no quede ninguna que no deba ----

// quitaLlaves quita las de una cuenta que se ha quedado sin código o que ha recuperado otro
// por ella. Si no se puede guardar, tampoco valen (llavero), y las borra el repaso.
func (g *gateway) quitaLlaves(id, user, origen string) {
	n, err := g.cuentas.llaves.quitaTodas(id)
	if err != nil {
		g.log.Error("llaves de acceso", "err", err)
		return
	}
	if n > 0 {
		g.audit.add("llave_quitada", "", map[string]string{"usuario": user, "cuantas": strconv.Itoa(n), "origen": origen})
	}
}

// saneaLlaves aparta el fichero si no se entiende, y lo dice una vez.
func (g *gateway) saneaLlaves() {
	s := g.cuentas.llaves
	_, _, err := s.lee()
	if err == nil {
		s.avisada.Store(false)
		return
	}
	apartado := false
	if errors.Is(err, errLlavesRotas) {
		var errA error
		if apartado, errA = s.aparta(); errA == nil && !apartado {
			return // lo ha hecho otro
		}
	}
	if apartado || !s.avisada.Swap(true) {
		g.log.Error("llaves de acceso: no se pueden leer; se entra con contraseña y código", "err", err, "apartado", apartado)
		if errors.Is(err, errLlavesRotas) {
			g.audit.add("llaves_rotas", "", nil)
		}
	}
	if apartado {
		s.avisada.Store(false)
	}
}

// muerto dice si las llaves guardadas para ese id ya no son de nadie, y de quién eran. Si no
// se sabe, no.
func (g *gateway) muerto(id string, l llavero) (user string, si bool) {
	users, hay, err := g.users.todas()
	if err != nil || !hay {
		return "", false
	}
	m, err := g.cuentas.lee()
	if err != nil {
		return "", false
	}
	c, ok := m[id]
	if !ok || id == clavePanel || !c.Deleted.IsZero() {
		return c.User, true
	}
	u, ok := users[c.User]
	if !ok || !u.Created.Equal(c.Created) {
		return c.User, true
	}
	f := g.cuentas.factorDe(id, c)
	if f.clave == clavePanel && f.id == "" { // gateway.env no se ha podido leer nunca
		return "", false
	}
	return c.User, !l.vale(credCuenta(u.Hash), f.id)
}

// repasoLlaves borra las que ya no valen, lo haya cambiado quien lo haya cambiado, y lleva
// al disco lo que no se pudo. Con cuentas.op tomado.
func (g *gateway) repasoLlaves() {
	s := g.cuentas.llaves
	g.saneaLlaves()
	m, _, err := s.lee()
	if err != nil {
		return
	}
	hay := s.pendiente()
	for id, l := range m {
		_, si := g.muerto(id, l)
		hay = hay || si
	}
	if !hay {
		return
	}
	quitadas := map[string]int{}
	err = s.cambia(func(m map[string]llavero) error {
		for id, l := range m {
			if user, si := g.muerto(id, l); si {
				quitadas[user] += len(l.Llaves)
				delete(m, id)
			}
		}
		return nil
	})
	if err != nil {
		g.log.Error("llaves de acceso", "err", err)
		return
	}
	for user, n := range quitadas {
		if n == 0 {
			continue
		}
		d := map[string]string{"cuantas": strconv.Itoa(n), "origen": "la cuenta ha cambiado"}
		if user != "" {
			d["usuario"] = user
		}
		g.audit.add("llave_quitada", "", d)
	}
}

// llavesDeSesion es para el repaso de las sesiones: dice si hay que cerrar una porque la
// llave con la que se abrió ya no está. Lee el fichero la primera vez que hace falta, con
// las sesiones ya paradas: una que se dé de alta y entre ahora no parece quitada.
func (g *gateway) llavesDeSesion() func(*session, appUser, estadoCuenta) bool {
	var hay, leidas bool
	var err error
	return func(sess *session, u appUser, e estadoCuenta) bool {
		if sess.Llave == "" || e.err != nil {
			return false
		}
		if !leidas {
			_, hay, err = g.cuentas.llaves.lee()
			leidas = true
		}
		if err != nil {
			return false
		}
		if !hay { // el fichero se apartó o falta: no se sabe si la han quitado
			sess.Llave = ""
			return false
		}
		list, errDe := g.cuentas.llaves.de(e, u)
		return errDe == nil && !slices.ContainsFunc(list, func(k llaveGuardada) bool { return k.Corto == sess.Llave })
	}
}

// ---- Desde dónde ----

func rpDe(r *http.Request) string { return strings.ToLower(hostDe(r)) }

// sitioDe es desde dónde se usa una llave en esta petición. Funnel siempre es https; por
// http solo se prueba, y solo en localhost. El puerto no sale de Host, que lo escribe quien
// pide: es el que publica la pasarela. Así, lo firmado en una página de otro puerto del mismo
// host, que comparte las llaves, no vale aquí.
func (g *gateway) sitioDe(r *http.Request) llave.Sitio {
	rp := rpDe(r)
	if rp == "localhost" {
		return llave.Sitio{RP: rp, Origen: "http://" + strings.ToLower(r.Host)}
	}
	origen := "https://" + rp
	if a := g.apps[siteApp(r)]; a.Site != nil && a.Site.PublicPort != 443 { // el 443 no se escribe
		origen += ":" + strconv.Itoa(a.Site.PublicPort)
	}
	return llave.Sitio{RP: rp, Origen: origen}
}

// hayLlaves dice si se enseña el botón de entrar con una: hay alguna, sea de quien sea.
func (g *gateway) hayLlaves(r *http.Request) bool {
	m, _, _ := g.cuentas.llaves.lee()
	rp := rpDe(r)
	for _, l := range m {
		if slices.ContainsFunc(l.Llaves, func(k llaveGuardada) bool { return k.RP == rp }) {
			return true
		}
	}
	return false
}

// llavesDe son las de quien pide.
func (g *gateway) llavesDe(v visita) []llaveGuardada {
	if v.Ses == nil || v.rotas {
		return nil
	}
	list, err := g.cuentas.llaves.de(estadoCuenta{id: v.Cuenta, f: v.f}, v.usuario)
	if err != nil {
		g.log.Error("llaves de acceso", "err", err)
	}
	return list
}

// deAqui deja las que se pueden usar en esta dirección.
func deAqui(r *http.Request, list []llaveGuardada) []llaveGuardada {
	rp := rpDe(r)
	return slices.DeleteFunc(slices.Clone(list), func(k llaveGuardada) bool { return k.RP != rp })
}

// confirmaConLlave dice si a quien confirma se le ofrece su llave: la cuenta tiene alguna
// que vale aquí, y es su sesión la que se sube, no la del panel.
func (g *gateway) confirmaConLlave(r *http.Request, v visita, admin bool) bool {
	return (!admin || v.Vinculada) && len(deAqui(r, g.llavesDe(v))) > 0
}

// ---- Los retos ----

// usoReto es para qué vale un reto. Los de quien ya ha entrado son de su sesión, que sigue
// siendo la misma aunque cambie de cookie.
func usoReto(para string, s *session) string {
	if s == nil {
		return para
	}
	return para + "\x00" + s.ID
}

type (
	credReto struct {
		Tipo   string   `json:"type"`
		ID     string   `json:"id"`
		Medios []string `json:"transports,omitempty"`
	}
	usuarioReto struct {
		ID     string `json:"id"`
		Nombre string `json:"name"`
		Visto  string `json:"displayName"`
	}
	// retoLlave es lo que pide llave.js antes de llamar al navegador, con los nombres de la
	// norma y los bytes en base64url.
	retoLlave struct {
		Reto    string       `json:"challenge"`
		RP      string       `json:"rpId"`
		Permite []credReto   `json:"allowCredentials,omitempty"`
		Excluye []credReto   `json:"excludeCredentials,omitempty"`
		Usuario *usuarioReto `json:"user,omitempty"`
	}
)

func credsDe(list []llaveGuardada) (out []credReto) {
	for _, k := range list {
		out = append(out, credReto{"public-key", base64.RawURLEncoding.EncodeToString(k.ID), k.Medios})
	}
	return out
}

// reto es GET <base>/_reto?para=entrar|confirmar|alta. Darlos no guarda nada, y el de entrar
// no dice nada de ninguna cuenta.
func (g *gateway) reto(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	manda := func(status int, v any) {
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	no := func(status int, texto string) { manda(status, map[string]string{"error": texto}) }
	if !sameSite(r) {
		no(http.StatusForbidden, "origen no permitido")
		return
	}
	para, now, sitio := r.URL.Query().Get("para"), g.clock(), g.sitioDe(r)
	retos := g.cuentas.llaves.retos
	switch para {
	case paraEntrar:
		manda(http.StatusOK, retoLlave{Reto: retos.Da(usoReto(para, nil), now), RP: sitio.RP})
		return
	case paraConfirmar, paraAlta:
	default:
		no(http.StatusBadRequest, "petición no válida")
		return
	}
	v, _ := g.visitaDe(r)
	switch {
	case v.Ses == nil || r.Header.Get("Authorization") != "": // un token es de un programa
		no(http.StatusUnauthorized, "tu sesión se ha cerrado")
		return
	case v.rotas:
		no(http.StatusServiceUnavailable, rotasMal)
		return
	case !v.Factor:
		no(http.StatusConflict, "activa antes el código de verificación")
		return
	case para == paraAlta && !v.Reciente:
		no(http.StatusForbidden, "confirma otra vez que eres tú")
		return
	}
	list := g.llavesDe(v)
	// Antes de que el dispositivo cree una que luego no se podría guardar.
	switch {
	case para == paraAlta && len(list) >= maxLlaves:
		no(http.StatusConflict, "no caben más llaves de acceso: quita una que ya no uses")
		return
	case para == paraAlta && g.cuentas.llaves.nuevas.lleno(v.Cuenta, now):
		no(http.StatusTooManyRequests, "demasiados intentos")
		return
	}
	out := retoLlave{Reto: retos.Da(usoReto(para, v.Ses), now), RP: sitio.RP}
	if para == paraConfirmar {
		if out.Permite = credsDe(deAqui(r, list)); out.Permite == nil {
			no(http.StatusConflict, "no tienes llaves de acceso que valgan aquí")
			return
		}
	} else {
		out.Excluye = credsDe(list)
		out.Usuario = &usuarioReto{base64.RawURLEncoding.EncodeToString([]byte(v.Cuenta)), v.User, v.User}
	}
	manda(http.StatusOK, out)
}

// ---- Comprobar una ----

// llaveBuena comprueba lo que ha firmado el navegador. id es la cuenta que tiene que ser;
// vacío, la que diga la llave. Con motivo, no vale; user solo sale si la firma era buena.
func (g *gateway) llaveBuena(r *http.Request, respuesta, uso, id string, now time.Time) (p paso, user, motivo string) {
	f, err := llave.LeeFirma([]byte(respuesta), g.sitioDe(r))
	if err != nil {
		return p, "", noSeEntiende
	}
	switch suyo := string(f.Usuario); {
	case id == "":
		id = suyo
	case suyo != "" && suyo != id:
		return p, "", "no es de la cuenta"
	}
	m, err := g.cuentas.lee()
	c, ok := m[id]
	if err != nil || !ok || id == clavePanel || !c.Deleted.IsZero() {
		return p, "", "no es de una cuenta"
	}
	u, ok := g.users.get(c.User)
	if !ok || u.Disabled || !u.Created.Equal(c.Created) {
		return p, "", "no es de una cuenta"
	}
	e := estadoCuenta{id: id, c: c, f: g.cuentas.factorDe(id, c)}
	list, err := g.cuentas.llaves.de(e, u) // sin código, ninguna
	i := slices.IndexFunc(list, func(k llaveGuardada) bool { return bytes.Equal(k.ID, f.ID) })
	if err != nil || i < 0 {
		return p, "", "no es de una cuenta"
	}
	k := list[i]
	cuenta, err := f.Comprueba(k.Llave)
	if errors.Is(err, llave.ErrContador) {
		return p, c.User, "contador"
	}
	if err != nil {
		return p, "", "firma"
	}
	// Lo último, y una sola vez: solo quien tiene la llave gasta un reto.
	if !g.cuentas.llaves.retos.Gasta(f.Reto, uso, now) {
		return p, c.User, "reto"
	}
	// También las buenas tienen un tope: con el código se espera al siguiente, y con esto no.
	if !g.cuentas.llaves.buenas.reserve(id, now) {
		return p, c.User, demasiadas
	}
	ok, err = g.cuentas.llaves.usa(k.Corto, cuenta, now)
	if !ok {
		return p, c.User, "contador"
	}
	if err != nil { // vale en memoria, y lo guarda el repaso
		g.log.Error("llaves de acceso: el último uso", "err", err)
	}
	return paso{user: c.User, cred: credCuenta(u.Hash), f: e.f, llave: k.Corto}, c.User, ""
}

// sigueLlave dice si una cuenta tiene todavía esa llave. Se pregunta con cuentas.op tomado, y
// se abre la sesión sin soltarlo: si no, quien la quita a la vez no vería lo que abre.
func (g *gateway) sigueLlave(user, corto string) bool {
	u, ok := g.users.get(user)
	if !ok || u.Disabled {
		return false
	}
	list, err := g.cuentas.llaves.de(g.cuentas.de(user, u), u)
	return err == nil && slices.ContainsFunc(list, func(k llaveGuardada) bool { return k.Corto == corto })
}

// entraConLlave es POST <base>/_login con el campo llave. Lo que falla se contesta siempre
// igual, y tiene su propio freno: no gasta los intentos de contraseña ni de código de nadie.
func (g *gateway) entraConLlave(w http.ResponseWriter, r *http.Request, next string, now time.Time) {
	ip, s := clientIP(r), g.cuentas.llaves
	red := "red|" + ipKey(ip)
	if wait := s.red.reserve(red, now); wait > 0 {
		if s.apuntes.reserve(red, now) {
			g.audit.add("llave_bloqueada", ip, nil)
		}
		g.paginaEntrar(w, r, http.StatusTooManyRequests, next, "", tambien(tooMany(w, wait), "entra con tu contraseña"))
		return
	}
	p, user, motivo := g.llaveBuena(r, r.PostFormValue("llave"), usoReto(paraEntrar, nil), "", now)
	if motivo == "" {
		g.cuentas.op.Lock()
		defer g.cuentas.op.Unlock()
		if !g.sigueLlave(p.user, p.llave) {
			motivo = "quitada"
		}
	}
	if motivo != "" {
		g.llaveFallida(ip, user, motivo, red)
		status, mal := http.StatusUnauthorized, llaveNoEntra
		if motivo == demasiadas {
			status, mal = http.StatusTooManyRequests, tambien(tooMany(w, loginWindow), "entra con tu contraseña")
		}
		g.paginaEntrar(w, r, status, next, "", mal)
		return
	}
	s.red.forget(red)
	p.sitio, p.next = siteApp(r), next
	g.abreCuenta(w, r, p, amrLlave, now)
}

// tambien añade a un «prueba dentro de…» lo que se puede hacer ya.
func tambien(espera, otra string) string {
	return strings.TrimSuffix(espera, ".") + ", o " + otra + "."
}

// llaveFallida apunta una que no vale. En freno solo cuentan las que podrían haber valido:
// con basura no se acierta nada, y cualquiera frenaría con ella a los de su red.
func (g *gateway) llaveFallida(ip, user, motivo, freno string) {
	if motivo == noSeEntiende || motivo == demasiadas {
		g.cuentas.llaves.red.release(freno)
	}
	d := map[string]string{"motivo": motivo}
	if user != "" {
		d["usuario"] = user
	}
	g.audit.add("llave_fallida", ip, d)
}

// pruebaLlave es compruebaCodigo con una llave de esa cuenta.
func (g *gateway) pruebaLlave(w http.ResponseWriter, r *http.Request, v visita, respuesta string, now time.Time) (corto string, status int, mal string) {
	s, clave := g.cuentas.llaves, "sesion|"+v.Ses.ID
	if wait := s.red.reserve(clave, now); wait > 0 {
		return "", http.StatusTooManyRequests, tambien(tooMany(w, wait), "usa el código")
	}
	motivo := "sin código"
	var p paso
	var user string
	if v.Cuenta != "" && v.Factor && !v.rotas {
		p, user, motivo = g.llaveBuena(r, respuesta, usoReto(paraConfirmar, v.Ses), v.Cuenta, now)
	}
	if motivo != "" {
		g.llaveFallida(clientIP(r), user, motivo, clave)
		if motivo == demasiadas {
			return "", http.StatusTooManyRequests, tambien(tooMany(w, loginWindow), "usa el código")
		}
		return "", http.StatusUnauthorized, llaveNoConfirma
	}
	s.red.forget(clave)
	return p.llave, http.StatusOK, ""
}

// ---- Mi cuenta ----

func (g *gateway) verLlaves(w http.ResponseWriter, r *http.Request, status int, aviso string, fallo error) {
	v, _ := g.visitaDe(r)
	g.saneaLlaves()
	d := &hub.Llaves{Marco: g.marco(r, "Llaves de acceso"), SinCodigo: !v.Factor}
	now := g.clock()
	for _, k := range g.llavesDe(v) {
		l := hub.LlaveVer{ID: k.Corto, Nombre: k.Nombre, Alta: k.Alta.In(madrid).Format("02/01/2006"), Esta: k.Corto == v.Ses.Llave, Sincroniza: k.Sincroniza}
		if !k.Uso.IsZero() {
			l.Uso = usadaHace(k.Uso, now)
		}
		d.Lista = append(d.Lista, l)
	}
	d.Llena = len(d.Lista) >= maxLlaves
	d.Flash, d.Error = aviso, fallo
	g.pinta(w, r, status, kitHub(), "cuenta-llaves", d)
}

func usadaHace(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Hour:
		return "hace menos de una hora"
	case d < 24*time.Hour:
		return "hace " + strconv.Itoa(int(d.Hours())) + " h"
	case d < 48*time.Hour:
		return "hace 1 día"
	case d < 30*24*time.Hour:
		return "hace " + strconv.Itoa(int(d.Hours()/24)) + " días"
	}
	return "el " + t.In(madrid).Format("02/01/2006")
}

// ponLlave es la acción key-add. Quien llega ha confirmado hace poco (postCuenta).
func (g *gateway) ponLlave(w http.ResponseWriter, r *http.Request, v visita) {
	mal := func(status int, texto string) { g.verLlaves(w, r, status, "", errDe(texto)) }
	if !v.Factor {
		mal(http.StatusConflict, "Activa antes el código de verificación.")
		return
	}
	now, s := g.clock(), g.cuentas.llaves
	alta, err := llave.LeeAlta([]byte(r.PostFormValue("llave")), g.sitioDe(r))
	if err != nil {
		g.log.Info("llave de acceso nueva", "err", err)
		mal(http.StatusBadRequest, "El navegador no ha mandado una llave que valga. Prueba otra vez.")
		return
	}
	if !s.retos.Gasta(alta.Reto, usoReto(paraAlta, v.Ses), now) {
		// Al recargar la página de «Llave añadida» llega otra vez lo mismo, y ya está hecho.
		if slices.ContainsFunc(g.llavesDe(v), func(k llaveGuardada) bool {
			return bytes.Equal(k.ID, alta.ID) && bytes.Equal(k.Publica, alta.Publica)
		}) {
			g.verLlaves(w, r, http.StatusOK, llavePuesta, nil)
			return
		}
		mal(http.StatusBadRequest, caducado)
		return
	}
	g.saneaLlaves()
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	if !g.sigueIgual(r, v) {
		mal(http.StatusConflict, errEntretanto.Error()+llaveHuerfana)
		return
	}
	if !s.nuevas.reserve(v.Cuenta, now) {
		mal(http.StatusTooManyRequests, tooMany(w, loginWindow)+llaveHuerfana)
		return
	}
	n := llaveGuardada{Llave: alta.Llave, Corto: randomToken(6), Nombre: nombreLlave(alta.AAGUID, r.UserAgent()), Alta: now.UTC()}
	if err = s.pon(v.Cuenta, credCuenta(v.usuario.Hash), v.f.id, n); err != nil {
		s.nuevas.release(v.Cuenta)
	}
	switch {
	case errors.Is(err, errLlaveYaEsta), errors.Is(err, errLlavesLleno):
		g.verLlaves(w, r, http.StatusConflict, "", err)
		return
	case err != nil:
		g.log.Error("llaves de acceso", "err", err)
		mal(http.StatusInternalServerError, "No se ha podido guardar: mira si el servidor tiene espacio libre."+llaveHuerfana)
		return
	}
	g.audit.add("llave_nueva", clientIP(r), map[string]string{"usuario": v.User})
	g.verLlaves(w, r, http.StatusOK, llavePuesta, nil)
}

// sigueIgual dice si la sesión que pide sigue abierta y su cuenta tiene la contraseña y el
// código de la visita: pueden haber cambiado mientras se esperaba cuentas.op.
func (g *gateway) sigueIgual(r *http.Request, v visita) bool {
	c, err := r.Cookie(appCookie)
	if err != nil {
		return false
	}
	now := g.clock()
	sess, ok := g.appSessions.mira(c.Value, now)
	if !ok || sess.ID != v.Ses.ID {
		return false
	}
	ahora, ok := g.visitaCon(sess, now)
	return ok && !ahora.rotas && ahora.Cuenta == v.Cuenta && ahora.f.id == v.f.id && ahora.usuario.Hash == v.usuario.Hash
}

// quitaMiLlave es la acción key-remove: cierra lo que se abrió con ella, menos esta sesión.
func (g *gateway) quitaMiLlave(w http.ResponseWriter, r *http.Request, v visita) {
	corto, now := r.PostFormValue("id"), g.clock()
	g.cuentas.op.Lock()
	defer g.cuentas.op.Unlock()
	if !slices.ContainsFunc(g.llavesDe(v), func(k llaveGuardada) bool { return k.Corto == corto }) {
		g.verLlaves(w, r, http.StatusNotFound, "", errSinEsaLlave)
		return
	}
	err := g.cuentas.llaves.quita(v.Cuenta, corto)
	n := g.appSessions.cierraLlave(v.User, corto, v.Ses.ID, now)
	g.audit.add("llave_quitada", clientIP(r), map[string]string{"usuario": v.User})
	if err != nil {
		g.log.Error("llaves de acceso", "err", err)
		g.verLlaves(w, r, http.StatusInternalServerError, "", errDe("No se ha podido guardar: mira si el servidor tiene espacio libre. La llave ya no abre nada y se volverá a intentar, pero si el servidor se reinicia antes valdría otra vez."))
		return
	}
	aviso := "Llave quitada."
	if n > 0 {
		aviso += " Se han cerrado las demás sesiones donde se había usado."
	}
	g.verLlaves(w, r, http.StatusOK, aviso, nil)
}

// siguenLlaves ata las llaves a la contraseña y el código nuevos que acaba de poner su
// dueño, y da lo que hay que decirle; vacío, no tiene ninguna. Con cuentas.op tomado.
func (g *gateway) siguenLlaves(v visita, cred, fac string) string {
	if len(g.llavesDe(v)) == 0 {
		return ""
	}
	if err := g.cuentas.llaves.religa(v.Cuenta, credCuenta(v.usuario.Hash), v.f.id, cred, fac); err != nil {
		g.log.Error("llaves de acceso", "err", err)
		return "No se ha podido guardar el cambio en tus llaves de acceso y ya no valen: añádelas otra vez."
	}
	return "Tus llaves de acceso siguen valiendo: si no conoces alguna, quítala."
}

// gestores son los AAGUID de quien guarda casi todas, de la lista de la comunidad
// (github.com/passkeydeveloper/passkey-authenticator-aaguids). Solo es para el nombre: el
// dispositivo puede decir lo que quiera.
var gestores = map[string]string{
	"08987058-cadc-4b81-b6e1-30de50dcbe96": "Windows Hello",
	"9ddd1817-af5a-4672-a2b9-3e3dd95000a9": "Windows Hello",
	"6028b017-b1d4-4c02-b4b3-afcdafc96bb2": "Windows Hello",
	"ea9b8d66-4d01-1d21-3ce4-b6b48cb575d4": "Google",
	"fbfc3007-154e-4ecc-8c0b-6e020557d7bd": "iCloud",
	"dd4ec289-e01d-41c9-bb89-70fa845d4bf2": "iCloud",
	"bada5566-a7aa-401f-bd96-45619a55120d": "1Password",
	"d548826e-79b4-db40-a3d8-11116f7e8349": "Bitwarden",
	"53414d53-554e-4700-0000-000000000000": "Samsung",
}

func nombreLlave(aaguid, agent string) string {
	if g := gestores[aaguid]; g != "" {
		return fmt.Sprintf("%s, %s", g, aparato(agent))
	}
	return aparato(agent)
}

// como dice cómo se entró en una sesión, para «Dónde has entrado».
func (s *session) como() string {
	switch s.AMR {
	case amrLlave:
		return "con llave de acceso"
	case amrOTP:
		return "con código"
	case amrRec:
		return "con un código de recuperación"
	case amrPwd:
		return "solo con contraseña"
	}
	return "" // la abrió una versión anterior: no se sabe
}
