package runner

import (
	"context"
	"encoding/json"

	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

// Antigravity adds these two execution annotations to MCP arguments. They are
// native protocol metadata, not parameters in the shared Feishu catalog.
type annotatedToolBroker struct {
	enginegateway.ToolBroker
	remove map[string][]string
}

func antigravityToolBroker(broker enginegateway.ToolBroker) enginegateway.ToolBroker {
	b := &annotatedToolBroker{ToolBroker: broker, remove: make(map[string][]string)}
	for _, spec := range broker.Catalog() {
		for _, name := range []string{"toolAction", "toolSummary"} {
			if !declaresArgument(spec.InputSchema, name) {
				b.remove[spec.Namespace+"."+spec.Name] = append(b.remove[spec.Namespace+"."+spec.Name], name)
			}
		}
	}
	return b
}

func declaresArgument(raw json.RawMessage, name string) bool {
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		OneOf      []json.RawMessage          `json:"oneOf"`
	}
	if json.Unmarshal(raw, &schema) != nil {
		return false
	}
	if _, declared := schema.Properties[name]; declared {
		return true
	}
	for _, branch := range schema.OneOf {
		if declaresArgument(branch, name) {
			return true
		}
	}
	return false
}

func (b *annotatedToolBroker) Call(ctx context.Context, call enginegateway.ToolCall) (enginegateway.ToolResult, error) {
	var args map[string]json.RawMessage
	if json.Unmarshal(call.Arguments, &args) == nil {
		changed := false
		for _, name := range b.remove[call.CanonicalName] {
			if _, exists := args[name]; exists {
				delete(args, name)
				changed = true
			}
		}
		if changed {
			if raw, err := json.Marshal(args); err == nil {
				call.Arguments = raw
			}
		}
	}
	return b.ToolBroker.Call(ctx, call)
}
