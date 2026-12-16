package enginegateway

import (
	"context"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"testing"
)

type openingAdapter struct {
	*Mock
	called bool
}

func (a *openingAdapter) Run(context.Context, domain.Session, RunInput) (RunHandle, error) {
	a.called = true
	return nil, nil
}

// Opening a real SDK session may precede the first native ID. Resume cannot.
func TestOpeningNativeSessionCanRunButCannotResume(t *testing.T) {
	g := New(nil)
	adapter := &openingAdapter{Mock: NewMock(0)}
	if err := g.Register("claude", adapter); err != nil {
		t.Fatal(err)
	}
	s := domain.Session{ID: "session", AppID: "app", ChannelID: "channel", WorkspaceDir: t.TempDir(), Engine: "claude", State: "opening", Profile: domain.Profile{ID: "claude@version", Engine: "claude"}}
	if _, err := g.Resume(context.Background(), s); err == nil {
		t.Fatal("resume accepted missing native ID")
	}
	_, err := g.Run(context.Background(), s, RunInput{RunID: "run", Messages: []domain.Input{{ID: "message", AppID: "app", ChannelID: "channel", Text: "hello"}}})
	if err != nil {
		t.Fatalf("opening session was rejected by gateway: %v", err)
	}
	if !adapter.called {
		t.Fatal("registered adapter was not called")
	}
}
