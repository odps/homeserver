package images

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png" // capturas y escaneos en PNG

	_ "golang.org/x/image/webp" // fotos en WebP

	"homeserver/platform/app"
)

// Fotos que sube una persona: se descodifican y se vuelven a codificar en JPEG en el
// servidor. Así se va todo el EXIF (lugar GPS, modelo del móvil, hora) y lo que viniera
// escondido en el fichero. La orientación del EXIF se aplica antes; la transparencia se
// pinta sobre blanco.

const (
	// maxPixels: por encima no se descodifica. Son 24 megapíxeles «de cámara»,
	// que en realidad son 24,5 (5712×4284): el 24 justo dejaría fuera a los
	// móviles que hacen fotos de 24 por defecto. Las de 48-50 se rechazan con
	// un mensaje que dice qué hacer: descodificarlas reducidas sin gastar esa
	// memoria pediría otro descodificador de JPEG (el de Go no sabe).
	maxPixels = 25e6
	maxSide   = 16000
	// maxBytes es lo que puede ocupar mientras se descodifica: a los píxeles no se les nota que
	// un JPEG progresivo guarda aparte sus coeficientes, o que un PNG lleva 16 bits.
	maxBytes = 250e6
	// maxScans son las pasadas de un JPEG (los progresivos llevan unas diez). Cada una recorre
	// la imagen entera y puede ocupar solo unos bytes: miles serían muchos minutos.
	maxScans = 100
)

// errBad es el de una imagen que no se puede leer.
var errBad = app.Bad("La imagen está dañada o no se puede leer.")

// Open descodifica una foto derecha y con side píxeles de lado largo como mucho. Quien llama
// tiene el turno (Turn). Sus errores se pueden enseñar.
func Open(raw []byte, side int) (*image.RGBA, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return nil, errBad
	}
	if err := checkSize(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	if decodedBytes(raw, format, cfg) > maxBytes || format == "jpeg" && bytes.Count(raw, []byte{0xFF, 0xDA}) > maxScans {
		return nil, errHeavy
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errBad
	}
	return applyOrientation(Shrink(src, side), exifOrientation(raw)), nil
}

// errHeavy es el de una que se podría leer, pero no con lo que tiene el móvil.
var errHeavy = app.Bad("La imagen pide demasiada memoria para abrirla. Hazle una captura de pantalla y sube la captura.")

// decodedBytes estima lo que ocupa una imagen al descodificarla, por lo que declara.
func decodedBytes(raw []byte, format string, cfg image.Config) float64 {
	px := float64(cfg.Width) * float64(cfg.Height)
	if format != "jpeg" {
		perPixel := 4.0
		switch cfg.ColorModel {
		case color.RGBA64Model, color.NRGBA64Model:
			perPixel = 8
		}
		return px * perPixel * 1.5 // si viene entrelazada, media imagen más
	}
	// Se busca la cabecera con estas medidas en todo el fichero, sin seguir los segmentos: así
	// no hay forma de esconderla. Dentro de los datos de la imagen, detrás de 0xFF va siempre 0.
	size := binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16([]byte{8}, uint16(cfg.Height)), uint16(cfg.Width))
	most := px * 3
	for i := 0; i+10 <= len(raw); i++ {
		if raw[i] != 0xFF || raw[i+1] < 0xC0 || raw[i+1] > 0xC2 || !bytes.Equal(raw[i+4:i+9], size) {
			continue
		}
		n := int(raw[i+9])
		if i+10+3*n > len(raw) {
			continue
		}
		var blocks, h, v int
		for k := range n {
			f := int(raw[i+11+3*k])
			blocks, h, v = blocks+(f>>4)*(f&15), max(h, f>>4), max(v, f&15)
		}
		samples := px
		if n > 1 && h*v > 0 {
			samples = px * float64(blocks) / float64(h*v)
		}
		b := samples
		if raw[i+1] == 0xC2 {
			b += 4 * samples // los coeficientes, de 32 bits
		}
		if n == 4 {
			b += 4 * px // se junta en CMYK
		}
		most = max(most, b)
	}
	return most
}

// JPEG codifica una imagen, sin metadatos.
func JPEG(img image.Image, quality int) ([]byte, error) {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// checkSize mira las medidas que declara la imagen, antes de reservar nada.
func checkSize(w, h int) error {
	if px := float64(w) * float64(h); px > maxPixels {
		return app.Bad(fmt.Sprintf("La imagen tiene %.0f megapíxeles y el máximo son 24. Haz la foto con el modo normal de la cámara (sin alta resolución) o súbela recortada.", px/1e6))
	}
	if w > maxSide || h > maxSide {
		return app.Bad("La imagen es demasiado larga: recórtala o súbela en varias partes.")
	}
	return nil
}

// pixels lee un píxel en RGB de 8 bits, ya sobre fondo blanco; rápido para
// los tipos más comunes.
func pixels(src image.Image) func(x, y int) (uint32, uint32, uint32) {
	switch m := src.(type) {
	case *image.YCbCr:
		return func(x, y int) (uint32, uint32, uint32) {
			yi, ci := m.YOffset(x, y), m.COffset(x, y)
			r, g, b := color.YCbCrToRGB(m.Y[yi], m.Cb[ci], m.Cr[ci])
			return uint32(r), uint32(g), uint32(b)
		}
	case *image.NRGBA:
		return func(x, y int) (uint32, uint32, uint32) {
			i := m.PixOffset(x, y)
			a := uint32(m.Pix[i+3])
			blend := func(c uint8) uint32 { return (uint32(c)*a + 255*(255-a)) / 255 }
			return blend(m.Pix[i]), blend(m.Pix[i+1]), blend(m.Pix[i+2])
		}
	case *image.RGBA: // premultiplicado
		return func(x, y int) (uint32, uint32, uint32) {
			i := m.PixOffset(x, y)
			na := 255 - uint32(m.Pix[i+3])
			return uint32(m.Pix[i]) + na, uint32(m.Pix[i+1]) + na, uint32(m.Pix[i+2]) + na
		}
	}
	return func(x, y int) (uint32, uint32, uint32) {
		r, g, b, a := src.At(x, y).RGBA() // premultiplicado, 16 bits
		na := 0xffff - a
		return (r + na) >> 8, (g + na) >> 8, (b + na) >> 8
	}
}

// Shrink reduce la imagen a como mucho side píxeles de lado largo, con la
// media de cada bloque (suficiente para fotos y escaneos; sin dependencias).
func Shrink(src image.Image, side int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dw, dh := sw, sh
	if sw >= sh && sw > side {
		dw, dh = side, max(1, sh*side/sw)
	} else if sh > sw && sh > side {
		dw, dh = max(1, sw*side/sh), side
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	at := pixels(src)
	for y := 0; y < dh; y++ {
		y0, y1 := sb.Min.Y+y*sh/dh, sb.Min.Y+(y+1)*sh/dh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < dw; x++ {
			x0, x1 := sb.Min.X+x*sw/dw, sb.Min.X+(x+1)*sw/dw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, b, n uint32
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					pr, pg, pb := at(sx, sy)
					r, g, b, n = r+pr, g+pg, b+pb, n+1
				}
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = uint8(r/n), uint8(g/n), uint8(b/n), 255
		}
	}
	return dst
}

// applyOrientation aplica la orientación del EXIF (1 a 8).
func applyOrientation(src *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var sx, sy int
			switch o {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			}
			copy(dst.Pix[dst.PixOffset(x, y):dst.PixOffset(x, y)+4], src.Pix[src.PixOffset(sx, sy):src.PixOffset(sx, sy)+4])
		}
	}
	return dst
}

// exifOrientation lee la etiqueta de orientación (0x0112) del EXIF de un
// JPEG. 1 si no hay o no se entiende.
func exifOrientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			return 1
		}
		marker := b[i+1]
		if marker == 0xD8 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0x01 || marker == 0xFF {
			i++
			continue
		}
		if marker == 0xDA || marker == 0xD9 { // empieza la imagen: ya no hay EXIF
			return 1
		}
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || i+2+n > len(b) {
			return 1
		}
		seg := b[i+4 : i+2+n]
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	off := int(bo.Uint32(t[4:]))
	if off < 8 || off+2 > len(t) {
		return 1
	}
	count := int(bo.Uint16(t[off:]))
	for k := 0; k < count; k++ {
		e := off + 2 + 12*k
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:]) == 0x0112 && bo.Uint16(t[e+2:]) == 3 {
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}
