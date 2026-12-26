package updater

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"homeserver/platform/proxykey"
	"homeserver/platform/servicios"
)

// Qué corre en cada servicio de runit, y cómo se llega de lo que haya a lo que toca.
//
// Las apps de una unidad de apps.json comparten proceso. Ese proceso vive en la carpeta de
// runit de la primera, la anfitriona; las demás conservan la suya con el script de siempre
// y una marca (servicios.Mark). Un updater de antes de las unidades quita las marcas y
// reescribe los scripts, y con eso todo vuelve a estar suelto: por eso no hay un servicio
// «suite», que ese updater no conocería y se quedaría con los puertos.
//
// Pase lo que pase, y se corte donde se corte, se cumplen dos cosas:
//
//	I1  Si current es una release sin unidades, en el disco ya está todo suelto. Se
//	    suelta antes de cambiar current (sueltaAntes), no después.
//	I2  Toda app que tiene que ir está en algún servicio sin down. Primero se escribe lo
//	    que pone en marcha y luego lo que quita (escribe). Tras un corte de luz, runit
//	    solo ya lo arranca todo, aunque el updater no llegue a hacerlo.
//
// Que entonces arranquen a la vez la unidad y las sueltas no es un problema: cada puerto se
// lo queda una, y la otra espera sin tocar la base (platform/app).

// servicio es la carpeta de runit de una app.
type servicio struct {
	name string
	// run es su script; vacío, el que tenga.
	run string
	// va dice si tiene que estar en marcha, y apps, a quién atiende entonces: a la suya o,
	// si es la anfitriona, a todas las de su unidad.
	va       bool
	apps     []appSpec
	unidad   string
	retirada bool
	down     servicios.Down // cómo estaba al mirarlo
}

// activa dice si la app tiene que ir: ni retirada ni apagada por una persona.
func (u *updater) activa(a appSpec) bool {
	return !a.Retired && servicios.State(u.cfg.SvDir, a.Name) != servicios.Off
}

func (u *updater) activas(m manifest) []appSpec {
	return slices.DeleteFunc(slices.Clone(m.Apps), func(a appSpec) bool { return !u.activa(a) })
}

// reparto dice qué tiene que correr en el servicio de cada app de m, en el orden de
// apps.json. separada: una app por proceso, aunque m tenga unidades.
func (u *updater) reparto(m manifest, separada bool) []servicio {
	out := make([]servicio, len(m.Apps))
	sitio := map[string]*servicio{}
	for i, a := range m.Apps {
		down := servicios.State(u.cfg.SvDir, a.Name)
		out[i] = servicio{name: a.Name, run: u.suelto(a), va: !a.Retired && down != servicios.Off,
			apps: []appSpec{a}, retirada: a.Retired, down: down}
		sitio[a.Name] = &out[i]
	}
	if separada {
		return out
	}
	for _, un := range m.Units {
		var dentro []appSpec
		for _, name := range un.Apps {
			if s := sitio[name]; s.va {
				dentro = append(dentro, s.apps[0])
				s.va = false
			}
		}
		if len(dentro) > 0 {
			anfitriona := sitio[dentro[0].Name]
			anfitriona.va, anfitriona.apps, anfitriona.unidad = true, dentro, un.Name
			anfitriona.run = u.juntas(un, dentro)
		}
	}
	return out
}

// suelto es el script de una app en su propio proceso. Tiene que valer también con el hs de
// las versiones sin unidades: es el mismo que escribían ellas, byte a byte, más el límite de
// memoria si apps.json lo pone.
func (u *updater) suelto(a appSpec) string {
	sh := u.sh()
	if a.Kind == kindNode {
		return u.nodeService(a, sh)
	}
	limite := ""
	if a.MemoryMB > 0 {
		limite = lineaMemoria(a.MemoryMB)
	}
	return fmt.Sprintf(`#!%s
# Generado por el updater de homeserver; no editar.
exec 2>&1
set -a
. %s
set +a
export ADDR="127.0.0.1:%d"
export DATA_DIR="%s"
export %s="%s"
%sexec %s
`, sh, u.path("env", a.Name+".env"), a.Port, u.path("data", a.Name), proxykey.EnvFile, u.proxyKeyPath(), limite, u.path("current", "bin", a.Name))
}

// juntas es el script de una unidad. Los env/ de sus apps no se cargan aquí: los lee hs,
// cada uno para su app.
func (u *updater) juntas(un servicios.Unit, dentro []appSpec) string {
	limite := ""
	if un.MemoryMB > 0 {
		limite = lineaMemoria(un.MemoryMB)
	}
	return fmt.Sprintf(`#!%s
# Generado por el updater de homeserver; no editar.
exec 2>&1
export %s="%s"
%sexec %s %s
`, u.sh(), proxykey.EnvFile, u.proxyKeyPath(), limite, u.path("current", "bin", hsBin), strings.Join(ordenUnidad(u.cfg.SrvDir, dentro), " "))
}

// lineaMemoria pone el límite blando de memoria de Go.
func lineaMemoria(mb int) string { return fmt.Sprintf("export GOMEMLIMIT=\"%dMiB\"\n", mb) }

// ordenUnidad son los argumentos con los que hs sirve varias apps (cmd/hs). Es un formato
// entre versiones: tras un corte, el script de una lo ejecuta el hs de otra, que con una
// opción que no conoce no arranca (docs/adr/003).
func ordenUnidad(srv string, apps []appSpec) []string {
	var lista []string
	for _, a := range apps {
		lista = append(lista, fmt.Sprintf("%s:%d", a.Name, a.Port))
	}
	return []string{"serve", "--env-dir=" + filepath.Join(srv, "env"), "--data-dir=" + filepath.Join(srv, "data"), "--apps=" + strings.Join(lista, ",")}
}

func (u *updater) sh() string { return filepath.Join(u.cfg.Prefix, "bin", "sh") }

func (u *updater) dirDe(service string) string { return filepath.Join(u.cfg.SvDir, service) }

// existe dice si el servicio ya tiene carpeta.
func (u *updater) existe(service string) bool {
	_, err := os.Stat(u.dirDe(service))
	return err == nil
}

// enDisco dice si el disco ya está como dice r.
func (u *updater) enDisco(r []servicio) bool {
	for _, s := range r {
		if s.retirada && !u.existe(s.name) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(u.dirDe(s.name), "run"))
		if err != nil || string(b) != s.run || s.va != (s.down == servicios.Up) {
			return false
		}
	}
	return true
}

// escribe deja en el disco lo que dice r, sin parar ni arrancar a nadie, y dice de qué
// servicios ha cambiado el script. Cada paso está en el disco de verdad antes del
// siguiente, y el orden es lo que mantiene I2: no se cambia sin mirar la tabla de
// monta_test.go. Al primer fallo se para donde está, que también es un corte.
func (u *updater) escribe(r []servicio) (cambiados []string, err error) {
	nuevos := map[string]bool{}
	script := func(s servicio) error {
		if s.run == "" || nuevos[s.name] || !u.existe(s.name) {
			return nil
		}
		cambia, err := u.escribeScript(u.dirDe(s.name), s.run)
		if cambia {
			cambiados = append(cambiados, s.name)
		}
		return err
	}
	pasos := []struct {
		toca func(servicio) bool
		hace func(servicio) error
	}{
		// 1. Las carpetas que faltan, cada una entera de golpe. Una retirada no la necesita.
		{func(s servicio) bool { return s.run != "" && !s.retirada && !u.existe(s.name) },
			func(s servicio) error { nuevos[s.name] = true; return u.creaServicio(s) }},
		// 2. Los scripts de los que tienen down, que no los está usando nadie. También el de
		// la anfitriona, si va a ser otra.
		{func(s servicio) bool { return s.down != servicios.Up }, script},
		// 3. Fuera las marcas de los que tienen que ir.
		{func(s servicio) bool { return s.va && s.down == servicios.Marked },
			func(s servicio) error { return u.borraEn(filepath.Join(u.dirDe(s.name), "down")) }},
		// 4. Los scripts de los demás: el de la unidad, antes que los sueltos. Una app que
		// sale de ella ya tiene el suyo sin down desde el paso 3.
		{func(s servicio) bool { return s.down == servicios.Up && s.unidad != "" }, script},
		{func(s servicio) bool { return s.down == servicios.Up && s.unidad == "" }, script},
		// 5. Lo último, la marca de los que no tienen que ir.
		{func(s servicio) bool { return !s.va && s.down == servicios.Up && !nuevos[s.name] && u.existe(s.name) },
			func(s servicio) error {
				return u.escribeEn(filepath.Join(u.dirDe(s.name), "down"), servicios.Mark, 0o644)
			}},
	}
	for _, p := range pasos {
		for _, s := range r {
			if !p.toca(s) {
				continue
			}
			if err := p.hace(s); err != nil {
				return cambiados, fmt.Errorf("servicio %s: %w", s.name, err)
			}
		}
	}
	return cambiados, nil
}

// creaServicio hace la carpeta de un servicio aparte y le cambia el nombre: runsvdir no
// mira las que empiezan por un punto. Si apareciera a medias, runsv arrancaría sin su log.
func (u *updater) creaServicio(s servicio) error {
	dir := u.dirDe(".nuevo-" + s.name)
	if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(filepath.Join(dir, "log"), 0o755)); err != nil {
		return err
	}
	if _, err := u.escribeScript(dir, s.run); err != nil {
		return err
	}
	if !s.va {
		if err := u.escribeEn(filepath.Join(dir, "down"), servicios.Mark, 0o644); err != nil {
			return err
		}
	}
	if err := u.disco(u.dirDe(s.name)); err != nil {
		return err
	}
	return renombra(dir, u.dirDe(s.name))
}

// escribeScript deja el script de un servicio y el de su log; dice si el suyo ha cambiado.
func (u *updater) escribeScript(dir, run string) (bool, error) {
	// svlogger de termux-services guarda el log en $PREFIX/var/log/sv/<servicio>.
	log := fmt.Sprintf("#!%s\nexec %s \"$@\"\n", u.sh(), filepath.Join(u.cfg.Prefix, "share", "termux-services", "svlogger"))
	if err := os.MkdirAll(filepath.Join(dir, "log"), 0o755); err != nil {
		return false, err
	}
	if _, err := u.siCambia(filepath.Join(dir, "log", "run"), log); err != nil {
		return false, err
	}
	return u.siCambia(filepath.Join(dir, "run"), run)
}

func (u *updater) siCambia(path, script string) (bool, error) {
	if b, err := os.ReadFile(path); err == nil && string(b) == script {
		return false, nil
	}
	return true, u.escribeEn(path, script, 0o755)
}

// escribeEn y borraEn son las dos únicas formas de tocar los ficheros de un servicio. La
// marca tiene que llegar entera al disco: vacía se leería como la de una persona, y esa app
// no volvería a arrancar.
func (u *updater) escribeEn(path, content string, mode os.FileMode) error {
	if err := u.disco(path); err != nil {
		return err
	}
	return escribeModo(path, []byte(content), mode)
}

func (u *updater) borraEn(path string) error {
	if err := u.disco(path); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	sincronizaDir(filepath.Dir(path))
	return nil
}

// sueltaAntes es I1: antes de cambiar current a una release sin unidades, cuyo manifiesto es
// m, deja todo suelto en el disco. La unidad sigue en marcha hasta que se monte la otra, y
// desde aquí da igual cuándo se vaya la luz y qué updater arranque después. Las apps que
// solo están en m no se crean todavía: arrancarían con el hs de ahora, que no las lleva.
func (u *updater) sueltaAntes(m manifest) error {
	if len(m.Units) > 0 {
		return nil
	}
	r := slices.DeleteFunc(u.reparto(m, true), func(s servicio) bool { return !s.va || !u.existe(s.name) })
	_, err := u.escribe(r)
	return err
}

// encargo es una release que hay que dejar en marcha: la de current.
type encargo struct {
	m   manifest
	tag string
	// version: es un cambio de versión, viniendo de la de manifiesto de, y nada sigue
	// ejecutando evita. Decide elige qué se reinicia, y si no responde hay vuelta atrás.
	version bool
	de      manifest
	evita   string
	// todo: hay que reiniciarlo todo (la clave de la pasarela es nueva).
	todo bool
	// despues es lo que hace falta y puede fallar por la red o por la base. Va cuando todo
	// está ya en marcha, y antes de comprobarlo.
	despues func(context.Context) error
}

// monta lleva los servicios de lo que haya a lo que dice r. Es la única forma de hacerlo:
// la usan el arranque, los despliegues, la vuelta atrás y las órdenes a mano. No comprueba
// que respondan. Dice qué ha reiniciado o arrancado.
//
//  1. El disco (escribe).
//  2. Para la pasarela, solo si cambia ella: deja de aceptar y espera a las peticiones en
//     curso, con las apps todavía en marcha para que puedan acabar.
//  3. Para lo que no tiene que ir y deja libres sus puertos.
//  4. Reinicia lo que sigue y ha cambiado, todo a la vez.
//  5. Arranca lo que estaba parado. En otra orden: en la misma arrancaría con la unidad
//     vieja todavía viva.
//  6. Reinicia los demás servicios y arranca la pasarela.
//
// Sin peticiones a medias el corte es de unos 2 a 4 s; con alguna larga se suman los hasta
// 30 s que la pasarela la espera. Las apps de Go se paran ellas solas en unos 6,5 s como
// mucho (platform/app), antes de los 7 a los que sv las mata.
//
// Si no se puede escribir (el disco lleno), no se para nada y es un error. En un cambio de
// versión no se puede quedar a medias: se reinicia lo que según el disco va, y decide la
// comprobación. Un fallo de sv tampoco lo detiene ni es un veredicto: sv también da error
// cuando tiene que matar una app que no se para.
func (u *updater) monta(ctx context.Context, e encargo, r []servicio, nueva bool) (seleccion, error) {
	// Con algo parado no se sale a medias, aunque al updater le llegue TERM.
	ctx = context.WithoutCancel(ctx)
	r = append(slices.Clone(r), u.sobran(e.de, e.m)...)
	cambiados, err := u.escribe(r)
	if err != nil && !e.version {
		return seleccion{}, fmt.Errorf("no se han podido escribir los servicios: %w", err)
	}

	var s seleccion
	if nueva {
		s = u.elige(ctx, e.m, e.tag, e.evita, r, cambiados)
	} else {
		s = u.eligeForma(e, r, cambiados)
	}
	var paran []string
	for _, x := range r {
		if !x.va && u.enMarcha(x.name) {
			paran = append(paran, x.name)
		}
	}
	var errs []error
	if err != nil {
		u.log.Error("no se han podido escribir los servicios; se reinicia lo que hay", "err", err)
		errs = append(errs, err)
		s.apps, s.todas, paran = nil, true, nil
		for _, a := range e.m.Apps {
			if u.enabled(a.Name) {
				s.apps = append(s.apps, a.Name)
			}
		}
	}

	sv := func(cmd string, names ...string) {
		if err := u.sv(ctx, cmd, names...); err != nil {
			u.log.Warn("reinicio", "err", err)
			errs = append(errs, err)
		}
	}
	// Las apps nuevas tardan unos segundos en tener supervisor: se espera aquí, con la
	// pasarela todavía atendiendo.
	u.waitSupervised(s.apps...)
	if s.pasarela {
		start := time.Now()
		// defer: pase lo que pase después, la pasarela se vuelve a arrancar.
		defer func() {
			u.startGateway(ctx)
			u.log.Info("reinicio hecho", "sin_pasarela", time.Since(start).Round(100*time.Millisecond))
		}()
		sv("force-stop", gatewayService)
	}
	sv("force-stop", paran...)
	var siguen, parados []string
	for _, name := range s.apps {
		if u.enMarcha(name) {
			siguen = append(siguen, name)
		} else {
			parados = append(parados, name)
		}
	}
	sv("force-restart", siguen...)
	sv("up", parados...)
	sv("restart", s.otros...)
	return s, errors.Join(errs...)
}

// sobran son los servicios de las apps de una versión que la otra no trae: se paran, porque
// sin su binario runit las reiniciaría sin fin, y se marcan, para que no vuelvan al
// encender el móvil. La marca se quita cuando la app vuelve a estar.
func (u *updater) sobran(de, m manifest) (out []servicio) {
	for _, a := range de.Apps {
		if u.existe(a.Name) && !slices.ContainsFunc(m.Apps, func(b appSpec) bool { return b.Name == a.Name }) {
			out = append(out, servicio{name: a.Name, down: servicios.State(u.cfg.SvDir, a.Name)})
		}
	}
	return out
}

// eligeForma es elige cuando no cambia la versión: solo lo que no es lo que dice su script.
// Así, arrancar el updater no reinicia nada que esté bien.
func (u *updater) eligeForma(e encargo, r []servicio, cambiados []string) seleccion {
	s := seleccion{servicio: servicioDe(r), pasarela: e.todo && u.hasGateway(e.m)}
	for _, x := range r {
		motivo := ""
		switch {
		case !x.va:
			continue
		case e.todo:
			motivo = "la clave de la pasarela es nueva"
		case slices.Contains(cambiados, x.name):
			motivo = "su script ha cambiado"
		case !u.enMarcha(x.name):
			motivo = "no está en marcha"
		case !u.esDeSuScript(x):
			motivo = "lo que ejecuta no es lo de su script"
		default:
			continue
		}
		u.log.Info("se reinicia", "servicio", x.name, "motivo", motivo)
		s.apps = append(s.apps, x.name)
	}
	return s
}

// Lo que runsv apunta de cada servicio en supervise/status, 20 bytes: cuándo arrancó, en
// segundos TAI64 y, desde el 8, nanosegundos; el pid en el 12, y en el 17 si se quiere en
// marcha («u») o parado («d»).
const (
	bytesEstado = 20
	byteNanos   = 8
	bytePid     = 12
	byteQuiere  = 17
	// tai64 es lo que runit suma a la hora de Unix.
	tai64 = 1<<62 + 10
)

// supervisado lee el estado de un servicio sin ejecutar nada. ok es falso si no tiene
// supervisor.
func (u *updater) supervisado(service string) (pid uint32, quiere byte, ok bool) {
	b, err := os.ReadFile(filepath.Join(u.dirDe(service), "supervise", "status"))
	if err != nil || len(b) < bytesEstado {
		return 0, 0, false
	}
	return binary.LittleEndian.Uint32(b[bytePid:]), b[byteQuiere], true
}

// arrancado dice cuándo arrancó el proceso de un servicio. Con «sv status», que va en
// segundos enteros, un script escrito justo antes de reiniciar parecería posterior, y la
// versión siguiente lo reiniciaría otra vez sin que haya cambiado.
func (u *updater) arrancado(service string) (time.Time, bool) {
	b, err := os.ReadFile(filepath.Join(u.dirDe(service), "supervise", "status"))
	if err != nil || len(b) < bytesEstado {
		return time.Time{}, false
	}
	return time.Unix(int64(binary.BigEndian.Uint64(b)-tai64), int64(binary.BigEndian.Uint32(b[byteNanos:]))), true
}

// enMarcha dice si el servicio corre, o runit lo está intentando: uno que muere en bucle
// también cuenta.
func (u *updater) enMarcha(service string) bool {
	pid, quiere, ok := u.supervisado(service)
	return ok && (pid != 0 || quiere == 'u')
}

// paradasAMano son los servicios que tienen que ir y alguien ha parado con «sv down».
func (u *updater) paradasAMano(r []servicio) (out []string) {
	for _, s := range r {
		if _, quiere, ok := u.supervisado(s.name); ok && s.va && s.down == servicios.Up && quiere == 'd' {
			out = append(out, s.name)
		}
	}
	return out
}

// esDeSuScript dice si el proceso de un servicio es el que arranca su script. Hace falta
// mirarlo: si el updater muere entre escribirlo y reiniciar, la anfitriona sigue sola con el
// script de la unidad en el disco. Los de Node se cambian el nombre, y nunca son anfitrionas.
func (u *updater) esDeSuScript(s servicio) bool {
	if s.apps[0].Kind == kindNode {
		return true
	}
	for limite := time.Now().Add(u.waits.steady); ; time.Sleep(u.waits.poll) {
		pid, _, _ := u.supervisado(s.name)
		args, err := u.args(fmt.Sprint(pid))
		if pid == 0 || err != nil || len(args) == 0 {
			return false
		}
		// Todavía es el script, que no ha llegado a su exec.
		if filepath.Base(args[0]) == "sh" && time.Now().Before(limite) {
			continue
		}
		i := slices.Index(args, "serve")
		if s.unidad != "" {
			return i >= 0 && slices.Equal(args[i:], ordenUnidad(u.cfg.SrvDir, s.apps))
		}
		// Android puede poner delante su cargador de programas.
		return i < 0 && slices.ContainsFunc(args[:min(2, len(args))], func(a string) bool { return filepath.Base(a) == s.name })
	}
}

// runningArgs son los argumentos con los que se arrancó un proceso.
func runningArgs(pid string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"), nil
}
