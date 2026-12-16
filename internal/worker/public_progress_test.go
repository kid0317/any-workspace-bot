package worker

import (
	"context"
	"encoding/json"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"strings"
	"testing"
	"time"
)

type stagedPublicEngine struct {
	enginegateway.Engine
	release chan struct{}
}

func (e stagedPublicEngine) Run(_ context.Context, s domain.Session, in enginegateway.RunInput) (enginegateway.RunHandle, error) {
	h := enginegateway.NewHandle(enginegateway.RunRef{RunID: in.RunID, SessionID: s.ID, AppID: s.AppID, ChannelID: s.ChannelID, Engine: s.Engine})
	go func() {
		h.Emit(enginegateway.Event{Type: "run_started"})
		h.Emit(enginegateway.Event{Type: "session_ready", NativeID: "native-real", StateStoreRef: s.StateStoreRef})
		h.Emit(enginegateway.Event{Type: "message", ItemID: "a", Text: "Checking"})
		h.Emit(enginegateway.Event{Type: "message", ItemID: "a", Phase: "commentary", Text: "Checking files."})
		h.Emit(enginegateway.Event{Type: "progress", Text: "Running tool"})
		select {
		case <-e.release:
		case <-h.StopRequested():
		}
		h.Emit(enginegateway.Event{Type: "final", Text: "Actual answer"})
		h.Finish(enginegateway.Terminal{State: "succeeded"})
	}()
	return h, nil
}
func (stagedPublicEngine) Interrupt(_ context.Context, h enginegateway.RunHandle) error {
	h.(*enginegateway.Handle).RequestStop()
	return nil
}

func TestWorkCardKeepsCorrectedPublicMessageWhileRunningAndAfterFinal(t *testing.T) {
	r, api := newMemoryRepo(), &fakeClient{}
	e := stagedPublicEngine{release: make(chan struct{})}
	app := domain.App{ID: "a", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Profile: domain.Profile{ID: "p", Engine: "claude"}}
	m := New(r, &nativeConversation{}, e, func(domain.App) output.Client { return api }, Options{UpdateInterval: time.Millisecond}, nil)
	defer m.Stop(context.Background())
	defer close(e.release)
	accept(t, m, app, domain.Input{ChatType: "p2p", ChatID: "chat", SenderID: "sender", MessageID: "progress", Text: "task"})
	regions := func() (string, string, string) {
		api.mu.Lock()
		defer api.mu.Unlock()
		all := append(append([]string{}, api.cards...), api.patches...)
		if len(all) == 0 {
			return "", "", ""
		}
		var card struct {
			Header   struct{ Title struct{ Content string } }
			Elements []struct{ Text *struct{ Content string } }
		}
		if json.Unmarshal([]byte(all[len(all)-1]), &card) != nil {
			t.Fatal("invalid card")
		}
		return card.Header.Title.Content, card.Elements[0].Text.Content, card.Elements[2].Text.Content
	}
	deadline := time.Now().Add(time.Second)
	for {
		state, progress, final := regions()
		if strings.Contains(progress, "Running tool") {
			if !strings.Contains(state, "处理中") || strings.Count(progress, "Checking files.") != 1 || strings.Contains(final, "Checking") {
				t.Fatal(state, progress, final)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no running public progress")
		}
		time.Sleep(time.Millisecond)
	}
	e.release <- struct{}{}
	deadline = time.Now().Add(time.Second)
	for {
		state, progress, final := regions()
		if strings.Contains(state, "完成") {
			if !strings.Contains(progress, "Checking files.") || !strings.Contains(final, "Actual answer") || strings.Contains(final, "Checking") {
				t.Fatal(state, progress, final)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("final card lost public progress")
		}
		time.Sleep(time.Millisecond)
	}
}
