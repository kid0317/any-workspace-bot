package storage

import (
	"context"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
	"testing"
	"time"
)

func TestS03MySQLNativeOpeningAndStartingRecovery(t *testing.T) {
	if os.Getenv("ANYBOT_MYSQL_INTEGRATION") != "1" {
		t.Skip("explicit development database opt-in required")
	}
	cfg, err := config.Load(os.Getenv("ANYBOT_INTEGRATION_CONFIG"), os.Getenv("ANYBOT_INTEGRATION_ENV_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := Open(ctx, cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.VerifySchema(ctx); err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprint("s03-native-", time.Now().UnixNano())
	app := domain.App{ID: id, Name: id, FeishuAppID: "cli_" + id, FeishuAppSecret: "synthetic", WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Model: "unused", ReasoningEffort: "high", GroupMessageTriggerMode: "all"}
	if _, err = db.ImportApp(ctx, app); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, q := range []string{"DELETE d FROM awb_delivery_slots d JOIN awb_runs r ON r.id=d.run_id WHERE r.app_id=?", "DELETE FROM awb_runs WHERE app_id=?", "DELETE FROM awb_sessions WHERE app_id=?", "DELETE FROM awb_receipts WHERE app_id=?", "DELETE m FROM messages m JOIN chat_groups c ON c.id=m.chat_group_id WHERE c.app_id=?", "DELETE FROM chat_groups WHERE app_id=?", "DELETE FROM apps WHERE id=?"} {
			if _, e := db.DB.ExecContext(context.Background(), q, id); e != nil {
				t.Error("fixture cleanup failed")
			}
		}
	}()
	in, _, err := db.Ingest(ctx, domain.Input{AppID: id, ChatType: "p2p", ChatID: "fixture-chat", SenderID: "fixture-sender", MessageID: "fixture-message", Text: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	p := domain.Profile{ID: "native-fixture-v1", Engine: "claude"}
	s := domain.Session{ID: chatID(), AppID: id, ChannelID: in.ChannelID, WorkspaceDir: app.WorkspaceDir, Engine: "claude", Profile: p, State: "opening", StateStoreRef: t.TempDir()}
	if err = db.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	opening, err := db.ActiveSession(ctx, in.ChannelID)
	if err != nil || opening == nil || opening.State != "opening" || opening.NativeID != "" {
		t.Fatal("opening binding disappeared", err)
	}
	if err = db.SetInputState(ctx, []string{in.ID}, "queued", ""); err != nil {
		t.Fatal(err)
	}
	r := domain.Run{ID: chatID(), SessionID: s.ID, AppID: id, ChannelID: in.ChannelID, Profile: p, MessageIDs: []string{in.ID}}
	if err = db.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err = db.PrepareNativeRun(ctx, r.ID, domain.NativeExecution{PoolID: p.ID, ProcessGeneration: "fixture-generation", NativeState: "starting"}); err != nil {
		t.Fatal(err)
	}
	var state string
	if err = db.DB.QueryRowContext(ctx, "SELECT state FROM awb_runs WHERE id=?", r.ID).Scan(&state); err != nil || state != "starting" {
		t.Fatal("submission gate was not durable", err)
	}
	s.NativeID = "native-real"
	s.State = "active"
	if err = db.BindNativeSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err = db.BindNativeSession(ctx, s); err != nil {
		t.Fatal("repeated native ID should be idempotent", err)
	}
	if err = db.SetChannelControl(ctx, in.ChannelID, r.ID, "needs_review"); err != nil {
		t.Fatal(err)
	}
	if err = db.RecoverInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	control, err := db.ChannelControl(ctx, in.ChannelID)
	if err != nil || control != "open" {
		t.Fatal("historical run blocked the restarted channel", err)
	}
	last, err := db.RecentRun(ctx, in.ChannelID)
	if err != nil || last.State != "needs_review" {
		t.Fatal("starting run was mistaken for never submitted", err)
	}
	// Legacy recovery remains available for old records, but is no longer
	// required for ordinary messages after a restart.
	if err = db.SetChannelControl(ctx, in.ChannelID, r.ID, "needs_review"); err != nil {
		t.Fatal(err)
	}
	if db.RecoverChannel(ctx, id, in.ChannelID, "stale-run") == nil || db.RecoverChannel(ctx, "wrong-app", in.ChannelID, r.ID) == nil {
		t.Fatal("wrong recovery target accepted")
	}
	if err = db.RecoverChannel(ctx, id, in.ChannelID, r.ID); err != nil {
		t.Fatal("reviewed recovery failed", err)
	}
	control, err = db.ChannelControl(ctx, in.ChannelID)
	last, lastErr := db.RecentRun(ctx, in.ChannelID)
	if err != nil || lastErr != nil || control != "open" || last.State != "needs_review" {
		t.Fatal("recovery rewrote old unknown or kept barrier")
	}
	if db.RecoverChannel(ctx, id, in.ChannelID, r.ID) == nil {
		t.Fatal("stale repeat accepted")
	}
	if _, err = db.DB.ExecContext(ctx, `UPDATE awb_runs SET state='running',delivery_state='unknown' WHERE id=?`, r.ID); err != nil {
		t.Fatal(err)
	}
	if err = db.SetChannelControl(ctx, in.ChannelID, r.ID, "needs_review"); err != nil {
		t.Fatal(err)
	}
	if err = db.RecoverChannel(ctx, id, in.ChannelID, r.ID); err != nil {
		t.Fatal("stale running DB state cannot be reviewed", err)
	}
	last, err = db.RecentRun(ctx, in.ChannelID)
	if err != nil || last.State != "needs_review" || last.DeliveryState != "unknown" {
		t.Fatal("review manufactured a result", err)
	}
	if err = db.SetChannelControl(ctx, in.ChannelID, "", "needs_review"); err != nil {
		t.Fatal(err)
	}
	if db.RecoverChannel(ctx, id, in.ChannelID, r.ID) == nil {
		t.Fatal("run confirmation matched a no-run barrier")
	}
	if err = db.RecoverChannel(ctx, id, in.ChannelID, "none"); err != nil {
		t.Fatal("no-run preparation barrier cannot be reviewed", err)
	}
}
