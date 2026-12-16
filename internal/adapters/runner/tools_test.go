package runner

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/mcpbridge"
)

type boundToolFixture struct {
	prepared atomic.Bool
	calls    atomic.Int32
}

func (b *boundToolFixture) Catalog() []enginegateway.ToolSpec {
	return []enginegateway.ToolSpec{{Namespace: "feishu", Name: "probe", InputSchema: json.RawMessage(`{"type":"object"}`)}}
}
func (b *boundToolFixture) Call(_ context.Context, c enginegateway.ToolCall) (enginegateway.ToolResult, error) {
	if !b.prepared.Load() {
		return enginegateway.ToolResult{}, fmt.Errorf("called before Prepared")
	}
	b.calls.Add(1)
	return enginegateway.ToolResult{Success: true, Text: "host-result"}, nil
}

func TestRunnerBindsMCPAfterPreparedAndRevokesBeforeTerminal(t *testing.T) {
	dir := t.TempDir()
	python := filepath.Join(dir, "python")
	shim := `#!/usr/bin/python3
import sys
if sys.argv[1]=='-c':print('0.2.193');sys.exit()
exec(compile(open(sys.argv[1]).read(),sys.argv[1],'exec'))
`
	if err := os.WriteFile(python, []byte(shim), 0700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "fixture.py")
	source := `import sys,json,urllib.request
def emit(v): print(json.dumps(v),flush=True)
config={}
for line in sys.stdin:
 r=json.loads(line);p=r.get('params',{});method=r['method'];value={}
 if method=='configure':
  assert 'tools' not in p
  config=p;value={'protocol_version':1,**p}
 if method=='run':
  tools=p['tools'];assert tools['capability'] not in p['prompt']
  request=urllib.request.Request(tools['endpoint'],data=json.dumps({'jsonrpc':'2.0','id':1,'method':'tools/call','params':{'name':'probe','arguments':{}}}).encode(),headers={'Authorization':'Bearer '+tools['capability'],'Content-Type':'application/json'})
  with urllib.request.urlopen(request) as response: result=json.load(response)
  assert result['result']['content'][0]['text']=='host-result'
  emit({'id':r['id'],'result':{'accepted':True}})
  emit({'event':'native.session','data':{'session_id':'mcp-native'},'run_id':p['run_id'],'process_generation':config['process_generation']})
  emit({'event':'run.terminal','data':{'status':'completed','native_terminal':True,'session_id':'mcp-native','final_text':'mcp complete'},'run_id':p['run_id'],'process_generation':config['process_generation']})
  continue
 emit({'id':r['id'],'result':value})
`
	if err := os.WriteFile(script, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mcp := mcpbridge.New("http://" + listener.Addr().String() + "/mcp")
	server := &http.Server{Handler: mcp.Handler()}
	go server.Serve(listener)
	defer server.Close()
	hash := sha256.Sum256([]byte(shim))
	p := domain.Profile{ID: "claude@mcp-fixture", Engine: "claude", SDKVersion: "0.2.193", RuntimeVersion: "2.1.346", RuntimeExecutable: python, RuntimeSHA256: fmt.Sprintf("%x", hash), PythonExecutable: python, RunnerPath: script, Endpoint: "https://example.invalid", Model: "glm-5.3"}
	a := NewAdapter("claude", func(domain.Profile) (string, error) { return "fixture-key", nil })
	a.SetToolServer(mcp)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := a.Open(ctx, domain.Session{ID: "s", AppID: "a", ChannelID: "c", Engine: "claude", Profile: p, WorkspaceDir: dir, StateStoreRef: filepath.Join(dir, "state")})
	if err != nil {
		t.Fatal(err)
	}
	b := &boundToolFixture{}
	h, err := a.Run(ctx, s, enginegateway.RunInput{RunID: "tools-run", Tools: b, Prepared: func(domain.NativeExecution) error { b.prepared.Store(true); return nil }, Messages: []domain.Input{{Text: "invoke bound tool"}}})
	if err != nil {
		t.Fatal(err)
	}
	for range h.Events() {
	}
	terminal, err := h.WaitTerminal(ctx)
	if err != nil || terminal.State != "succeeded" || b.calls.Load() != 1 {
		t.Fatalf("terminal=%+v calls=%d err=%v", terminal, b.calls.Load(), err)
	}
}
