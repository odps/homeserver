package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// /api/v1/dossier/…: el seguimiento de Dossier para la app de Android. Dossier es de otro
// repositorio y no tiene operaciones: la pasarela las traduce a tres herramientas de su MCP y a
// su ruta de los PDF. Lo que no está en opsDossier no se puede pedir: ni ajustes, ni claves, ni
// perfil, ni borrar. El contrato lo guardan los ejemplos de api/fixtures/dossier.

const (
	appDossier      = "dossier"
	rutaMCPDossier  = "/api/mcp"
	rutaPDFsDossier = "/api/pdf"
)

const (
	maxDossier      = 4 << 20  // de una herramienta: cien candidaturas, o una con su oferta
	maxPDF          = 20 << 20 // un currículum con foto
	esperaDossier   = 20 * time.Second
	esperaPDF       = 90 * time.Second // lo imprime un Chromium, que puede estar arrancando
	maxListaDossier = 100              // lo más que da list_applications
	esperaCola      = 8 * time.Second  // con la lista, dentro de los 30 segundos que espera la app
	maxALaVez       = 8                // Dossier imprime de dos en dos
)

// huecosDossier son las que se atienden a la vez. Cada una puede tardar minuto y medio y guarda
// entera la respuesta: sin tope, un móvil que repite llenaría la pasarela, que es de todas.
var huecosDossier = make(chan struct{}, maxALaVez)

var opsDossier = map[string]func(*gateway, http.ResponseWriter, *http.Request) error{
	"home.get": (*gateway).dossierInicio, "application.get": (*gateway).dossierFicha,
	"application.mark": (*gateway).dossierMarca, "application.pdf": (*gateway).dossierPDF,
}

type (
	candidatura struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Role     string `json:"role"`
		Company  string `json:"company"`
		Location string `json:"location"`
		Status   string `json:"status"`
	}
	candidaturaLista struct {
		candidatura
		Updated string `json:"updated"`
	}
	ofertaDossier struct {
		ID        string   `json:"id"`
		Title     string   `json:"title"`
		Company   string   `json:"company"`
		Score     *int     `json:"score"` // de 1 a 10; null, no se puede juzgar
		Verdict   string   `json:"verdict"`
		Warnings  []string `json:"warnings"`
		Stage     string   `json:"stage"`
		Closed    bool     `json:"closed"`
		Deadline  string   `json:"deadline,omitempty"`
		ApplyURL  string   `json:"apply_url"`
		Questions int      `json:"questions"`
	}
	inicioDossier struct {
		Applications []candidaturaLista `json:"applications"`
		More         bool               `json:"more"`
		Offers       []ofertaDossier    `json:"offers"`                  // null: este Dossier aún no las da
		OffersFailed bool               `json:"offers_failed,omitempty"` // las da, pero esta vez ha fallado
	}
	requisitoDossier struct {
		Text   string `json:"text"`
		Result string `json:"result"` // covered, partial, gap
		Must   bool   `json:"must"`
		Note   string `json:"note,omitempty"`
	}
	fichaDossier struct {
		candidatura
		Mode         string             `json:"mode"`
		Salary       string             `json:"salary"`
		PostingURL   string             `json:"posting_url"`
		Posting      string             `json:"posting"`
		Requirements []requisitoDossier `json:"requirements"`
		Documents    []string           `json:"documents"` // los PDF que hay
	}
	estadoDossier struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
)

// Los estados de una candidatura. Dossier los da por su nombre («No response») y los pide en
// mayúsculas (NO_RESPONSE).
var estadosDossier = []string{"draft", "sent", "screening", "interview", "offer", "accepted", "rejected", "declined", "no_response"}

func estadoDe(nombre string) string { return strings.ReplaceAll(strings.ToLower(nombre), " ", "_") }

var (
	reIDDossier = regexpAlUsar(`^[A-Za-z0-9]{1,64}$`)

	errDossierNoEsta  = errors.New("ya no está")
	errDossierSinTool = errors.New("esta versión no tiene la herramienta")
	errDossierPedido  = errors.New("mal pedido") // ya se ha contestado
)

// apiDossier atiende una operación; api ya ha mirado quién es, y que tenga Dossier. Solo entra la
// app, como en el chat: Dossier no distingue personas, así que aquí un token de servicio, que en
// las demás no es nadie, lo leería todo.
func (g *gateway) apiDossier(w http.ResponseWriter, r *http.Request, op string) {
	f := opsDossier[op]
	if f == nil {
		g.fallaAPI(w, r, http.StatusNotFound, "")
		return
	}
	if q, _ := quienDe(r); q.Via != "app" {
		g.fallaAPI(w, r, http.StatusForbidden, "")
		return
	}
	select {
	case huecosDossier <- struct{}{}:
		defer func() { <-huecosDossier }()
	default:
		g.fallaAPI(w, r, http.StatusServiceUnavailable, "")
		return
	}
	switch err := f(g, w, r); {
	case err == nil, errors.Is(err, errDossierPedido):
	case errors.Is(err, errDossierNoEsta):
		g.fallaAPI(w, r, http.StatusNotFound, "")
	default:
		g.apuntaDossier(r, op, err)
		g.fallaAPI(w, r, http.StatusServiceUnavailable, "")
	}
}

// apuntaDossier deja el fallo en el registro. La dirección, no: lleva el id. Y lo que diga Dossier
// tampoco sale de aquí: si falla algo por dentro, su MCP contesta con el error de la base, y
// net/http cita lo que no entiende.
func (g *gateway) apuntaDossier(r *http.Request, op string, err error) {
	if de := (*url.Error)(nil); errors.As(err, &de) {
		red := (*net.OpError)(nil)
		switch {
		case errors.As(err, &red):
			err = red
		case de.Timeout():
			err = context.DeadlineExceeded
		default:
			err = errors.New("corta, o no contesta en HTTP")
		}
	}
	if !errors.Is(context.Cause(r.Context()), context.Canceled) { // si se ha ido quien preguntaba, Dossier no tiene la culpa
		g.log.Error("dossier", "op", op, "err", err)
	}
}

func (g *gateway) dossierInicio(w http.ResponseWriter, r *http.Request) error {
	if !g.pideHub(w, r, &struct{}{}) {
		return errDossierPedido
	}
	var lista []candidaturaLista
	if err := g.herramienta(r, "list_applications", map[string]any{"limit": maxListaDossier}, &lista); err != nil {
		return err
	}
	out := inicioDossier{Applications: make([]candidaturaLista, 0, len(lista)), More: len(lista) >= maxListaDossier}
	for _, c := range lista {
		c.Status = estadoDe(c.Status)
		out.Applications = append(out.Applications, c)
	}
	var cola struct {
		Items []struct {
			ApplicationID string   `json:"application_id"`
			Role          string   `json:"role"`
			Company       string   `json:"company"`
			Odds          *int     `json:"odds"`
			Verdict       string   `json:"verdict"`
			Warnings      []string `json:"warnings"`
			Stage         string   `json:"stage"`
			Closed        bool     `json:"closed"`
			Deadline      string   `json:"deadline"`
			OpenURL       string   `json:"open_url"`
			Questions     int      `json:"questions"`
		} `json:"items"`
	}
	ctx, cancel := context.WithTimeout(r.Context(), esperaCola)
	defer cancel()
	switch err := g.herramienta(r.WithContext(ctx), "dossier_queue_list", map[string]any{}, &cola); {
	case err == nil:
		out.Offers = make([]ofertaDossier, 0, len(cola.Items))
		for _, o := range cola.Items {
			out.Offers = append(out.Offers, ofertaDossier{ID: o.ApplicationID, Title: o.Role, Company: o.Company, Score: o.Odds, Verdict: o.Verdict,
				Warnings: append([]string{}, o.Warnings...), Stage: o.Stage, Closed: o.Closed, Deadline: o.Deadline, ApplyURL: soloWeb(o.OpenURL), Questions: o.Questions})
		}
	case !errors.Is(err, errDossierSinTool):
		// Las candidaturas ya están: no se pierden porque falle lo demás.
		out.OffersFailed = true
		g.apuntaDossier(r, "home.get, por validar", err)
	}
	daDossier(w, r, out)
	return nil
}

// leeCandidatura es get_application, con lo que usa el móvil.
func (g *gateway) leeCandidatura(r *http.Request, id string) (fichaDossier, error) {
	var a struct {
		candidatura
		Mode       string `json:"mode"`
		Salary     string `json:"salary"`
		PostingURL string `json:"posting_url"`
		Posting    string `json:"posting"`
		Match      struct {
			Items []struct {
				Requirement string `json:"requirement"`
				Result      string `json:"result"`
				MustHave    bool   `json:"mustHave"`
				Note        string `json:"note"`
			} `json:"items"`
		} `json:"match"`
		Resume string `json:"resume"`
		Letter string `json:"cover_letter"`
	}
	if err := g.herramienta(r, "get_application", map[string]any{"id": id}, &a); err != nil {
		return fichaDossier{}, err
	}
	if a.ID != id { // si no, saldría vacía, y al marcarla parecería que la han cambiado
		return fichaDossier{}, errors.New("get_application: contesta otra cosa")
	}
	f := fichaDossier{candidatura: a.candidatura, Mode: a.Mode, Salary: a.Salary, PostingURL: soloWeb(a.PostingURL), Posting: a.Posting,
		Requirements: []requisitoDossier{}, Documents: []string{}}
	f.Status = estadoDe(f.Status)
	for _, m := range a.Match.Items {
		f.Requirements = append(f.Requirements, requisitoDossier{m.Requirement, m.Result, m.MustHave, m.Note})
	}
	if a.Resume != "" {
		f.Documents = append(f.Documents, "resume")
	}
	if a.Letter != "" {
		f.Documents = append(f.Documents, "letter")
	}
	return f, nil
}

func (g *gateway) dossierFicha(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		ID string `json:"id"`
	}
	if !g.pideHub(w, r, &in) {
		return errDossierPedido
	}
	if !reIDDossier().MatchString(in.ID) {
		return errDossierNoEsta
	}
	f, err := g.leeCandidatura(r, in.ID)
	if err != nil {
		return err
	}
	daDossier(w, r, map[string]fichaDossier{"application": f})
	return nil
}

// dossierMarca cambia el estado. Puede salir del móvil horas después: por eso dice en cuál la
// vio, y si entretanto la han cambiado en otro sitio, no se toca.
func (g *gateway) dossierMarca(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		ID     string `json:"id"`
		From   string `json:"from"`
		Status string `json:"status"`
	}
	if !g.pideHub(w, r, &in) {
		return errDossierPedido
	}
	if !slices.Contains(estadosDossier, in.From) || !slices.Contains(estadosDossier, in.Status) {
		g.fallaAPI(w, r, http.StatusBadRequest, "Ese estado no existe.")
		return errDossierPedido
	}
	err := errDossierNoEsta
	var f fichaDossier
	if reIDDossier().MatchString(in.ID) {
		f, err = g.leeCandidatura(r, in.ID)
	}
	if err == nil && f.Status != in.Status {
		if f.Status != in.From {
			g.fallaCon(w, r, http.StatusConflict, "conflict", "Ha cambiado en otro sitio. Míralo antes de cambiarlo.")
			return errDossierPedido
		}
		err = g.herramienta(r, "set_application_status", map[string]any{"id": in.ID, "status": strings.ToUpper(in.Status)}, &struct{}{})
	}
	var out struct {
		Application *estadoDossier `json:"application"` // null: ya no está, y no queda nada que marcar
	}
	switch {
	case err == nil:
		out.Application = &estadoDossier{in.ID, in.Status}
	case !errors.Is(err, errDossierNoEsta):
		return err
	}
	daDossier(w, r, out)
	return nil
}

// dossierPDF da el currículum o la carta de una candidatura.
func (g *gateway) dossierPDF(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		ID  string `json:"id"`
		Doc string `json:"doc"`
	}
	if !g.pideHub(w, r, &in) {
		return errDossierPedido
	}
	if in.Doc != "resume" && in.Doc != "letter" { // «base» es el perfil
		g.fallaAPI(w, r, http.StatusBadRequest, "El documento es resume o letter.")
		return errDossierPedido
	}
	if !reIDDossier().MatchString(in.ID) {
		return errDossierNoEsta
	}
	ctx, cancel := context.WithTimeout(r.Context(), esperaPDF)
	defer cancel()
	ruta := rutaPDFsDossier + "?" + url.Values{"doc": {in.Doc}, "application": {in.ID}}.Encode()
	resp, b, err := g.aDossier(ctx, r, http.MethodGet, ruta, nil, nil, maxPDF)
	if err == nil && resp.StatusCode == http.StatusUnauthorized && len(resp.Cookies()) > 0 {
		// Fuera de su MCP pide una sesión suya: a la primera petición la abre, porque viene de
		// la pasarela, pero en sus rutas de API no vale hasta la siguiente.
		resp, b, err = g.aDossier(ctx, r, http.MethodGet, ruta, nil, resp.Cookies(), maxPDF)
	}
	switch {
	case err != nil:
		return err
	case resp.StatusCode == http.StatusNotFound:
		return errDossierNoEsta
	case resp.StatusCode != http.StatusOK || !bytes.HasPrefix(b, []byte("%PDF-")):
		return fmt.Errorf("el PDF: %d", resp.StatusCode)
	}
	h := w.Header()
	cabecerasAPI(h, pedidoDe(r))
	h.Set("Content-Type", "application/pdf")
	if cd := resp.Header.Get("Content-Disposition"); cd != "" { // con el nombre que lleva el fichero
		h.Set("Content-Disposition", cd)
	}
	h.Set("Content-Length", fmt.Sprint(len(b)))
	w.Write(b)
	return nil
}

func daDossier(w http.ResponseWriter, r *http.Request, v any) {
	comprimir(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { daHub(w, r, v) })).ServeHTTP(w, r)
}

// soloWeb deja pasar lo que se puede abrir en un navegador: la dirección viene de la oferta.
func soloWeb(s string) string {
	if u, err := url.Parse(s); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	return s
}

// herramienta llama a una de su MCP y lee en out el JSON que contesta. El servidor no guarda
// sesiones: vale una petición suelta, sin presentarse antes.
func (g *gateway) herramienta(r *http.Request, nombre string, args map[string]any, out any) error {
	ctx, cancel := context.WithTimeout(r.Context(), esperaDossier)
	defer cancel()
	cuerpo, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": nombre, "arguments": args}})
	resp, b, err := g.aDossier(ctx, r, http.MethodPost, rutaMCPDossier, cuerpo, nil, maxDossier)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK { // un 404: tiene el conector apagado en sus ajustes
		return fmt.Errorf("%s: %d", nombre, resp.StatusCode)
	}
	if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt == "text/event-stream" {
		b = ultimoEvento(b)
	}
	var m struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	switch err := json.Unmarshal(b, &m); {
	case err != nil:
		return fmt.Errorf("%s: no contesta JSON", nombre)
	case m.Error != nil && m.Error.Code == -32602 && strings.HasSuffix(m.Error.Message, " not found"):
		return errDossierSinTool
	case m.Error != nil:
		return fmt.Errorf("%s: error %d", nombre, m.Error.Code)
	case len(m.Result.Content) != 1:
		return fmt.Errorf("%s: %d contenidos", nombre, len(m.Result.Content))
	}
	texto := m.Result.Content[0].Text
	switch {
	case m.Result.IsError && texto == "That application no longer exists.": // solo eso: con lo demás, el móvil borraría lo suyo
		return errDossierNoEsta
	case m.Result.IsError:
		return fmt.Errorf("%s: ha fallado", nombre)
	case json.Unmarshal([]byte(texto), out) != nil:
		return fmt.Errorf("%s: contesta otra cosa", nombre)
	}
	return nil
}

// ultimoEvento saca el mensaje de una respuesta por eventos: cada uno va en una línea.
func ultimoEvento(b []byte) (dato []byte) {
	for linea := range bytes.Lines(b) {
		if d, ok := bytes.CutPrefix(linea, []byte("data:")); ok {
			dato = d
		}
	}
	return dato
}

// aDossier le hace una petición en nombre de quien pide, y lee entera la respuesta.
func (g *gateway) aDossier(ctx context.Context, r *http.Request, method, ruta string, cuerpo []byte, cookies []*http.Cookie, limite int64) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("http://127.0.0.1:%d%s", g.apps[appDossier].Port, ruta), bytes.NewReader(cuerpo))
	if err != nil {
		return nil, nil, err
	}
	if cuerpo != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream") // sin los dos, un 406
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	q, _ := quienDe(r)
	g.firmar(req.Header, appDossier, q)
	// Sin seguir redirecciones: llevan a su página de entrada.
	c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limite+1))
	if err == nil && int64(len(b)) > limite {
		err = errors.New("contesta demasiado")
	}
	return resp, b, err
}
