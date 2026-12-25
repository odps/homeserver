package updater

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"homeserver/platform/builds"
	"homeserver/platform/firma"
)

// Qué se reinicia al cambiar de versión: solo lo que en la nueva es otra cosa.
//
// Las apps y los servicios de Go son el mismo binario, hs, que cambia en cada versión.
// Lo que dice si gastos es otro es su huella en builds.json (platform/builds). Se
// compara la de la release que ejecuta el proceso con la de la que se pone, así que una
// app que no cambia puede seguir meses con el hs de una release anterior: /health dice
// entonces la versión de esa, y vale (vale).
//
// Se mira siempre lo que está en marcha y no lo que se cree que se hizo: si un reinicio
// falló o el updater murió a medias, no son lo mismo. Y ante cualquier duda, se
// reinicia: cuesta unos segundos.

const (
	// hsBin es el binario de todo lo de Go; bin/<app> es un enlace a él.
	hsBin = "hs"
	// maxViejas son las releases que se conservan solo porque algo las sigue
	// ejecutando, además de la activa y la anterior: cada una ocupa disco, y su hs, un
	// trozo de memoria que no comparte con los demás. Lo que se quede más atrás se
	// reinicia con la siguiente versión, aunque no haya cambiado: entonces ya se está
	// tocando lo demás, se comprueba y se puede volver atrás.
	maxViejas = 2
	// margenConfig: runit cuenta en segundos enteros lo que lleva en marcha un servicio.
	margenConfig = 2 * time.Second
)

// binarioVivo es el programa que ejecuta un proceso, aunque ya se haya borrado.
type binarioVivo struct {
	ruta string // la que tenía
	info os.FileInfo
	io.ReadCloser
}

// runningBinary abre el programa de un proceso («self», el propio).
func runningBinary(pid string) (*binarioVivo, error) {
	exe := filepath.Join("/proc", pid, "exe")
	ruta, err := os.Readlink(exe)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(exe) // vale aunque el fichero ya no exista
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &binarioVivo{strings.TrimSuffix(ruta, " (deleted)"), info, f}, nil
}

// vivo da el programa que ejecuta un servicio y cuánto lleva en marcha.
func (u *updater) vivo(ctx context.Context, service string) (*binarioVivo, time.Duration, error) {
	out, err := u.exec(ctx, "sv", svArgs("status", filepath.Join(u.cfg.SvDir, service))...)
	if err != nil {
		return nil, 0, fmt.Errorf("sv status: %w", err)
	}
	pid, up, ok := svRunning(string(out))
	if !ok {
		return nil, 0, errors.New("no está en marcha")
	}
	b, err := u.running(pid)
	if err != nil {
		return nil, 0, fmt.Errorf("no se puede leer su binario: %w", err)
	}
	return b, up, nil
}

// releaseDe dice de qué release instalada es el hs que ejecuta un proceso; vacío, si no
// se sabe. Tiene que ser el mismo fichero, no uno que se llame igual: una release se
// puede borrar y volver a bajar.
func (u *updater) releaseDe(b *binarioVivo) string {
	tag := filepath.Base(filepath.Dir(filepath.Dir(b.ruta))) // …/<tag>/bin/hs
	if filepath.Base(b.ruta) != hsBin || !validPart().MatchString(tag) {
		return ""
	}
	info, err := os.Stat(u.path("releases", tag, "bin", hsBin))
	if err != nil || !os.SameFile(info, b.info) {
		return ""
	}
	return tag
}

// builds son las huellas de una release instalada; nil si no las trae (las de antes de
// hs) o no se entienden: entonces nada es igual, y se reinicia.
func (u *updater) builds(tag string) *builds.Builds {
	b, err := builds.Read(u.path("releases", tag))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		u.log.Warn("no se sabe qué ha cambiado: se reinicia todo", "release", tag, "err", err)
	}
	return b
}

// seleccion es lo que hay que reiniciar.
type seleccion struct {
	apps, otros []string // en el orden de apps.json
	pasarela    bool
}

func (s seleccion) tiene(name string) bool {
	return name == gatewayService && s.pasarela || slices.Contains(s.apps, name) || slices.Contains(s.otros, name)
}

// elige decide qué hay que reiniciar para que todo quede como en la release tag, cuyo
// manifiesto es m. Nada sigue ejecutando evita, la que se deja porque no va bien;
// vacía, ninguna.
func (u *updater) elige(ctx context.Context, m manifest, tag, evita string) seleccion {
	motivos := map[string]string{}
	viejas := map[string][]string{} // release → lo que puede seguir ejecutándola
	mira := func(name string, app bool, sano func(de string) error) {
		de, err := u.alDia(ctx, name, app, tag, evita)
		if err == nil && de != "" && sano != nil {
			err = sano(de)
		}
		switch {
		case err != nil:
			motivos[name] = err.Error()
		case de != "" && de != tag:
			viejas[de] = append(viejas[de], name)
		}
	}
	for _, a := range m.Apps {
		if a.Kind == kindNode {
			motivos[a.Name] = "es de otro repositorio: se reinicia siempre"
			continue
		}
		// Una que ya estaba mal no se deja como está: se le echaría la culpa a la
		// versión nueva.
		mira(a.Name, true, func(de string) error {
			h, err := getHealth(ctx, u.healthURL(a))
			if err == nil && h.Version != de {
				err = fmt.Errorf("responde la versión %q", h.Version)
			}
			return err
		})
	}
	for _, s := range m.Services {
		switch {
		case !u.enabled(s):
		case s == gatewayService:
			mira(s, false, func(de string) error {
				// Lee apps.json al arrancar.
				if !u.mismoManifiesto(de, tag) {
					return errors.New("apps.json ha cambiado")
				}
				return u.checkGateway(ctx, m, tag, seleccion{}, 0)
			})
		default:
			mira(s, false, nil)
		}
	}
	for i, de := range masNuevas(viejas) {
		for _, name := range viejas[de] {
			if i >= maxViejas {
				motivos[name] = "sigue en " + de + ", que ya es muy antigua"
			} else {
				u.log.Info("no se reinicia: no ha cambiado", "servicio", name, "sigue_en", de)
			}
		}
	}

	var s seleccion
	elegido := func(name string) bool {
		motivo, si := motivos[name]
		if si {
			u.log.Info("se reinicia", "servicio", name, "motivo", motivo)
		}
		return si
	}
	for _, a := range m.Apps {
		if elegido(a.Name) {
			s.apps = append(s.apps, a.Name)
		}
	}
	for _, name := range m.Services {
		if !elegido(name) {
			continue
		}
		if name == gatewayService {
			s.pasarela = true
		} else {
			s.otros = append(s.otros, name)
		}
	}
	return s
}

// alDia dice, con un error, por qué hay que reiniciar un servicio para que quede como en
// la release tag. Si no hace falta, da la release cuyo hs ejecuta; vacía, si no es hs.
func (u *updater) alDia(ctx context.Context, name string, app bool, tag, evita string) (de string, err error) {
	b, up, err := u.vivo(ctx, name)
	if err != nil {
		return "", err
	}
	defer b.Close()
	if filepath.Base(b.ruta) != hsBin {
		if app {
			return "", errors.New("es de una versión anterior a hs")
		}
		return "", u.mismoBinario(b, tag)
	}
	switch de = u.releaseDe(b); {
	case de == "":
		return "", errors.New("no se sabe de qué versión es")
	case de == evita:
		return "", errors.New("es de la versión que se deja")
	case de != tag && !builds.Same(u.builds(de), u.builds(tag), name):
		return "", errors.New("ha cambiado desde " + de)
	case up < u.waits.steady:
		return "", errors.New("acaba de arrancar")
	}
	return de, u.mismaConfig(name, time.Now().Add(-up))
}

// mismoBinario compara byte a byte un programa que no es hs con el que trae la release
// tag. Es la regla de tailscaled, que lleva las conexiones de todos los que están usando
// el servidor: solo se reinicia si de verdad es otro.
//
// El proceso puede quedarse meses en una versión que prune ya ha borrado. No le
// falta nada: Linux conserva el fichero de un programa en marcha hasta que
// termina, y si runit lo vuelve a arrancar usa el de current, que es igual.
func (u *updater) mismoBinario(b *binarioVivo, tag string) error {
	next, err := os.Open(u.path("releases", tag, "bin", filepath.Base(b.ruta)))
	if err != nil {
		return err
	}
	defer next.Close()
	if !sameContent(b, next) {
		return errors.New("su binario ha cambiado")
	}
	return nil
}

// mismaConfig da un error si lo que lee un servicio al arrancar es posterior a cuando
// arrancó: su script, su env/ y la clave de la pasarela.
func (u *updater) mismaConfig(name string, arranque time.Time) error {
	for _, f := range []string{filepath.Join(u.cfg.SvDir, name, "run"), u.path("env", name+".env"), u.proxyKeyPath()} {
		info, err := os.Stat(f)
		if errors.Is(err, os.ErrNotExist) {
			continue // netwatch no tiene env/
		}
		if err != nil {
			return err
		}
		if info.ModTime().After(arranque.Add(-margenConfig)) {
			return fmt.Errorf("%s ha cambiado desde que arrancó", filepath.Base(f))
		}
	}
	return nil
}

func (u *updater) mismoManifiesto(a, b string) bool {
	x, err1 := os.ReadFile(u.path("releases", a, "apps.json"))
	y, err2 := os.ReadFile(u.path("releases", b, "apps.json"))
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// vale dice si un servicio que responde la versión v está como tiene que estar en la
// release tag: es esa, o no se ha reiniciado porque la suya lleva lo mismo.
func (u *updater) vale(name, v, tag string, reiniciado seleccion) bool {
	return v == tag || !reiniciado.tiene(name) && validPart().MatchString(v) && builds.Same(u.builds(v), u.builds(tag), name)
}

// enUso son las releases cuyo hs ejecuta alguien, de la más nueva a la más vieja.
func (u *updater) enUso(ctx context.Context) []string {
	usos := map[string][]string{}
	apunta := func(b *binarioVivo, err error) {
		if err != nil {
			return
		}
		defer b.Close()
		if de := u.releaseDe(b); de != "" {
			usos[de] = nil
		}
	}
	apunta(u.running("self"))
	if m, err := u.manifest(u.currentTag()); err == nil {
		names := slices.Clone(m.Services)
		for _, a := range m.Apps {
			names = append(names, a.Name)
		}
		for _, name := range names {
			b, _, err := u.vivo(ctx, name)
			apunta(b, err)
		}
	}
	return masNuevas(usos)
}

// masNuevas da los tags de m, de la más nueva a la más vieja.
func masNuevas(m map[string][]string) []string {
	var tags []string
	for t := range m {
		tags = append(tags, t)
	}
	slices.SortFunc(tags, func(a, b string) int { return cmp.Or(firma.CompareTags(b, a), strings.Compare(b, a)) })
	return tags
}

// updaterChanged indica si le toca seguir al updater de la versión activa: no es el
// mismo que este, o la release de este ya no está o está descartada: tras «updater
// volver», nada sigue ejecutando la que se deja. Si solo han cambiado las apps, este sigue.
func (u *updater) updaterChanged() bool {
	if b, err := u.running("self"); err == nil {
		defer b.Close()
		de, tag := u.releaseDe(b), u.currentTag()
		if de == tag && de != "" {
			return false
		}
		if de != "" && !slices.Contains(u.descartados(), de) && builds.Same(u.builds(de), u.builds(tag), "updater") {
			return false
		}
	}
	self, err1 := os.Executable()
	next, err2 := filepath.EvalSymlinks(u.path("current", "bin", "updater"))
	if err1 != nil || err2 != nil {
		return false
	}
	self, _ = filepath.EvalSymlinks(self)
	return self != next
}
