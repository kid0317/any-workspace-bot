package storage

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func (s *Store) BindNativeSession(ctx context.Context, v domain.Session) error {
	if v.NativeID == "" || v.StateStoreRef == "" {
		return errors.New("native_session_identity_invalid")
	}
	r, err := s.DB.ExecContext(ctx, `UPDATE awb_sessions SET native_id=?,state_store_ref=?,state='active' WHERE id=? AND app_id=? AND channel_id=? AND engine=? AND state IN ('opening','active') AND (native_id='' OR native_id=?)`, v.NativeID, v.StateStoreRef, v.ID, v.AppID, v.ChannelID, v.Engine, v.NativeID)
	if err != nil {
		return errors.New("native_session_persist_failed")
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		var matches int
		err = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM awb_sessions WHERE id=? AND app_id=? AND channel_id=? AND engine=? AND native_id=? AND state_store_ref=? AND state='active'`, v.ID, v.AppID, v.ChannelID, v.Engine, v.NativeID, v.StateStoreRef).Scan(&matches)
		if err == nil && matches == 1 {
			return nil
		}
	}
	if err != nil || n != 1 {
		return errors.New("native_session_identity_conflict")
	}
	return nil
}

func (s *Store) ChannelControl(ctx context.Context, channel string) (string, error) {
	var state string
	if err := s.DB.QueryRowContext(ctx, `SELECT control_state FROM chat_groups WHERE id=?`, channel).Scan(&state); err != nil {
		return "", errors.New("channel_control_read_failed")
	}
	return state, nil
}
func (s *Store) SetChannelControl(ctx context.Context, channel, run, state string) error {
	if state != "open" && state != "stopping" && state != "needs_review" {
		return errors.New("channel_control_invalid")
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE chat_groups SET control_state=?,control_run_id=NULLIF(?,'') WHERE id=?`, state, run, channel)
	if err != nil {
		return errors.New("channel_control_persist_failed")
	}
	return nil
}

func (s *Store) RecoverChannel(ctx context.Context, app, channel, expectedRun string) error {
	if app == "" || channel == "" || expectedRun == "" {
		return errors.New("channel_recovery_identity_required")
	}
	var result interface{ RowsAffected() (int64, error) }
	var err error
	if expectedRun == "none" {
		result, err = s.DB.ExecContext(ctx, `UPDATE chat_groups SET control_state='open' WHERE id=? AND app_id=? AND control_state='needs_review' AND control_run_id IS NULL`, channel, app)
	} else {
		// Manager has checked that no in-memory execution/queue remains, and
		// the operator explicitly acknowledged stop and unknown effects. A
		// failed terminal write may have left a running DB state; retain that
		// uncertainty as needs_review rather than inventing success.
		result, err = s.DB.ExecContext(ctx, `UPDATE chat_groups c JOIN awb_runs r ON r.id=c.control_run_id AND r.channel_id=c.id AND r.app_id=c.app_id SET r.state=IF(r.state IN ('queued','starting','running'),'needs_review',r.state),c.control_state='open',c.control_run_id=NULL WHERE c.id=? AND c.app_id=? AND c.control_state='needs_review' AND c.control_run_id=?`, channel, app, expectedRun)
	}
	if err != nil {
		return errors.New("channel_recovery_failed")
	}
	n, err := result.RowsAffected()
	if err != nil || n < 1 {
		return errors.New("channel_recovery_conflict")
	}
	return nil
}
func (s *Store) SetRunExecution(ctx context.Context, run string, v domain.NativeExecution) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return errors.New("native_execution_invalid")
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE awb_runs SET native_execution_json=? WHERE id=? AND state IN ('queued','running')`, raw, run)
	if err != nil {
		return errors.New("native_execution_persist_failed")
	}
	return nil
}

func (s *Store) PrepareNativeRun(ctx context.Context, run string, v domain.NativeExecution) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return errors.New("native_prepare_invalid")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("native_prepare_failed")
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE awb_runs SET state='starting',native_execution_json=? WHERE id=? AND state='queued'`, raw, run)
	if err != nil {
		return errors.New("native_prepare_failed")
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("native_prepare_conflict")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE awb_receipts SET state='starting' WHERE run_id=? AND state='queued'`, run); err != nil {
		return errors.New("native_prepare_failed")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE messages m JOIN awb_receipts r ON r.message_id=m.id SET m.status='starting' WHERE r.run_id=? AND m.status='queued'`, run); err != nil {
		return errors.New("native_prepare_failed")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE scheduled_task_runs sr JOIN awb_schedule_links l ON l.scheduled_run_id=sr.id SET sr.state='running',sr.started_at=COALESCE(sr.started_at,CURRENT_TIMESTAMP(3)),l.state='running' WHERE l.product_run_id=? AND sr.state='queued' AND l.state='queued'`, run); err != nil {
		return errors.New("native_prepare_failed")
	}
	if tx.Commit() != nil {
		return errors.New("native_prepare_failed")
	}
	return nil
}

// FinishRunResult preserves native result and usage in the terminal transaction.
func (s *Store) FinishRunResult(ctx context.Context, v domain.Run) error {
	return s.finishRun(ctx, v.ID, v.State, v.FinalText, v.ErrorCode, v.Usage, &v.Execution, nil)
}
