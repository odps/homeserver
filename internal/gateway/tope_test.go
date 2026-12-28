package gateway

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// El tope de gasto al mes: con coma o con punto, siempre hay uno, y al lado va lo gastado.
func TestTopeDelMes(t *testing.T) {
	h := newHarness(t)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: noRedirect}
	h.login(t, c)
	s := h.g.sessions.list(time.Now())[0]
	path := h.g.assistantPath("claves.env")
	guardar := func(eur ...string) int {
		form := url.Values{"csrf": {s.CSRF}, "action": {"save"}, "daily_limit": {"200"}, "provider": {"openai"}, "llm_model": {"gpt-5.4-mini"}}
		if len(eur) > 0 {
			form["monthly_eur"] = eur
		}
		resp, err := c.PostForm(h.gw.URL+"/panel/asistente", form)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	pagina := func() string {
		resp, err := c.Get(h.gw.URL + "/panel/frag/asistente")
		if err != nil {
			t.Fatal(err)
		}
		return body(t, resp)
	}
	if p := pagina(); !strings.Contains(p, `name="monthly_eur"`) || !strings.Contains(p, `value="4,00"`) {
		t.Fatal("de fábrica no se ven 4,00 €")
	}
	for in, want := range map[string]string{"3,5": "3.50", "4.25": "4.25", " 10 € ": "10.00", "": "4.00"} {
		if st := guardar(in); st != http.StatusSeeOther || readEnvFile(path)["MONTHLY_EUR"] != want {
			t.Errorf("%q: %d %q", in, st, readEnvFile(path)["MONTHLY_EUR"])
		}
	}
	guardar("4.25")
	for _, malo := range []string{"0", "0,00", "0,05", "-3", "101", "1.000", "NaN", "1e2", "mucho", "4,5,6"} {
		if st := guardar(malo); st != http.StatusBadRequest {
			t.Errorf("%q: %d", malo, st)
		}
	}
	if st := guardar(); st != http.StatusSeeOther || readEnvFile(path)["MONTHLY_EUR"] != "4.25" {
		t.Errorf("sin el campo cambia: %d %v", st, readEnvFile(path)["MONTHLY_EUR"])
	}
	os.WriteFile(h.g.assistantPath("estado.json"), []byte(`{"updated_at":"`+time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano)+`","month_micros":1234567,"month_limit":4250000,"price_note":"No sé lo que cuesta."}`), 0o600)
	if p := pagina(); !strings.Contains(p, "este mes, 1,23 € de 4,25 €") || !strings.Contains(p, `value="4,25"`) || !strings.Contains(p, "No sé lo que cuesta.") {
		t.Errorf("la página: %s", p)
	}
}
