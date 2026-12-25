package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// consultaFechas pide por CalDAV lo que hay del 11 al 12 de noviembre, como hace
// DAVx5 con su límite de días pasados.
func consultaFechas(p *phoneAndWeb) (int, string) {
	r := httptest.NewRequest("REPORT", "/dav/ana/calendarios/personal/", strings.NewReader(`<?xml version="1.0"?>
<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/></D:prop>
<C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT">
<C:time-range start="20261111T000000Z" end="20261112T000000Z"/>
</C:comp-filter></C:comp-filter></C:filter></C:calendar-query>`))
	r.Header.Set("X-Auth-User", "ana")
	r.Header.Set("X-Auth-Role", "usuario")
	r.Header.Set("Content-Type", "application/xml")
	r.Header.Set("Depth", "1")
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

// Un evento con fechas que la biblioteca no entiende no puede dejar sin
// sincronizar el resto del calendario.
func TestDAVDateQuery(t *testing.T) {
	for name, c := range map[string]struct {
		extra string
		sale  bool
	}{
		"sin fechas sueltas":       {"X-NADA:1", false},
		"un día añadido":           {"RDATE:20261111T090000Z", true},
		"varios días añadidos":     {"RDATE:20261111T090000Z,20261118T090000Z", true},
		"un periodo":               {"RDATE;VALUE=PERIOD:20261111T090000Z/PT1H", true},
		"varios días saltados":     {"EXDATE:20261109T090000Z,20261116T090000Z", true}, // no los entiende: lo manda
		"un día saltado y ninguno": {"EXDATE:20261109T090000Z", false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPhoneAndWeb(t, "2026-10-20 08:00")
			p.do("PUT", "/dav/ana/calendarios/personal/otro.ics", "text/calendar", ics("BEGIN:VEVENT", "UID:otro",
				"DTSTAMP:20261101T000000Z", "SUMMARY:Dentista", "DTSTART:20261111T100000Z", "DTEND:20261111T110000Z", "END:VEVENT"))
			// Los lunes: el miércoles 11 no toca, salvo que lo diga extra.
			p.putEvent("BEGIN:VEVENT", "UID:m", "DTSTAMP:20261101T000000Z", "SUMMARY:Piano",
				"DTSTART:20261102T090000Z", "DTEND:20261102T100000Z", "RRULE:FREQ=WEEKLY;BYDAY=MO", c.extra, "END:VEVENT")
			code, body := consultaFechas(p)
			if code != http.StatusMultiStatus || !strings.Contains(body, "/otro.ics") {
				t.Fatalf("no llega el resto del calendario: %d %s", code, body)
			}
			if strings.Contains(body, "/m.ics") != c.sale {
				t.Errorf("la serie sale: %v, tenía que ser %v", !c.sale, c.sale)
			}
		})
	}
}

// Cambiar el nombre o el color de un calendario desde el móvil no se admite: el
// cliente recibe un 403 por propiedad, no un error del servidor.
func TestDAVPropPatch(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-10-20 08:00")
	r := httptest.NewRequest("PROPPATCH", "/dav/ana/calendarios/personal/", strings.NewReader(`<?xml version="1.0"?>
<D:propertyupdate xmlns:D="DAV:"><D:set><D:prop><D:displayname>Otro</D:displayname></D:prop></D:set></D:propertyupdate>`))
	r.Header.Set("X-Auth-User", "ana")
	r.Header.Set("X-Auth-Role", "usuario")
	r.Header.Set("Content-Type", "application/xml")
	rec := httptest.NewRecorder()
	p.mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusMultiStatus || !strings.Contains(rec.Body.String(), "403") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
