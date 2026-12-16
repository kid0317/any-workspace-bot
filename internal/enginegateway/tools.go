package enginegateway

import (
	"context"
	"encoding/json"
)

// ToolSpec is the single business definition shared by native serializers.
type ToolSpec struct {
	Namespace   string          `json:"namespace"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type ToolCall struct {
	CallID, CanonicalName, NativeCallID string
	Arguments                           json.RawMessage
}

type ToolResult struct {
	Success bool
	Text    string
}

// ToolBroker is already bound by the host to one concrete Session and Run.
type ToolBroker interface {
	Catalog() []ToolSpec
	Call(context.Context, ToolCall) (ToolResult, error)
}
