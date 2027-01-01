package agenda

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"homeserver/platform/app"
)

// extra es la sección de otra app del servidor en el resumen de la mañana:
// sus líneas llegan por POST /interno/hoy (appToday). Cada persona puede
// quitarla en Ajustes o con Talia; si no usa la app, no sale nada.
type extra struct {
	Name  string // app y clave del ajuste
	Title string // título de la sección en el resumen
	Label string // en Ajustes
	Meta  string
	today func(ctx context.Context, owner string) ([]string, error)
}

// extraApps son las apps con sección propia, en el orden del resumen.
var extraApps = []struct {
	name, title, label, meta string
	port                     int
}{
	{"habitos", "✅ Hábitos", "Con tus hábitos de hoy", "Los que tocan y sus rachas. El aviso de cada uno va aparte y se pone en él", 8113},
	{"gastos", "💶 Gastos", "Con tus cobros y presupuestos", "Cobros de hoy y de los próximos días, y presupuestos superados, si usas la app Gastos", 8110},
	{"casa", "🏠 Casa", "Con el precio de la luz y la casa", "Las horas más baratas de la luz y el mantenimiento pendiente, si usas la app Casa", 8111},
	{"coche", "🚗 Coche", "Con el mantenimiento del coche", "Solo si hay algo pendiente, si usas la app Coche", 8112},
	{"series", "📺 Series", "Con los estrenos de tus series", "Los episodios que se estrenan hoy, si usas la app Series y pelis", 8115},
	{"hilo", "🧵 Hilo", "Con tu lectura de hoy", "La lectura que te espera en Hilo, o el repaso que toca, si usas la app", 8117},
	{"leer", "📚 Guardados", "Con lo que tienes guardado para leer", "Cuántos artículos te esperan en Noticias y una sugerencia", 8114},
	{newsApp, "📰 Noticias", "Con los titulares del día", "Lo más importante de hoy, al final del resumen, si usas la app Noticias", 8104},
}

// newsApp va aparte: cierra el resumen (después de «Mañana») y no sale en «lo que te
// queda hoy».
const newsApp = "noticias"

// newExtras prepara las secciones; <APP>_URL cambia la dirección de cada app. signTo es
// env.SignTo.
func newExtras(conf func(key, def string) string, signTo func(app string) func(*http.Request)) []extra {
	var out []extra
	for _, a := range extraApps {
		base := conf(strings.ToUpper(a.name)+"_URL", "http://127.0.0.1:"+strconv.Itoa(a.port))
		out = append(out, extra{Name: a.name, Title: a.title, Label: a.label, Meta: a.meta, today: appToday(a.name, base, signTo(a.name))})
	}
	return out
}

// appSection son las líneas de otra app, con el título de su sección.
type appSection struct {
	name, title string
	lines       []string
}

// fromApps pide a la vez las secciones de las otras apps: una lenta retrasa el resumen lo
// que tarde ella, y no lo que sumen todas. La que falla se queda sin líneas.
func (s *service) fromApps(ctx context.Context, owner string, left bool) []appSection {
	var out []appSection
	var today []func(context.Context, string) ([]string, error)
	add := func(name, title string, f func(context.Context, string) ([]string, error)) {
		out, today = append(out, appSection{name: name, title: title}), append(today, f)
	}
	if s.gym != nil {
		add("entreno", "🏋️ Entreno", s.gym)
	}
	if p, err := s.store.prefs(ctx, owner); err == nil {
		if s.wallet != nil && !p.NoWallet {
			add("cartera", "💰 Cartera", s.wallet)
		}
		for _, e := range s.extras {
			if p.extraOn(e.Name) && !(left && e.Name == newsApp) {
				add(e.Name, e.Title, e.today)
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i, f := range today {
		wg.Go(func() {
			app.Safe(s.log, "resumen: "+out[i].name, func() {
				lines, err := f(ctx, owner)
				if err != nil {
					s.log.Warn("resumen: "+out[i].name, "fallo", errKind(err))
				}
				out[i].lines = bullets(lines)
			})
		})
	}
	wg.Wait()
	return out
}

// extraOn dice si la sección de una app sale en el resumen de esta persona.
func (p prefs) extraOn(name string) bool { return !slices.Contains(p.NoSections, name) }

// setExtra enciende o apaga la sección de una app.
func (p *prefs) setExtra(name string, on bool) {
	p.NoSections = slices.DeleteFunc(p.NoSections, func(n string) bool { return n == name })
	if !on {
		p.NoSections = append(p.NoSections, name)
	}
}

// extraView es una sección para la página de Ajustes.
type extraView struct {
	Name, Label, Meta string
	On                bool
}

func (s *service) extraViews(p prefs) []extraView {
	var out []extraView
	for _, e := range s.extras {
		out = append(out, extraView{e.Name, e.Label, e.Meta, p.extraOn(e.Name)})
	}
	return out
}
