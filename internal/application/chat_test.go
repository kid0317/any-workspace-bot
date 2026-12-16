package application

import (
	"context"
	"errors"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func TestChatModePreparesBeforeReceiverAndDrainsBeforeDatabaseClose(t *testing.T) {
	app := fixtureApp(t, "child")
	app.GroupMessageTriggerMode = "mention_only"
	store := &fakeStore{apps: []domain.App{app}}
	prepared, drained := false, false
	receiver := &fakeReceiver{}
	s := mustService(t, Settings{Mode: "chat"}, Dependencies{
		Store: store,
		PrepareChat: func(_ context.Context, apps []domain.App) error {
			if len(apps) != 1 || apps[0].ID != app.ID {
				t.Fatal("wrong App preparation")
			}
			prepared = true
			return nil
		},
		StopChat: func(context.Context) error {
			if receiver.closeCalled.Load() != 1 || store.closed.Load() != 0 {
				t.Fatal("chat drain must follow ingress close and precede DB close")
			}
			drained = true
			return nil
		},
		ChatStats: func() any { return map[string]int{"accepted": 2} },
		NewReceiver: func(domain.App) (Receiver, error) {
			if !prepared {
				t.Fatal("receiver connected before chat dependencies ready")
			}
			return receiver, nil
		},
	})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	status := s.Snapshot(context.Background())
	if !status.Ready || !status.FeishuReady || status.ObserveOnly || !status.BusinessProcessingEnabled || status.EngineKind != "mock" || status.RealEngineExecutionEnabled || !status.EngineExecutionEnabled || status.Scope != "feishu_mock_chat" || status.ChatStats == nil {
		t.Fatalf("chat mode reported incorrect scope: %+v", status)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !drained || store.closed.Load() != 1 {
		t.Fatal("chat resources not drained")
	}
}

func TestChatRejectsFailedPreparationInBothTriggerModes(t *testing.T) {
	for _, unsupportedTrigger := range []bool{true, false} {
		t.Run(map[bool]string{true: "trigger", false: "prepare"}[unsupportedTrigger], func(t *testing.T) {
			app := fixtureApp(t, "child")
			if unsupportedTrigger {
				app.GroupMessageTriggerMode = "mention_only"
			}
			constructed := false
			s := mustService(t, Settings{Mode: "chat"}, Dependencies{
				Store:       &fakeStore{apps: []domain.App{app}},
				PrepareChat: func(context.Context, []domain.App) error { return errors.New("not_ready") },
				StopChat:    func(context.Context) error { return nil },
				NewReceiver: func(domain.App) (Receiver, error) { constructed = true; return &fakeReceiver{}, nil },
			})
			if err := s.Start(context.Background()); err == nil {
				t.Fatal("chat started without supported and prepared dependencies")
			}
			if constructed || s.Snapshot(context.Background()).Ready {
				t.Fatal("receiver became ready after failed preflight")
			}
			_ = s.Stop(context.Background())
		})
	}
}
