package enginegateway

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func sessionFixture(t *testing.T) domain.Session {
	t.Helper()
	return domain.Session{ID: "session-1", AppID: "app-1", ChannelID: "channel-1", WorkspaceDir: t.TempDir(), Profile: MockProfile(), Engine: "mock", State: "active"}
}

func inputFixture(s domain.Session) RunInput {
	return RunInput{RunID: "run-1", Messages: []domain.Input{{ID: "message-1", AppID: s.AppID, ChannelID: s.ChannelID, Text: "本轮测试"}}, PreviousTurn: &domain.Turn{User: "上一轮标记"}}
}

func TestGatewayMockConversationAndEvents(t *testing.T) {
	ctx := context.Background()
	gateway := New(NewMock(time.Millisecond))
	s, err := gateway.Open(ctx, sessionFixture(t))
	if err != nil || s.NativeID != "mock:session-1" {
		t.Fatalf("open: %#v %v", s, err)
	}
	resumed, err := gateway.Resume(ctx, s)
	if err != nil || resumed != s {
		t.Fatalf("resume changed identity: %#v %v", resumed, err)
	}
	handle, err := gateway.Run(ctx, s, inputFixture(s))
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	var final string
	for event := range handle.Events() {
		types = append(types, event.Type)
		if event.Seq != uint64(len(types)) || event.Ref != handle.Ref() {
			t.Fatalf("event identity/order: %#v", event)
		}
		if event.Type == "final" {
			final = event.Text
		}
		if event.Type == "terminal" && (event.Terminal == nil || event.Terminal.State != "succeeded") {
			t.Fatalf("terminal event: %#v", event)
		}
	}
	if strings.Join(types, ",") != "run_started,progress,final,terminal" {
		t.Fatalf("event sequence: %v", types)
	}
	if !strings.Contains(final, "本轮测试") || !strings.Contains(final, "上一轮标记") || strings.Count(final, "[[SEND]]") != 2 {
		t.Fatalf("mock did not consume supplied conversation: %q", final)
	}
	terminal, err := handle.WaitTerminal(ctx)
	if err != nil || terminal.State != "succeeded" || terminal.Usage != nil {
		t.Fatalf("terminal/usage: %#v %v", terminal, err)
	}
	capabilities, err := gateway.Ready(ctx, s.Profile)
	if err != nil || !capabilities.Resume || !capabilities.Interrupt || !capabilities.Progress || capabilities.Usage {
		t.Fatalf("mock capabilities fabricated: %#v %v", capabilities, err)
	}
}

func TestGatewayInterruptConfirmsExitWithoutFinal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	gateway := New(NewMock(time.Hour))
	s, err := gateway.Open(ctx, sessionFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	handle, err := gateway.Run(ctx, s, inputFixture(s))
	if err != nil {
		t.Fatal(err)
	}
	<-handle.Events()
	if err := gateway.Interrupt(ctx, handle); err != nil {
		t.Fatal(err)
	}
	if err := gateway.Interrupt(ctx, handle); err != nil {
		t.Fatal(err)
	}
	terminal, err := handle.WaitTerminal(ctx)
	if err != nil || terminal.State != "cancelled" {
		t.Fatalf("cancel: %#v %v", terminal, err)
	}
	terminalCount := 0
	for event := range handle.Events() {
		if event.Type == "final" {
			t.Fatal("cancelled run produced final")
		}
		if event.Type == "terminal" {
			terminalCount++
		}
	}
	if terminalCount != 1 {
		t.Fatalf("terminal count: %d", terminalCount)
	}
}

func TestMockDeadlineReportsTimeoutInsteadOfUserCancellation(t *testing.T) {
	gateway := New(NewMock(time.Hour))
	s, err := gateway.Open(context.Background(), sessionFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	handle, err := gateway.Run(runCtx, s, inputFixture(s))
	if err != nil {
		t.Fatal(err)
	}
	for range handle.Events() {
	}
	terminal, err := handle.WaitTerminal(context.Background())
	if err != nil || terminal.State != "failed" || terminal.ErrorCode != "run_timeout" {
		t.Fatalf("timeout confused with user cancellation: %#v %v", terminal, err)
	}
}

func TestGatewayRejectsWrongRouteOwnershipAndWorkspace(t *testing.T) {
	ctx := context.Background()
	gateway := New(NewMock(time.Millisecond))
	profile := MockProfile()
	profile.Engine = "claude"
	if _, err := gateway.Ready(ctx, profile); err == nil {
		t.Fatal("unknown route fell back to mock")
	}
	s, err := gateway.Open(ctx, sessionFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"app", "channel"} {
		input := inputFixture(s)
		if field == "app" {
			input.Messages[0].AppID = "other-app"
		} else {
			input.Messages[0].ChannelID = "other-channel"
		}
		if _, err := gateway.Run(ctx, s, input); err == nil {
			t.Fatalf("accepted mismatching %s", field)
		}
	}
	broken := s
	broken.NativeID = "mock:other-session"
	if _, err := gateway.Resume(ctx, broken); err == nil {
		t.Fatal("resumed another session")
	}
	if err := os.Remove(s.WorkspaceDir); err != nil {
		t.Fatal(err)
	}
	if _, err := gateway.Run(ctx, s, inputFixture(s)); err == nil {
		t.Fatal("missing workspace silently accepted")
	}
}

func TestGatewayCanonicalWorkspace(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	link := filepath.Join(base, "link")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	s := sessionFixture(t)
	s.WorkspaceDir = link
	opened, err := New(NewMock(time.Millisecond)).Open(context.Background(), s)
	if err != nil || opened.WorkspaceDir != real {
		t.Fatalf("canonical cwd: %q %v", opened.WorkspaceDir, err)
	}
}
