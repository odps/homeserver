package noticias

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Qué se cuenta de un error y a quién. A la persona (web o tools) solo le
// llegan los escritos para ella, los userError; lo interno (base de datos,
// red) se registra y se cambia por una frase que no dice nada. En el log, ni
// intereses ni direcciones de feeds ni cuentas: solo qué falló.

// userError es un error que se puede enseñar tal cual.
type userError string

func (e userError) Error() string { return string(e) }

func userErrorf(format string, args ...any) error { return userError(fmt.Sprintf(format, args...)) }

const errInternal = userError("Algo ha fallado. Prueba otra vez.")

// publicErr es err si se puede enseñar; si no, lo registra (op dice dónde) y
// devuelve errInternal.
func publicErr(log *slog.Logger, op string, err error) error {
	if err == nil {
		return nil
	}
	var ue userError
	if errors.As(err, &ue) {
		return ue
	}
	log.Error("noticias", "op", op, "err", err)
	return errInternal
}

// feedProblem dice por qué no se ha podido leer un feed, sin su dirección (los
// errores de net/http la llevan entera, y en un interés es lo que se busca).
// Vale para el log, para el estado guardado y para la persona.
func feedProblem(err error) string {
	var ue userError
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var ne net.Error
	switch {
	case errors.As(err, &ue):
		return string(ue)
	case errors.As(err, &dns) && dns.IsNotFound:
		return "no se encuentra ese servidor"
	case errors.As(err, &cert):
		return "el certificado del servidor no es válido"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "no respondió a tiempo"
	}
	return "no se ha podido leer"
}

// addTool registra una tool cuyos errores internos no llegan al modelo.
func addTool[In, Out any](server *mcp.Server, svc *service, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	mcp.AddTool(server, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		res, out, err := h(ctx, req, in)
		return res, out, publicErr(svc.log, t.Name, err)
	})
}
