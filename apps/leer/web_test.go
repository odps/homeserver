package leer

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"homeserver/platform/app"
	"homeserver/platform/apptest"
	"homeserver/platform/httpx"
	"homeserver/platform/ui"
)

// sampleArticles son artículos de ejemplo (genéricos: el repositorio es
// público) para ver las páginas sin base de datos.
func sampleArticles() []article {
	now := testNow()
	mk := func(id int64, title, site string, min int, ago time.Duration, tags ...string) article {
		return article{ID: id, State: stateOK, Created: now.Add(-ago), meta: meta{URL: "https://" + strings.ToLower(strings.ReplaceAll(site, " ", "")) + ".ejemplo.es/articulo",
			Title: title, Site: site, Minutes: min, Tags: tags,
			Excerpt: "Un extracto de ejemplo que cuenta de qué va el artículo en dos o tres líneas, para decidir si leerlo ahora o más tarde."}}
	}
	list := []article{
		mk(1, "Cómo cultivar tomates en el balcón", "Huerto de Ejemplo", 4, time.Hour, "huerto", "verano"),
		mk(2, "Pan de masa madre en casa: guía larga con un título que ocupa varias líneas en el móvil", "Cocina de Ejemplo", 12, 30*time.Hour, "cocina"),
		mk(3, "Rutas en bicicleta por la sierra", "Rutas de Ejemplo", 25, 9*24*time.Hour),
		{ID: 4, State: stateError, Created: now.Add(-2 * time.Hour), meta: meta{URL: "https://noticias.ejemplo.es/suscriptores/123", Title: "Solo para suscriptores", Err: errNoText.msg}},
		{ID: 5, State: stateQueued, Created: now.Add(-time.Minute), meta: meta{URL: "https://blog.ejemplo.es/entrada"}},
	}
	list[1].Read, list[1].Favorite = true, true
	return append(list, mk(6, "Por qué los faros ya no necesitan farero", "Costa de Ejemplo", 9, 3*24*time.Hour, "mar"),
		mk(7, "La biblioteca que presta herramientas", "Barrio de Ejemplo", 5, 5*24*time.Hour), mk(8, "Historia del ferrocarril de vía estrecha, contada por quienes lo conducían", "Trenes de Ejemplo", 48, 20*24*time.Hour))
}

func sampleBlocks(t *testing.T) []block {
	u, _ := url.Parse("https://huerto.ejemplo.es/articulo/tomates")
	ex, err := extract(&page{URL: u, ContentType: "text/html", Body: []byte(articleHTML("Cómo cultivar tomates en el balcón", "Huerto de Ejemplo", "Ana Ejemplo", "los tomates del balcón", 7))}, testNow())
	if err != nil {
		t.Fatal(err)
	}
	return ex.Blocks
}

// TestWebRender ejecuta cada plantilla con datos de ejemplo (y los casos
// límite) sin base de datos. Para verlas en un navegador (en /leer/ver/<caso>):
//
//	HS_VER=127.0.0.1:8899 go test ./apps/leer -run TestWebRender -timeout 0
func TestWebRender(t *testing.T) {
	c := apptest.NewClock(testNow())
	env := &app.Env{Log: slog.New(slog.DiscardHandler), Mux: http.NewServeMux()}
	w, err := newWeb(env, newService(env, newFetcher(), c.Now))
	if err != nil {
		t.Fatal(err)
	}
	arts := sampleArticles()
	rows := func(list ...article) []row {
		var out []row
		for _, a := range list {
			out = append(out, w.rowOf(a, c.Now()))
		}
		return out
	}
	chips := []tagChip{{Name: "huerto", N: 3}, {Name: "cocina", N: 2}, {Name: "verano", N: 1}}
	cts := counts{Pending: 8, Unread: 7, Favorite: 1, Archive: 7}
	pending := pageData{Page: ui.Page{Tab: listPending}, List: listPending, Heading: "Pendientes", Lead: "7 por leer", Reading: "1 h 44 min", Rows: rows(arts...), Total: 8, Counts: cts, Tags: chips}
	formErr := pending
	formErr.Error, formErr.Field, formErr.FormURL, formErr.FormTags = errBlocked, "url", "https://192.168.1.1/", "casa"
	many := pending
	many.Total = 340
	search := pageData{Page: ui.Page{Tab: listPending}, List: listAll, Heading: "Resultados", Lead: "1 artículo encontrado", Query: "tomates", Searched: true,
		Rows: rows(arts[0]), Total: 1, Counts: cts, Tags: chips}
	byTag := search
	byTag.Query, byTag.Tag = "", "huerto"
	byTag.Tags = []tagChip{{Name: "huerto", N: 3, On: true}, {Name: "cocina", N: 2}}
	noResults := search
	noResults.Rows, noResults.Total, noResults.Lead, noResults.Query = nil, 0, "0 artículos encontrados", "nada"
	fav := pageData{Page: ui.Page{Tab: listFavorite, Title: "Favoritos"}, List: listFavorite, Heading: "Favoritos", Lead: "1 artículo", Rows: rows(arts[1]), Total: 1, Counts: cts}
	archived := arts[0]
	archived.Archived, archived.Read = true, true
	archive := pageData{Page: ui.Page{Tab: listArchive, Title: "Archivados"}, List: listArchive, Heading: "Archivados", Lead: "1 artículo", Rows: rows(archived), Total: 1, Counts: cts}

	blocks := sampleBlocks(t)
	reader := func(a article, b []block, size string, confirm bool, problem error) pageData {
		v := w.artViewOf(a, b)
		tab := listPending
		if a.Archived {
			tab = listArchive
		}
		return pageData{Page: ui.Page{Tab: tab, Title: v.Title, Confirm: confirm, Error: problem, Field: map[bool]string{true: "etiquetas"}[problem != nil]}, Art: v, Size: size, Sizes: sizeOptions(size)}
	}
	full := arts[0]
	full.Author, full.Published = "Ana Ejemplo", "2026-10-20"
	full.Lang = "es-ES"
	big := arts[1]
	big.Archived, big.Truncated, big.Lang = true, true, `en" onclick="x`

	type page struct {
		file, tmpl string
		data       pageData
	}
	cases := []page{
		{"pendientes", "lista.html", pending},
		{"pendientes-error", "lista.html", formErr},
		{"pendientes-muchos", "lista.html", many},
		{"pendientes-vacio", "lista.html", pageData{Page: ui.Page{Tab: listPending}, List: listPending, Heading: "Pendientes", Lead: "0 por leer"}},
		{"pendientes-todo-archivado", "lista.html", pageData{Page: ui.Page{Tab: listPending}, List: listPending, Heading: "Pendientes", Lead: "0 por leer", Counts: counts{Archive: 3}}},
		{"busqueda", "lista.html", search},
		{"busqueda-etiqueta", "lista.html", byTag},
		{"busqueda-vacia", "lista.html", noResults},
		{"favoritos", "lista.html", fav},
		{"favoritos-vacio", "lista.html", pageData{Page: ui.Page{Tab: listFavorite}, List: listFavorite, Heading: "Favoritos", Lead: "0 artículos"}},
		{"archivo", "lista.html", archive},
		{"archivo-vacio", "lista.html", pageData{Page: ui.Page{Tab: listArchive}, List: listArchive, Heading: "Archivados", Lead: "0 artículos"}},
		{"articulo", "articulo.html", reader(full, blocks, "m", false, nil)},
		{"articulo-grande", "articulo.html", reader(big, blocks, "xl", false, nil)},
		{"articulo-error", "articulo.html", reader(arts[3], nil, "m", false, nil)},
		{"articulo-cola", "articulo.html", reader(arts[4], nil, "s", false, nil)},
		{"articulo-borrar", "articulo.html", reader(full, blocks[:2], "l", true, nil)},
		{"articulo-etiquetas-mal", "articulo.html", reader(full, blocks[:2], "m", false, app.Bad("Como mucho 10 etiquetas por artículo."))},
		{"ajustes", "ajustes.html", pageData{Page: ui.Page{Tab: "ajustes", Title: "Ajustes de lectura", Flash: "Ajustes guardados."}, Prefs: defaultPrefs(), Sizes: sizeOptions("m")}},
	}
	wants := map[string][]string{
		"pendientes": {"7 por leer", `action="/leer/guardar"`, `name="url"`, `action="/leer/buscar"`, `name="etiqueta" value="huerto"`,
			`href="/leer/articulo/1"`, ">4<small>min</small>", "Huerto de Ejemplo · hoy · #huerto · #verano", "Cocina de Ejemplo · ayer · leído", "30 oct", `id="a3"`, "No se ha podido leer la página", "Descargando…", "blog.ejemplo.es",
			`class="row read"`, `name="volver" value="pendientes"`, "1 h 44 min de lectura", `href="/leer/?hasta=5"`, `aria-pressed="true"`},
		"pendientes-error":          {`aria-describedby="mal-url" autofocus`, "Esa dirección es de la red local", `value="https://192.168.1.1/"`, `value="casa"`},
		"pendientes-muchos":         {"Se ven los 8 más recientes de 340"},
		"pendientes-vacio":          {"Aún no has guardado nada", `action="/leer/guardar"`},
		"pendientes-todo-archivado": {"Nada pendiente."},
		"busqueda":                  {"Resultados", "«tomates»", "1 artículo encontrado en todo lo guardado", `value="tomates"`, "Quitar la búsqueda"},
		"busqueda-etiqueta":         {"etiqueta «huerto»", `value="huerto" aria-pressed="true"`},
		"busqueda-vacia":            {"No ha salido nada"},
		"favoritos":                 {"Favoritos", "Quitar de favoritos", `name="volver" value="favoritos"`},
		"favoritos-vacio":           {"Sin favoritos"},
		"archivo":                   {"archivado", `name="volver" value="archivo"`},
		"archivo-vacio":             {"Nada archivado."},
		"articulo": {"Cómo cultivar tomates en el balcón", "Huerto de Ejemplo", "Ana Ejemplo", "20 oct 2026", "4 min de lectura", "Marcar leído",
			`href="https://huertodeejemplo.ejemplo.es/articulo" rel="noopener noreferrer nofollow"`, "<h2>Lo básico de los tomates del balcón</h2>",
			"<blockquote>Lo que bien empieza\nbien acaba.</blockquote>", "<pre tabindex=\"0\">paso 1:  regar", "&lt;script&gt;alert(&#34;escapado&#34;)&lt;/script&gt;",
			"Terminado: archivar", `action="/leer/articulo/1/etiquetas"`, `value="huerto, verano"`, `action="/leer/tamano"`, `class="tab-pendientes size-m leyendo"`,
			`href="/leer/articulo/1?borrar=1#borrar"`, `href="/leer/"`, `<div class="text" lang="es-ES">`},
		"articulo-grande":        {`class="tab-archivo size-xl leyendo"`, `<div class="text" lang="es">`, "Devolver a pendientes", "muy largo", `href="/leer/archivo"`, "leído", `aria-pressed="true" aria-label="Muy grande"`},
		"articulo-error":         {"No se ha podido leer la página.", "suscripción", `action="/leer/articulo/4/reintentar"`, "noticias.ejemplo.es"},
		"articulo-cola":          {"Aún se está descargando", "Descargar ahora", "blog.ejemplo.es"},
		"articulo-borrar":        {"¿Borrar este artículo?", `name="confirmar" value="1"`, `action="/leer/articulo/1/borrar"`},
		"articulo-etiquetas-mal": {"Como mucho 10 etiquetas", `<details class="fold" open>`, `aria-describedby="mal-etiquetas" autofocus`},
		"ajustes":                {`name="tamano" value="m" checked`, `name="resumen" value="1" checked`, `name="semanal" value="1">`, "Con Talia", "Ajustes guardados."},
	}
	nots := map[string][]string{
		"articulo":         {`class="tabs"`, "Reintentar", "¿Borrar este artículo?", "Devolver a pendientes"},
		"articulo-error":   {`class="text"`},
		"busqueda":         {`action="/leer/guardar"`},
		"favoritos":        {`action="/leer/guardar"`},
		"pendientes-vacio": {`action="/leer/buscar"`},
	}

	for _, p := range cases {
		w.HandleFunc("GET /ver/"+p.file, func(rw http.ResponseWriter, r *http.Request) {
			if p.data.Confirm {
				r.URL.RawQuery = "borrar=1"
			}
			w.render(rw, r, p.tmpl, p.data)
		})
		t.Run(p.file, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/ver/"+p.file, nil)
			r.Header.Set("X-Forwarded-Prefix", "/leer")
			rec := httptest.NewRecorder()
			env.Mux.ServeHTTP(rec, r)
			out := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: %d", p.tmpl, rec.Code)
			}
			for _, bad := range []string{"ZgotmplZ", "<no value>", "style=", "<script", "<iframe", "javascript:", "onerror"} {
				if strings.Contains(out, bad) {
					t.Errorf("%s contiene %q", p.file, bad)
				}
			}
			// La única imagen es el icono de la barra: del artículo, ninguna.
			if _, page, ok := strings.Cut(out, "<main"); !ok || strings.Contains(page, "<img") {
				t.Errorf("%s lleva una imagen", p.file)
			}
			if regexp.MustCompile(`\son[a-z]+=`).MatchString(out) {
				t.Errorf("%s tiene un manejador de eventos", p.file)
			}
			if p.tmpl != "articulo.html" && !strings.Contains(out, `aria-current="page"`) {
				t.Errorf("%s: falta la pestaña activa", p.file)
			}
			for _, want := range wants[p.file] {
				if !strings.Contains(out, want) {
					t.Errorf("%s: falta %q", p.file, want)
				}
			}
			for _, not := range nots[p.file] {
				if strings.Contains(out, not) {
					t.Errorf("%s: sobra %q", p.file, not)
				}
			}
		})
	}
	if os.Getenv("HS_VER") != "" {
		apptest.See(t, "/leer", "Ana", env.Mux)
	}
}

// Dentro de Noticias lleva su barra, y las suyas debajo con nombres que no se repiten; sin
// Noticias va suelta, con el suyo.
func TestInsideNoticias(t *testing.T) {
	env := &app.Env{Log: slog.New(slog.DiscardHandler), Mux: http.NewServeMux()}
	w, err := newWeb(env, newService(env, newFetcher(), testNow))
	if err != nil {
		t.Fatal(err)
	}
	paint := func(with, tmpl string, d pageData) string {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("X-Forwarded-Prefix", "/leer")
		r.Header.Set(httpx.JuntasHeader, with)
		rec := httptest.NewRecorder()
		w.render(rec, r, tmpl, d)
		return rec.Body.String()
	}
	list := func() pageData { return pageData{Page: ui.Page{Tab: listPending}, List: listPending} }
	art := pageData{Page: ui.Page{Title: "Tomates"}, Art: w.artViewOf(sampleArticles()[0], nil)}
	for _, c := range []struct {
		name, page string
		has, not   []string
	}{
		{"dentro", paint("noticias", "lista.html", list()), []string{"<title>Guardados · Noticias</title>", `<a class="brand" href="/noticias/"`,
			`<a href="/leer/" aria-current="page"><svg`, `<a class="chip" href="/leer/archivo">Archivados</a>`, `<a class="chip" href="/leer/ajustes">Ajustes de lectura</a>`}, []string{`href="/leer/archivo">Archivo<`}},
		{"suelta", paint("", "lista.html", list()), []string{"<title>Guardados</title>", `<a class="brand" href="/leer/"`, "<span>Archivados</span>"}, []string{"/noticias/", "secciones"}},
		{"leyendo", paint("noticias", "articulo.html", art), []string{"<title>Tomates · Noticias</title>", `<a href="/leer/">Guardados</a>`}, []string{`class="tabs"`, "secciones"}},
	} {
		for _, s := range c.has {
			if !strings.Contains(c.page, s) {
				t.Errorf("%s: falta %s", c.name, s)
			}
		}
		for _, s := range append(c.not, "Leer después") {
			if strings.Contains(c.page, s) {
				t.Errorf("%s: sobra %s", c.name, s)
			}
		}
	}
}

func TestDates(t *testing.T) {
	now := testNow()
	for in, want := range map[time.Time]string{
		now.Add(-time.Hour):          "hoy",
		now.Add(-11 * time.Hour):     "ayer",
		now.Add(-9 * 24 * time.Hour): "30 oct",
		now.AddDate(-1, 0, 0):        "8 nov 2025",
	} {
		if got := savedES(in, now); got != want {
			t.Errorf("savedES(%v) = %q; quería %q", in, got, want)
		}
	}
	if publishedES("2026-09-05") != "5 sep 2026" || publishedES("") != "" {
		t.Error("fecha de publicación")
	}
	for in, want := range map[string]string{"pendientes": "/#a7", "favoritos": "/favoritos#a7", "archivo": "/archivo#a7", "articulo": "/articulo/7#hacer",
		"https://otro.ejemplo.es/": "/#a7", "//otro.ejemplo.es": "/#a7"} {
		if got := backTo(in, "", 7); got != want {
			t.Errorf("backTo(%q) = %q", in, got)
		}
	}
	if a, b := backTo("pendientes", "15", 7), backTo("pendientes", "15&x=//otro", 7); a != "/?hasta=15#a7" || b != "/#a7" {
		t.Errorf("con filtro: %q %q", a, b)
	}
	for in, want := range map[int]string{4: "4 min", 60: "1 h", 125: "2 h 5 min"} {
		if got := readingTime(in); got != want {
			t.Errorf("readingTime(%d) = %q", in, got)
		}
	}
}
