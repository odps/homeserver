package asistente

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// panicky entra en pánico al preguntar al modelo por algo que lleve «explota».
type panicky struct {
	next http.RoundTripper
	hits chan struct{}
}

func (p panicky) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/chat/completions") && r.GetBody != nil {
		body, _ := r.GetBody()
		var req struct{ Messages []chatMessage }
		json.NewDecoder(body).Decode(&req)
		if strings.Contains(fmt.Sprint(req.Messages[len(req.Messages)-1].Content), "explota") {
			p.hits <- struct{}{}
			panic("a mitad de la respuesta")
		}
	}
	return p.next.RoundTrip(r)
}

// Un mensaje que hace entrar en pánico no deja a Talia muda: al arrancar otra vez la
// tarea se contesta el siguiente, el malo no se repite y no se queda «escribiendo…».
func TestPanicSkipsMessage(t *testing.T) {
	a, tgf, c := newTestAgent(t)
	answers := tgf.server(t)
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/getUpdates") {
			resp, err := http.Post(answers.URL+r.URL.Path, "application/json", r.Body)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			w.WriteHeader(resp.StatusCode)
			w.Write([]byte(`{"ok":true,"result":{}}`))
			return
		}
		var in struct{ Offset int64 }
		json.NewDecoder(r.Body).Decode(&in)
		var ups []map[string]any
		for id, text := range []string{1: "explota", 2: "hola"} {
			if id > 0 && int64(id) >= in.Offset {
				ups = append(ups, map[string]any{"update_id": id, "message": msg(42, text)})
			}
		}
		if len(ups) == 0 {
			select {
			case <-r.Context().Done():
			case <-time.After(50 * time.Millisecond):
			}
			ups = []map[string]any{}
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": ups})
	}))
	defer tg.Close()
	a.telegramAt = tg.URL
	hits := make(chan struct{}, 10)
	a.httpClient = &http.Client{Transport: panicky{http.DefaultTransport, hits}}
	a.model = "openai/gpt-oss-120b"

	ctx, cancel := context.WithCancel(context.Background())
	pctx, stop := context.WithCancel(ctx) // el de recibir, que se para antes
	var loop, typing sync.WaitGroup
	defer func() { cancel(); loop.Wait(); typing.Wait() }()
	a.once = func(_ string, f func(context.Context)) { typing.Go(func() { f(ctx) }) }
	a.loop = func(_ string, f func(context.Context)) { // como env.Go, sin la espera
		loop.Go(func() {
			for again := true; again; {
				func() {
					defer func() { again = recover() != nil }()
					f(pctx)
				}()
			}
		})
	}
	a.startPoll(pctx, c)
	// Los dos acabados: del malo se dice que ha fallado, y el otro se contesta.
	finished := func() (n int) {
		if err := a.store.db.QueryRow(ctx, `SELECT count(*) FROM turns WHERE finished_at IS NOT NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for end := time.Now().Add(20 * time.Second); finished() < 2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no contesta al mensaje siguiente")
		}
	}
	if len(hits) != 1 {
		t.Errorf("el mensaje malo se ha intentado %d veces", len(hits))
	}
	stop() // que no entre nadie más mientras se espera a los que quedan
	loop.Wait()
	done := make(chan struct{})
	go func() { typing.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("sigue «escribiendo…» después del pánico")
	}
}

// Al parar, lo que falla porque la app se para no llega al panel.
func TestStatusNotWrittenWhenStopping(t *testing.T) {
	a, _, _ := newTestAgent(t)
	ctx, cancel := context.WithCancel(context.Background())
	a.writeStatus(ctx, true)
	before, err := os.ReadFile(a.statusPath)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	a.refresh(ctx, true) // se corta: ni bot ni herramientas
	a.writeStatus(ctx, true)
	if after, _ := os.ReadFile(a.statusPath); string(after) != string(before) {
		t.Fatalf("ha escrito el estado al parar:\n%s", after)
	}
}

// Los programas de voz: los de la configuración o los de la carpeta de la app.
func TestVoicePrograms(t *testing.T) {
	set := map[string]string{"FFMPEG_BIN": "/x/ffmpeg", "WHISPER_BIN": "/x/whisper", "WHISPER_MODEL": "/x/modelo", "TTS_BIN": "/x/voz", "TTS_VOICE": "/x/voces/una", "TTS_SPEAKER": "7"}
	conf := func(key, def string) string {
		if v := set[key]; v != "" {
			return v
		}
		return def
	}
	v, s := newTranscriber("datos", conf), newSpeaker("datos", conf)
	if v.ffmpeg != "/x/ffmpeg" || v.whisper != "/x/whisper" || v.model != "/x/modelo" ||
		s.ffmpeg != "/x/ffmpeg" || s.bin != "/x/voz" || s.voiceDir != "/x/voces/una" || s.sid != 7 {
		t.Errorf("con la configuración: %+v %+v", v, s)
	}
	v, s = newTranscriber("datos", testConf("")), newSpeaker("datos", testConf(""))
	if got := strings.ReplaceAll(strings.Join([]string{v.whisper, v.model, v.tmp, s.bin, s.voiceDir, s.tmp}, " "), `\`, "/"); got !=
		"datos/whisper/whisper-cli datos/whisper/modelo.bin datos/tmp datos/voz/sherpa-onnx-offline-tts datos/voz/voz datos/tmp" {
		t.Errorf("sin configurar: %s", got)
	}
}
