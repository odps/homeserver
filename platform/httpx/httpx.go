// Package httpx es la web de las apps de formularios: quién pide, los límites, las
// cabeceras, las redirecciones con aviso y las páginas de error, con el aspecto de
// platform/ui. Una app dice cómo es (ui.App), registra sus páginas y pinta:
//
//	site, err := httpx.New(env, ui.App{Title: "Notas", Accent: …, Tabs: …, Foot: …, Web: webFS})
//	site.Get("/{$}", w.list)
//	site.Post("/nota/{id}", w.save)
//	site.Delete("/nota/{id}", w.remove)
//
// Cada página es un Handler: recibe a la persona ya comprobada y, si no puede acabar,
// devuelve el error, que aquí se registra y se explica. Un POST llega con el formulario
// leído, y {id} ya se sabe que es un id.
//
// Que un POST venga de la propia web lo comprueba la pasarela (sameOrigin), que es quien
// tiene la cookie: las apps solo escuchan en 127.0.0.1 y piden su clave (platform/app).
package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"homeserver/platform/app"
	"homeserver/platform/ui"
)

// maxForm es lo que puede ocupar un formulario.
const maxForm = 32 << 10

// Handler es una página de la app para una persona que ha entrado. Su error decide la
// respuesta: app.ErrNotFound es un 404; app.Bad, lo que dice, y lo demás, un 500.
type Handler func(rw http.ResponseWriter, r *http.Request, who app.Identity) error

// Site es la web de una app. Se usa como un http.ServeMux.
type Site struct {
	kit *ui.Kit
	mux *http.ServeMux
	log *slog.Logger
}

// New prepara la web de una app y la pone en env.Mux, con sus estáticos, su manifiesto y
// sus páginas de error. Da un error si algo está mal, y entonces la app no debe arrancar.
func New(env *app.Env, a ui.App) (*Site, error) {
	kit, err := ui.New(a)
	if err != nil {
		return nil, err
	}
	s := &Site{kit: kit, mux: http.NewServeMux(), log: env.Log}
	s.mux.HandleFunc("GET /static/", kit.ServeStatic)
	s.mux.HandleFunc("GET /assets/", kit.ServeIcon)
	s.mux.HandleFunc("GET /manifest.webmanifest", func(rw http.ResponseWriter, r *http.Request) {
		kit.ServeManifest(rw, Base(r))
	})
	env.Mux.Handle("/", s)
	env.ErrorPage = func(rw http.ResponseWriter, r *http.Request) {
		s.showError(rw, r, http.StatusInternalServerError, "")
	}
	return s, nil
}

// ServeHTTP atiende las rutas de la app y pone en la carcasa los errores que salgan en
// texto plano (errores.go).
func (s *Site) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	ew := &errorWriter{ResponseWriter: rw, on: wantsPage(r)}
	s.mux.ServeHTTP(ew, r)
	if ew.status != 0 {
		s.showError(rw, r, ew.status, ew.message())
	}
}

// Handle y HandleFunc registran una ruta tal cual, como en http.ServeMux: lo que no es
// una página (una API, una imagen) o las de una app que aún no usa Handler.
func (s *Site) Handle(pattern string, h http.Handler) { s.mux.Handle(pattern, h) }

func (s *Site) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	s.mux.HandleFunc(pattern, h)
}

// Get registra una página.
func (s *Site) Get(path string, h Handler) { s.mux.HandleFunc("GET "+path, s.page(h)) }

// Post registra lo que hace un formulario. Al handler le llega en r.PostForm. Los que
// llevan ficheros van con HandleFunc y User, y su propio límite.
func (s *Site) Post(path string, h Handler) {
	s.mux.HandleFunc("POST "+path, s.page(func(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
		if err := readForm(rw, r, maxForm); err != nil {
			return err
		}
		return h(rw, r, who)
	}))
}

// Delete registra POST path/borrar, el otro lado de la pieza «confirm»: sin confirmar,
// vuelve a la página de lo que se borra para que pregunte.
func (s *Site) Delete(path string, h Handler) {
	s.Post(path+"/borrar", func(rw http.ResponseWriter, r *http.Request, who app.Identity) error {
		if r.PostForm.Get("confirmar") != "1" {
			http.Redirect(rw, r, strings.TrimSuffix(r.URL.EscapedPath(), "/borrar")+"?borrar=1#borrar", http.StatusSeeOther)
			return nil
		}
		return h(rw, r, who)
	})
}

// page convierte un Handler: la persona, el id de la ruta y el error.
func (s *Site) page(h Handler) http.HandlerFunc {
	return s.User(func(rw http.ResponseWriter, r *http.Request, who app.Identity) {
		if r.PathValue("id") != "" && ID(r) == 0 {
			s.NotFound(rw, r)
			return
		}
		if err := h(rw, r, who); err != nil {
			s.fail(rw, r, err)
		}
	})
}

// User exige la identidad que pone la pasarela.
func (s *Site) User(h func(http.ResponseWriter, *http.Request, app.Identity)) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		who := app.User(r)
		if !who.IsUser() {
			http.Error(rw, "entra desde la pasarela", http.StatusUnauthorized)
			return
		}
		h(rw, r, who)
	}
}

// Render pinta una página. Si la plantilla falla no sale nada a medias: devuelve el
// error, y la página es un 500. También devuelve ui.Page.Error si no es de lo que ha
// escrito la persona (app.Bad), que es lo único que se enseña en un formulario.
func (s *Site) Render(rw http.ResponseWriter, r *http.Request, name string, d ui.Data) error {
	if err := d.Shell().Error; err != nil && !app.IsBad(err) {
		return err
	}
	p := s.prepare(r, d)
	q := r.URL.Query()
	p.Confirm = q.Get("borrar") == "1"
	if p.Flash == "" {
		p.Flash = s.kit.Flashes[q.Get("ok")]
	}
	var b bytes.Buffer
	if err := s.kit.Execute(&b, name, d); err != nil {
		return err
	}
	s.write(rw, p, &b)
	return nil
}

func (s *Site) prepare(r *http.Request, d ui.Data) *ui.Page {
	who := app.User(r)
	if !who.IsUser() {
		who.Name = "" // sin cuenta no hay menú de cuenta
	}
	d.Shell().Juntas = Juntas(r)
	return s.kit.Prepare(d, Base(r), who.Name)
}

func (s *Site) write(rw http.ResponseWriter, p *ui.Page, b *bytes.Buffer) {
	h := rw.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", csp(s.kit.JS || p.Script != "", p.Script != ""))
	h.Set("Cache-Control", "no-store")
	// Nunca no-referrer: el navegador mandaría «Origin: null» en los formularios y la
	// pasarela los rechazaría todos, también «Salir».
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Length", strconv.Itoa(b.Len()))
	if p.Status != 0 {
		rw.WriteHeader(p.Status)
	}
	rw.Write(b.Bytes())
}

// csp es la política de una página: nada de fuera ni en línea. Un script solo donde se
// pide, y hablar con la app desde él, solo si es de la app.
func csp(script, connect bool) string {
	p := "default-src 'none'; style-src 'self'; img-src 'self'; manifest-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
	if script {
		p += "; script-src 'self'"
	}
	if connect {
		p += "; connect-src 'self'"
	}
	return p
}

// Base es la ruta de la app detrás de la pasarela («/gastos»), para sus enlaces. Una
// cabecera que no lo parezca no vale: acabaría en todas las direcciones de la página.
func Base(r *http.Request) string {
	b := strings.TrimRight(r.Header.Get("X-Forwarded-Prefix"), "/")
	if !strings.HasPrefix(b, "/") || strings.Contains(b, "//") ||
		strings.Trim(b, "/abcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
		return ""
	}
	return b
}

// JuntasHeader lleva, de las apps que van metidas en esta o en las que va metida («inside» en
// deploy/apps.json), las que tiene la cuenta, separadas por comas. La pone la pasarela y solo
// decide qué se enseña: quien abre una app sin permiso se queda en la puerta igual.
const JuntasHeader = "Hs-Juntas"

// Juntas son las de JuntasHeader.
func Juntas(r *http.Request) []string {
	return strings.FieldsFunc(r.Header.Get(JuntasHeader), func(c rune) bool { return c == ',' })
}

// VuelveHeader dice a la pasarela que la redirección es a otra app de las que van con esta: sin
// ella, le pondría delante la ruta de esta.
const VuelveHeader = "Hs-Vuelve"

// BackTo es Back, a una página de otra app que va con esta. Si la cuenta no la tiene, la
// pasarela lo deja en el inicio de esta.
func BackTo(rw http.ResponseWriter, r *http.Request, name, to, ok string) error {
	rw.Header().Set(VuelveHeader, name)
	return Back(rw, r, to, ok)
}

// Back lleva a otra página de la app después de guardar algo, con un aviso (una clave de
// ui.App.Flashes; vacía, sin él). to es una ruta de la app y puede llevar consulta y
// ancla; lo que no sea de la app lleva al inicio. El prefijo lo pone la pasarela.
//
// Devuelve siempre nil, para acabar un Handler con «return httpx.Back(…)».
func Back(rw http.ResponseWriter, r *http.Request, to, ok string) error {
	u, err := url.Parse(to)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || !strings.HasPrefix(u.Path, "/") ||
		strings.HasPrefix(u.Path, "//") || strings.Contains(u.Path, `\`) || strings.Contains(u.Path, "..") {
		u = &url.URL{Path: "/"}
	}
	if ok != "" {
		if u.RawQuery != "" {
			u.RawQuery += "&"
		}
		u.RawQuery += "ok=" + url.QueryEscape(ok)
	}
	http.Redirect(rw, r, u.String(), http.StatusSeeOther)
	return nil
}

// JSON responde con v a otra app o a un script.
func JSON(rw http.ResponseWriter, v any) error {
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")
	return json.NewEncoder(rw).Encode(v)
}

// ID es el {id} de la ruta. En un Handler ya se ha comprobado; en otro caso, 0 si no vale.
func ID(r *http.Request) int64 { return parseID(r.PathValue("id")) }

// FormID es el id que viene en un campo del formulario, o 0.
func FormID(r *http.Request, field string) int64 { return parseID(r.PostForm.Get(field)) }

func parseID(s string) int64 {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 0 {
		return 0
	}
	return id
}

// Form lee el formulario de una ruta que no es un Handler, de limit bytes como mucho. Si no
// puede, ya ha respondido: 413 si no cabe y 400 si está mal.
func Form(rw http.ResponseWriter, r *http.Request, limit int64) bool {
	err := readForm(rw, r, limit)
	if err != nil {
		status := int(err.(statusError))
		e := explain(status)
		http.Error(rw, e.what+". "+e.text, status)
	}
	return err == nil
}

func readForm(rw http.ResponseWriter, r *http.Request, limit int64) error {
	r.Body = http.MaxBytesReader(rw, r.Body, limit)
	err := r.ParseForm()
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		return statusError(http.StatusRequestEntityTooLarge)
	case err != nil:
		return statusError(http.StatusBadRequest)
	}
	return nil
}
