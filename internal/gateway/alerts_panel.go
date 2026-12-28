package gateway

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Sección «Avisos» del panel: qué se avisa, con qué umbrales y cuándo en
// silencio.

type alertsView struct {
	Config alertsConfig
	Bot    bool // hay token del bot e ID de su dueño
	Recent []sentAlert
	Apps   []noticeAppView
	// Qué sigue saliendo también por Telegram.
	TelegramApps, TelegramServidor bool
}

type noticeAppView struct {
	noticeApp
	On bool
}

func (g *gateway) noticeAppViews(c alertsConfig) []noticeAppView {
	var out []noticeAppView
	for _, a := range noticeApps {
		if !slices.Contains(g.retiradas, a.Name) {
			out = append(out, noticeAppView{a, c.appOn(a.Name)})
		}
	}
	return out
}

func (g *gateway) alertsView() alertsView {
	if g.alerts == nil {
		return alertsView{Config: defaultAlerts(), Apps: g.noticeAppViews(defaultAlerts()), TelegramApps: true, TelegramServidor: true}
	}
	m := readEnvFile(g.alerts.keysPath)
	v := alertsView{Config: g.alerts.config(), Bot: g.alerts.hayBot(), Recent: g.alerts.recentAlerts(8)}
	v.Apps = g.noticeAppViews(v.Config)
	v.TelegramApps, v.TelegramServidor = v.Config.porTelegram(grupoApps), v.Config.porTelegram(grupoServidor)
	if v.Config.User == "" {
		v.Config.User = m["APPS_USER"] // por defecto, la cuenta del asistente
	}
	return v
}

var reClock = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func (g *gateway) alertsAction(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if r.FormValue("action") == "test" {
		err := g.alerts.send(r.Context(), "Aviso de prueba del homeserver: si lees esto, los avisos llegan bien.", false)
		if err != nil {
			http.Error(w, "No se pudo enviar: "+err.Error(), http.StatusBadGateway)
			return
		}
		g.back(w, r, "aviso_prueba", "avisos")
		return
	}
	g.alerts.mu.Lock()
	c := g.alerts.config()
	antes := c
	err := applyAlertsForm(&c, r)
	// Las apps retiradas no salen en el formulario: se quedan como estaban.
	c.AppsOff = slices.DeleteFunc(c.AppsOff, func(name string) bool {
		return slices.Contains(g.retiradas, name) && antes.appOn(name)
	})
	if err == nil && c.User != "" {
		if _, ok := g.users.get(c.User); !ok {
			err = errors.New("cuenta de las apps desconocida")
		}
	}
	if err == nil {
		c.PublicURL = "https://" + r.Host
		err = g.alerts.saveConfig(c)
	}
	g.alerts.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	g.audit.add("avisos_config", ip, nil)
	g.back(w, r, "avisos", "avisos")
}

// applyAlertsForm valida el formulario. Las casillas sin marcar no llegan:
// cuentan como apagadas.
func applyAlertsForm(c *alertsConfig, r *http.Request) error {
	on := func(name string) bool { return r.FormValue(name) != "" }
	var errs []error
	get := func(name, label string, min, max float64) float64 {
		v, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(r.FormValue(name)), ",", "."), 64)
		if err != nil || v < min || v > max {
			errs = append(errs, fmt.Errorf("%s: entre %g y %g", label, min, max))
		}
		return v
	}
	getClock := func(name, label string, empty bool) string {
		v := strings.TrimSpace(r.FormValue(name))
		if !(v == "" && empty) && !reClock.MatchString(v) {
			errs = append(errs, fmt.Errorf("%s: una hora como 23:00", label))
		}
		return v
	}
	c.Enabled = on("enabled")
	c.QuietFrom, c.QuietTo = getClock("quiet_from", "Silencio desde", true), getClock("quiet_to", "Silencio hasta", true)
	c.User = strings.TrimSpace(r.FormValue("user"))
	c.Chapters.On, c.Chapters.Favorites, c.Chapters.Daily = on("chapters"), on("chapters_favorites"), r.FormValue("chapters_mode") == "daily"
	c.Chapters.DailyAt = getClock("chapters_at", "Hora del resumen", false)
	c.News.On, c.News.At = on("news"), getClock("news_at", "Hora de las noticias", false)
	c.News.PerSection = int(get("news_per_section", "Titulares por sección", 1, 10))
	c.Agenda.On = on("agenda")
	c.Cartera.On = on("cartera")
	c.AppsOff = nil
	for _, a := range noticeApps {
		if !on("app_" + a.Name) {
			c.AppsOff = append(c.AppsOff, a.Name)
		}
	}
	c.Deploys.Failed, c.Deploys.OK = on("deploys_failed"), on("deploys_ok")
	c.Network.On, c.Network.MinMinutes = on("network"), int(get("network_minutes", "Minutos sin red", 0, 600))
	c.Battery.On, c.Battery.Unplugged = on("battery"), on("battery_unplugged")
	c.Battery.Low, c.Battery.High = int(get("battery_low", "Batería baja", 0, 90)), int(get("battery_high", "Batería alta", 0, 100))
	c.Temp.On, c.Temp.Battery, c.Temp.CPU = on("temp"), get("temp_battery", "Temperatura de la batería", 0, 80), get("temp_cpu", "Temperatura del procesador", 0, 110)
	c.Apps.On, c.Apps.Minutes = on("apps"), int(get("apps_minutes", "Minutos con una app caída", 1, 600))
	c.Disk.On, c.Disk.MinFreeGB = on("disk"), get("disk_gb", "Espacio libre mínimo", 0, 500)
	// Una página abierta antes de que hubiera esta casilla no la manda, y no es que la
	// haya apagado.
	if on("con_seguridad") {
		c.Security.On = on("security")
	}
	if on("con_telegram") { // lo mismo
		c.TelegramOff = nil
		for _, grupo := range []string{grupoApps, grupoServidor} {
			if !on("telegram_" + grupo) {
				c.TelegramOff = append(c.TelegramOff, grupo)
			}
		}
	}
	c.Backups.Failed, c.Backups.PCDays = on("backups_failed"), int(get("backups_pc_days", "Días sin recoger las copias", 0, 60))
	return errors.Join(errs...)
}
