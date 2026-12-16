package runner

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSDKAdapterPersistsNativeIdentityAndUsageAndClosesItsProcess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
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
	source := `import sys,json,os
assert os.environ['HOME']==` + fmt.Sprintf("%q", os.Getenv("HOME")) + `
def emit(x):print(json.dumps(x),flush=True)
config={}
for line in sys.stdin:
 r=json.loads(line);p=r.get('params',{});m=r['method'];value={}
 if m=='configure':
  assert 'glm-5.3' in p.get('system_prompt_append','') and 'claude' in p.get('system_prompt_append','')
  assert p['model_request_timeout_ms']==18000000
  config=p;value={'protocol_version':1,**p}
 if m=='run':
  value={'accepted':True}
  for kind,data in [('native.session',{'session_id':'native-real'}),('text.delta',{'delta':'public pre-tool message'}),('native.tool',{'name':'read_file','stage':'start'}),('text.delta',{'delta':'preview'}),('native.tool',{'stage':'result'}),('usage',{'tokens':{'input_tokens':3,'output_tokens':4}}),('run.terminal',{'status':'completed','native_terminal':True,'session_id':'native-real','final_text':'actual final'})]:emit({'event':kind,'data':data,'run_id':p['run_id'],'process_generation':config['process_generation']})
 emit({'id':r['id'],'result':value})
`
	if err := os.WriteFile(script, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(shim))
	p := domain.Profile{ID: "claude@fixture", Engine: "claude", SDKVersion: "0.2.193", RuntimeVersion: "2.1.346", RuntimeExecutable: python, RuntimeSHA256: fmt.Sprintf("%x", hash), PythonExecutable: python, RunnerPath: script, Endpoint: "https://example.invalid", Model: "glm-5.3"}
	a := NewAdapter("claude", func(domain.Profile) (string, error) { return "fixture-key", nil })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := a.Open(ctx, domain.Session{ID: "s", AppID: "a", ChannelID: "c", Engine: "claude", Profile: p, WorkspaceDir: t.TempDir(), StateStoreRef: filepath.Join(dir, "state")})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Run(ctx, s, enginegateway.RunInput{RunID: "must-not-submit", Prepared: func(x domain.NativeExecution) error {
		if x.PID == 0 || x.ProcessGeneration == "" {
			t.Fatal("missing prepared ownership")
		}
		return errors.New("persist_failed")
	}})
	if err == nil {
		t.Fatal("submitted SDK input after the durable prepare gate failed")
	}
	h, err := a.Run(ctx, s, enginegateway.RunInput{RunID: "r", Messages: []domain.Input{{Text: "task"}}})
	if err != nil {
		t.Fatal(err)
	}
	final := ""
	public := ""
	for e := range h.Events() {
		if e.Type == "session_ready" {
			s.NativeID = e.NativeID
			s.State = "active"
		}
		if e.Type == "final" {
			final = e.Text
		}
		if e.Type == "message" && e.Phase == "commentary" {
			public += e.Text
		}
	}
	term, err := h.WaitTerminal(ctx)
	if err != nil || term.State != "succeeded" || term.Usage == nil || *term.Usage.InputTokens != 3 || final != "actual final" || public != "public pre-tool message" || term.Execution.CleanupState != "owned_processes_exited" {
		t.Fatalf("native result lost: %+v final=%q err=%v", term, final, err)
	}
	if processIdentity(term.Execution.PID) != "" {
		t.Fatal("owned runner still alive")
	}
	if _, err = a.Resume(ctx, s); err != nil {
		t.Fatal("persisted native ID could not be resumed", err)
	}
	wrong := s
	wrong.NativeID = "wrong"
	if _, err = a.Resume(ctx, wrong); err == nil {
		t.Fatal("wrong native ID was accepted")
	}
}
