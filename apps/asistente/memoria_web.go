package asistente

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/fmtes"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// La página Recuerdos: verlos, añadir, cambiar y olvidar, con formularios y sin JavaScript.
// Lo que se escribe aquí es de la persona, a sabiendas: valen el tamaño, el tope y que no
// lleve direcciones web. Un teléfono sí se admite: al modelo le llega con su etiqueta.

const rutaRecuerdos = "/recuerdos"

// quienEntra es a.persona: la cuenta unida al asistente, con su sesión. Si no, ya ha
// contestado.
type quienEntra func(http.ResponseWriter, *http.Request) (config, bool)

// memoriaRutas pone la página «Lo que recuerdo» (/recuerdos).
func (a *agent) memoriaRutas(site *httpx.Site) { a.rutasRecuerdos(site, a.persona) }

func (a *agent) rutasRecuerdos(site *httpx.Site, entra quienEntra) {
	w := &webRecuerdos{site, a}
	// Todas pasan por aquí: ninguna mira nada antes de saber quién es.
	de := func(h func(http.ResponseWriter, *http.Request, string) error) httpx.Handler {
		return func(rw http.ResponseWriter, r *http.Request, _ app.Identity) error {
			c, ok := entra(rw, r)
			if !ok {
				return nil
			}
			return h(rw, r, c.AppsUser)
		}
	}
	site.Get(rutaRecuerdos, de(w.lista))
	site.Post(rutaRecuerdos+"/nuevo", de(w.nuevo))
	site.Delete(rutaRecuerdos, de(w.olvidaTodo))
	site.Get(rutaRecuerdos+"/{cual}", de(w.uno))
	site.Post(rutaRecuerdos+"/{cual}", de(w.cambia))
	site.Delete(rutaRecuerdos+"/{cual}", de(w.olvida))
}

type webRecuerdos struct {
	*httpx.Site
	a *agent
}

// Los avisos después de guardar, por la clave de ?ok=.
var dichoRecuerdos = map[string]string{
	"recordado": "Guardado.", "cambiado": "Cambiado.", "olvidado": "Olvidado.", "olvidado-todo": "Olvidado todo.",
}

type formRecuerdo struct {
	Texto      string
	Categorias []ui.Option
	Delicado   bool
}

func nuevoForm(texto, categoria string, delicado bool) formRecuerdo {
	f := formRecuerdo{Texto: texto, Delicado: delicado}
	for _, c := range categorias {
		f.Categorias = append(f.Categorias, ui.Option{Key: c.Clave, Label: c.Nombre, Selected: c.Clave == categoria})
	}
	return f
}

type filaRecuerdo struct {
	ID, Texto, Desde string
	Delicado         bool
}

type grupoRecuerdos struct {
	Nombre string
	Filas  []filaRecuerdo
}

type paginaRecuerdos struct {
	ui.Page
	Grupos     []grupoRecuerdos
	Hay, Maxim int
	Form       formRecuerdo
}

type paginaRecuerdo struct {
	ui.Page
	ID, Desde string
	Form      formRecuerdo
}

func (w *webRecuerdos) pagina(r *http.Request, titulo string) ui.Page {
	return ui.Page{Title: titulo, Tab: "recuerdos", Flash: dichoRecuerdos[r.URL.Query().Get("ok")]}
}

func (w *webRecuerdos) dia(t time.Time) string {
	return fmtes.LongDate(t.In(madrid), w.a.ahora().In(madrid))
}

func (w *webRecuerdos) lista(rw http.ResponseWriter, r *http.Request, dueno string) error {
	return w.pintaLista(rw, r, dueno, nuevoForm("", "persona", false), nil)
}

func (w *webRecuerdos) pintaLista(rw http.ResponseWriter, r *http.Request, dueno string, f formRecuerdo, mal error) error {
	list, err := w.a.store.recuerdos(r.Context(), dueno)
	if err != nil {
		return err
	}
	d := &paginaRecuerdos{Page: w.pagina(r, "Recuerdos"), Hay: len(list), Maxim: maxRecuerdos, Form: f}
	if mal != nil {
		d.Error, d.Status = mal, http.StatusUnprocessableEntity
	}
	for _, c := range categorias {
		g := grupoRecuerdos{Nombre: c.Nombre}
		for _, m := range slices.Backward(list) {
			if m.Categoria == c.Clave {
				g.Filas = append(g.Filas, filaRecuerdo{m.ID, m.Texto, w.dia(m.Cambiado), m.Delicado})
			}
		}
		if len(g.Filas) > 0 {
			d.Grupos = append(d.Grupos, g)
		}
	}
	return w.Render(rw, r, "recuerdos.html", d)
}

// deForm lee el formulario. El error es para enseñarlo encima de lo escrito.
func deForm(r *http.Request) (recuerdo, formRecuerdo, error) {
	m := recuerdo{Categoria: categoriaDe(r.PostForm.Get("categoria")), Estado: recuerdoGuardado}
	escrito := r.PostForm.Get("texto")
	var err error
	m.Texto, err = limpiaRecuerdo(escrito)
	m.Delicado = r.PostForm.Get("delicado") == "1" || esDelicado(escrito)
	return m, nuevoForm(escrito, m.Categoria, m.Delicado), err
}

// paraFormulario separa lo que se le explica a la persona de lo que es un fallo.
func paraFormulario(err error) (mal, fallo error) {
	var dicho said
	if errors.As(err, &dicho) {
		return app.Bad(dicho), nil
	}
	return nil, err
}

func (w *webRecuerdos) nuevo(rw http.ResponseWriter, r *http.Request, dueno string) error {
	m, f, err := deForm(r)
	if err == nil {
		_, err = w.a.store.apuntaRecuerdo(r.Context(), dueno, m)
	}
	if err == nil {
		return httpx.Back(rw, r, rutaRecuerdos, "recordado")
	}
	mal, fallo := paraFormulario(err)
	if fallo != nil {
		return fallo
	}
	return w.pintaLista(rw, r, dueno, f, mal)
}

func (w *webRecuerdos) busca(r *http.Request, dueno string) (recuerdo, error) {
	m, ok, err := w.a.store.recuerdo(r.Context(), dueno, r.PathValue("cual"))
	if err == nil && !ok {
		err = app.ErrNotFound
	}
	return m, err
}

func (w *webRecuerdos) uno(rw http.ResponseWriter, r *http.Request, dueno string) error {
	m, err := w.busca(r, dueno)
	if err != nil {
		return err
	}
	return w.Render(rw, r, "recuerdo.html", &paginaRecuerdo{Page: w.pagina(r, "Cambiar un recuerdo"), ID: m.ID,
		Desde: w.dia(m.Cambiado), Form: nuevoForm(m.Texto, m.Categoria, m.Delicado)})
}

func (w *webRecuerdos) cambia(rw http.ResponseWriter, r *http.Request, dueno string) error {
	antes, err := w.busca(r, dueno)
	if err != nil {
		return err
	}
	m, f, err := deForm(r)
	if err == nil {
		m.Sustituye = antes.ID
		_, err = w.a.store.apuntaRecuerdo(r.Context(), dueno, m)
	}
	if err == nil {
		return httpx.Back(rw, r, rutaRecuerdos, "cambiado")
	}
	mal, fallo := paraFormulario(err)
	if fallo != nil {
		return fallo
	}
	d := &paginaRecuerdo{Page: w.pagina(r, "Cambiar un recuerdo"), ID: antes.ID, Desde: w.dia(antes.Cambiado), Form: f}
	d.Error, d.Status = mal, http.StatusUnprocessableEntity
	return w.Render(rw, r, "recuerdo.html", d)
}

func (w *webRecuerdos) olvida(rw http.ResponseWriter, r *http.Request, dueno string) error {
	id := strings.ToLower(r.PathValue("cual"))
	if err := w.a.olvida(r.Context(), dueno, id); err != nil && !errors.Is(err, errNoEsta) { // si no está, está como se quería
		return err
	}
	return httpx.Back(rw, r, rutaRecuerdos, "olvidado")
}

func (w *webRecuerdos) olvidaTodo(rw http.ResponseWriter, r *http.Request, dueno string) error {
	now, err := w.a.store.ahora(r.Context())
	if err != nil {
		return err
	}
	if _, err := w.a.olvidaTodo(r.Context(), dueno, now); err != nil {
		return err
	}
	return httpx.Back(rw, r, rutaRecuerdos, "olvidado-todo")
}
