package gateway

import (
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"homeserver/platform/ui"
)

// panelDeMuestra es Administración con datos inventados: todo bien o con de todo roto.
func panelDeMuestra(mal bool) *panelData {
	now := time.Now()
	hace := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	d := &panelData{Page: ui.Page{Title: "Administración", Hub: "/", Script: "panel.js"}, Version: "2026.12.30-abc1234", CSRF: "x", SessionID: "a", Recovery: 6, Vinculada: "ana",
		Phone: phoneStatus{HasBattery: true, HasWifi: true, BatteryPct: 78, BatteryTemp: 31.5, BatteryStatus: "Cargando", Plugged: true, CPUTemp: 48, MemUsedPct: 62, MemAvailMB: 2100,
			DiskUsedPct: 41, DiskFreeGB: 58.3, WifiRSSI: -52, WifiMHz: 5180, WifiMbps: 433, WifiIP: "192.0.2.20", Updated: now},
		NetEvents: []netEvent{{Time: hace(5), Event: "sin_red"}, {Time: hace(4), Event: "con_red"}},
		Deploys: deployStatus{Current: "2026.12.30-abc1234", Releases: []string{"2026.12.30-abc1234", "2026.12.28-def5678"}, Backups: []fileInfo{{"antes-2026.12.30.sql", "4 MB", hace(9)}},
			Events: []deployEvent{{Time: hace(9), Event: "desplegada", Tag: "2026.12.30-abc1234", Prev: "2026.12.28-def5678"}, {Time: hace(50), Event: "desplegada", Tag: "2026.12.28-def5678"}}},
		Backups: backupView{Config: backupConfig{Recipient: "age1ejemplo", Hour: 4, KeepDaily: 7, KeepWeekly: 4}, Status: backupStatus{LastTry: hace(3), LastOK: hace(3), File: "copia-2026-12-30.tar.age", Size: 48 << 20, Took: "1m 12s"},
			PickedUp: hace(2), Collected: hace(3), Files: []fileInfo{{"copia-2026-12-30.tar.age", "48 MB", hace(3)}, {"copia-2026-12-29.tar.age", "47 MB", hace(27)}}},
		Sessions: []session{{ID: "a", IP: "192.0.2.10", Agent: "Chrome/143 Android", Created: hace(1), LastSeen: now}},
		AppSess:  []session{{ID: "b", User: "ana", IP: "192.0.2.10", Agent: "Chrome/143 Android", Created: hace(90), LastSeen: hace(1)}, {ID: "c", User: "luis", IP: "198.51.100.4", Agent: "Firefox/145 Windows", Created: hace(300), LastSeen: hace(30)}},
		Tokens:   []tokenView{{Name: "asistente", User: "", Apps: "*", Created: hace(900)}, {Name: "calendario-ana", User: "ana", Apps: "agenda", Created: hace(400)}},
		Users: []userView{{Username: "ana", appUser: appUser{Name: "Ana", Role: "admin", Created: hace(9000), Apps: []string{"agenda", "papeles"}}},
			{Username: "luis", appUser: appUser{Name: "Luis", Role: "usuario", Created: hace(900), Apps: []string{"compra"}}}},
		Alerts: alertsView{Config: defaultAlerts()}, UsoTotal: 14, UsoListas: 13,
	}
	for _, n := range []string{"agenda", "cartera", "casa", "coche", "compra", "dossier", "entreno", "gastos", "habitos", "leer", "libros", "noticias", "papeles", "series"} {
		d.Apps = append(d.Apps, appStatus{Name: n, OK: true, Version: "2026.12.30-abc1234", Unit: "unidad-a", With: []string{"casa", "coche"}})
		d.AppNames = append(d.AppNames, n)
		d.Services = append(d.Services, serviceStatus{Name: n, Service: n, Up: true, State: "run", Uptime: "9 h"})
		d.Uso = append(d.Uso, usoVista{App: n, Estado: "lista", Lista: true})
	}
	d.Offered = d.AppNames
	d.Dentro = map[string]string{"habitos": "Hábitos, en Agenda", "leer": "Guardados, en Noticias"}
	for i := range d.Services {
		d.Services[i].Memory = "212 MB"
	}
	d.Services = append(d.Services, serviceStatus{Name: "unidad-a", Service: "unidad-a", Up: true, State: "run", Uptime: "9 h", Memory: "1,2 GB", Apps: d.AppNames})
	d.Desde = "2026-11-02"
	d.Aperturas = []aperturasVista{{App: "agenda", Hoy: 3, Semana: 21, Mes: 96, Dias: 28}, {App: "coche", Ultima: "2026-11-20"}, {App: "series"}}
	for i := range 40 {
		d.Audit = append(d.Audit, auditEvent{Time: hace(i), Event: []string{"login", "app_nombre", "copias_config", "codigo_fallido"}[i%4], IP: "192.0.2.10", Detail: map[string]string{"usuario": "ana"}})
	}
	if mal {
		d.Apps[3].OK, d.Apps[3].Error = false, "no contesta: connection refused"
		d.Phone.BatteryPct, d.Phone.Plugged, d.Phone.DiskUsedPct, d.Phone.DiskFreeGB = 14, false, 93, 4.2
		d.Backups.Status.Error = "no queda espacio para la copia"
		d.Backups.Problem = "El PC no recoge una copia desde hace 5 días."
		d.Problema = "Falta el código de verificación de Administración. En el móvil: «gateway totp»."
		d.Deploys.Events[0].Event = "revertida"
		d.Apart = []unitStatus{{"unidad-a", "coche no arranca con las demás"}}
	}
	return d
}

func pintaPanel(t testing.TB, d *panelData) string {
	t.Helper()
	k := kitPanel()
	k.Prepare(d, "", "Ana")
	var b strings.Builder
	if err := k.Execute(&b, "panel.html", d); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// Lo que falla va arriba, con su enlace; con todo bien no sale la lista, y lo demás está
// plegado menos la sección del formulario que no ha valido.
func TestAdministracionResumen(t *testing.T) {
	bien, mal := pintaPanel(t, panelDeMuestra(false)), pintaPanel(t, panelDeMuestra(true))
	if strings.Contains(bien, `class="list fallos"`) || !strings.Contains(bien, "Todo en orden") {
		t.Error("todo va bien, y dice que algo falla")
	}
	_, resto, _ := strings.Cut(mal, `class="list fallos"`)
	fallos, _, _ := strings.Cut(resto, "</ul>")
	for _, q := range []string{`href="#apps"><strong>coche no responde`, "connection refused", `href="#users"`, "gateway totp", `href="#copias"`, "no queda espacio", "desde hace 5 días",
		`href="#deploys"`, "Batería al 14 %", "Disco al 93 %"} {
		if !strings.Contains(fallos, q) {
			t.Errorf("no sale arriba %q: %s", q, fallos)
		}
	}
	abiertas := regexp.MustCompile(`<details class="plegada" open><summary class="sec-head"><h2 id="h-(\w+)"`)
	if m := abiertas.FindAllStringSubmatch(mal, -1); m != nil {
		t.Errorf("desplegadas: %v", m)
	}
	// «Reparar las cuentas» está en Seguridad: su enlace va allí.
	d := panelDeMuestra(true)
	d.Reparable = true
	if s := pintaPanel(t, d); !strings.Contains(s, `href="#security"><strong>Las cuentas`) {
		t.Error("el aviso no lleva a donde se repara")
	}
	d = panelDeMuestra(false)
	d.Abre = "users"
	if m := abiertas.FindAllStringSubmatch(pintaPanel(t, d), -1); len(m) != 1 || m[0][1] != "users" {
		t.Errorf("desplegadas: %v", m)
	}
	// Al crear una cuenta la página baja hasta el campo: el aviso de arriba no se vería.
	d = panelDeMuestra(false)
	d.Abre, d.Error, d.Alta = "users", errNombreUsado, altaForm{Usuario: "ana"}
	if s := pintaPanel(t, d); !strings.Contains(s, `aria-describedby="mal-alta"`) || !strings.Contains(s, `id="mal-alta">`+errNombreUsado.Error()) {
		t.Error("el campo no dice qué le pasa")
	}
}

// TestVerAdministracion la enseña en un navegador, en /ver/bien, /ver/mal,
// /ver/cuentas y /ver/secretos:
//
//	HS_VER=127.0.0.1:8899 go test ./internal/gateway -run TestVerAdministracion -timeout 0
func TestVerAdministracion(t *testing.T) {
	addr := os.Getenv("HS_VER")
	if addr == "" {
		t.Skip("sin HS_VER")
	}
	mux := http.NewServeMux()
	mux.Handle("GET /static/", servirEstaticos("/static/"))
	mux.HandleFunc("GET /ver/{caso}", func(w http.ResponseWriter, r *http.Request) {
		d := panelDeMuestra(r.PathValue("caso") == "mal")
		switch r.PathValue("caso") {
		case "cuentas":
			d.Abre, d.Error, d.Alta = "users", errNombreUsado, altaForm{Usuario: "ana", Nombre: "Ana"}
		case "secretos": // lo que se enseña una vez, y Talia puesta
			d.NewToken, d.NewSecret, d.SecretFor, d.NewBackupKey = "hs_"+strings.Repeat("aB3", 14), "clave-inventada-larga", "luis", "AGE-SECRET-KEY-1"+strings.Repeat("XY7Q", 14)
			d.Flash = "Clave privada nueva: guárdala en tu gestor de contraseñas antes de salir de aquí."
			d.Assistant = assistantView{Installed: true, Masked: map[string]string{}, Values: map[string]string{}, Status: &assistantStatus{UpdatedAt: time.Now(), Bot: "@talia_de_muestra_bot",
				Model: "proveedor/modelo-inventado-largo-2026", Tools: d.AppNames, Problems: []string{"Falta la clave del proveedor."}, Today: 12, Limit: 300, Tokens: 81_000, TokensMax: 1_000_000, Month: 1_230_000, MonthMax: 5_000_000}}
		}
		w.Header().Set("Content-Security-Policy", gatewayCSP)
		w.Write([]byte(pintaPanel(t, d)))
	})
	t.Log("http://" + addr + "/ver/mal")
	t.Fatal(http.ListenAndServe(addr, mux))
}
