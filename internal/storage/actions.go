package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

type ActionCall struct {
	ID, AppID, ChannelKey, ChatGroupID, SessionID, RunID, CallID, Tool, ArgumentsDigest string
	ArgumentsJSON                                                                       json.RawMessage
}

type ActionClaim string

const (
	ActionClaimed  ActionClaim = "claimed"
	ActionConflict ActionClaim = "conflict"
)

type ActionState string

const (
	ActionSucceeded           ActionState = "succeeded"
	ActionRejected            ActionState = "rejected"
	ActionUnknown             ActionState = "unknown"
	ActionCancelledBeforeSend ActionState = "cancelled_before_send"
)

func (s ActionState) terminal() bool {
	return s == ActionSucceeded || s == ActionRejected || s == ActionUnknown || s == ActionCancelledBeforeSend
}

// ClaimAction creates the durable at-most-once boundary before validation or
// any external Feishu call. A separate StartAction transition records the
// point at which the service is permitted to begin an external call.
func (s *Store) ClaimAction(ctx context.Context, call ActionCall) (ActionClaim, error) {
	var arguments any
	if len(call.ArgumentsJSON) > 0 {
		var secrets []string
		if s.HistorySecrets != nil {
			secrets = s.HistorySecrets()
		}
		arguments = []byte(enginegateway.SafeHistoryJSON(call.ArgumentsJSON, secrets...))
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO awb_tool_actions (id,app_id,channel_key,chat_group_id,session_id,run_id,call_id,tool,arguments_digest,arguments_json,state) VALUES (?,?,?,?,?,?,?,?,?,?,'claimed')`, call.ID, call.AppID, call.ChannelKey, call.ChatGroupID, call.SessionID, call.RunID, call.CallID, call.Tool, call.ArgumentsDigest, arguments)
	if err == nil {
		return ActionClaimed, nil
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
		return ActionConflict, nil
	}
	return "", fmt.Errorf("claim feishu action: %w", err)
}

// StartAction is the last durable state transition before an external Feishu
// request. It prevents a stale or duplicate claimant from sending anything.
func (s *Store) StartAction(ctx context.Context, appID, sessionID, runID, callID string) (bool, error) {
	result, err := s.DB.ExecContext(ctx, `UPDATE awb_tool_actions SET state='in_flight' WHERE app_id=? AND session_id=? AND run_id=? AND call_id=? AND state='claimed'`, appID, sessionID, runID, callID)
	if err != nil {
		return false, fmt.Errorf("start feishu action: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("start feishu action rows: %w", err)
	}
	return changed == 1, nil
}

type ActionResult struct {
	AppID, SessionID, RunID, CallID, ObjectDigest string
	ResultEnc                                     []byte
	ResultKeyVersion                              int
	State                                         ActionState
}

type CompletedAction struct {
	Tool, ArgumentsDigest string
	ResultEnc             []byte
	ResultKeyVersion      int
	State                 ActionState
}

func (s *Store) GetCompletedAction(ctx context.Context, appID, sessionID, runID, callID string) (CompletedAction, bool, error) {
	var replay CompletedAction
	err := s.DB.QueryRowContext(ctx, `SELECT tool, arguments_digest, result_enc, COALESCE(result_key_version,0), state FROM awb_tool_actions WHERE app_id=? AND session_id=? AND run_id=? AND call_id=? AND state IN ('succeeded','rejected','unknown','cancelled_before_send')`, appID, sessionID, runID, callID).Scan(&replay.Tool, &replay.ArgumentsDigest, &replay.ResultEnc, &replay.ResultKeyVersion, &replay.State)
	if errors.Is(err, sql.ErrNoRows) {
		return CompletedAction{}, false, nil
	}
	if err != nil {
		return CompletedAction{}, false, fmt.Errorf("get completed feishu action: %w", err)
	}
	return replay, true, nil
}

func (s *Store) CompleteAction(ctx context.Context, result ActionResult) error {
	if result.State == "" {
		result.State = ActionSucceeded
	}
	if !result.State.terminal() {
		return fmt.Errorf("complete feishu action: invalid terminal state")
	}
	execResult, err := s.DB.ExecContext(ctx, `UPDATE awb_tool_actions SET state=?, result_enc=?, result_key_version=?, object_id_digest=?, completed_at=CURRENT_TIMESTAMP(3) WHERE app_id=? AND session_id=? AND run_id=? AND call_id=? AND state IN ('claimed','in_flight')`, result.State, result.ResultEnc, result.ResultKeyVersion, actionNullableString(result.ObjectDigest), result.AppID, result.SessionID, result.RunID, result.CallID)
	if err != nil {
		return fmt.Errorf("complete feishu action: %w", err)
	}
	changed, err := execResult.RowsAffected()
	if err != nil {
		return fmt.Errorf("complete feishu action rows: %w", err)
	}
	if changed != 1 {
		return fmt.Errorf("complete feishu action: invalid state")
	}
	return nil
}

func actionNullableString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// RecoverToolActions closes unfinished local actions without replaying them.
// A claimed action has not crossed StartAction; in-flight writes need inspection.
func (s *Store) RecoverToolActions(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE awb_tool_actions SET state=CASE WHEN state='claimed' THEN 'cancelled_before_send' ELSE 'unknown' END, completed_at=CURRENT_TIMESTAMP(3) WHERE state IN ('claimed','in_flight')`)
	if err != nil {
		return errors.New("tool_action_recovery_failed")
	}
	return nil
}
