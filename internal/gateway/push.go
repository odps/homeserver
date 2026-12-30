package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"homeserver/platform/webpush"
)

// Los navegadores y los móviles con la app donde alguien ha activado los avisos. Por el
// servicio de su fabricante (Google, Mozilla, Microsoft, Apple) solo va el id del aviso,
// cifrado: lo que dice se baja de aquí, con la sesión de su cuenta (avisos_web.go) o con el
// token del móvil (api_hub.go).
//
// Una suscripción vale mientras valga lo que la autorizó: se quita al cerrar su sesión, al
// cambiar la contraseña y al desactivar o borrar la cuenta. Si la sesión caduca sola, se
// queda: el navegador dirá que hay un aviso, sin saber cuál.
//
// La de un móvil no tiene sesión y vale mientras valga él (moviles.go).

const (
	maxPush     = 10                  // por cuenta, entre navegadores y móviles
	maxCola     = 50                  // avisos esperando para uno
	plazoPush   = 10 * time.Second    // de todos los de una ronda juntos
	ttlPush     = 12 * time.Hour      // lo que lo guarda el servicio si el aparato está apagado
	diasPush    = 90 * 24 * time.Hour // sin recibir nada en este tiempo, se olvida
	entrePrueba = 10 * time.Second
)

type suscripcion struct {
	ID      string          `json:"id"`
	Dueno   duenoAvisos     `json:"dueno"`
	Sesion  string          `json:"sesion"`
	Disp    string          `json:"disp,omitempty"` // el navegador (dispDe): lo une a su cuenta si la sesión caduca
	Cred    string          `json:"cred"`           // la huella de la contraseña de entonces (credCuenta)
	Destino webpush.Destino `json:"destino"`
	Aparato string          `json:"aparato"`
	Creada  time.Time       `json:"creada"`
	Bien    time.Time       `json:"bien,omitzero"` // el último envío que ha ido bien
	Fallos  int             `json:"fallos,omitempty"`
	Espera  time.Time       `json:"espera,omitzero"` // hasta cuándo pide el servicio que no se le mande
	Cola    []enCola        `json:"cola,omitempty"`

	Movil   string    `json:"movil,omitempty"`  // el id del móvil con la app; vacío, es un navegador
	Enviado time.Time `json:"enviado,omitzero"` // a un móvil: el primero que aún no ha venido a mirar
}

// dispMovil va delante del id del móvil en Disp. Una versión anterior no guarda Movil, pero sí
// Disp: con él se recupera al volver (abre).
const dispMovil = "movil:"

type enCola struct {
	ID    string    `json:"id"` // el del aviso
	Desde time.Time `json:"desde"`
}

// baja es una suscripción que se ha quitado, y por qué.
type baja struct {
	suscripcion
	motivo string
}

type pushStore struct {
	f         ficheroSellado
	mu        sync.Mutex
	abierta   bool
	pendiente bool
	apartada  bool
	vistos    map[string]bool                 // avisos que ya han pasado por la cola
	mostrados map[string]map[string]time.Time // por móvil, los avisos que se le han mandado y cuándo; solo en memoria
	subs      []suscripcion
	pruebas   *limiter

	dir  string // donde está la clave VAPID
	emMu sync.Mutex
	em   *webpush.Emisor
}

func nuevoPush(path, dir string, caja *cajaAvisos) *pushStore {
	return &pushStore{f: ficheroSellado{path, pushSeal, caja}, dir: dir, vistos: map[string]bool{}, mostrados: map[string]map[string]time.Time{}, pruebas: newLimiter(1, entrePrueba)}
}

// emisor abre la clave de env/vapid.key la primera vez que alguien mira los avisos, y no
// antes: quien no los use no tiene clave.
func (p *pushStore) emisor() (*webpush.Emisor, error) {
	p.emMu.Lock()
	defer p.emMu.Unlock()
	if p.em == nil {
		em, err := webpush.Abre(p.dir)
		if err != nil {
			return nil, err
		}
		p.em = em
	}
	return p.em, nil
}

// abre lee el fichero la primera vez. Con mu tomado.
func (p *pushStore) abre() error {
	if p.abierta {
		return nil
	}
	var subs []suscripcion
	if err := p.f.lee(&subs); errors.Is(err, errApartado) {
		subs, p.apartada = nil, true
	} else if err != nil {
		return err
	}
	for i := range subs {
		if id, ok := strings.CutPrefix(subs[i].Disp, dispMovil); ok {
			subs[i].Movil = id
		}
	}
	p.subs, p.abierta = subs, true
	return nil
}

// guarda escribe si hay algo que escribir. Con mu tomado.
func (p *pushStore) guarda(cambiado bool) error {
	if !cambiado && !p.pendiente {
		return nil
	}
	err := p.f.guarda(p.subs)
	p.pendiente = err != nil
	return err
}

// alta apunta un navegador. La misma dirección es el mismo navegador, aunque antes entrara
// otra persona; y una sesión, o un móvil, no está en dos. Si no se puede guardar, queda como
// estaba.
func (p *pushStore) alta(n suscripcion, now time.Time) (id string, nueva bool, fuera []baja, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return "", false, nil, err
	}
	if n.Movil != "" {
		n.Disp = dispMovil + n.Movil
		if i := slices.IndexFunc(p.subs, func(s suscripcion) bool {
			return s.Movil == n.Movil && s.Dueno.es(n.Dueno) && s.Destino == n.Destino
		}); i >= 0 {
			return p.subs[i].ID, false, nil, p.guarda(false)
		}
	}
	antes := slices.Clone(p.subs)
	n.ID, n.Creada, nueva = randomToken(6), now, true
	p.subs = slices.DeleteFunc(p.subs, func(s suscripcion) bool {
		suya := s.Dueno.es(n.Dueno)
		switch {
		case s.Destino.Endpoint == n.Destino.Endpoint && suya:
			n.ID, n.Creada, n.Bien, n.Cola, nueva = s.ID, s.Creada, s.Bien, s.Cola, false
			return true
		case s.Destino.Endpoint == n.Destino.Endpoint:
			fuera = append(fuera, baja{s, "ahora es de otra cuenta"})
			return true
		case suya && s.Sesion == n.Sesion && s.Movil == n.Movil:
			n.Cola = append(n.Cola, s.Cola...) // lo que esperaba aún no lo ha visto
			fuera = append(fuera, baja{s, "sustituida"})
			return true
		}
		return false
	})
	for p.cuantas(n.Dueno) >= maxPush {
		vieja := -1
		for i, s := range p.subs {
			if s.Dueno.es(n.Dueno) && (vieja < 0 || s.uso().Before(p.subs[vieja].uso())) {
				vieja = i
			}
		}
		fuera = append(fuera, baja{p.subs[vieja], "demasiados dispositivos"})
		p.subs = slices.Delete(p.subs, vieja, vieja+1)
	}
	p.subs = append(p.subs, n)
	if err := p.guarda(true); err != nil {
		p.subs = antes
		return "", false, nil, err
	}
	return n.ID, nueva, fuera, nil
}

// uso es la última vez que se supo que ese dispositivo estaba.
func (s suscripcion) uso() time.Time {
	if s.Bien.After(s.Creada) {
		return s.Bien
	}
	return s.Creada
}

func (p *pushStore) cuantas(d duenoAvisos) (n int) {
	for _, s := range p.subs {
		if s.Dueno.es(d) {
			n++
		}
	}
	return n
}

// quita las que diga por qué (vacío, se queda) y las devuelve.
func (p *pushStore) quita(porQue func(suscripcion) string) (fuera []baja, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return nil, err
	}
	p.subs = slices.DeleteFunc(p.subs, func(s suscripcion) bool {
		m := porQue(s)
		if m != "" {
			fuera = append(fuera, baja{s, m})
		}
		return m != ""
	})
	return fuera, p.guarda(len(fuera) > 0)
}

// de da las de una cuenta, de la más nueva a la más vieja.
func (p *pushStore) de(d duenoAvisos) ([]suscripcion, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return nil, err
	}
	var out []suscripcion
	for _, s := range slices.Backward(p.subs) {
		if s.Dueno.es(d) {
			out = append(out, s)
		}
	}
	return out, nil
}

// moviles son los ids de los móviles que hay.
func (p *pushStore) moviles() (ids []string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return nil, err
	}
	for _, s := range p.subs {
		if s.Movil != "" {
			ids = append(ids, s.Movil)
		}
	}
	return ids, nil
}

// deMovil da la de un móvil.
func (p *pushStore) deMovil(id string) (suscripcion, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return suscripcion{}, false, err
	}
	i := slices.IndexFunc(p.subs, func(s suscripcion) bool { return id != "" && s.Movil == id })
	if i < 0 {
		return suscripcion{}, false, nil
	}
	return p.subs[i], true, nil
}

// diaPush es hasta cuándo se cuenta lo que tarda en venir un móvil al que se le ha mandado algo,
// y hasta cuándo se le dice que un aviso suyo se ha leído en otro sitio.
const diaPush = 24 * time.Hour

// confirma apunta que un móvil ha venido a mirar y dice cuánto ha tardado, si se le había
// mandado algo.
func (p *pushStore) confirma(movil string, now time.Time) (tardanza time.Duration, si bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.abre() != nil {
		return 0, false
	}
	for i := range p.subs {
		if s := &p.subs[i]; s.Movil == movil && !s.Enviado.IsZero() {
			tardanza = now.Sub(s.Enviado)
			s.Enviado, p.pendiente = time.Time{}, true
			return tardanza, tardanza >= 0 && tardanza < diaPush
		}
	}
	return 0, false
}

// reencola deja otra vez en la cola avisos que ya pasaron por ella: vuelven de estar
// pospuestos. El plazo para mandarlos empieza ahora. dentro, como en encola.
func (p *pushStore) reencola(list []porGuardar, now time.Time) (dentro bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return false, err
	}
	cambiado := false
	for _, a := range list {
		for i := range p.subs {
			if s := &p.subs[i]; s.Dueno.es(a.Dueno) {
				cola := slices.DeleteFunc(slices.Clone(s.Cola), func(c enCola) bool { return c.ID == a.Aviso.ID })
				cola = append(cola, enCola{a.Aviso.ID, now})
				s.Cola, cambiado = cola[max(0, len(cola)-maxCola):], true
			}
		}
	}
	return true, p.guarda(cambiado)
}

// encola deja avisos para los dispositivos de sus cuentas. Uno que ya ha pasado no vuelve.
// dentro dice si están en la cola, aunque el disco no haya podido (err).
func (p *pushStore) encola(list []porGuardar, now time.Time) (dentro bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return false, err
	}
	cambiado := false
	for _, a := range list {
		if p.vistos[a.Aviso.ID] {
			continue
		}
		if len(p.vistos) > 5000 {
			clear(p.vistos)
		}
		p.vistos[a.Aviso.ID] = true
		for i := range p.subs {
			s := &p.subs[i]
			if !s.Dueno.es(a.Dueno) || slices.ContainsFunc(s.Cola, func(c enCola) bool { return c.ID == a.Aviso.ID }) {
				continue
			}
			cola := append(slices.Clone(s.Cola), enCola{a.Aviso.ID, now})
			s.Cola, cambiado = cola[max(0, len(cola)-maxCola):], true
		}
	}
	return true, p.guarda(cambiado)
}

// enMovil son los avisos mandados a un móvil hace poco: su notificación puede seguir puesta.
func (p *pushStore) enMovil(movil string, now time.Time) (ids []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, t := range p.mostrados[movil] {
		if d := now.Sub(t); d < 0 || d >= diaPush {
			delete(p.mostrados[movil], id)
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// olvida los que ese móvil ya sabe que están leídos.
func (p *pushStore) olvida(movil string, ids []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, id := range ids {
		delete(p.mostrados[movil], id)
	}
}

// toca da las que tienen algo que recibir, o quizá que quitar, y no están esperando.
func (p *pushStore) toca(now time.Time) (out []suscripcion, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return nil, err
	}
	for _, s := range p.subs {
		// Una espera de más de un día es de cuando el reloj iba adelantado.
		if (len(s.Cola) > 0 || len(p.mostrados[s.Movil]) > 0) && (!now.Before(s.Espera) || s.Espera.Sub(now) > 24*time.Hour) {
			s.Cola = slices.Clone(s.Cola)
			out = append(out, s)
		}
	}
	return out, nil
}

// resultado apunta cómo ha ido un envío; hecho es el aviso que ya no hay que mandar.
func (p *pushStore) resultado(id, hecho string, enviado bool, err error, now time.Time) (fuera []baja) {
	p.mu.Lock()
	defer p.mu.Unlock()
	i := slices.IndexFunc(p.subs, func(s suscripcion) bool { return s.ID == id })
	if i < 0 { // la han quitado mientras tanto
		return nil
	}
	s := &p.subs[i]
	if errors.Is(err, webpush.ErrBaja) {
		fuera = []baja{{*s, "el dispositivo ya no la tiene"}}
		p.subs = slices.Delete(p.subs, i, i+1)
		p.pendiente = true
		return fuera
	}
	p.pendiente = true // lo escribe apunta, una vez por ronda
	if err != nil {
		s.Fallos++
		var espera *webpush.ErrEspera
		if errors.As(err, &espera) && espera.Hasta > 0 {
			s.Espera = now.Add(espera.Hasta)
		}
		return nil
	}
	s.Cola = slices.DeleteFunc(slices.Clone(s.Cola), func(c enCola) bool { return c.ID == hecho })
	if enviado {
		s.Bien, s.Fallos, s.Espera = now, 0, time.Time{}
		if s.Movil != "" {
			if p.mostrados[s.Movil] == nil {
				p.mostrados[s.Movil] = map[string]time.Time{}
			}
			p.mostrados[s.Movil][hecho] = now
		}
		if d := now.Sub(s.Enviado); s.Movil != "" && (d < 0 || d >= diaPush) { // también a cero
			s.Enviado = now
		}
	}
	return nil
}

// apunta escribe lo que haya cambiado.
func (p *pushStore) apunta() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.guarda(false)
}

// reata pasa a una sesión recién abierta las suscripciones que diga suya: las de la sesión
// de antes en ese navegador.
func (p *pushStore) reata(nueva string, suya func(suscripcion) bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return err
	}
	cambiado := false
	for i := range p.subs {
		if suya(p.subs[i]) {
			p.subs[i].Sesion, cambiado = nueva, true
		}
	}
	return p.guarda(cambiado)
}

func (p *pushStore) tomaApartada() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	si := p.apartada
	p.apartada = false
	return si
}

// ---- La pasarela ----

// quitaPush quita suscripciones y lo apunta en la auditoría, sin su dirección.
func (g *gateway) quitaPush(porQue func(suscripcion) string) (n int) {
	if g.alerts == nil {
		return 0
	}
	fuera, err := g.alerts.push.quita(porQue)
	if err != nil {
		g.log.Error("suscripciones de avisos", "err", err)
	}
	g.apuntaBajas(fuera)
	return len(fuera)
}

func (g *gateway) apuntaBajas(fuera []baja) {
	for _, b := range fuera {
		g.audit.add("push_baja", "", map[string]string{"usuario": b.Dueno.User, "aparato": b.Aparato, "motivo": b.motivo})
	}
}

// alCerrarSesion quita las de las sesiones que se cierran y, de paso, las que ya no valen:
// lo que cierra sesiones suele ser también un cambio de la cuenta.
func (g *gateway) alCerrarSesion(ids []string) {
	g.quitaPush(func(s suscripcion) string {
		if s.Movil == "" && slices.Contains(ids, s.Sesion) {
			return "sesión cerrada"
		}
		return ""
	})
	g.limpiaPush(time.Time{})
}

// entraPush une a la sesión recién abierta los avisos de ese navegador: volver a entrar no
// es salir. vieja es la sesión que había, vacía si ha caducado, y disp el navegador. Si
// antes entraba otra persona, los suyos se quitan, como cuando su sesión sigue abierta.
func (g *gateway) entraPush(user, vieja, disp, nueva string) {
	d, ok := g.duenoAvisos(user)
	if g.alerts == nil || !ok {
		return
	}
	esta := func(s suscripcion) bool { return disp != "" && s.Disp == disp || vieja != "" && s.Sesion == vieja }
	if err := g.alerts.push.reata(nueva, func(s suscripcion) bool { return s.Dueno.es(d) && esta(s) }); err != nil {
		g.log.Error("suscripciones de avisos", "err", err)
	}
	g.quitaPush(func(s suscripcion) string {
		if !s.Dueno.es(d) && esta(s) {
			return "ha entrado otra cuenta"
		}
		return ""
	})
}

// limpiaPush quita las que su cuenta ya no autoriza, haya cambiado desde donde haya cambiado
// (también la consola), y las que no han recibido nada desde sinUso; con la fecha a cero,
// ninguna por eso.
func (g *gateway) limpiaPush(sinUso time.Time) {
	if g.alerts == nil {
		return
	}
	users, hay, err := g.users.todas()
	if err != nil || !hay {
		return
	}
	g.quitaPush(func(s suscripcion) string {
		u, ok := users[s.Dueno.User]
		switch {
		case !ok || !u.Created.Equal(s.Dueno.Desde):
			return "cuenta borrada"
		case u.Disabled:
			return "cuenta desactivada"
		case s.Movil != "": // lo demás, limpiaPushMoviles
			return ""
		case credCuenta(u.Hash) != s.Cred:
			return "contraseña cambiada"
		case s.uso().Before(sinUso):
			return "sin uso"
		}
		return ""
	})
	if g.alerts.push.tomaApartada() {
		g.log.Error("suscripciones de avisos", "err", errApartado)
	}
}

// limpiaPushMoviles quita las de los móviles que ya no valen. Con cuentas.op tomado: a mitad
// de cambiar la contraseña, un móvil que va a seguir parece que no vale.
func (g *gateway) limpiaPushMoviles() {
	if g.alerts == nil {
		return
	}
	ids, err := g.alerts.push.moviles()
	if err != nil {
		g.log.Error("suscripciones de avisos", "err", err)
	}
	ids = slices.DeleteFunc(ids, func(id string) bool {
		_, err := g.vivo(id)
		return !errors.Is(err, errMovilNoVale) // si no se sabe, se queda
	})
	if len(ids) == 0 {
		return
	}
	g.quitaPush(func(s suscripcion) string {
		if s.Movil != "" && slices.Contains(ids, s.Movil) {
			return "móvil quitado"
		}
		return ""
	})
}

// sobrePush es todo lo que viaja: ni de qué es, ni de qué app, ni cuántos hay. Sin id solo es
// que se ha leído algo en otro sitio: la app mira, y si no puede no dice nada. Cifrado mide lo
// mismo.
func sobrePush(id string) []byte {
	b, _ := json.Marshal(struct {
		V  int    `json:"v"`
		ID string `json:"id"`
	}{1, id})
	return b
}

// Las urgencias las ve el servicio. Todos los avisos llevan la misma, que si no diría de qué
// clase es cada uno. La otra es solo para que un móvil quite lo ya leído: no enseña nada, y si
// uno urgente no enseña nada, Google retrasa los siguientes.
const (
	urgeAviso = "high"
	urgeQuita = "normal"
)

func mandaA(ctx context.Context, em *webpush.Emisor, s suscripcion, id, urgencia string) error {
	return em.Manda(ctx, s.Destino, sobrePush(id), webpush.Opciones{TTL: ttlPush, Urgencia: urgencia})
}

// sobran son los avisos mandados a un móvil que ya no están sin leer.
func (g *gateway) sobran(d duenoAvisos, movil string, now time.Time) (ids []string, err error) {
	for _, id := range g.alerts.push.enMovil(movil, now) {
		av, hay, err := g.alerts.bandeja.uno(d, id)
		if err != nil {
			return nil, err
		}
		if !hay || av.Leido {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// yaLoSabe es que ese móvil acaba de leer o quitar un aviso él mismo, o todos (id vacío): no
// hay que decírselo.
func (g *gateway) yaLoSabe(m movilVivo, id string, now time.Time) {
	if ids, err := g.sobran(duenoDeMovil(m), m.ID, now); err == nil {
		g.alerts.push.olvida(m.ID, slices.DeleteFunc(ids, func(x string) bool { return id != "" && x != id }))
	}
}

// mandaPush manda lo que hay en cola, a todos los dispositivos a la vez.
func (g *gateway) mandaPush(ctx context.Context, now time.Time) {
	p := g.alerts.push
	g.limpiaPush(time.Time{})
	subs, err := p.toca(now)
	if err != nil {
		g.log.Error("suscripciones de avisos", "err", err)
	}
	if len(subs) == 0 {
		return
	}
	em, err := p.emisor()
	if err != nil {
		g.log.Error("clave de los avisos en el navegador", "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, plazoPush)
	defer cancel()
	var wg sync.WaitGroup
	for _, s := range subs {
		wg.Go(func() { g.mandaCola(ctx, em, s, now) })
	}
	wg.Wait()
	if err := p.apunta(); err != nil {
		g.log.Error("suscripciones de avisos", "err", err)
	}
}

func (g *gateway) mandaCola(ctx context.Context, em *webpush.Emisor, s suscripcion, now time.Time) {
	p := g.alerts.push
	var sobran []string // antes de mandar nada: lo que se lea después, en la ronda siguiente
	if s.Movil != "" {
		// Si no vale, lo quita el repaso; si no se sabe, en la ronda siguiente.
		_, err := g.vivo(s.Movil)
		if err == nil {
			sobran, err = g.sobran(s.Dueno, s.Movil, now)
		}
		if err != nil {
			return
		}
	}
	mandado := false
	for _, c := range s.Cola {
		av, hay, err := g.alerts.bandeja.uno(s.Dueno, c.ID)
		if err != nil {
			return // sin bandeja no hay nada que enseñar: en la ronda siguiente
		}
		if !hay || av.Leido || now.Sub(c.Desde) > maxReintento {
			p.resultado(s.ID, c.ID, false, nil, now)
			continue
		}
		err = mandaA(ctx, em, s, c.ID, urgeAviso)
		g.apuntaBajas(p.resultado(s.ID, c.ID, true, err, g.clock()))
		if err != nil {
			if s.Fallos == 0 && !errors.Is(err, webpush.ErrBaja) { // en los reintentos no se repite
				g.log.Warn("aviso al dispositivo", "err", err)
			}
			return
		}
		mandado = true
	}
	if len(sobran) == 0 {
		return
	}
	// Con cualquiera el móvil mira todos. Si falla no se repite: lo verá en su repaso.
	if !mandado {
		if err := mandaA(ctx, em, s, "", urgeQuita); err != nil {
			g.apuntaBajas(p.resultado(s.ID, "", false, err, g.clock()))
		}
	}
	p.olvida(s.Movil, sobran)
}
