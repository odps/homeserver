package main

import (
	"context"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Apps servidas enteras en su propio puerto público (Dossier en el 8443 de
// Funnel) en lugar de bajo /<app>/: son de otro repositorio, con rutas
// absolutas que no saben de prefijos. La pasarela escucha para cada una en
// site.listen (Funnel envía ahí ese puerto) con el mismo login de las apps: la
// cookie es del dominio, así que la sesión vale en los dos puertos. Lo suyo de
// la pasarela va bajo /_hs/ (login, salida, estilos); todo lo demás pasa a la
// app tal cual, con X-Auth-User como el resto.
//
// Su MCP, si lo tiene (site.mcp, /api/mcp en Dossier), se sirve además en
// /<app>/mcp del puerto normal, como el de las demás apps: es donde lo busca
// el asistente (apps/asistente/mcpclient.go), y no sigue redirecciones.

const siteBase = "/_hs"

type siteSpec struct {
	Listen     string `json:"listen"`        // 127.0.0.1:8099
	PublicPort int    `json:"public_port"`   // 8443
	MCP        string `json:"mcp,omitempty"` // /api/mcp: la ruta del MCP de la app
}

type siteKey struct{}

// isSite dice si la petición llegó por el puerto propio de una app.
func isSite(r *http.Request) bool {
	v, _ := r.Context().Value(siteKey{}).(bool)
	return v
}

// siteURL es la dirección pública de una app con su propio puerto, desde el
// host por el que se entra a la pasarela.
func siteURL(r *http.Request, s *siteSpec) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return "https://" + net.JoinHostPort(host, strconv.Itoa(s.PublicPort)) + "/"
}

// siteHandler atiende el puerto propio de la app.
func (g *gateway) siteHandler(app string) http.Handler {
	static, _ := fs.Sub(webFS, "web/static")
	withApp := func(h http.HandlerFunc) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.SetPathValue("app", app)
			h(w, r)
		})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+siteBase+"/healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	mux.Handle("GET "+siteBase+"/static/", cacheStatic(http.StripPrefix(siteBase+"/static/", http.FileServerFS(static))))
	mux.Handle("GET "+siteBase+"/_login", withApp(g.appLoginPage))
	mux.Handle("POST "+siteBase+"/_login", withApp(g.appLogin))
	mux.Handle("POST "+siteBase+"/_logout", withApp(g.appLogout))
	mux.Handle(siteBase+"/", http.NotFoundHandler())
	mux.Handle("/", withApp(g.appAuth(http.HandlerFunc(g.siteProxy)).ServeHTTP))
	h := securityHeaders(limitInflight(64, sameOrigin(mux)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Las respuestas de la IA de la app tardan minutos: plazos largos.
		rc := http.NewResponseController(w)
		rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
		rc.SetWriteDeadline(time.Now().Add(10 * time.Minute))
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), siteKey{}, true)))
	})
}

// siteProxy reenvía la petición entera a la app, con el host público (sus
// redirecciones y cookies son las de esa dirección) y HTTPS, que es como llega
// por Funnel.
func (g *gateway) siteProxy(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("app")
	a, ok := g.apps[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	limitMB := max(defaultUploadMB, a.MaxUploadMB)
	r.Body = http.MaxBytesReader(w, r.Body, int64(limitMB+10)<<20)
	target := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", a.Port)}
	rp := &httputil.ReverseProxy{
		// Next.js envía las páginas por partes (streaming): sin búfer.
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path, pr.Out.URL.RawPath = r.URL.Path, r.URL.RawPath
			pr.Out.Host = r.Host
			pr.SetXForwarded()
			pr.Out.Header.Set("X-Forwarded-Proto", "https")
			for _, h := range authHeaders {
				pr.Out.Header.Set(h, r.Header.Get(h))
			}
			g.signApp(pr.Out.Header)
			pr.Out.Header.Del("Authorization")
			removeCookie(pr.Out, cookieName)
			removeCookie(pr.Out, appCookie)
		},
		ModifyResponse: func(resp *http.Response) error {
			// Una redirección absoluta a la propia app (http://127.0.0.1:…, o el
			// host público con http) pasa a ruta local.
			if loc, err := url.Parse(resp.Header.Get("Location")); err == nil && loc.IsAbs() {
				if h := loc.Hostname(); h == "127.0.0.1" || h == "localhost" || loc.Host == r.Host {
					local := loc.EscapedPath()
					if loc.RawQuery != "" {
						local += "?" + loc.RawQuery
					}
					if loc.Fragment != "" {
						local += "#" + loc.EscapedFragment()
					}
					resp.Header.Set("Location", local)
				}
			}
			// La app decide su Cross-Origin-Opener-Policy cuando la manda (la
			// ventana /fill de Dossier necesita su opener): sin esto saldrían dos.
			if resp.Header.Get("Cross-Origin-Opener-Policy") != "" {
				w.Header().Del("Cross-Origin-Opener-Policy")
			}
			if resp.Header.Get("Content-Security-Policy") == "" {
				resp.Header.Set("Content-Security-Policy", "frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			g.log.Error("app no responde", "app", name, "err", err)
			http.Error(w, "la app no responde", http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)
}

// listenSites arranca el puerto propio de cada app que lo tiene.
func (g *gateway) listenSites() {
	for name, a := range g.apps {
		if a.Site == nil || a.Site.Listen == "" {
			continue
		}
		srv := &http.Server{
			Addr:              a.Site.Listen,
			Handler:           g.siteHandler(name),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    32 << 10,
		}
		go func() {
			g.log.Info("escuchando", "app", name, "addr", a.Site.Listen)
			if err := srv.ListenAndServe(); err != nil {
				g.log.Error("puerto propio de la app", "app", name, "err", err)
			}
		}()
	}
}

// siteMCP atiende /<app>/mcp del puerto normal para una app con su propio
// puerto: pasa por appAuth (token o sesión de una cuenta con la app) y llega
// a la ruta del MCP de la app como por su puerto propio, con la identidad y
// la clave de la pasarela y sin la cabecera Authorization.
func (g *gateway) siteMCP(w http.ResponseWriter, r *http.Request, a appSpec) bool {
	if a.Site == nil || a.Site.MCP == "" || r.URL.Path != "/"+a.Name+"/mcp" {
		return false
	}
	g.appAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Una herramienta puede tardar (una búsqueda de empleo): plazos de la app.
		rc := http.NewResponseController(w)
		rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
		rc.SetWriteDeadline(time.Now().Add(10 * time.Minute))
		r.URL.Path, r.URL.RawPath = a.Site.MCP, ""
		g.siteProxy(w, r)
	})).ServeHTTP(w, r)
	return true
}

// toSite manda /<app>/… del puerto normal a la dirección propia de la app.
func (g *gateway) toSite(w http.ResponseWriter, r *http.Request, a appSpec) bool {
	if a.Site == nil {
		return false
	}
	rest := strings.TrimPrefix(r.URL.Path, "/"+a.Name)
	http.Redirect(w, r, strings.TrimSuffix(siteURL(r, a.Site), "/")+"/"+strings.TrimPrefix(rest, "/"), http.StatusSeeOther)
	return true
}
