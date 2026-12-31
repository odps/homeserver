package agenda

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"homeserver/platform/apptest"
	"homeserver/platform/netguard"
)

// ask hace una petición a la app con la identidad que pondría la pasarela.
func ask(t *testing.T, svc *service, user, method, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Header.Set("X-Auth-User", user)
	r.Header.Set("X-Auth-Role", "usuario")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	webMux(t, svc, newDAV(svc.store, svc.log)).ServeHTTP(rec, r)
	return rec
}

// logTo manda el log del servicio a un búfer.
func logTo(svc *service) *bytes.Buffer {
	var buf bytes.Buffer
	svc.log = slog.New(slog.NewTextHandler(&buf, nil))
	svc.mail.log = svc.log
	return &buf
}

// Entregar los avisos los gasta: solo por POST. Un GET (una precarga, un
// enlace en otra página) no cambia nada.
func TestNoticesOnlyByPost(t *testing.T) {
	svc := newTestService(t)
	// De madrugada: a la hora del resumen, el segundo POST lo trae. Y hoy: la base descarta,
	// con su reloj, los avisos de hace más de un día.
	y, m, d := time.Now().In(madrid).Date()
	now := time.Date(y, m, d, 3, 0, 0, 0, madrid)
	svc.now = func() time.Time { return now }
	ctx := context.Background()
	svc.store.ensureUser(ctx, "ana")
	if err := svc.store.addNotice(ctx, "ana", "recordatorio", "Recordatorio: Dentista", "", now); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"ana", "nueva"} {
		for _, method := range []string{"GET", "HEAD"} {
			if rec := ask(t, svc, user, method, "/api/avisos", nil); rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST" {
				t.Fatalf("%s: %d %q", method, rec.Code, rec.Header().Get("Allow"))
			}
		}
	}
	var pending, users int
	svc.store.db.QueryRow(ctx, `SELECT count(*) FROM notices WHERE delivered_at IS NULL`).Scan(&pending)
	svc.store.db.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users)
	if pending != 1 || users != 1 {
		t.Fatalf("el GET ha cambiado algo: %d avisos pendientes, %d cuentas", pending, users)
	}
	var list []notice
	rec := ask(t, svc, "ana", "POST", "/api/avisos", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != 200 || len(list) != 1 || list[0].Text != "Recordatorio: Dentista" {
		t.Fatalf("POST: %d %s", rec.Code, rec.Body)
	}
	if rec := ask(t, svc, "ana", "POST", "/api/avisos", nil); strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("segundo POST: %s", rec.Body)
	}
}

// El servidor de correo lo elige la persona: no puede servir para tantear el
// propio móvil ni la red de casa.
func TestMailServerOutsideOnly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if c, err := netguard.Dialer(5*time.Second).Dial("tcp", ln.Addr().String()); !errors.Is(err, netguard.ErrBlocked) {
		if err == nil {
			c.Close()
		}
		t.Fatalf("conecta con un puerto abierto del propio equipo: %v", err)
	}

	svc := newTestService(t)
	logs := logTo(svc)
	ctx := context.Background()
	acct := func(host string, port int) mailAccount {
		return mailAccount{Owner: "ana", Kind: "imap", Address: "ana@example.com", Username: "ana@example.com", Host: host, Port: port,
			Secret: svc.mail.seal.seal("clave-app")}
	}
	// El mismo error, sea la dirección que sea.
	for _, host := range []string{"127.0.0.1", "::1", "10.0.0.1", "100.101.102.103", "localhost", "no-existe.invalid"} {
		if err := svc.mail.testLogin(ctx, acct(host, 993)); err == nil || err.Error() != noMailServer {
			t.Errorf("%s: %v", host, err)
		}
	}
	// Y si contesta algo que no es IMAP.
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("SSH-2.0-OpenSSH_9.9\r\n"))
			c.Close()
		}
	}()
	dial := svc.mail.dial
	svc.mail.dial = func(mailAccount) (*imapclient.Client, error) { return imapclient.DialInsecure(ln.Addr().String(), nil) }
	if err := svc.mail.testLogin(ctx, acct("127.0.0.1", 993)); err == nil || err.Error() != noMailServer {
		t.Errorf("no es IMAP: %v", err)
	}
	svc.mail.dial = dial
	// Otro puerto: ni se intenta, y se dice por qué.
	for _, port := range []int{143, 22, 5432, 0} {
		if err := svc.mail.testLogin(ctx, acct("127.0.0.1", port)); err == nil || err.Error() != portMessage {
			t.Errorf("puerto %d: %v", port, err)
		}
	}
	// Las cuentas de siempre van por el 993.
	if p := imapPresets["gmail"]; p.Port != imapPort {
		t.Errorf("Gmail: %+v", p)
	}

	// En la web: ni se guarda la cuenta ni se cuenta el motivo.
	rec := ask(t, svc, "ana", "POST", "/cuentas", url.Values{"tipo": {"imap"}, "direccion": {"ana@example.com"}, "clave": {"x"}, "servidor": {"127.0.0.1"}, "puerto": {"22"}})
	if !strings.Contains(rec.Body.String(), noMailServer) {
		t.Fatalf("no dice el error:\n%s", rec.Body)
	}
	if l, _ := svc.store.accounts(ctx, "ana"); len(l) != 0 {
		t.Fatalf("ha guardado la cuenta: %+v", l)
	}
	if s := logs.String(); !strings.Contains(s, "dirección de la red local") || strings.Contains(s, "example.com") {
		t.Fatalf("log: %s", s)
	}
}

// Una cuenta de antes con otro puerto no se borra: Ajustes dice qué hacer.
func TestOldPortExplained(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	svc.store.ensureUser(ctx, "ana")
	for _, a := range []mailAccount{{Address: "vieja@example.com", Port: 143}, {Address: "buena@example.com", Port: 993}} {
		a.Owner, a.Kind, a.Host, a.Username, a.Secret = "ana", "imap", "imap.example.com", a.Address, svc.mail.seal.seal("x")
		if _, err := svc.store.addAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if body := ask(t, svc, "ana", "GET", "/ajustes", nil).Body.String(); strings.Count(body, portMessage) != 1 {
		t.Fatalf("Ajustes no explica lo del puerto:\n%s", body)
	}
	list, _ := svc.store.accounts(ctx, "ana")
	if _, err := svc.mail.syncAccount(ctx, list[0]); err == nil || err.Error() != portMessage {
		t.Fatalf("sincronizar: %v", err)
	}
	if a, err := svc.store.account(ctx, "ana", list[0].ID); err != nil || a.Error != portMessage {
		t.Fatalf("la cuenta: %+v %v", a, err)
	}
}

// La IA del resumen empieza apagada en las cuentas nuevas; quien ya usaba la
// app sigue como estaba, lo tuviera guardado o no.
func TestSummaryAIOffForNewUsers(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	raw := func(user, prefs string) {
		if _, err := svc.store.db.Exec(ctx, `INSERT INTO users (username, prefs_sealed) VALUES ($1, $2)`, user, svc.store.box.Seal(sealPrefs, []byte(prefs))); err != nil {
			t.Fatal(err)
		}
	}
	raw("implicita", `{"summary_on": true, "summary_at": "07:45"}`)
	raw("encendida", `{"summary_on": true, "summary_at": "07:45", "summary_ai": true}`)
	raw("apagada", `{"summary_on": true, "summary_at": "07:45", "summary_ai": false}`)

	var asked atomic.Int32
	svc.summarizer = func(context.Context, string) (string, error) { asked.Add(1); return "• Nada urgente", nil }
	now := time.Date(2026, 11, 5, 8, 0, 0, 0, madrid)
	svc.now = func() time.Time { return now }
	for i, c := range []struct {
		user string
		ai   bool
	}{{"nueva", false}, {"implicita", true}, {"encendida", true}, {"apagada", false}} {
		if err := svc.store.ensureUser(ctx, c.user); err != nil {
			t.Fatal(err)
		}
		if p, err := svc.store.prefs(ctx, c.user); err != nil || p.SummaryAI != c.ai || !p.SummaryOn {
			t.Errorf("%s: %+v %v", c.user, p, err)
		}
		acct, err := svc.store.addAccount(ctx, mailAccount{Owner: c.user, Kind: "imap", Address: c.user + "@example.com", Host: "h", Port: 993, Secret: []byte("x")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.store.saveMessage(ctx, message{AccountID: acct, UID: 1, Date: now.Add(-time.Hour), FromAddr: "luis@example.com", Subject: "Cena", Category: catPersonal}); err != nil {
			t.Fatal(err)
		}
		asked.Store(0)
		svc.dueSummary(ctx, c.user)
		var text string
		for try := 0; try < 100 && text == ""; try++ {
			time.Sleep(20 * time.Millisecond)
			if l, _ := svc.store.takeNotices(ctx, c.user, now); len(l) > 0 {
				text = l[0].Text
			}
		}
		if !strings.Contains(text, "Cena") || (asked.Load() == 1) != c.ai || strings.Contains(text, "Nada urgente") != c.ai {
			t.Errorf("caso %d, %s: %d llamadas a la IA\n%s", i, c.user, asked.Load(), text)
		}
	}
}

// Un fallo de la base no enseña su texto en ninguna página ni al móvil, y en
// el log no queda nada de la persona.
func TestErrorsWithoutInternals(t *testing.T) {
	svc := newTestService(t)
	logs := logTo(svc)
	ctx := context.Background()
	svc.store.ensureUser(ctx, "canario")
	for _, table := range []string{"objects", "contacts", "messages", "shipments", "notices", "mail_accounts", "collections"} {
		if _, err := svc.store.db.Exec(ctx, `ALTER TABLE `+table+` RENAME TO `+table+`_roto`); err != nil {
			t.Fatal(err)
		}
	}
	shown := 0
	for _, c := range []struct{ method, path string }{
		{"GET", "/"}, {"GET", "/evento/1"}, {"POST", "/evento"}, {"POST", "/evento/1"}, {"POST", "/evento/1/borrar"}, {"GET", "/tareas"},
		{"GET", "/rutinas"}, {"POST", "/rutinas"}, {"POST", "/tareas/1/hecha"}, {"GET", "/contactos"}, {"POST", "/contactos"}, {"GET", "/contactos/1"},
		{"POST", "/contactos/1"}, {"POST", "/contactos/1/borrar"}, {"GET", "/correo?q=Zurbano"}, {"GET", "/correo/1"}, {"POST", "/correo/1/borrador"},
		{"POST", "/correo/1/remitente"}, {"POST", "/ajustes/correo"}, {"POST", "/correo/sincronizar"}, {"GET", "/envios"}, {"POST", "/envios/1/quitar"},
		{"GET", "/ajustes"}, {"POST", "/cuentas/1/borrar"}, {"POST", "/api/avisos"}, {"GET", "/api/resumen/texto"},
		{"GET", "/dav/canario/calendarios/personal/x.ics"}, {"DELETE", "/dav/canario/calendarios/personal/x.ics"},
		{"GET", "/dav/canario/contactos/contactos/x.vcf"}, {"DELETE", "/dav/canario/contactos/contactos/x.vcf"},
		{"PROPFIND", "/dav/canario/calendarios/personal/"}, {"PROPFIND", "/dav/canario/contactos/contactos/"},
	} {
		rec := ask(t, svc, "canario", c.method, c.path, url.Values{"titulo": {"Dentista Zurbano"}, "fecha": {"2026-11-05"}, "hora": {"10:00"}, "nombre": {"Zurbano"},
			"dias": {"lunes"}, "inicio": {"10:00"}, "fin": {"11:00"}, "importantes": {"zurbano.es"}, "texto": {"hola"}})
		for _, bad := range []string{"SQLSTATE", "relation", "ERROR:", "does not exist"} {
			if strings.Contains(rec.Body.String(), bad) {
				t.Errorf("%s %s enseña el error de la base (%s):\n%s", c.method, c.path, bad, rec.Body)
				break
			}
		}
		if strings.Contains(rec.Body.String(), genericError) {
			shown++
		}
	}
	if shown < 24 {
		t.Errorf("solo %d respuestas dicen que ha fallado", shown)
	}
	s := logs.String()
	if !strings.Contains(s, "SQLSTATE 42P01") {
		t.Errorf("el log no dice qué ha pasado:\n%s", s)
	}
	for _, bad := range []string{"canario", "Zurbano", "zurbano"} {
		if strings.Contains(s, bad) {
			t.Errorf("el log lleva %q:\n%s", bad, s)
		}
	}
}

// Tampoco en las tools: el asistente recibe una frase y en el log queda solo el tipo.
func TestToolErrorsWithoutInternals(t *testing.T) {
	svc := newTestService(t)
	logs := &apptest.Log{}
	svc.log = slog.New(slog.NewTextHandler(logs, nil))
	env := testEnv(svc)
	addTools(env, svc)
	if _, err := newWeb(env, svc, newDAV(svc.store, svc.log)); err != nil {
		t.Fatal(err)
	}
	svc.store.ensureUser(context.Background(), "ana")
	sess := apptest.Session(t, env.MCP, "ana")
	if got := apptest.Call(t, sess, "agenda_crear_evento", map[string]any{"titulo": "", "inicio": "2026-11-05 10:00"}, nil); got != "error: falta el título" {
		t.Errorf("una validación: %q", got)
	}
	if got := apptest.Call(t, apptest.Session(t, env.MCP, ""), "tareas_ver", nil, nil); !strings.Contains(got, "no está asociado a ninguna persona") {
		t.Errorf("sin persona: %q", got)
	}
	apptest.BrokenDatabase(t, svc.store.db.(*pgxpool.Pool), apptest.Serve(t, env)+"/", env.MCP, logs)
}

// La clave del correo se crea una vez; una dañada no se sustituye por otra nueva.
func TestMailKey(t *testing.T) {
	dir := t.TempDir()
	first, err := loadSealer(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, err := loadSealer(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := again.open(first.seal("hola")); err != nil || got != "hola" {
		t.Fatalf("otra clave: %q %v", got, err)
	}
	path := filepath.Join(dir, "clave-correo")
	if err := os.WriteFile(path, []byte("corta"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSealer(dir); err == nil {
		t.Fatal("arranca con la clave dañada")
	}
	if b, _ := os.ReadFile(path); string(b) != "corta" {
		t.Fatal("ha escrito encima de la clave dañada")
	}
}

// El aviso va en la consulta, no detrás de la almohadilla, donde nadie lo leería.
func TestRulesSavedFlash(t *testing.T) {
	svc := newTestService(t)
	rec := ask(t, svc, "ana", "POST", "/ajustes/correo", url.Values{"importantes": {"luis@example.com"}})
	if to := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || to != "/ajustes?ok=clasificacion#clasificacion" {
		t.Fatalf("%d %s", rec.Code, to)
	}
	if body := ask(t, svc, "ana", "GET", "/ajustes?ok=clasificacion", nil).Body.String(); !strings.Contains(body, flashes["clasificacion"]) {
		t.Error("no sale el aviso")
	}
}

// Las validaciones, escritas para la persona, se siguen viendo.
func TestValidationStillShown(t *testing.T) {
	svc := newTestService(t)
	logs := logTo(svc)
	for _, c := range []struct {
		path, want string
		form       url.Values
	}{
		{"/evento", "falta el título", url.Values{"fecha": {"2026-11-05"}, "hora": {"10:00"}}},
		{"/evento", "fecha u hora de comienzo no válida", url.Values{"titulo": {"X"}, "fecha": {"ayer"}}},
		{"/contactos", "falta el nombre", url.Values{}},
		{"/rutinas", "faltan los días de la semana", url.Values{"titulo": {"X"}}},
		{"/ajustes/correo", "no es una dirección ni un dominio", url.Values{"importantes": {"pepe"}}},
	} {
		if body := ask(t, svc, "ana", "POST", c.path, c.form).Body.String(); !strings.Contains(body, c.want) {
			t.Errorf("%s: falta %q", c.path, c.want)
		}
	}
	if logs.Len() != 0 {
		t.Errorf("una validación no es para el log:\n%s", logs)
	}
}

func TestErrKindHasNoData(t *testing.T) {
	const secret = "ana@example.com"
	for _, c := range []struct {
		err  error
		want string
	}{
		{&pgconn.PgError{Code: "22007", Message: "invalid input: " + secret}, "base de datos: SQLSTATE 22007"},
		{&imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeAuthenticationFailed, Text: secret}, "IMAP NO AUTHENTICATIONFAILED"},
		{&imap.Error{Type: imap.StatusResponseTypeNo, Code: secret}, "IMAP NO ?"},
		{&net.DNSError{Err: "no such host", Name: secret}, "DNS"},
		{&net.OpError{Op: "dial", Err: errors.New(secret)}, "red: dial"},
		{fmt.Errorf("leer %s: %w", secret, context.DeadlineExceeded), "tiempo agotado"},
		{userErr("no hay ninguna cuenta %s", secret), "no hay ninguna cuenta %s"},
		{userCause(&statusError{"asistente", 503}, "x"), "x (HTTP 503)"},
		{fmt.Errorf("a: %w", errors.New(secret)), "*errors.errorString"},
	} {
		if got := errKind(c.err); got != c.want {
			t.Errorf("%T: %q, quiero %q", c.err, got, c.want)
		}
	}
	if got := publicError(fmt.Errorf("x: %w", errors.New(secret))); got != genericError {
		t.Errorf("publicError: %q", got)
	}
}

// El correo que falla: el texto del servidor ni se guarda ni sale en el log.
func TestMailErrorsWithoutPersonalData(t *testing.T) {
	svc := newTestService(t)
	logs := logTo(svc)
	ctx := context.Background()
	svc.store.ensureUser(ctx, "ana")
	host, port, _ := imapServer(t)
	svc.mail.dial = func(mailAccount) (*imapclient.Client, error) {
		return imapclient.DialInsecure(net.JoinHostPort(host, itoa(port)), nil)
	}
	id, err := svc.store.addAccount(ctx, mailAccount{Owner: "ana", Kind: "imap", Address: "ana@example.com", Host: host, Port: 993, Username: "ana@example.com",
		Secret: svc.mail.seal.seal("mala")})
	if err != nil {
		t.Fatal(err)
	}
	svc.syncAll(ctx)
	a, _ := svc.store.account(ctx, "ana", id)
	if a.Error != "el servidor no acepta el usuario o la contraseña de aplicación" {
		t.Errorf("la cuenta guarda: %q", a.Error)
	}
	svc.mail.dial = func(mailAccount) (*imapclient.Client, error) { return nil, errors.New("dial tcp: imap.example.com") }
	body := ask(t, svc, "ana", "POST", "/correo/sincronizar", nil).Body.String()
	if !strings.Contains(body, "ana@example.com: "+noMailServer) || strings.Contains(body, "dial tcp") {
		t.Errorf("la página:\n%s", body)
	}
	if s := logs.String(); !strings.Contains(s, "IMAP NO") || strings.Contains(s, "example.com") || strings.Contains(s, "usuario=") {
		t.Errorf("log:\n%s", s)
	}

	// Microsoft: su código, sin la descripción.
	ms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":"invalid_client","error_description":"AADSTS7000218: ana@example.com needs client_secret. Trace ID: 1"}`))
	}))
	defer ms.Close()
	svc.mail.msAuth = ms.URL
	logs.Reset()
	body = ask(t, svc, "ana", "POST", "/cuentas/outlook", url.Values{"app_id": {"00000000-0000-0000-0000-000000000000"}}).Body.String()
	if !strings.Contains(body, "Microsoft no acepta la app") || !strings.Contains(body, "AADSTS7000218") || strings.Contains(body, "client_secret") {
		t.Errorf("la página:\n%s", body)
	}
	if s := logs.String(); !strings.Contains(s, "Microsoft invalid_client") || strings.Contains(s, "example.com") {
		t.Errorf("log:\n%s", s)
	}
}
