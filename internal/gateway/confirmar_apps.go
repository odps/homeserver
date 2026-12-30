package gateway

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"homeserver/internal/gateway/hub"
	"homeserver/platform/statefile"
)

// «Pedir confirmación para abrir Cartera y Papeles en la web»: un ajuste de cada cuenta,
// apagado de serie. Con él, una sesión sin llave ni código recientes no abre nada de esas
// apps: ni páginas, ni ficheros, ni la API. Los tokens (la app del móvil, Talia, un agente)
// no pasan por aquí: ahí no hay nadie a quien preguntar, y la app tiene su propio bloqueo.
//
// Va en state/gateway-confirmar.json, aparte de gateway-accounts.json: una versión anterior
// reescribe ese y tira los campos que no conoce, y al volver aquí se habría apagado solo.

// appsConfirmadas son las que lo piden.
var appsConfirmadas = []string{"cartera", "papeles"}

// maxRepetido es lo que puede medir un formulario que se repite tras confirmar.
const maxRepetido = 1 << 20

const confirmaAntes = "Confirma antes que eres tú: ábrela en la web."

// confirmaPuesta es una cuenta que lo tiene puesto. Con la fecha de alta: otra cuenta con el
// mismo nombre no lo hereda. No es el id, que cambia al reparar las cuentas.
type confirmaPuesta struct {
	Created time.Time `json:"created"`
}

type confirmaStore struct {
	path  string
	mu    sync.Mutex // cambios
	leido leido[confirmaPuesta]
}

func newConfirmaStore(state string) *confirmaStore {
	return &confirmaStore{path: filepath.Join(state, "gateway-confirmar.json")}
}

// puesto dice si esa cuenta lo tiene. Si el fichero no se entiende, sí: no se sabe, y con
// el código se entra igual.
func (s *confirmaStore) puesto(user string, u appUser) bool {
	m, err := s.leido.get(s.path)
	if err != nil {
		return true
	}
	c, ok := m[user]
	return ok && c.Created.Equal(u.Created)
}

// cambia pasa f por lo que hay en el disco y lo guarda si dice que ha cambiado.
func (s *confirmaStore) cambia(f func(map[string]confirmaPuesta) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	soltar, err := statefile.Lock(candado(s.path))
	if err != nil {
		return err
	}
	defer soltar()
	m, _, err := leerJSON[confirmaPuesta](s.path)
	if err != nil {
		return err
	}
	if !f(m) {
		return nil
	}
	return s.leido.guardar(s.path, m)
}

func (s *confirmaStore) pon(user string, u appUser, si bool) error {
	return s.cambia(func(m map[string]confirmaPuesta) bool {
		if si {
			m[user] = confirmaPuesta{u.Created}
		} else {
			delete(m, user)
		}
		return true
	})
}

// repasoConfirmar olvida el de las cuentas que ya no están.
func (g *gateway) repasoConfirmar() {
	users, hay, err := g.users.todas()
	if err != nil || !hay {
		return
	}
	sobra := func(user string, c confirmaPuesta) bool {
		u, ok := users[user]
		return !ok || !u.Created.Equal(c.Created)
	}
	m, err := g.cuentas.confirmar.leido.get(g.cuentas.confirmar.path)
	if err == nil && !hayAlguna(m, sobra) {
		return
	}
	if err == nil {
		err = g.cuentas.confirmar.cambia(func(m map[string]confirmaPuesta) bool {
			n := len(m)
			for user, c := range m {
				if sobra(user, c) {
					delete(m, user)
				}
			}
			return len(m) != n
		})
	}
	if err != nil {
		g.log.Error("confirmar para abrir apps", "err", err)
	}
}

func hayAlguna(m map[string]confirmaPuesta, f func(string, confirmaPuesta) bool) bool {
	for k, v := range m {
		if f(k, v) {
			return true
		}
	}
	return false
}

// faltaConfirmar dice si a esa sesión hay que pedirle que confirme para abrir la app. Sin
// código de verificación no hay con qué: el ajuste se queda esperando a que lo active.
func (g *gateway) faltaConfirmar(app string, v visita) bool {
	return slices.Contains(appsConfirmadas, app) && v.Factor && !v.Reciente && g.cuentas.confirmar.puesto(v.User, v.usuario)
}

// noGuardar es para lo que sale de una de estas apps con el ajuste puesto: que el navegador
// no lo guarde, y al volver atrás lo pida otra vez.
func (g *gateway) noGuardar(app string, r *http.Request) bool {
	if !slices.Contains(appsConfirmadas, app) {
		return false
	}
	q, _ := quienDe(r)
	u, ok := g.users.get(q.User)
	return ok && q.Via == "web" && g.cuentas.confirmar.puesto(q.User, u)
}

// pideConfirmar contesta a quien le falta. Una página lleva a confirmar y vuelve; un
// formulario se repite con el código, sin perder lo escrito; a lo demás, un 403.
func (g *gateway) pideConfirmar(w http.ResponseWriter, r *http.Request, app string, next http.Handler) {
	v, _ := g.visitaDe(r)
	w.Header().Set("Cache-Control", "no-store")
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch {
	case v.Ses == nil:
		g.appDenied(w, r, app)
	case !esPagina(r):
		http.Error(w, "confirma con tu código para seguir", http.StatusForbidden)
	case soloLee(r):
		g.aConfirmar(w, r, r.URL.RequestURI())
	case v.rotas:
		g.avisaRotas(w, r)
	case mt == "application/x-www-form-urlencoded":
		r.Body = http.MaxBytesReader(w, r.Body, maxRepetido)
		if err := r.ParseForm(); err != nil {
			g.sinRepetir(w, r, app)
			return
		}
		g.repiteYSigue(w, r, v, next)
	default:
		// Un fichero no cabe en una página para repetirlo. Se lee lo que venga, hasta lo que
		// admiten: si no, el navegador ve cortada la conexión en vez de esto.
		ruta := strings.TrimPrefix(r.URL.Path, "/"+app)
		if rutaDeSubida(uploads[app], r.Method, ruta) >= 0 {
			plazoDe(r).ampliar(g.limites().subida)
		}
		cuerpo := http.MaxBytesReader(w, r.Body, limiteCuerpo(g.apps[app], r.Method, ruta))
		principio, err := io.ReadAll(io.LimitReader(cuerpo, maxRepetido+1))
		if err == nil && len(principio) <= maxRepetido {
			if campos, ok := sinFicheros(r, principio); ok {
				r.PostForm, r.Form = campos, r.URL.Query()
				for k, l := range campos {
					r.Form[k] = append(slices.Clone(l), r.Form[k]...)
				}
				g.repiteYSigue(w, r, v, next)
				return
			}
		}
		io.Copy(io.Discard, cuerpo)
		g.sinRepetir(w, r, app)
	}
}

// repiteYSigue pide el código con el formulario ya leído (r.PostForm) a cuestas; con el bueno, la
// app lo recibe como se mandó, sin los campos del código.
func (g *gateway) repiteYSigue(w http.ResponseWriter, r *http.Request, v visita, next http.Handler) {
	r2, ok := g.repiteConCodigo(w, ponVisita(r, v, v.Ses), v, false, inicioDe(r))
	if !ok {
		return
	}
	v, _ = g.visitaDe(r2)
	var cuerpo bytes.Buffer
	if esMultiparte(r2) {
		m := multipart.NewWriter(&cuerpo)
		for _, k := range clavesDe(r2.PostForm) {
			for _, val := range r2.PostForm[k] {
				m.WriteField(k, val) // en memoria no falla
			}
		}
		m.Close()
		r2.Header.Set("Content-Type", m.FormDataContentType())
	} else {
		cuerpo.WriteString(r2.PostForm.Encode())
	}
	r2.Body, r2.ContentLength = io.NopCloser(&cuerpo), int64(cuerpo.Len())
	r2.TransferEncoding = nil
	next.ServeHTTP(w, conQuien(r2, v.quien))
}

func esMultiparte(r *http.Request) bool {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return mt == "multipart/form-data"
}

// sinFicheros son los campos de un formulario multipart al que no se le ha puesto ningún fichero:
// el navegador manda el hueco, sin nombre y vacío. Con uno, o si no se entiende, false.
func sinFicheros(r *http.Request, cuerpo []byte) (url.Values, bool) {
	mt, p, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" || p["boundary"] == "" {
		return nil, false
	}
	campos := url.Values{}
	for m := multipart.NewReader(bytes.NewReader(cuerpo), p["boundary"]); ; {
		parte, err := m.NextPart()
		if err == io.EOF {
			return campos, true
		}
		if err != nil {
			return nil, false
		}
		b, err := io.ReadAll(parte)
		_, disp, errDisp := mime.ParseMediaType(parte.Header.Get("Content-Disposition"))
		if err != nil || errDisp != nil {
			return nil, false
		}
		if nombre, es := disp["filename"]; es {
			if nombre != "" || len(b) > 0 {
				return nil, false
			}
			continue
		}
		campos.Add(parte.FormName(), string(b))
	}
}

// deDonde es la página de esa app de la que venía un envío, para volver a ella. Solo si es de
// aquí y de esa app; si no se sabe, su portada. Si es la misma dirección a la que se manda (un
// formulario que ya había vuelto con un error), no se puede abrir.
func (g *gateway) deDonde(r *http.Request, app string) string {
	portada := "/" + app + "/"
	u, err := url.Parse(r.Referer())
	if err != nil || u.Host != r.Host || u.Path == r.URL.Path || !strings.HasPrefix(u.Path, portada) {
		return portada
	}
	if next := u.RequestURI(); g.nextDe(r, next) == next {
		return next
	}
	return portada
}

func (g *gateway) sinRepetir(w http.ResponseWriter, r *http.Request, app string) {
	g.avisa(w, r, http.StatusForbidden, "confirma con tu código para seguir", hub.Aviso{
		Que: "No se ha guardado", Texto: "Hacía más de 10 minutos que no confirmabas que eres tú. Confírmalo y vuelve a enviarlo.",
		Href: baseDe(r) + "/_confirmar?next=" + url.QueryEscape(g.deDonde(r, app)), Boton: "Confirmar"})
}

// ---- El ajuste ----

// susConfirmadas son los nombres de las que tiene esa cuenta: «Cartera y Papeles».
func (g *gateway) susConfirmadas(u appUser) string {
	var out []string
	for _, app := range appsConfirmadas {
		if _, ok := g.apps[app]; ok && u.allows(app) {
			out = append(out, g.appTitle(app))
		}
	}
	return strings.Join(out, " y ")
}

// abreConfirmada es el nombre de la app a la que se va, si es de las que lo piden.
func (g *gateway) abreConfirmada(next string) string {
	app, resto, _ := strings.Cut(strings.TrimPrefix(rutaDe(next), "/"), "/")
	if slices.Contains(appsConfirmadas, app) && !strings.HasPrefix(resto, "_") { // con «_», Mi cuenta vista desde ella
		return g.appTitle(app)
	}
	return ""
}

func (g *gateway) verConfirmar(w http.ResponseWriter, r *http.Request, status int, fallo error) {
	v, _ := g.visitaDe(r)
	apps := g.susConfirmadas(v.usuario)
	if apps == "" {
		g.noEncontrado(w, r)
		return
	}
	d := &hub.Confirmar{Marco: g.marco(r, "Confirmar para abrir "+apps), Apps: apps, Factor: v.Factor, Puesto: g.cuentas.confirmar.puesto(v.User, v.usuario)}
	d.Error = fallo
	g.pinta(w, r, status, kitHub(), "cuenta-confirmar", d)
}

// ponConfirmar es ask-on y ask-off. Que el código es reciente ya está comprobado.
func (g *gateway) ponConfirmar(w http.ResponseWriter, r *http.Request, v visita, si bool) {
	apps := g.susConfirmadas(v.usuario)
	if apps == "" || si && !v.Factor {
		g.verConfirmar(w, r, http.StatusConflict, errors.New("activa antes el código de verificación"))
		return
	}
	if err := g.cuentas.confirmar.pon(v.User, v.usuario, si); err != nil {
		g.log.Error("confirmar para abrir apps", "err", err)
		g.verConfirmar(w, r, http.StatusInternalServerError, errDe(sinSitio))
		return
	}
	evento, aviso := "confirmar_apps_quitado", "Hecho: "+apps+" se abren en la web sin confirmar."
	if si {
		evento, aviso = "confirmar_apps_puesto", "Hecho: "+apps+" piden confirmar en la web."
	}
	g.audit.add(evento, clientIP(r), map[string]string{"usuario": v.User})
	g.paginaCuenta(w, r, http.StatusOK, aviso, nil)
}
