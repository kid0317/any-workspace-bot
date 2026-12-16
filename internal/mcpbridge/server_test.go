package mcpbridge

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type testBroker struct {
	calls atomic.Int32
	call  func(context.Context, enginegateway.ToolCall) (enginegateway.ToolResult, error)
	specs []enginegateway.ToolSpec
}

func (b *testBroker) Catalog() []enginegateway.ToolSpec {
	if len(b.specs) > 0 {
		return b.specs
	}
	return []enginegateway.ToolSpec{{Namespace: "feishu", Name: "probe", Description: "probe", InputSchema: json.RawMessage(`{"oneOf":[{"type":"object","required":["text"],"properties":{"text":{"type":"string"}}},{"type":"object","required":["value"],"properties":{"value":{"type":"integer"}}}]}`)}}
}
func (b *testBroker) Call(ctx context.Context, call enginegateway.ToolCall) (enginegateway.ToolResult, error) {
	b.calls.Add(1)
	if b.call != nil {
		return b.call(ctx, call)
	}
	return enginegateway.ToolResult{Success: true, Text: string(call.Arguments)}, nil
}

func TestHTTPMCPAcceptsBoundScheduleNamespace(t *testing.T) {
	s := New("http://localhost/mcp")
	b := &testBroker{specs: []enginegateway.ToolSpec{{Namespace: "schedule", Name: "list_own", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`)}}, call: func(_ context.Context, call enginegateway.ToolCall) (enginegateway.ToolResult, error) {
		if call.CanonicalName != toolcatalog.ScheduleToolListOwn {
			t.Fatalf("canonical=%s", call.CanonicalName)
		}
		return enginegateway.ToolResult{Success: true, Text: `{"tasks":[]}`}, nil
	}}
	lease, err := s.Register(context.Background(), "run", "generation", b)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Revoke()
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	token := lease.Params()["capability"].(string)
	_, listed := rpc(t, ts.URL, token, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	tool := listed["result"].(map[string]any)["tools"].([]any)[0].(map[string]any)
	if tool["name"] != "list_own" {
		t.Fatal(tool)
	}
	_, called := rpc(t, ts.URL, token, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_own","arguments":{}}}`)
	if called["result"].(map[string]any)["isError"] != false || b.calls.Load() != 1 {
		t.Fatal(called)
	}
}

func TestHTTPMCPAcceptsBoundHistoryNamespace(t *testing.T) {
	s := New("http://localhost/mcp")
	b := &testBroker{specs: []enginegateway.ToolSpec{{Namespace: "history", Name: "targets_list", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`)}}, call: func(_ context.Context, call enginegateway.ToolCall) (enginegateway.ToolResult, error) {
		if call.CanonicalName != "history.targets_list" {
			t.Fatal(call.CanonicalName)
		}
		return enginegateway.ToolResult{Success: true, Text: `{"items":[]}`}, nil
	}}
	lease, err := s.Register(context.Background(), "history-run", "generation", b)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Revoke()
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	_, got := rpc(t, ts.URL, lease.Params()["capability"].(string), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"targets_list","arguments":{}}}`)
	if got["result"].(map[string]any)["isError"] != false || b.calls.Load() != 1 {
		t.Fatal(got)
	}
}

func rpc(t *testing.T, url, token, body string) (int, map[string]any) {
	t.Helper()
	r, err := http.NewRequest("POST", url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if len(raw) > 0 && strings.Contains(resp.Header.Get("Content-Type"), "application/json") && json.Unmarshal(raw, &value) != nil {
		t.Fatalf("bad response %q", raw)
	}
	return resp.StatusCode, value
}

func TestHTTPMCPBoundCatalogAndCall(t *testing.T) {
	s := New("http://localhost/mcp")
	b := &testBroker{call: func(_ context.Context, c enginegateway.ToolCall) (enginegateway.ToolResult, error) {
		if c.CanonicalName != "feishu.probe" || c.NativeCallID != "3" || c.CallID == "" {
			t.Fatalf("wrong call %+v", c)
		}
		return enginegateway.ToolResult{Success: true, Text: `{"ok":true}`}, nil
	}}
	lease, err := s.Register(context.Background(), "run-a", "gen-a", b)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Revoke()
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	token := lease.Params()["capability"].(string)
	if status, _ := rpc(t, ts.URL, "wrong", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); status != 401 {
		t.Fatal(status)
	}
	_, init := rpc(t, ts.URL, token, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if init["result"].(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Fatal(init)
	}
	status, _ := rpc(t, ts.URL, token, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if status != 202 {
		t.Fatal(status)
	}
	_, listed := rpc(t, ts.URL, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	tool := listed["result"].(map[string]any)["tools"].([]any)[0].(map[string]any)
	if tool["name"] != "probe" || len(tool["inputSchema"].(map[string]any)["oneOf"].([]any)) != 2 {
		t.Fatal(tool)
	}
	if tool["inputSchema"].(map[string]any)["type"] != "object" {
		t.Fatal("MCP inputSchema must declare object while retaining all oneOf branches")
	}
	var original map[string]any
	_ = json.Unmarshal(b.Catalog()[0].InputSchema, &original)
	if _, exists := original["type"]; exists {
		t.Fatal("transport mutated the canonical schema")
	}
	original["type"] = "object"
	if !reflect.DeepEqual(original, tool["inputSchema"]) {
		t.Fatal("transport changed schema branches or constraints")
	}
	_, result := rpc(t, ts.URL, token, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"probe","arguments":{"text":"hello"}}}`)
	if result["result"].(map[string]any)["isError"] != false || b.calls.Load() != 1 {
		t.Fatal(result)
	}
	_, unknown := rpc(t, ts.URL, token, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"other","arguments":{}}}`)
	if unknown["error"] == nil || b.calls.Load() != 1 {
		t.Fatal(unknown)
	}
	lease.Revoke()
	if status, _ := rpc(t, ts.URL, token, `{"jsonrpc":"2.0","id":5,"method":"tools/list"}`); status != 401 {
		t.Fatal(status)
	}
}

func TestRevokeCancelsCallAndRejectsFurtherRequests(t *testing.T) {
	s := New("http://localhost/mcp")
	entered := make(chan struct{})
	exited := make(chan struct{})
	b := &testBroker{call: func(ctx context.Context, _ enginegateway.ToolCall) (enginegateway.ToolResult, error) {
		close(entered)
		<-ctx.Done()
		close(exited)
		return enginegateway.ToolResult{}, ctx.Err()
	}}
	lease, err := s.Register(context.Background(), "run", "generation", b)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		rpc(t, ts.URL, lease.Params()["capability"].(string), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"probe","arguments":{}}}`)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("call not entered")
	}
	lease.Revoke()
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("old callback context was not cancelled")
	}
	<-done
	if status, _ := rpc(t, ts.URL, lease.Params()["capability"].(string), `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); status != 401 {
		t.Fatal(status)
	}
}

func TestSlowCallClearsOnlyMCPWriteDeadline(t *testing.T) {
	s := New("http://localhost/mcp")
	b := &testBroker{call: func(context.Context, enginegateway.ToolCall) (enginegateway.ToolResult, error) {
		time.Sleep(60 * time.Millisecond)
		return enginegateway.ToolResult{Success: true, Text: "done"}, nil
	}}
	lease, err := s.Register(context.Background(), "run", "generation", b)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Revoke()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: s.Handler(), WriteTimeout: 20 * time.Millisecond}
	defer server.Close()
	go server.Serve(listener)
	_, result := rpc(t, "http://"+listener.Addr().String(), lease.Params()["capability"].(string), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"probe","arguments":{}}}`)
	if result["result"] == nil {
		t.Fatal(result)
	}
}

func TestMCPRootUnionExposesActualMediaAndContinuationTypes(t *testing.T) {
	for _, spec := range toolcatalog.All() {
		if spec.Name != "doc_media_insert" && spec.Name != "doc_blocks_list" {
			continue
		}
		var canonical, wire map[string]any
		_ = json.Unmarshal(spec.InputSchema, &canonical)
		_ = json.Unmarshal(inputSchema(spec.InputSchema), &wire)
		properties, _ := wire["properties"].(map[string]any)
		if len(properties) == 0 {
			t.Fatalf("%s missing root typed properties", spec.Name)
		}
		if !reflect.DeepEqual(canonical["oneOf"], wire["oneOf"]) {
			t.Fatal("canonical branches changed")
		}
		fields := map[string]string{"at_revision_id": "integer", "page_size": "integer"}
		if spec.Name == "doc_media_insert" {
			fields = map[string]string{"expected_revision_id": "integer", "scale": "number"}
			if properties["placement"] == nil {
				t.Fatal("placement missing")
			}
		}
		for name, want := range fields {
			if properties[name].(map[string]any)["type"] != want {
				t.Fatalf("%s.%s type missing", spec.Name, name)
			}
		}
	}
}
