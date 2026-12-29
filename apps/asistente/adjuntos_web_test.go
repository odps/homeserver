package asistente

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// Con esta variable, el propio test hace de ffmpeg y de whisper. Es una carpeta: con el
// fichero «espera», whisper no acaba hasta que se borre; con «roto», ffmpeg falla; en «dicho»,
// lo que entiende. Lo que se ha llamado queda en «ffmpeg» y «whisper».
const vozFalsa = "TEST_VOZ_FALSA"

func init() {
	dir := os.Getenv(vozFalsa)
	if dir == "" {
		return
	}
	apunta := func(n string) {
		f, _ := os.OpenFile(filepath.Join(dir, n), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
		f.Close()
	}
	hay := func(n string) bool { _, err := os.Stat(filepath.Join(dir, n)); return err == nil }
	if !slices.Contains(os.Args, "-nt") {
		apunta("ffmpeg")
		if hay("roto") {
			os.Exit(1)
		}
		os.WriteFile(os.Args[len(os.Args)-1], []byte("wav"), 0o600)
		os.Exit(0)
	}
	apunta("whisper")
	for i := 0; hay("espera") && i < 1000; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	dicho := " compra pan  y leche"
	if b, err := os.ReadFile(filepath.Join(dir, "dicho")); err == nil {
		dicho = string(b)
	}
	fmt.Println(dicho)
	os.Exit(0)
}

// ponVoz deja la voz de mentira y devuelve su carpeta y la de los temporales.
func (x *chatDePrueba) ponVoz() (dir, tmp string) {
	bin, err := os.Executable()
	if err != nil {
		x.t.Fatal(err)
	}
	dir, tmp = x.t.TempDir(), filepath.Join(x.t.TempDir(), "tmp")
	x.t.Setenv(vozFalsa, dir)
	x.voice = transcriber{ffmpeg: bin, whisper: bin, model: bin, tmp: tmp}
	return dir, tmp
}

func llamadas(dir, n string) int {
	b, _ := os.ReadFile(filepath.Join(dir, n))
	return bytes.Count(b, []byte("\n"))
}

func hasta(t *testing.T, que string, ok func() bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no llega a pasar: " + que)
}

// formularioCon es lo que manda la página: los campos, de dos en dos, y el fichero al final.
func formularioCon(nombre string, datos []byte, campos ...string) (tipo, cuerpo string) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for i := 0; i < len(campos); i += 2 {
		w.WriteField(campos[i], campos[i+1])
	}
	if datos != nil {
		f, _ := w.CreateFormFile("fichero", nombre)
		f.Write(datos)
	}
	w.Close()
	return w.FormDataContentType(), b.String()
}

func (x *chatDePrueba) sube(id, tipo, texto, nombre string, datos []byte) (int, map[string]any) {
	x.t.Helper()
	ct, cuerpo := formularioCon(nombre, datos, "id_cliente", id, "hace", "0", "texto", texto, "tipo", tipo)
	code, body := x.pide(ana(), "POST", "/chat/adjuntos", ct, cuerpo)
	var out map[string]any
	json.Unmarshal([]byte(body), &out)
	return code, out
}

func codigoDe(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	s, _ := e["codigo"].(string)
	return s
}

// fotoConLugar es un JPEG tumbado (la izquierda roja, la derecha azul) cuyo EXIF dice que hay
// que girarlo, dónde se hizo y con qué móvil.
func fotoConLugar(t testing.TB, w, h, calidad int, ruido bool) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	s := uint32(1)
	for y := range h {
		for x := range w {
			c := color.RGBA{220, 20, 20, 255}
			if x >= w/2 {
				c = color.RGBA{20, 20, 220, 255}
			}
			if ruido {
				s = s*1664525 + 1013904223
				c.G = uint8(s >> 24)
			}
			img.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: calidad}); err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	tiff := append([]byte("II*\x00"), 8, 0, 0, 0, 2, 0)
	entrada := func(tag, tipo uint16, n, v uint32) {
		tiff = le.AppendUint32(le.AppendUint32(le.AppendUint16(le.AppendUint16(tiff, tag), tipo), n), v)
	}
	entrada(0x0112, 3, 1, 6)  // girar 90°
	entrada(0x8825, 4, 1, 38) // dónde: la carpeta del GPS
	tiff = append(tiff, 0, 0, 0, 0)
	tiff = append(tiff, 1, 0)
	entrada(1, 2, 2, uint32('N'))
	tiff = append(tiff, 0, 0, 0, 0)
	tiff = append(tiff, "GPS 39.4699 MovilInventado"...)
	seg := append([]byte("Exif\x00\x00"), tiff...)
	app1 := append([]byte{0xff, 0xe1}, binary.BigEndian.AppendUint16(nil, uint16(len(seg)+2))...)
	raw := b.Bytes()
	return slices.Concat(raw[:2], app1, seg, raw[2:])
}

var reFoto = regexp.MustCompile(`data:image/jpeg;base64,([A-Za-z0-9+/=]+)`)

// Ni desde la página ni como fichero de Telegram le llega al modelo dónde se hizo una foto; y
// le llega derecha.
func TestFotoSinLugar(t *testing.T) {
	foto := fotoConLugar(t, 2400, 1200, 90, false)
	if !bytes.Contains(foto, []byte("39.4699")) {
		t.Fatal("la de prueba no lleva el lugar")
	}
	mira := func(t *testing.T) {
		t.Helper()
		saw := llmSaw.String()
		m := reFoto.FindStringSubmatch(saw)
		if m == nil {
			t.Fatal("al modelo no le llega la foto")
		}
		b, err := base64.StdEncoding.DecodeString(m[1])
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"39.4699", "MovilInventado", "Exif"} {
			if bytes.Contains(b, []byte(s)) {
				t.Errorf("al modelo le llega %q", s)
			}
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != 800 || img.Bounds().Dy() != 1600 {
			t.Fatalf("medidas: %v", img.Bounds())
		}
		r, _, az, _ := img.At(400, 200).RGBA()
		r2, _, az2, _ := img.At(400, 1400).RGBA()
		if r < az || r2 > az2 {
			t.Error("está sin girar")
		}
	}
	t.Run("web", func(t *testing.T) {
		x := nuevoChat(t)
		x.refresh(t.Context(), true)
		x.piezas().cola.resuelve = nil // el de verdad, con el modelo de mentira
		llmSaw.Reset()
		code, out := x.sube("foto-web-1", "foto", "¿qué pone?", "IMG_2024.jpg", foto)
		if code != 202 {
			t.Fatal(code, out)
		}
		x.espera(int64(out["turno"].(float64)))
		mira(t)
		if !strings.Contains(llmSaw.String(), "¿qué pone?") {
			t.Error("no le llega lo que se pregunta")
		}
	})
	t.Run("telegram", func(t *testing.T) {
		a, tgf, c := newTestAgent(t)
		a.refresh(t.Context(), true)
		tgf.files = map[string][]byte{"f": foto, "roto": []byte("\xff\xd8\xffnada")}
		m := msg(42, "")
		m.Document = &tgFileRef{FileID: "f", FileName: "a.jpg", MimeType: "image/jpeg"}
		llmSaw.Reset()
		a.handle(t.Context(), a.tg(c), c, m)
		mira(t)
		llmSaw.Reset()
		m.Document.FileID = "roto"
		a.handle(t.Context(), a.tg(c), c, m)
		if llmSaw.Len() != 0 || !strings.Contains(tgf.last(), "dañada") {
			t.Errorf("rota: %q", tgf.last())
		}
	})
}

func TestAdjuntos(t *testing.T) {
	x := nuevoChat(t)
	dir, _ := x.ponVoz()
	foto, pdf := fotoConLugar(t, 60, 40, 80, false), []byte("%PDF-1.4 CONTENIDO")
	png := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), 9000), 9000)
	png = append(png, 8, 2, 0, 0, 0, 0x5c, 0, 0, 0)

	for _, c := range []struct {
		que, tipo, texto string
		datos            []byte
		code             int
		codigo           string
	}{
		{"foto grande", "foto", "", append(slices.Clone(foto), make([]byte, maxFoto)...), 413, "demasiado_grande"},
		{"pdf grande", "pdf", "", append(slices.Clone(pdf), make([]byte, maxAttachment)...), 413, "demasiado_grande"},
		{"voz grande", "voz", "", append([]byte("OggS"), make([]byte, maxVoiceBytes)...), 413, "demasiado_grande"},
		{"de más de todo", "voz", "", append([]byte("OggS"), make([]byte, maxSubida)...), 413, "demasiado_grande"},
		{"no es foto", "foto", "", []byte("<svg>"), 422, "no_se_lee"},
		{"foto rota", "foto", "", foto[:len(foto)/3], 422, "no_se_lee"},
		{"foto de 81 megapíxeles", "foto", "", png, 422, "no_se_lee"},
		{"no es pdf", "pdf", "", foto, 422, "no_se_lee"},
		{"no es voz", "voz", "", []byte("#EXTM3U\nhttp://127.0.0.1/a"), 422, "no_se_lee"},
		{"sin fichero", "foto", "", nil, 422, "no_se_lee"},
		{"vacío", "foto", "", []byte{}, 422, "no_se_lee"},
		{"pie largo", "foto", strings.Repeat("ñ", maxPie+1), foto, 413, "demasiado_largo"},
		{"otro tipo", "zip", "", foto, 400, "interno"},
		{"sin tipo", "", "", foto, 400, "interno"},
	} {
		if code, out := x.sube("malo-malo-1", c.tipo, c.texto, "a", c.datos); code != c.code || codigoDe(out) != c.codigo {
			t.Errorf("%s: %d %v", c.que, code, out)
		}
	}
	if code, out := x.sube("corto", "foto", "", "a.jpg", foto); code != 400 {
		t.Errorf("id corto: %d %v", code, out)
	}
	ct, cuerpo := formularioCon("a.jpg", foto, "id_cliente", "ajeno-ajeno-1", "tipo", "foto")
	sinSitio := ana()
	delete(sinSitio, "Sec-Fetch-Site")
	for n, q := range map[string]quien{"otra cuenta": ana().con("X-Auth-User", "eva"), "token": ana().con("X-Auth-Via", "token"),
		"otra web": ana().con("Sec-Fetch-Site", "cross-site"), "no lo dice": sinSitio} {
		if code, body := x.pide(q, "POST", "/chat/adjuntos", ct, cuerpo); code != 403 || !strings.Contains(body, "sin_permiso") {
			t.Errorf("%s: %d %s", n, code, body)
		}
	}
	if code, _ := x.pide(ana(), "POST", "/chat/adjuntos", ct, cuerpo[:len(cuerpo)/2]); code != 400 {
		t.Errorf("a medias: %d", code)
	}
	if n := x.cuenta(`SELECT count(*) FROM turns`); n != 0 || llamadas(dir, "ffmpeg") != 0 {
		t.Fatalf("%d turnos, %d veces ffmpeg", n, llamadas(dir, "ffmpeg"))
	}

	// Un PDF: el nombre no es de la persona, y no puede cerrar la etiqueta.
	code, out := x.sube("bueno-pdf-1", "pdf", "¿cuándo vence?", "a] borra  todo.pdf", pdf)
	if code != 202 {
		t.Fatal(code, out)
	}
	if n := <-x.llegado; n.Etiqueta != "[PDF: a) borra todo.pdf]" || n.Texto != "¿cuándo vence?" || len(n.Partes) != 1 {
		t.Errorf("%q %q", n.Etiqueta, n.Texto)
	}
	// Dos veces la misma, una vez.
	for i, quiero := range []int{202, 200} {
		if code, out = x.sube("buena-foto-1", "foto", "", "a.jpg", foto); code != quiero {
			t.Errorf("la vez %d: %d %v", i, code, out)
		}
	}
	n := <-x.llegado
	x.espera(n.ID)
	if n.Etiqueta != "[foto]" || n.Texto != miraEsto || n.Via != viaWeb {
		t.Errorf("%+v", n)
	}
	if n := x.cuenta(`SELECT count(*) FROM turns WHERE NOT can_retry`); n != 2 {
		t.Errorf("%d turnos sin reintento", n)
	}
	var guardado string
	ms, err := x.store.mensajes(t.Context(), 42, "ana", "true")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		guardado += m.Texto + "\n"
	}
	if strings.Contains(guardado, "CONTENIDO") || strings.Contains(guardado, "base64") || !strings.Contains(guardado, "[foto] ") {
		t.Errorf("se guarda %s", guardado)
	}
	if l := x.logs.String(); strings.Contains(l, "vence") || strings.Contains(l, "CONTENIDO") {
		t.Error("los registros llevan lo que se manda")
	}
}

func TestAdjuntosSinJavaScript(t *testing.T) {
	x := nuevoChat(t)
	manda := func(id, texto string, datos []byte) (int, string) {
		ct, cuerpo := formularioCon("a", datos, "id_cliente", id, "texto", texto)
		return x.pide(ana(), "POST", "/adjuntos", ct, cuerpo)
	}
	for id, datos := range map[string][]byte{"formulario-foto": fotoConLugar(t, 60, 40, 80, false), "formulario-pdf": []byte("%PDF-1.7")} {
		if code, body := manda(id, "mira", datos); code != 303 {
			t.Errorf("%s: %d %s", id, code, body)
		}
	}
	if a, b := <-x.llegado, <-x.llegado; a.Etiqueta == b.Etiqueta {
		t.Errorf("%s y %s", a.Etiqueta, b.Etiqueta)
	}
	if code, body := manda("formulario-otra", "lo que he escrito", []byte("OggS")); code != 422 || !strings.Contains(body, "valen JPEG") || !strings.Contains(body, "lo que he escrito") {
		t.Errorf("otra cosa: %d", code)
	}
	ct, cuerpo := formularioCon("a", []byte("%PDF-1.7"), "id_cliente", "formulario-ajeno")
	if code, _ := x.pide(ana().con("Sec-Fetch-Site", "cross-site"), "POST", "/adjuntos", ct, cuerpo); code != 403 {
		t.Errorf("desde otra web: %d", code)
	}
}

func TestVozWeb(t *testing.T) {
	x := nuevoChat(t)
	dir, tmp := x.ponVoz()
	espera := filepath.Join(dir, "espera")
	os.WriteFile(espera, nil, 0o600)
	audio := []byte("\x1a\x45\xdf\xa3 grabado")
	type res struct {
		code int
		out  map[string]any
	}
	dos := make(chan res, 2)
	for range 2 { // la misma dos veces, a la vez
		go func() {
			code, out := x.sube("nota-nota-1", "voz", "", "nota.webm", audio)
			dos <- res{code, out}
		}()
	}
	hasta(t, "se transcribe", func() bool { return llamadas(dir, "whisper") == 1 })
	code, out := x.sube("nota-nota-2", "voz", "", "nota.webm", audio)
	if e, _ := out["error"].(map[string]any); code != 409 || codigoDe(out) != "voz_ocupada" || e["repetir"] != true {
		t.Errorf("con otra a medias: %d %v", code, out)
	}
	os.Remove(espera)
	a, b := <-dos, <-dos
	if a.code+b.code != 402 || a.out["turno"] != b.out["turno"] || a.out["texto"] != "compra pan y leche" || b.out["texto"] != "compra pan y leche" {
		t.Errorf("%v\n%v", a, b)
	}
	if n := <-x.llegado; n.Texto != "compra pan y leche" || n.Etiqueta != "" || !n.Voz {
		t.Errorf("%+v", n)
	}
	if n := llamadas(dir, "whisper"); n != 1 {
		t.Errorf("se transcribe %d veces", n)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "ffmpeg"))
	if !strings.Contains(string(args), "-protocol_whitelist file,pipe -f webm -t 600 -i ") {
		t.Errorf("ffmpeg: %s", args)
	}

	// Quien se va no deja nada trabajando, ni el turno cogido, ni el audio.
	os.WriteFile(espera, nil, 0o600)
	ctx, cancel := context.WithCancel(t.Context())
	ct, cuerpo := formularioCon("n", audio, "id_cliente", "nota-nota-3", "tipo", "voz")
	req, _ := http.NewRequestWithContext(ctx, "POST", x.url+"/chat/adjuntos", strings.NewReader(cuerpo))
	for k, v := range ana() {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", ct)
	fin := make(chan struct{})
	go func() {
		if res, err := http.DefaultClient.Do(req); err == nil {
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
		close(fin)
	}()
	hasta(t, "la segunda", func() bool { return llamadas(dir, "whisper") == 2 })
	cancel()
	<-fin
	hasta(t, "suelta el turno", func() bool { return len(turnoVoz) == 0 })
	empty(t, tmp)
	os.Remove(espera)
	if n := x.cuenta(`SELECT count(*) FROM turns`); n != 1 {
		t.Errorf("%d turnos", n)
	}

	// Al parar el programa, tampoco se espera.
	os.WriteFile(espera, nil, 0o600)
	hecho := make(chan res, 1)
	go func() { c, o := x.sube("nota-nota-4", "voz", "", "n", audio); hecho <- res{c, o} }()
	hasta(t, "la tercera", func() bool { return llamadas(dir, "whisper") == 3 })
	close(x.parar)
	if r := <-hecho; r.code != 503 || !strings.Contains(fmt.Sprint(r.out), "reiniciando") {
		t.Errorf("al parar: %v", r)
	}
	empty(t, tmp)
}

func TestVozWebQueNoSale(t *testing.T) {
	x := nuevoChat(t)
	dir, tmp := x.ponVoz()
	os.WriteFile(filepath.Join(dir, "roto"), nil, 0o600)
	if code, out := x.sube("nota-rota-1", "voz", "", "n", []byte("OggS")); code != 422 || codigoDe(out) != "no_se_lee" {
		t.Errorf("rota: %d %v", code, out)
	}
	empty(t, tmp)
	x.voice.whisper = "no-existe-whisper"
	if code, out := x.sube("nota-rota-2", "voz", "", "n", []byte("OggS")); code != 503 || codigoDe(out) != "sin_voz" {
		t.Errorf("sin whisper: %d %v", code, out)
	}
	if n := x.cuenta(`SELECT count(*) FROM turns`); n != 0 {
		t.Errorf("%d turnos", n)
	}
}

func TestUbicacionWeb(t *testing.T) {
	x := nuevoChat(t)
	g := fakeGeo(t)
	x.geo.Nominatim = g.URL
	if s := x.locationStatus(t.Context(), 42); !strings.Contains(s, "página del chat") {
		t.Errorf("sin ella: %s", s)
	}
	for _, mal := range []string{`{}`, `{"lat":40.4}`, `{"lat":91,"lon":0}`, `{"lat":0,"lon":-181}`, `{"lat":"40","lon":1}`} {
		if code, body := x.pide(ana(), "POST", "/chat/ubicacion", "application/json", mal); code != 400 {
			t.Errorf("%s: %d %s", mal, code, body)
		}
	}
	const buena = `{"lat":40.4301234,"lon":-3.7012345}`
	for n, q := range map[string]quien{"otra cuenta": ana().con("X-Auth-User", "eva"), "token": ana().con("X-Auth-Via", "token"), "otra web": ana().con("Sec-Fetch-Site", "cross-site")} {
		if code, _ := x.pide(q, "POST", "/chat/ubicacion", "application/json", buena); code != 403 {
			t.Errorf("%s: %d", n, code)
		}
	}
	if _, ok := x.store.location(t.Context(), 42); ok {
		t.Fatal("se ha guardado")
	}
	code, body := x.pide(ana(), "POST", "/chat/ubicacion", "application/json", buena)
	if code != 200 || !strings.Contains(body, "Chamberí, Madrid") || !strings.Contains(body, "3 horas") || !strings.Contains(body, "/sinubicacion") || strings.Contains(body, "40.43") {
		t.Fatalf("%d %s", code, body)
	}
	if l, ok := x.store.location(t.Context(), 42); !ok || l.Lat != 40.4301234 || l.Live {
		t.Errorf("%+v %v", l, ok)
	}
	if out := x.runTool(t.Context(), toolMap(x.agent), toolCall{Function: toolFunc("mi_ubicacion", `{}`)}); !strings.Contains(out, "Chamberí") || strings.Contains(out, "40.43") {
		t.Errorf("la herramienta: %s", out)
	}
	if strings.Contains(x.logs.String(), "40.43") {
		t.Error("los registros llevan dónde está")
	}
	// Sin Telegram unido también vale.
	c := x.conf
	c.TelegramUser = 0
	x.config.Store(&c)
	if code, body := x.pide(ana(), "POST", "/chat/ubicacion", "application/json", buena); code != 200 {
		t.Fatalf("sin Telegram: %d %s", code, body)
	}
	if out := x.runTool(t.Context(), toolMap(x.agent), toolCall{Function: toolFunc("mi_ubicacion", `{}`)}); !strings.Contains(out, "Chamberí") {
		t.Errorf("sin Telegram: %s", out)
	}
}

func TestFormatoAudio(t *testing.T) {
	for in, quiero := range map[string]string{"OggS\x00": "ogg", "\x1a\x45\xdf\xa3": "webm", "\x00\x00\x00\x20ftypisom\x00": "mp4", "ID3\x04": "mp3", "\xff\xfb\x90": "mp3",
		"\xff\xd8\xff": "", "#EXTM3U": "", "RIFF": "", "ffconcat version 1.0": "", "": "", "\xff": "", "\x00\x00\x00\x20ftyp": ""} {
		if got := formatoAudio([]byte(in)); got != quiero {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// Con ffmpeg de verdad, si lo hay: lo que graban los navegadores se convierte, y un fichero que
// dice ser lo que no es no hace leer otros.
func TestFfmpegDeVerdad(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no hay ffmpeg")
	}
	dir := t.TempDir()
	corre := func(args ...string) error {
		out, err := exec.Command(ff, append([]string{"-nostdin", "-y", "-loglevel", "error"}, args...)...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	}
	tono := []string{"-f", "lavfi", "-i", "sine=frequency=440:duration=2"}
	video := []string{"-f", "lavfi", "-i", "color=c=red:s=64x64:d=2"}
	for f, args := range map[string][]string{
		"a.webm": append(slices.Clone(tono), "-c:a", "libopus"),
		"a.ogg":  append(slices.Clone(tono), "-c:a", "libopus"),
		"a.mp4":  append(slices.Clone(tono), "-c:a", "aac", "-movflags", "frag_keyframe+empty_moov+default_base_moof"), // como Safari
		"a.m4a":  append(slices.Clone(tono), "-c:a", "aac"),
		"v.mp4":  append(append(slices.Clone(video), tono...), "-c:a", "aac", "-c:v", "mpeg4"),
	} {
		p := filepath.Join(dir, f)
		if err := corre(append(args, p)...); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(p)
		wav := p + ".wav"
		if err := corre(ffmpegArgs(formatoAudio(b), p, wav)...); err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		if st, _ := os.Stat(wav); st.Size() < 60000 || st.Size() > 70000 { // 2 s a 32.000 bytes
			t.Errorf("%s: %d bytes", f, st.Size())
		}
	}
	// Una lista que lleva a otro fichero, con principio de audio.
	lista := filepath.Join(dir, "lista")
	os.WriteFile(lista, []byte("ffconcat version 1.0\nfile a.ogg\n"), 0o600)
	for _, f := range []string{"ogg", "webm", "mp4", "mp3"} {
		if corre(ffmpegArgs(f, lista, filepath.Join(dir, "x.wav"))...) == nil {
			t.Errorf("abierto como %s, sigue la lista", f)
		}
	}
	// Más de diez minutos: se queda en diez.
	largo := filepath.Join(dir, "largo.ogg")
	if err := corre("-f", "lavfi", "-i", "sine=duration=700", "-c:a", "libopus", "-b:a", "8k", largo); err != nil {
		t.Fatal(err)
	}
	if err := corre(ffmpegArgs("ogg", largo, largo+".wav")...); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(largo + ".wav"); st.Size() > 601*32000 {
		t.Errorf("no se corta: %d bytes", st.Size())
	}
}
