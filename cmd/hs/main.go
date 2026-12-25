// hs es el único binario de Go del móvil: lleva todas las apps y los servicios, y
// elige qué ser por el nombre con el que se le llama, como busybox. En la release,
// bin/<app> y bin/<servicio> son enlaces a bin/hs, así que los scripts de arranque
// siguen diciendo «exec …/current/bin/gastos».
//
// También se le puede llamar por el suyo:
//
//	hs serve --apps=<app>      una app
//	hs <servicio> [args…]      un servicio
//
// Con un nombre que no conoce no arranca nada: lo dice y sale con 2.
//
// Todo lo que se importa aquí se inicializa en todos los procesos, sean lo que sean:
// lo que cueste, solo al usarlo (docs/CONVENTIONS.md; lo vigila init_test.go).
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"homeserver/platform/app"
	"homeserver/platform/version"
)

const self = "hs"

// autotest es updater.Autotest (lo vigila autotest_test.go). No se importa de allí: lo que
// importa este fichero cuenta en la huella de todos los programas (cmd/release/builds.go),
// y cada cambio del updater reiniciaría todas las apps.
const autotest = "--arranca"

func main() {
	start, err := choose(os.Args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hs: %v\n\n", err)
		usage(os.Stderr)
		os.Exit(2)
	}
	os.Exit(start())
}

// choose dice qué ejecutar, sin ejecutar nada.
func choose(args []string) (start func() int, err error) {
	if len(args) == 0 {
		return nil, errors.New("sin nombre de programa")
	}
	name, args := strings.TrimSuffix(filepath.Base(args[0]), ".exe"), args[1:]
	if name != self {
		return program(name, args)
	}
	if len(args) == 0 {
		return nil, errors.New("falta decir qué arrancar")
	}
	if args[0] != "serve" {
		if services[args[0]] == nil {
			return nil, fmt.Errorf("no hay ningún servicio %q", args[0])
		}
		return program(args[0], args[1:])
	}
	fs := flag.NewFlagSet("hs serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // el error sale en main
	list := fs.String("apps", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return nil, fmt.Errorf("serve: %w", err)
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("serve: sobra %q", fs.Arg(0))
	}
	switch names := strings.Split(*list, ","); {
	case *list == "":
		return nil, errors.New("serve: falta --apps=<app>")
	case len(names) > 1:
		return nil, errors.New("serve: de momento, una app por proceso")
	case apps[names[0]] == nil:
		return nil, fmt.Errorf("no hay ninguna app %q", names[0])
	default:
		return program(names[0], nil)
	}
}

// program es la app o el servicio que se llama así. Las apps no miran los argumentos.
func program(name string, args []string) (func() int, error) {
	spec, run := apps[name], services[name]
	if (spec != nil || run != nil) && len(args) == 1 && args[0] == autotest {
		return func() int { return selfTest(name, spec) }, nil
	}
	if spec != nil {
		return func() int { app.Run(spec()); return 0 }, nil
	}
	if run != nil {
		return func() int { return run(args) }, nil
	}
	return nil, fmt.Errorf("no hay ninguna app ni servicio %q", name)
}

// selfTest dice que el programa arranca, y qué versión es, sin hacer nada más: ni lee la
// configuración ni abre puertos. Con esto «updater comprobar» prueba en el móvil todos
// los de una release antes de pasar a ella.
func selfTest(name string, spec func() app.App) int {
	if spec != nil {
		if a := spec(); a.Name != name || a.Setup == nil {
			fmt.Fprintf(os.Stderr, "hs: la app %s dice ser %q\n", name, a.Name)
			return 1
		}
	}
	fmt.Println(name, version.Version)
	return 0
}

func usage(w io.Writer) {
	names := func(m []string) string {
		if len(m) == 0 {
			return "ninguno"
		}
		return strings.Join(m, ", ")
	}
	fmt.Fprintf(w, `Uso: hs serve --apps=<app>
     hs <servicio> [argumentos]
     <app o servicio>, con un enlace a hs que se llame así
Apps: %s
Servicios: %s
`, names(slices.Sorted(maps.Keys(apps))), names(slices.Sorted(maps.Keys(services))))
}
