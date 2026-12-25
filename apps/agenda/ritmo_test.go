package agenda

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/jackc/pgx/v5/pgxpool"
)

// oneConn es el mismo pool con una sola conexión: quien pida otra mientras
// recorre unas filas o dentro de una transacción se queda esperando para
// siempre, y el test lo enseña. En producción hay dos.
func oneConn(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	cfg := pool.Config()
	cfg.MinConns, cfg.MinIdleConns, cfg.MaxConns = 0, 0, 1
	one, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(one.Close)
	return one
}

// La portada cuenta los no leídos sin descifrarlos: solo abre los cinco que
// enseña. Los demás, aquí, no se pueden descifrar.
func TestHomeCountsWithoutDecrypting(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	for _, owner := range []string{"ana", "luis"} {
		svc.store.ensureUser(ctx, owner)
		id, err := svc.store.addAccount(ctx, mailAccount{Owner: owner, Kind: "imap", Address: owner + "@example.com", Secret: []byte("x")})
		if err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 9; i++ {
			m := message{AccountID: id, UID: int64(i), Date: time.Now().Add(-time.Duration(i) * time.Hour), FromAddr: "x@example.com",
				Subject: fmt.Sprintf("Asunto %s %d", owner, i), Category: allCategories[i%len(allCategories)], Seen: i == 2}
			if i == 9 {
				m.Date = time.Now().AddDate(0, 0, -8) // de hace más de una semana
			}
			if _, err := svc.store.saveMessage(ctx, m); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := svc.store.db.Exec(ctx, `UPDATE messages SET sealed = '\x00' WHERE uid IN (2, 7, 8, 9)`); err != nil {
		t.Fatal(err)
	}
	body := ask(t, svc, "ana", "GET", "/", nil).Body.String()
	for _, want := range []string{"7 correos sin leer", "7 sin leer en total", "Asunto ana 1<", "Asunto ana 3<", "Asunto ana 6<"} {
		if !strings.Contains(body, want) {
			t.Errorf("a la portada le falta %q", want)
		}
	}
	for _, bad := range []string{"Asunto ana 2", "Asunto ana 7", "Asunto luis"} {
		if strings.Contains(body, bad) {
			t.Errorf("la portada enseña %q", bad)
		}
	}
	if body := ask(t, svc, "nueva", "GET", "/", nil).Body.String(); !strings.Contains(body, "Nada sin leer") {
		t.Error("sin correo, la portada no lo dice")
	}
}

// Una sincronización sin novedades no escribe la cuenta; la hora que se enseña
// es la buena, y los errores se guardan (y se quitan) en el momento.
func TestSyncWritesOnlyChanges(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	svc.store.ensureUser(ctx, "ana")
	host, port, _ := imapServer(t)
	down := false
	svc.mail.dial = func(a mailAccount) (*imapclient.Client, error) {
		if down {
			return nil, fmt.Errorf("sin red")
		}
		return imapclient.DialInsecure(net.JoinHostPort(a.Host, itoa(a.Port)), nil)
	}
	admin, err := imapclient.DialInsecure(net.JoinHostPort(host, itoa(port)), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if err := admin.Login("ana@example.com", "clave-app").Wait(); err != nil {
		t.Fatal(err)
	}
	mail := func(subject string) {
		appendMail(t, admin, "INBOX", "From: luis@example.com\nSubject: "+subject+"\nDate: "+time.Now().Format(time.RFC1123Z)+"\n\nHola.\n")
	}
	id, err := svc.store.addAccount(ctx, mailAccount{Owner: "ana", Kind: "imap", Address: "ana@example.com", Host: host, Port: port,
		Username: "ana@example.com", Secret: svc.mail.seal.seal("clave-app")})
	if err != nil {
		t.Fatal(err)
	}
	// row es la fila guardada; version cambia con cada escritura.
	row := func() (a mailAccount, version string) {
		t.Helper()
		a, err := svc.store.account(ctx, "ana", id)
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.store.db.QueryRow(ctx, `SELECT xmin::text || ' ' || ctid::text FROM mail_accounts WHERE id = $1`, id).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return a, version
	}
	sync := func(ok bool) (mailAccount, string) {
		t.Helper()
		a, _ := row()
		if _, err := svc.mail.syncAccount(ctx, a); (err == nil) != ok {
			t.Fatalf("sincronizar: %v", err)
		}
		return row()
	}
	aged := func(d time.Duration) string {
		t.Helper()
		if _, err := svc.store.db.Exec(ctx, `UPDATE mail_accounts SET synced_at = $1`, time.Now().Add(-d)); err != nil {
			t.Fatal(err)
		}
		_, v := row()
		return v
	}
	shown := func() accountView {
		t.Helper()
		l, err := (&web{svc: svc}).accounts(ctx, "ana")
		if err != nil || len(l) != 1 {
			t.Fatalf("cuentas: %+v %v", l, err)
		}
		return l[0]
	}

	mail("Uno")
	if a, _ := sync(true); a.SyncedAt == nil || a.LastUID != 1 || a.Drafts != "Drafts" {
		t.Fatalf("la primera no se guarda: %+v", a)
	}
	// Sin novedades: nada escrito, y se enseña la hora de verdad.
	v := aged(time.Hour)
	if a, now := sync(true); now != v || time.Since(*a.SyncedAt) < 50*time.Minute {
		t.Fatalf("ha escrito sin novedades: %s → %s", v, now)
	}
	if s := shown(); s.Synced != "ahora" {
		t.Fatalf("última sincronización: %q", s.Synced)
	}
	// Un correo nuevo sí se guarda.
	mail("Dos")
	if a, now := sync(true); now == v || a.LastUID != 2 || time.Since(*a.SyncedAt) > time.Minute {
		t.Fatalf("no guarda hasta dónde ha leído: %+v", a)
	}
	// El error, en el momento, con la última vez que fue bien; y una sola vez.
	v = aged(time.Hour)
	last, _ := svc.mail.synced.Load(id)
	down = true
	a, failed := sync(false)
	if failed == v || a.Error != noMailServer || a.SyncedAt.Sub(last.(time.Time)).Abs() > time.Second {
		t.Fatalf("error sin guardar: %+v", a)
	}
	if _, again := sync(false); again != failed {
		t.Fatal("reescribe el mismo error")
	}
	// Arreglado: se quita.
	down = false
	if a, _ := sync(true); a.Error != "" {
		t.Fatalf("el error sigue: %q", a.Error)
	}
	// Cada unas horas se escribe aunque no haya nada.
	v = aged(syncedEvery + time.Minute)
	if a, now := sync(true); now == v || time.Since(*a.SyncedAt) > time.Minute {
		t.Fatal("no refresca la hora guardada")
	}
	// Recién arrancada, vale la de la base.
	aged(2 * time.Hour)
	svc.mail.forget(id)
	if s := shown(); s.Synced != "hace 2 h" {
		t.Fatalf("tras arrancar: %q", s.Synced)
	}
}

func TestNextMail(t *testing.T) {
	for _, c := range []struct {
		last   string
		looked bool
		want   string
	}{
		{"2026-11-03 12:00", false, "2026-11-03 12:05"},
		{"2026-11-03 00:20", false, "2026-11-03 00:25"},
		{"2026-11-03 00:27", false, "2026-11-03 00:57"},
		{"2026-11-03 03:00", false, "2026-11-03 03:30"},
		{"2026-11-03 03:00", true, "2026-11-03 03:05"},
		{"2026-11-03 06:10", false, "2026-11-03 06:30"}, // no se salta el comienzo del día
		{"2026-11-03 06:28", false, "2026-11-03 06:33"},
		{"2026-10-25 02:10", false, "2026-10-25 02:40"}, // cambio de hora
	} {
		if got := nextMail(at(c.last), c.looked); !got.Equal(at(c.want)) {
			t.Errorf("tras %s (abierto: %v) toca %s, quería %s", c.last, c.looked, got.In(madrid).Format("2006-01-02 15:04"), c.want)
		}
	}
}

// De día, cada 5 minutos; de noche, cada 30, salvo que alguien abra el correo.
func TestMailLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &service{looked: make(chan struct{}, 1)}
		var mu sync.Mutex
		runs := 0
		ctx, cancel := context.WithCancel(context.Background())
		time.Sleep(time.Until(time.Date(2030, 1, 15, 12, 0, 0, 0, madrid)))
		done := make(chan struct{})
		go func() {
			s.mailLoop(ctx, func(context.Context) { mu.Lock(); runs++; mu.Unlock() })
			close(done)
		}()
		count := func(d time.Duration) int {
			time.Sleep(d)
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			n := runs
			runs = 0
			return n
		}
		if n := count(time.Hour - time.Second); n != 12 {
			t.Errorf("de día, %d veces en una hora", n)
		}
		s.mailOpened() // de día no cambia nada
		if n := count(time.Hour); n != 12 {
			t.Errorf("de día y mirándolo, %d veces en una hora", n)
		}
		count(time.Until(time.Date(2030, 1, 16, 1, 0, 0, 0, madrid)))
		if n := count(5 * time.Hour); n != 10 {
			t.Errorf("de noche, %d veces en cinco horas", n)
		}
		count(10 * time.Minute)
		s.mailOpened()
		s.mailOpened() // no bloquea
		if n := count(time.Second); n != 1 {
			t.Errorf("al abrirlo de noche, %d", n)
		}
		s.mailOpened()
		if n := count(time.Minute); n != 0 {
			t.Errorf("recién leído, %d", n)
		}
		if n := count(5 * time.Minute); n != 1 {
			t.Errorf("si se sigue mirando, %d", n)
		}
		cancel()
		<-done
	})
}

// fakeOutlook es un IMAP que solo sabe entrar con XOAUTH2 y los tokens de good.
func fakeOutlook(t *testing.T, good func(token string) bool) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	serve := func(c net.Conn) {
		defer c.Close()
		in := bufio.NewScanner(c)
		fmt.Fprint(c, "* OK [CAPABILITY IMAP4rev1 SASL-IR AUTH=XOAUTH2] hola\r\n")
		for in.Scan() {
			f := strings.Fields(in.Text())
			if len(f) < 2 {
				return
			}
			ok := true
			if strings.EqualFold(f[1], "AUTHENTICATE") {
				resp := ""
				if len(f) > 3 {
					resp = f[3]
				} else {
					fmt.Fprint(c, "+ \r\n")
					in.Scan()
					resp = in.Text()
				}
				b, _ := base64.StdEncoding.DecodeString(resp)
				_, token, _ := strings.Cut(string(b), "auth=Bearer ")
				ok = good(strings.Trim(token, "\x01"))
			}
			if ok {
				fmt.Fprint(c, f[0]+" OK hecho\r\n")
			} else {
				fmt.Fprint(c, f[0]+" NO [AUTHENTICATIONFAILED] no\r\n")
			}
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	return ln.Addr().String()
}

// El token de acceso de Outlook se reutiliza mientras vale: ni una petición a
// Microsoft ni un refresh token que guardar en cada vuelta.
func TestOutlookTokenReused(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	var mu sync.Mutex
	asked, revoked := 0, ""
	ms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if want := fmt.Sprintf("refresco-%d", asked); r.FormValue("refresh_token") != want {
			t.Errorf("refresh token %q, quería %q", r.FormValue("refresh_token"), want)
		}
		asked++
		json.NewEncoder(w).Encode(map[string]any{"access_token": fmt.Sprintf("acceso-%d", asked), "refresh_token": fmt.Sprintf("refresco-%d", asked), "expires_in": 3600})
	}))
	defer ms.Close()
	addr := fakeOutlook(t, func(token string) bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.HasPrefix(token, "acceso-") && token != revoked
	})
	svc.mail.msAuth = ms.URL
	svc.mail.dial = func(mailAccount) (*imapclient.Client, error) { return imapclient.DialInsecure(addr, nil) }
	a := mailAccount{ID: 7, Kind: "outlook", Username: "ana@example.com", OAuthClient: "app", Secret: svc.mail.seal.seal("refresco-0")}
	connect := func(requests int, rotates bool) {
		t.Helper()
		before := a.Secret
		c, err := svc.mail.connect(ctx, &a)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		mu.Lock()
		defer mu.Unlock()
		if asked != requests || (rotated(before, a.Secret) != nil) != rotates {
			t.Fatalf("%d peticiones a Microsoft, quería %d; secreto nuevo: %v", asked, requests, !rotates)
		}
	}
	connect(1, true)
	connect(1, false)
	connect(1, false)
	// Microsoft lo da por malo antes de su hora: se pide otro.
	mu.Lock()
	revoked = "acceso-1"
	mu.Unlock()
	connect(2, true)
	connect(2, false)
	// Caducado: también.
	svc.mail.access.Store(a.ID, msAccess{"acceso-2", time.Now().Add(-time.Second)})
	connect(3, true)
	// Probar una cuenta sin guardar no usa ni deja nada.
	b := a
	b.ID = 0
	if err := svc.mail.testLogin(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.mail.access.Load(int64(0)); ok {
		t.Fatal("guarda el token de una cuenta sin id")
	}
}
