// Package images abre las fotos que se suben y reparte el turno de abrirlas. Una foto
// descodificada puede pedir unos 100 MB y el móvil va justo de memoria, así que solo se abre
// una a la vez en todo el proceso, sea de la app que sea.
package images

import "context"

var turn = make(chan struct{}, 1)

// Turn espera el turno de abrir una imagen, y done lo devuelve. Si ctx se cancela antes,
// da su error y no hay nada que devolver: la persona se ha ido y no se abre nada.
//
// Se pide después de mirar las medidas que declara la imagen, y se devuelve al soltarla:
//
//	done, err := images.Turn(ctx)
//	if err != nil {
//		return err
//	}
//	defer done()
func Turn(ctx context.Context) (done func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case turn <- struct{}{}:
		return func() { <-turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
