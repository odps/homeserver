package updater

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// «updater volver» es la salida cuando la versión activa responde pero no sirve:
// con firmas, el updater ya no instala nada más antiguo que lo instalado, así que
// publicar en GitHub una anterior no basta. Se usa por SSH en el móvil:
//
//	~/srv/current/bin/updater volver                    qué versiones hay
//	~/srv/current/bin/updater volver <tag> [motivo…]    vuelve a esa
//
// Solo valen las que ya están en el móvil: se comprobaron al instalarlas.

func volverCmd(ctx context.Context, args []string, out io.Writer) error {
	home, _ := os.UserHomeDir()
	if err := cargaEnv(filepath.Join(env("SRV_DIR", filepath.Join(home, "srv")), "env", "updater.env")); err != nil {
		return err
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	u := newUpdater(cfg, logger())
	if len(args) == 0 {
		u.lista(out)
		return nil
	}
	suelta, err := u.bloquea(ctx, func() {
		fmt.Fprintln(out, "El updater está cambiando o comprobando la versión; espero a que acabe…")
	})
	if err != nil {
		return err
	}
	defer suelta()
	// Desde aquí se termina pase lo que pase: al reiniciar la pasarela puede
	// cortarse esta misma conexión.
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM, syscall.SIGPIPE)
	if err := u.volver(ctx, args[0], strings.Join(args[1:], " ")); err != nil {
		return err
	}
	fmt.Fprintf(out, "Activa: %s, y responde. No se instalará nada hasta que se publique una versión más nueva.\n", args[0])
	if u.recibo(args[0]).Por != porFirma && len(u.claves) > 0 {
		fmt.Fprintln(out, "Ojo: esa versión se instaló sin firma, así que su updater puede no exigirla.")
	}
	return nil
}

// volver cambia a una release que ya está en el móvil. Con el cerrojo echado.
func (u *updater) volver(ctx context.Context, tag, motivo string) error {
	if err := u.retoma(ctx); err != nil {
		u.log.Error("terminar el cambio que estaba a medias", "err", err)
	}
	actual := u.currentTag()
	if actual == "" {
		return errors.New("no hay ninguna versión activa")
	}
	if tag == actual {
		return fmt.Errorf("%s ya es la versión activa", tag)
	}
	if !slices.Contains(u.instaladas(), tag) {
		return fmt.Errorf("%q no está en el móvil; sin argumentos, enseño las que hay", tag)
	}
	m, err := u.manifest(tag)
	if err != nil {
		return err
	}
	if err := u.compruebaUpdater(ctx, tag); err != nil {
		return err
	}
	if err := u.ensureVendors(ctx, m, tag); err != nil {
		return err
	}
	// Una puesta a mano en releases/ puede traer una app nueva (docs/despliegue.md,
	// «Se han perdido todas las claves»): sin su rol y su env/ no arrancaría.
	if _, err := u.provisionApps(ctx, m); err != nil {
		return err
	}
	if motivo == "" {
		motivo = "sin motivo apuntado"
	}
	return u.cambia(ctx, cambio{De: actual, A: tag, Mano: true, Motivo: motivo})
}

func (u *updater) lista(out io.Writer) {
	actual, s, bad := u.currentTag(), u.estado(), u.descartados()
	for _, t := range u.instaladas() {
		notas := []string{"comprobada con checksums.txt, sin firma"}
		if u.recibo(t).Por == porFirma {
			notas[0] = "firmada"
		}
		if t == s.Anterior {
			notas = append(notas, "la anterior")
		}
		if slices.Contains(bad, t) {
			motivo := "descartada"
			if f := s.Fallos[t]; f != nil && f.Motivo != "" {
				motivo += ": " + f.Motivo
			}
			notas = append(notas, motivo)
		}
		marca := " "
		if t == actual {
			marca = "*"
		}
		fmt.Fprintf(out, "%s %s  (%s)\n", marca, t, strings.Join(notas, "; "))
	}
	fmt.Fprintln(out, "\nPara cambiar: updater volver <tag> [motivo…]")
}

// cargaEnv pone las variables de updater.env que falten: por SSH no están las que
// da el servicio. Solo entiende CLAVE=valor, que es lo que escribe bootstrap.sh.
func cargaEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok || !validEnvKey().MatchString(k) || os.Getenv(k) != "" {
			continue
		}
		if n := len(v); n >= 2 && (v[0] == '\'' || v[0] == '"') && v[n-1] == v[0] {
			v = v[1 : n-1]
		}
		os.Setenv(k, v)
	}
	return sc.Err()
}

// avisaFirmas deja dicho en el log de cada arranque si se exige firma.
func (u *updater) avisaFirmas() {
	if len(u.claves) == 0 {
		u.log.Warn("las releases no se comprueban con firma: este binario no lleva ninguna clave pública; basta con checksums.txt")
		return
	}
	var names []string
	for _, k := range u.claves {
		names = append(names, k.Name)
	}
	u.log.Info("solo se instalan releases firmadas", "claves", strings.Join(names, ", "))
}
