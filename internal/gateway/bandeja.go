package gateway

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"homeserver/platform/seal"
	"homeserver/platform/statefile"
)

// La bandeja de avisos: lo que ha avisado el servidor (alerts.go), por cuenta, para leerlo
// en /avisos/. Es un espacio aparte del chat a propósito: ni un aviso entra en la
// conversación ni la conversación sale aquí.
//
// Vive en la pasarela y en un fichero, no en la base: tiene que guardar justo lo que pasa
// cuando algo está roto. Lleva datos personales, así que va cifrado entero.

const (
	maxBandeja  = 200 // avisos por cuenta
	diasBandeja = 30 * 24 * time.Hour
	maxPosponer = 7 * 24 * time.Hour

	bandejaSeal = "gateway/bandeja"
	pushSeal    = "gateway/push"
)

// Los dos grupos de avisos. Son también lo que se guarda en telegram_off y los nombres de
// sus casillas.
const (
	grupoApps     = "apps"
	grupoServidor = "servidor"
)

// appDeTipo es la app de la que viene un tipo de aviso; vacía, es del servidor.
func appDeTipo(kind string) string {
	switch kind {
	case "noticias", "agenda", "cartera":
		return kind
	case "capitulos":
		return "libros"
	}
	for _, n := range noticeApps {
		if n.Name == kind {
			return kind
		}
	}
	return ""
}

func grupoDe(kind string) string {
	if appDeTipo(kind) != "" {
		return grupoApps
	}
	return grupoServidor
}

// porTelegram dice si los avisos de un grupo se mandan también por Telegram.
func (c alertsConfig) porTelegram(grupo string) bool { return !slices.Contains(c.TelegramOff, grupo) }

// ---- Lo que va cifrado ----

// cajaAvisos es la clave de env/clave-datos, abierta la primera vez que hace falta.
type cajaAvisos struct {
	dir string
	mu  sync.Mutex
	box *seal.Box
}

func (c *cajaAvisos) abre() (*seal.Box, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.box == nil {
		box, err := seal.Load(c.dir)
		if err != nil {
			return nil, err
		}
		c.box = box
	}
	return c.box, nil
}

// ficheroSellado es uno de estado que va cifrado entero.
type ficheroSellado struct {
	path, uso string
	caja      *cajaAvisos
}

type sobreSellado struct {
	Sealed []byte `json:"sealed"`
}

// errApartado: el fichero no se entendía, se ha apartado y se empieza de cero.
var errApartado = errors.New("no se ha podido descifrar: se aparta y se empieza de cero")

// lee deja en v lo que haya. errApartado no impide seguir; con cualquier otro no se sabe lo
// que hay, y no se puede escribir encima.
func (f ficheroSellado) lee(v any) error {
	b, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if ok, err := f.descifra(b, v); ok || err != nil {
		return err
	}
	if _, err := statefile.Aside(f.path); err != nil {
		return err
	}
	return errApartado
}

// descifra deja en v lo que lleva b. ok false, sin error, es que no se entiende.
func (f ficheroSellado) descifra(b []byte, v any) (ok bool, err error) {
	box, err := f.caja.abre()
	if err != nil {
		return false, err
	}
	var s sobreSellado
	return json.Unmarshal(b, &s) == nil && box.OpenJSON(f.uso, s.Sealed, v) == nil, nil
}

func (f ficheroSellado) guarda(v any) error {
	box, err := f.caja.abre()
	if err != nil {
		return err
	}
	b, err := box.SealJSON(f.uso, v)
	if err != nil {
		return err
	}
	if b, err = json.Marshal(sobreSellado{b}); err != nil {
		return err
	}
	return guardarFichero(f.path, b)
}

// ---- De quién ----

// duenoAvisos es la cuenta de quien son unos avisos o una suscripción. El id puede faltar
// (una cuenta que aún no ha visto el repaso) o cambiar (al reparar el fichero de cuentas);
// el nombre y la fecha de alta, no, y juntos no los tiene otra (cuentas.go, suya).
type duenoAvisos struct {
	ID    string    `json:"id,omitempty"`
	User  string    `json:"usuario"`
	Desde time.Time `json:"alta"`
}

func (d duenoAvisos) es(o duenoAvisos) bool {
	return d.User == o.User && d.Desde.Equal(o.Desde) || d.ID != "" && d.ID == o.ID
}

// duenoAvisos da el de una cuenta activa.
func (g *gateway) duenoAvisos(user string) (duenoAvisos, bool) {
	u, ok := g.users.get(user)
	if !ok || u.Disabled {
		return duenoAvisos{}, false
	}
	return duenoAvisos{ID: g.cuentas.de(user, u).id, User: user, Desde: u.Created}, true
}

// ---- El almacén ----

type avisoGuardado struct {
	ID         string    `json:"id"`
	Hora       time.Time `json:"hora"`
	Tipo       string    `json:"tipo"`
	Grupo      string    `json:"grupo"`
	Titulo     string    `json:"titulo"`
	Cuerpo     string    `json:"cuerpo,omitempty"`
	Enlace     string    `json:"enlace,omitempty"`
	Leido      bool      `json:"leido,omitempty"`
	Silencioso bool      `json:"silencioso,omitempty"` // era hora de silencio al guardarse
	Ref        string    `json:"ref,omitempty"`        // con ella, su app lo da por hecho
	Hecho      bool      `json:"hecho,omitempty"`      // ya se ha dado
	Posponer   bool      `json:"posponer,omitempty"`   // se puede posponer
	Vuelve     time.Time `json:"vuelve,omitzero"`      // está pospuesto, hasta entonces
	Pospuesto  time.Time `json:"pospuesto,omitzero"`   // la última hora pedida, que sigue aquí cuando ya ha vuelto
}

// acciones son los botones de un aviso en la app, con los nombres de la API.
func (a avisoGuardado) acciones() (out []string) {
	if a.Ref != "" {
		out = append(out, "done")
	}
	if a.Posponer {
		out = append(out, "snooze")
	}
	return out
}

// toca dice si le ha llegado la hora de volver. Una muy lejana también se espera: el reloj
// puede ir atrasado hasta que haya red.
func (a avisoGuardado) toca(now time.Time) bool {
	return !a.Vuelve.IsZero() && !a.Vuelve.After(now)
}

// porGuardar es un aviso que aún no ha llegado a la bandeja (alertsPending).
type porGuardar struct {
	Dueno duenoAvisos   `json:"dueno"`
	Aviso avisoGuardado `json:"aviso"`
}

// cajon son los de una cuenta, del más viejo al más nuevo.
type cajon struct {
	Dueno  duenoAvisos     `json:"dueno"`
	Avisos []avisoGuardado `json:"avisos"`
}

type bandeja struct {
	f         ficheroSellado
	mu        sync.Mutex
	abierta   bool
	pendiente bool            // lo de memoria no ha llegado al disco
	apartada  bool            // se ha empezado de cero y aún no se ha dicho en el log
	vistos    map[string]bool // los que ya han entrado: uno borrado no vuelve al reintentar
	cajones   []*cajon
}

func nuevaBandeja(path string, caja *cajaAvisos) *bandeja {
	return &bandeja{f: ficheroSellado{path, bandejaSeal, caja}, vistos: map[string]bool{}}
}

// abre lee el fichero la primera vez. Con mu tomado.
func (b *bandeja) abre() error {
	if b.abierta {
		return nil
	}
	var cs []*cajon
	if err := b.f.lee(&cs); errors.Is(err, errApartado) {
		cs, b.apartada = nil, true
	} else if err != nil {
		return err
	}
	b.cajones, b.abierta = slices.DeleteFunc(cs, func(c *cajon) bool { return c == nil }), true
	return nil
}

// guarda escribe si hay algo que escribir. Con mu tomado.
func (b *bandeja) guarda(cambiado bool) error {
	if !cambiado && !b.pendiente {
		return nil
	}
	err := b.f.guarda(b.cajones)
	b.pendiente = err != nil
	return err
}

// de es el cajón de una cuenta, o nil. Con mu tomado.
func (b *bandeja) de(d duenoAvisos) *cajon {
	for _, c := range b.cajones {
		if c.Dueno.es(d) {
			if d.ID != "" {
				c.Dueno = d
			}
			return c
		}
	}
	return nil
}

// mete guarda avisos; uno que ya está, o que ya estuvo, no se repite. dentro dice si están,
// aunque sea solo en memoria porque el disco no ha podido (err).
func (b *bandeja) mete(list []porGuardar) (dentro bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.abre(); err != nil {
		return false, err
	}
	cambiado := false
	for _, p := range list {
		c := b.de(p.Dueno)
		if c == nil {
			c = &cajon{Dueno: p.Dueno}
			b.cajones = append(b.cajones, c)
		}
		if b.vistos[p.Aviso.ID] || c.donde(p.Aviso.ID) >= 0 {
			continue
		}
		if len(b.vistos) > 5000 {
			clear(b.vistos)
		}
		b.vistos[p.Aviso.ID] = true
		c.Avisos = append(c.Avisos, p.Aviso)
		cambiado = true
	}
	return true, b.guarda(b.poda(time.Time{}) || cambiado)
}

func (c *cajon) donde(id string) int {
	return slices.IndexFunc(c.Avisos, func(a avisoGuardado) bool { return a.ID == id })
}

// poda quita los de antes de esa fecha y los que no caben. Un pospuesto espera a volver.
// Con mu tomado.
func (b *bandeja) poda(antesDe time.Time) (cambiado bool) {
	for _, c := range b.cajones {
		antes := len(c.Avisos)
		c.Avisos = slices.DeleteFunc(c.Avisos, func(a avisoGuardado) bool { return a.Vuelve.IsZero() && a.Hora.Before(antesDe) })
		sobran := len(c.Avisos) - maxBandeja
		c.Avisos = slices.DeleteFunc(c.Avisos, func(a avisoGuardado) bool {
			quita := sobran > 0 && a.Vuelve.IsZero()
			if quita {
				sobran--
			}
			return quita
		})
		cambiado = cambiado || len(c.Avisos) != antes
	}
	return cambiado
}

// repasa quita los de antes de esa fecha y los cajones de las cuentas que ya no están, y
// guarda lo que antes no se pudo.
func (b *bandeja) repasa(antesDe time.Time, sigue func(duenoAvisos) bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.abre(); err != nil {
		return err
	}
	antes := len(b.cajones)
	b.cajones = slices.DeleteFunc(b.cajones, func(c *cajon) bool { return !sigue(c.Dueno) })
	return b.guarda(b.poda(antesDe) || len(b.cajones) != antes)
}

// lista da los de una cuenta, del más nuevo al más viejo.
func (b *bandeja) lista(d duenoAvisos) ([]avisoGuardado, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.abre(); err != nil {
		return nil, err
	}
	c := b.de(d)
	if c == nil {
		return nil, nil
	}
	out := slices.Clone(c.Avisos)
	slices.Reverse(out)
	return out, nil
}

// uno da un aviso, solo si es de esa cuenta.
func (b *bandeja) uno(d duenoAvisos, id string) (avisoGuardado, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.abre(); err != nil {
		return avisoGuardado{}, false, err
	}
	if c := b.de(d); c != nil {
		if i := c.donde(id); i >= 0 {
			return c.Avisos[i], true, nil
		}
	}
	return avisoGuardado{}, false, nil
}

// cambia pasa f por los avisos de una cuenta; f dice si ha cambiado algo.
func (b *bandeja) cambia(d duenoAvisos, f func(*cajon) bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.abre(); err != nil {
		return err
	}
	c := b.de(d)
	return b.guarda(c != nil && f(c))
}

// lee marca como leído uno. hay dice si está.
func (b *bandeja) lee(d duenoAvisos, id string) (hay bool, err error) {
	err = b.cambia(d, func(c *cajon) bool {
		i := c.donde(id)
		hay = i >= 0
		return hay && c.marca(i, i+1)
	})
	return hay, err
}

// leeHasta marca el del id y todos los anteriores: uno que llega mientras se mira la página
// no se marca sin haberlo visto. Si ese lo han borrado en otro sitio, valen los que no son
// más nuevos que su hora. También si ha vuelto después de posponerlo: ahora es el último, y
// quien marca no ha visto los de en medio.
func (b *bandeja) leeHasta(d duenoAvisos, id string, hora time.Time) error {
	return b.cambia(d, func(c *cajon) bool {
		n := c.donde(id) + 1
		if n == 0 || !hora.IsZero() && c.Avisos[n-1].Hora.Sub(hora) >= time.Second {
			n = 0
			for i, a := range c.Avisos {
				if !a.Hora.After(hora) {
					n = i + 1
				}
			}
		}
		return c.marca(0, n)
	})
}

func (c *cajon) marca(desde, hasta int) (cambiado bool) {
	for i := desde; i < hasta; i++ {
		cambiado = cambiado || !c.Avisos[i].Leido
		c.Avisos[i].Leido = true
	}
	return cambiado
}

// hecho deja un aviso leído y sin nada que hacer con él.
func (b *bandeja) hecho(d duenoAvisos, id string) error {
	return b.cambia(d, func(c *cajon) bool {
		i := c.donde(id)
		if i < 0 {
			return false
		}
		a := &c.Avisos[i]
		a.Leido, a.Hecho, a.Ref, a.Posponer, a.Vuelve = true, true, "", false, time.Time{}
		return true
	})
}

// pospon lo deja leído hasta esa hora. hay dice si está; puede, si es de los que se posponen.
// La misma hora otra vez es la misma petición, que se quedó sin respuesta: no cambia nada,
// tampoco si el aviso ya ha vuelto.
func (b *bandeja) pospon(d duenoAvisos, id string, hasta time.Time) (hay, puede bool, err error) {
	err = b.cambia(d, func(c *cajon) bool {
		i := c.donde(id)
		hay = i >= 0
		puede = hay && c.Avisos[i].Posponer
		if !puede || c.Avisos[i].Pospuesto.Equal(hasta) {
			return false
		}
		a := &c.Avisos[i]
		a.Leido, a.Vuelve, a.Pospuesto = true, hasta.UTC(), hasta.UTC()
		return true
	})
	return hay, puede, err
}

// porVolver son los pospuestos a los que les ha llegado la hora, de todas las cuentas.
func (b *bandeja) porVolver(now time.Time) (list []porGuardar, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.abre(); err != nil {
		return nil, err
	}
	for _, c := range b.cajones {
		for _, a := range c.Avisos {
			if a.toca(now) {
				list = append(list, porGuardar{c.Dueno, a})
			}
		}
	}
	return list, nil
}

// vuelve pone esos como recién llegados, y con sonido: la hora la ha elegido la persona.
// Uno que entretanto se ha borrado, hecho o pospuesto otra vez se queda como esté.
func (b *bandeja) vuelve(list []porGuardar, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.abre(); err != nil {
		return err
	}
	cambiado := false
	for _, p := range list {
		c := b.de(p.Dueno)
		if c == nil {
			continue
		}
		i := c.donde(p.Aviso.ID)
		if i < 0 || !c.Avisos[i].toca(now) {
			continue
		}
		a := c.Avisos[i]
		a.Hora, a.Leido, a.Silencioso, a.Vuelve = now, false, false, time.Time{}
		c.Avisos = append(slices.Delete(c.Avisos, i, i+1), a) // van por orden de llegada
		cambiado = true
	}
	return b.guarda(cambiado)
}

func (b *bandeja) borra(d duenoAvisos, cual func(avisoGuardado) bool) error {
	return b.cambia(d, func(c *cajon) bool {
		antes := len(c.Avisos)
		c.Avisos = slices.DeleteFunc(c.Avisos, cual)
		return len(c.Avisos) != antes
	})
}

// tomaApartada dice, una vez, si se ha tenido que empezar de cero.
func (b *bandeja) tomaApartada() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	si := b.apartada
	b.apartada = false
	return si
}

// guardaEnBandeja mete lo pendiente y lo pone en la cola del push. Da lo que falta, para volver
// a intentarlo en la ronda siguiente: todo si no está en el disco y, si lo que no se ha podido
// abrir son las suscripciones, lo que aún está a tiempo de salir. Repetirlo no duplica.
func (g *gateway) guardaEnBandeja(list []porGuardar, now time.Time) []porGuardar {
	a := g.alerts
	// Antes la cola: si la pasarela muere entre las dos cosas, al volver se repiten las dos,
	// y ninguna duplica.
	enCola, err := a.push.encola(list, now)
	if err != nil {
		g.log.Error("suscripciones de avisos", "err", err)
	}
	if _, err = a.bandeja.mete(list); err != nil {
		g.log.Error("bandeja de avisos", "err", err)
		return list
	}
	if enCola {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(list), func(p porGuardar) bool { return now.Sub(p.Aviso.Hora) > maxReintento })
}

// vuelvenPospuestos devuelve a la bandeja, y a la cola del push, los que ya tocan.
func (g *gateway) vuelvenPospuestos(now time.Time) {
	a := g.alerts
	list, err := a.bandeja.porVolver(now)
	if err == nil && len(list) > 0 {
		// Antes la cola, como en guardaEnBandeja: si se para en medio, vuelve a pasar por aquí.
		enCola, perr := a.push.reencola(list, now)
		if perr != nil {
			g.log.Error("suscripciones de avisos", "err", perr)
		}
		if !enCola { // solo a la bandeja no suena: esperan, un rato, a que se pueda
			list = slices.DeleteFunc(list, func(p porGuardar) bool { return now.Sub(p.Aviso.Vuelve) <= maxReintento })
		}
		err = a.bandeja.vuelve(list, now)
	}
	if err != nil {
		g.log.Error("bandeja de avisos", "err", err)
	}
}

// repasoAvisos quita la bandeja y las suscripciones de las cuentas que ya no están, y las
// suscripciones que ya no valen.
func (g *gateway) repasoAvisos(now time.Time) {
	if g.alerts == nil {
		return
	}
	// Sin saber qué cuentas hay no se toca nada: sería dar a todas por borradas.
	users, hay, err := g.users.todas()
	if err != nil || !hay {
		return
	}
	// Un aviso o una suscripción que se borran por la fecha no vuelven: con el reloj
	// adelantado se irían todos.
	var viejos, sinUso time.Time
	if g.alerts.fecha.firme(now) {
		viejos, sinUso = now.Add(-diasBandeja), now.Add(-diasPush)
	}
	err = g.alerts.bandeja.repasa(viejos, func(d duenoAvisos) bool {
		u, ok := users[d.User]
		return ok && u.Created.Equal(d.Desde)
	})
	if err != nil {
		g.log.Error("bandeja de avisos", "err", err)
	}
	if g.alerts.bandeja.tomaApartada() {
		g.log.Error("bandeja de avisos", "err", errApartado)
	}
	g.limpiaPush(sinUso)
	g.limpiaPushMoviles()
}

// fechaFirme dice si uno se puede fiar del reloj para borrar: que lleve un buen rato en
// marcha sin saltos. Un móvil puede arrancar con otra fecha y corregirla al tener red.
type fechaFirme struct{ desde, ultima time.Time }

const (
	saltoReloj = time.Hour // entre un repaso y el siguiente pasa un minuto
	ratoFirme  = 3 * time.Hour
)

func (f *fechaFirme) firme(now time.Time) bool {
	if d := now.Sub(f.ultima); d < 0 || d > saltoReloj {
		f.desde = now
	}
	f.ultima = now
	return now.Sub(f.desde) >= ratoFirme
}

// ---- De un texto de Telegram a un aviso con sus partes ----

// paraBandeja da a un aviso su título, su cuerpo y su enlace. El texto de Telegram no
// cambia: el enlace que lleva al final es aquí adonde se va al tocarlo.
func (g *gateway) paraBandeja(c alertsConfig, p pendingAlert) avisoGuardado {
	av := avisoGuardado{ID: p.ID, Hora: p.Time, Tipo: p.Kind, Grupo: grupoDe(p.Kind), Titulo: tituloBandeja(p), Silencioso: p.Silent,
		Ref: p.Ref, Posponer: p.Posponer}
	cuerpo, enlace := g.separaEnlace(p.Text, c.PublicURL)
	if dia, ok := strings.CutPrefix(cuerpo, inicioBuenosDias); ok && p.Kind == "agenda" {
		// Sin enlace: al tocarlo se va a la bandeja, que es donde se lee entero.
		av.Titulo, av.Cuerpo = "Buenos días", dia
		return av
	}
	if s, ok := strings.CutPrefix(cuerpo, av.Titulo+": "); ok { // ya lo dice el título
		r, n := utf8.DecodeRuneInString(s)
		cuerpo = string(unicode.ToUpper(r)) + s[n:]
	}
	av.Cuerpo, av.Enlace = cuerpo, enlace
	if av.Enlace == "" {
		av.Enlace = g.enlaceDe(c.User, p.Kind, p.Text)
	}
	return av
}

// inicioBuenosDias es como empieza el resumen de la mañana (buildSummary, en apps/agenda).
const inicioBuenosDias = "☀️ Buenos días. "

// tituloBandeja es What, salvo donde no dice qué ha pasado: aquí es lo primero que se lee.
func tituloBandeja(p pendingAlert) string {
	if p.Kind != "app" {
		return p.What()
	}
	switch varias, vuelve := strings.Contains(p.Text, " apps de la unidad "), strings.Contains(p.Text, vuelveUna) || strings.Contains(p.Text, vuelvenVarias); {
	case varias && vuelve:
		return "Apps recuperadas"
	case varias:
		return "Apps caídas"
	case vuelve:
		return "App recuperada"
	}
	return "App caída"
}

// enlaceDe es adónde lleva un aviso que no trae enlace; vacío, a ningún sitio.
func (g *gateway) enlaceDe(user, kind, texto string) string {
	if app := appDeTipo(kind); app != "" {
		if _, ok := g.apps[app]; ok {
			return "/" + app + "/"
		}
		return ""
	}
	if kind == "seguridad" && !strings.HasPrefix(texto, avisoMira) {
		return "/_cuenta"
	}
	// Lo del servidor se mira en Administración, si su cuenta la abre.
	u, ok := g.users.get(user)
	if !ok || !g.cuentas.de(user, u).vinculada(u) {
		return ""
	}
	return rutaAdministracion + map[bool]string{true: "#security"}[kind == "seguridad"]
}

var reEnlaceFinal = regexpAlUsar(`(?:^|\s)(https://\S+)$`)

// separaEnlace quita del final de un aviso su enlace, si es a este servidor: relativo, o
// entero si es del puerto propio de una app. Uno de fuera se queda en el texto.
func (g *gateway) separaEnlace(texto, publica string) (cuerpo, enlace string) {
	texto = strings.TrimSpace(texto)
	m := reEnlaceFinal().FindStringSubmatchIndex(texto)
	base, err := url.Parse(publica)
	if m == nil || err != nil || base.Host == "" {
		return texto, ""
	}
	u, err := url.Parse(texto[m[2]:m[3]])
	if err != nil || u.User != nil || !strings.EqualFold(u.Hostname(), base.Hostname()) {
		return texto, ""
	}
	relativo := (&url.URL{Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery, Fragment: u.Fragment, RawFragment: u.RawFragment}).String()
	if relativo == "" {
		relativo = "/"
	}
	if relativo != "/" && safeNext(relativo) == "/" {
		return texto, ""
	}
	enlace = relativo
	if u.Port() != base.Port() {
		if !g.puertoDeApp(u.Port()) {
			return texto, ""
		}
		enlace = "https://" + net.JoinHostPort(base.Hostname(), u.Port()) + relativo
	}
	cuerpo = strings.TrimSpace(texto[:m[2]])
	// «Tu agenda:» sin el enlace no dice nada.
	i := strings.LastIndexByte(cuerpo, '\n')
	if resto := cuerpo[i+1:]; i >= 0 && strings.HasSuffix(resto, ":") && utf8.RuneCountInString(resto) <= 40 {
		cuerpo = strings.TrimSpace(cuerpo[:i])
	}
	return cuerpo, enlace
}

func (g *gateway) puertoDeApp(port string) bool {
	for _, a := range g.apps {
		if a.Site != nil && strconv.Itoa(a.Site.PublicPort) == port {
			return true
		}
	}
	return false
}
