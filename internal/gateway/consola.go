package gateway

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
)

// Las órdenes de consola sobre cuentas: «gateway cuenta …» y «gateway totp». Trabajan
// sobre los mismos ficheros que la pasarela en marcha, que lo ve en la petición siguiente:
// no hay que reiniciarla. Son también la salida de quien se ha quedado fuera.

type consolaCuentas struct {
	users    *userStore
	cuentas  *cuentaStore
	recovery *recoveryStore
	tokens   *tokenStore
	audit    *auditLog
	out      io.Writer
}

func (c *consolaCuentas) apunta(evento string, detalle map[string]string) {
	if detalle == nil {
		detalle = map[string]string{}
	}
	if detalle["origen"] == "" || detalle["origen"] == "sola" {
		detalle["origen"] = "consola"
	}
	c.audit.add(evento, "", detalle)
}

const usoCuenta = "uso: gateway cuenta [lista | vincular <usuario> | desvincular | clave <usuario> | sin-codigo <usuario> | reparar]"

func (c *consolaCuentas) cuenta(args []string) error {
	orden, arg := "", ""
	if len(args) > 0 {
		orden = args[0]
	}
	if len(args) > 1 {
		arg = strings.ToLower(strings.TrimSpace(args[1]))
	}
	conUsuario := orden == "vincular" || orden == "clave" || orden == "sin-codigo"
	if conUsuario && (len(args) != 2 || arg == "") || !conUsuario && len(args) != 1 {
		return errors.New(usoCuenta)
	}
	users, hay, err := c.users.todas()
	if err != nil {
		return fmt.Errorf("gateway-users.json no se puede leer: %w", err)
	}
	u, existe := users[arg]
	if conUsuario && !existe {
		return fmt.Errorf("no existe el usuario %q", arg)
	}
	// Lo que haría el repaso: puede que la pasarela aún no haya arrancado con esta versión,
	// o que la cuenta sea de hace un momento.
	switch {
	case orden == "reparar" || orden == "clave": // valen con el fichero roto
	case c.cuentas.primeraVez():
		evs, err := c.cuentas.primera(users)
		c.apuntaTodos(evs)
		if err != nil {
			return err
		}
	case hay:
		evs, err := c.cuentas.casa(users, time.Now())
		tokensDeAntes(evs, users, c.tokens)
		c.apuntaTodos(evs)
		if err != nil {
			return fmt.Errorf("%w; repáralas con «gateway cuenta reparar»", err)
		}
	}
	m, _ := c.cuentas.lee()
	id, _, _ := suya(m, arg, u.Created) // de quién son las llaves de acceso que se van
	switch orden {
	case "lista":
		return c.lista(users)
	case "vincular":
		laDeAntes := conPanel(m)
		antes, tenia, err := c.cuentas.vincula(arg, u)
		if err != nil {
			return err
		}
		c.apunta("cuenta_vinculada", map[string]string{"usuario": arg})
		if antes != "" {
			fmt.Fprintf(c.out, "%s ya no abre Administración.\n", antes)
		}
		if tenia {
			fmt.Fprintf(c.out, "El código de verificación que tenía %s ya no vale.\n", arg)
		}
		fmt.Fprintf(c.out, "%s abre Administración, y su código de verificación es ahora el de «gateway totp». Tiene que volver a entrar.\n", arg)
		c.quitaLlaves(id, arg)
		c.quitaLlaves(laDeAntes, antes)
	case "desvincular":
		user, err := c.cuentas.desvincula()
		if err != nil {
			return err
		}
		c.apunta("cuenta_desvinculada", map[string]string{"usuario": user})
		fmt.Fprintf(c.out, "%s ya no abre Administración y se queda sin código de verificación. Administración se abre por /login.\n", user)
		c.quitaLlaves(conPanel(m), user)
	case "clave":
		clave, err := c.users.resetPassword(arg)
		if err != nil {
			return err
		}
		c.apunta("usuario_reset", map[string]string{"usuario": arg})
		fmt.Fprintf(c.out, "Contraseña temporal de %s (no se vuelve a enseñar): %s\nSus sesiones se han cerrado; las abiertas por /login, no.\n", arg, clave)
		c.quitaLlaves(id, arg)
	case "sin-codigo":
		if _, err := c.cuentas.lee(); err != nil {
			return err
		}
		cta := m[id]
		if !cta.Panel && cta.Factor == nil {
			return fmt.Errorf("%s no tiene código de verificación", arg)
		}
		if err := c.cuentas.sinFactor(id); err != nil {
			return err
		}
		c.apunta("codigo_quitado", map[string]string{"usuario": arg})
		fmt.Fprintf(c.out, "%s ya no tiene código de verificación. Sus sesiones se han cerrado.\n", arg)
		c.quitaLlaves(id, arg)
	case "reparar":
		sin, evs, err := c.cuentas.repara(users, hay, time.Now())
		if err != nil {
			return err
		}
		c.apuntaTodos(evs)
		fmt.Fprintln(c.out, "Cuentas rehechas. El fichero roto queda al lado, con «.roto-» en el nombre.")
		if len(sin) > 0 {
			fmt.Fprintf(c.out, "Sin código de verificación, lo tuvieran o no: %s\n", strings.Join(sin, ", "))
		}
		fmt.Fprintln(c.out, "Las llaves de acceso y los móviles con la app que hubiera ya no valen: cada uno añade los suyos otra vez.")
		fmt.Fprintf(c.out, "Abre Administración: %s\n", quienAbre(c.cuentas))
	default:
		return errors.New(usoCuenta)
	}
	return nil
}

// quitaLlaves quita las llaves de acceso de una cuenta que acaba de quedarse sin código, o
// que recupera otro, y sus móviles con la app. Si no se pueden borrar tampoco valen, y las
// borra la pasarela.
func (c *consolaCuentas) quitaLlaves(id, user string) {
	n, err := c.cuentas.moviles.quitaTodos(id)
	switch {
	case err != nil:
		fmt.Fprintf(c.out, "Los móviles con la app de %s ya no valen; los borrará la pasarela.\n", user)
	case n > 0:
		c.apunta("movil_quitado", map[string]string{"usuario": user, "cuantos": strconv.Itoa(n)})
		fmt.Fprintf(c.out, "Se han quitado los móviles con la app de %s.\n", user)
	}
	n, err = c.cuentas.llaves.quitaTodas(id)
	switch {
	case err != nil:
		fmt.Fprintf(c.out, "Las llaves de acceso de %s ya no valen; las borrará la pasarela.\n", user)
	case n > 0:
		c.apunta("llave_quitada", map[string]string{"usuario": user, "cuantas": strconv.Itoa(n)})
		fmt.Fprintf(c.out, "Se han quitado las llaves de acceso de %s.\n", user)
	}
}

// conPanel es el id de la cuenta que abre Administración; vacío, ninguna.
func conPanel(m map[string]cuenta) string {
	for id, c := range m {
		if c.Panel {
			return id
		}
	}
	return ""
}

func (c *consolaCuentas) apuntaTodos(evs []evento) {
	for _, e := range evs {
		c.apunta(e.nombre, e.detalle)
	}
}

func quienAbre(s *cuentaStore) string {
	m, _ := s.lee()
	for _, c := range m {
		if c.Panel {
			return c.User
		}
	}
	return "ninguna cuenta; vincula una con «gateway cuenta vincular <usuario>»"
}

func (c *consolaCuentas) lista(users map[string]appUser) error {
	m, err := c.cuentas.lee()
	if err != nil {
		return err
	}
	var lineas []string
	for id, cta := range m {
		if id == clavePanel {
			continue
		}
		que := []string{}
		u, existe := users[cta.User]
		if cta.Panel {
			que = append(que, "abre Administración")
		}
		if f := c.cuentas.factorDe(id, cta); f.id != "" {
			que = append(que, "con código")
		}
		if !cta.Deleted.IsZero() {
			que = append(que, "borrada")
		} else if existe && u.Disabled {
			que = append(que, "desactivada")
		}
		lineas = append(lineas, strings.TrimRight(fmt.Sprintf("%-24s %s  %s", cta.User, id, strings.Join(que, ", ")), " "))
	}
	slices.Sort(lineas)
	for _, l := range lineas {
		fmt.Fprintln(c.out, l)
	}
	return nil
}

// totp crea un secreto nuevo, enseña el QR, pide un código para comprobar que la app lo
// ha leído bien y genera códigos de recuperación nuevos.
func (c *consolaCuentas) totp() error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("totp necesita una terminal (ssh -t)")
	}
	return c.codigoNuevo(os.Stdin, newTOTPSecret(), time.Now)
}

func (c *consolaCuentas) codigoNuevo(in io.Reader, secreto string, now func() time.Time) error {
	uri := otpauthURI(secreto, "administracion")
	qr, err := qrText(uri)
	if err != nil {
		return err
	}
	b, err := leeSecreto(secreto)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "Escanea este código con tu app de códigos (Aegis, Google Authenticator…):\n\n%s\n", qr)
	fmt.Fprintf(c.out, "Si no puedes escanearlo, introduce la clave a mano: %s\n\n", secreto)
	lineas := bufio.NewReader(in)
	var paso uint64
	for tries := 0; ; tries++ {
		fmt.Fprint(c.out, "Escribe el código de 6 dígitos que muestra la app: ")
		line, err := lineas.ReadString('\n')
		if err != nil {
			return err
		}
		var ok bool
		if paso, ok = compruebaTOTP(b, line, 0, now()); ok {
			break
		}
		if tries == 2 {
			return errors.New("el código no coincide; no se ha cambiado nada")
		}
		fmt.Fprintf(c.out, "No coincide. En el servidor son las %s: mira si es la hora de tu móvil.\n", now().In(madrid).Format("15:04:05"))
	}
	id, codes, err := ponFactorPanel(c.cuentas, c.recovery, secreto, b, paso)
	if id == "" {
		return err
	}
	c.apunta("codigo_cambiado", nil)
	m, _ := c.cuentas.lee()
	c.quitaLlaves(conPanel(m), quienAbre(c.cuentas))
	if err != nil {
		return fmt.Errorf("el código ya es el nuevo, pero los de recuperación siguen siendo los de antes: %w", err)
	}
	fmt.Fprintln(c.out, "\nCódigo de verificación guardado. Códigos de recuperación (cada uno sirve una vez).")
	fmt.Fprintln(c.out, "Guárdalos en tu gestor de contraseñas; no se vuelven a mostrar:")
	for _, code := range codes {
		fmt.Fprintln(c.out, "  "+code)
	}
	fmt.Fprintln(c.out, "\nYa vale, sin reiniciar nada. Se cierran las sesiones de Administración y las de la cuenta que la abre.")
	return nil
}
