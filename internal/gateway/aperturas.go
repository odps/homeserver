package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"homeserver/platform/statefile"
)

// Cuántas veces se abre cada app al día: es lo que dirá cuáles se usan. Solo el número, sin de
// quién, ni a qué hora, ni qué página. Quién la ha abierto hace un rato se sabe en memoria, para
// no contarlo dos veces, y no se guarda.
//
// Una apertura es la primera petición de una persona a una app en ratoApertura: el resto es
// seguir en ella. Cuentan las páginas y, de la app de Android, solo lo que escribe: lo que lee
// lo pide también ella sola, sin que nadie la abra, y desde aquí no se distingue.

const (
	ratoApertura  = 30 * time.Minute
	diasAperturas = 180 // lo que se guarda, como la auditoría
)

type aperturas struct {
	path string

	mu    sync.Mutex
	dias  map[string]map[string]int // día (AAAA-MM-DD) → app → veces; nil: sin leer
	antes map[string]time.Time      // «cuenta app» → la última petición
	sucio bool
}

func newAperturas(path string) *aperturas {
	return &aperturas{path: path, antes: map[string]time.Time{}}
}

// lee carga el fichero la primera vez. Uno que no se entiende se da por perdido: es un recuento.
// Con a.mu tomado.
func (a *aperturas) lee() error {
	if a.dias != nil {
		return nil
	}
	b, err := os.ReadFile(a.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dias := map[string]map[string]int{}
	if json.Unmarshal(b, &dias) != nil || dias == nil {
		dias = map[string]map[string]int{}
	}
	a.dias = dias
	return nil
}

// abre apunta que esa cuenta está en la app.
func (a *aperturas) abre(cuenta, app string, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	clave := cuenta + " " + app
	antes, estaba := a.antes[clave]
	a.antes[clave] = now
	if estaba && now.Sub(antes) < ratoApertura && !delFuturo(antes, now) || a.lee() != nil {
		return
	}
	dia := now.In(madrid).Format(time.DateOnly)
	if a.dias[dia] == nil {
		a.dias[dia] = map[string]int{}
	}
	a.dias[dia][app]++
	a.sucio = true
}

// repaso guarda lo contado y tira lo que ha cumplido su plazo. Va cada minuto y al parar: en un
// apagón se pierde, como mucho, el último.
func (a *aperturas) repaso(now time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for clave, t := range a.antes {
		if now.Sub(t) >= ratoApertura || delFuturo(t, now) {
			delete(a.antes, clave)
		}
	}
	if err := a.lee(); err != nil {
		return err
	}
	limite := now.In(madrid).AddDate(0, 0, -diasAperturas).Format(time.DateOnly)
	for dia := range a.dias {
		if dia <= limite {
			delete(a.dias, dia)
			a.sucio = true
		}
	}
	if !a.sucio {
		return nil
	}
	b, err := json.Marshal(a.dias)
	if err != nil {
		return err
	}
	if err := statefile.Write(a.path, b); err != nil {
		return err
	}
	a.sucio = false
	return nil
}

// aperturasVista es una app en Administración.
type aperturasVista struct {
	App              string
	Hoy, Semana, Mes int
	Dias             int    // de los últimos 30, en cuántos se abrió
	Ultima           string // el último día que se abrió; vacío, no consta
}

// vista son las apps de la más abierta en 30 días a la que menos; desde, el primer día que consta.
func (a *aperturas) vista(apps []string, now time.Time) (out []aperturasVista, desde string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lee() != nil {
		return nil, ""
	}
	hace := func(n int) string { return now.In(madrid).AddDate(0, 0, -n).Format(time.DateOnly) }
	hoy, semana, mes := hace(0), hace(6), hace(29)
	for _, app := range apps {
		v := aperturasVista{App: app}
		for dia, n := range a.dias {
			if n[app] == 0 {
				continue
			}
			if dia == hoy {
				v.Hoy = n[app]
			}
			if dia >= semana {
				v.Semana += n[app]
			}
			if dia >= mes {
				v.Mes += n[app]
				v.Dias++
			}
			v.Ultima = max(v.Ultima, dia)
		}
		out = append(out, v)
	}
	for dia := range a.dias {
		if desde == "" || dia < desde {
			desde = dia
		}
	}
	slices.SortStableFunc(out, func(x, y aperturasVista) int {
		if x.Mes != y.Mes {
			return y.Mes - x.Mes
		}
		return strings.Compare(x.App, y.App)
	})
	return out, desde
}

// apuntaApertura cuenta la petición si es de alguien que está usando la app.
func (g *gateway) apuntaApertura(r *http.Request, app string) {
	q, _ := quienDe(r)
	if g.aperturas == nil || q.User == "" {
		return
	}
	switch q.Via {
	case "web":
		// Ni los iconos y estilos que pide otra página, ni lo que el navegador adelanta.
		switch r.Header.Get("Sec-Fetch-Dest") {
		case "", "document", "empty":
		default:
			return
		}
		if strings.Contains(r.Header.Get("Sec-Purpose"), "prefetch") {
			return
		}
	case "app":
		if r.Header.Get("Idempotency-Key") == "" { // la llevan las que escriben, y solo ellas
			return
		}
	default:
		return
	}
	g.aperturas.abre(q.User, app, g.clock())
}

func (g *gateway) guardaAperturas(now time.Time) {
	if g.aperturas == nil {
		return
	}
	if err := g.aperturas.repaso(now); err != nil {
		g.log.Error("aperturas", "err", err)
	}
}
