package agenda

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emersion/go-ical"
)

// Una serie con dos veces cambiadas (una a otra hora y otra con otro título) y
// un aviso en cada parte.
var weeklyWithChanges = []string{
	"BEGIN:VEVENT", "UID:serie", "DTSTAMP:20261101T000000Z", "SUMMARY:Pádel",
	"DTSTART;TZID=Europe/Madrid:20261105T190000", "DTEND;TZID=Europe/Madrid:20261105T200000",
	"RRULE:FREQ=WEEKLY", "X-MOVIL:se queda", "END:VEVENT",
	"BEGIN:VEVENT", "UID:serie", "DTSTAMP:20261101T000000Z", "SUMMARY:Pádel tarde",
	"RECURRENCE-ID;TZID=Europe/Madrid:20261112T190000",
	"DTSTART;TZID=Europe/Madrid:20261112T210000", "DTEND;TZID=Europe/Madrid:20261112T220000", "END:VEVENT",
	"BEGIN:VEVENT", "UID:serie", "DTSTAMP:20261101T000000Z", "SUMMARY:Torneo",
	"RECURRENCE-ID;TZID=Europe/Madrid:20261119T190000",
	"DTSTART;TZID=Europe/Madrid:20261119T190000", "DTEND;TZID=Europe/Madrid:20261119T200000", "END:VEVENT",
}

// Al quitar la repetición queda un solo evento: las veces que se habían cambiado
// una a una se van con la serie, en la agenda y en lo que baja al móvil.
func TestRemovingRepeatDropsChangedDays(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-11-01 09:00")
	ctx := context.Background()
	id := p.putEvent(weeklyWithChanges...)
	titles := func() string {
		t.Helper()
		items, err := p.svc.agenda(ctx, "ana", at("2026-11-01 00:00"), at("2026-11-30 00:00"))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range items {
			out = append(out, it.Title)
		}
		return strings.Join(out, ",")
	}
	if got := titles(); got != "Pádel,Pádel tarde,Torneo,Pádel" {
		t.Fatalf("la serie: %s", got)
	}
	// Cambiar otra cosa no toca las veces cambiadas.
	if _, err := p.svc.update(ctx, "ana", id, eventInput{Location: ptr("Club")}); err != nil {
		t.Fatal(err)
	}
	if got := titles(); got != "Pádel,Pádel tarde,Torneo,Pádel" {
		t.Fatalf("al cambiar el lugar: %s", got)
	}
	// Como lo hace la web: el desplegable «Se repite» a «No se repite».
	page := "/evento/" + itoa(int(id))
	p.save(page, page, map[string]string{"repetir": ""})
	if got := titles(); got != "Pádel" {
		t.Fatalf("tras quitar la repetición: %s", got)
	}
	data := p.getEvent()
	if strings.Contains(data, "RECURRENCE-ID") || strings.Contains(data, "Torneo") || !strings.Contains(data, "X-MOVIL:se queda") {
		t.Fatalf("al móvil:\n%s", data)
	}
}

// Una invitación a días sueltos de la serie de otro no trae la serie: solo veces
// cambiadas. Ahí no hay repetición que quitar y no se pierde ninguna.
func TestInvitedDaysAreKept(t *testing.T) {
	cal := mustCal(t, ics(weeklyWithChanges[9:]...))
	if err := applyInput(cal, eventInput{Repeat: ptr("")}, at("2026-11-01 09:00")); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range cal.Children {
		if c.Name == ical.CompEvent {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("quedan %d días", n)
	}
}

// Borrar por CalDAV o CardDAV con If-Match solo borra si nadie lo ha cambiado:
// si no, el móvil se llevaría por delante un cambio hecho en la web.
func TestDAVDeleteIfMatch(t *testing.T) {
	p := newPhoneAndWeb(t, "2026-11-01 09:00")
	send := func(method, path, ctype, ifMatch, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-Auth-User", "ana")
		r.Header.Set("X-Auth-Role", "usuario")
		if ctype != "" {
			r.Header.Set("Content-Type", ctype)
		}
		if ifMatch != "" {
			r.Header.Set("If-Match", ifMatch)
		}
		rec := httptest.NewRecorder()
		p.mux.ServeHTTP(rec, r)
		return rec
	}
	event := func(title string) string {
		return ics("BEGIN:VEVENT", "UID:b", "DTSTAMP:20261101T000000Z", "SUMMARY:"+title, "DTSTART:20261105T090000Z", "END:VEVENT")
	}
	card := func(name string) string {
		return strings.Join([]string{"BEGIN:VCARD", "VERSION:3.0", "UID:k", "FN:" + name, "N:;" + name + ";;;", "END:VCARD", ""}, "\r\n")
	}
	for _, tc := range []struct {
		name, path, ctype string
		body              func(string) string
	}{
		{"evento", "/dav/ana/calendarios/personal/b.ics", "text/calendar", event},
		{"contacto", "/dav/ana/contactos/contactos/k.vcf", "text/vcard", card},
	} {
		t.Run(tc.name, func(t *testing.T) {
			put := func(v string) string {
				t.Helper()
				if rec := send("PUT", tc.path, tc.ctype, "", tc.body(v)); rec.Code >= 300 {
					t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
				}
				etag := send("GET", tc.path, "", "", "").Header().Get("ETag")
				if !strings.HasPrefix(etag, `"`) {
					t.Fatalf("etag %q", etag)
				}
				return etag
			}
			del := func(ifMatch string, want int) {
				t.Helper()
				if rec := send("DELETE", tc.path, "", ifMatch, ""); rec.Code != want {
					t.Fatalf("DELETE con If-Match %q: %d %s, quería %d", ifMatch, rec.Code, rec.Body, want)
				}
			}
			old := put("Uno")
			now := put("Dos") // cambiado mientras tanto
			for _, bad := range []string{old, `"otra"`, old + ", " + `"x"`, `"`, `""`} {
				del(bad, http.StatusPreconditionFailed)
			}
			if rec := send("GET", tc.path, "", "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Dos") {
				t.Fatalf("no ha quedado como estaba: %d %s", rec.Code, rec.Body)
			}
			del(now, http.StatusNoContent)
			del(now, http.StatusNotFound) // ya no está
			put("Tres")
			del("*", http.StatusNoContent)
			put("Cuatro")
			del("", http.StatusNoContent) // sin condición, como hasta ahora
			del("W/"+put("Cinco"), http.StatusNoContent)
		})
	}
}
