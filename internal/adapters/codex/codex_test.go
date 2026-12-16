package codex

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeProtocolFinalAndEarlyTurnEvents(t *testing.T) {
	script := `#!/usr/bin/python3
import sys,json
if '--version' in sys.argv: print('codex-cli 0.166.0');sys.exit()
assert any('stream_idle_timeout_ms=18000000' in x for x in sys.argv)
assert 'web_search="live"' in sys.argv
assert 'features.multi_agent=true' in sys.argv
assert any(x.startswith('model_providers.anybot=') for x in sys.argv)
def emit(x): print(json.dumps(x),flush=True)
injected=False
for line in sys.stdin:
 r=json.loads(line);m=r.get('method');p=r.get('params',{});v={}
 if m=='thread/backgroundTerminals/list':v={'data':[]}
 if m in ('thread/start','thread/resume'):
  assert p['sandbox']=='danger-full-access' and p['approvalPolicy']=='never'
  v={'thread':{'id':p.get('threadId','native-thread')},'model':p['model'],'modelProvider':'anybot','cwd':p['cwd']}
 if m=='thread/start':assert p['dynamicTools']==[]
 if m=='thread/inject_items':
  item=p['items'][0];assert item['role']=='developer' and 'glm-5.3' in item['content'][0]['text'];injected=True
 if m=='turn/start':
  assert p['effort']=='high'
  assert injected;injected=False
  for method,item in [('item/started',{'id':'comment','type':'agentMessage','phase':'commentary','text':''}),('item/completed',{'id':'comment','type':'agentMessage','phase':'commentary','text':'Checking files.'})]:emit({'method':method,'params':{'threadId':p['threadId'],'turnId':'turn','item':item}})
  for x in [{'method':'item/agentMessage/delta','params':{'threadId':p['threadId'],'turnId':'turn','itemId':'final','delta':'answer'}},{'method':'turn/completed','params':{'threadId':p['threadId'],'turn':{'id':'turn','status':'completed','items':[{'type':'agentMessage','id':'first','text':'progress'},{'type':'agentMessage','id':'final','phase':'final_answer','text':'answer'}]}}}]:emit(x)
  v={'turn':{'id':'turn'}}
 if 'id' in r:emit({'id':r['id'],'result':v})
`
	path := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(script))
	p := domain.Profile{ID: "codex@fixture", Engine: "codex", Provider: "glm", RuntimeExecutable: path, RuntimeVersion: "0.166.0", RuntimeSHA256: fmt.Sprintf("%x", hash), Model: "glm-5.3", Endpoint: "https://example.invalid", StateRoot: t.TempDir(), ReasoningEffort: "high"}
	a := New(func(domain.Profile) (string, error) { return "fixture-key", nil })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer a.Close(ctx)
	s, err := a.Open(ctx, domain.Session{ID: "s", AppID: "a", ChannelID: "c", Engine: "codex", Profile: p, WorkspaceDir: t.TempDir(), StateStoreRef: filepath.Join(p.StateRoot, p.ID)})
	if err != nil || s.NativeID != "native-thread" {
		t.Fatalf("open: %+v %v", s, err)
	}
	_, err = a.Run(ctx, s, enginegateway.RunInput{RunID: "must-not-submit", Prepared: func(x domain.NativeExecution) error {
		if x.PID == 0 || x.ProcessGeneration == "" {
			t.Fatal("missing prepared ownership")
		}
		return errors.New("persist_failed")
	}})
	if err == nil {
		t.Fatal("submitted native input after the durable prepare gate failed")
	}
	h, err := a.Run(ctx, s, enginegateway.RunInput{RunID: "r", Messages: []domain.Input{{Text: "task"}}})
	if err != nil {
		t.Fatal(err)
	}
	final := ""
	started := false
	commentary := false
	for e := range h.Events() {
		if e.Type == "run_started" {
			started = true
		}
		if e.Type == "final" {
			final = e.Text
		}
		if e.Type == "message" && e.ItemID == "comment" && e.Phase == "commentary" && e.Text == "Checking files." {
			commentary = true
		}
	}
	term, err := h.WaitTerminal(ctx)
	if err != nil || term.State != "succeeded" || final != "answer" || !started || !commentary {
		t.Fatalf("wrong final: %q %+v %v", final, term, err)
	}
	s, err = a.Resume(ctx, s)
	if err != nil || s.NativeID != "native-thread" {
		t.Fatal("resume changed native identity")
	}
}

func TestUserAndCompactionItemsAreNotToolProgress(t *testing.T) {
	for _, kind := range []string{"userMessage", "agentMessage", "reasoning", "contextCompaction"} {
		if isToolItem(kind) {
			t.Errorf("%s incorrectly shown as a tool", kind)
		}
	}
	if !isToolItem("commandExecution") || !isToolItem("fileChange") {
		t.Fatal("real tool progress hidden")
	}
	if !strings.Contains(enginegateway.RuntimeInstructions(domain.Profile{Engine: "codex", Provider: "glm", Model: "glm-5.3"}), "glm-5.3") {
		t.Fatal("actual route missing")
	}
}

func TestCancelDuringContextInjectionDoesNotSubmitTurn(t *testing.T) {
	script := `#!/usr/bin/python3
import sys,json,time,pathlib
if '--version' in sys.argv: print('codex-cli 0.166.0');sys.exit()
for line in sys.stdin:
 r=json.loads(line);m=r.get('method');p=r.get('params',{});v={}
 if m=='thread/backgroundTerminals/list':v={'data':[]}
 if m=='thread/start':v={'thread':{'id':'thread'},'model':p['model'],'modelProvider':'anybot','cwd':p['cwd']}
 if m=='thread/inject_items':pathlib.Path('inject-seen').touch();time.sleep(.25)
 if m=='turn/start':pathlib.Path('query-started').touch();v={'turn':{'id':'turn'}}
 if 'id' in r:print(json.dumps({'id':r['id'],'result':v}),flush=True)
`
	root := t.TempDir()
	path := filepath.Join(root, "codex")
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(script))
	p := domain.Profile{ID: "p", Engine: "codex", Provider: "glm", Model: "glm-5.3", RuntimeExecutable: path, RuntimeVersion: "0.166.0", RuntimeSHA256: fmt.Sprintf("%x", hash), Endpoint: "https://example.invalid", StateRoot: root}
	a := New(func(domain.Profile) (string, error) { return "fixture-key", nil })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	defer a.Close(ctx)
	s, err := a.Open(ctx, domain.Session{ID: "s", AppID: "a", ChannelID: "c", Profile: p, WorkspaceDir: root})
	if err != nil {
		t.Fatal(err)
	}
	h, err := a.Run(ctx, s, enginegateway.RunInput{RunID: "r", Messages: []domain.Input{{Text: "must not submit"}}})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err = os.Stat(filepath.Join(root, "p", "inject-seen")); err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("injection did not start")
		}
		time.Sleep(time.Millisecond)
	}
	if err = a.Interrupt(ctx, h); err != nil {
		t.Fatal(err)
	}
	for range h.Events() {
	}
	terminal, err := h.WaitTerminal(ctx)
	if err != nil || terminal.State != "cancelled" || terminal.ErrorCode != "cancelled_before_native_start" {
		t.Fatalf("unexpected pre-start result: %+v %v", terminal, err)
	}
	if _, err = os.Stat(filepath.Join(root, "p", "query-started")); !os.IsNotExist(err) {
		t.Fatal("submitted model query after cancellation")
	}
}
