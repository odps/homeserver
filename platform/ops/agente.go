package ops

import "time"

// Lo que comparten una app con operaciones y el asistente.
const (
	MetaOp      = "homeserver/op"      // en _meta de la tool: OpMeta
	MetaOutside = "homeserver/outside" // en _meta de la llamada: true si la conversación ha leído algo de fuera
	MetaConfirm = "homeserver/confirm" // en _meta del resultado: ConfirmMeta
	ConfirmPath = "/interno/ops/confirmar"
)

// OpMeta dice qué operación hay detrás de una tool.
type OpMeta struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // query | command | destructive
}

// ConfirmMeta es lo que hace falta para dibujar el botón. El código (ID) no va nunca en
// el texto del resultado, que es lo que lee el modelo.
type ConfirmMeta struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Text      string    `json:"text"`
	Kind      string    `json:"kind"`
	ExpiresAt time.Time `json:"expires_at"` // para enseñarlo; quien decide es la app
}

// ConfirmRequest es lo que manda el asistente cuando la persona pulsa.
type ConfirmRequest struct {
	User   string `json:"user"`
	ID     string `json:"id"`
	Cancel bool   `json:"cancel,omitzero"`
}

// ConfirmReply es la respuesta, con 200; si no, el error de siempre.
type ConfirmReply struct {
	Done  bool   `json:"done"` // false: era un «No»
	Title string `json:"title"`
	Text  string `json:"text"`
	Tool  string `json:"tool"`
}
