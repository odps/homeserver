package updater

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Lo que el updater recuerda entre vueltas y entre arranques. Se lee del disco
// cada vez, siempre con el cerrojo echado (bloquea): «updater volver» es otro
// proceso.
//
//	state/updater.json     estado
//	state/bad              tags que no se instalan, uno por línea. Lo lee el panel,
//	                       y también los updaters anteriores a este: es lo que les
//	                       impide reinstalar una versión de la que se ha vuelto
//	state/updater.cerrojo  uno solo a la vez
//	state/updater-vivo.json  la señal de cada vuelta (comprobar.go)
type estado struct {
	// Anterior es la release de la que se vino a la activa. prune no la borra.
	Anterior string `json:"anterior,omitempty"`
	// EnCurso es el cambio de versión a medias. Si el updater muere, el siguiente
	// lo termina (retoma).
	EnCurso *cambio `json:"en_curso,omitempty"`
	// Suelo es la release más nueva de la que se ha vuelto a mano: con firmas, solo
	// se instala algo posterior.
	Suelo string `json:"suelo,omitempty"`
	// Fallos de cada tag que no se ha podido instalar.
	Fallos map[string]*fallo `json:"fallos,omitempty"`
	// Grupos es cómo le ha ido a cada release con sus unidades (grupos.go).
	Grupos map[string]*grupo `json:"grupos,omitempty"`
}

type fallo struct {
	Motivo string `json:"motivo"`
	// Seguidos son los intentos que no llegaron a cambiar de versión, y Proximo,
	// cuándo toca el siguiente.
	Seguidos int       `json:"seguidos,omitempty"`
	Proximo  time.Time `json:"proximo,omitzero"`
	// Ficheros es la huella de los de la release: si cambian (se sube la firma que
	// faltaba), no hay que esperar.
	Ficheros string `json:"ficheros,omitempty"`
	// Avisados son las clases de fallo que ya están en el historial.
	Avisados []string `json:"avisados,omitempty"`
	// Arranques son las veces que se puso en marcha y no respondió.
	Arranques int `json:"arranques,omitempty"`
	// Hasta es cuándo deja de estar descartada (state/bad); vacío, nunca.
	Hasta time.Time `json:"hasta,omitzero"`
}

const (
	// Entre dos intentos de instalar la misma release: esperaInicial y luego el
	// doble cada vez.
	esperaInicial = 2 * time.Minute
	esperaMaxima  = 6 * time.Hour
	// Una versión que no responde puede haber tenido mala suerte (el móvil cargado,
	// un puerto ocupado): se vuelve a probar una vez, pasado este tiempo. A la
	// segunda, se descarta para siempre: cada prueba es un corte.
	descarteTemporal = time.Hour
	arranquesMaximos = 2
	// Los fallos que se arreglan solos (la red, el disco) solo se cuentan en el
	// historial si se repiten.
	fallosParaAvisar = 3
)

// rechazo es una release que no se instala por lo que es, no por mala suerte: sin
// firma, alterada, más antigua.
type rechazo struct {
	clase string
	err   error
}

func (r *rechazo) Error() string { return r.err.Error() }
func (r *rechazo) Unwrap() error { return r.err }

func rechaza(clase, format string, args ...any) error {
	return &rechazo{clase, fmt.Errorf(format, args...)}
}

// noArranca es una versión que se puso en marcha y no respondió. Cuando se
// devuelve ya está en el historial y en state/bad.
type noArranca struct{ err error }

func (n *noArranca) Error() string { return n.err.Error() }
func (n *noArranca) Unwrap() error { return n.err }

func (u *updater) estado() estado {
	var s estado
	b, err := os.ReadFile(u.path("state", "updater.json"))
	if errors.Is(err, os.ErrNotExist) {
		return s
	}
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil {
		// Ilegible: se sigue como si fuera nuevo. state/bad no depende de él.
		u.log.Error("estado del updater", "err", err)
		return estado{}
	}
	return s
}

// anota cambia el estado y lo deja en el disco de verdad: tiene que estar si se
// va la luz a mitad de un despliegue.
func (u *updater) anota(cambia func(*estado)) error {
	s := u.estado()
	cambia(&s)
	b, err := json.MarshalIndent(s, "", "  ")
	path := u.path("state", "updater.json")
	if err == nil {
		err = u.disco(path)
	}
	if err == nil {
		err = escribeSeguro(path, b)
	}
	if err != nil {
		u.log.Error("guardar el estado del updater", "err", err)
	}
	return err
}

func escribeSeguro(path string, b []byte) error { return escribeModo(path, b, 0o600) }

// escribeModo deja el fichero entero, con esos permisos, y en el disco de verdad. Un run de
// runit sin permiso de ejecución no arranca nunca.
func escribeModo(path string, b []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Chmod(mode) // el umask, o un .tmp que ya estuviera
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return renombra(tmp, path)
}

// renombra cambia el nombre y espera a que el cambio esté en el disco. Lo segundo,
// si se puede: Windows no deja sincronizar carpetas.
func renombra(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	sincronizaDir(filepath.Dir(to))
	return nil
}

func sincronizaDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

// de da los fallos de un tag, para cambiarlos.
func (s *estado) de(tag string) *fallo {
	if s.Fallos == nil {
		s.Fallos = map[string]*fallo{}
	}
	if s.Fallos[tag] == nil {
		s.Fallos[tag] = &fallo{}
	}
	return s.Fallos[tag]
}

// bloquea espera a ser el único que cambia versiones.
func (u *updater) bloquea(ctx context.Context, avisa func()) (suelta func(), err error) {
	for i := 0; ; i++ {
		suelta, ok, err := cierra(u.path("state", "updater.cerrojo"))
		if err != nil || ok {
			return suelta, err
		}
		if i == 0 && avisa != nil {
			avisa()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (u *updater) descartados() []string {
	f, err := os.Open(u.path("state", "bad"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var tags []string
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if t := strings.TrimSpace(sc.Text()); t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

// isBad dice si el tag está descartado. Manda state/bad: una línea puesta a mano
// descarta para siempre, y quitarla lo deshace. Las caducadas se quitan aquí.
func (u *updater) isBad(tag string) bool {
	if !slices.Contains(u.descartados(), tag) {
		return false
	}
	f := u.estado().Fallos[tag]
	if f == nil || f.Hasta.IsZero() || falta(f.Hasta, descarteTemporal) > 0 {
		return true
	}
	u.log.Info("se vuelve a probar una versión descartada", "tag", tag, "motivo", f.Motivo)
	u.readmite(tag)
	return false
}

// margenReloj es lo que se retrasa un reloj al ponerse en hora sin que signifique nada.
const margenReloj = 5 * time.Minute

// falta es lo que queda hasta t, que se puso como mucho a max de entonces. Si queda
// bastante más, es que el reloj ha ido hacia atrás (el móvil arranca sin hora): no se
// espera. Por poco, sí: al arrancar se mira segundos después de haberla puesto, y probar
// ya otra vez una versión que acaba de fallar la descartaría para siempre.
func falta(t time.Time, max time.Duration) time.Duration {
	if d := time.Until(t); d <= max+margenReloj {
		return d
	}
	return 0
}

func (u *updater) descarta(tags ...string) {
	bad := u.descartados()
	for _, t := range tags {
		if !slices.Contains(bad, t) {
			bad = append(bad, t)
		}
	}
	u.guardaDescartados(bad)
}

func (u *updater) readmite(tag string) {
	bad := u.descartados()
	if n := slices.DeleteFunc(slices.Clone(bad), func(t string) bool { return t == tag }); len(n) != len(bad) {
		u.guardaDescartados(n)
	}
}

func (u *updater) guardaDescartados(tags []string) {
	var b strings.Builder
	for _, t := range tags {
		fmt.Fprintln(&b, t)
	}
	path := u.path("state", "bad")
	err := u.disco(path)
	if err == nil {
		err = escribeSeguro(path, []byte(b.String()))
	}
	if err != nil {
		u.log.Error("guardar las versiones descartadas", "err", err)
	}
}

// toca dice si ya se puede volver a intentar una release que falló.
func (u *updater) toca(r *release) bool {
	f := u.estado().Fallos[r.Tag]
	return f == nil || f.Ficheros != r.huella() || falta(f.Proximo, esperaMaxima) <= 0
}

func espera(seguidos int) time.Duration {
	d := esperaInicial
	for i := 1; i < seguidos && d < esperaMaxima; i++ {
		d *= 2
	}
	return min(d, esperaMaxima)
}

// aplaza apunta una release que no se ha llegado a poner en marcha: cuándo se
// vuelve a intentar y, una sola vez por clase de fallo, una línea en el historial.
func (u *updater) aplaza(r *release, prev string, fallado error) {
	clase, ahora := "preparar", false
	var rz *rechazo
	if errors.As(fallado, &rz) {
		clase, ahora = rz.clase, true
	}
	var avisa bool
	err := u.anota(func(s *estado) {
		f := s.de(r.Tag)
		if h := r.huella(); f.Ficheros != h {
			f.Ficheros, f.Seguidos, f.Avisados = h, 0, nil
		}
		f.Seguidos++
		f.Motivo = fallado.Error()
		f.Proximo = time.Now().Add(espera(f.Seguidos))
		if avisa = (ahora || f.Seguidos >= fallosParaAvisar) && !slices.Contains(f.Avisados, clase); avisa {
			f.Avisados = append(f.Avisados, clase)
		}
	})
	if err != nil || !avisa {
		return
	}
	// «descartada» es lo que el panel pinta en rojo y de lo que avisa Telegram, que
	// añade por su cuenta que no arrancó: por eso el texto empieza aclarándolo.
	detail := "No se ha llegado a instalar: " + fallado.Error()
	if prev != "" {
		detail += ". Sigue " + prev
	}
	u.event("descartada", r.Tag, prev, detail)
}
