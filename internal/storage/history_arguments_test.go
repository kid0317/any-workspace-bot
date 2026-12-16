package storage

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestActionHistoryPreservesArgumentsWithoutChangingDigest(t *testing.T) {
	s, m := mockStore(t)
	s.HistorySecrets = func() []string { return []string{"fixture-runtime-secret"} }
	call := ActionCall{ID: "action", AppID: "app", ChannelKey: "channel", ChatGroupID: "channel", SessionID: "session", RunID: "run", CallID: "call", Tool: "feishu.message_send_current_channel", ArgumentsDigest: "original-digest", ArgumentsJSON: json.RawMessage(`{"text":"business fixture-runtime-secret","preview_token":"temporary"}`)}
	m.ExpectExec("INSERT INTO awb_tool_actions.*arguments_json").WithArgs(call.ID, call.AppID, call.ChannelKey, call.ChatGroupID, call.SessionID, call.RunID, call.CallID, call.Tool, call.ArgumentsDigest, []byte(`{"preview_token":"[REDACTED]","text":"business [REDACTED]"}`)).WillReturnResult(sqlmock.NewResult(0, 1))
	if _, err := s.ClaimAction(context.Background(), call); err != nil {
		t.Fatal(err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
