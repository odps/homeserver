package asistente

import (
	"context"
	"errors"
	"net/url"
	"strings"
)

// said es un error escrito para la persona: se le puede enseñar tal cual. Los
// demás (del proveedor, de la base, de la red) llevan direcciones internas o
// trozos de lo que se mandó y al chat solo llega qué clase de fallo es.
type said string

func (e said) Error() string { return string(e) }

// quePaso es lo que dice la web de un turno que no ha acabado, sin repetir que no ha podido si el
// mensaje ya lo dice. En directo lo hace pintaError (chat.js).
func quePaso(codigo, mensaje string) string {
	if codigo == codCancelado || strings.Contains(strings.ToLower(mensaje), "no he podido") {
		return mensaje
	}
	return "No he podido terminar. " + mensaje
}

// chatErr es lo que se le cuenta a la persona de un error.
func chatErr(err error) string {
	var own said
	var pe providerError
	var bad badToolCall
	var ue *url.Error
	switch {
	case errors.As(err, &own):
		return string(own)
	case errors.As(err, &pe):
		switch {
		case strings.HasPrefix(pe.status, "401"), strings.HasPrefix(pe.status, "403"):
			return "el proveedor del modelo no acepta la clave; revísala en Administración, Talia"
		case strings.HasPrefix(pe.status, "5"):
			return "el proveedor del modelo está fallando; prueba en un rato"
		}
		return "el proveedor del modelo ha rechazado la petición (" + pe.status + ")"
	case errors.As(err, &bad):
		return "me he liado con una herramienta; prueba a pedírmelo de otra forma"
	case errors.Is(err, context.DeadlineExceeded):
		return "he tardado demasiado; prueba otra vez o pídemelo por partes"
	case errors.As(err, &ue):
		return "el proveedor del modelo no responde; prueba en un rato"
	}
	return "algo ha fallado en el servidor; prueba en un rato"
}
