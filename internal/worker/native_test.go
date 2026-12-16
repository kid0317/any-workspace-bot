package worker

import (
	"context"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"strings"
	"testing"
	"time"
)

func (r *memoryRepo) BindNativeSession(_ context.Context, s domain.Session) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.nativeBindings == nil {
		r.nativeBindings = map[string]string{}
	}
	r.nativeBindings[s.ID] = s.NativeID
	return nil
}

func TestRealStatusUsesCurrentRouteAndBindingWithoutStartingRun(t *testing.T) {
	repo := newMemoryRepo()
	repo.activeSessions = map[string]*domain.Session{"channel": {ID: "session", NativeID: "native-current", State: "active"}}
	repo.runs["old"] = domain.Run{ID: "old", ChannelID: "channel", Profile: enginegateway.MockProfile(), State: "succeeded", DeliveryState: "sent"}
	m := New(repo, &fakeConversation{}, enginegateway.NewMock(0), func(domain.App) output.Client { return &fakeClient{} }, Options{}, nil)
	defer m.Stop(context.Background())
	text := m.status(context.Background(), domain.App{Profile: domain.Profile{ID: "codex-glm@v1", Engine: "codex", Provider: "glm", Model: "glm-5.3"}}, domain.Input{ChannelID: "channel"})
	for _, part := range []string{"codex", "glm-5.3", "codex-glm@v1", "native-current"} {
		if !strings.Contains(text, part) {
			t.Errorf("status missing current %s: %s", part, text)
		}
	}
	if len(repo.runs) != 1 {
		t.Fatal("status created a model run")
	}
	repo.activeSessions["channel"].Profile = enginegateway.MockProfile()
	text = m.status(context.Background(), domain.App{Profile: domain.Profile{ID: "codex-glm@v1", Engine: "codex", Provider: "glm", Model: "glm-5.3"}}, domain.Input{ChannelID: "channel"})
	if !strings.Contains(text, "旧绑定") || !strings.Contains(text, "mock") {
		t.Fatal("old binding presented as current native route", text)
	}
}
func (r *memoryRepo) ChannelControl(_ context.Context, channel string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.controls[channel] == "" {
		return "open", nil
	}
	return r.controls[channel], nil
}
func (r *memoryRepo) SetChannelControl(_ context.Context, channel, run, state string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.controls == nil {
		r.controls = map[string]string{}
	}
	r.controls[channel] = state
	return nil
}
func (r *memoryRepo) SetRunExecution(_ context.Context, id string, x domain.NativeExecution) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := r.runs[id]
	v.Execution = x
	r.runs[id] = v
	return nil
}
func (r *memoryRepo) PrepareNativeRun(ctx context.Context, id string, x domain.NativeExecution) error {
	return r.SetRunExecution(ctx, id, x)
}
func (r *memoryRepo) FinishRunResult(ctx context.Context, v domain.Run) error {
	if err := r.FinishRun(ctx, v.ID, v.State, v.FinalText, v.ErrorCode); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	saved := r.runs[v.ID]
	saved.Usage = v.Usage
	saved.Execution = v.Execution
	r.runs[v.ID] = saved
	return nil
}

type nativeConversation struct{ fakeConversation }

func (c *nativeConversation) Ensure(_ context.Context, a domain.App, ch string) (domain.Session, *domain.Turn, error) {
	return domain.Session{ID: "native-session", AppID: a.ID, ChannelID: ch, WorkspaceDir: a.WorkspaceDir, Profile: a.Profile, Engine: "claude", State: "opening", StateStoreRef: "/fixture-state"}, nil, nil
}

type nativeEvents struct{ enginegateway.Engine }

func (e nativeEvents) Run(_ context.Context, s domain.Session, in enginegateway.RunInput) (enginegateway.RunHandle, error) {
	h := enginegateway.NewHandle(enginegateway.RunRef{RunID: in.RunID, SessionID: s.ID, AppID: s.AppID, ChannelID: s.ChannelID, Engine: s.Engine, PoolID: "pool", ProcessGeneration: "generation"})
	go func() {
		h.Emit(enginegateway.Event{Type: "run_started"})
		h.Emit(enginegateway.Event{Type: "session_ready", NativeID: "native-real", StateStoreRef: s.StateStoreRef})
		h.Emit(enginegateway.Event{Type: "delta", Text: "preview"})
		h.Emit(enginegateway.Event{Type: "final", Text: "actual answer"})
		n := int64(7)
		h.Finish(enginegateway.Terminal{State: "succeeded", Usage: &domain.Usage{InputTokens: &n, OutputTokens: &n}, Execution: domain.NativeExecution{NativeID: "native-real", NativeState: "completed", CleanupState: "owned_processes_exited"}})
	}()
	return h, nil
}
func TestWorkerPersistsRealSessionFinalAndUsage(t *testing.T) {
	repo := newMemoryRepo()
	api := &fakeClient{}
	app := domain.App{ID: "a", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: "companion", Profile: domain.Profile{ID: "p@v", Engine: "claude"}}
	m := New(repo, &nativeConversation{}, nativeEvents{}, func(domain.App) output.Client { return api }, Options{}, nil)
	defer m.Stop(context.Background())
	if err := m.Accept(context.Background(), app, domain.Input{ChatType: "p2p", ChatID: "chat", SenderID: "sender", MessageID: "message", Text: "task"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		done := repo.doneRuns()
		if len(done) == 1 {
			r := done[0]
			repo.mu.Lock()
			id := repo.nativeBindings["native-session"]
			repo.mu.Unlock()
			if r.State != "succeeded" || r.FinalText != "actual answer" || r.Usage == nil || id != "native-real" {
				t.Fatalf("native data was lost: state=%s usage=%v id=%s", r.State, r.Usage, id)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("native worker did not finish")
}
