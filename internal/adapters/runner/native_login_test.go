package runner

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

func TestNativeACPRouteDoesNotRequireSDKOrProviderKey(t *testing.T) {
	root := t.TempDir()
	runtime := filepath.Join(root, "agy")
	raw := []byte("#!/bin/sh\nprintf '1.5.30\\n'\n")
	if os.WriteFile(runtime, raw, 0700) != nil {
		t.Fatal("runtime fixture")
	}
	auth := filepath.Join(root, "logged-cli")
	os.Mkdir(auth, 0700)
	script := filepath.Join(root, "runner.py")
	source := `import os,json,sys
cfg={}
for line in sys.stdin:
 r=json.loads(line);p=r.get('params',{});v={}
 if r['method']=='configure':
  assert p['auth_mode']=='local_login' and p['auth_state_dir'].endswith('logged-cli')
  assert not os.environ.get('ANYBOT_PROVIDER_KEY')
  assert os.environ['HOME']==` + fmt.Sprintf("%q", os.Getenv("HOME")) + `
  cfg=p;v={'protocol_version':1,**p}
 if r['method']=='run':
  for kind,data in [('native.session',{'session_id':'native-id'}),('text.delta',{'delta':'native answer'}),('run.terminal',{'session_id':'native-id','status':'completed','native_terminal':True,'final_text':'native answer'})]:
   print(json.dumps({'event':kind,'run_id':p['run_id'],'process_generation':cfg['process_generation'],'data':data}),flush=True)
 print(json.dumps({'id':r['id'],'result':v}),flush=True)
`
	os.WriteFile(script, []byte(source), 0600)
	hash := sha256.Sum256(raw)
	p := domain.Profile{ID: "native-google", Engine: "antigravity", Provider: "google", Model: "native-model", AuthMode: "local_login", AuthStateDir: auth, ConnectionMode: "native_login", RuntimeExecutable: runtime, RuntimeVersion: "1.5.30", RuntimeSHA256: fmt.Sprintf("%x", hash), PythonExecutable: "/usr/bin/python3", RunnerPath: script}
	a := NewAdapter("antigravity", func(domain.Profile) (string, error) { t.Fatal("native key lookup"); return "", nil })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer a.Close(ctx)
	s, err := a.Open(ctx, domain.Session{ID: "s", AppID: "a", ChannelID: "c", Engine: "antigravity", Profile: p, WorkspaceDir: root, StateStoreRef: filepath.Join(root, "bot-state")})
	if err != nil {
		t.Fatal(err)
	}
	h, err := a.Run(ctx, s, enginegateway.RunInput{RunID: "r", Messages: []domain.Input{{Text: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
	started, ready := false, false
	for event := range h.Events() {
		if event.Type == "session_ready" {
			if started {
				t.Fatal("ACP binding incorrectly marked prompt started")
			}
			ready = true
		}
		if event.Type == "run_started" {
			if !ready {
				t.Fatal("ACP activity preceded session binding")
			}
			started = true
		}
	}
	term, err := h.WaitTerminal(ctx)
	if err != nil || term.State != "succeeded" || !started {
		t.Fatalf("native route did not execute: %+v %v", term, err)
	}
}
