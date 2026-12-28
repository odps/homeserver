package images

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"runtime"
	"testing"

	"homeserver/platform/app"
)

// conOrientacion es un JPEG de 40x20, rojo a la izquierda y azul a la derecha, con su EXIF.
func conOrientacion(t *testing.T, o uint16) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for y := range 20 {
		for x := range 40 {
			c := color.RGBA{230, 0, 0, 255}
			if x >= 20 {
				c = color.RGBA{0, 0, 230, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	raw, err := JPEG(img, 95)
	if err != nil {
		t.Fatal(err)
	}
	be := binary.BigEndian
	tiff := append([]byte("MM\x00*"), 0, 0, 0, 8, 0, 1)
	tiff = be.AppendUint16(be.AppendUint32(be.AppendUint16(be.AppendUint16(tiff, 0x0112), 3), 1), o)
	tiff = append(tiff, 0, 0, 0, 0, 0, 0)
	seg := append([]byte("Exif\x00\x00"), tiff...)
	out := append([]byte{}, raw[:2]...)
	out = be.AppendUint16(append(out, 0xff, 0xe1), uint16(len(seg)+2))
	return append(append(out, seg...), raw[2:]...)
}

func TestOpen(t *testing.T) {
	// Dónde queda lo que estaba a la izquierda, por orientación.
	for o, quiero := range map[uint16]string{1: "izquierda", 2: "derecha", 3: "derecha", 4: "izquierda", 5: "arriba", 6: "arriba", 7: "abajo", 8: "abajo", 9: "izquierda"} {
		img, err := Open(conOrientacion(t, o), 20)
		if err != nil {
			t.Fatal(err)
		}
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		rojo := func(x, y int) bool { c := img.RGBAAt(x, y); return c.R > c.B }
		var got string
		switch {
		case w == 20 && h == 10 && rojo(3, 5) && !rojo(16, 5):
			got = "izquierda"
		case w == 20 && h == 10 && !rojo(3, 5) && rojo(16, 5):
			got = "derecha"
		case w == 10 && h == 20 && rojo(5, 3) && !rojo(5, 16):
			got = "arriba"
		case w == 10 && h == 20 && !rojo(5, 3) && rojo(5, 16):
			got = "abajo"
		}
		if got != quiero {
			t.Errorf("orientación %d: %q en %dx%d, quiero %q", o, got, w, h, quiero)
		}
	}
	// Lo transparente, sobre blanco.
	var b bytes.Buffer
	png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 4, 4)))
	if img, err := Open(b.Bytes(), 10); err != nil || img.RGBAAt(1, 1) != (color.RGBA{255, 255, 255, 255}) {
		t.Errorf("transparente: %v", err)
	}
	// Las medidas que declara, antes de reservar nada.
	grande := bytes.Clone(b.Bytes())
	binary.BigEndian.PutUint32(grande[16:], 30000)
	binary.BigEndian.PutUint32(grande[20:], 30000)
	buena := conOrientacion(t, 1)
	for n, raw := range map[string][]byte{"vacía": nil, "otra cosa": []byte("<svg>"), "cortada": buena[:len(buena)/2], "enorme": grande} {
		if _, err := Open(raw, 20); !app.IsBad(err) {
			t.Errorf("%s: %v", n, err)
		}
	}
	if _, err := jpeg.Decode(bytes.NewReader(buena)); err != nil {
		t.Fatal(err)
	}
}

// jpegDe es la cabecera de un JPEG de 5000x5000 y el comienzo de su primera pasada: basta para
// que se le reserve la memoria. sof es 0xC0 (normal) o 0xC2 (progresivo).
func jpegDe(sof byte, muestreo ...byte) []byte {
	b := []byte{0xff, 0xd8, 0xff, sof, 0, byte(8 + 3*len(muestreo)), 8, 5000 >> 8, 5000 & 0xff, 5000 >> 8, 5000 & 0xff, byte(len(muestreo))}
	for i, m := range muestreo {
		b = append(b, byte(i+1), m, 0)
	}
	b = append(b, 0xff, 0xda, 0, byte(6+2*len(muestreo)), byte(len(muestreo)))
	for i := range muestreo {
		b = append(b, byte(i+1), 0)
	}
	return append(b, 0, 0, 0)
}

// Lo que ocupa al abrirla no lo dicen los píxeles: un fichero de unos KB pedía 700 MB.
func TestOpenPesadas(t *testing.T) {
	png16 := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), 5000), 5000)
	png16 = append(png16, 16, 6, 0, 0, 0)
	png16 = binary.BigEndian.AppendUint32(png16, crc32.ChecksumIEEE(png16[12:]))
	pasadas := conOrientacion(t, 1)
	pasadas = append(pasadas[:len(pasadas)-2:len(pasadas)-2], bytes.Repeat([]byte{0xff, 0xda}, maxScans)...)
	for n, c := range map[string]struct {
		raw    []byte
		pesada bool
	}{
		"progresivo CMYK":        {jpegDe(0xc2, 0x11, 0x11, 0x11, 0x11), true},
		"progresivo 4:4:4":       {jpegDe(0xc2, 0x11, 0x11, 0x11), true},
		"PNG de 16 bits":         {png16, true},
		"miles de pasadas":       {pasadas, true},
		"normal":                 {jpegDe(0xc0, 0x22, 0x11, 0x11), false},
		"progresivo de un móvil": {jpegDe(0xc2, 0x22, 0x11, 0x11), false},
	} {
		cfg, format, err := image.DecodeConfig(bytes.NewReader(c.raw))
		if err != nil {
			t.Fatal(n, err)
		}
		if !c.pesada {
			if b := decodedBytes(c.raw, format, cfg); b > maxBytes {
				t.Errorf("%s: %.0f MB, y tiene que poder abrirse", n, b/1e6)
			}
			continue
		}
		var antes, despues runtime.MemStats
		runtime.ReadMemStats(&antes)
		_, err = Open(c.raw, 1600)
		runtime.ReadMemStats(&despues)
		if mb := (despues.TotalAlloc - antes.TotalAlloc) >> 20; err != errHeavy || mb > 5 {
			t.Errorf("%s: %v, con %d MB", n, err, mb)
		}
	}
}
