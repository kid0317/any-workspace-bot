package worker

import (
	"context"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"testing"
	"time"
)

func TestAttachmentIsFIFOBatchBarrier(t *testing.T) {
	w := &channelWorker{queue: []domain.Input{{SenderID: "s", Kind: "text"}, {SenderID: "s", Kind: "text"}, {SenderID: "s", Kind: "file"}, {SenderID: "s", Kind: "text"}, {SenderID: "s", Kind: "text", Parts: []domain.InputPart{{Type: "reference", MessageID: "om_parent"}}}, {SenderID: "s", Kind: "text"}}}
	for _, count := range []int{2, 1, 1, 1, 1} {
		if got := len(w.nextBatch()); got != count {
			t.Fatalf("batch=%d want=%d", got, count)
		}
	}
}

type slowInput struct{ started chan struct{} }

func (s *slowInput) Prepare(ctx context.Context, _ domain.App, in domain.Input) (domain.Input, error) {
	close(s.started)
	<-ctx.Done()
	return in, ctx.Err()
}
func (s *slowInput) Discard(context.Context, []domain.Input, string) error { return nil }

type delayedInput struct{ started, release chan struct{} }

func (s *delayedInput) Prepare(ctx context.Context, _ domain.App, in domain.Input) (domain.Input, error) {
	close(s.started)
	<-s.release
	return in, ctx.Err()
}
func (s *delayedInput) Discard(context.Context, []domain.Input, string) error { return nil }

func TestUnconfirmedPreparationWaitsForExitThenContinuesQueuedText(t *testing.T) {
	repo := newMemoryRepo()
	input := &delayedInput{started: make(chan struct{}), release: make(chan struct{})}
	app := domain.App{ID: "a", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}
	m := New(repo, &fakeConversation{}, enginegateway.NewMock(time.Millisecond), func(domain.App) output.Client { return &fakeClient{} }, Options{Inputs: input, RunTimeout: 20 * time.Millisecond, StopTimeout: 20 * time.Millisecond}, nil)
	defer m.Stop(context.Background())
	released := false
	defer func() {
		if !released {
			close(input.release)
		}
	}()
	first := domain.Input{MessageID: "file", ChatType: "p2p", ChatID: "chat", SenderID: "s", Kind: "file", Attachments: []domain.Attachment{{ID: "fixture"}}}
	if err := m.Accept(context.Background(), app, first); err != nil {
		t.Fatal(err)
	}
	<-input.started
	if err := m.Accept(context.Background(), app, domain.Input{MessageID: "waiting", ChatType: "p2p", ChatID: "chat", SenderID: "s", Text: "must remain queued"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if repo.state("file") == "failed" {
			time.Sleep(20 * time.Millisecond)
			repo.mu.Lock()
			runs := len(repo.runs)
			repo.mu.Unlock()
			if runs != 0 || m.Snapshot().Running != 1 {
				t.Fatalf("unconfirmed preparation released owner: runs=%d stats=%+v", runs, m.Snapshot())
			}
			close(input.release)
			released = true
			waitFor(t, func() bool { return repo.state("waiting") == "succeeded" })
			if m.Snapshot().Stopping != 0 {
				t.Fatal("finished preparation left channel locked")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timeout did not report the attachment failure")
}

func TestStopDuringAttachmentPreparationDoesNotCreateRun(t *testing.T) {
	repo := newMemoryRepo()
	preparer := &slowInput{started: make(chan struct{})}
	app := domain.App{ID: "a", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}
	m := New(repo, &fakeConversation{}, enginegateway.NewMock(0), func(domain.App) output.Client { return &fakeClient{} }, Options{Inputs: preparer}, nil)
	defer m.Stop(context.Background())
	send := func(id, kind, text string, attachments bool) {
		in := domain.Input{MessageID: id, ChatType: "p2p", ChatID: "chat", SenderID: "s", Kind: kind, Text: text}
		if attachments {
			in.Attachments = []domain.Attachment{{ID: "fixture"}}
		}
		if e := m.Accept(context.Background(), app, in); e != nil {
			t.Fatal(e)
		}
	}
	send("file", "file", "", true)
	select {
	case <-preparer.started:
	case <-time.After(time.Second):
		t.Fatal("preparation did not start")
	}
	send("waiting", "text", "should not run", false)
	send("stop", "text", "/stop", false)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		repo.mu.Lock()
		stopped := repo.states["stop"] == "succeeded"
		file, waiting, runs := repo.states["file"], repo.states["waiting"], len(repo.runs)
		repo.mu.Unlock()
		if stopped {
			if file != "cancelled" || waiting != "cancelled" || runs != 0 {
				t.Fatalf("preparation leaked execution: file=%s queue=%s runs=%d", file, waiting, runs)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("stop did not settle")
}
