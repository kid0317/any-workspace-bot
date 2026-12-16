package storage

import (
	"context"
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
)

func TestToolActionClaimAndStartAreScopedAndConditional(t *testing.T) {
	s, m := mockStore(t)
	call := ActionCall{ID: "id", AppID: "app", ChannelKey: "group:chat", ChatGroupID: "channel", SessionID: "session", RunID: "run", CallID: "call", Tool: "feishu.doc_read", ArgumentsDigest: "digest"}
	m.ExpectExec("INSERT INTO awb_tool_actions").WithArgs(call.ID, call.AppID, call.ChannelKey, call.ChatGroupID, call.SessionID, call.RunID, call.CallID, call.Tool, call.ArgumentsDigest, nil).WillReturnResult(sqlmock.NewResult(1, 1))
	claim, err := s.ClaimAction(context.Background(), call)
	if err != nil || claim != ActionClaimed {
		t.Fatal(claim, err)
	}
	m.ExpectExec("INSERT INTO awb_tool_actions").WillReturnError(&mysql.MySQLError{Number: 1062})
	claim, err = s.ClaimAction(context.Background(), call)
	if err != nil || claim != ActionConflict {
		t.Fatal(claim, err)
	}
	for _, count := range []int64{1, 0} {
		m.ExpectExec("UPDATE awb_tool_actions SET state='in_flight'.*state='claimed'").WithArgs("app", "session", "run", "call").WillReturnResult(sqlmock.NewResult(0, count))
		started, err := s.StartAction(context.Background(), "app", "session", "run", "call")
		if err != nil || started != (count == 1) {
			t.Fatal(started, err)
		}
	}
	if err = m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCompletedActionIsScopedAndCanReadInterruptedRecord(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectQuery("SELECT tool, arguments_digest, result_enc, COALESCE").WithArgs("app", "session", "run", "call").WillReturnRows(sqlmock.NewRows([]string{"tool", "digest", "result", "version", "state"}).AddRow("feishu.doc_read", "digest", nil, 0, "unknown"))
	result, found, err := s.GetCompletedAction(context.Background(), "app", "session", "run", "call")
	if err != nil || !found || result.State != ActionUnknown || result.ResultKeyVersion != 0 {
		t.Fatal(result, found, err)
	}
	m.ExpectQuery("SELECT tool, arguments_digest, result_enc, COALESCE").WithArgs("other-app", "session", "run", "call").WillReturnError(sql.ErrNoRows)
	_, found, err = s.GetCompletedAction(context.Background(), "other-app", "session", "run", "call")
	if err != nil || found {
		t.Fatal(found, err)
	}
	if err = m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestToolActionRecoveryOnlySettlesUnfinishedAndDoesNotReplay(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectExec("UPDATE awb_tool_actions SET state=CASE WHEN state='claimed' THEN 'cancelled_before_send' ELSE 'unknown' END.*WHERE state IN \\('claimed','in_flight'\\)").WillReturnResult(sqlmock.NewResult(0, 2))
	if err := s.RecoverToolActions(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCompleteToolActionCannotOverwriteTerminal(t *testing.T) {
	s, m := mockStore(t)
	result := ActionResult{AppID: "app", SessionID: "session", RunID: "run", CallID: "call", State: ActionSucceeded, ResultEnc: []byte("ciphertext"), ResultKeyVersion: 1}
	m.ExpectExec("UPDATE awb_tool_actions SET state=.*state IN \\('claimed','in_flight'\\)").WithArgs(result.State, result.ResultEnc, result.ResultKeyVersion, nil, result.AppID, result.SessionID, result.RunID, result.CallID).WillReturnResult(sqlmock.NewResult(0, 0))
	if err := s.CompleteAction(context.Background(), result); err == nil {
		t.Fatal("overwrote terminal action")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
