package libros

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/webp" // para medir portadas en WebP

	"homeserver/platform/images"
)

// Portadas: vienen de libros, webs y dispositivos de cualquiera. Un PNG de
// pocos KB puede declarar miles de millones de píxeles y pedir gigas de
// memoria al descodificarlo, así que antes se mira el tamaño que declara, y
// solo se descodifica una a la vez (images.Turn): el móvil comparte 3,6 GB entre todas las
// apps y 16 megapíxeles ya pueden ocupar más de 200 MB.

const (
	maxImagePixels = 16_000_000
	maxImageSide   = 12_000
)

var (
	errImageHuge   = bad("la imagen tiene demasiados píxeles (como mucho 16 megapíxeles)")
	errImageBroken = errors.New("imagen que no se puede leer")
)

// measure lee solo la cabecera de una imagen: su tamaño, o errImageHuge si se
// pasa del tope.
func measure(data []byte) (image.Config, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return image.Config{}, errImageBroken
	}
	if cfg.Width > maxImageSide || cfg.Height > maxImageSide || cfg.Width*cfg.Height > maxImagePixels {
		return image.Config{}, errImageHuge
	}
	return cfg, nil
}

// withImage descodifica una imagen ya medida y la presta a use, que no debe
// guardársela: al volver se suelta la memoria y pasa la siguiente. Es la única
// llamada a image.Decode de la app.
func withImage(ctx context.Context, data []byte, use func(image.Image)) error {
	if _, err := measure(data); err != nil {
		return err
	}
	done, err := images.Turn(ctx)
	if err != nil {
		return err
	}
	defer done()
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return errImageBroken
	}
	use(img)
	return nil
}
