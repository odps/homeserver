package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"homeserver/platform/webpush"
)

// Los navegadores donde alguien ha activado los avisos. Por el servicio de su fabricante
// (Google, Mozilla, Microsoft, Apple) solo va el id del aviso, cifrado: lo que dice lo baja
// el navegador de aquí, con la sesión de su cuenta (avisos_web.go).
//
// Una suscripción vale mientras valga lo que la autorizó: se quita al cerrar su sesión, al
// cambiar la contraseña y al desactivar o borrar la cuenta. Si la sesión caduca sola, se
// queda: el navegador dirá que hay un aviso, sin saber cuál.

const (
	maxPush     = 10                  // navegadores por cuenta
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
}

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
	vistos    map[string]bool // avisos que ya han pasado por la cola
	subs      []suscripcion
	pruebas   *limiter

	dir  string // donde está la clave VAPID
	emMu sync.Mutex
	em   *webpush.Emisor
}

func nuevoPush(path, dir string, caja *cajaAvisos) *pushStore {
	return &pushStore{f: ficheroSellado{path, pushSeal, caja}, dir: dir, vistos: map[string]bool{}, pruebas: newLimiter(1, entrePrueba)}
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
// otra persona; y una sesión no está en dos. Si no se puede guardar, queda como estaba.
func (p *pushStore) alta(n suscripcion, now time.Time) (id string, nueva bool, fuera []baja, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return "", false, nil, err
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
		case suya && s.Sesion == n.Sesion:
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
		fuera = append(fuera, baja{p.subs[vieja], "demasiados navegadores"})
		p.subs = slices.Delete(p.subs, vieja, vieja+1)
	}
	p.subs = append(p.subs, n)
	if err := p.guarda(true); err != nil {
		p.subs = antes
		return "", false, nil, err
	}
	return n.ID, nueva, fuera, nil
}

// uso es la última vez que se supo que ese navegador estaba.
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

// encola deja avisos para los navegadores de sus cuentas. Uno que ya ha pasado no vuelve.
func (p *pushStore) encola(list []porGuardar, now time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return err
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
	return p.guarda(cambiado)
}

// toca da las que tienen algo que recibir y no están esperando.
func (p *pushStore) toca(now time.Time) (out []suscripcion, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.abre(); err != nil {
		return nil, err
	}
	for _, s := range p.subs {
		// Una espera de más de un día es de cuando el reloj iba adelantado.
		if len(s.Cola) > 0 && (!now.Before(s.Espera) || s.Espera.Sub(now) > 24*time.Hour) {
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
		fuera = []baja{{*s, "el navegador ya no la tiene"}}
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
		if slices.Contains(ids, s.Sesion) {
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

// sobrePush es todo lo que viaja: ni de qué es, ni de qué app, ni cuántos hay.
func sobrePush(id string) []byte {
	b, _ := json.Marshal(struct {
		V  int    `json:"v"`
		ID string `json:"id"`
	}{1, id})
	return b
}

func mandaA(ctx context.Context, em *webpush.Emisor, s suscripcion, id string) error {
	// La misma urgencia siempre: el servicio la ve, y diría de qué clase es.
	return em.Manda(ctx, s.Destino, sobrePush(id), webpush.Opciones{TTL: ttlPush, Urgencia: "high"})
}

// mandaPush manda lo que hay en cola, a todos los navegadores a la vez.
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
	for _, c := range s.Cola {
		av, hay, err := g.alerts.bandeja.uno(s.Dueno, c.ID)
		if err != nil {
			return // sin bandeja no hay nada que enseñar: en la ronda siguiente
		}
		if !hay || av.Leido || now.Sub(c.Desde) > maxReintento {
			p.resultado(s.ID, c.ID, false, nil, now)
			continue
		}
		err = mandaA(ctx, em, s, c.ID)
		g.apuntaBajas(p.resultado(s.ID, c.ID, true, err, now))
		if err != nil {
			if s.Fallos == 0 && !errors.Is(err, webpush.ErrBaja) { // en los reintentos no se repite
				g.log.Warn("aviso al navegador", "err", err)
			}
			return
		}
	}
}
