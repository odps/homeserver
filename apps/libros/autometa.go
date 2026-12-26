package libros

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"homeserver/platform/app"
)

// Datos de los libros desde internet (portada, autores, sinopsis, año…): se
// buscan en Open Library y Google Books por ISBN o, si no hay, por título y
// autor. Por título solo vale un resultado que coincide de forma clara: mejor
// nada que los datos de otro libro.
//
//   - Solo se hace por su cuenta con los libros compartidos. Buscar uno es
//     contarle a terceros qué se lee: de los privados no sale nada hasta que
//     alguien pulsa «Buscar datos en internet» en ese libro o marca esa opción
//     al subirlo.
//   - Cada libro compartido que se añade se mejora solo: lo que falta se
//     rellena y lo que se encuentra mejor sustituye a lo que traía (sinopsis
//     más larga, nombres de autor completos, portada con más resolución,
//     título si venía del nombre del fichero). Ver mergeMeta.
//   - Los que ya había se revisan poco a poco; si alguien los editó a mano,
//     solo se rellena lo que falta.
//   - En «Editar datos» se puede buscar a mano y elegir entre varios resultados.

type metaCandidate struct {
	isbnInfo
	Source string `json:"source"`        // openlibrary o google
	Ref    string `json:"ref,omitempty"` // para pedir su portada al servidor
}

type coverRef struct {
	url string
	at  time.Time
}

// rememberCover guarda la URL de una portada encontrada y devuelve una
// referencia: el navegador pide la portada por referencia, nunca por URL.
func (c *catalog) rememberCover(u string) string {
	sum := sha256.Sum256([]byte(u))
	ref := hex.EncodeToString(sum[:8])
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.coverRefs == nil || len(c.coverRefs) > 500 {
		c.coverRefs = map[string]coverRef{}
	}
	c.coverRefs[ref] = coverRef{url: u, at: time.Now()}
	return ref
}

func (c *catalog) coverByRef(ref string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.coverRefs[ref]
	return e.url, ok && time.Since(e.at) < time.Hour
}

// lang2 pasa los códigos de idioma de Open Library (spa, eng…) a los de dos
// letras que usan los EPUB y Google Books.
func lang2(code string) string {
	for two, three := range languages {
		if three == code || (code == "fre" && two == "fr") || (code == "fra" && two == "fr") || (code == "ger" && two == "de") || (code == "deu" && two == "de") {
			return two
		}
	}
	return ""
}

// mainTitle quita el subtítulo para buscar: con «What every BODY is saying :
// an ex-FBI agent's guide…» los buscadores no encuentran nada; con «What
// every BODY is saying», sí. Si lo que queda es muy corto, se deja entero.
func mainTitle(t string) string {
	if i := strings.IndexAny(t, ":;([—"); i > 0 {
		if main := strings.TrimSpace(t[:i]); len(strings.Fields(main)) >= 2 {
			return main
		}
	}
	return t
}

// searchAuthor deja el autor como lo esperan los buscadores: sin fechas y
// en orden natural («Navarro, Joe, 1953-» → «Joe Navarro»).
func searchAuthor(a string) string {
	a = strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return -1
		}
		return r
	}, a)
	parts := strings.Split(a, ",")
	var keep []string
	for _, p := range parts {
		if p = strings.Trim(strings.TrimSpace(p), "-–. "); p != "" {
			keep = append(keep, p)
		}
	}
	switch {
	case len(keep) == 0:
		return ""
	case len(keep) >= 2 && unicode.IsUpper([]rune(keep[1])[0]): // «Apellido, Nombre»
		return clean(keep[1]+" "+keep[0], 120)
	default: // «Sunzi, active 6th century B.C.»: lo de detrás no es un nombre
		return clean(keep[0], 120)
	}
}

// blankCover: una portada casi de un solo color (las páginas que el navegador
// no supo dibujar salen en blanco). Se trata como si no hubiera portada. La que
// no se puede leer (o es demasiado grande para intentarlo) no cuenta como tal; por eso no
// se deja a medias si quien pregunta se va.
func blankCover(ctx context.Context, data []byte) bool {
	blank := false
	withImage(context.WithoutCancel(ctx), data, func(img image.Image) { blank = isBlank(img) })
	return blank
}

func isBlank(img image.Image) bool {
	b := img.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 {
		return true
	}
	var lo, hi [3]uint32
	lo = [3]uint32{1 << 16, 1 << 16, 1 << 16}
	for y := 0; y < 30; y++ {
		for x := 0; x < 20; x++ {
			r, g, bl, _ := img.At(b.Min.X+x*b.Dx()/20, b.Min.Y+y*b.Dy()/30).RGBA()
			for i, v := range []uint32{r, g, bl} {
				lo[i], hi[i] = min(lo[i], v), max(hi[i], v)
			}
		}
	}
	for i := range lo {
		if hi[i]-lo[i] > 16*257 { // más de 16 niveles de diferencia en algún canal
			return false
		}
	}
	return true
}

// markBlankCovers vuelve a poner en la cola los libros con la portada en
// blanco, para buscarles una.
func (a *api) markBlankCovers(ctx context.Context) {
	ids, err := a.store.coveredBooks(ctx)
	if err != nil {
		return
	}
	for id, sha := range ids {
		if data, err := os.ReadFile(a.files.coverPath(Book{SHA256: sha})); err == nil && blankCover(ctx, data) {
			a.store.resetMetaChecked(ctx, id)
		}
	}
}

// searchMeta busca por título (y autor, si hay) en las dos fuentes a la vez.
func (c *catalog) searchMeta(ctx context.Context, title, author string) ([]metaCandidate, error) {
	title, author = mainTitle(clean(title, 200)), searchAuthor(author)
	if title == "" {
		return nil, bad("falta el título")
	}
	var ol struct {
		Docs []struct {
			Title     string   `json:"title"`
			Subtitle  string   `json:"subtitle"`
			Authors   []string `json:"author_name"`
			Year      int      `json:"first_publish_year"`
			ISBN      []string `json:"isbn"`
			CoverID   int      `json:"cover_i"`
			Subjects  []string `json:"subject"`
			Languages []string `json:"language"`
			Publisher []string `json:"publisher"`
		} `json:"docs"`
	}
	var gb googleVolumes
	var olErr, gbErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		olErr = errUpstream
		app.Safe(c.log, "buscar en Open Library", func() {
			q := url.Values{"title": {title}, "limit": {"5"}, "fields": {"title,subtitle,author_name,first_publish_year,isbn,cover_i,subject,language,publisher"}}
			if author != "" {
				q.Set("author", author)
			}
			olErr = c.getJSON(ctx, c.urls.OpenLibrary+"/search.json?"+q.Encode(), &ol)
		})
	}()
	go func() {
		defer wg.Done()
		gbErr = errUpstream
		app.Safe(c.log, "buscar en Google Books", func() {
			q := `intitle:"` + strings.ReplaceAll(title, `"`, "") + `"`
			if author != "" {
				q += ` inauthor:"` + strings.ReplaceAll(author, `"`, "") + `"`
			}
			gbErr = c.getJSON(ctx, c.urls.GoogleBooks+"/books/v1/volumes?"+url.Values{"q": {q}, "maxResults": {"5"}}.Encode(), &gb)
		})
	}()
	wg.Wait()
	if olErr != nil && gbErr != nil {
		return nil, olErr
	}
	var out []metaCandidate
	for _, d := range ol.Docs {
		m := metaCandidate{Source: "openlibrary", isbnInfo: isbnInfo{Title: d.Title, Authors: d.Authors}}
		if d.Subtitle != "" {
			m.Title += ": " + d.Subtitle
		}
		if d.Year > 0 {
			m.Published = fmt.Sprint(d.Year)
		}
		for _, s := range d.ISBN {
			if isbn, ok := normalizeISBN(s); ok && len(s) == 13 {
				m.ISBN = isbn
				break
			}
		}
		if len(d.Publisher) > 0 {
			m.Publisher = d.Publisher[0]
		}
		if len(d.Languages) > 0 {
			m.Language = lang2(d.Languages[0])
		}
		for _, s := range d.Subjects {
			if len(m.Genres) < 5 {
				m.Genres = append(m.Genres, s)
			}
		}
		if d.CoverID > 0 {
			m.coverURL = fmt.Sprintf("%s/b/id/%d-L.jpg", c.urls.Covers, d.CoverID)
		}
		out = append(out, m)
	}
	for _, it := range gb.Items {
		v := it.VolumeInfo
		m := metaCandidate{Source: "google", isbnInfo: isbnInfo{Title: v.Title, Authors: v.Authors, Publisher: v.Publisher,
			Published: yearOf(v.PublishedDate), Genres: v.Categories, Language: v.Language, Description: stripTags(v.Description)}}
		if v.Subtitle != "" {
			m.Title += ": " + v.Subtitle
		}
		for _, id := range v.IndustryIdentifiers {
			if isbn, ok := normalizeISBN(id.Identifier); ok && id.Type == "ISBN_13" {
				m.ISBN = isbn
			}
		}
		if v.ImageLinks.Thumbnail != "" {
			m.coverURL = strings.Replace(v.ImageLinks.Thumbnail, "http://", "https://", 1)
		}
		out = append(out, m)
	}
	for i := range out {
		if out[i].Authors == nil {
			out[i].Authors = []string{}
		}
		if out[i].coverURL != "" {
			out[i].HasCover = true
			out[i].Ref = c.rememberCover(out[i].coverURL)
		}
	}
	return out, nil
}

// Palabras que no cuentan al comparar títulos.
var titleStopwords = map[string]bool{"el": true, "la": true, "los": true, "las": true, "un": true, "una": true, "de": true, "del": true,
	"y": true, "the": true, "a": true, "an": true, "of": true, "and": true, "le": true, "les": true, "il": true, "lo": true}

func titleWords(t string) map[string]bool {
	if i := strings.IndexAny(t, ":(["); i > 0 {
		t = t[:i] // sin subtítulo
	}
	out := map[string]bool{}
	for _, w := range searchWords(t) {
		if !titleStopwords[w] {
			out[w] = true
		}
	}
	return out
}

func subsetOf(a, b map[string]bool) bool {
	for w := range a {
		if !b[w] {
			return false
		}
	}
	return true
}

// confident dice si un resultado es claramente el mismo libro: el título
// coincide (uno contiene al otro, sin subtítulos) y, si el libro tiene
// autores, comparten algún apellido. Sin autores, el título debe ser igual y
// de al menos tres palabras.
func confident(title string, authors []string, c isbnInfo) bool {
	bt, ct := titleWords(title), titleWords(c.Title)
	if len(bt) == 0 || len(ct) == 0 || !(subsetOf(bt, ct) || subsetOf(ct, bt)) {
		return false
	}
	if len(authors) == 0 {
		// Sin autor, un título corto es demasiado ambiguo («Competitive
		// Programming» lo tienen varios libros): hace falta uno largo e igual.
		return len(bt) >= 3 && subsetOf(bt, ct) && subsetOf(ct, bt)
	}
	mine := map[string]bool{}
	for _, w := range searchWords(strings.Join(authors, " ")) {
		if len([]rune(w)) >= 3 {
			mine[w] = true
		}
	}
	for _, w := range searchWords(strings.Join(c.Authors, " ")) {
		if mine[w] {
			return true
		}
	}
	return false
}

// metaGap es lo que tiene un libro de lo que se puede mejorar.
type metaGap struct {
	ID          int64
	SHA256      string
	FileName    string
	AddedAt     time.Time
	UpdatedAt   time.Time
	Title       string
	Authors     []string
	Genres      []string
	ISBN        *string
	HasCover    bool
	Description *string
	Published   *string
	Publisher   *string
	Language    *string
	Visibility  string
}

// edited: alguien cambió los datos a mano después de añadirlo (la portada o
// los datos actualizan updated_at; la lectura no).
func (g metaGap) edited() bool { return g.UpdatedAt.Sub(g.AddedAt) > time.Minute }

// fromFileName: el título salió del nombre del fichero, no del libro.
func (g metaGap) fromFileName() bool {
	base := strings.TrimSuffix(g.FileName, filepath.Ext(g.FileName))
	return g.Title == "Sin título" || strings.EqualFold(clean(base, 500), g.Title)
}

// metaUpdate son los datos que quedan tras mezclar los del libro con los
// encontrados.
type metaUpdate struct {
	Title       string
	Authors     []string
	Genres      []string
	ISBN        *string
	Description *string
	Published   *string
	Publisher   *string
	Language    *string
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// mergeMeta decide campo a campo. Con upgrade=false (libro editado a mano)
// solo se rellena lo vacío.
func mergeMeta(g metaGap, f isbnInfo, upgrade bool) metaUpdate {
	u := metaUpdate{Title: g.Title, Authors: g.Authors, Genres: g.Genres, ISBN: g.ISBN, Description: g.Description,
		Published: g.Published, Publisher: g.Publisher, Language: g.Language}
	found := metaUpdate{Title: clean(f.Title, 500), Authors: cleanList(f.Authors, 20, 200), Genres: cleanList(f.Genres, 30, 100),
		Description: optional(f.Description, 20000), Published: optional(f.Published, 40), Publisher: optional(f.Publisher, 300),
		Language: optional(f.Language, 35)}
	if v, ok := normalizeISBN(f.ISBN); ok {
		found.ISBN = &v
	}
	fill := func(cur **string, v *string) {
		if *cur == nil && v != nil {
			*cur = v
		}
	}
	fill(&u.ISBN, found.ISBN)
	fill(&u.Publisher, found.Publisher)
	fill(&u.Language, found.Language)
	fill(&u.Description, found.Description)
	fill(&u.Published, found.Published)
	if len(u.Authors) == 0 {
		u.Authors = found.Authors
	}
	if len(u.Genres) == 0 {
		u.Genres = found.Genres
	}
	if !upgrade {
		return u
	}
	if found.Title != "" && g.fromFileName() {
		u.Title = found.Title
	}
	// Sinopsis: la más completa, si está en el mismo idioma.
	sameLang := g.Language == nil || found.Language == nil || strings.EqualFold(lang2or(*g.Language), lang2or(*found.Language))
	if sameLang && found.Description != nil && len([]rune(*found.Description)) > len([]rune(deref(u.Description)))*6/5 {
		u.Description = found.Description
	}
	// Año: si lo que hay no es un año (una fecha completa, «s. f.»…).
	if found.Published != nil && yearOf(deref(u.Published)) != deref(u.Published) {
		if y := yearOf(deref(u.Published)); y != "" && y == *found.Published || y == "" {
			u.Published = found.Published
		}
	}
	// Autores: los nombres completos si son los mismos autores («Cervantes»
	// → «Miguel de Cervantes Saavedra»).
	if len(found.Authors) > 0 && len(found.Authors) >= len(u.Authors) {
		mine, theirs := map[string]bool{}, map[string]bool{}
		for _, w := range searchWords(strings.Join(u.Authors, " ")) {
			if strings.Trim(w, "0123456789") != "" { // fechas como «1953-»
				mine[w] = true
			}
		}
		for _, w := range searchWords(strings.Join(found.Authors, " ")) {
			theirs[w] = true
		}
		if subsetOf(mine, theirs) && len(theirs) > len(mine) {
			u.Authors = found.Authors
		}
	}
	// Géneros: si apenas hay.
	if len(u.Genres) < 2 && len(found.Genres) > len(u.Genres) {
		u.Genres = found.Genres
	}
	return u
}

// lang2or deja «es-ES», «spa» o «es» en «es».
func lang2or(code string) string {
	code = strings.ToLower(code)
	if l := lang2(code); l != "" {
		return l
	}
	if i := strings.IndexAny(code, "-_"); i > 0 {
		return code[:i]
	}
	return code
}

// coverPixels mide una portada (0 si no se puede medir o es demasiado grande).
func coverPixels(data []byte) int {
	cfg, err := measure(data)
	if err != nil {
		return 0
	}
	return cfg.Width * cfg.Height
}

// findMeta busca los datos del libro: por ISBN si lo tiene; si no, el primer
// resultado por título y autor que coincida claramente. ok=false: no hay.
func (a *api) findMeta(ctx context.Context, g metaGap) (isbnInfo, bool, error) {
	if g.ISBN != nil {
		info, err := a.catalog.lookupISBN(ctx, *g.ISBN)
		if errors.Is(err, errNotFound) {
			return info, false, nil
		}
		return info, err == nil, err
	}
	author := ""
	if len(g.Authors) > 0 {
		author = g.Authors[0]
	}
	cands, err := a.catalog.searchMeta(ctx, g.Title, author)
	if err != nil {
		return isbnInfo{}, false, err
	}
	// La primera coincidencia clara; lo que le falte se completa con otras
	// del mismo libro (Open Library no trae sinopsis, Google Books sí).
	var best isbnInfo
	found := false
	for _, c := range cands {
		if !confident(g.Title, g.Authors, c.isbnInfo) {
			continue
		}
		if !found {
			best, found = c.isbnInfo, true
			continue
		}
		if best.ISBN == "" {
			best.ISBN = c.ISBN
		}
		if best.Description == "" {
			best.Description = c.Description
		}
		if best.Published == "" {
			best.Published = c.Published
		}
		if best.Publisher == "" {
			best.Publisher = c.Publisher
		}
		if best.Language == "" {
			best.Language = c.Language
		}
		if best.coverURL == "" {
			best.coverURL = c.coverURL
		}
	}
	return best, found, nil
}

// autofill mejora los datos de un libro. Un fallo de red no lo marca como
// revisado: se reintentará en la siguiente vuelta. Con un libro privado no
// hace nada: se queda sin revisar por si algún día se comparte.
func (a *api) autofill(ctx context.Context, g metaGap) error {
	if g.Visibility != "compartido" {
		return nil
	}
	_, err := a.lookUp(ctx, g)
	return err
}

// lookUp busca los datos del libro en internet y lo mejora con ellos. Quien
// llama ya sabe que se puede: el libro es compartido o su dueño lo ha pedido.
// found: hay un resultado que es claramente ese libro.
func (a *api) lookUp(ctx context.Context, g metaGap) (found bool, err error) {
	info, ok, err := a.findMeta(ctx, g)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, a.store.markMetaChecked(ctx, g.ID)
	}
	upgrade := !g.edited()
	saved, err := a.store.saveMeta(ctx, g, mergeMeta(g, info, upgrade))
	if err != nil || !saved {
		return true, err // !saved: alguien lo editó mientras se buscaba; manda lo suyo
	}
	if g.HasCover {
		if cur, err := os.ReadFile(a.files.coverPath(Book{SHA256: g.SHA256})); err == nil && blankCover(ctx, cur) {
			g.HasCover = false // en blanco: como si no tuviera
		}
	}
	if info.coverURL != "" && (!g.HasCover || upgrade) {
		// Las «sin portada» de las fuentes son imágenes diminutas.
		if data, _, err := a.catalog.fetchImage(ctx, info.coverURL); err == nil && len(data) > 1000 {
			b := Book{SHA256: g.SHA256}
			replace := !g.HasCover
			if !replace {
				cur, _ := os.ReadFile(a.files.coverPath(b))
				now, found := coverPixels(cur), coverPixels(data)
				replace = now > 0 && found > now*3/2 // bastante más resolución
			}
			if replace && a.files.saveCover(b, bytes.NewReader(data)) == nil {
				a.store.coverChanged(ctx, g.SHA256)
			}
		}
	}
	a.log.Info("datos del libro mejorados", "id", g.ID, "solo_huecos", !upgrade)
	return true, nil
}

// metaJob es un libro que completar. asked: lo ha pedido la persona al subirlo,
// y entonces se busca aunque sea privado.
type metaJob struct {
	id    int64
	asked bool
}

// queueMeta pide completar un libro recién añadido (sin esperar). Lo pendiente no
// sobrevive a un reinicio: los compartidos los recoge la vuelta periódica y en
// los privados queda el botón de su ficha.
func (a *api) queueMeta(job metaJob) {
	if a.metaQueue == nil {
		return
	}
	select {
	case a.metaQueue <- job:
	default: // cola llena: ya lo recogerá la vuelta periódica
	}
}

// metaWorker atiende los libros recién añadidos y, cada media hora, unos
// cuantos de los que ya había, despacio para no abusar de las fuentes.
func (a *api) metaWorker(ctx context.Context) {
	tick := time.NewTimer(time.Minute)
	defer tick.Stop()
	checkedBlank := false // las portadas en blanco se buscan una vez al arrancar
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-a.metaQueue:
			a.fillOne(ctx, job)
		case <-tick.C:
			if !checkedBlank {
				a.markBlankCovers(ctx)
				checkedBlank = true
			}
			a.fillRound(ctx, 3*time.Second)
			tick.Reset(30 * time.Minute)
		}
	}
}

// fillOne lee el libro justo antes de buscarlo: entre que se apunta y le toca
// pueden haberlo hecho privado.
func (a *api) fillOne(ctx context.Context, job metaJob) {
	g, err := a.store.metaGap(ctx, job.id)
	if err != nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if job.asked {
		_, err = a.lookUp(cctx, g)
	} else {
		err = a.autofill(cctx, g)
	}
	if err != nil {
		a.log.Warn("completar datos", "id", job.id, "err", reason(err))
	}
}

// fillRound mejora unos cuantos libros sin revisar, con una pausa entre ellos.
func (a *api) fillRound(ctx context.Context, pause time.Duration) {
	gaps, err := a.store.needingMeta(ctx, 20)
	if err != nil {
		a.log.Warn("libros sin datos", "err", reason(err))
	}
	for _, g := range gaps {
		a.fillOne(ctx, metaJob{id: g.ID})
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// fillNow es el botón «Buscar datos en internet» de la ficha: completa el libro
// en el momento, también si es privado (lo pide quien lo puede cambiar). Con
// found=false no hay un resultado claro, y la web enseña los que haya para elegir.
func (a *api) fillNow(w http.ResponseWriter, r *http.Request, who app.Identity) {
	b, err := a.load(r, who)
	if err != nil {
		a.fail(w, err)
		return
	}
	if !b.CanEdit {
		a.fail(w, errForbidden)
		return
	}
	g, err := a.store.metaGap(r.Context(), b.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	found, err := a.lookUp(ctx, g)
	if err != nil {
		a.catalogFail(w, err)
		return
	}
	if b, err = a.store.get(r.Context(), who, b.ID); err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"found": found, "book": b})
}

// metaSearch es la búsqueda manual de «Editar datos».
func (a *api) metaSearch(w http.ResponseWriter, r *http.Request, _ app.Identity) {
	q := r.URL.Query()
	cands, err := a.catalog.searchMeta(r.Context(), q.Get("title"), q.Get("author"))
	if err != nil {
		a.catalogFail(w, err)
		return
	}
	if cands == nil {
		cands = []metaCandidate{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": cands})
}

// metaCover enseña la portada de un resultado (a través del servidor: la CSP
// de la app no carga imágenes de fuera).
func (a *api) metaCover(w http.ResponseWriter, r *http.Request, _ app.Identity) {
	u, ok := a.catalog.coverByRef(r.URL.Query().Get("ref"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, ct, err := a.catalog.fetchImage(r.Context(), u)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Write(data)
}
