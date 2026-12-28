package gateway

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"homeserver/platform/fmtes"
)

// Asistente (bot de Telegram): sus claves se escriben desde el panel en
// ~/srv/data/asistente/claves.env (600), que el asistente relee solo al
// cambiar. Las claves nunca se vuelven a mostrar: solo sus 4 últimos
// caracteres. El token para las apps se crea aquí, en nombre de la cuenta
// elegida, y va directo al fichero.

const (
	assistantApp   = "asistente"
	assistantToken = "asistente" // nombre del token de la pasarela que usa
	// El token caduca y se renueva solo cuando le queda un mes: tiempo de sobra
	// aunque la pasarela esté unos días parada.
	assistantTokenTTL    = 90 * tokenDay
	assistantTokenMargin = 30 * tokenDay
	openAIBase           = "https://api.openai.com/v1"
	reviewProvider       = "revisar" // opción del formulario: dejar el proveedor como está
	// Por debajo no cabe ni un mensaje con herramientas.
	minDailyTokens = 100_000
	maxDailyTokens = 100_000_000
	// El mismo que pone el asistente si no hay ninguno (topeDeFabrica).
	defaultMonthlyEUR = "4.00"
)

// Proveedores retirados: la capa gratuita usa los datos para entrenar, o
// reenvía a terceros que no se eligen. Quien tenga uno configurado sigue con él,
// con un aviso, hasta que elija otro.
var removedProviders = map[string]string{"groq": "Groq", "gemini": "Google Gemini", "openrouter": "OpenRouter"}

// allowedAIHost dice si una dirección escrita a mano es de Azure OpenAI o de
// OpenAI, los únicos a los que se mandan datos.
func allowedAIHost(host string) bool {
	host = strings.ToLower(host)
	if host == "api.openai.com" {
		return true
	}
	for _, suffix := range []string{".openai.azure.com", ".cognitiveservices.azure.com", ".services.ai.azure.com"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

var (
	reTelegramToken = regexpAlUsar(`^[0-9]{5,15}:[A-Za-z0-9_-]{30,64}$`)
	reTelegramUser  = regexpAlUsar(`^[0-9]{3,15}$`)
	reModel         = regexpAlUsar(`^[A-Za-z0-9._:/@-]{1,120}$`)
	reAPIKey        = regexpAlUsar(`^[\x21-\x7e]{8,300}$`) // ASCII visible, sin espacios
)

// regexpAlUsar compila la expresión la primera vez que se usa. Las que repiten un trozo
// muchas veces ({8,300}) ocupan cientos de KB, y la pasarela va en un binario que las
// inicializa en todos los procesos.
func regexpAlUsar(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}

func (g *gateway) assistantPath(name string) string {
	return filepath.Join(g.srvDir, "data", assistantApp, name)
}

// readEnvFile lee un fichero CLAVE=valor (sin comillas ni escapes).
func readEnvFile(path string) map[string]string {
	m := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			m[k] = v
		}
	}
	return m
}

func writeEnvFile(path string, m map[string]string) error {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if v != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# Claves del asistente. Las escribe el panel; no editar a mano.\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%s\n", k, m[k])
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return guardarFichero(path, []byte(b.String()))
}

// assistantStatus es lo que el asistente publica en estado.json.
type assistantStatus struct {
	UpdatedAt time.Time `json:"updated_at"`
	Bot       string    `json:"bot"`      // @usuario del bot
	Model     string    `json:"model"`    // modelo en uso
	Models    []string  `json:"models"`   // modelos que ofrece el proveedor
	Tools     []string  `json:"tools"`    // herramientas disponibles
	Problems  []string  `json:"problems"` // configuración incompleta o errores
	Today     int       `json:"today"`    // peticiones al modelo hoy
	Limit     int       `json:"limit"`
	Tokens    int64     `json:"tokens_today"` // de entrada y salida
	TokensMax int64     `json:"tokens_limit"` // 0: sin tope
	LastChat  time.Time `json:"last_chat"`
	Month     int64     `json:"month_micros"` // gastado este mes, en millonésimas de euro
	MonthMax  int64     `json:"month_limit"`  // 0: un asistente de antes, que no lo dice
	PriceNote string    `json:"price_note"`   // si no sabe lo que cuesta el modelo
}

func (s assistantStatus) Gastado() string    { return fmtes.Euros(float64(s.Month) / 1e6) }
func (s assistantStatus) TopeDelMes() string { return fmtes.Euros(float64(s.MonthMax) / 1e6) }

type assistantView struct {
	Installed bool              // la app está desplegada
	Masked    map[string]string // claves: «…1234» o vacío
	Values    map[string]string // datos no secretos (proveedor, modelo, usuario…)
	Status    *assistantStatus
	Stale     bool // el estado no se actualiza (asistente parado)
	Pending   bool // hay claves nuevas que el asistente aún no ha aplicado
	// Removed: proveedor configurado que ya no se admite; vacío si es de los de
	// ahora.
	Removed      string
	TokenExpires *time.Time
}

func mask(v string) string {
	if v == "" {
		return ""
	}
	if len(v) <= 4 {
		return "…"
	}
	return "…" + v[len(v)-4:]
}

func (g *gateway) assistantView() assistantView {
	_, installed := g.apps[assistantApp]
	m := readEnvFile(g.assistantPath("claves.env"))
	var saved time.Time
	if st, err := os.Stat(g.assistantPath("claves.env")); err == nil {
		saved = st.ModTime()
	}
	v := assistantView{Installed: installed, Masked: map[string]string{}, Values: map[string]string{}}
	for _, k := range []string{"TELEGRAM_TOKEN", "LLM_API_KEY", "BRAVE_API_KEY", "APPS_TOKEN"} {
		v.Masked[k] = mask(m[k])
	}
	for _, k := range []string{"TELEGRAM_USER_ID", "LLM_PROVIDER", "LLM_BASE_URL", "LLM_MODEL", "APPS_USER", "DAILY_LIMIT", "DAILY_TOKENS", "MONTHLY_EUR", allowDeleteKey} {
		v.Values[k] = m[k]
	}
	v.Removed = removedProvider(m)
	if t, err := g.tokens.list(); err == nil && m["APPS_TOKEN"] != "" {
		v.TokenExpires = t[assistantToken].Expires
	}
	if v.Values["DAILY_LIMIT"] == "" {
		v.Values["DAILY_LIMIT"] = "200"
	}
	if v.Values["MONTHLY_EUR"] == "" {
		v.Values["MONTHLY_EUR"] = defaultMonthlyEUR
	}
	v.Values["MONTHLY_EUR"] = strings.Replace(v.Values["MONTHLY_EUR"], ".", ",", 1)
	if b, err := os.ReadFile(g.assistantPath("estado.json")); err == nil {
		var s assistantStatus
		if json.Unmarshal(b, &s) == nil {
			v.Status = &s
			// El asistente relee las claves cada pocos segundos: el estado de
			// antes de guardar no vale. Si tarda más de un minuto, algo pasa.
			v.Pending = s.UpdatedAt.Before(saved)
			v.Stale = g.clock().Sub(s.UpdatedAt) > 5*time.Minute || (v.Pending && g.clock().Sub(saved) > time.Minute)
			v.Pending = v.Pending && !v.Stale
		}
	}
	return v
}

// allowDeleteKey es el permiso para que el modelo borre cosas de las apps: solo
// con «1» (lo lee el asistente).
const allowDeleteKey = "TALIA_BORRAR"

// removedProvider es el nombre del proveedor configurado si ya no se admite.
func removedProvider(m map[string]string) string {
	if name := removedProviders[m["LLM_PROVIDER"]]; name != "" {
		return name
	}
	if u, err := url.Parse(m["LLM_BASE_URL"]); err == nil && u.Host != "" && !allowedAIHost(u.Hostname()) {
		return u.Hostname()
	}
	return ""
}

// revokeAssistantTokens anula el token del asistente y el de antes de renovarlo.
func (g *gateway) revokeAssistantTokens() {
	g.tokens.revoke(assistantToken) // puede no existir
}

// assistantAction guarda o borra la configuración del asistente.
func (g *gateway) assistantAction(w http.ResponseWriter, r *http.Request) {
	g.assistantMu.Lock()
	defer g.assistantMu.Unlock()
	ip := clientIP(r)
	path := g.assistantPath("claves.env")
	if r.FormValue("action") == "clear" {
		os.Remove(path)
		g.revokeAssistantTokens()
		g.audit.add("asistente_borrado", ip, nil)
		g.back(w, r, "asistente", "asistente")
		return
	}
	m := readEnvFile(path)
	changed, err := applyAssistantForm(m, r.Form)
	if err == nil {
		err = g.assistantAppsToken(m, r.FormValue("apps_user"), &changed)
	}
	if err == nil {
		err = writeEnvFile(path, m)
	}
	if err != nil {
		g.audit.add("asistente_fallido", ip, map[string]string{"error": err.Error()})
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Se apunta qué cambió, nunca los valores.
	g.audit.add("asistente_config", ip, map[string]string{"campos": strings.Join(changed, ",")})
	g.back(w, r, "asistente", "asistente")
}

// applyAssistantForm valida el formulario y actualiza m. Los campos secretos
// vacíos no cambian (la casilla «quitar» los borra).
func applyAssistantForm(m map[string]string, f url.Values) ([]string, error) {
	var changed []string
	set := func(k, v string) {
		if m[k] != v {
			m[k] = v
			changed = append(changed, k)
		}
	}
	secret := func(k, field string, re *regexp.Regexp, what string) error {
		v := strings.TrimSpace(f.Get(field))
		if f.Get("clear_"+field) != "" {
			set(k, "")
			return nil
		}
		if v == "" {
			return nil
		}
		if !re.MatchString(v) {
			return fmt.Errorf("%s no tiene el formato esperado", what)
		}
		set(k, v)
		return nil
	}
	if err := secret("TELEGRAM_TOKEN", "telegram_token", reTelegramToken(), "el token del bot"); err != nil {
		return nil, err
	}
	if err := secret("LLM_API_KEY", "llm_key", reAPIKey(), "la clave del proveedor"); err != nil {
		return nil, err
	}
	if err := secret("BRAVE_API_KEY", "brave_key", reAPIKey(), "la clave de Brave"); err != nil {
		return nil, err
	}
	if u := strings.TrimSpace(f.Get("telegram_user")); u == "" || reTelegramUser().MatchString(u) {
		set("TELEGRAM_USER_ID", u)
	} else {
		return nil, errors.New("el ID de Telegram son solo números")
	}
	provider, base := f.Get("provider"), ""
	switch provider {
	case reviewProvider:
		// Solo se ofrece con uno retirado: guardar otra cosa no lo cambia.
		if removedProvider(m) == "" {
			return nil, errors.New("elige un proveedor")
		}
		provider, base = m["LLM_PROVIDER"], m["LLM_BASE_URL"]
	case "openai":
		base = openAIBase
	case "custom":
		base = strings.TrimRight(strings.TrimSpace(f.Get("llm_base_url")), "/")
		u, err := url.Parse(base)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, errors.New("la dirección del proveedor debe ser https://…")
		}
		if !allowedAIHost(u.Hostname()) {
			return nil, errors.New("solo se admiten Azure OpenAI (https://RECURSO.openai.azure.com/openai/v1) y OpenAI")
		}
		// Se pega a menudo la URL completa de una petición (p. ej. la de Azure,
		// …/openai/responses?api-version=…); el asistente añade él las rutas.
		if u.RawQuery != "" || strings.HasSuffix(u.Path, "/responses") || strings.HasSuffix(u.Path, "/chat/completions") {
			return nil, errors.New("pon solo la base de la API, sin ?api-version ni /responses (en Azure: https://RECURSO.openai.azure.com/openai/v1)")
		}
	default:
		return nil, errors.New("proveedor no válido")
	}
	set("LLM_PROVIDER", provider)
	set("LLM_BASE_URL", base)
	switch model := strings.TrimSpace(f.Get("llm_model")); {
	case model != "" && !reModel().MatchString(model):
		return nil, errors.New("nombre de modelo no válido")
	case model == "" && removedProvider(m) == "" && m["LLM_API_KEY"] != "":
		// El asistente solo sabe elegir en los proveedores retirados: aquí, sin
		// modelo no contestaría.
		return nil, errors.New("falta el modelo: en OpenAI, su nombre (p. ej. gpt-5.4-mini); en Azure, el de la implementación")
	default:
		set("LLM_MODEL", model)
	}
	limit, err := strconv.Atoi(f.Get("daily_limit"))
	if err != nil || limit < 10 || limit > 5000 {
		return nil, errors.New("el límite diario debe estar entre 10 y 5000")
	}
	set("DAILY_LIMIT", strconv.Itoa(limit))
	// Vacío: los tokens se cuentan, pero no cortan.
	tokens := strings.TrimSpace(f.Get("daily_tokens"))
	if n, err := strconv.Atoi(tokens); tokens != "" && (err != nil || n < minDailyTokens || n > maxDailyTokens) {
		return nil, fmt.Errorf("el límite de tokens al día debe estar entre %d y %d, o vacío para no tener", minDailyTokens, maxDailyTokens)
	}
	set("DAILY_TOKENS", tokens)
	// Sin tope no se puede dejar: vacío vuelve al de fábrica. Si el campo no viene (una página
	// abierta desde antes), se queda como está.
	if f.Has("monthly_eur") {
		eur, err := monthlyEUR(f.Get("monthly_eur"))
		if err != nil {
			return nil, err
		}
		set("MONTHLY_EUR", eur)
	}
	if f.Get("allow_delete") == "1" {
		set(allowDeleteKey, "1")
	} else {
		set(allowDeleteKey, "")
	}
	return changed, nil
}

var reMonthlyEUR = regexpAlUsar(`^([0-9]{1,3})(?:[.,]([0-9]{1,2}))?$`)

// monthlyEUR lee el tope de gasto al mes, con coma o con punto, y lo deja como «4.50».
func monthlyEUR(s string) (string, error) {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "€"))
	if s == "" {
		return defaultMonthlyEUR, nil
	}
	m := reMonthlyEUR().FindStringSubmatch(s)
	if m == nil {
		return "", errors.New("el tope de gasto al mes no es un importe: escribe, por ejemplo, 4 o 4,50")
	}
	cents, _ := strconv.Atoi(m[1] + (m[2] + "00")[:2])
	if cents < 10 || cents > 100_00 {
		return "", errors.New("el tope de gasto al mes debe estar entre 0,10 y 100 €: sin tope no se puede dejar")
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100), nil
}

// appsDelAsistente son las apps que ve el asistente en nombre de una cuenta.
func (g *gateway) appsDelAsistente(u appUser) []string {
	return slices.DeleteFunc(g.sinRetiradas(u.Apps), func(a string) bool { return a == assistantApp })
}

// syncAssistantApps pone al día al arrancar las apps del asistente: apps.json puede haber
// retirado alguna, o haberla devuelto. Si alguien ha revocado su token, así se queda.
func (g *gateway) syncAssistantApps() {
	list, err := g.tokens.list()
	if _, ok := list[assistantToken]; ok && err == nil {
		g.syncAssistantToken()
	}
}

// syncAssistantToken rehace el token del asistente si las apps de su cuenta
// han cambiado (p. ej. al darle una app nueva en «Usuarios»).
func (g *gateway) syncAssistantToken() {
	g.assistantMu.Lock()
	defer g.assistantMu.Unlock()
	path := g.assistantPath("claves.env")
	m := readEnvFile(path)
	user := m["APPS_USER"]
	u, ok := g.users.get(user)
	if user == "" || !ok {
		return
	}
	apps := g.appsDelAsistente(u)
	if strings.Join(apps, ",") == m["APPS"] {
		return
	}
	m["APPS_USER"] = "" // fuerza a crearlo de nuevo
	var changed []string
	if err := g.assistantAppsToken(m, user, &changed); err != nil {
		g.log.Warn("token del asistente", "err", err)
		return
	}
	if err := writeEnvFile(path, m); err != nil {
		g.log.Warn("claves del asistente", "err", err)
	}
}

// renewAssistantToken cambia el token del asistente por otro antes de que
// caduque. El asistente relee claves.env cada pocos segundos, y mientras tanto
// el de antes sigue valiendo.
func (g *gateway) renewAssistantToken(now time.Time) {
	g.assistantMu.Lock()
	defer g.assistantMu.Unlock()
	path := g.assistantPath("claves.env")
	m := readEnvFile(path)
	if m["APPS_TOKEN"] == "" {
		return
	}
	if u, ok := g.users.get(m["APPS_USER"]); !ok || u.Disabled {
		return // sin cuenta no hay permiso que renovar
	}
	renewed, err := g.tokens.renew(assistantToken, m["APPS_TOKEN"], assistantTokenTTL, assistantTokenMargin, now, func(tok string) error {
		m["APPS_TOKEN"] = tok
		return writeEnvFile(path, m)
	})
	if err != nil {
		g.log.Warn("renovar el token del asistente", "err", err)
	} else if renewed {
		g.audit.add("token_renovado", "", map[string]string{"token": assistantToken})
	}
}

// assistantAppsToken crea (o cambia) el token con el que el asistente usa las
// apps en nombre de la cuenta elegida: solo las apps que esa cuenta tiene.
func (g *gateway) assistantAppsToken(m map[string]string, user string, changed *[]string) error {
	if user == m["APPS_USER"] && (user == "" || m["APPS_TOKEN"] != "") {
		return nil
	}
	if user == "" {
		g.revokeAssistantTokens()
		m["APPS_TOKEN"], m["APPS_USER"], m["APPS"] = "", "", ""
		*changed = append(*changed, "APPS_USER")
		return nil
	}
	u, ok := g.users.get(user)
	if !ok || u.Disabled {
		return errors.New("cuenta de las apps desconocida o desactivada")
	}
	apps := g.appsDelAsistente(u)
	if len(apps) == 0 {
		return errors.New("esa cuenta no tiene ninguna app")
	}
	// El de ahora se quita cuando ya se sabe que habrá otro: un formulario con un
	// error no deja al asistente sin acceso.
	g.revokeAssistantTokens()
	tok, err := g.tokens.create(assistantToken, user, apps, assistantTokenTTL)
	if err != nil {
		return err
	}
	m["APPS_TOKEN"], m["APPS_USER"], m["APPS"] = tok, user, strings.Join(apps, ",")
	*changed = append(*changed, "APPS_USER")
	return nil
}
