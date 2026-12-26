package series

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/url"
	"testing"
	"time"

	"homeserver/platform/apptest"
	"homeserver/platform/images"
)

func TestTVmazeClient(t *testing.T) {
	c := apptest.NewClock(testNow())
	f := newFakeTV(t)
	tv := newTestTV(f, c)
	ctx := context.Background()

	list, err := tv.search(ctx, "serie")
	if err != nil || len(list) != 3 {
		t.Fatalf("buscar: %+v %v", list, err)
	}
	if l := list[0]; l.TVmazeID != 1001 || l.Name != "Serie de Ejemplo" || l.Year != "2025" || l.Status != "Running" || l.Network != "Canal de Ejemplo" || !l.HasPoster {
		t.Fatalf("resultado: %+v", l)
	}
	if l := list[1]; l.Network != "Plataforma de Ejemplo" || l.HasPoster || l.Language != "Spanish" {
		t.Fatalf("resultado de plataforma: %+v", l)
	}
	if list, err := tv.search(ctx, "nada de nada"); err != nil || len(list) != 0 {
		t.Fatalf("sin resultados: %+v %v", list, err)
	}

	d, err := tv.show(ctx, 1001)
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "Serie de Ejemplo" || d.URL != "https://www.tvmaze.com/shows/1001/serie-de-ejemplo" || d.Runtime != 60 || d.Updated != 1790000000 ||
		d.Summary != "Una serie inventada para las pruebas & nada más. Segundo párrafo." || len(d.Genres) != 2 || d.Premiered != "2025-01-06" || d.Ended != "" {
		t.Fatalf("serie: %+v", d)
	}
	// Sin el especial, en orden.
	if len(d.Episodes) != 7 || d.Episodes[0].ID != 50001 || d.Episodes[3].ID != 50101 {
		t.Fatalf("capítulos: %+v", d.Episodes)
	}
	if _, ok := d.episode(50009); ok {
		t.Fatal("el especial no entra")
	}
	// Con hora: el instante de TVmaze; sin fecha: nada.
	e2, _ := d.find(2, 2)
	if !e2.At.Equal(time.Date(2026, 11, 9, 2, 0, 0, 0, time.UTC)) || e2.Date != "2026-11-08" {
		t.Fatalf("2x02: %+v", e2)
	}
	if e4, _ := d.find(2, 4); e4.Date != "" || !e4.At.IsZero() || !e4.day().IsZero() {
		t.Fatalf("2x04 sin fecha: %+v", e4)
	}
	d2, err := tv.show(ctx, 1002)
	if err != nil || d2.Runtime != 32 || d2.Image != "" || d2.Network != "Plataforma de Ejemplo" {
		t.Fatalf("serie de plataforma: %+v %v", d2, err)
	}
	// Sin hora (plataformas), solo la fecha: TVmaze pone un instante inventado.
	if e := d2.Episodes[2]; !e.At.IsZero() || e.Date != "2026-11-09" {
		t.Fatalf("sin hora: %+v", e)
	}
	if _, err := tv.show(ctx, 4040); !errors.Is(err, errNoMatch) {
		t.Fatalf("la que no existe: %v", err)
	}

	upd, err := tv.updates(ctx, "week")
	if err != nil || upd[1001] != 1790000000 || upd[999] != 1 {
		t.Fatalf("cambios: %v %v", upd, err)
	}

	// El cartel se vuelve a codificar en JPEG, más pequeño.
	img, err := tv.poster(ctx, f.URL+"/uploads/images/medium_portrait/1/1001.png")
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(img))
	if err != nil || format != "jpeg" || cfg.Height != posterMax || cfg.Width != 300*posterMax/420 {
		t.Fatalf("cartel: %s %+v %v", format, cfg, err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(img)); err != nil {
		t.Fatal(err)
	}
	// Solo de los carteles de TVmaze.
	for _, bad := range []string{"https://evil.example.com/x.png", "http://127.0.0.1:1/x.png", "file:///etc/passwd", f.URL + "@evil.example.com/x.png"} {
		if _, err := tv.poster(ctx, bad); err == nil {
			t.Errorf("acepta el cartel %q", bad)
		}
	}

	// Si se queja del límite, se espera sin insistir.
	f.mu.Lock()
	f.limited = true
	f.mu.Unlock()
	if _, err := tv.show(ctx, 1001); !errors.Is(err, errSourceWait) {
		t.Fatalf("429: %v", err)
	}
	n := f.count("/shows/1001")
	if _, err := tv.show(ctx, 1001); !errors.Is(err, errSourceWait) || f.count("/shows/1001") != n {
		t.Fatal("insiste tras un 429")
	}
	if _, msg, until := tv.status(); msg == "" || !until.After(c.Now()) {
		t.Fatalf("estado: %q %v", msg, until)
	}
	f.mu.Lock()
	f.limited = false
	f.mu.Unlock()
	c.Set(c.Now().Add(10 * time.Minute))
	if _, err := tv.show(ctx, 1001); err != nil {
		t.Fatalf("pasada la espera: %v", err)
	}
	if _, msg, _ := tv.status(); msg != "" {
		t.Fatalf("sigue con error: %q", msg)
	}
}

// TestAllowed comprueba los sitios a los que se puede conectar de verdad: la API, solo al
// suyo, y los carteles, solo al suyo.
func TestAllowed(t *testing.T) {
	tv := newTVmaze(defaultURLs)
	for raw, want := range map[string][2]bool{
		"https://api.tvmaze.com/shows/1":                       {true, false},
		"https://API.TVMAZE.COM/shows/1":                       {true, false},
		"https://static.tvmaze.com/uploads/images/a.jpg":       {false, true},
		"http://api.tvmaze.com/shows/1":                        {},
		"http://static.tvmaze.com/uploads/images/a.jpg":        {},
		"https://api.tvmaze.com.evil.example/x":                {},
		"https://evil.example/api.tvmaze.com":                  {},
		"https://www.tvmaze.com/shows/1":                       {},
		"https://user@api.tvmaze.com/x":                        {},
		"https://api.tvmaze.com:8443/x":                        {},
		"https://static.tvmaze.com.evil.example/uploads/a.jpg": {},
		"https://127.0.0.1/x":                                  {},
	} {
		u, _ := url.Parse(raw)
		if got := [2]bool{tv.api.Check(u) == nil, tv.images.Check(u) == nil}; got != want {
			t.Errorf("%s: %v", raw, got)
		}
	}
	if _, err := tv.poster(context.Background(), "https://api.tvmaze.com/x.jpg"); err == nil {
		t.Error("un cartel solo viene de static.tvmaze.com")
	}
}

func TestConvert(t *testing.T) {
	// Lo raro de TVmaze no se cuela: HTML, enlaces de fuera, fechas malas.
	var sh tvShow
	json.Unmarshal([]byte(`{"id": 7, "name": " <b>X</b> ", "url": "https://evil.example/shows/7", "premiered": "2020-13-45",
		"summary": "<p>a<script>b</script></p>", "_embedded": {"episodes": [
		{"id": 1, "season": 1, "number": 2, "airdate": "2020-01-02", "airtime": "25:00", "airstamp": "2020-01-02T12:00:00+00:00"},
		{"id": 2, "season": 1, "number": 1, "airdate": "2020-01-01", "airtime": "20:30", "airstamp": "2020-01-01T19:30:00+00:00"},
		{"id": 3, "season": 0, "number": 1, "airdate": "2020-01-01"},
		{"id": 2, "season": 1, "number": 1}]}}`), &sh)
	d, err := convert(sh)
	if err != nil {
		t.Fatal(err)
	}
	if d.URL != "" || d.Premiered != "" || d.Summary != "ab" || len(d.Episodes) != 2 || d.Episodes[0].ID != 2 {
		t.Fatalf("convert: %+v", d)
	}
	if !d.Episodes[1].At.IsZero() || d.Episodes[0].At.IsZero() {
		t.Fatalf("horas: %+v", d.Episodes)
	}
	if _, err := convert(tvShow{ID: 3}); err == nil {
		t.Fatal("sin nombre")
	}
}

// TestPosterLimits: una imagen enorme en pocos KB se rechaza por sus
// dimensiones, sin abrirla, y las demás se abren de una en una.
func TestPosterLimits(t *testing.T) {
	mk := func(w, h int) []byte {
		var b bytes.Buffer
		if err := png.Encode(&b, image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.Black, color.White})); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	// En hs, image abre también los formatos de las demás apps, como aquí el GIF de este
	// test; un cartel, solo los dos de siempre.
	var otro bytes.Buffer
	if err := gif.Encode(&otro, image.NewPaletted(image.Rect(0, 0, 1, 1), color.Palette{color.Black}), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := decodePoster(t.Context(), otro.Bytes()); !errors.Is(err, errSourceBad) {
		t.Fatalf("abre un GIF: %v", err)
	}

	bomb := mk(6000, 5000)
	if len(bomb) > 64<<10 {
		t.Fatalf("la imagen de prueba ocupa %d bytes", len(bomb))
	}
	small := mk(60, 90)

	// Con otra abriéndose, la enorme se rechaza ya y la normal espera.
	turn, err := images.Turn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodePoster(t.Context(), bomb); !errors.Is(err, errSourceBad) {
		turn()
		t.Fatalf("acepta 30 megapíxeles: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := decodePoster(t.Context(), small); done <- err }()
	select {
	case <-done:
		turn()
		t.Fatal("se abren dos a la vez")
	case <-time.After(100 * time.Millisecond):
	}
	turn()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
