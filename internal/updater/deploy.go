package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"homeserver/platform/firma"
	"homeserver/platform/servicios"
)

const keepReleases, keepBackups = 3, 5

type manifest struct {
	Apps []appSpec `json:"apps"`
	// Units son las apps que comparten proceso (monta.go). Una app, en una como mucho.
	Units []servicios.Unit `json:"units,omitempty"`
	// Services son los demás binarios, sin base de datos: la pasarela, netwatch,
	// Tailscale. Su servicio runit lo crea bootstrap.sh solo donde hace falta; el
	// updater los comprueba en cada despliegue si existen, y los reinicia si han
	// cambiado (seleccion.go).
	Services []string `json:"services"`
}

type appSpec struct {
	Name string `json:"name"`
	Port int    `json:"port"`
	// Hidden: no sale en los lanzadores, pero se despliega y se comprueba como
	// las demás. Lo usa la pasarela; el updater solo exige que sea un booleano.
	Hidden bool `json:"hidden,omitempty"`
	// Retired: está parada y no arranca. No se borra nada suyo, y para volver basta con
	// quitarlo. La app sigue en la lista porque sus migraciones son de una app de ella
	// (cmd/release).
	Retired bool `json:"retired,omitempty"`
	// MemoryMB es el GOMEMLIMIT de una app de Go que va en su propio proceso.
	MemoryMB int `json:"memory_mb,omitempty"`
	// Kind: "" (Go, de este repo) o "node" (una app de Node.js de otro repo,
	// Dossier: ver vendor.go y nodeService).
	Kind   string      `json:"kind,omitempty"`
	Vendor *vendorSpec `json:"vendor,omitempty"`
	// Extensiones de PostgreSQL que la app necesita y su rol no puede crear
	// (las crea el updater en public).
	Extensions []string `json:"extensions,omitempty"`
	// Site: la pasarela sirve la app entera en un puerto suyo, que se comprueba
	// como el principal.
	Site *struct {
		Listen string `json:"listen"` // 127.0.0.1:8099
	} `json:"site,omitempty"`
	// Solo para las de Node: el fichero que se ejecuta (dentro de la
	// release) y las variables de entorno que llevan, que pueden usar
	// ${PREFIX}, ${DATA_DIR} y ${PORT}. Las de env/<app>.env mandan sobre ellas.
	Main string            `json:"main,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
	// EnvFrom toma variables de un fichero KEY=VALUE de otra app (Dossier usa
	// la clave del modelo que el panel guarda para el asistente), sin copiarlas
	// en ningún sitio: el script las lee al arrancar.
	EnvFrom []envFrom `json:"env_from,omitempty"`
}

type envFrom struct {
	File string            `json:"file"` // relativo a ~/srv: data/asistente/claves.env
	Vars map[string]string `json:"vars"` // variable de la app → variable del fichero
}

var validEnvFile = patron(`^data/[a-z][a-z0-9_]*/[a-z][a-z0-9_.-]*\.env$`)

const kindNode = "node"

var (
	validEnvKey   = patron(`^[A-Z][A-Z0-9_]{0,63}$`)
	validEnvValue = patron(`^[A-Za-z0-9 ._,:/=+@%{}$-]{0,256}$`)
	validMain     = patron(`^[a-z][a-z0-9_]*/[A-Za-z0-9._-]+\.m?js$`)
)

type updater struct {
	cfg  config
	log  *slog.Logger
	http *http.Client
	etag string
	last *release

	// inicio es la release activa cuando arrancó este proceso: si ya es otra
	// («updater volver»), puede que tenga que seguir el updater de esa.
	inicio string
	// pendiente: la versión activa no se ha podido dejar en su sitio o comprobar por algo
	// que no es culpa suya. Se repite en cada vuelta (revisa).
	pendiente  bool
	claveNueva bool // la de la pasarela, y aún no se ha reiniciado a quien la lee

	// Sustituibles en los tests.
	claves  []firma.PublicKey // vacía: no se exige firma
	libre   func(path string) (int64, error)
	exec    func(ctx context.Context, name string, args ...string) ([]byte, error)
	running func(pid string) (*binarioVivo, error)
	args    func(pid string) ([]string, error)
	base    func(ctx context.Context) error                             // PostgreSQL atiende
	disco   func(path string) error                                     // antes de escribir en un servicio, el estado o current
	prueba  func(ctx context.Context, bin, repo string) ([]byte, error) // comprobarUpdater
	waits   waits
}

func newUpdater(cfg config, log *slog.Logger) *updater {
	for _, d := range []string{"releases", "env", "backups", "state", "data"} {
		os.MkdirAll(filepath.Join(cfg.SrvDir, d), 0o700)
	}
	// El cliente no tiene plazo: lo pone cada petición, que un paquete tarda.
	u := &updater{cfg: cfg, log: log, http: &http.Client{}, claves: firma.PublicKeys(), libre: discoLibre,
		exec: runCommand, running: runningBinary, args: runningArgs, prueba: comprobarUpdater, waits: defaultWaits,
		disco: func(string) error { return nil }}
	u.base = u.baseViva
	u.inicio = u.currentTag()
	return u
}

func assetName() string { return "homeserver_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz" }

func (u *updater) path(p ...string) string {
	return filepath.Join(append([]string{u.cfg.SrvDir}, p...)...)
}

func (u *updater) currentTag() string {
	target, err := os.Readlink(u.path("current"))
	if err != nil {
		return ""
	}
	return filepath.Base(target)
}

// tick despliega la última release si toca. Devuelve true cuando el updater de
// la versión activa ya no es este y conviene que siga él.
func (u *updater) tick(ctx context.Context) (bool, error) {
	suelta, ok, err := cierra(u.path("state", "updater.cerrojo"))
	if err != nil || !ok {
		return false, err // ocupado: alguien está volviendo a otra versión a mano
	}
	defer suelta()
	if err := u.retoma(ctx); err != nil {
		return false, err
	}
	if u.currentTag() != u.inicio && u.cede(ctx) {
		return true, nil
	}
	// Aunque no se arregle, se sigue mirando si hay otra versión: puede ser la que lo haga.
	rerr := u.revisa(ctx)
	sale, err := u.instala(ctx)
	return sale, errors.Join(rerr, err)
}

// instala despliega la última release si toca, y dice si tiene que seguir otro updater.
func (u *updater) instala(ctx context.Context) (bool, error) {
	r, err := u.latest(ctx)
	if err != nil || r == nil || r.Tag == u.currentTag() || u.isBad(r.Tag) || !u.toca(r) {
		return false, err
	}
	prev := u.currentTag()
	u.log.Info("nueva versión", "tag", r.Tag, "actual", prev)
	err = u.deploy(ctx, r)
	if n := (*noArranca)(nil); err != nil && !errors.As(err, &n) && ctx.Err() == nil {
		u.aplaza(r, prev, err)
	}
	u.prune(ctx)
	if err != nil {
		return false, err
	}
	u.log.Info("versión desplegada", "tag", r.Tag)
	return u.cede(ctx), nil
}

// maxHistorial es lo que ocupa como mucho el historial de despliegues (cientos de
// ellos) antes de pasar a .1. La pasarela lee los dos (lineasJSONL).
const maxHistorial = 64 << 10

// event añade una línea al historial de despliegues que muestra el panel. La hora
// va con decimales: la pasarela distingue por ella lo que ya ha avisado. Se espera a que
// esté en el disco: si se va la luz, el aviso de que una versión va separada no se repite.
func (u *updater) event(kind, tag, prev, detail string) {
	path := u.path("state", "deploys.jsonl")
	if st, err := os.Stat(path); err == nil && st.Size() > maxHistorial {
		os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		u.log.Error("historial de despliegues", "err", err)
		return
	}
	defer f.Close()
	b, err := json.Marshal(map[string]string{
		"time": time.Now().UTC().Format(time.RFC3339Nano), "event": kind, "tag": tag, "prev": prev, "detail": detail,
	})
	b = append(b, '\n')
	// Un apagón puede dejar la última línea a medias. Escrita detrás, esta tampoco se leería.
	if st, serr := f.Stat(); serr == nil && st.Size() > 0 {
		ultimo := make([]byte, 1)
		if _, rerr := f.ReadAt(ultimo, st.Size()-1); rerr == nil && ultimo[0] != '\n' {
			b = append([]byte("\n"), b...)
		}
	}
	if err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		u.log.Error("historial de despliegues", "err", err)
	}
	sincronizaDir(filepath.Dir(path)) // puede ser un fichero nuevo
}

func (u *updater) deploy(ctx context.Context, r *release) error {
	// Es el nombre de su carpeta en releases/, que se borra y se vuelve a crear.
	if !validPart().MatchString(r.Tag) || strings.HasSuffix(r.Tag, ".tmp") {
		return rechaza("tag", "tag no válido: %q", r.Tag)
	}
	if err := u.fetch(ctx, r); err != nil {
		return err
	}
	m, err := u.manifest(r.Tag)
	if err != nil {
		return err
	}
	if err := u.compruebaUpdater(ctx, r.Tag); err != nil {
		return err
	}
	if err := u.ensureVendors(ctx, m, r.Tag); err != nil {
		return err
	}
	// Los scripts de arranque no se tocan hasta cambiar de versión: si algo falla
	// antes, los de la actual siguen siendo los suyos.
	if err := u.provisionApps(ctx, m); err != nil {
		return err
	}
	// Lo último, para que los reintentos de lo de antes no llenen backups/ de copias
	// iguales y echen las buenas.
	prev := u.currentTag()
	if prev != "" {
		if err := u.backup(ctx, prev); err != nil {
			return fmt.Errorf("copia de seguridad: %w", err)
		}
	}
	return u.cambia(ctx, cambio{De: prev, A: r.Tag})
}

// cambio es pasar de una versión instalada a otra.
type cambio struct {
	De string `json:"de"`
	A  string `json:"a"`
	// Mano: lo ha pedido una persona con «updater volver», y por qué.
	Mano   bool   `json:"mano,omitempty"`
	Motivo string `json:"motivo,omitempty"`
	// Veces que se ha intentado: más de una, si el updater murió a mitad.
	Veces int `json:"veces,omitempty"`
	// Fallo es por qué no ha arrancado A. Si está, ya se ha contado y se está
	// volviendo a De.
	Fallo string `json:"fallo,omitempty"`
}

// cambia pone en marcha la versión c.A y comprueba que responde; si no, vuelve a
// c.De y la comprueba igual. Todo cambio de versión pasa por aquí, y aquí queda en
// el historial. El error es *noArranca salvo que no se haya llegado a tocar nada.
func (u *updater) cambia(ctx context.Context, c cambio) error {
	m, err := u.manifest(c.A)
	if err != nil {
		return err
	}
	c.Veces++
	// Sin poder apuntarlo no se empieza: tampoco se podría descartar si falla, y se
	// probaría una y otra vez.
	if err := u.anota(func(s *estado) { s.EnCurso = &c }); err != nil {
		return fmt.Errorf("no se puede guardar el estado: %w", err)
	}
	// Desde aquí se termina siempre, aunque llegue TERM a mitad: o la versión
	// nueva queda comprobada o se vuelve a la anterior.
	ctx = context.WithoutCancel(ctx)
	err = u.sueltaAntes(m)
	if err == nil {
		err = u.switchTo(c.A)
	}
	if err != nil {
		u.anota(func(s *estado) { s.EnCurso = nil })
		return err
	}
	var dem manifest
	if c.De != "" {
		if dem, err = u.manifest(c.De); err != nil {
			u.log.Error("manifiesto de la versión anterior", "err", err)
		}
	}
	// Quien cambia a mano es porque la que hay no va bien: no se deja nada de ella.
	evita := ""
	if c.Mano {
		evita = c.De
	}
	if err := u.arranca(ctx, dem, m, c.A, evita); err != nil {
		return u.deshace(ctx, c, m, err)
	}
	u.hecho(c)
	return nil
}

// arranca pone en marcha la versión tag, a la que ya apunta current y cuyo
// manifiesto es m, viniendo de la de manifiesto de, y comprueba que responde. Nada
// sigue ejecutando la versión evita.
func (u *updater) arranca(ctx context.Context, de, m manifest, tag, evita string) error {
	return u.pon(ctx, encargo{m: m, tag: tag, version: true, de: de, evita: evita})
}

// hecho apunta que c ha ido bien.
func (u *updater) hecho(c cambio) {
	var retiradas []string
	if c.Mano && firma.CompareTags(c.A, c.De) <= 0 {
		// Se ha vuelto atrás: ni la que se deja ni las posteriores que haya aquí se
		// vuelven a instalar solas. Va también a state/bad porque el updater de la
		// versión a la que se vuelve puede ser anterior a todo esto.
		retiradas = append(retiradas, c.De)
		for _, t := range u.instaladas() {
			if t != c.A && firma.CompareTags(t, c.De) > 0 {
				retiradas = append(retiradas, t)
			}
		}
		u.descarta(retiradas...)
	}
	u.readmite(c.A)
	bad := u.descartados()
	u.anota(func(s *estado) {
		s.EnCurso, s.Anterior = nil, c.De
		// De lo demás ya solo importa por qué se descartó.
		maps.DeleteFunc(s.Fallos, func(t string, _ *fallo) bool { return !slices.Contains(bad, t) })
		for _, t := range retiradas {
			f := s.de(t)
			f.Motivo, f.Hasta = "se volvió a mano a "+c.A+": "+c.Motivo, time.Time{}
			if s.Suelo == "" || firma.CompareTags(t, s.Suelo) > 0 {
				s.Suelo = t
			}
		}
	})
	detail := ""
	if c.Mano {
		detail = "Cambio a mano desde " + c.De + ": " + c.Motivo
	}
	u.event("desplegada", c.A, c.De, detail)
}

// deshace vuelve a c.De porque c.A, cuyo manifiesto es m, no ha arrancado bien, y
// lo apunta.
func (u *updater) deshace(ctx context.Context, c cambio, m manifest, motivo error) error {
	// Si el updater muere mientras vuelve, el siguiente entra por aquí otra vez: el
	// fallo ya está contado, y contarlo dos veces la descartaría para siempre.
	repetido := c.Fallo != ""
	if !repetido {
		c.Fallo = motivo.Error()
		u.suspende(c)
	}
	var plan string
	if !c.Mano {
		plan = u.plan(c.A)
	}
	err := motivo
	if c.De != "" {
		u.log.Error("la versión nueva falla; vuelvo a la anterior", "tag", c.A, "anterior", c.De, "err", motivo)
		if rerr := u.regresa(ctx, m, c.A, c.De); rerr != nil {
			// Lo primero del texto, lo más grave: el aviso de Telegram lo recorta.
			err = fmt.Errorf("ATENCIÓN: tras volver a %s algo sigue sin responder: %w\nMotivo de la vuelta atrás%s: %w", c.De, rerr, plan, motivo)
		} else {
			u.log.Info("la versión anterior responde", "tag", c.De)
			err = fmt.Errorf("%s descartada%s, sigue %s y responde: %w", c.A, plan, c.De, motivo)
		}
	}
	// Si no se ha podido cambiar el enlace, sigue a medias: la próxima vuelta lo
	// intenta otra vez, sin repetir el aviso. Salvo que ya no haya a qué volver.
	vuelto := c.De == "" || u.currentTag() == c.De
	if vuelto || !u.usable(c.De) {
		u.anota(func(s *estado) {
			s.EnCurso = nil
			// Lo que se interrumpió esta vez no cuenta si se prueba otra: iría separada sin
			// haberla visto agrupada. Lo que ya se sabía de ella de antes, sí.
			if g := s.Grupos[c.A]; g != nil && !g.Bien && !g.Avisada {
				delete(s.Grupos, c.A)
			}
		})
	}
	if vuelto || !repetido {
		u.event("descartada", c.A, c.De, err.Error())
	}
	return &noArranca{err}
}

// suspende apunta, todo a la vez, que c.A no ha respondido, hasta cuándo queda
// descartada y que se está volviendo. La que se ha elegido a mano no se descarta.
func (u *updater) suspende(c cambio) {
	if !c.Mano {
		u.descarta(c.A)
	}
	u.anota(func(s *estado) {
		s.EnCurso = &c
		if c.Mano {
			return
		}
		f := s.de(c.A)
		f.Arranques++
		f.Motivo, f.Hasta = c.Fallo, time.Now().Add(descarteTemporal)
		if f.Arranques >= arranquesMaximos {
			f.Hasta = time.Time{}
		}
	})
}

// plan dice qué va a pasar con una versión que no ha respondido.
func (u *updater) plan(tag string) string {
	if f := u.estado().Fallos[tag]; f != nil && f.Hasta.IsZero() {
		return fmt.Sprintf(" (no se probará más: ha fallado %d veces)", f.Arranques)
	}
	return " (se probará otra vez en 1 h)"
}

// regresa vuelve a prev desde la versión fallida, cuyo manifiesto es m, y
// comprueba que responde.
func (u *updater) regresa(ctx context.Context, m manifest, fallida, prev string) error {
	pm, err := u.manifest(prev)
	if err != nil {
		// Sin su lista, la de la fallida: lo que importa es que lo que está en
		// marcha pase a los binarios de prev.
		pm = m
	} else if err := u.sueltaAntes(pm); err != nil && u.usable(prev) {
		// Hay que volver igual: lo que no se haya podido escribir se reinicia como esté.
		u.log.Error("dejar una app por proceso antes de volver", "err", err)
	}
	if err := u.switchTo(prev); err != nil {
		return err
	}
	return errors.Join(err, u.arranca(ctx, m, pm, prev, fallida))
}

// retoma termina un cambio de versión que se quedó a medias porque el updater
// murió (Android mata procesos, el móvil se apaga). Si vuelve a morir a mitad, a la
// segunda se da por mala la versión en vez de repetirlo sin fin.
func (u *updater) retoma(ctx context.Context) error {
	c := u.estado().EnCurso
	if c == nil {
		return nil
	}
	actual := u.currentTag()
	u.log.Warn("un cambio de versión se quedó a medias", "de", c.De, "a", c.A, "activa", actual)
	if actual != c.A && (actual != c.De || c.Fallo == "") {
		// O no se llegó a cambiar nada, o alguien ha puesto otra después (una persona, o
		// un updater anterior, que no lee esto): no hay nada que terminar.
		return u.anota(func(s *estado) { s.EnCurso = nil })
	}
	m, err := u.manifest(c.A)
	if err == nil && c.Fallo == "" && (c.Veces < arranquesMaximos || c.De == "") {
		return u.cambia(ctx, *c)
	}
	motivo := errors.New("el cambio de versión se interrumpió")
	switch {
	case c.Fallo != "":
		motivo = errors.New(c.Fallo)
	case err != nil:
		// Sin su lista no se puede poner en marcha: lo que sigue la trata como a
		// cualquiera que no arranca, y deja paso a la siguiente release.
		motivo = fmt.Errorf("%w: %w", motivo, err)
	}
	return u.deshace(context.WithoutCancel(ctx), *c, m, motivo)
}

// reconcile deja la versión actual aprovisionada y en marcha.
func (u *updater) reconcile(ctx context.Context) error {
	suelta, err := u.bloquea(ctx, nil)
	if err != nil {
		return err
	}
	defer suelta()
	// Antes que nada: si el updater murió a mitad de un reinicio, dejó la
	// pasarela parada y nadie más la va a arrancar.
	if u.enabled(gatewayService) {
		u.waitSupervised(gatewayService)
		if err := u.sv(ctx, "up", gatewayService); err != nil {
			u.log.Error("arrancar la pasarela", "err", err)
		}
	}
	// Si murió a mitad de un cambio de versión, lo primero es terminarlo: las apps que no
	// llegó a reiniciar responden todavía la anterior, y esperar abajo a que digan la nueva
	// son 45 s por cada una con el cerrojo echado.
	if err := u.retoma(ctx); err != nil {
		u.log.Error("terminar el cambio que estaba a medias", "err", err)
	}
	return u.asienta(ctx, u.waits.base)
}

func (u *updater) manifest(tag string) (manifest, error) {
	return leeManifiesto(u.path("releases", tag))
}

// leeManifiesto lee y comprueba el apps.json de la release que está en dir.
func leeManifiesto(dir string) (manifest, error) {
	var m manifest
	tag := filepath.Base(dir)
	b, err := os.ReadFile(filepath.Join(dir, "apps.json"))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("apps.json de %s: %w", tag, err)
	}
	for _, a := range m.Apps {
		if !validName().MatchString(a.Name) || a.Port < 1024 || a.Port > 65535 {
			return m, fmt.Errorf("apps.json de %s: app no válida %+v", tag, a)
		}
		if a.Kind != "" && a.Kind != kindNode || (a.Kind == kindNode) != (a.Vendor != nil) {
			return m, fmt.Errorf("apps.json de %s: %s: tipo o paquete no válidos", tag, a.Name)
		}
		if a.Site != nil {
			if host, _, err := net.SplitHostPort(a.Site.Listen); err != nil || host != "127.0.0.1" {
				return m, fmt.Errorf("apps.json de %s: %s: site.listen no válido %q", tag, a.Name, a.Site.Listen)
			}
		}
		if a.Vendor != nil {
			if err := a.Vendor.valid(); err != nil {
				return m, fmt.Errorf("apps.json de %s: %s: %w", tag, a.Name, err)
			}
		}
		if a.MemoryMB != 0 && (a.Kind == kindNode || !validaMemoria(a.MemoryMB)) {
			return m, fmt.Errorf("apps.json de %s: %s: memory_mb no válido: %d", tag, a.Name, a.MemoryMB)
		}
		if a.Kind == kindNode && !validMain().MatchString(a.Main) {
			return m, fmt.Errorf("apps.json de %s: %s: main no válido %q", tag, a.Name, a.Main)
		}
		for _, ef := range a.EnvFrom {
			if a.Kind != kindNode || !validEnvFile().MatchString(ef.File) || len(ef.Vars) == 0 {
				return m, fmt.Errorf("apps.json de %s: %s: env_from no válido %q", tag, a.Name, ef.File)
			}
			for k, v := range ef.Vars {
				if !validEnvKey().MatchString(k) || !validEnvKey().MatchString(v) {
					return m, fmt.Errorf("apps.json de %s: %s: variable no válida %q", tag, a.Name, k)
				}
			}
		}
		for k, v := range a.Env {
			if !validEnvKey().MatchString(k) || !validEnvValue().MatchString(v) {
				return m, fmt.Errorf("apps.json de %s: %s: variable no válida %q", tag, a.Name, k)
			}
		}
		for _, e := range a.Extensions {
			if !validName().MatchString(e) {
				return m, fmt.Errorf("apps.json de %s: %s: extensión no válida %q", tag, a.Name, e)
			}
		}
	}
	for _, s := range m.Services {
		if !validName().MatchString(s) {
			return m, fmt.Errorf("apps.json de %s: servicio no válido %q", tag, s)
		}
	}
	if err := validaUnidades(m); err != nil {
		return m, fmt.Errorf("apps.json de %s: %w", tag, err)
	}
	return m, nil
}

// validaMemoria: con menos de 32 MB, hs se pasaría el rato recogiendo basura; más de 1 GB
// es una errata.
func validaMemoria(mb int) bool { return mb >= 32 && mb <= 1024 }

// validaUnidades mira que cada unidad sea de apps de Go que existen, y cada app esté en una
// como mucho: dos servicios con la misma se quitarían el puerto.
func validaUnidades(m manifest) error {
	apps := map[string]appSpec{}
	for _, a := range m.Apps {
		apps[a.Name] = a
	}
	nombres, en := map[string]bool{}, map[string]string{}
	for _, un := range m.Units {
		_, esApp := apps[un.Name]
		switch {
		case !validName().MatchString(un.Name) || nombres[un.Name] || esApp || slices.Contains(m.Services, un.Name):
			return fmt.Errorf("unidad con un nombre no válido o repetido %q", un.Name)
		case len(un.Apps) == 0:
			return fmt.Errorf("la unidad %s no tiene apps", un.Name)
		case un.MemoryMB != 0 && !validaMemoria(un.MemoryMB):
			return fmt.Errorf("la unidad %s: memory_mb no válido: %d", un.Name, un.MemoryMB)
		}
		nombres[un.Name] = true
		for _, name := range un.Apps {
			a, ok := apps[name]
			switch {
			case !ok || a.Kind != "":
				return fmt.Errorf("la unidad %s: %q no es una app de Go de la lista", un.Name, name)
			case en[name] != "":
				return fmt.Errorf("%s está dos veces en las unidades: en %s y en %s", name, en[name], un.Name)
			case a.MemoryMB != 0:
				return fmt.Errorf("%s va en la unidad %s: el límite de memoria es el de ella", name, un.Name)
			}
			en[name] = un.Name
		}
	}
	return nil
}

// usable dice si la release está en el móvil: current no puede apuntar a otra cosa.
func (u *updater) usable(tag string) bool {
	_, err := os.Stat(u.path("releases", tag, "apps.json"))
	return err == nil
}

// switchTo apunta current a la release de forma atómica.
func (u *updater) switchTo(tag string) error {
	if !u.usable(tag) {
		return fmt.Errorf("la versión %s no está en el móvil", tag)
	}
	if err := u.disco(u.path("current")); err != nil {
		return err
	}
	tmp := u.path("current.tmp")
	os.Remove(tmp)
	if err := os.Symlink(filepath.Join("releases", tag), tmp); err != nil {
		return err
	}
	return renombra(tmp, u.path("current"))
}

// backup guarda la base antes de cambiar de versión, cifrada si hay a quién
// (encryptDump), y deja las últimas keepBackups.
func (u *updater) backup(ctx context.Context, tag string) error {
	// Lo que dejó un updater que murió a mitad no es una copia.
	restos, _ := filepath.Glob(u.path("backups", "*.dump*.tmp"))
	for _, f := range restos {
		os.Remove(f)
	}
	file := u.path("backups", time.Now().Format("20060102-150405")+"_"+tag+".dump")
	tmp := file + ".tmp"
	out, err := u.exec(ctx, "pg_dump", "--format=custom", "--file="+tmp, "--dbname="+u.cfg.AdminDSN)
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("%v: %s", err, out)
	}
	os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, file); err != nil {
		return err
	}
	defer u.pruneBackups()
	// También las que se hicieron en claro antes de configurar la clave.
	enClaro, _ := filepath.Glob(u.path("backups", "*.dump"))
	for _, f := range enClaro {
		if _, err := u.encryptDump(f); err != nil {
			if f != file {
				u.log.Error("cifrar una copia anterior", "err", err)
				continue
			}
			os.Remove(f)
			return fmt.Errorf("cifrar: %w", err)
		}
	}
	return nil
}

func (u *updater) pruneBackups() {
	dumps, _ := filepath.Glob(u.path("backups", "*.dump"))
	cifradas, _ := filepath.Glob(u.path("backups", "*.dump.*"))
	dumps = append(dumps, cifradas...)
	slices.Sort(dumps) // el nombre empieza por la fecha y la hora
	for len(dumps) > keepBackups {
		os.Remove(dumps[0])
		dumps = dumps[1:]
	}
}

// instaladas son las releases que hay en el móvil, de la más nueva a la más vieja.
func (u *updater) instaladas() []string {
	entries, _ := os.ReadDir(u.path("releases"))
	var tags []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasSuffix(e.Name(), ".tmp") {
			tags = append(tags, e.Name())
		}
	}
	slices.Sort(tags) // los tags empiezan por fecha y hora
	slices.Reverse(tags)
	return tags
}

// prune deja la release activa, la anterior, las que alguien sigue ejecutando
// (maxViejas como mucho) y las más nuevas hasta keepReleases, antes las que
// funcionaron que las descartadas. La activa y la anterior no se borran nunca. A quien
// ejecute una que se borra no le pasa nada: se reinicia con la siguiente versión.
func (u *updater) prune(ctx context.Context) {
	restos, _ := filepath.Glob(u.path("releases", "*.tmp"))
	for _, d := range restos {
		os.RemoveAll(d)
	}
	cur := u.currentTag()
	if cur == "" {
		return
	}
	keep := []string{cur}
	if a := u.estado().Anterior; a != "" && a != cur {
		keep = append(keep, a)
	}
	viejas := 0
	// Aunque llegue TERM: sin preguntar a sv, parecería que no las usa nadie.
	for _, t := range u.enUso(context.WithoutCancel(ctx)) {
		if viejas < maxViejas && !slices.Contains(keep, t) {
			keep = append(keep, t)
			viejas++
		}
	}
	bad := u.descartados()
	var buenas, malas []string
	for _, t := range u.instaladas() {
		switch {
		case slices.Contains(keep, t):
		case slices.Contains(bad, t):
			malas = append(malas, t)
		default:
			buenas = append(buenas, t)
		}
	}
	for i, t := range append(buenas, malas...) {
		if i >= keepReleases-len(keep) {
			os.RemoveAll(u.path("releases", t))
		}
	}
	u.pruneVendors()
	u.podaGrupos()
}
