package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

type trackedTools struct {
	closed atomic.Bool
	err    error
}

func (*trackedTools) Catalog() []enginegateway.ToolSpec { return nil }
func (*trackedTools) Call(context.Context, enginegateway.ToolCall) (enginegateway.ToolResult, error) {
	return enginegateway.ToolResult{}, nil
}
func (b *trackedTools) Close(context.Context) error { b.closed.Store(true); return b.err }

func TestRunToolsBoundAndDrainedBeforeSuccess(t *testing.T) {
	for _, closeFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "normal", true: "unconfirmed"}[closeFails], func(t *testing.T) {
			b := &trackedTools{}
			if closeFails {
				b.err = errors.New("not drained")
			}
			e := &fakeEngine{}
			m, r, a, _ := setup(t, e, &fakeClient{}, Options{ToolFactory: func(_ context.Context, app domain.App, s domain.Session, run domain.Run, batch []domain.Input) (RunTools, error) {
				if app.ID != aID || run.SessionID != s.ID || len(batch) != 1 || batch[0].SenderID != "sender" {
					t.Error("incorrect tool route")
				}
				return b, nil
			}})
			if err := m.Accept(context.Background(), a, input("tools", "read doc", "sender", "chat")); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return len(r.doneRuns()) == 1 })
			if !b.closed.Load() {
				t.Fatal("Run completed before tool cleanup")
			}
			e.mu.Lock()
			got := e.tools[0]
			e.mu.Unlock()
			if got != b {
				t.Fatal("broker not passed to native engine")
			}
			want := "succeeded"
			if closeFails {
				want = "needs_review"
			}
			if r.doneRuns()[0].State != want {
				t.Fatalf("state=%s want=%s", r.doneRuns()[0].State, want)
			}
		})
	}
}

const aID = "app"
