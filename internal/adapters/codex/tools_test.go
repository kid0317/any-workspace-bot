package codex

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

type testToolBroker struct {
	mu    sync.Mutex
	calls []enginegateway.ToolCall
	call  func(context.Context, enginegateway.ToolCall) (enginegateway.ToolResult, error)
}

func (b *testToolBroker) Catalog() []enginegateway.ToolSpec {
	return []enginegateway.ToolSpec{{Namespace: "feishu", Name: "doc_read", InputSchema: json.RawMessage(`{"type":"object"}`)}}
}

func (b *testToolBroker) Call(ctx context.Context, call enginegateway.ToolCall) (enginegateway.ToolResult, error) {
	b.mu.Lock()
	b.calls = append(b.calls, call)
	b.mu.Unlock()
	if b.call != nil {
		return b.call(ctx, call)
	}
	return enginegateway.ToolResult{Success: true, Text: "verified document"}, nil
}

func toolFixture(t *testing.T, body string) (*Adapter, domain.Session, context.Context) {
	t.Helper()
	script := "#!/usr/bin/python3\n" + body
	root := t.TempDir()
	path := filepath.Join(root, "codex")
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(script))
	p := domain.Profile{ID: "tool-profile", Engine: "codex", ToolCatalog: "feishu28-v1", Provider: "glm", Model: "glm-5.3", RuntimeExecutable: path, RuntimeVersion: "0.166.0", RuntimeSHA256: fmt.Sprintf("%x", hash), Endpoint: "https://example.invalid", StateRoot: root}
	a := New(func(domain.Profile) (string, error) { return "fixture-key", nil })
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	t.Cleanup(func() {
		cancel()
		closeCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = a.Close(closeCtx)
	})
	s, err := a.Open(ctx, domain.Session{ID: "s", AppID: "a", ChannelID: "c", Engine: "codex", Profile: p, WorkspaceDir: root})
	if err != nil {
		t.Fatalf("tool open: %v", err)
	}
	return a, s, ctx
}

func TestDynamicToolsCallbackKeepsRPCIdentityAndRunBinding(t *testing.T) {
	a, s, ctx := toolFixture(t, `import sys,json
if '--version' in sys.argv: print('codex-cli 0.166.0');sys.exit()
def emit(x): print(json.dumps(x),flush=True)
def callback(i,turn,tool): emit({'id':i,'method':'item/tool/call','params':{'threadId':'thread','turnId':turn,'callId':i,'tool':tool,'arguments':{'document_url':'https://example.feishu.cn/docx/test'}}})
for line in sys.stdin:
 r=json.loads(line);m=r.get('method');p=r.get('params',{});v={}
 if m=='thread/backgroundTerminals/list':v={'data':[]}
 if m=='thread/start':
  assert len(p['dynamicTools'])==28
  assert all(x['namespace']=='feishu' and x['inputSchema'] and x['description'] for x in p['dynamicTools'])
  v={'thread':{'id':'thread'},'model':p['model'],'modelProvider':'anybot','cwd':p['cwd']}
 if m=='turn/start':
  callback('old-turn','previous','doc_read')
  callback('unknown-tool','turn','not_a_tool')
  callback('rpc-42','turn','feishu.doc_read')
  v={'turn':{'id':'turn'}}
 if m is None:
  out=r.get('result',{})
  if r['id'] in ('old-turn','unknown-tool'):assert out['success'] is False
  if r['id']=='rpc-42':
   assert out=={'success':True,'contentItems':[{'type':'inputText','text':'verified document'}]}
   emit({'method':'turn/completed','params':{'threadId':'thread','turn':{'id':'turn','status':'completed','items':[{'type':'agentMessage','phase':'final_answer','text':'done'}]}}})
  continue
 if 'id' in r:emit({'id':r['id'],'result':v})
`)
	b := &testToolBroker{}
	h, err := a.Run(ctx, s, enginegateway.RunInput{RunID: "r", Messages: []domain.Input{{Text: "read"}}, Tools: b})
	if err != nil {
		t.Fatal(err)
	}
	for range h.Events() {
	}
	terminal, err := h.WaitTerminal(ctx)
	if err != nil || terminal.State != "succeeded" {
		t.Fatalf("terminal: %+v %v", terminal, err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) != 1 || b.calls[0].CanonicalName != "feishu.doc_read" || b.calls[0].CallID != "rpc-42" || b.calls[0].NativeCallID != "rpc-42" {
		t.Fatalf("wrong routed callbacks: %+v", b.calls)
	}
}

func TestCancelledRunDrainsAdmittedToolBeforeTerminal(t *testing.T) {
	a, s, ctx := toolFixture(t, `import sys,json
if '--version' in sys.argv: print('codex-cli 0.166.0');sys.exit()
def emit(x): print(json.dumps(x),flush=True)
for line in sys.stdin:
 r=json.loads(line);m=r.get('method');p=r.get('params',{});v={}
 if m=='thread/backgroundTerminals/list':v={'data':[]}
 if m=='thread/start':
  assert len(p['dynamicTools'])==28
  v={'thread':{'id':'thread'},'model':p['model'],'modelProvider':'anybot','cwd':p['cwd']}
 if m=='turn/start':
  v={'turn':{'id':'turn'}}
  emit({'id':'slow-tool','method':'item/tool/call','params':{'threadId':'thread','turnId':'turn','callId':'slow-tool','tool':'doc_read','arguments':{}}})
 if m=='turn/interrupt':
  emit({'id':'late-tool','method':'item/tool/call','params':{'threadId':'thread','turnId':'turn','callId':'late-tool','tool':'doc_read','arguments':{}}})
  emit({'method':'turn/completed','params':{'threadId':'thread','turn':{'id':'turn','status':'interrupted','items':[]}}})
 if 'id' in r and m:emit({'id':r['id'],'result':v})
`)
	entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	b := &testToolBroker{call: func(toolCtx context.Context, _ enginegateway.ToolCall) (enginegateway.ToolResult, error) {
		close(entered)
		<-toolCtx.Done()
		close(cancelled)
		<-release
		return enginegateway.ToolResult{}, toolCtx.Err()
	}}
	h, err := a.Run(ctx, s, enginegateway.RunInput{RunID: "r", Messages: []domain.Input{{Text: "read"}}, Tools: b})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for range h.Events() {
		}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("tool not admitted")
	}
	if err = a.Interrupt(ctx, h); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("tool context not cancelled")
	}
	short, stop := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stop()
	if _, err = h.WaitTerminal(short); err == nil {
		t.Fatal("terminal released while Go tool remained in flight")
	}
	close(release)
	terminal, err := h.WaitTerminal(ctx)
	if err != nil || terminal.State != "cancelled" {
		t.Fatalf("terminal: %+v %v", terminal, err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) != 1 {
		t.Fatalf("late callback entered broker: %d", len(b.calls))
	}
}
