package worker

import (
	"context"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"strings"
	"testing"
	"time"
)

func TestDefaultRunBudgetIsFiveHours(t *testing.T) {
	m := New(nil, nil, nil, nil, Options{}, nil)
	defer m.cancel()
	if m.options.RunTimeout != 5*time.Hour {
		t.Fatalf("run timeout=%s", m.options.RunTimeout)
	}
}

func TestRestartNoticeFailureDoesNotRewriteNativeSuccess(t *testing.T) {
	repo := newMemoryRepo()
	m := New(repo, &nativeConversation{}, nativeEvents{}, func(domain.App) output.Client { return &fakeClient{} }, Options{RestartNotice: func(context.Context, string) (string, error) { return "", errors.New("db unavailable") }}, nil)
	defer m.Stop(context.Background())
	a := domain.App{ID: "a", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: "companion", Profile: domain.Profile{ID: "p", Engine: "claude"}}
	if err := m.Accept(context.Background(), a, domain.Input{ChatType: "p2p", ChatID: "c", SenderID: "u", MessageID: "m", Text: "task"}); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		runs := repo.doneRuns()
		if len(runs) == 1 {
			if runs[0].State != "succeeded" || runs[0].FinalText != "actual answer" {
				t.Fatal("restart mixed into execution state", runs[0])
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("missing native terminal")
}

type deadlineEngine struct {
	nativeEvents
	remaining chan time.Duration
}

func (e deadlineEngine) Run(ctx context.Context, s domain.Session, in enginegateway.RunInput) (enginegateway.RunHandle, error) {
	d, ok := ctx.Deadline()
	if !ok {
		e.remaining <- 0
	} else {
		e.remaining <- time.Until(d)
	}
	return e.nativeEvents.Run(ctx, s, in)
}

func TestRunReceivesFiveHourDeadlineAndDeterministicRestartNotice(t *testing.T) {
	repo := newMemoryRepo()
	api := &fakeClient{}
	remaining := make(chan time.Duration, 1)
	m := New(repo, &nativeConversation{}, deadlineEngine{remaining: remaining}, func(domain.App) output.Client { return api }, Options{RestartNotice: func(context.Context, string) (string, error) { return "回复送达后1分钟重启", nil }}, nil)
	defer m.Stop(context.Background())
	app := domain.App{ID: "a", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: "companion", Profile: domain.Profile{ID: "p", Engine: "claude"}}
	if err := m.Accept(context.Background(), app, domain.Input{ChatType: "p2p", ChatID: "c", SenderID: "u", MessageID: "m", Text: "task"}); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-remaining:
		if d < 5*time.Hour-time.Minute || d > 5*time.Hour {
			t.Fatal("wrong effective deadline", d)
		}
	case <-time.After(time.Second):
		t.Fatal("no native invocation")
	}
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		runs := repo.doneRuns()
		if len(runs) == 1 && m.Snapshot().Running == 0 {
			if !strings.Contains(runs[0].FinalText, "1分钟重启") {
				t.Fatal("missing final notice", runs[0].FinalText)
			}
			api.mu.Lock()
			texts := strings.Join(api.texts, "\n")
			api.mu.Unlock()
			if !strings.Contains(texts, "1分钟重启") {
				t.Fatal("notice was not sent")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("run did not finish delivery")
}
