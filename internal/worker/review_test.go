package worker

import (
	"context"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"testing"
	"time"
)

type unconfirmedEngine struct{ enginegateway.Engine }

func (e unconfirmedEngine) Interrupt(context.Context, enginegateway.RunHandle) error { return nil }
func (e unconfirmedEngine) Run(_ context.Context, s domain.Session, in enginegateway.RunInput) (enginegateway.RunHandle, error) {
	ref := enginegateway.RunRef{RunID: in.RunID, SessionID: s.ID, AppID: s.AppID, ChannelID: s.ChannelID, Engine: s.Engine}
	h := &fakeHandle{ref: ref, events: make(chan enginegateway.Event, 3), done: make(chan struct{}), cancel: func() {}, term: enginegateway.Terminal{State: "needs_review", Execution: domain.NativeExecution{CleanupState: "unconfirmed"}}}
	bad := ref
	bad.RunID = "wrong-run"
	h.events <- enginegateway.Event{Ref: bad, Seq: 1, Type: "progress"}
	h.events <- enginegateway.Event{Ref: ref, Seq: 2, Type: "terminal", Terminal: &h.term}
	close(h.events)
	close(h.done)
	return h, nil
}
func TestCleanupUnconfirmedKeepsHistoryAndAllowsNextMessage(t *testing.T) {
	repo := newMemoryRepo()
	app := domain.App{ID: "a", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: "companion", Profile: domain.Profile{ID: "p", Engine: "claude"}}
	m := New(repo, &nativeConversation{}, unconfirmedEngine{}, func(domain.App) output.Client { return &fakeClient{} }, Options{}, nil)
	defer m.Stop(context.Background())
	if err := m.Accept(context.Background(), app, domain.Input{ChatType: "p2p", ChatID: "chat", SenderID: "sender", MessageID: "first", Text: "task"}); err != nil {
		t.Fatal(err)
	}
	end := time.Now().Add(time.Second)
	for time.Now().Before(end) {
		runs := repo.doneRuns()
		if len(runs) > 0 {
			if runs[0].State != "needs_review" {
				t.Fatal("protocol error erased unconfirmed cleanup")
			}
			state, _ := repo.ChannelControl(context.Background(), "a:p2p:chat")
			if state != "open" {
				t.Fatal("unknown history locked the entire channel")
			}
			if err := m.Accept(context.Background(), app, domain.Input{ChatType: "p2p", ChatID: "chat", SenderID: "sender", MessageID: "next", Text: "new task"}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return len(repo.doneRuns()) == 2 })
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("run did not settle")
}

func TestHistoricalReviewMarkerDoesNotRejectNewInput(t *testing.T) {
	repo := newMemoryRepo()
	_ = repo.SetChannelControl(context.Background(), "a:p2p:chat", "old-run", "needs_review")
	app := domain.App{ID: "a", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: "companion", Profile: domain.Profile{ID: "p", Engine: "claude"}}
	m := New(repo, &nativeConversation{}, unconfirmedEngine{}, func(domain.App) output.Client { return &fakeClient{} }, Options{}, nil)
	defer m.Stop(context.Background())
	if err := m.Accept(context.Background(), app, domain.Input{ChatType: "p2p", ChatID: "chat", SenderID: "sender", MessageID: "new-input", Text: "new task"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(repo.doneRuns()) == 1 })
}

type recoverRepo struct {
	*memoryRepo
	expected string
}

func (r *recoverRepo) RecoverChannel(ctx context.Context, app, channel, run string) error {
	if app != "a" || channel != "a:p2p:chat" || run != r.expected {
		return errors.New("channel_recovery_conflict")
	}
	return r.SetChannelControl(ctx, channel, "", "open")
}

func TestReviewedRecoveryClearsPersistentAndMemoryBarrierOnlyForExpectedRun(t *testing.T) {
	r := &recoverRepo{memoryRepo: newMemoryRepo(), expected: "unknown-run"}
	ctx := context.Background()
	_ = r.SetChannelControl(ctx, "a:p2p:chat", r.expected, "needs_review")
	m := New(r, &nativeConversation{}, nativeEvents{}, func(domain.App) output.Client { return &fakeClient{} }, Options{}, nil)
	defer m.Stop(ctx)
	w := &channelWorker{id: "a:p2p:chat", barrier: true, controls: make(chan domain.Input, 1)}
	m.workers[w.id] = w
	defer delete(m.workers, w.id) // Synthetic idle worker has no loop to stop.
	if m.RecoverChannel(ctx, "a", w.id, "wrong") == nil || !w.barrier {
		t.Fatal("stale confirmation released barrier")
	}
	w.active = true
	if m.RecoverChannel(ctx, "a", w.id, r.expected) == nil {
		t.Fatal("active task released")
	}
	w.active = false
	if e := m.RecoverChannel(ctx, "a", w.id, r.expected); e != nil {
		t.Fatal(e)
	}
	state, _ := r.ChannelControl(ctx, w.id)
	if state != "open" || w.barrier {
		t.Fatal("one barrier survived confirmation")
	}
}
