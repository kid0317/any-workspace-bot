package codex

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"reflect"
	"testing"
)

func TestCancelledTurnConfirmsTerminalCleanupWithoutClosingSharedPool(t *testing.T) {
	for _, scenario := range []string{"interrupted", "completed", "still_running", "readback_error"} {
		t.Run(scenario, func(t *testing.T) {
			a, s, ctx := toolFixture(t, `import sys,json
if '--version' in sys.argv: print('codex-cli 0.166.0');sys.exit()
def emit(x): print(json.dumps(x),flush=True)
active=False; stopped=False
scenario='`+scenario+`'
for line in sys.stdin:
 r=json.loads(line);m=r.get('method');p=r.get('params',{});v={}
 if m=='thread/start':v={'thread':{'id':'thread'},'model':p['model'],'modelProvider':'anybot','cwd':p['cwd']}
 if m=='thread/backgroundTerminals/list':
  v={'data':[{'processId':'old'}]+([{'processId':'new'}] if active else [])}
  if stopped and scenario=='readback_error':v={}
 if m=='turn/start':active=True;v={'turn':{'id':'turn'}}
 if m=='turn/interrupt':emit({'method':'turn/completed','params':{'threadId':'thread','turn':{'id':'turn','status':'completed' if scenario=='completed' else 'interrupted','items':[]}}})
 if m=='thread/backgroundTerminals/terminate':
  assert p['processId']=='new' and p['threadId']=='thread'
  stopped=True;active=scenario=='still_running';v={'terminated':True}
 if 'id' in r and m:emit({'id':r['id'],'result':v})
`)
			h, err := a.Run(ctx, s, enginegateway.RunInput{RunID: "r", Messages: []domain.Input{{Text: "task"}}, Tools: &testToolBroker{}})
			if err != nil {
				t.Fatal(err)
			}
			for ev := range h.Events() {
				if ev.Type == "run_started" {
					if err := a.Interrupt(ctx, h); err != nil {
						t.Fatal(err)
					}
				}
			}
			terminal, err := h.WaitTerminal(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "still_running" || scenario == "readback_error" {
				if terminal.State != "needs_review" || terminal.Execution.CleanupState != "unconfirmed" {
					t.Fatalf("false stop success: %+v", terminal)
				}
			} else if terminal.Execution.CleanupState != "run_terminals_stopped" {
				t.Fatalf("cleanup missing: %+v", terminal)
			}
			if !a.pools[s.Profile.ID].client.Alive() {
				t.Fatal("cancel killed shared pool")
			}
		})
	}
}

func TestBackgroundTerminalCleanupPreservesBaselineAndReadsAllPages(t *testing.T) {
	for _, scenario := range []string{"stopped", "already_exited", "still_running", "terminate_error", "invalid_response", "readback_error"} {
		t.Run(scenario, func(t *testing.T) {
			phase, calls := 0, []string{}
			call := func(_ context.Context, method string, params any) (json.RawMessage, error) {
				p, _ := json.Marshal(params)
				var args map[string]any
				_ = json.Unmarshal(p, &args)
				if args["threadId"] != "target-thread" {
					t.Fatal("wrong thread")
				}
				if method == "thread/backgroundTerminals/terminate" {
					calls = append(calls, args["processId"].(string))
					phase++
					if scenario == "terminate_error" {
						return nil, errors.New("offline")
					}
					if scenario == "invalid_response" {
						return json.RawMessage(`{}`), nil
					}
					return json.RawMessage(`{"terminated":` + map[bool]string{true: "true", false: "false"}[scenario != "already_exited"] + `}`), nil
				}
				if phase > 0 && scenario == "readback_error" {
					return nil, errors.New("offline")
				}
				if args["cursor"] == nil {
					return json.RawMessage(`{"data":[{"processId":"old-job"}],"nextCursor":"page2"}`), nil
				}
				if phase == 0 || scenario == "still_running" {
					return json.RawMessage(`{"data":[{"processId":"new-job"}]}`), nil
				}
				return json.RawMessage(`{"data":[]}`), nil
			}
			err := stopRunTerminals(context.Background(), call, "target-thread", map[string]bool{"old-job": true})
			wantSuccess := scenario == "stopped" || scenario == "already_exited"
			if (err == nil) != wantSuccess || !reflect.DeepEqual(calls, []string{"new-job"}) {
				t.Fatalf("calls %v, error %v", calls, err)
			}
		})
	}
}

func TestBackgroundTerminalInvalidBaselineIsNotEmpty(t *testing.T) {
	for _, response := range []string{`{}`, `{"data":null}`, `{"data":[{}]}`, `{"data":[],"nextCursor":"loop"}`} {
		_, err := backgroundTerminals(context.Background(), func(context.Context, string, any) (json.RawMessage, error) { return json.RawMessage(response), nil }, "thread")
		if err == nil {
			t.Fatalf("invalid list accepted: %s", response)
		}
	}
}
