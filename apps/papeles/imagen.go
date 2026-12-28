package papeles

import (
	"context"

	"homeserver/platform/images"
)

// Imágenes subidas: se vuelven a codificar en JPEG en el servidor (platform/images).

const (
	imageSide = 3000 // un escaneo se tiene que poder leer
	thumbSide = 400
	imageQ    = 88
	thumbQ    = 76
)

// reencodeTurn es reencode cuando toca (images.Turn). Si la persona se va
// mientras espera, no se hace nada. El tipo sobra: lo que es, lo ve images.
func reencodeTurn(ctx context.Context, raw []byte, _ string) (full, thumb []byte, w, h int, err error) {
	done, err := images.Turn(ctx)
	if err != nil {
		return nil, nil, 0, 0, err
	}
	defer done()
	return reencode(raw)
}

// reencode devuelve la imagen y su miniatura en JPEG, sin metadatos.
func reencode(raw []byte) (full, thumb []byte, w, h int, err error) {
	big, err := images.Open(raw, imageSide)
	if err != nil {
		return nil, nil, 0, 0, err
	}
	if full, err = images.JPEG(big, imageQ); err != nil {
		return nil, nil, 0, 0, err
	}
	if thumb, err = images.JPEG(images.Shrink(big, thumbSide), thumbQ); err != nil {
		return nil, nil, 0, 0, err
	}
	return full, thumb, big.Bounds().Dx(), big.Bounds().Dy(), nil
}
