package gateway

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"homeserver/platform/servicios"
)

// Varias apps pueden compartir proceso: una unidad («units» en apps.json), que corre en
// el servicio de una de ellas. Cada app conserva su puerto, así que a la pasarela solo
// le importa al enseñar los servicios, al reiniciar y al avisar. Quién corre dónde se
// mira en el disco cada vez: lo decide el updater, y puede tenerlas agrupadas o, si
// juntas no iban bien, cada una por su lado.

// apagada dice si una persona ha apagado el servicio con un fichero down. En las de una
// unidad, el down que pone el updater es otro.
func (g *gateway) apagada(name string) bool { return servicios.State(g.svDir, name) == servicios.Off }

// reparto dice en qué servicio corre ahora cada app de una unidad; vacío, en ninguno.
type reparto map[string]string

func (g *gateway) reparto() reparto {
	r := reparto{}
	for _, u := range g.unidades {
		for _, a := range u.Apps {
			r[a] = servicios.Of(g.svDir, g.unidades, a)
		}
	}
	return r
}

// unidadDe es la unidad de la app en apps.json, vaya ahora agrupada o no.
func (g *gateway) unidadDe(app string) (servicios.Unit, bool) {
	i := slices.IndexFunc(g.unidades, func(u servicios.Unit) bool { return slices.Contains(u.Apps, app) })
	if i < 0 {
		return servicios.Unit{}, false
	}
	return g.unidades[i], true
}

// proceso son las apps que corren con esta, contándola, y el nombre de su unidad. Vacío
// si va sola: reiniciarla no toca a las demás.
func (g *gateway) proceso(r reparto, app string) (unidad string, apps []string) {
	u, ok := g.unidadDe(app)
	if !ok || r[app] == "" {
		return "", nil
	}
	for _, a := range u.Apps {
		if r[a] == r[app] {
			apps = append(apps, a)
		}
	}
	if len(apps) < 2 {
		return "", nil
	}
	return u.Name, apps
}

// unitStatus es una unidad que no va agrupada, y por qué.
type unitStatus struct {
	Name   string
	Reason string // vacío: aún no se ha agrupado
}

// separadas son las unidades cuyas apps corren cada una en su proceso, que gasta más
// memoria.
func (g *gateway) separadas() []unitStatus {
	var out []unitStatus
	r := g.reparto()
	for _, u := range g.unidades {
		hosts := map[string]bool{}
		st := unitStatus{Name: u.Name}
		for _, a := range u.Apps {
			if r[a] != "" {
				hosts[r[a]] = true
			}
		}
		if len(hosts) > 1 {
			st.Reason = g.motivoSeparada(g.currentTag())
			out = append(out, st)
		}
	}
	return out
}

// motivoSeparada es por qué una versión va con una app por proceso, según el
// historial del updater; vacío si no dice nada.
func (g *gateway) motivoSeparada(tag string) string {
	for e := range lineasJSONL[deployEvent](g.deploysPath()) {
		if e.Event == eventoSeparada && e.Tag == tag {
			return cmp.Or(truncateRunes(strings.TrimRight(e.Detail, ". \n"), 300), "No se sabe por qué")
		}
	}
	return ""
}

// eventoSeparada es lo que apunta el updater cuando deja una versión con una app por
// proceso: agrupadas no respondían, o se ha pedido a mano.
const eventoSeparada = "separada"

var (
	errApagada  = errors.New("está apagado a propósito")
	errRetirada = errors.New("la app está retirada")
)

// restartService reinicia el servicio en el que corre name, y dice qué unidad era si con
// él se han reiniciado más apps.
func (g *gateway) restartService(ctx context.Context, name string) (unidad string, err error) {
	if !validTokenName(name) {
		return "", fmt.Errorf("servicio no válido")
	}
	if slices.Contains(g.retiradas, name) {
		return "", errRetirada
	}
	if _, err := os.Stat(filepath.Join(g.svDir, name, "run")); err != nil {
		return "", fmt.Errorf("no existe el servicio %s", name)
	}
	if g.apagada(name) {
		return "", errApagada
	}
	// El servicio de una app agrupada está parado: levantarlo la pondría a pelear por el
	// puerto con la unidad.
	host := servicios.Of(g.svDir, g.unidades, name)
	if host == "" {
		return "", fmt.Errorf("%s no corre en ningún servicio", name)
	}
	unidad, _ = g.proceso(g.reparto(), name)
	dir := filepath.Join(g.svDir, host)
	if name == "gateway" {
		// Reiniciarse a sí misma cortaría la respuesta: lo hace después.
		go func() {
			time.Sleep(time.Second)
			g.runSV(context.Background(), "restart", dir)
		}()
		return "", nil
	}
	// Una unidad tarda en parar hasta casi los 7 s que espera sv si no se le dice otra cosa.
	if out, err := g.runSV(ctx, "-w", "15", "restart", dir); err != nil {
		return "", fmt.Errorf("%v: %s", err, out)
	}
	return unidad, nil
}

// runSV ejecuta sv, la orden de runit.
func (g *gateway) runSV(ctx context.Context, args ...string) ([]byte, error) {
	if g.sv != nil {
		return g.sv(ctx, args...)
	}
	return exec.CommandContext(ctx, "sv", args...).CombinedOutput()
}

// sinRetiradas quita de una lista de apps las retiradas.
func (g *gateway) sinRetiradas(apps []string) []string {
	return slices.DeleteFunc(slices.Clone(apps), func(a string) bool { return slices.Contains(g.retiradas, a) })
}

// porUnidad junta las apps de una misma unidad; las demás van solas.
func (g *gateway) porUnidad(apps []appStatus) [][]appStatus {
	var out [][]appStatus
	donde := map[string]int{}
	for _, a := range apps {
		u, ok := g.unidadDe(a.Name)
		if i, seen := donde[u.Name]; ok && seen {
			out[i] = append(out[i], a)
			continue
		}
		if ok {
			donde[u.Name] = len(out)
		}
		out = append(out, []appStatus{a})
	}
	return out
}

func (g *gateway) nombreUnidad(apps []appStatus) string {
	u, _ := g.unidadDe(apps[0].Name)
	return u.Name
}

func nombres(apps []appStatus) []string {
	var out []string
	for _, a := range apps {
		out = append(out, a.Name)
	}
	return out
}

// lista escribe nombres seguidos: «agenda, cartera y casa».
func lista(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " y " + names[last]
}
