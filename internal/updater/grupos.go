package updater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/servicios"
)

// Una release con unidades se prueba agrupada. Si así no responde y con una app por proceso
// sí, se queda separada: la versión es buena, y la forma, no. No se vuelve a probar hasta
// otra release o hasta «updater agrupar».

// grupo es cómo le ha ido a una release con sus unidades. Va en el estado, por tag. Un
// updater de antes no lo conoce y lo borra al escribir: entonces se empieza de cero.
type grupo struct {
	// Veces son los montajes empezados y sin acabar de comprobar. Si no es 0, hay uno a
	// medias: el updater murió, o la orden que lo hacía.
	Veces int `json:"veces,omitempty"`
	// Bien: alguna vez ha respondido agrupada. Desde entonces ningún fallo la separa: sería
	// de otra cosa, no de la forma.
	Bien bool `json:"bien,omitempty"`
	// Motivo, si no está vacío, es por qué va separada, y Avisada, que ya está en el
	// historial.
	Motivo  string `json:"motivo,omitempty"`
	Avisada bool   `json:"avisada,omitempty"`
}

// interrupciones son los montajes agrupados a medias que se admiten antes de separar: que el
// updater muera siempre ahí puede ser culpa de la unidad.
const interrupciones = 2

func (u *updater) grupo(tag string) grupo {
	if g := u.estado().Grupos[tag]; g != nil {
		return *g
	}
	return grupo{}
}

// anotaGrupo cambia lo que se sabe de un tag, solo si cambia algo.
func (u *updater) anotaGrupo(tag string, cambia func(*grupo)) error {
	g := u.grupo(tag)
	antes := g
	if cambia(&g); g == antes {
		return nil
	}
	return u.anota(func(s *estado) {
		if s.Grupos == nil {
			s.Grupos = map[string]*grupo{}
		}
		s.Grupos[tag] = &g
	})
}

func (u *updater) olvidaGrupo(tag string) error {
	if u.grupo(tag) == (grupo{}) {
		return nil
	}
	return u.anota(func(s *estado) { delete(s.Grupos, tag) })
}

// separada dice si la release va con una app por proceso.
func separada(m manifest, g grupo) bool { return len(m.Units) == 0 || g.Motivo != "" }

// sinVeredicto es un intento que no dice nada de la release ni de su forma: no se ha podido
// escribir, preparar o esperar, o la base está caída. Se repite en la vuelta siguiente.
type sinVeredicto struct{ err error }

func (s *sinVeredicto) Error() string { return s.err.Error() }
func (s *sinVeredicto) Unwrap() error { return s.err }

// pon deja en marcha la release de e, agrupada si tiene unidades, y comprueba que responde.
// Si agrupada no, la separa. Un error es que no responde de ninguna forma, o que no se ha
// podido saber (sinVeredicto).
func (u *updater) pon(ctx context.Context, e encargo) error {
	g := u.grupo(e.tag)
	if separada(e.m, g) {
		err := u.intenta(ctx, e, true, e.version)
		u.avisaSeparada(e, err)
		return err
	}
	motivo := errors.New("agrupar se interrumpió dos veces")
	if g.Bien || g.Veces < interrupciones {
		motivo = u.intenta(ctx, e, false, e.version)
		if motivo == nil || !u.esDeLaForma(e, motivo) {
			return motivo
		}
		e.todo = false // eso ya está hecho
	}

	u.log.Error("agrupada no responde; sigo con una app por proceso", "tag", e.tag, "err", motivo)
	if err := u.anotaGrupo(e.tag, func(g *grupo) { g.Motivo = motivo.Error() }); err != nil && !e.version {
		u.pendiente = true
		return err
	}
	err := u.intenta(ctx, e, true, e.version && g.Veces >= interrupciones)
	if err != nil && e.version {
		// No era la forma. Se vuelve atrás y, si esta versión se prueba otra vez, de cero.
		u.olvidaGrupo(e.tag)
		return fmt.Errorf("%w\nCon las apps juntas tampoco: %w", err, motivo)
	}
	u.avisaSeparada(e, err)
	return err
}

// esDeLaForma dice si el fallo puede ser de llevar varias apps en un proceso.
func (u *updater) esDeLaForma(e encargo, err error) bool {
	var sin *sinVeredicto
	var f *fallos
	if errors.As(err, &sin) || !errors.As(err, &f) || f.miembros == 0 {
		return false
	}
	// En un cambio de versión, si también falla otra cosa se vuelve atrás ya.
	return !u.grupo(e.tag).Bien && (!e.version || f.otros == 0)
}

// avisaSeparada deja en el historial, una vez, que la release va con una app por proceso.
// err es lo que aun así no responde.
func (u *updater) avisaSeparada(e encargo, err error) {
	g := u.grupo(e.tag)
	var sin *sinVeredicto
	if g.Motivo == "" || g.Avisada || errors.As(err, &sin) || err != nil && e.version {
		return
	}
	detail := g.Motivo
	if err != nil {
		detail = "ATENCIÓN: así tampoco responde todo: " + err.Error() + "\nMotivo de separarla: " + detail
	}
	if u.anotaGrupo(e.tag, func(g *grupo) { g.Avisada = true }) == nil {
		u.event("separada", e.tag, "", detail)
	}
}

// intenta monta la release en una forma y la comprueba. nueva: es la primera vez en este
// cambio de versión, y decide elige qué se reinicia. Mientras tanto Veces no es 0; si no
// llega a haber veredicto, se queda como estaba.
func (u *updater) intenta(ctx context.Context, e encargo, suelta, nueva bool) error {
	r := u.reparto(e.m, suelta)
	antes := u.grupo(e.tag).Veces
	if len(e.m.Units) > 0 && (antes > 0 || !u.enDisco(r)) {
		err := u.anotaGrupo(e.tag, func(g *grupo) { g.Veces = antes + 1 })
		if err != nil && !e.version {
			// Sin poder contarlo no se empieza: se repetiría sin fin.
			u.pendiente = true
			return &sinVeredicto{fmt.Errorf("no se puede guardar el estado: %w", err)}
		}
	}
	err := u.montaYComprueba(ctx, e, r, nueva)
	var sin *sinVeredicto
	mudo := errors.As(err, &sin)
	if !e.version {
		u.pendiente = mudo
	}
	if len(e.m.Units) > 0 {
		u.anotaGrupo(e.tag, func(g *grupo) {
			g.Veces = 0
			if mudo {
				g.Veces = antes
			}
			g.Bien = g.Bien || err == nil && !suelta
		})
	}
	return err
}

func (u *updater) montaYComprueba(ctx context.Context, e encargo, r []servicio, nueva bool) error {
	s, svErr := u.monta(ctx, e, r, nueva)
	if s.servicio == nil {
		return &sinVeredicto{svErr} // no se ha llegado a tocar nada
	}
	if e.despues != nil {
		if err := e.despues(ctx); err != nil {
			return &sinVeredicto{errors.Join(err, svErr)}
		}
	}
	err := u.checkAll(ctx, e.m, e.tag, r, s)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return &sinVeredicto{err} // al updater le ha llegado TERM
	}
	if berr := u.base(ctx); berr != nil {
		return &sinVeredicto{fmt.Errorf("PostgreSQL no responde: %w\n%w", berr, err)}
	}
	return errors.Join(err, svErr)
}

// asienta deja la versión activa aprovisionada y en marcha, sin cambiar de versión. Monta lo
// primero, que no necesita ni la red ni la base; a la base la espera hasta plazo.
func (u *updater) asienta(ctx context.Context, plazo time.Duration) error {
	tag := u.currentTag()
	if tag == "" {
		return nil
	}
	m, err := u.manifest(tag)
	if err != nil {
		return err
	}
	// Clave nueva (la primera vez, o porque se borró): las apps y la pasarela tienen que
	// leer la misma.
	nueva, errClave := u.ensureProxyKey()
	u.claveNueva = u.claveNueva || nueva
	err = u.pon(ctx, encargo{m: m, tag: tag, todo: u.claveNueva, despues: func(ctx context.Context) error {
		u.claveNueva = false // ya se ha reiniciado todo
		if errClave != nil {
			return errClave
		}
		if err := u.ensureVendors(ctx, m, tag); err != nil {
			return err
		}
		if err := u.retry(ctx, plazo, func() error { return u.base(ctx) }); err != nil {
			return fmt.Errorf("PostgreSQL no responde: %w", err)
		}
		plazo = 0
		return u.provisionApps(ctx, m)
	}})
	return err
}

// revisa mira en cada vuelta que la versión activa siga como toca. Solo lee ficheros,
// salvo que haya que arreglar algo.
func (u *updater) revisa(ctx context.Context) error {
	tag := u.currentTag()
	if tag == "" {
		return nil
	}
	m, err := u.manifest(tag)
	if err != nil {
		return err
	}
	g := u.grupo(tag)
	r := u.reparto(m, separada(m, g))
	if g.Veces > 0 {
		u.log.Warn("un montaje se quedó a medias", "tag", tag)
		return u.asienta(ctx, 0)
	}
	if u.pendiente || !u.enDisco(r) {
		// Montar levantaría lo que alguien ha parado, quizá para restaurar sus datos. Se
		// espera a que lo vuelva a poner; lo mismo hace arrancar el updater.
		if p := u.paradasAMano(r); len(p) > 0 {
			u.log.Warn("hay algo que arreglar, pero espero: alguien ha parado un servicio", "servicios", strings.Join(p, " "))
			return nil
		}
		return u.asienta(ctx, 0)
	}
	// Un «sv restart gastos» a mano arranca una copia que se pelea con la unidad.
	var paran []string
	for _, s := range r {
		if s.down == servicios.Marked && !s.va && u.enMarcha(s.name) {
			paran = append(paran, s.name)
		}
	}
	return u.sv(ctx, "force-stop", paran...)
}

// cede dice si le toca seguir al updater de la versión activa, que ya no es este. Si es uno
// que no sabe de unidades, le deja todo suelto y en marcha, y en el disco de verdad: no
// siempre lo ha hecho sueltaAntes (alguien puede haber cambiado current a mano, o haber
// vuelto con «releases/<tag>/bin/updater volver»).
func (u *updater) cede(ctx context.Context) bool {
	if !u.updaterChanged() {
		return false
	}
	tag := u.currentTag()
	if m, err := u.manifest(tag); err == nil && len(m.Units) == 0 {
		if _, err := u.monta(ctx, encargo{m: m, tag: tag}, u.reparto(m, true), false); err != nil {
			u.log.Error("dejar una app por proceso", "err", err)
		}
		sincroniza()
	}
	return true
}

// baseViva mira que PostgreSQL atienda.
func (u *updater) baseViva(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, u.cfg.AdminDSN)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	return conn.Ping(ctx)
}

// podaGrupos olvida las releases que ya no están.
func (u *updater) podaGrupos() {
	hay := u.instaladas()
	sobra := func(tag string, _ *grupo) bool { return !slices.Contains(hay, tag) }
	for tag, g := range u.estado().Grupos {
		if sobra(tag, g) {
			u.anota(func(s *estado) { maps.DeleteFunc(s.Grupos, sobra) })
			return
		}
	}
}

// grupoCmd es «updater separar [motivo…]» y «updater agrupar», para la release activa.
func grupoCmd(ctx context.Context, orden string, args []string, out io.Writer) error {
	home, _ := os.UserHomeDir()
	if err := cargaEnv(filepath.Join(env("SRV_DIR", filepath.Join(home, "srv")), "env", "updater.env")); err != nil {
		return err
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	u := newUpdater(cfg, logger())
	suelta, err := u.bloquea(ctx, func() {
		fmt.Fprintln(out, "El updater está cambiando o comprobando la versión; espero a que acabe…")
	})
	if err != nil {
		return err
	}
	defer suelta()
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM, syscall.SIGPIPE)
	if orden == "separar" {
		err = u.separa(ctx, strings.Join(args, " "))
	} else {
		err = u.agrupa(ctx)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Hecho: %s responde, %s.\n", u.currentTag(), map[string]string{
		"separar": "con una app por proceso. Así seguirá hasta otra versión o «updater agrupar»",
		"agrupar": "con sus apps agrupadas"}[orden])
	return nil
}

// separa pone la release activa con una app por proceso. Con el cerrojo echado.
func (u *updater) separa(ctx context.Context, motivo string) error {
	tag, err := u.conUnidades(ctx)
	if err != nil {
		return err
	}
	if g := u.grupo(tag); g.Motivo != "" {
		return fmt.Errorf("%s ya va con una app por proceso: %s", tag, g.Motivo)
	}
	if motivo == "" {
		motivo = "sin motivo apuntado"
	}
	if err := u.anotaGrupo(tag, func(g *grupo) { g.Motivo = "a mano: " + motivo }); err != nil {
		return err
	}
	return u.asienta(ctx, 0)
}

// agrupa vuelve a probar las unidades de la release activa. Con el cerrojo echado.
func (u *updater) agrupa(ctx context.Context) error {
	tag, err := u.conUnidades(ctx)
	if err != nil {
		return err
	}
	if err := u.olvidaGrupo(tag); err != nil {
		return err
	}
	if err := u.asienta(ctx, 0); err != nil {
		return err
	}
	if g := u.grupo(tag); g.Motivo != "" {
		return fmt.Errorf("agrupada no responde; sigue con una app por proceso, y así sí: %s", g.Motivo)
	}
	return nil
}

func (u *updater) conUnidades(ctx context.Context) (string, error) {
	if err := u.retoma(ctx); err != nil {
		u.log.Error("terminar el cambio que estaba a medias", "err", err)
	}
	tag := u.currentTag()
	m, err := u.manifest(tag)
	if err == nil && len(m.Units) == 0 {
		err = fmt.Errorf("la versión activa, %s, no agrupa ninguna app", tag)
	}
	return tag, err
}
