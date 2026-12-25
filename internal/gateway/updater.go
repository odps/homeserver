package gateway

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// updaterSignal es la señal que deja el updater al acabar cada vuelta, cada 2 minutos
// (internal/updater/comprobar.go). Si no funciona no hay despliegues, ni copias, ni vuelta
// atrás, y él no lo puede contar.
type updaterSignal struct {
	Turn  time.Time `json:"vuelta"` // última vuelta acabada
	Good  time.Time `json:"bien"`   // última sin error
	Error string    `json:"error"`
}

const (
	// staleUpdater es más de lo que tarda la vuelta más larga: descargar, desplegar y
	// hacer la copia de la noche.
	staleUpdater = 2 * time.Hour
	// failingUpdater deja sitio a un corte de red o a que GitHub no responda.
	failingUpdater = 24 * time.Hour
	// margenUpdater es lo que tarda como mucho en dar su primera señal, y lo que se le
	// da al volver de una suspensión del móvil.
	margenUpdater = 30 * time.Minute
	claveUpdater  = "updater_parado"
)

// updaterProblem dice, si pasa, que el updater no está haciendo su trabajo.
func (g *gateway) updaterProblem(now time.Time) string {
	if _, err := os.Lstat(filepath.Join(g.srvDir, "current")); err != nil {
		return "" // sin ninguna versión instalada no hay updater que valga
	}
	var s updaterSignal
	if b, err := os.ReadFile(filepath.Join(g.srvDir, "state", "updater-vivo.json")); err == nil {
		json.Unmarshal(b, &s)
	}
	// Una fecha del futuro es de cuando el reloj iba mal: no dice nada.
	old := func(t time.Time, d time.Duration) bool { return now.Sub(t) > d || t.Sub(now) > time.Hour }
	switch {
	case s.Turn.IsZero():
		return "El updater todavía no ha dado señales. Si no es que acaba de instalarse, no arranca."
	case old(s.Turn, staleUpdater):
		return "El updater no da señales desde el " + s.Turn.In(madrid).Format("02/01 a las 15:04") + "."
	case old(s.Good, failingUpdater):
		return "El updater falla en todas las vueltas desde el " + s.Good.In(madrid).Format("02/01 a las 15:04") + ": " + truncateRunes(s.Error, 300) + "."
	}
	return ""
}

// alertUpdater avisa, y lo repite cada semana, mientras el updater no funcione.
func (g *gateway) alertUpdater(c alertsConfig, s *alertsState, now time.Time, add func(kind, text string)) {
	p := g.updaterProblem(now)
	s.weekly(claveUpdater, c.Deploys.Failed && p != "", margenUpdater, now,
		fmt.Sprintf("%s Mientras siga así no hay despliegues ni copias de seguridad. Qué hacer: docs/despliegue.md, «El updater no funciona».", p), add)
}

const semana = 7 * 24 * time.Hour

// weekly avisa de algo que sigue mal: la primera vez cuando lleva first así, y luego
// una por semana hasta que se arregla.
func (s *alertsState) weekly(key string, on bool, first time.Duration, now time.Time, text string, add func(kind, text string)) {
	last, seen := s.Since[key]
	switch {
	case !on:
		delete(s.Since, key)
	case !seen || last.After(now): // del futuro: el reloj iba mal
		s.Since[key] = now.Add(first - semana)
	case now.Sub(last) >= semana:
		s.Since[key] = now
		add(key, text)
	}
}
