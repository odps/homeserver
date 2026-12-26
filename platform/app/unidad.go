package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"homeserver/platform/proxykey"
)

// Una unidad son varias apps en un proceso: ahorra la memoria de un proceso por app.
// Cada una es como si fuera sola, con su puerto, su rol, sus conexiones, su carpeta y su
// configuración (Serve), y si una no arranca, las demás ni se enteran.
//
// Lo que no se separa: agotar la memoria, escribir a la vez en un mapa y desbordar la
// pila acaban con el proceso y con todas. runit lo levanta otra vez.

// Member es una app de una unidad.
type Member struct {
	// New es su Spec. nil: este binario no la conoce, y se salta. Pasa si el script de
	// arranque es de otra versión, tras un corte a mitad de un despliegue.
	New     func() App
	Name    string // el de App; aparte, para decir de quién es un fallo de New
	Addr    string // donde escucha
	EnvFile string // su configuración: env/<app>.env (ReadEnv)
	DataDir string
}

const (
	// Una app que falla se repite al segundo, y cada vez más tarde, hasta memberRetryMax.
	// Es poco para que quepan varios intentos en lo que espera el updater a que responda
	// (45 s): así una que necesita dos no hace deshacer la versión.
	memberRetry    = time.Second
	memberRetryMax = 10 * time.Second
	// memberSettled es cuánto tiene que aguantar para que su siguiente fallo no cuente
	// como el mismo de antes.
	memberSettled = time.Minute
	// unitStop es lo que tiene la unidad para parar. Todas paran a la vez y cada una
	// acaba en drainTime + poolClose; esto es por si alguna no. runit mata a los 7 s.
	unitStop = 6800 * time.Millisecond
)

// RunUnit sirve las apps hasta que llega SIGTERM y da el código de salida del proceso,
// que no termina porque alguna falle.
func RunUnit(members []Member) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveUnit(ctx, members, os.Getenv, processLog(), unitStop)
}

func serveUnit(ctx context.Context, members []Member, process Lookup, log *slog.Logger, limit time.Duration) int {
	var wg sync.WaitGroup
	known := 0
	for _, m := range members {
		log := log.With("app", m.Name)
		if m.New == nil {
			log.Error("esta versión no tiene esta app: se salta")
			continue
		}
		known++
		wg.Go(func() { m.keep(ctx, process, log) })
	}
	if known == 0 {
		log.Error("ninguna app que servir")
		return 1
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	<-ctx.Done()
	select {
	case <-done:
		return 0
	case <-time.After(limit):
		log.Error("no todas las apps han parado a tiempo: se cortan")
		return 1
	}
}

// keep sirve la app hasta que se cancela ctx. Si falla, la arranca otra vez.
func (m Member) keep(ctx context.Context, process Lookup, log *slog.Logger) {
	wait := memberRetry
	for {
		start := time.Now()
		err := m.serve(ctx, process, log)
		if ctx.Err() != nil {
			if err != nil {
				log.Error("al parar", "err", err)
			}
			return
		}
		if time.Since(start) > memberSettled {
			wait = memberRetry
		}
		log.Error("detenida por error; se arranca otra vez dentro de un rato", "err", err, "espera", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, memberRetryMax)
	}
}

// errPanic: qué ha sido y dónde ya está en el log (logPanic).
var errPanic = errors.New("ha entrado en pánico")

// serve es Serve con la configuración de la app, que se lee cada vez: así basta con
// arreglar el fichero.
func (m Member) serve(ctx context.Context, process Lookup, log *slog.Logger) (err error) {
	defer func() {
		if v := recover(); v != nil {
			logPanic(log, "pánico al arrancar", v)
			err = errPanic
		}
	}()
	conf, err := m.conf(process)
	if err != nil {
		return err
	}
	return Serve(ctx, m.New(), conf, log)
}

// conf es la configuración de la app: lo que solo es suyo, lo de su fichero y, lo que no
// esté ahí, del proceso (PATH, HOME, PREFIX…). La base de datos nunca sale del proceso:
// sería la de otra.
func (m Member) conf(process Lookup) (Lookup, error) {
	vars, err := ReadEnv(m.EnvFile)
	if err != nil {
		return nil, err
	}
	vars["ADDR"], vars["DATA_DIR"] = m.Addr, m.DataDir
	if key := process(proxykey.EnvFile); key != "" {
		vars[proxykey.EnvFile] = key
	}
	if vars["DATABASE_URL"] == "" {
		return nil, fmt.Errorf("%s: falta DATABASE_URL", m.EnvFile)
	}
	return func(key string) string {
		if v, ok := vars[key]; ok {
			return v
		}
		return process(key)
	}, nil
}

// ReadEnv lee un env/<app>.env como datos, sin ejecutarlo. Las apps que van solas lo
// cargan con sh, así que solo admite lo que sh leería igual: líneas vacías, comentarios
// (#), CLAVE=valor con caracteres que para sh no son nada, y CLAVE='valor'. Lo demás es
// un error que dice la línea, nunca lo que pone: puede ser una contraseña.
func ReadEnv(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	vars := map[string]string{}
	for i, line := range bytes.Split(b, []byte("\n")) {
		if len(line) == 0 || line[0] == '#' && !hasControl(string(line)) {
			continue
		}
		key, value, ok := strings.Cut(string(line), "=")
		if ok = ok && validKey(key); ok {
			value, ok = unquote(value)
		}
		if !ok {
			return nil, fmt.Errorf("%s, línea %d: no se entiende. Tiene que ser CLAVE=valor o CLAVE='valor', sin espacios alrededor", path, i+1)
		}
		vars[key] = value
	}
	return vars, nil
}

func validKey(s string) bool {
	for i, c := range s {
		if c != '_' && !(c >= 'A' && c <= 'Z') && !(c >= 'a' && c <= 'z') && !(i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return s != ""
}

// plain son los signos que sin comillas valen por sí mismos, además de letras y números.
const plain = "_-./:@%+,=?"

func unquote(s string) (string, bool) {
	if hasControl(s) {
		return "", false
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		s = s[1 : len(s)-1]
		return s, !strings.Contains(s, "'")
	}
	for _, c := range s {
		if !(c >= 'A' && c <= 'Z') && !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && !strings.ContainsRune(plain, c) {
			return "", false
		}
	}
	return s, true
}

// hasControl: un CR de Windows o un NUL no se ven, y cada sh hace una cosa con ellos.
func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(c rune) bool { return c < ' ' && c != '\t' || c == 0x7f })
}
