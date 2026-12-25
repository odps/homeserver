package entreno

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Qué se cuenta de un error y a quién. A la persona (web o tools) solo le
// llegan los escritos para ella, los userErr; lo interno (base de datos,
// disco, red) se registra y sale como errInternal. Un userErr puede repetir lo
// que se escribió (un alimento, un ejercicio), así que su texto no va al log.

// userErr es un error que se puede enseñar tal cual.
type userErr string

func (e userErr) Error() string { return string(e) }

func userErrf(format string, args ...any) error { return userErr(fmt.Sprintf(format, args...)) }

const errInternal = userErr("Algo ha fallado. Prueba otra vez.")

// publicMsg es el texto de un error que se puede enseñar; false si es interno.
func publicMsg(err error) (string, bool) {
	var ue userErr
	if errors.As(err, &ue) {
		return string(ue), true
	}
	return "", false
}

// logErr registra un error interno (op dice dónde).
func (s *service) logErr(op string, err error) {
	if _, ok := publicMsg(err); ok {
		err = errors.New("dato no válido") // sin repetir lo que se escribió
	}
	s.log.Error("entreno", "op", op, "err", err)
}

// addTool registra una tool cuyos errores internos no llegan al modelo.
func addTool[In, Out any](server *mcp.Server, svc *service, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	mcp.AddTool(server, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		res, out, err := h(ctx, req, in)
		if err != nil {
			if msg, ok := publicMsg(err); ok {
				err = userErr(msg)
			} else {
				svc.logErr(t.Name, err)
				err = errInternal
			}
		}
		return res, out, err
	})
}
