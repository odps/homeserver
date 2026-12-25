package papeles

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const errInternal = docErr("Algo ha fallado. Prueba otra vez.")

// toolErr deja pasar al modelo solo los errores escritos para la persona
// (docErr). Los demás (base de datos, disco) se registran y salen como
// errInternal, sin detalles.
func (s *service) toolErr(tool string, err error) error {
	if err == nil {
		return nil
	}
	var de docErr
	if errors.As(err, &de) {
		return de
	}
	s.log.Error("papeles tool", "op", tool, "err", err)
	return errInternal
}

// addTool registra una tool cuyos errores pasan por toolErr.
func addTool[In, Out any](server *mcp.Server, svc *service, t *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	mcp.AddTool(server, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		res, out, err := h(ctx, req, in)
		return res, out, svc.toolErr(t.Name, err)
	})
}
