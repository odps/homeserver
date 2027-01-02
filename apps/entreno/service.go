package entreno

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/app"
	"homeserver/platform/jobs"
	"homeserver/platform/ops"
)

type service struct {
	store   store
	log     *slog.Logger
	imports *imports
	photos  *photoFiles   // fotos de progreso, cifradas en disco
	off     *offClient    // Open Food Facts (productos envasados)
	agenda  *agendaClient // nil: sin agenda (tests)
	now     func() time.Time
	reg     *ops.Registry

	agendaJob *jobs.Job // syncAll, una vez al día
}

func (s *service) newTasks() *jobs.Loop {
	s.agendaJob = &jobs.Job{Name: "rutinas a la agenda", Do: s.syncAll, Retry: agendaRetry}
	return jobs.New(s.log, s.now, &jobs.Job{Name: "lo caducado", Do: s.reg.Purge}, s.agendaJob)
}

func newService(env *app.Env, now func() time.Time) *service {
	s := &service{store: store{db: env.DB, box: env.Box}, log: env.Log, imports: newImports(), photos: newPhotoFiles(env.DataDir, env.Box), now: now}
	s.reg = newOps(env, s)
	s.store.write = s.reg.Write
	return s
}

func (s *service) clock() time.Time { return s.now() }

// recordResult es lo que se ha apuntado de un texto.
type recordResult struct {
	SessionID int64         `json:"sesion"`
	Saved     []exerciseLog `json:"apuntados"`
	Unknown   []string      `json:"sin_reconocer,omitempty"`
	Likely    []likeness    `json:"parecidos,omitempty"` // de Unknown, los que se parecen a alguno
	Notes     []string      `json:"notas,omitempty"`
}

// likeness es un nombre que no se ha reconocido, pero se parece a un ejercicio: hay que preguntar.
type likeness struct {
	Name     string `json:"escrito"`
	Key      string `json:"clave"`
	Exercise string `json:"se_parece_a"`
}

// likely son, de unos nombres sin reconocer, los que se parecen a un ejercicio.
func (m *matcher) likely(names []string) (out []likeness) {
	for _, n := range dedupe(names) {
		if key, how := m.match(n); how != matchNone {
			out = append(out, likeness{n, key, m.name(key)})
		}
	}
	return out
}

// record apunta un texto en el formato de las notas en la sesión de ese día
// (la crea si no hay). Los nombres que no reconoce, o que solo se parecen, no se
// guardan: se devuelven para asignarlos.
func (s *service) record(ctx context.Context, owner, text string, at time.Time, source string) (recordResult, error) {
	nm, err := s.store.matcherFor(ctx, owner)
	if err != nil {
		return recordResult{}, err
	}
	exs, notes := parseText(text, nm)
	var res recordResult
	for _, e := range exs {
		if e.Key == "" {
			res.Unknown = append(res.Unknown, e.Name)
			continue
		}
		res.Saved = append(res.Saved, e)
	}
	res.Notes = notes
	res.Likely = nm.likely(res.Unknown)
	if len(res.Saved) == 0 {
		if len(res.Unknown) > 0 {
			msg := fmt.Sprintf("no reconozco %s: dime a qué ejercicio corresponde", strings.Join(res.Unknown, ", "))
			for _, l := range res.Likely {
				msg += fmt.Sprintf(". «%s» se parece a «%s» (%s): ¿es ese?", l.Name, l.Exercise, l.Key)
			}
			return res, app.Bad(msg)
		}
		return res, app.Bad("no he encontrado ningún ejercicio (escribe, por ejemplo: «Lat machine 3x10 50kg rir 2»)")
	}
	// Mirar si ya hay sesión y escribir en ella van con el mismo cerrojo: entre medias, la app
	// del móvil puede crearla o quitarla.
	err = s.store.change(ctx, owner, func(tx pgx.Tx) error {
		st := s.store
		st.db, st.write = tx, nil
		if id, ok := st.sessionOn(ctx, owner, at, ""); ok {
			res.SessionID = id
			return st.addToSession(ctx, owner, id, notes, res.Saved)
		}
		var err error
		res.SessionID, err = st.saveSession(ctx, owner, at, source, notes, res.Saved)
		return err
	})
	return res, err
}

// ---- Importación ----

type importPreview struct {
	ID       string
	Owner    string
	Created  time.Time
	Sessions []importSession
	Unknown  map[string]int // nombre → veces
	Likely   []likeness
	Already  int // días que ya estaban importados
}

// imports guarda las vistas previas media hora (en memoria: el fichero no
// se guarda en ningún sitio).
type imports struct {
	mu sync.Mutex
	m  map[string]*importPreview
}

func newImports() *imports { return &imports{m: map[string]*importPreview{}} }

func (im *imports) put(p *importPreview) {
	im.mu.Lock()
	defer im.mu.Unlock()
	for id, x := range im.m {
		if time.Since(x.Created) > 30*time.Minute || x.Owner == p.Owner {
			delete(im.m, id)
		}
	}
	im.m[p.ID] = p
}

func (im *imports) get(owner, id string) (*importPreview, bool) {
	im.mu.Lock()
	defer im.mu.Unlock()
	p, ok := im.m[id]
	if !ok || p.Owner != owner || time.Since(p.Created) > 30*time.Minute {
		return nil, false
	}
	return p, true
}

func (im *imports) drop(id string) {
	im.mu.Lock()
	defer im.mu.Unlock()
	delete(im.m, id)
}

// previewImport lee una exportación de WhatsApp y prepara la vista previa.
func (s *service) previewImport(ctx context.Context, owner, text string) (*importPreview, error) {
	nm, err := s.store.matcherFor(ctx, owner)
	if err != nil {
		return nil, err
	}
	sessions := chatSessions(parseChat(text, madrid), nm)
	if len(sessions) == 0 {
		return nil, app.Bad("no he encontrado entrenos en el fichero: ¿es la exportación del chat (.txt o .md)?")
	}
	b := make([]byte, 8)
	rand.Read(b)
	p := &importPreview{ID: hex.EncodeToString(b), Owner: owner, Created: time.Now(), Sessions: sessions, Unknown: map[string]int{}}
	for _, x := range sessions {
		for n, c := range unknownNames(x.Exercises) {
			p.Unknown[n] += c
		}
		if _, ok := s.store.sessionOn(ctx, owner, x.Day, "whatsapp"); ok {
			p.Already++
		}
	}
	p.Likely = nm.likely(sortedKeys(p.Unknown))
	s.imports.put(p)
	return p, nil
}

// confirmImport guarda la importación. mapping dice qué hacer con cada
// nombre sin reconocer: una clave del catálogo, «nuevo» (ejercicio propio) o
// «» (no importarlo). Los días ya importados se saltan.
func (s *service) confirmImport(ctx context.Context, owner, id string, mapping map[string]string) (saved, skipped int, err error) {
	p, ok := s.imports.get(owner, id)
	if !ok {
		return 0, 0, app.Bad("la vista previa ha caducado: vuelve a subir el fichero")
	}
	custom, err := s.store.customs(ctx, owner)
	if err != nil {
		return 0, 0, err
	}
	keys := map[string]string{}
	for name := range p.Unknown {
		switch to := mapping[name]; {
		case to == "":
		case to == "nuevo":
			key, err := s.store.addCustom(ctx, owner, name, "reps")
			if err != nil {
				return 0, 0, err
			}
			keys[name] = key
			s.store.setAlias(ctx, owner, name, key)
		default:
			if _, ok := lookup(to); !ok && custom[to].Name == "" {
				return 0, 0, app.Bad(fmt.Sprintf("ejercicio desconocido: %s", to))
			}
			keys[name] = to
			if err := s.store.setAlias(ctx, owner, name, to); err != nil {
				return 0, 0, err
			}
		}
	}
	for _, x := range p.Sessions {
		if _, ok := s.store.sessionOn(ctx, owner, x.Day, "whatsapp"); ok {
			skipped++
			continue
		}
		exs := make([]exerciseLog, 0, len(x.Exercises))
		for _, e := range x.Exercises {
			if e.Key == "" {
				e.Key = keys[e.Name]
				e.Sets = slices.Clone(e.Sets) // la vista previa se puede confirmar otra vez
				e.measure((&matcher{customs: custom}).kind(e.Key))
			}
			if e.Key != "" {
				exs = append(exs, e)
			}
		}
		if len(exs) == 0 {
			continue
		}
		if _, err := s.store.saveSession(ctx, owner, x.Start, "whatsapp", x.Notes, exs); err != nil {
			return saved, skipped, err
		}
		saved++
	}
	s.imports.drop(id)
	return saved, skipped, nil
}

// ---- Cálculos ----

// Hasta dónde se estima el 1RM: repeticiones hechas, y con las que quedaban. Con más, la fórmula
// se dispara (50 con 45 kg darían 120).
const (
	max1RM        = 12
	max1RMReserve = 15
)

// e1RM es el máximo estimado a una repetición, o 0 si de esa serie no se puede sacar.
func e1RM(st setLog) float64 {
	if st.Type == setRamp || st.Reps > max1RM || st.reserve() > max1RMReserve {
		return 0
	}
	return epley(st)
}

// reserve son las repeticiones que se podían hacer: las hechas y el RIR.
func (st setLog) reserve() int {
	if st.RIR != nil {
		return st.Reps + *st.RIR
	}
	return st.Reps
}

// epley es la fórmula del 1RM, sin tope: para comparar un ejercicio consigo mismo.
func epley(st setLog) float64 {
	switch {
	case st.Kg <= 0 || st.Reps <= 0:
		return 0
	case st.reserve() == 1:
		return st.Kg
	}
	return math.Round(st.Kg*(1+float64(st.reserve())/30)*10) / 10
}

// best es la mejor serie de un ejercicio y su 1RM estimado. Si de ninguna se puede sacar, la de
// más carga y, a igual carga, más repeticiones, segundos o metros.
func best(e exerciseLog) (setLog, float64) {
	var top setLog
	topRM, topV := 0.0, -1.0
	for _, st := range e.Sets {
		if st.Type == setRamp {
			continue
		}
		rm, v := e1RM(st), st.Kg*100000+float64(st.Reps)+float64(st.Seconds)+st.Meters
		if rm > topRM || rm == topRM && v > topV {
			top, topRM, topV = st, rm, v
		}
	}
	return top, topRM
}

// countWork son las series sin las de aproximación.
func countWork(sets []setLog) (n int) {
	for _, st := range sets {
		if st.Type != setRamp {
			n++
		}
	}
	return n
}

// sided dice si la carga es de cada lado: lo dice el catálogo y, en los demás, lo escrito.
func (e exerciseLog) sided() bool {
	ex, _ := lookup(e.Key)
	return ex.PerSide || e.PerSide
}

// summarize resume las series: «3×10 · 50 kg · RIR 2», juntando las iguales.
func summarize(e exerciseLog) string {
	if len(e.Sets) == 0 {
		return "sin series"
	}
	var parts []string
	for i := 0; i < len(e.Sets); {
		j := i
		for j < len(e.Sets) && sameSet(e.Sets[i], e.Sets[j]) {
			j++
		}
		parts = append(parts, setText(j-i, e.Sets[i], e.sided()))
		i = j
	}
	return strings.Join(parts, " + ")
}

func sameSet(a, b setLog) bool {
	ra, rb := -1, -1
	if a.RIR != nil {
		ra = *a.RIR
	}
	if b.RIR != nil {
		rb = *b.RIR
	}
	return a.Reps == b.Reps && a.Seconds == b.Seconds && a.Meters == b.Meters && a.Kg == b.Kg && ra == rb && a.Type == b.Type
}

func setText(n int, st setLog, perSide bool) string {
	if st.Type == setRamp {
		st.Type = ""
		return setText(n, st, perSide) + rampText
	}
	var s string
	switch {
	case st.Reps == 0 && st.Seconds == 0 && st.Meters == 0:
		// «Curl 5kg»: la carga sin repeticiones.
		if st.Kg > 0 {
			s = trimNum(st.Kg) + " kg"
			if perSide {
				s += " por lado"
			}
		} else {
			s = fmt.Sprintf("%d serie", n)
		}
		if st.RIR != nil {
			s += fmt.Sprintf(" · RIR %d", *st.RIR)
		}
		return s
	case st.Seconds > 0:
		s = fmt.Sprintf("%d×%d s", n, st.Seconds)
	case st.Meters > 0:
		s = fmt.Sprintf("%d×%s m", n, trimNum(st.Meters))
	default:
		s = fmt.Sprintf("%d×%d", n, st.Reps)
	}
	if st.Kg > 0 {
		s += " · " + trimNum(st.Kg) + " kg"
		if perSide {
			s += " por lado"
		}
	}
	if st.RIR != nil {
		s += fmt.Sprintf(" · RIR %d", *st.RIR)
	}
	return s
}

// rampText va detrás de una serie que no cuenta; parseRamp lo lee.
const rampText = " · aproximación"

// trimNum es una cifra con los decimales que tenga (dos como mucho) y coma. Sin punto de
// miles: también va en los campos y en los botones, que se vuelven a leer.
func trimNum(f float64) string {
	s := strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", f), "0"), ".")
	return strings.ReplaceAll(s, ".", ",")
}
