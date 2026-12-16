package storage

import (
	"context"
	"database/sql"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func TestRecentRunReadsScriptWithoutNativeSession(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectQuery("SELECT id,session_id,channel_id.*FROM awb_runs").WithArgs("channel").WillReturnRows(sqlmock.NewRows([]string{"id", "session_id", "channel_id", "app_id", "state", "error_code", "profile_json", "input_message_ids", "final_text", "delivery_state", "started_at", "completed_at", "usage_json", "native_execution_json"}).AddRow("script-run", nil, "channel", "app", "succeeded", "", `{}`, `[]`, "output", "skipped_silent", nil, nil, nil, nil))
	run, err := s.RecentRun(context.Background(), "channel")
	if err != nil || run == nil || run.ID != "script-run" || run.SessionID != "" || run.FinalText != "output" {
		t.Fatalf("script run unreadable: %+v %v", run, err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDetachedSessionPersistsAndArchivesWithoutChannelBinding(t *testing.T) {
	s, m := mockStore(t)
	session := domain.Session{ID: "detached", AppID: "app", ChannelID: "channel", WorkspaceDir: "/workspace", Engine: "claude", State: "active", Profile: domain.Profile{ID: "profile", Engine: "claude"}}
	m.ExpectExec(regexp.QuoteMeta("INSERT INTO awb_sessions (id,app_id,channel_id,workspace_dir,engine,native_id,state,profile_json,state_store_ref) VALUES (?,?,?,?,?,?,?,?,?)")).
		WithArgs(session.ID, session.AppID, session.ChannelID, session.WorkspaceDir, session.Engine, session.NativeID, session.State, sqlmock.AnyArg(), session.StateStoreRef).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if err := s.CreateDetachedSession(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	m.ExpectExec("UPDATE awb_sessions SET state='archived'.*id=\\? AND state='active'").WithArgs(session.ID).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := s.ArchiveDetachedSession(context.Background(), session.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestScheduledClaimIsQueuedBeforeWorkerPublication(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectExec("UPDATE scheduled_task_runs sr JOIN awb_schedule_links.*sr.state='queued'").WithArgs("scheduled-run", "claim-token").WillReturnResult(sqlmock.NewResult(0, 2))
	if err := s.QueueScheduledClaim(context.Background(), "scheduled-run", "claim-token"); err != nil {
		t.Fatal(err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

var inputColumns = []string{"id", "trace_id", "app_id", "channel_id", "chat_type", "chat_id", "event_id", "message_id", "sender_id", "text", "kind", "command", "created_at", "received_at", "ingest_seq"}

func TestS02DuplicateReceiptDoesNotMutateOrReexecute(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectQuery("SELECT m.id").WithArgs("app-a", "message-1").WillReturnRows(sqlmock.NewRows(inputColumns).AddRow("input-1", "trace", "app-a", "channel-1", "p2p", "real-chat", "event-1", "message-1", "sender", "old text", "text", "", nil, nil, 1))
	m.ExpectQuery("SELECT input_parts_json FROM messages").WithArgs("input-1").WillReturnRows(sqlmock.NewRows([]string{"parts"}).AddRow(nil))
	in, duplicate, err := s.Ingest(context.Background(), domain.Input{AppID: "app-a", MessageID: "message-1"})
	if err != nil || !duplicate || in.ChannelID != "channel-1" || in.ChatID != "real-chat" {
		t.Fatalf("duplicate read failed: %v", err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestS02FinishRunUpdatesReceiptAndMessageAtomically(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectBegin()
	m.ExpectExec("UPDATE awb_runs SET state").WithArgs("succeeded", "answer", "", "run-1").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("UPDATE awb_receipts SET state").WithArgs("succeeded", "", "run-1").WillReturnResult(sqlmock.NewResult(0, 2))
	m.ExpectExec("UPDATE messages m JOIN awb_receipts").WithArgs("succeeded", "answer", "", "run-1").WillReturnResult(sqlmock.NewResult(0, 2))
	m.ExpectExec("UPDATE scheduled_task_runs sr JOIN awb_schedule_links").WithArgs("succeeded", "", "succeeded", "", "run-1").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectCommit()
	if err := s.FinishRun(context.Background(), "run-1", "succeeded", "answer", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestS02FinishRunRollsBackWhenReceiptFails(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectBegin()
	m.ExpectExec("UPDATE awb_runs SET state").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("UPDATE awb_receipts SET state").WillReturnError(sql.ErrConnDone)
	m.ExpectRollback()
	if s.FinishRun(context.Background(), "run-1", "succeeded", "answer", "") == nil {
		t.Fatal("partial transaction succeeded")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestScheduledScriptTerminalPersistsBoundedOutputMetadata(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectBegin()
	m.ExpectExec("UPDATE awb_runs SET state").WithArgs("succeeded", "output", "", "run-script").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("UPDATE awb_receipts SET state").WithArgs("succeeded", "", "run-script").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectExec("UPDATE messages m JOIN awb_receipts").WithArgs("succeeded", "output", "", "run-script").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectExec("UPDATE scheduled_task_runs sr JOIN awb_schedule_links.*sr.exit_code").WithArgs("succeeded", "", 0, int64(4096), true, "succeeded", "", "run-script").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectCommit()
	if err := s.FinishScriptRun(context.Background(), "run-script", "succeeded", "output", "", domain.ScriptResult{Output: "output", ExitCode: 0, OutputBytes: 4096, Truncated: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestS02DeliveryClaimCannotRepeatSentOrUnknown(t *testing.T) {
	for _, affected := range []int64{1, 0} {
		s, m := mockStore(t)
		m.ExpectExec("UPDATE awb_delivery_slots SET state = 'in_flight'.*state = 'pending'").WithArgs("run", "companion", 0).WillReturnResult(sqlmock.NewResult(0, affected))
		claimed, err := s.ClaimDelivery(context.Background(), "run", "companion", 0)
		if err != nil || claimed != (affected == 1) {
			t.Fatal("claim state wrong")
		}
		if err := m.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestS02PreviousTurnKeepsBatchOrder(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectQuery("SELECT input_message_ids, final_text FROM awb_runs.*state = 'succeeded'").WithArgs("session").WillReturnRows(sqlmock.NewRows([]string{"ids", "answer"}).AddRow(`["m2","m1"]`, "answer"))
	m.ExpectQuery("SELECT user_content FROM messages WHERE id").WithArgs("m2").WillReturnRows(sqlmock.NewRows([]string{"text"}).AddRow("second"))
	m.ExpectQuery("SELECT user_content FROM messages WHERE id").WithArgs("m1").WillReturnRows(sqlmock.NewRows([]string{"text"}).AddRow("first"))
	turn, err := s.PreviousTurn(context.Background(), "session")
	if err != nil || turn.User != "second\nfirst" || turn.Assistant != "answer" {
		t.Fatalf("history not preserved: %v", err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestS02VerifySchemaRejectsMissingChatTable(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectQuery("SELECT DATABASE").WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow("any_workspace_bot_dev"))
	for _, v := range migrationFiles() {
		m.ExpectQuery("SELECT checksum").WithArgs(v.Name).WillReturnRows(sqlmock.NewRows([]string{"checksum"}).AddRow(v.Checksum))
	}
	m.ExpectQuery("SELECT id, name").WillReturnRows(sqlmock.NewRows(columns))
	m.ExpectQuery("SELECT id,app_id,chat_type,chat_id,active_session_id FROM chat_groups LIMIT 0").WillReturnError(sql.ErrNoRows)
	if s.VerifySchema(context.Background()) == nil {
		t.Fatal("missing chat table reported ready")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestS02RecoverySettlesUnsentDeliveryWithoutOverwritingUnknown(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectQuery("SELECT DATABASE").WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow("any_workspace_bot_dev"))
	m.ExpectBegin()
	for _, q := range []string{
		"UPDATE chat_groups c JOIN awb_runs r.*JOIN awb_schedule_links",
		"UPDATE awb_runs r JOIN awb_schedule_links.*needs_review",
		"UPDATE awb_runs r JOIN awb_schedule_links.*interrupted",
		"UPDATE awb_sessions s JOIN awb_runs r.*JOIN awb_schedule_links",
		"UPDATE chat_groups c JOIN awb_runs",
		"UPDATE awb_runs r JOIN awb_sessions",
		"UPDATE awb_receipts q JOIN awb_runs",
		"UPDATE messages m JOIN awb_receipts.*needs_review",
		"UPDATE awb_runs r LEFT JOIN awb_schedule_links.*state='interrupted'",
		"UPDATE awb_receipts SET state='interrupted'",
		"UPDATE messages m JOIN awb_receipts",
		"UPDATE awb_runs r JOIN awb_delivery_slots.*delivery_state='unknown'.*d.state='in_flight'",
		"UPDATE awb_delivery_slots SET state='unknown'.*state='in_flight'",
		"UPDATE awb_runs SET delivery_state='interrupted' WHERE delivery_state='pending'",
		"UPDATE awb_delivery_slots SET state='cancelled'.*state='pending'",
	} {
		m.ExpectExec(q).WillReturnResult(sqlmock.NewResult(0, 1))
	}
	m.ExpectCommit()
	if err := s.RecoverInterrupted(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
