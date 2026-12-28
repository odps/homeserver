// release es la herramienta de los despliegues. En CI apunta lo que lleva cada
// release (release.json); en el PC de quien manda comprueba ese borrador, lo firma
// y lo publica. La firma es la aprobación: el móvil no instala lo que no la lleve
// (platform/firma). El uso, con ejemplos, en docs/despliegue.md.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/term"
)

const uso = `Uso, desde la carpeta del repositorio:

  go run ./cmd/release aprobar             comprueba el último borrador, lo firma y lo publica
  go run ./cmd/release aprobar -solo-comprobar
                                           lo mismo, pero se para antes de firmar
  go run ./cmd/release aprobar <tag>       un borrador concreto
  go run ./cmd/release verificar <tag>     comprueba la firma y los ficheros de una release
  go run ./cmd/release ensayo-claves       comprueba que las claves y la frase funcionan
  go run ./cmd/release claves              crea las claves (una sola vez)
  go run ./cmd/release claves -rotar       cambia la clave de firma por la siguiente
  go run ./cmd/release instalar            guarda con las claves una copia de esta
                                           herramienta: cuando la hay, lo que pide la
                                           frase se hace con ella y no con «go run»

La app de Android:

  go run ./cmd/release app claves          crea la clave con la que se firma (una sola vez)
  go run ./cmd/release app publicar        la compila, la firma y la publica
  go run ./cmd/release app publicar -solo-comprobar
                                           lo mismo, pero se para antes de firmar

Las usan deploy/build.sh y CI:

  go run ./cmd/release paquete -tag T -bin <binarios> -dir dist
                                           hace el paquete del móvil
  go run ./cmd/release manifiesto -tag T -commit C -dir dist
                                           escribe release.json
  go run ./cmd/release builds [-detalle <programa>]
                                           enseña builds.json, la huella del código de
                                           cada programa, o lo que entra en la de uno

Más detalles: docs/despliegue.md
`

// errUso: la orden está mal escrita.
var errUso = errors.New("uso")

func main() {
	err := run(os.Args[1:], &consola{in: bufio.NewReader(os.Stdin), out: os.Stdout, secret: secretoTerminal})
	switch {
	case err == nil:
	case errors.Is(err, errUso):
		if err != errUso {
			fmt.Fprintf(os.Stderr, "%v\n\n", err)
		}
		fmt.Fprint(os.Stderr, uso)
		os.Exit(2)
	default:
		fmt.Fprintf(os.Stderr, "\nNO SE HA HECHO: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, c *consola) error {
	if len(args) == 0 {
		return errUso
	}
	todo := args
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	switch cmd {
	case "manifiesto":
		o := opcionesManifiesto{}
		fs.StringVar(&o.tag, "tag", "", "")
		fs.StringVar(&o.commit, "commit", "", "")
		fs.StringVar(&o.dir, "dir", "dist", "")
		fs.StringVar(&o.raiz, "raiz", ".", "")
		fs.StringVar(&o.minFrom, "min-from", "", "")
		if pos, err := parse(fs, args); err != nil || len(pos) > 0 || o.tag == "" || o.commit == "" {
			return usoMal(err)
		}
		return manifiesto(c, o)
	case "paquete":
		o := opcionesPaquete{}
		fs.StringVar(&o.tag, "tag", "", "")
		fs.StringVar(&o.bin, "bin", "", "")
		fs.StringVar(&o.dir, "dir", "dist", "")
		fs.StringVar(&o.raiz, "raiz", ".", "")
		if pos, err := parse(fs, args); err != nil || len(pos) > 0 || o.tag == "" || o.bin == "" {
			return usoMal(err)
		}
		return empaquetar(c, ejecutar, o)
	case "builds":
		raiz, detalle := fs.String("raiz", ".", ""), fs.String("detalle", "", "")
		if pos, err := parse(fs, args); err != nil || len(pos) > 0 {
			return usoMal(err)
		}
		return enseñarBuilds(c, ejecutar, *raiz, *detalle)
	case "claves":
		rotar := fs.Bool("rotar", false, "")
		if pos, err := parse(fs, args); err != nil || len(pos) > 0 {
			return usoMal(err)
		}
		a, err := almacenPropio()
		if err != nil {
			return err
		}
		if *rotar {
			if err := conLaGuardada(a, todo); err != nil {
				return err
			}
			return a.rotar(c)
		}
		if err := a.crear(c); err != nil {
			return err
		}
		if err := instalar(a, c); err != nil {
			c.printf("\nLas claves están bien, pero falta guardar con ellas una copia de esta herramienta: %v\nRepítelo: go run ./cmd/release instalar\n", err)
		}
		return nil
	case "instalar":
		if pos, err := parse(fs, args); err != nil || len(pos) > 0 {
			return usoMal(err)
		}
		a, err := almacenPropio()
		if err != nil {
			return err
		}
		return instalar(a, c)
	case "ensayo-claves":
		if pos, err := parse(fs, args); err != nil || len(pos) > 0 {
			return usoMal(err)
		}
		a, err := almacenPropio()
		if err != nil {
			return err
		}
		if err := conLaGuardada(a, todo); err != nil {
			return err
		}
		return a.ensayo(c)
	case "aprobar":
		o := opcionesAprobar{}
		pos, err := parse(opcionesDeAprobar(&o), args)
		if err != nil || len(pos) > 1 {
			return usoMal(err)
		}
		if len(pos) == 1 {
			o.tag = pos[0]
		}
		a, err := almacenPropio()
		if err != nil {
			return err
		}
		if !o.soloComprobar {
			if err := conLaGuardada(a, todo); err != nil {
				return err
			}
		}
		return aprobar(c, ejecutar, a, o)
	case "app":
		repo, comprobar := fs.String("repo", "", ""), fs.Bool("solo-comprobar", false, "")
		pos, err := parse(fs, args)
		if err != nil || len(pos) != 1 || pos[0] != "claves" && pos[0] != "publicar" || pos[0] == "claves" && *comprobar {
			return usoMal(err)
		}
		a, err := almacenPropio()
		if err != nil {
			return err
		}
		if !*comprobar {
			if err := conLaGuardada(a, todo); err != nil {
				return err
			}
		}
		if pos[0] == "claves" {
			return a.crearApp(c, ejecutarCon)
		}
		return publicarApp(c, ejecutar, ejecutarCon, a, *repo, *comprobar)
	case "verificar":
		repo := fs.String("repo", "", "")
		pos, err := parse(fs, args)
		if err != nil || len(pos) != 1 {
			return usoMal(err)
		}
		return verificar(c, ejecutar, *repo, pos[0])
	}
	return fmt.Errorf("%w: no existe «%s»", errUso, cmd)
}

func conLaGuardada(a *almacen, args []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return a.soloLaGuardada(self, args)
}

func instalar(a *almacen, c *consola) error {
	raiz, err := ejecutar("", nil, "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("hay que ejecutarlo dentro de la carpeta del repositorio: %w", err)
	}
	return a.instalar(c, ejecutar, strings.TrimSpace(string(raiz)))
}

func opcionesDeAprobar(o *opcionesAprobar) *flag.FlagSet {
	fs := flag.NewFlagSet("aprobar", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&o.soloComprobar, "solo-comprobar", false, "")
	fs.StringVar(&o.motivo, "aunque-no-cuadre", "", "")
	fs.StringVar(&o.sinFirma, "publicada-sin-firma", "", "")
	fs.StringVar(&o.repo, "repo", "", "")
	return fs
}

func usoMal(err error) error {
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return errUso
	}
	return fmt.Errorf("%w: %w", errUso, err)
}

// parse admite las opciones antes o después de los argumentos: «aprobar <tag>
// -solo-comprobar» también vale. Con el paquete flag a secas, lo de detrás del tag
// no se miraría, y aquí eso sería firmar cuando se ha pedido no hacerlo.
func parse(fs *flag.FlagSet, args []string) (pos []string, err error) {
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
}

// consola es la conversación con la persona. Los tests ponen otra.
type consola struct {
	in     *bufio.Reader
	out    io.Writer
	secret func(out io.Writer, prompt string) (string, error)
}

func (c *consola) printf(format string, a ...any) { fmt.Fprintf(c.out, format, a...) }

func (c *consola) linea(prompt string) (string, error) {
	c.printf("%s", prompt)
	s, err := c.in.ReadString('\n')
	if err != nil && s == "" {
		return "", errors.New("no hay nadie al teclado para contestar")
	}
	return strings.TrimSpace(s), nil
}

// confirma pide un «sí» escrito: con Intro a secas no sigue.
func (c *consola) confirma(prompt string) (bool, error) {
	s, err := c.linea(prompt)
	s = strings.ToLower(s)
	return s == "sí" || s == "si", err
}

func (c *consola) secreto(prompt string) (string, error) { return c.secret(c.out, prompt) }

// secretoTerminal lee una frase sin enseñarla.
func secretoTerminal(out io.Writer, prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("la frase de paso solo se puede escribir a mano: abre PowerShell o Terminal de Windows y repite la orden ahí")
	}
	fmt.Fprint(out, prompt)
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(out)
	return string(b), err
}

// ejecutor lanza un programa en dir con env (nil, el de este proceso) y devuelve su
// salida estándar. Los tests lo cambian para no llamar a GitHub.
type ejecutor func(dir string, env []string, name string, args ...string) ([]byte, error)

func ejecutar(dir string, env []string, name string, args ...string) ([]byte, error) {
	return ejecutarComo(dir, env, "", name, args...)
}

// conFrase lanza un programa que lee la frase de paso por la entrada estándar: en la línea
// de órdenes, en un fichero o en el entorno la vería cualquier otro programa del PC.
type conFrase func(entrada, name string, args ...string) ([]byte, error)

func ejecutarCon(entrada, name string, args ...string) ([]byte, error) {
	return ejecutarComo("", nil, entrada, name, args...)
}

func ejecutarComo(dir string, env []string, entrada, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = dir, env
	if entrada != "" {
		cmd.Stdin = strings.NewReader(entrada)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, fmt.Errorf("no encuentro el programa %s en este PC", name)
	}
	if err != nil {
		return out, fmt.Errorf("%s: %w: %s", name, err, limpio(ultimas(stderr.String(), 15)))
	}
	return out, nil
}

// ultimas deja las n últimas líneas.
func ultimas(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(l[max(0, len(l)-n):], "\n")
}

// limpio quita los caracteres de control de un texto de fuera (un commit, un nombre
// de fichero): con ellos se puede borrar o cambiar lo que ya hay en la terminal, y
// aquí se decide por lo que se lee. Deja los saltos de línea y los tabuladores.
func limpio(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < ' ', r >= 0x7f && r < 0xa0, r >= 0x200b && r <= 0x200f, r >= 0x2028 && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0xfeff:
			return -1
		}
		return r
	}, s)
}
