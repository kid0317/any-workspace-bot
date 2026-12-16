package runner

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

type annotationFixture struct {
	specs    []enginegateway.ToolSpec
	received json.RawMessage
	strict   bool
}

func (b *annotationFixture) Catalog() []enginegateway.ToolSpec { return b.specs }
func (b *annotationFixture) Call(_ context.Context, c enginegateway.ToolCall) (enginegateway.ToolResult, error) {
	b.received = c.Arguments
	if b.strict {
		var args struct {
			Text string `json:"text"`
		}
		decoder := json.NewDecoder(strings.NewReader(string(c.Arguments)))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&args) != nil {
			return enginegateway.ToolResult{}, errors.New("business_arguments_rejected")
		}
	}
	return enginegateway.ToolResult{Success: true, Text: "ok"}, nil
}

func TestAntigravityAnnotationsAreRemovedWithoutRelaxingBusinessArguments(t *testing.T) {
	base := &annotationFixture{strict: true, specs: []enginegateway.ToolSpec{{Namespace: "feishu", Name: "message_send_current_channel", InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"additionalProperties":false}`)}}}
	wrapped := antigravityToolBroker(base)
	call := enginegateway.ToolCall{CanonicalName: "feishu.message_send_current_channel", Arguments: json.RawMessage(`{"text":"hello","toolAction":"sending","toolSummary":"sent"}`)}
	if _, err := wrapped.Call(context.Background(), call); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(base.received, &got)
	if len(got) != 1 || got["text"] != "hello" {
		t.Fatal(got)
	}
	call.Arguments = json.RawMessage(`{"text":"hello","toolAction":"sending","unexpected":true}`)
	if _, err := wrapped.Call(context.Background(), call); err == nil {
		t.Fatal("other unknown business fields were hidden")
	}
}

func TestAntigravityKeepsAnnotationsIfDeclaredByCanonicalSchema(t *testing.T) {
	for _, schema := range []string{`{"type":"object","properties":{"toolSummary":{"type":"string"}}}`, `{"oneOf":[{"type":"object","properties":{"toolSummary":{"type":"string"}}}]}`} {
		base := &annotationFixture{specs: []enginegateway.ToolSpec{{Namespace: "feishu", Name: "declared", InputSchema: json.RawMessage(schema)}}}
		wrapped := antigravityToolBroker(base)
		_, err := wrapped.Call(context.Background(), enginegateway.ToolCall{CanonicalName: "feishu.declared", Arguments: json.RawMessage(`{"toolSummary":"business value","toolAction":"native note","expected_revision_id":"7"}`)})
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		_ = json.Unmarshal(base.received, &got)
		if got["toolSummary"] != "business value" || got["toolAction"] != nil || got["expected_revision_id"] != "7" {
			t.Fatal("business values were coerced or removed", got)
		}
	}
}
