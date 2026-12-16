package codex

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/kid0317/any-workspace-bot/internal/adapters/runner"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type nativeRun struct {
	events      chan runner.Frame
	tools       enginegateway.ToolBroker
	toolCtx     context.Context
	cancelTools context.CancelFunc
	toolMu      sync.Mutex
	toolClosing bool
	toolCalls   sync.WaitGroup
}

// Calls are dispatched only after turn/start identifies the concrete turn.
// Early requests stay in the existing per-thread event queue; the pool reader
// continues serving RPC replies and unrelated threads while Go tools execute.
func (r *nativeRun) startTool(p *pool, frame runner.Frame, threadID, turnID string, handle *enginegateway.Handle, filter *enginegateway.SecretFilter) {
	var call struct {
		ThreadID  string          `json:"threadId"`
		TurnID    string          `json:"turnId"`
		CallID    string          `json:"callId"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	respond := func(result enginegateway.ToolResult) {
		raw, _ := json.Marshal(map[string]any{"id": frame.ID, "result": result})
		handle.Emit(enginegateway.Event{Type: "native_evidence", Text: "response:item/tool/call", NativeMetadata: filter.Raw(raw)})
		p.toolResponse(frame.ID, result)
	}
	reject := func() { respond(enginegateway.ToolResult{Text: "tool call rejected"}) }
	if json.Unmarshal(frame.Params, &call) != nil || call.ThreadID != threadID || call.TurnID != turnID || call.CallID == "" || !json.Valid(call.Arguments) {
		reject()
		return
	}
	canonical, valid := toolcatalog.Canonical(call.Tool)
	if !valid || r.tools == nil {
		reject()
		return
	}
	allowed := false
	for _, spec := range r.tools.Catalog() {
		if spec.Namespace+"."+spec.Name == canonical {
			allowed = true
			break
		}
	}
	if !allowed {
		reject()
		return
	}
	r.toolMu.Lock()
	stopped := r.toolClosing || r.toolCtx.Err() != nil
	select {
	case <-handle.StopRequested():
		stopped = true
	default:
	}
	if stopped {
		r.toolMu.Unlock()
		reject()
		return
	}
	r.toolCalls.Add(1)
	r.toolMu.Unlock()
	go func() {
		defer r.toolCalls.Done()
		result, err := r.tools.Call(r.toolCtx, enginegateway.ToolCall{CallID: call.CallID, NativeCallID: call.CallID, CanonicalName: canonical, Arguments: call.Arguments})
		if err != nil {
			result = enginegateway.ToolResult{Text: "tool call failed or was cancelled"}
		}
		respond(result)
	}()
}

func (r *nativeRun) stopTools() {
	r.toolMu.Lock()
	r.toolClosing = true
	r.cancelTools()
	r.toolMu.Unlock()
}

func (r *nativeRun) closeTools() {
	r.stopTools()
	r.toolCalls.Wait()
}

func (p *pool) toolResponse(id json.RawMessage, result enginegateway.ToolResult) {
	raw, _ := json.Marshal(map[string]any{
		"success":      result.Success,
		"contentItems": []any{map[string]string{"type": "inputText", "text": result.Text}},
	})
	_ = p.client.Send(runner.Frame{ID: id, Result: raw})
}
