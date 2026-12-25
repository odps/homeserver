// copias comprueba, ensaya y descifra en el PC las copias de seguridad del
// homeserver (backups/copias/*.tar.gz.age; el formato, en cmd/copias/formato).
//
//	copias verificar copia…            los hashes cuadran, no falta ningún libro y,
//	                                   si hay clave a mano, se abre la cabecera
//	copias ensayo copia                la restaura entera en un PostgreSQL 18
//	                                   desechable y compara todo; no deja nada en claro
//	copias copia                       la lee entera y lista lo que lleva
//	copias -extraer dir copia          la descifra en dir, libros incluidos
//	copias -extraer dir x.dump.age     descifra un volcado de los que se hacen
//	                                   antes de desplegar (backups/*.dump.age)
//
// La clave privada se da con -clave: el fichero con la clave de age (la poscuántica,
// AGE-SECRET-KEY-PQ-1…, o una de las de antes, AGE-SECRET-KEY-1…), el que crea
// «release claves» (pide la frase de paso) o una clave SSH ed25519. Sin -clave, se usa %USERPROFILE%\.homeserver\copias.age.
//
// Se lanza con «go run ./cmd/copias …» o, si va a pedir la frase de paso, con la
// copia que deja «release instalar» junto a las claves (copias.exe): lo que haya en la
// carpeta del repositorio puede no haberlo mirado nadie.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"filippo.io/age"

	"homeserver/cmd/copias/formato"
)

const uso = `uso:
  copias verificar [-clave fichero] copia.tar.gz.age…
  copias ensayo    [-clave fichero] [-ram 4g] copia.tar.gz.age
  copias           [-clave fichero] [-extraer dir] copia.tar.gz.age
`

func main() {
	// Con Ctrl-C se recoge igual: el ensayo tiene que quitar su contenedor.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := cli(ctx, os.Args[1:], os.Stdout, fraseTerminal)
	if errors.Is(err, errUso) {
		fmt.Fprint(os.Stderr, uso)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

var errUso = errors.New("uso")

func cli(ctx context.Context, args []string, out io.Writer, frase pedirFrase) error {
	orden := ""
	if len(args) > 0 && (args[0] == "verificar" || args[0] == "ensayo") {
		orden, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("copias", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	clave := fs.String("clave", "", "")
	extraer := fs.String("extraer", "", "")
	objetos := fs.String("objetos", "", "") // por defecto, objetos/ junto a la copia
	ram := fs.String("ram", "4g", "")
	if err := fs.Parse(args); err != nil || fs.NArg() == 0 || fs.NArg() > 1 && orden != "verificar" || *extraer != "" && orden != "" {
		return errUso
	}
	dirObjetos := func(copia string) string {
		if *objetos != "" {
			return *objetos
		}
		return filepath.Join(filepath.Dir(copia), formato.DirObjetos)
	}

	if orden == "verificar" {
		// Aquí la clave es optativa, y no se pregunta nada: lo lanza la tarea
		// programada.
		var ids []age.Identity
		if *clave != "" {
			var err error
			if ids, err = leerIdentidades(*clave, frase); err != nil {
				return err
			}
		}
		var errs []error
		for _, copia := range fs.Args() {
			r, err := verificar(ctx, copia, dirObjetos(copia), ids)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", filepath.Base(copia), err))
				continue
			}
			fmt.Fprintf(out, "%s: %s\n", filepath.Base(copia), r)
		}
		return errors.Join(errs...)
	}

	copia := fs.Arg(0)
	ruta := *clave
	if ruta == "" {
		var err error
		if ruta, err = clavePorDefecto(); err != nil {
			return err
		}
	}
	ids, err := leerIdentidades(ruta, frase)
	if err != nil {
		return err
	}
	if orden == "" && strings.HasSuffix(copia, sufijoVolcado) {
		return leerVolcado(ctx, copia, *extraer, ids, out)
	}
	if orden == "ensayo" {
		return ensayar(ctx, copia, dirObjetos(copia), ids, *ram, out)
	}
	return leerEntera(ctx, copia, dirObjetos(copia), *extraer, ids, out)
}

// leerEntera lee la copia de principio a fin, la compara con su manifiesto y, si
// dir no está vacío, la deja allí descifrada.
func leerEntera(ctx context.Context, copia, objetos, dir string, ids []age.Identity, out io.Writer) error {
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	c, err := leerCopia(ctx, copia, ids, dir)
	if err != nil {
		return err
	}
	var total int64
	for _, nombre := range c.nombres() {
		total += c.ficheros[nombre].Tamano
		if strings.Count(nombre, "/") <= 1 {
			fmt.Fprintf(out, "  %s (%d bytes)\n", nombre, c.ficheros[nombre].Tamano)
		}
	}
	if err := c.comprobar(); err != nil {
		return err
	}
	libros, err := leerLibros(ctx, c, objetos, ids, dir)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Copia correcta: %d ficheros, %.1f MB sin comprimir", len(c.ficheros), float64(total)/(1<<20))
	if c.manifiesto != nil {
		fmt.Fprintf(out, ", y %d libros", libros)
	}
	fmt.Fprintln(out, ".")
	if len(c.sinEscribir) > 0 {
		fmt.Fprintf(out, "AVISO: sin extraer, porque este sistema no admite su nombre: %s.\n", strings.Join(c.sinEscribir, ", "))
	}
	if dir != "" {
		fmt.Fprintf(out, "Está descifrada en %s: bórrala en cuanto acabes, que lleva todas las claves.\n", dir)
	}
	return nil
}

// sufijoVolcado es el de los volcados que hace el updater antes de desplegar: solo
// la base de datos, sin tar.
const sufijoVolcado = ".dump.age"

func leerVolcado(ctx context.Context, ruta, dir string, ids []age.Identity, out io.Writer) error {
	f, err := os.Open(ruta)
	if err != nil {
		return err
	}
	defer f.Close()
	dec, err := age.Decrypt(ctxReader{ctx, f}, ids...)
	if err != nil {
		return fmt.Errorf("no se puede descifrar (¿otra clave?): %w", err)
	}
	cabecera := &limited{buf: &bytes.Buffer{}, n: 5}
	suma, err := copiarA(dir, formato.NombreDump, dec, cabecera)
	if err != nil {
		return fmt.Errorf("volcado dañado: %w", err)
	}
	if cabecera.buf.String() != "PGDMP" {
		return errors.New("no es un pg_dump")
	}
	fmt.Fprintf(out, "Volcado correcto: %.1f MB.\n", float64(suma.Tamano)/(1<<20))
	if dir != "" {
		fmt.Fprintf(out, "Está descifrado en %s: bórralo en cuanto acabes.\n", dir)
	}
	return nil
}
