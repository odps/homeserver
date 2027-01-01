package agenda

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// El resumen de la mañana trae la sección de Cartera si la app responde y
// la persona no la ha quitado en los ajustes.
func TestWalletInSummary(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	svc.store.ensureUser(ctx, "ana")
	monday := time.Date(2027, 3, 1, 7, 0, 0, 0, madrid)
	asked := 0
	svc.wallet = func(ctx context.Context, owner string) ([]string, error) {
		asked++
		return []string{"Valor: 12.345 € (+1.234 € en total)", "Desde ayer +0,8 % (+98 €)."}, nil
	}
	text, err := svc.summary(ctx, "ana", monday, false)
	if err != nil || !strings.Contains(text, "💰 Cartera\n• Valor: 12.345 € (+1.234 € en total)\n• Desde ayer +0,8 % (+98 €).") {
		t.Fatalf("resumen:\n%s\n%v", text, err)
	}
	// Sin nada que decir (no usa la Cartera), no sale la sección.
	svc.wallet = func(ctx context.Context, owner string) ([]string, error) { return nil, nil }
	if text, _ := svc.summary(ctx, "ana", monday, false); strings.Contains(text, "Cartera") {
		t.Fatalf("sección vacía:\n%s", text)
	}
	// Quitada en los ajustes: ni se pregunta.
	p, _ := svc.store.prefs(ctx, "ana")
	p.NoWallet = true
	svc.store.savePrefs(ctx, "ana", p)
	asked = 0
	svc.wallet = func(ctx context.Context, owner string) ([]string, error) { asked++; return []string{"x"}, nil }
	if text, _ := svc.summary(ctx, "ana", monday, false); strings.Contains(text, "Cartera") || asked != 0 {
		t.Fatalf("quitada:\n%s (%d)", text, asked)
	}
	// Por Talia se puede volver a poner.
	on := true
	if err := svc.changeSettings(ctx, "ana", settingsIn{ResumenCartera: &on}); err != nil {
		t.Fatal(err)
	}
	if v, _ := svc.settingsView(ctx, "ana"); !v.ResumenCartera {
		t.Fatal("no se ha vuelto a poner")
	}
}

// unsigned sustituye a lo que da env.SignTo.
func unsigned(*http.Request) {}

func TestAppTodayClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		if r.Method != "POST" || r.URL.Path != "/interno/hoy" || in["usuario"] != "ana" || r.URL.RawQuery != "" {
			http.Error(w, "no", 400)
			return
		}
		w.Write([]byte(`{"lineas":["Valor: 1.000 €",""]}`))
	}))
	defer srv.Close()
	lines, err := appToday("cartera", srv.URL, unsigned)(context.Background(), "ana")
	if err != nil || strings.Join(lines, "|") != "Valor: 1.000 €" {
		t.Fatalf("%v %v", lines, err)
	}
	if _, err := appToday("cartera", srv.URL, unsigned)(context.Background(), "luis"); err == nil || !strings.HasPrefix(err.Error(), "cartera:") {
		t.Fatalf("error: %v", err)
	}
}

// Las secciones de las otras apps salen en su orden, se quitan una a una
// (en la web y con Talia) y un nombre desconocido es un error.
func TestExtrasInSummary(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	svc.store.ensureUser(ctx, "ana")
	monday := time.Date(2027, 3, 1, 7, 0, 0, 0, madrid)
	fake := func(line string) func(context.Context, string) ([]string, error) {
		return func(context.Context, string) ([]string, error) { return []string{line}, nil }
	}
	svc.extras = []extra{
		{Name: "habitos", Title: "✅ Hábitos", today: fake("Leer: racha de 3 días")},
		{Name: "coche", Title: "🚗 Coche", today: func(context.Context, string) ([]string, error) { return nil, nil }},
		{Name: "series", Title: "📺 Series", today: fake("Hoy: un episodio nuevo")},
	}
	text, err := svc.summary(ctx, "ana", monday, false)
	if strings.Count(text, "Hábitos") != 1 {
		t.Errorf("los hábitos no salen una sola vez:\n%s", text)
	}
	h, s := strings.Index(text, "✅ Hábitos\n• Leer: racha de 3 días"), strings.Index(text, "📺 Series\n• Hoy: un episodio nuevo")
	if err != nil || h < 0 || s < h || strings.Contains(text, "Coche") {
		t.Fatalf("resumen:\n%s\n%v", text, err)
	}
	off := false
	if err := svc.changeSettings(ctx, "ana", settingsIn{ResumenApps: map[string]bool{"series": off}}); err != nil {
		t.Fatal(err)
	}
	if text, _ := svc.summary(ctx, "ana", monday, false); strings.Contains(text, "📺 Series") || !strings.Contains(text, "Hábitos") {
		t.Fatalf("quitada:\n%s", text)
	}
	if v, _ := svc.settingsView(ctx, "ana"); v.ResumenApps["series"] || !v.ResumenApps["habitos"] {
		t.Fatalf("vista: %v", v.ResumenApps)
	}
	if err := svc.changeSettings(ctx, "ana", settingsIn{ResumenApps: map[string]bool{"nada": true}}); err == nil {
		t.Fatal("acepta una sección desconocida")
	}
	if err := svc.changeSettings(ctx, "ana", settingsIn{ResumenApps: map[string]bool{"series": true}}); err != nil {
		t.Fatal(err)
	}
	if p, _ := svc.store.prefs(ctx, "ana"); len(p.NoSections) != 0 {
		t.Fatalf("no se ha vuelto a poner: %v", p.NoSections)
	}
	// Cada app, en su dirección, la de <APP>_URL o la de siempre, y con la firma para ella.
	var asked, signed, names []string
	signTo := func(app string) func(*http.Request) { signed = append(signed, app); return unsigned }
	for _, a := range extraApps {
		names = append(names, a.name)
	}
	conf := func(key, def string) string { asked = append(asked, key+"="+def); return def }
	if len(newExtras(conf, signTo)) != len(extraApps) || len(asked) != len(extraApps) || asked[0] != "HABITOS_URL=http://127.0.0.1:8113" ||
		asked[len(asked)-1] != "NOTICIAS_URL=http://127.0.0.1:8104" {
		t.Fatalf("newExtras: %v", asked)
	}
	if !slices.Equal(signed, names) {
		t.Fatalf("firma para %v", signed)
	}
}

// Las noticias cierran el resumen de la mañana, después de «Mañana»; no salen en «lo que te
// queda hoy» (ni se piden) ni si se quitan en Ajustes.
func TestNewsInSummary(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	svc.store.ensureUser(ctx, "ana")
	monday := time.Date(2027, 3, 1, 7, 0, 0, 0, madrid)
	start, end := monday.AddDate(0, 0, 1), monday.AddDate(0, 0, 1).Add(time.Hour)
	if _, err := svc.create(ctx, "ana", "", "VEVENT", eventInput{Title: ptr("Dentista"), Start: &start, End: &end, Alarms: &[]int{}}); err != nil {
		t.Fatal(err)
	}
	asked, lines := 0, []string{"Titular (El País y 3 más)", "Otro (BBC)"}
	svc.extras = []extra{
		{Name: "leer", Title: "📚 Guardados", today: func(context.Context, string) ([]string, error) { return []string{"Uno"}, nil }},
		{Name: newsApp, Title: "📰 Noticias", today: func(context.Context, string) ([]string, error) { asked++; return lines, nil }},
	}
	text, err := svc.summary(ctx, "ana", monday, false)
	if err != nil || !strings.HasSuffix(text, "\n\n🔜 Mañana\n• 07:00 · Dentista\n\n📰 Noticias\n• Titular (El País y 3 más)\n• Otro (BBC)") ||
		strings.Count(text, "📰") != 1 || strings.Index(text, "📚 Guardados") > strings.Index(text, "🔜 Mañana") {
		t.Fatalf("resumen:\n%s\n%v", text, err)
	}
	asked = 0
	if text, _ := svc.buildSummary(ctx, "ana", monday, false, true); strings.Contains(text, "Noticias") || !strings.Contains(text, "Guardados") || asked != 0 {
		t.Fatalf("lo que queda (%d):\n%s", asked, text)
	}
	lines = nil
	if text, _ := svc.summary(ctx, "ana", monday, false); strings.Contains(text, "Noticias") {
		t.Fatalf("sin titulares sale el título:\n%s", text)
	}
	if err := svc.changeSettings(ctx, "ana", settingsIn{ResumenApps: map[string]bool{newsApp: false}}); err != nil {
		t.Fatal(err)
	}
	asked, lines = 0, []string{"Titular"}
	if text, _ := svc.summary(ctx, "ana", monday, false); strings.Contains(text, "Noticias") || asked != 0 {
		t.Fatalf("quitada (%d):\n%s", asked, text)
	}
}

// Las apps se piden a la vez: cada una de estas contesta solo cuando ya se ha preguntado a
// todas, y la que falla no se lleva a las demás.
func TestAppsAskedAtOnce(t *testing.T) {
	svc := newTestService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	svc.store.ensureUser(ctx, "ana")
	var all sync.WaitGroup
	all.Add(4)
	fake := func(line string, err error) func(context.Context, string) ([]string, error) {
		return func(ctx context.Context, _ string) ([]string, error) {
			all.Done()
			ready := make(chan struct{})
			go func() { all.Wait(); close(ready) }()
			select {
			case <-ready:
				return []string{line}, err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	svc.gym, svc.wallet = fake("Pierna", nil), fake("Valor: 1 €", nil)
	svc.extras = []extra{{Name: "casa", Title: "🏠 Casa", today: fake("", errors.New("caída"))}, {Name: "leer", Title: "📚 Guardados", today: fake("Uno", nil)}}
	text, err := svc.summary(ctx, "ana", time.Date(2027, 3, 1, 7, 0, 0, 0, madrid), false)
	if err != nil || !strings.Contains(text, "🏋️ Entreno\n• Pierna\n\n💰 Cartera\n• Valor: 1 €\n\n📚 Guardados\n• Uno") || strings.Contains(text, "Casa") {
		t.Fatalf("resumen:\n%s\n%v", text, err)
	}
}

// Una sección que revienta no se lleva a las demás, ni al proceso.
func TestAppPanicKeepsSummary(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	svc.store.ensureUser(ctx, "ana")
	svc.gym = func(context.Context, string) ([]string, error) { panic("roto") }
	svc.extras = []extra{{Name: "leer", Title: "📚 Guardados", today: func(context.Context, string) ([]string, error) { return []string{"Uno"}, nil }}}
	text, err := svc.summary(ctx, "ana", time.Date(2027, 3, 1, 7, 0, 0, 0, madrid), false)
	if err != nil || !strings.Contains(text, "📚 Guardados\n• Uno") || strings.Contains(text, "Entreno") {
		t.Fatalf("resumen:\n%s\n%v", text, err)
	}
}
