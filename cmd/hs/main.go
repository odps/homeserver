// hs es el único binario de Go del móvil: lleva todas las apps y los servicios, y
// elige qué ser por el nombre con el que se le llama, como busybox. En la release,
// bin/<app> y bin/<servicio> son enlaces a bin/hs, así que los scripts de arranque
// siguen diciendo «exec …/current/bin/gastos».
//
// También se le puede llamar por el suyo:
//
//	hs serve --apps=<app>      una app, con la configuración del entorno
//	hs <servicio> [args…]      un servicio
//	hs serve --env-dir=<dir> --data-dir=<dir> --apps=<app>:<puerto>[,…]
//	                           una unidad: varias apps en un proceso (app.RunUnit), cada
//	                           una con <env>/<app>.env, <data>/<app> y su puerto
//	hs openapi …               la API de las apps, para el repositorio y para CI (openapi.go)
//
// La línea de una unidad la escribe el updater de una versión y la puede leer el hs de
// otra, si se corta un despliegue. Una app que no conoce se la salta, pero con una opción
// que no conoce no arranca nada: lo que falte se añade por el entorno (docs/adr/003).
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
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"homeserver/platform/app"
	"homeserver/platform/version"
)

const self = "hs"

// autotest es updater.Autotest (lo vigila autotest_test.go). No se importa de allí: lo que
// importa este fichero cuenta en la huella de todos los programas (cmd/release/builds.go),
// y cada cambio del updater reiniciaría todas las apps.
const autotest = "--arranca"

// memoryLimits son los límites blandos de memoria (GOMEMLIMIT), en bytes, de los servicios
// cuyo script no los puede poner, porque es de bootstrap.sh. En reposo usan la cuarta parte.
// El updater no lleva: no se ha medido haciendo una copia. A las apps se lo pone él, con
// lo que diga deploy/apps.json.
var memoryLimits = map[string]int64{"gateway": 64 << 20, "netwatch": 64 << 20}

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
	if args[0] == "openapi" {
		if start, err = openAPI(args[1:]); err != nil {
			return nil, fmt.Errorf("openapi: %w", err)
		}
		return start, nil
	}
	if args[0] != "serve" {
		if services[args[0]] == nil {
			return nil, fmt.Errorf("no hay ningún servicio %q", args[0])
		}
		return program(args[0], args[1:])
	}
	start, err = serve(args[1:])
	if err != nil {
		return nil, fmt.Errorf("serve: %w", err)
	}
	return start, nil
}

func serve(args []string) (func() int, error) {
	fs := flag.NewFlagSet("hs serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // el error sale en main
	list := fs.String("apps", "", "")
	envDir, dataDir := fs.String("env-dir", "", ""), fs.String("data-dir", "", "")
	test := fs.Bool(strings.TrimLeft(autotest, "-"), false, "")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	switch {
	case fs.NArg() > 0:
		return nil, fmt.Errorf("sobra %q", fs.Arg(0))
	case *list == "":
		return nil, errors.New("falta --apps=<app>")
	case *envDir == "" && *dataDir == "" && !*test:
		if strings.ContainsAny(*list, ",:") {
			return nil, errors.New("para varias apps, o con puertos, faltan --env-dir y --data-dir")
		}
		if apps[*list] == nil {
			return nil, fmt.Errorf("no hay ninguna app %q", *list)
		}
		return program(*list, nil)
	case *envDir == "" || *dataDir == "":
		return nil, errors.New("faltan --env-dir o --data-dir")
	}
	members, unknown, err := unit(*list, *envDir, *dataDir)
	if err != nil {
		return nil, err
	}
	if !*test {
		return func() int { return app.RunUnit(members) }, nil
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("no hay ninguna app %q", unknown)
	}
	return func() int {
		for _, m := range members {
			if code := checkSpec(m.Name, m.New); code != 0 {
				return code
			}
		}
		fmt.Println(self, version.Version)
		return 0
	}, nil
}

// unit son las apps de «agenda:8105,cartera:8109», y cuáles no lleva este binario. Esas
// no son un error: parar por una a las demás sería peor (app.Member.New).
func unit(list, envDir, dataDir string) (members []app.Member, unknown []string, err error) {
	ports := map[uint64]bool{}
	for _, item := range strings.Split(list, ",") {
		name, port, _ := strings.Cut(item, ":")
		n, err := strconv.ParseUint(port, 10, 16)
		if name == "" || err != nil || n == 0 {
			return nil, nil, fmt.Errorf("%q no es <app>:<puerto>", item)
		}
		if slices.ContainsFunc(members, func(m app.Member) bool { return m.Name == name }) || ports[n] {
			return nil, nil, fmt.Errorf("%q: la app o el puerto están repetidos", item)
		}
		ports[n] = true
		if apps[name] == nil {
			unknown = append(unknown, name)
		}
		members = append(members, app.Member{New: apps[name], Name: name, Addr: "127.0.0.1:" + port,
			EnvFile: filepath.Join(envDir, name+".env"), DataDir: filepath.Join(dataDir, name)})
	}
	return members, unknown, nil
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
		return func() int {
			if limit := memoryLimits[name]; limit != 0 && os.Getenv("GOMEMLIMIT") == "" {
				debug.SetMemoryLimit(limit)
			}
			return run(args)
		}, nil
	}
	return nil, fmt.Errorf("no hay ninguna app ni servicio %q", name)
}

// selfTest dice que el programa arranca, y qué versión es, sin hacer nada más: ni lee la
// configuración ni abre puertos. Con esto «updater comprobar» prueba en el móvil todos
// los de una release antes de pasar a ella.
func selfTest(name string, spec func() app.App) int {
	if spec != nil {
		if code := checkSpec(name, spec); code != 0 {
			return code
		}
	}
	fmt.Println(name, version.Version)
	return 0
}

func checkSpec(name string, spec func() app.App) int {
	if a := spec(); a.Name != name || a.Setup == nil {
		fmt.Fprintf(os.Stderr, "hs: la app %s dice ser %q\n", name, a.Name)
		return 1
	}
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
     hs serve --env-dir=<dir> --data-dir=<dir> --apps=<app>:<puerto>[,…]
     hs <servicio> [argumentos]
     hs openapi -w <dir> | -contra <dir>
     <app o servicio>, con un enlace a hs que se llame así
Apps: %s
Servicios: %s
`, names(slices.Sorted(maps.Keys(apps))), names(slices.Sorted(maps.Keys(services))))
}
