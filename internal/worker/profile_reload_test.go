package worker

import (
	"context"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"sync/atomic"
	"testing"
)

func TestQueuedBatchResolvesLatestProfileWhileActiveRunKeepsSnapshot(t *testing.T) {
	var low atomic.Bool
	e := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{})}
	repo := newMemoryRepo()
	client := &fakeClient{}
	m := New(repo, &fakeConversation{}, e, func(domain.App) output.Client { return client }, Options{ResolveApp: func(_ context.Context, a domain.App, _ domain.Input) (domain.App, error) {
		if low.Load() {
			a.Profile.ID = "new"
			a.Profile.ReasoningEffort = "low"
		}
		return a, nil
	}}, nil)
	defer m.Stop(context.Background())
	a := domain.App{ID: "a", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: "companion", Profile: domain.Profile{ID: "old", Engine: "mock", ReasoningEffort: "high"}}
	first := domain.Input{ChatType: "group", ChatID: "c", SenderID: "u", MessageID: "first", Text: "first"}
	if err := m.Accept(context.Background(), a, first); err != nil {
		t.Fatal(err)
	}
	<-e.started
	next := first
	next.MessageID = "next"
	next.Text = "next"
	if err := m.Accept(context.Background(), a, next); err != nil {
		t.Fatal(err)
	}
	low.Store(true)
	close(e.gate)
	waitFor(t, func() bool { return len(repo.doneRuns()) == 2 })
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.sessions) != 2 || e.sessions[0].Profile.ID != "old" || e.sessions[1].Profile.ID != "new" {
		t.Fatal("captured stale worker App or rewrote active snapshot", e.sessions)
	}
}
