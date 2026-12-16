package storage

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

// Explicit opt-in. All contents are synthetic and cleanup is App-scoped. The
// recovery subtest additionally refuses to touch another App's unfinished work.
func TestS02MySQLConversationPersistence(t *testing.T) {
	if os.Getenv("ANYBOT_MYSQL_INTEGRATION") != "1" {
		t.Skip("explicit MySQL integration opt-in required")
	}
	path, env := os.Getenv("ANYBOT_INTEGRATION_CONFIG"), os.Getenv("ANYBOT_INTEGRATION_ENV_FILE")
	if path == "" || env == "" {
		t.Fatal("explicit integration configuration required")
	}
	cfg, err := config.Load(path, env)
	if err != nil {
		t.Fatal("integration configuration invalid")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	s, err := Open(ctx, cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err = s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.VerifySchema(ctx); err != nil {
		t.Fatal(err)
	}
	id := chatID()
	a := domain.App{ID: id, Name: "s02-test-" + id, FeishuAppID: "cli_s02_" + id, FeishuAppSecret: "synthetic-not-real", WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Model: "fixture", ReasoningEffort: "high", GroupMessageTriggerMode: "all", Enabled: false}
	if _, err = s.ImportApp(ctx, a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		queries := []string{
			`DELETE d FROM awb_delivery_slots d JOIN awb_runs r ON r.id=d.run_id WHERE r.app_id=?`,
			`DELETE FROM awb_runs WHERE app_id=?`,
			`DELETE FROM awb_sessions WHERE app_id=?`,
			`DELETE FROM awb_receipts WHERE app_id=?`,
			`DELETE m FROM messages m JOIN chat_groups c ON c.id=m.chat_group_id WHERE c.app_id=?`,
			`DELETE FROM chat_groups WHERE app_id=?`,
			`DELETE FROM apps WHERE id=?`,
		}
		for _, q := range queries {
			if _, err := s.DB.ExecContext(cleanup, q, a.ID); err != nil {
				t.Error("synthetic S02 cleanup failed")
			}
		}
	})
	input := func(message, text string) domain.Input {
		t.Helper()
		v, duplicate, e := s.Ingest(ctx, domain.Input{AppID: a.ID, MessageID: message, ChatID: "real-chat", ChatType: "p2p", SenderID: "sender-distinct-from-chat", Text: text, Kind: "text"})
		if e != nil || duplicate {
			t.Fatal("fixture ingest failed", e)
		}
		return v
	}
	one := input("input-one", "first marker")
	duplicateIn, duplicate, err := s.Ingest(ctx, domain.Input{AppID: a.ID, MessageID: one.MessageID, ChatID: "different-chat"})
	if err != nil || !duplicate || duplicateIn.ID != one.ID || duplicateIn.ChatID != one.ChatID {
		t.Fatal("App-message duplicate identity changed")
	}
	profile := domain.Profile{ID: "mock-v1", Engine: "mock", RuntimeVersion: "builtin-v1", Provider: "none", Model: "deterministic"}
	session := domain.Session{ID: chatID(), AppID: a.ID, ChannelID: one.ChannelID, WorkspaceDir: a.WorkspaceDir, Engine: "mock", State: "active", Profile: profile}
	session.NativeID = "mock:" + session.ID
	if err = s.CreateSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	active, err := s.ActiveSession(ctx, one.ChannelID)
	if err != nil || active == nil || active.NativeID != session.NativeID {
		t.Fatal("binding not restored")
	}
	run := func(inputs []domain.Input) domain.Run {
		t.Helper()
		ids := []string{}
		for _, in := range inputs {
			ids = append(ids, in.ID)
		}
		if e := s.SetInputState(ctx, ids, "queued", ""); e != nil {
			t.Fatal(e)
		}
		v := domain.Run{ID: chatID(), SessionID: session.ID, ChannelID: one.ChannelID, AppID: a.ID, Profile: profile, MessageIDs: ids}
		if e := s.CreateRun(ctx, v); e != nil {
			t.Fatal(e)
		}
		if e := s.StartRun(ctx, v.ID); e != nil {
			t.Fatal(e)
		}
		return v
	}
	firstRun := run([]domain.Input{one})
	if err = s.FinishRun(ctx, firstRun.ID, "succeeded", "first answer", ""); err != nil {
		t.Fatal(err)
	}
	previous, err := s.PreviousTurn(ctx, session.ID)
	if err != nil || previous == nil || previous.User != one.Text {
		t.Fatal("first turn not restored", err)
	}
	// Fixture execution has no model delay; make its chronology explicit instead
	// of depending on two timestamps landing in different milliseconds.
	if _, err = s.DB.ExecContext(ctx, `UPDATE awb_runs SET created_at=DATE_SUB(CURRENT_TIMESTAMP(3),INTERVAL 1 SECOND),completed_at=DATE_SUB(CURRENT_TIMESTAMP(3),INTERVAL 1 SECOND) WHERE id=?`, firstRun.ID); err != nil {
		t.Fatal("fixture chronology failed")
	}
	two, three := input("input-two", "second marker"), input("input-three", "third marker")
	secondRun := run([]domain.Input{three, two})
	if err = s.FinishRun(ctx, secondRun.ID, "succeeded", "second answer", ""); err != nil {
		t.Fatal(err)
	}
	previous, err = s.PreviousTurn(ctx, session.ID)
	if err != nil || previous == nil || previous.User != "third marker\nsecond marker" || previous.Assistant != "second answer" {
		t.Fatal("Batch history order lost", err)
	}
	for _, in := range []domain.Input{two, three} {
		var state, projection string
		if s.DB.QueryRowContext(ctx, `SELECT r.state,m.status FROM awb_receipts r JOIN messages m ON m.id=r.message_id WHERE m.id=?`, in.ID).Scan(&state, &projection) != nil || state != "succeeded" || projection != "succeeded" {
			t.Fatal("Batch terminal projection differs")
		}
	}
	delivery := domain.Delivery{RunID: secondRun.ID, Kind: "work", State: "pending"}
	if err = s.PutDelivery(ctx, delivery); err != nil {
		t.Fatal(err)
	}
	if ok, e := s.ClaimDelivery(ctx, delivery.RunID, delivery.Kind, 0); e != nil || !ok {
		t.Fatal("first claim failed")
	}
	if ok, e := s.ClaimDelivery(ctx, delivery.RunID, delivery.Kind, 0); e != nil || ok {
		t.Fatal("claim repeated")
	}
	delivery.State, delivery.MessageID = "sent", "synthetic-card-id"
	if err = s.PutDelivery(ctx, delivery); err != nil {
		t.Fatal(err)
	}
	delivery.State, delivery.MessageID, delivery.ErrorCode = "unknown", "", "work_patch_unknown"
	if err = s.PutDelivery(ctx, delivery); err != nil {
		t.Fatal(err)
	}
	var state, botID, code string
	if s.DB.QueryRowContext(ctx, `SELECT state,feishu_message_id,error_code FROM awb_delivery_slots WHERE run_id=?`, secondRun.ID).Scan(&state, &botID, &code) != nil || state != "sent" || botID != "synthetic-card-id" || code != "work_patch_unknown" {
		t.Fatal("patch result erased confirmed create")
	}
	if err = s.SetRunDelivery(ctx, secondRun.ID, "unknown"); err != nil {
		t.Fatal(err)
	}
	if got, e := s.RecentRun(ctx, one.ChannelID); e != nil || got == nil || got.DeliveryState != "unknown" || got.State != "succeeded" {
		t.Fatal("execution and delivery conflated")
	}
	unsupported := input("unsupported", "fixture unsupported")
	if err = s.SetInputState(ctx, []string{unsupported.ID}, "unsupported", "unsupported_type"); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishCommand(ctx, unsupported.ID, domain.CommandResult{ReplyState: "sent", ReplyMessageID: "synthetic-notice"}); err != nil {
		t.Fatal(err)
	}
	if s.DB.QueryRowContext(ctx, `SELECT state,reason,reply_state FROM awb_receipts WHERE message_id=?`, unsupported.ID).Scan(&state, &code, &botID) != nil || state != "unsupported" || code != "unsupported_type" || botID != "sent" {
		t.Fatal("notice reset rejected input")
	}
	lastSuccessfulUser := "third marker\nsecond marker"
	t.Run("recovery", func(t *testing.T) {
		var other int
		if s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM awb_receipts WHERE app_id<>? AND state IN ('received','queued','running')`, a.ID).Scan(&other) != nil {
			t.Fatal("recovery guard failed")
		}
		if other > 0 {
			t.Skip("another App has unfinished input; preserve it")
		}
		if s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM awb_delivery_slots d JOIN awb_runs r ON r.id=d.run_id WHERE r.app_id<>? AND d.state IN ('pending','in_flight')`, a.ID).Scan(&other) != nil {
			t.Fatal("recovery guard failed")
		}
		if other > 0 {
			t.Skip("another App has unfinished delivery; preserve it")
		}
		if s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM awb_runs WHERE app_id<>? AND (delivery_state='pending' OR state IN ('queued','running'))`, a.ID).Scan(&other) != nil {
			t.Fatal("recovery guard failed")
		}
		if other > 0 {
			t.Skip("another App has unfinished Run; preserve it")
		}
		// Execution finished before the first segment was sent. A separate
		// successful fixture (firstRun) has no slot yet, covering that window too.
		pending := run([]domain.Input{input("pending-delivery", "pending delivery marker")})
		if err = s.FinishRun(ctx, pending.ID, "succeeded", "pending delivery answer", ""); err != nil {
			t.Fatal(err)
		}
		lastSuccessfulUser = "pending delivery marker"
		if err = s.PutDelivery(ctx, domain.Delivery{RunID: pending.ID, Kind: "companion", State: "pending"}); err != nil {
			t.Fatal(err)
		}
		interrupted := run([]domain.Input{input("recovery", "recovery marker")})
		d := domain.Delivery{RunID: interrupted.ID, Kind: "companion", State: "in_flight"}
		if err = s.PutDelivery(ctx, d); err != nil {
			t.Fatal(err)
		}
		if err = s.PutDelivery(ctx, domain.Delivery{RunID: interrupted.ID, Kind: "companion", Segment: 1, State: "pending"}); err != nil {
			t.Fatal(err)
		}
		if err = s.RecoverInterrupted(ctx); err != nil {
			t.Fatal(err)
		}
		if got, e := s.RecentRun(ctx, one.ChannelID); e != nil || got == nil || got.State != "interrupted" || got.DeliveryState != "unknown" {
			t.Fatal("in-flight work not reconciled")
		}
		if s.DB.QueryRowContext(ctx, `SELECT state FROM awb_delivery_slots WHERE run_id=? AND segment=0`, interrupted.ID).Scan(&state) != nil || state != "unknown" {
			t.Fatal("in-flight delivery replayable")
		}
		for _, id := range []string{firstRun.ID, pending.ID} {
			var execution, delivery string
			if s.DB.QueryRowContext(ctx, `SELECT state,delivery_state FROM awb_runs WHERE id=?`, id).Scan(&execution, &delivery) != nil || execution != "succeeded" || delivery != "interrupted" {
				t.Fatal("unsent delivery remained pending or changed successful execution")
			}
		}
		if s.DB.QueryRowContext(ctx, `SELECT state FROM awb_delivery_slots WHERE run_id=?`, pending.ID).Scan(&state) != nil || state != "cancelled" {
			t.Fatal("unsent first slot not cancelled")
		}
		if s.DB.QueryRowContext(ctx, `SELECT state FROM awb_delivery_slots WHERE run_id=? AND segment=1`, interrupted.ID).Scan(&state) != nil || state != "cancelled" {
			t.Fatal("unsent remaining slot not cancelled")
		}
	})
	if err = s.ArchiveSession(ctx, one.ChannelID, session.ID); err != nil {
		t.Fatal(err)
	}
	if got, e := s.ActiveSession(ctx, one.ChannelID); e != nil || got != nil {
		t.Fatal("archived session remains bound")
	}
	if previous, err = s.PreviousTurn(ctx, session.ID); err != nil || previous == nil || previous.User != lastSuccessfulUser {
		t.Fatal("archive deleted history")
	}
}
