package ops

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"homeserver/platform/app"
)

// addTool ofrece una operación al asistente. Va con Server.AddTool, y no con app.AddTool:
// lee y valida el motor, igual que en la API, y contesta solo texto. El cliente de antes
// mira StructuredContent antes que IsError, y una pregunta sin contestar le parecería algo
// hecho.
func (r *Registry) addTool(o *operation) {
	s, err := o.inputSchema()
	if err != nil {
		panic("ops: " + r.env.Name + " " + err.Error())
	}
	agentSchema(s, o.inShape)
	t := &mcp.Tool{Name: o.tool, Description: o.doc, InputSchema: s, Meta: mcp.Meta{MetaOp: OpMeta{o.id, o.kind.String()}},
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: o.kind == Query, DestructiveHint: new(o.kind == Destructive)}}
	r.env.MCP.AddTool(t, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return r.callTool(ctx, o, req), nil
	})
}

func (r *Registry) callTool(ctx context.Context, o *operation, req *mcp.CallToolRequest) *mcp.CallToolResult {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	requestID := ""
	if req.Extra != nil {
		requestID = requestIDOf(req.Extra.Header)
	}
	res, err := r.agent(ctx, o, req)
	r.log(o.id, Agent, requestID, start, err)
	if err != nil {
		e, inside := toError(err)
		text := e.Message
		if inside {
			r.logCause("mcp", o.id, requestID, err)
			text = "algo ha fallado en " + r.env.Title + "; prueba otra vez"
		}
		return textResult(text, true)
	}
	if q := res.confirm; q != nil {
		out := textResult("No está hecho. Lo tiene que confirmar la persona con el botón que ve en su chat: "+q.Text+
			". Si no ve ningún botón, que lo haga en la web.", true)
		out.Meta = mcp.Meta{MetaConfirm: *q}
		return out
	}
	return textResult(string(res.body), false)
}

func textResult(text string, isError bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: isError}
}

func (r *Registry) agent(ctx context.Context, o *operation, req *mcp.CallToolRequest) (res result, err error) {
	q := &request{op: o, via: Agent, in: o.newIn()}
	if req.Extra != nil {
		q.who = app.UserFrom(req.Extra.Header)
	}
	if !q.who.IsUser() {
		return res, errNoPerson
	}
	if !allowed(ctx, o.kind) {
		return res, errScope
	}
	// Lo que no sea un «no» claro, es que sí: de esto depende que se pregunte.
	outside, said := req.Params.Meta[MetaOutside]
	q.outside = said && outside != false
	body := []byte(req.Params.Arguments)
	if len(body) == 0 || string(body) == "null" {
		body = []byte("{}")
	}
	if len(body) > maxBody {
		return res, app.Bad("Es demasiado largo.")
	}
	if q.raw, err = o.inShape.read(body, q.in, true); err != nil {
		return res, err
	}
	return r.run(ctx, q)
}

// errNoPerson dice lo mismo que las demás tools (app.AddTool).
var errNoPerson = &Error{Code: codeUnauth, Message: "este token no está asociado a ninguna persona: créalo «en nombre de» un usuario en el panel"}
