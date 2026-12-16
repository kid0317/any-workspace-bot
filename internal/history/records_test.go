package history

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kid0317/any-workspace-bot/internal/feishuaction"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

func expectRun(mock sqlmock.Sqlmock, result []byte) {
	mock.ExpectQuery(`SELECT .* FROM awb_runs r`).WithArgs("run").WillReturnRows(sqlmock.NewRows([]string{"id", "profile_json", "session_id", "input_message_ids", "delivery_state", "final_text"}).AddRow("run", `{"Engine":"codex","Provider":"glm","Model":"fixture","CredentialRef":"PRIVATE_REF"}`, nil, `["m1","m2"]`, "failed", "correct answer"))
	mock.ExpectQuery(`SELECT .* FROM messages m`).WithArgs("run").WillReturnRows(sqlmock.NewRows([]string{"id", "user_content"}).AddRow("m1", "first input").AddRow("m2", "second input"))
	mock.ExpectQuery(`SELECT .* FROM awb_tool_actions`).WithArgs("run").WillReturnRows(sqlmock.NewRows([]string{"id", "app_id", "session_id", "run_id", "call_id", "tool", "arguments_json", "result_enc", "result_key_version"}).AddRow("action", "app", "session", "run", "call", "feishu.message_send_current_channel", nil, result, 1))
	mock.ExpectQuery(`SELECT .* FROM awb_delivery_slots`).WithArgs("run").WillReturnRows(sqlmock.NewRows([]string{"kind", "state"}).AddRow("card", "failed"))
	mock.ExpectQuery(`SELECT .* FROM awb_schedule_links l`).WithArgs("run").WillReturnRows(sqlmock.NewRows([]string{"scheduled_run_id"}))
	mock.ExpectQuery(`SELECT .* FROM awb_attachments`).WithArgs("run").WillReturnRows(sqlmock.NewRows([]string{"id", "state"}).AddRow("attachment", "expired"))
}

func TestRunDetailPreservesSeparateFactsAndDecryptsOriginalActionAAD(t *testing.T) {
	s, mock := testService(t)
	p, err := feishuaction.NewResultProtector([]feishuaction.KeyConfig{{Version: 1, Key: []byte(strings.Repeat("k", 32))}})
	if err != nil {
		t.Fatal(err)
	}
	sealed, _, err := p.Seal("app", "session", "run", "call", "feishu.message_send_current_channel", []byte(`{"message_id":"sent-id","access_token":"must-not-leak","exact_count":9007199254740993}`))
	if err != nil {
		t.Fatal(err)
	}
	s.Protector = p
	expectRun(mock, sealed)
	raw, err := s.Query(context.Background(), "record_get", json.RawMessage(`{"record_ref":"run:run"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "must-not-leak") || strings.Contains(string(raw), "PRIVATE_REF") || strings.Contains(string(raw), "result_enc") {
		t.Fatalf("unsafe projection=%s", raw)
	}
	for _, expected := range []string{`"result_status":"available"`, `"message_id":"sent-id"`, `"arguments_status":"unavailable_legacy_digest_only"`, `"delivery_state":"failed"`, `"state":"expired"`, `"session_id":null`, `"Engine":"codex"`, `"input_message_ids":["m1","m2"]`, `"exact_count":9007199254740993`} {
		if !strings.Contains(string(raw), expected) {
			t.Fatalf("missing %s: %s", expected, raw)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUnavailableResultKeyDoesNotHideOtherRunFacts(t *testing.T) {
	s, mock := testService(t)
	expectRun(mock, []byte("unreadable-ciphertext"))
	raw, err := s.Query(context.Background(), "record_get", json.RawMessage(`{"record_ref":"run:run"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"result_status":"unreadable"`) || !strings.Contains(string(raw), "correct answer") || strings.Contains(string(raw), "unreadable-ciphertext") {
		t.Fatalf("projection=%s", raw)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestTargetsDoNotInventMessageReferences(t *testing.T) {
	s, mock := testService(t)
	mock.ExpectQuery(`SELECT .* FROM apps a`).WithArgs("app", 21).WillReturnRows(sqlmock.NewRows([]string{"created_at", "cursor_id", "app_id", "app_name", "channel_id"}).AddRow(time.Now(), "app:", "app", "no-channel-app", nil))
	raw, err := s.Query(context.Background(), "targets_list", json.RawMessage(`{"app_id":"app"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "record_ref") || !strings.Contains(string(raw), "no-channel-app") {
		t.Fatalf("target=%s", raw)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestExecuteAuditsQueryAndReferencesWithoutCopyingHistoricalBody(t *testing.T) {
	s, mock := testService(t)
	mock.ExpectExec(`INSERT INTO awb_tool_actions`).WithArgs(sqlmock.AnyArg(), "app", "channel", "channel", "session", "current-run", "call", "history.messages_list", sqlmock.AnyArg(), []byte(`{}`)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT .* FROM messages m`).WithArgs(21).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "source", "user_content"}).AddRow("old-message", time.Now(), "legacy", "HISTORICAL_BODY_NOT_MATERIALIZED"))
	mock.ExpectExec(`UPDATE awb_tool_actions`).WithArgs("succeeded", []byte(`{"query":{},"source_refs":["message:old-message"]}`), "app", "session", "current-run", "call").WillReturnResult(sqlmock.NewResult(0, 1))
	result, err := s.Execute(context.Background(), feishuaction.Route{AppID: "app", ChatGroupID: "channel", ChannelKey: "channel"}, toolcatalog.ToolCall{SessionID: "session", RunID: "current-run", CallID: "call", Tool: "history.messages_list", Arguments: json.RawMessage(`{}`)})
	if err != nil || !result.Success || !strings.Contains(result.ContentItems[0].Text, "HISTORICAL_BODY_NOT_MATERIALIZED") {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
