package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"homeserver/platform/dbtest"
	"homeserver/platform/identidad"
	"homeserver/platform/ops"
	"homeserver/platform/proxykey"
)

// El teléfono: lo que hará la app de Android, contra la pasarela y Gastos de verdad, cada una
// en su proceso y sin nada en medio que se haga pasar por ellas. Apunta sin cobertura, lo manda
// cuando puede, varias veces y con cortes, y se pone al día leyendo solo «changes».

// house es la pasarela con Gastos detrás.
type house struct {
	*testing.T
	base, addr string // la pasarela, y Gastos por dentro
	bin, srv   string
	list       string // lo que sirve hs serve
	gastos     *exec.Cmd
	db         *pgx.Conn
}

func newHouse(t *testing.T) *house {
	addr := freeAddr(t)
	h := &house{T: t, srv: t.TempDir(), addr: freeAddr(t), base: "http://" + addr, bin: release(t, "v20260101.000000-abcdef0", "gateway")}
	dsn := byAddress(t, dbtest.Database(t, "gastos"))
	put := func(path, text string) {
		t.Helper()
		path = filepath.Join(h.srv, filepath.FromSlash(path))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	_, port, _ := net.SplitHostPort(h.addr)
	h.list = "gastos:" + port
	put("env/gastos.env", "DATABASE_URL='"+dsn+"'\n")
	put("current/apps.json", `{"apps":[{"name":"gastos","port":`+port+`,"title":"Gastos"}]}`)
	put("data/gastos/.keep", "")
	// Cuentas sin contraseña que valga: aquí solo se entra con tokens.
	put("state/gateway-users.json", `{
		"ana": {"name":"Ana","hash":"-","apps":["gastos"],"role":"usuario","created":"2026-01-01T00:00:00Z"},
		"eva": {"name":"Eva","hash":"-","apps":["gastos"],"role":"usuario","created":"2026-01-01T00:00:00Z"},
		"luz": {"name":"Luz","hash":"-","apps":["gastos"],"role":"usuario","created":"2026-01-01T00:00:00Z","disabled":true}}`)
	if _, err := proxykey.Ensure(filepath.Join(h.srv, "env", proxykey.File)); err != nil {
		t.Fatal(err)
	}
	var err error
	if h.db, err = pgx.Connect(t.Context(), dsn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.db.Close(context.Background()) })
	h.exec(`SET search_path TO gastos`)

	h.run(h.command("gateway", "HS_TEST=hs", "GATEWAY_ADDR="+addr, "GATEWAY_PASSWORD_HASH=-", "APPS_FILE="+filepath.Join(h.srv, "current", "apps.json")))
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if resp, err := http.Get(h.base + "/health"); err == nil {
			resp.Body.Close()
			break
		} else if time.Now().After(end) {
			t.Fatal(err)
		}
	}
	h.start()
	return h
}

func (h *house) command(name string, env ...string) *exec.Cmd {
	cmd := exec.Command(filepath.Join(h.bin, name))
	cmd.Env = append(append(os.Environ(), "SRV_DIR="+h.srv, "HS_DEV=", "TELEGRAM_BOT_TOKEN="), env...)
	return cmd
}

// run lo arranca, y lo mata al acabar la prueba.
func (h *house) run(cmd *exec.Cmd) {
	h.Helper()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		h.Fatal(err)
	}
	h.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
		if h.Failed() {
			h.Logf("%s:\n%s", cmd.Args[0], &out)
		}
		for _, secret := range []string{"Bearer", "Cena", "Taxi", "cursor"} {
			if strings.Contains(out.String(), secret) {
				h.Errorf("%s apunta %q en su registro", filepath.Base(cmd.Args[0]), secret)
			}
		}
	})
}

// start arranca Gastos y espera a que atienda.
func (h *house) start() {
	h.Helper()
	h.gastos = h.command("hs", "HS_TEST=unidad", "HS_GATEWAY_URL="+h.base, proxykey.EnvFile+"="+filepath.Join(h.srv, "env", proxykey.File))
	h.gastos.Args = append(h.gastos.Args, "serve", "--env-dir="+filepath.Join(h.srv, "env"), "--data-dir="+filepath.Join(h.srv, "data"), "--apps="+h.list)
	h.run(h.gastos)
	waitHealth(h.T, h.addr)
}

// kill lo mata sin avisar, como hace Android.
func (h *house) kill() {
	h.gastos.Process.Kill()
	h.gastos.Wait()
}

func (h *house) token(name, user string) string {
	h.Helper()
	cmd := h.command("gateway", "HS_TEST=hs")
	cmd.Args = append(cmd.Args, "token", "new", name, "gastos", "1", user)
	out, err := cmd.Output()
	lines := strings.Fields(string(out))
	if err != nil || len(lines) == 0 {
		h.Fatalf("token: %v %s", err, out)
	}
	return lines[len(lines)-1]
}

func (h *house) exec(sql string) {
	h.Helper()
	if _, err := h.db.Exec(h.Context(), sql); err != nil {
		h.Fatal(err)
	}
}

func (h *house) count(sql string) (n int) {
	h.Helper()
	if err := h.db.QueryRow(h.Context(), sql).Scan(&n); err != nil {
		h.Fatal(err)
	}
	return n
}

type movement struct {
	ID          string `json:"id"`
	Rev         int64  `json:"rev"`
	Day         string `json:"day"`
	Kind        string `json:"kind"`
	AmountCents int64  `json:"amount_cents"`
	Concept     string `json:"concept"`
}

// phone es un aparato: su token y lo que guarda, que solo sale de «changes».
type phone struct {
	*house
	tokens []string // más de uno solo para no llegar al límite por minuto de cada uno
	turn   atomic.Int32
	since  string
	rows   map[string]string // «entidad id» → su JSON
}

func (h *house) phone(name, user string, tokens int) *phone {
	p := &phone{house: h, rows: map[string]string{}}
	for i := range tokens {
		p.tokens = append(p.tokens, h.token(fmt.Sprint(name, i), user))
	}
	return p
}

type answer struct {
	code int
	body string
	head http.Header
}

func (a answer) into(t testing.TB, out any) {
	t.Helper()
	if a.code != http.StatusOK {
		t.Fatalf("%d %s", a.code, a.body)
	}
	if err := json.Unmarshal([]byte(a.body), out); err != nil {
		t.Fatal(err)
	}
}

// send manda algo una vez. head son pares de nombre y valor.
func (p *phone) send(ctx context.Context, path, body string, head ...string) (answer, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", p.base+path, strings.NewReader(body))
	if err != nil {
		return answer{}, err
	}
	req.Header.Set("Authorization", "Bearer "+p.tokens[int(p.turn.Add(1))%len(p.tokens)])
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(head); i += 2 {
		req.Header.Set(head[i], head[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return answer{resp.StatusCode, string(b), resp.Header}, err
}

func (p *phone) op(op string, body any, head ...string) answer {
	p.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		p.Fatal(err)
	}
	a, err := p.send(p.Context(), "/api/v1/gastos/"+op, string(b), append([]string{"Idempotency-Key", rand.Text()}, head...)...)
	if err != nil {
		p.Fatal(err)
	}
	return a
}

type in = map[string]any

// sync se pone al día. reset es que tiene que tirar lo que guarda y empezar otra vez.
func (p *phone) sync() (reset bool) {
	p.Helper()
	for {
		body := in{"limit": 7}
		if p.since != "" {
			body["since"] = p.since
		}
		var out struct {
			Changes []struct {
				Entity, ID, Op string
				Data           json.RawMessage
			}
			Next        string
			More, Reset bool
		}
		p.op("changes", body).into(p, &out)
		if out.Reset {
			p.since, p.rows, reset = "", map[string]string{}, true
			continue
		}
		for _, c := range out.Changes {
			if c.Op == "delete" {
				delete(p.rows, c.Entity+" "+c.ID)
			} else {
				p.rows[c.Entity+" "+c.ID] = string(c.Data)
			}
		}
		if p.since = out.Next; !out.More {
			return reset
		}
	}
}

// movements son los que guarda, por id.
func (p *phone) movements() map[string]movement {
	p.Helper()
	out := map[string]movement{}
	for k, v := range p.rows {
		if id, ok := strings.CutPrefix(k, "movement "); ok {
			var m movement
			if err := json.Unmarshal([]byte(v), &m); err != nil {
				p.Fatal(err)
			}
			out[id] = m
		}
	}
	return out
}

// listed son los que enseña la lista de ese mes.
func (p *phone) listed(month string) map[string]movement {
	p.Helper()
	out, cursor := map[string]movement{}, ""
	for {
		body := in{"month": month, "limit": 50}
		if cursor != "" {
			body["cursor"] = cursor
		}
		var page struct {
			Items []movement
			Next  string `json:"next_cursor"`
		}
		p.op("movement.list", body).into(p, &page)
		for _, m := range page.Items {
			out[m.ID] = m
		}
		if cursor = page.Next; cursor == "" {
			return out
		}
	}
}

// tool llama a una tool, como el asistente.
func (p *phone) tool(name string, args in) string {
	p.Helper()
	b, _ := json.Marshal(in{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": in{"name": name, "arguments": args}})
	a, err := p.send(p.Context(), "/gastos/mcp", string(b), "Accept", "application/json, text/event-stream", "Mcp-Protocol-Version", "2025-06-18")
	if err != nil || a.code != http.StatusOK || !strings.Contains(a.body, `"result"`) {
		p.Fatalf("%s: %v %d %s", name, err, a.code, a.body)
	}
	return a.body
}

// askDelete pide borrar un movimiento al asistente, que pregunta. Da el código del botón.
func (p *phone) askDelete(id string) string {
	p.Helper()
	out := p.tool("gastos_borrar", in{"id": id})
	_, code, _ := strings.Cut(out, `"homeserver/confirm":{"id":"`)
	code, _, _ = strings.Cut(code, `"`)
	if code == "" || !strings.Contains(out, `"isError":true`) {
		p.Fatalf("la tool borra sin preguntar: %s", out)
	}
	return code
}

// press es el programa del asistente cuando la persona pulsa el botón.
func (h *house) press(user, id string) (int, string) {
	h.Helper()
	key, err := proxykey.Load(filepath.Join(h.srv, "env", proxykey.File))
	if err != nil {
		h.Fatal(err)
	}
	b, _ := json.Marshal(ops.ConfirmRequest{User: user, ID: id})
	req, _ := http.NewRequestWithContext(h.Context(), "POST", "http://"+h.addr+ops.ConfirmPath, bytes.NewReader(b))
	req.Header.Set(proxykey.Header, key)
	req.Header.Set(identidad.HeaderInterna, identidad.FirmaInterna(key, "asistente", "gastos", ops.ConfirmPath, time.Now()))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

func TestPhone(t *testing.T) {
	h := newHouse(t)
	const month = "2026-03"
	ana := h.phone("movil", "ana", 6)
	tablet := h.phone("tableta", "ana", 2)
	drawer := h.phone("cajon", "ana", 1) // se queda meses en un cajón
	eva := h.phone("de-eva", "eva", 2)

	// ---- Sin cobertura ----

	type draft struct {
		key, body string
		cents     int64
		id        string // lo que se le contestó
	}
	drafts, total := make([]*draft, 20), int64(0)
	for i := range drafts {
		cents := int64(101 + 7*i)
		total += cents
		drafts[i] = &draft{key: rand.Text(), cents: cents,
			body: fmt.Sprintf(`{"concept":"Cena %d","amount_cents":%d,"day":"%s-%02d"}`, i, cents, month, i+1)}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	replayed, lost, down := 0, 0, 0
	for _, d := range drafts {
		for range 2 { // dos envíos a la vez de lo mismo: la app y su tarea de fondo
			wg.Go(func() {
				for try := 0; ; try++ {
					ctx, cancel := t.Context(), context.CancelFunc(func() {})
					if try == 0 { // se corta en cualquier momento, también con la respuesta en camino
						ctx, cancel = context.WithTimeout(ctx, time.Duration(mrand.IntN(60))*time.Millisecond)
					}
					a, err := ana.send(ctx, "/api/v1/gastos/movement.create", d.body, "Idempotency-Key", d.key)
					cancel()
					mu.Lock()
					switch {
					case err != nil:
						lost++
					case a.code == http.StatusServiceUnavailable:
						down++
					case a.code != http.StatusOK:
						t.Errorf("%d %s", a.code, a.body)
						mu.Unlock()
						return
					case try == 1 && mrand.IntN(2) == 0:
						lost++ // se hizo, pero la respuesta no llegó
					default:
						var out struct{ Movement movement }
						a.into(t, &out)
						if d.id != "" && d.id != out.Movement.ID {
							t.Errorf("la misma clave contesta dos ids: %s y %s", d.id, out.Movement.ID)
						}
						d.id = out.Movement.ID
						if a.head.Get("Idempotent-Replayed") != "" {
							replayed++
						}
						mu.Unlock()
						return
					}
					mu.Unlock()
					time.Sleep(time.Duration(100*(try+1)) * time.Millisecond)
				}
			})
		}
	}
	time.Sleep(30 * time.Millisecond) // y en mitad de todo Android mata la app
	h.kill()
	h.start()
	wg.Wait()
	t.Logf("%d sin respuesta, %d con la app caída, %d repetidos", lost, down, replayed)
	if replayed == 0 {
		t.Error("ningún envío repetido: la prueba no prueba nada")
	}
	have := ana.listed(month)
	sum := int64(0)
	for _, m := range have {
		sum += m.AmountCents
	}
	if len(have) != 20 || sum != total {
		t.Errorf("%d movimientos que suman %d; quiero 20 y %d", len(have), sum, total)
	}
	for _, d := range drafts {
		if have[d.id].AmountCents != d.cents {
			t.Errorf("a %s se le contestó %s, y ese es %+v", d.body, d.id, have[d.id])
		}
	}

	// ---- Dos aparatos ----

	same := func(when string, p *phone, want map[string]movement) {
		t.Helper()
		if got := p.movements(); !maps.Equal(got, want) {
			t.Errorf("%s: con changes hay %d y en la lista %d, o no son iguales\n%v\n%v", when, len(got), len(want), got, want)
		}
	}
	if tablet.sync() || drawer.sync() {
		t.Error("al empezar no hay nada que tirar")
	}
	same("la tableta", tablet, have)
	same("el del cajón", drawer, have)

	// El móvil y la tableta cambian el mismo sin saberlo: gana el primero y el segundo ve lo que hay.
	first := have[drafts[0].id]
	edit := func(rev int64, concept string) in {
		return in{"id": first.ID, "if_rev": rev, "concept": concept, "amount_cents": first.AmountCents, "kind": "expense", "day": first.Day}
	}
	if a := ana.op("movement.update", edit(first.Rev, "Cena del móvil")); a.code != http.StatusOK {
		t.Fatalf("%d %s", a.code, a.body)
	}
	a := tablet.op("movement.update", edit(first.Rev, "Cena de la tableta"))
	var conflict struct {
		Error struct {
			Code    string
			Details struct{ Current movement }
		}
	}
	if json.Unmarshal([]byte(a.body), &conflict); a.code != http.StatusConflict || conflict.Error.Code != "conflict" || conflict.Error.Details.Current.Concept != "Cena del móvil" {
		t.Fatalf("pisa lo del otro o no lo enseña: %d %s", a.code, a.body)
	}
	if a := tablet.op("movement.update", edit(conflict.Error.Details.Current.Rev, "Cena de los dos")); a.code != http.StatusOK {
		t.Fatalf("tras ver lo que hay: %d %s", a.code, a.body)
	}
	// Uno lo borra y el otro lo cambia: ya no está, y no vuelve.
	gone := have[drafts[1].id]
	if a := ana.op("movement.delete", in{"id": gone.ID, "if_rev": gone.Rev}); a.code != http.StatusOK {
		t.Fatalf("%d %s", a.code, a.body)
	}
	if a := tablet.op("movement.update", in{"id": gone.ID, "if_rev": gone.Rev, "concept": "Taxi", "amount_cents": 1, "kind": "expense", "day": gone.Day}); a.code != http.StatusNotFound {
		t.Errorf("cambia uno borrado: %d %s", a.code, a.body)
	}
	have = ana.listed(month)
	if len(have) != 19 || have[first.ID].Concept != "Cena de los dos" {
		t.Errorf("%d movimientos; el de los dos: %+v", len(have), have[first.ID])
	}
	if tablet.sync() {
		t.Error("a quien va al día se le dice que empiece otra vez")
	}
	same("la tableta, tras cambiar y borrar", tablet, have)

	// ---- El del cajón ----

	// Las lápidas se tiran a los 90 días; lo hace la app al arrancar.
	h.exec(`UPDATE changes SET at = at - interval '91 days' WHERE deleted`)
	h.kill()
	h.start()
	for end := time.Now().Add(10 * time.Second); h.count(`SELECT count(*) FROM changes WHERE deleted`) > 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no se tiran las lápidas")
		}
	}
	if !drawer.sync() {
		t.Error("al del cajón no se le dice que empiece otra vez: se quedaría con el borrado")
	}
	same("el del cajón, tras empezar otra vez", drawer, have)
	if tablet.sync() {
		t.Error("a quien vio la lápida se le dice que empiece otra vez")
	}
	same("la tableta, tras tirar las lápidas", tablet, have)

	t.Run("OtraPersona", func(t *testing.T) { h.otherPerson(t, ana, eva, have[first.ID], month) })
	t.Run("LoQueNoVale", func(t *testing.T) { h.badRequests(t, ana, month) })

	// Al asistente se le pide borrar otro, y la persona pulsa el botón. Dos veces: es uno.
	other := have[drafts[2].id]
	id := ana.askDelete(other.ID)
	if got := ana.listed(month); !maps.Equal(got, have) {
		t.Errorf("solo con preguntar ya no son los mismos: %v", got)
	}
	for range 2 {
		if code, body := h.press("ana", id); code != http.StatusOK {
			t.Errorf("el botón: %d %s", code, body)
		}
	}
	if code, _ := h.press("eva", id); code != http.StatusNotFound {
		t.Errorf("el botón de ana, por eva: %d", code)
	}
	delete(have, other.ID)
	tablet.sync()
	same("la tableta, tras borrar con el asistente", tablet, have)

	// Nada de lo intentado ha cambiado nada más.
	if got := ana.listed(month); !maps.Equal(got, have) {
		t.Errorf("tras los intentos, %v; antes, %v", got, have)
	}
	if n := h.count(`SELECT count(*) FROM movements WHERE owner <> 'ana'`); n != 0 {
		t.Errorf("hay %d movimientos de otros", n)
	}
}

// otherPerson: quien no es ana no ve ni toca lo suyo por ninguna de las tres caras.
func (h *house) otherPerson(t *testing.T, ana, eva *phone, target movement, month string) {
	for op, body := range map[string]in{
		"movement.update": {"id": target.ID, "if_rev": target.Rev, "concept": "Taxi", "amount_cents": 1, "kind": "expense", "day": target.Day},
		"movement.delete": {"id": target.ID, "if_rev": target.Rev},
	} {
		// Con una identidad inventada en las cabeceras, que la pasarela tira.
		if a := eva.op(op, body, "X-Auth-User", "ana", "X-Auth-Role", "admin"); a.code != http.StatusNotFound || strings.Contains(a.body, target.Concept) {
			t.Errorf("%s: %d %s", op, a.code, a.body)
		}
	}
	if got := eva.listed(month); len(got) != 0 {
		t.Errorf("eva ve %v", got)
	}
	// Lo que lleva dentro de quién es: el cursor de la lista y el ETag.
	a := ana.op("movement.list", in{"month": month, "limit": 5})
	var page struct {
		Next string `json:"next_cursor"`
	}
	a.into(t, &page)
	if b := eva.op("movement.list", in{"month": month, "limit": 5, "cursor": page.Next}); b.code != http.StatusBadRequest {
		t.Errorf("con el cursor de ana: %d %s", b.code, b.body)
	}
	if b := eva.op("movement.list", in{"month": month, "limit": 5}, "If-None-Match", a.head.Get("ETag")); b.code != http.StatusOK || strings.Contains(b.body, "Cena") {
		t.Errorf("con el ETag de ana: %d %s", b.code, b.body)
	}
	if b := ana.op("movement.list", in{"month": month, "limit": 5}, "If-None-Match", a.head.Get("ETag")); b.code != http.StatusNotModified {
		t.Errorf("con el suyo: %d", b.code)
	}

	// La web y el asistente, por la misma puerta.
	if out := eva.tool("gastos_borrar", in{"id": target.ID}); !strings.Contains(out, `"isError":true`) || strings.Contains(out, target.Concept) || strings.Contains(out, "homeserver/confirm") {
		t.Errorf("la tool, de otra persona: %s", out)
	}
	if out := eva.tool("gastos_lista", in{"month": month}); strings.Contains(out, "Cena") {
		t.Errorf("la tool le enseña lo de ana: %s", out)
	}
	form := "id=" + target.ID + "&rev=" + fmt.Sprint(target.Rev)
	if b, err := eva.send(t.Context(), "/gastos/movimiento/borrar", form, "Content-Type", "application/x-www-form-urlencoded"); err != nil || strings.Contains(b.body, target.Concept) {
		t.Errorf("la web, de otra persona: %v %d %s", err, b.code, b.body)
	}
	// Ni ana puede confirmar sin el botón: el código es solo para el asistente.
	body := `{"user":"ana","id":"` + ana.askDelete(target.ID) + `"}`
	for _, path := range []string{"/gastos/interno/ops/confirmar", "/gastos/%69nterno/ops/confirmar", "/gastos//interno/ops/confirmar", "/api/v1/gastos/../../interno/ops/confirmar"} {
		if b, err := ana.send(t.Context(), path, body, "X-Internal", "asistente"); err != nil || b.code < 400 {
			t.Errorf("%s: %v %d %s", path, err, b.code, b.body)
		}
	}
	if n := h.count(`SELECT count(*) FROM confirmations WHERE done_at IS NOT NULL`); n != 0 {
		t.Error("se ha confirmado desde fuera")
	}
}

// badRequests: lo que manda quien quiere hacer daño, o un programa roto.
func (h *house) badRequests(t *testing.T, ana *phone, month string) {
	luz := h.phone("de-luz", "luz", 1)
	if a := luz.op("movement.list", in{}); a.code != http.StatusUnauthorized {
		t.Errorf("una cuenta desactivada: %d %s", a.code, a.body)
	}
	fake := &phone{house: h, tokens: []string{rand.Text()}}
	if a := fake.op("movement.list", in{}, "X-Auth-User", "ana"); a.code != http.StatusUnauthorized {
		t.Errorf("un token inventado: %d %s", a.code, a.body)
	}
	if b, err := ana.send(t.Context(), "/gastos/api/v1/movement.list", `{}`); err != nil || b.code != http.StatusNotFound {
		t.Errorf("por la otra ruta: %v %d", err, b.code)
	}
	const create = "/api/v1/gastos/movement.create"
	ok := `"concept":"Taxi","amount_cents":100`
	for name, c := range map[string]struct {
		body string
		want int
	}{
		"campo que no existe": {`{` + ok + `,"owner":"eva"}`, 400},
		"campo repetido":      {`{` + ok + `,"concept":"Otro"}`, 400},
		"importe con coma":    {`{"concept":"Taxi","amount_cents":1.5}`, 400},
		"importe enorme":      {`{"concept":"Taxi","amount_cents":99999999999999999999}`, 400},
		"dos cuerpos":         {`{` + ok + `}{` + ok + `}`, 400},
		"muy anidado":         {`{` + ok + `,"note":` + strings.Repeat("[", 20000) + strings.Repeat("]", 20000) + `}`, 400},
		"no es JSON":          {`concept=Taxi`, 400},
		"muy grande":          {`{` + ok + `,"note":"` + strings.Repeat("a", 70<<10) + `"}`, 413},
	} {
		b, err := ana.send(t.Context(), create, c.body, "Idempotency-Key", rand.Text())
		if err != nil || b.code != c.want || !strings.HasPrefix(b.body, `{"error":{"code":"`) {
			t.Errorf("%s: %v %d %.200s; quiero %d", name, err, b.code, b.body, c.want)
		}
	}
	var out struct {
		Next string `json:"next_cursor"`
	}
	ana.op("movement.list", in{"month": month, "limit": 5}).into(t, &out)
	flip := []byte(out.Next)
	flip[len(flip)/2] ^= 1
	for _, bad := range []string{string(flip), out.Next[:len(out.Next)-4], "x", "' OR 1=1 --"} {
		if a := ana.op("movement.list", in{"month": month, "limit": 5, "cursor": bad}); a.code != http.StatusBadRequest {
			t.Errorf("cursor cambiado %q: %d %s", bad, a.code, a.body)
		}
	}

	// Muchas claves seguidas: la pasarela lo corta, y a los demás aparatos no.
	greedy := h.phone("pesado", "eva", 1)
	codes := map[int]int{}
	for range 130 {
		a := greedy.op("movement.create", in{"concept": "", "amount_cents": 0})
		codes[a.code]++
		if a.code == http.StatusTooManyRequests && a.head.Get("Retry-After") == "" {
			t.Fatal("no dice cuánto esperar")
		}
	}
	if codes[400] != 120 || codes[429] != 10 || len(codes) != 2 {
		t.Errorf("130 seguidas: %v", codes)
	}
	if a := ana.op("movement.list", in{}); a.code != http.StatusOK {
		t.Errorf("a otra persona: %d", a.code)
	}
	if h.count(`SELECT count(*) FROM idempotency WHERE owner = 'eva'`) != 0 {
		t.Error("guarda claves de lo que no se hizo")
	}
}
