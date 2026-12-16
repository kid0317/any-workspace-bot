package storage

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func TestS09MySQLLifecyclePendingAndRestartDeliveryGate(t *testing.T) {
	if os.Getenv("ANYBOT_MYSQL_INTEGRATION") != "1" {
		t.Skip("explicit isolated DB opt-in")
	}
	cfg, err := config.Load(os.Getenv("ANYBOT_INTEGRATION_CONFIG"), os.Getenv("ANYBOT_INTEGRATION_ENV_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// The administrator must apply migrations explicitly before this test.
	if err = s.VerifySchema(ctx); err != nil {
		t.Fatal(err)
	}
	a := domain.App{ID: chatID(), Name: "s09-" + chatID(), FeishuAppID: "cli_" + chatID(), FeishuAppSecret: "synthetic-private-secret", WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Model: "fixture", ReasoningEffort: "high", GroupMessageTriggerMode: "all", Enabled: true}
	defer func() {
		for _, q := range []string{"DELETE FROM awb_restarts WHERE after_run IN (SELECT id FROM awb_runs WHERE app_id=?)", "DELETE FROM awb_runs WHERE app_id=?", "DELETE FROM awb_sessions WHERE app_id=?", "DELETE FROM awb_receipts WHERE app_id=?", "DELETE m FROM messages m JOIN chat_groups c ON c.id=m.chat_group_id WHERE c.app_id=?", "DELETE FROM chat_groups WHERE app_id=?", "DELETE FROM awb_app_config WHERE app_id=?", "DELETE FROM apps WHERE id=?"} {
			if _, e := s.DB.ExecContext(context.Background(), q, a.ID); e != nil {
				t.Error(e)
			}
		}
	}()
	v, err := s.CreateManagedApp(ctx, AppSettings{App: a, ProfileAlias: "mock"})
	if err != nil || v.App.Enabled || v.Pending == nil || !v.Pending.App.Enabled {
		t.Fatal(v, err)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), a.FeishuAppSecret) {
		t.Fatal("secret leaked")
	}
	validate := func(w *AppSettings) error { w.App.Profile = domain.Profile{ID: "mock-v1", Engine: "mock"}; return nil }
	if err = s.ApplyAppChanges(ctx, validate); err != nil {
		t.Fatal(err)
	}
	in, _, err := s.Ingest(ctx, domain.Input{AppID: a.ID, MessageID: "s09-input", ChatID: "s09-group", ChatType: "group", SenderID: "fixture", Kind: "text", Text: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	session := domain.Session{ID: chatID(), AppID: a.ID, ChannelID: in.ChannelID, WorkspaceDir: a.WorkspaceDir, Profile: domain.Profile{ID: "mock-v1", Engine: "mock"}, Engine: "mock", NativeID: "synthetic-native", State: "active"}
	if err = s.CreateSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	v, err = s.ChangeApp(ctx, a.ID, func(w *AppSettings) error { w.App.WorkspaceMode = "companion"; w.App.Enabled = false; return nil })
	if err != nil || !v.App.Enabled || v.Pending.App.Enabled {
		t.Fatal(v, err)
	}
	if err = s.ApplyAppChanges(ctx, validate); err != nil {
		t.Fatal(err)
	}
	active, e := s.ActiveSession(ctx, in.ChannelID)
	if e != nil || active == nil || active.NativeID != session.NativeID {
		t.Fatal("mode/disable changed binding", active, e)
	}
	v, err = s.ChangeApp(ctx, a.ID, func(w *AppSettings) error { w.Archived = true; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyAppChanges(ctx, validate); err != nil {
		t.Fatal(err)
	}
	v, err = s.ChangeApp(ctx, a.ID, func(w *AppSettings) error { w.Archived = false; w.App.Enabled = false; return nil })
	if err != nil || v.Pending.App.ID != a.ID || v.Pending.App.Enabled {
		t.Fatal(v, err)
	}
	// Startup keeps inactive channels intact; Ensure switches a changed CWD
	// lazily on the next input (covered by conversation and real Feishu tests).
	if err = s.ApplyAppChanges(ctx, validate); err != nil {
		t.Fatal(err)
	}
	_, err = s.ChangeApp(ctx, a.ID, func(w *AppSettings) error { w.App.WorkspaceDir = t.TempDir(); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ApplyAppChanges(ctx, validate); err != nil {
		t.Fatal(err)
	}
	active, err = s.ActiveSession(ctx, in.ChannelID)
	if err != nil || active == nil || active.NativeID != session.NativeID {
		t.Fatal("inactive channel binding was rewritten", active, err)
	}
	run := domain.Run{ID: chatID(), SessionID: session.ID, ChannelID: in.ChannelID, AppID: a.ID, Profile: session.Profile, MessageIDs: []string{in.ID}}
	if err = s.SetInputState(ctx, run.MessageIDs, "queued", ""); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err = s.StartRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	ticket, err := s.CreateRestart(ctx, time.Minute, run.ID, 1234)
	if err != nil {
		t.Fatal(err)
	}
	notice, err := s.RestartNotice(ctx, run.ID)
	if err != nil || notice == "" {
		t.Fatal(notice, err)
	}
	ticket, err = s.Restart(ctx, ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	ticket, err = s.AdvanceRestart(ctx, ticket)
	if err != nil || ticket.NotBefore != nil {
		t.Fatal("countdown before reply", ticket, err)
	}
	if err = s.FinishRun(ctx, run.ID, "succeeded", "done", ""); err != nil {
		t.Fatal(err)
	}
	ticket, err = s.AdvanceRestart(ctx, ticket)
	if err != nil || ticket.NotBefore != nil {
		t.Fatal("countdown before delivery", ticket, err)
	}
	if err = s.SetRunDelivery(ctx, run.ID, "sent"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	ticket, err = s.AdvanceRestart(ctx, ticket)
	if err != nil || ticket.NotBefore == nil || ticket.NotBefore.Before(start.Add(59*time.Second)) {
		t.Fatal(ticket, err)
	}
	if ok, e := s.SetRestartState(ctx, ticket.ID, "cancelled", "", 0); !ok || e != nil {
		t.Fatal(ok, e)
	}
	for _, delivery := range []string{"empty_output", "cancelled", "interrupted", "skipped_silent", "sent"} {
		if _, e := s.DB.ExecContext(ctx, `UPDATE awb_runs SET state='running',delivery_state='pending' WHERE id=?`, run.ID); e != nil {
			t.Fatal(e)
		}
		r, e := s.CreateRestart(ctx, time.Minute, run.ID, 1234)
		if e != nil {
			t.Fatal(e)
		}
		// No notice for the sent case: an unattached footer must not permit restart.
		if delivery != "sent" {
			if _, e = s.RestartNotice(ctx, run.ID); e != nil {
				t.Fatal(e)
			}
		}
		if _, e = s.DB.ExecContext(ctx, `UPDATE awb_runs SET state='succeeded',delivery_state=? WHERE id=?`, delivery, run.ID); e != nil {
			t.Fatal(e)
		}
		r, e = s.Restart(ctx, r.ID)
		if e != nil {
			t.Fatal(e)
		}
		r, e = s.AdvanceRestart(ctx, r)
		if e != nil || r.State != "failed" || r.NotBefore != nil {
			t.Fatal("unnotified reply permitted countdown", r, e)
		}
	}
	reserved := "s09-reserved-" + a.ID
	if _, e := s.ChangeApp(ctx, a.ID, func(w *AppSettings) error { w.App.Name = reserved; return nil }); e != nil {
		t.Fatal(e)
	}
	other := a
	other.ID = chatID()
	other.FeishuAppID = "cli_" + other.ID
	other.Name = reserved
	if _, e := s.CreateManagedApp(ctx, AppSettings{App: other, ProfileAlias: "mock"}); e == nil {
		t.Fatal("create reused a pending rename")
	}
}
