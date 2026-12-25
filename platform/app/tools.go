package app

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// AddTool registra una tool que actúa en nombre de una persona: quien llama ya está
// comprobado, y ningún error interno sale de la app. Los que la persona puede leer (Bad
// y ErrNotFound) pasan tal cual; los demás quedan en el registro, sin lo que se pedía.
// El esquema sale de In y Out, como en mcp.AddTool.
func AddTool[In, Out any](env *Env, t *mcp.Tool, h func(ctx context.Context, who Identity, in In) (Out, error)) {
	mcp.AddTool(env.MCP, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var out Out
		who, err := caller(req)
		if err == nil {
			out, err = h(ctx, who, in)
		}
		if err != nil && !IsBad(err) && !errors.Is(err, ErrNotFound) {
			env.Log.Error(env.Name+" mcp", "tool", t.Name, "err", Cause(err))
			err = errors.New("algo ha fallado en " + env.Title + "; prueba otra vez")
		}
		return nil, out, err
	})
}

// caller exige que el token de la tool actúe en nombre de una persona.
func caller(req *mcp.CallToolRequest) (Identity, error) {
	if req.Extra != nil {
		if who := UserFrom(req.Extra.Header); who.IsUser() {
			return who, nil
		}
	}
	return Identity{}, Bad("este token no está asociado a ninguna persona: créalo «en nombre de» un usuario en el panel")
}
