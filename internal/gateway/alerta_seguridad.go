package gateway

import (
	"slices"
	"time"
)

// Los avisos de seguridad salen por Telegram con lo demás (alerts.go). Son textos fijos:
// ni de quién, ni desde dónde, ni con qué aparato. Eso está en Mi cuenta y en
// Administración.

const (
	avisoClave  = "Seguridad: se ha cambiado una contraseña."
	avisoCodigo = "Seguridad: ha cambiado el código de verificación de una cuenta."
	avisoLlave  = "Seguridad: ha cambiado alguna llave de acceso de una cuenta."
	avisoMira   = "Seguridad: mira Administración, Seguridad."
)

// textoSeguridad es el aviso que da un evento de la auditoría; vacío, ninguno.
func textoSeguridad(evento string) string {
	switch evento {
	case "dispositivo_nuevo":
		return "Seguridad: se ha entrado desde un dispositivo nuevo. Si no has sido tú, ciérralo en Mi cuenta."
	case "app_contraseña", "usuario_reset", "panel_contraseña":
		return avisoClave
	case "codigo_activado", "codigo_cambiado", "codigo_quitado", "codigos_nuevos":
		return avisoCodigo
	case "llave_nueva", "llave_quitada":
		return avisoLlave
	case "movil_nuevo":
		return "Seguridad: se ha unido un móvil con la app a una cuenta. Si no has sido tú, quítalo en Mi cuenta."
	case "datos_exportados":
		return "Seguridad: se han descargado los datos de una cuenta. Si no has sido tú, cambia la contraseña y cierra las demás sesiones en Mi cuenta."
	case "codigo_recuperacion":
		return "Seguridad: se ha usado un código de recuperación."
	case "codigos_fallados":
		return "Seguridad: alguien sabe una contraseña, o tiene una sesión abierta, y ha fallado el código. Cámbiala si no has sido tú."
	case "cuenta_vinculada", "cuenta_desvinculada", "cuenta_recreada", "cuentas_rotas", "cuentas_reparadas", "sesiones_rotas", "llaves_rotas", "moviles_rotos":
		return avisoMira
	}
	return ""
}

// alertSecurity avisa de lo nuevo de la auditoría desde la última ronda.
func (g *gateway) alertSecurity(c alertsConfig, s *alertsState, add func(kind, text string)) {
	now := g.clock()
	// Recién llegado de 2c, que no guarda la marca, no se avisa de lo viejo. Una marca de
	// dentro de un rato es de cuando el reloj iba adelantado: callaría hasta entonces.
	if s.SecurityAt.IsZero() || s.SecurityAt.After(now.Add(5*time.Minute)) {
		s.SecurityAt = now
		return
	}
	var textos []string
	leido := s.SecurityAt
	for e := range lineasJSONL[auditEvent](g.audit.path) {
		if !e.Time.After(leido) {
			break
		}
		if e.Time.After(s.SecurityAt) {
			s.SecurityAt = e.Time
		}
		if t := textoSeguridad(e.Event); t != "" && !slices.Contains(textos, t) {
			textos = append(textos, t)
		}
	}
	if !c.Enabled || !c.Security.On {
		return
	}
	for _, t := range slices.Backward(textos) {
		add("seguridad", t)
	}
}
