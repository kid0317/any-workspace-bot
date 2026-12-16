package application

import (
	"context"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"testing"
)

func TestNativeChatReportsActualProfileWithoutMockClaim(t *testing.T) {
	app := fixtureApp(t, "child")
	receiver := &fakeReceiver{}
	s := mustService(t, Settings{Mode: "chat"}, Dependencies{Store: &fakeStore{apps: []domain.App{app}},
		ConfigureApp: func(_ context.Context, a domain.App) (domain.App, error) {
			a.Profile = domain.Profile{ID: "claude@v1", Engine: "claude", Provider: "glm", Model: "glm-5.3"}
			return a, nil
		},
		PrepareChat: func(context.Context, []domain.App) error { return nil }, StopChat: func(context.Context) error { return nil }, NewReceiver: func(a domain.App) (Receiver, error) {
			if a.Profile.Engine != "claude" {
				t.Fatal("profile not passed to receiver")
			}
			return receiver, nil
		}})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background())
	status := s.Snapshot(context.Background())
	if !status.Ready || !status.RealEngineExecutionEnabled || status.EngineKind != "claude" || status.Scope != "feishu_agent_chat" || len(status.Profiles) != 1 || !status.Profiles[0].Ready {
		t.Fatalf("native status is misleading: %+v", status)
	}
}
