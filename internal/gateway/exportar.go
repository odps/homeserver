package gateway

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"homeserver/internal/gateway/hub"
)

// «Exportar mis datos»: un ZIP con un JSON por app, solo con lo de quien lo pide y con el
// segundo factor recién dado. Cada app escribe el suyo (platform/app/exportar.go) y aquí se
// comprime según llega: ni toca el disco ni se tiene entero en memoria.

// Lo que se acuerda con las apps. No se importa de platform/app: cada cambio suyo reiniciaría
// la pasarela. Lo compara un test de cmd/hs.
const (
	RutaExportar      = "/_exportar"
	ViaExportar       = "exportar"
	FilasExportar     = "Hs-Filas"
	IlegiblesExportar = "Hs-Ilegibles"

	rutaCuentaExportar = "/_cuenta/exportar"
)

// exportables son las apps de la cuenta que se pueden llevar, en orden. Dossier, de otro
// repositorio, tiene la suya.
func (g *gateway) exportables(u appUser) (names []string) {
	for name, a := range g.apps {
		if a.Kind != "node" && !a.Hidden && u.allows(name) {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(g.appTitle(a), g.appTitle(b)) })
	return names
}

func (g *gateway) verExportar(w http.ResponseWriter, r *http.Request, status int, fallo error) {
	v, _ := g.visitaDe(r)
	d := &hub.Exportar{Marco: g.marco(r, "Exportar mis datos"), SinCodigo: !v.Factor}
	for _, name := range g.exportables(v.usuario) {
		d.Apps = append(d.Apps, hub.AppExportar{Nombre: name, Titulo: g.tituloEn(name, v.usuario)})
	}
	d.Dossier = v.usuario.allows(appDossier) && g.apps[appDossier].Name != ""
	d.Error = fallo
	g.pinta(w, r, status, kitHub(), "cuenta-exportar", d)
}

// exporta contesta con el ZIP. Llega con la visita, el formulario y el segundo factor ya
// comprobados (postCuenta), salvo que la cuenta no tenga: entonces, primero se activa.
func (g *gateway) exporta(w http.ResponseWriter, r *http.Request, v visita) {
	if !v.Factor {
		g.verExportar(w, r, http.StatusForbidden, nil)
		return
	}
	apps := g.exportables(v.usuario)
	if una := r.PostFormValue("app"); una != "" {
		if !slices.Contains(apps, una) {
			g.verExportar(w, r, http.StatusBadRequest, errDe("Esa app no está entre las tuyas."))
			return
		}
		apps = []string{una}
	}
	if !g.exportando.TryLock() { // una a la vez: cada una ocupa una conexión de su app
		g.verExportar(w, r, http.StatusConflict, errDe("Ya se está preparando otra descarga. Espera a que acabe y vuelve a probar."))
		return
	}
	defer g.exportando.Unlock()
	now := g.clock()
	if !g.masCodigos.reserve("exportar|"+v.Ses.ID, now) {
		g.verExportar(w, r, http.StatusTooManyRequests, errDe("Son muchas descargas seguidas. Espera un cuarto de hora."))
		return
	}
	// Antes de empezar: quien corta la descarga al final ya se lo ha llevado casi todo.
	g.audit.add("datos_exportados", clientIP(r), map[string]string{"usuario": v.User, "apps": strings.Join(apps, ",")})
	plazoDe(r).ampliar(g.limites().grande)

	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", `attachment; filename="mis-datos-`+now.In(madrid).Format(time.DateOnly)+`.zip"`)
	h.Set("Cache-Control", "no-store")
	z := zip.NewWriter(&aRitmo{w, plazoDe(r), g.limites().escritura})
	entrada := func(name string) (io.Writer, error) {
		return z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
	}
	q := quien{Cuenta: v.Cuenta, User: v.User, Name: v.Name, Role: v.Role, Via: ViaExportar, AMR: v.AMR, Auth: v.Auth}
	leeme, faltan := []string{"Tus datos, tal como los guarda cada app, del " + now.In(madrid).Format("02/01/2006, 15:04") + ".", ""}, 0
	for _, name := range apps {
		dice, err := g.exportaApp(r.Context(), name, q, entrada)
		var falta faltaApp
		if errors.As(err, &falta) {
			// Que se vea en la lista de ficheros, sin tener que abrir nada.
			faltan++
			dice = "FALTA. " + falta.Error()
			var f io.Writer
			if f, err = entrada("FALTA-" + name + ".txt"); err == nil {
				_, err = io.WriteString(f, "No está lo de "+g.tituloEn(name, v.usuario)+". "+falta.Error()+"\r\n")
			}
		}
		if err != nil {
			if r.Context().Err() == nil {
				g.log.Error("exportar: se corta la descarga", "app", name, "err", err)
			}
			panic(http.ErrAbortHandler) // a medias, que la descarga falle: un ZIP cortado no puede parecer entero
		}
		leeme = append(leeme, "- "+g.tituloEn(name, v.usuario)+": "+dice)
	}
	leeme = append(leeme, "", "Son textos en JSON: se abren con cualquier editor o navegador. Van sin contraseña; guárdalos donde no los vea nadie.",
		"No van los ficheros: las fotos de Entreno, los archivos de Papeles y los libros se descargan en su app.",
		"Tampoco las contraseñas del correo ni ninguna otra clave.")
	if f, err := entrada("LEEME.txt"); err == nil {
		io.WriteString(f, strings.Join(leeme, "\r\n")+"\r\n")
	}
	if err := z.Close(); err != nil {
		panic(http.ErrAbortHandler)
	}
	if faltan > 0 {
		g.log.Warn("exportar: hay apps que no han dado lo suyo", "cuantas", faltan)
	}
}

// aRitmo corta a quien deja de leer: sin esto, un móvil que pierde la cobertura tendría
// ocupada la única descarga, y una conexión de la app, hasta el final del plazo.
type aRitmo struct {
	io.Writer
	p      *plazo
	cuanto time.Duration
}

func (a *aRitmo) Write(b []byte) (int, error) {
	if a.p != nil {
		a.p.rc.SetWriteDeadline(time.Now().Add(a.cuanto))
	}
	return a.Writer.Write(b)
}

// faltaApp es que una app no ha dado nada: el ZIP sigue sin ella, y lo dice.
type faltaApp string

func (f faltaApp) Error() string { return string(f) }

// exportaApp mete en el ZIP lo de una app y dice cuánto era. Un faltaApp es de antes de
// escribir nada; con cualquier otro error, la entrada está a medias.
func (g *gateway) exportaApp(ctx context.Context, name string, q quien, entrada func(string) (io.Writer, error)) (dice string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d%s", g.apps[name].Port, RutaExportar), nil)
	if err != nil {
		return "", err
	}
	g.firmar(req.Header, name, q)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		g.log.Error("exportar", "app", name, "err", err)
		return "", faltaApp("La app no ha respondido. Prueba otra vez dentro de un rato.")
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusForbidden:
		return "nada de esta cuenta.", nil
	case resp.StatusCode == http.StatusNotFound:
		return "", faltaApp("La app está arrancando o es de una versión anterior. Prueba otra vez dentro de un rato.")
	case resp.StatusCode != http.StatusOK:
		return "", faltaApp("La app ha fallado. Prueba otra vez dentro de un rato.")
	}
	f, err := entrada(name + ".json")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		return "", err
	}
	// Van detrás del cuerpo: sin ellas, no ha llegado al final.
	filas, err := strconv.Atoi(resp.Trailer.Get(FilasExportar))
	if err != nil {
		return "", errors.New("la app no ha llegado al final")
	}
	dice = miles(int64(filas)) + " filas."
	if filas == 1 {
		dice = "1 fila."
	}
	if mal := resp.Trailer.Get(IlegiblesExportar); mal != "" && mal != "0" {
		dice += " No se han podido abrir: " + mal + "; están marcadas con «ilegible»."
	}
	return dice, nil
}
