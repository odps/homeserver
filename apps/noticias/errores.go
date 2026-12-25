package noticias

import (
	"errors"
	"net"

	"homeserver/platform/app"
	"homeserver/platform/netguard"
)

// feedProblem dice por qué no se ha podido leer un feed, sin su dirección (los
// errores de net/http la llevan entera, y en un interés es lo que se busca).
// Vale para el log, para el estado guardado y para la persona.
func feedProblem(err error) string {
	var bad app.Bad
	var dns *net.DNSError
	switch {
	case errors.As(err, &bad):
		return string(bad)
	case errors.As(err, &dns) && dns.IsNotFound:
		return "no se encuentra ese servidor"
	}
	switch netguard.Reason(err) {
	case netguard.ErrURL: // la del feed se mira al guardarla
		return "redirección a una dirección no segura"
	case netguard.ErrBlocked:
		return "dirección no permitida"
	case netguard.ErrPort:
		return "solo se leen feeds por el puerto normal de la web"
	case netguard.ErrRedirects:
		return "demasiadas redirecciones"
	case netguard.ErrTooBig:
		return "ocupa demasiado"
	case netguard.ErrCert:
		return "el certificado del servidor no es válido"
	case netguard.ErrTimeout:
		return "no respondió a tiempo"
	}
	return "no se ha podido leer"
}
