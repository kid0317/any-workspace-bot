package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

type Restart struct {
	ID        string     `json:"id"`
	State     string     `json:"state"`
	DelayMS   int64      `json:"delay_ms"`
	AfterRun  string     `json:"after_run,omitempty"`
	NotBefore *time.Time `json:"not_before,omitempty"`
	BeforePID int        `json:"before_pid"`
	AfterPID  int        `json:"after_pid"`
	ErrorCode string     `json:"error_code,omitempty"`
}

func (s *Store) Restart(ctx context.Context, id string) (Restart, error) {
	var r Restart
	var stored sql.NullTime
	query := `SELECT id,state,delay_ms,after_run,not_before,before_pid,after_pid,error_code FROM awb_restarts WHERE id=?`
	args := []any{id}
	if id == "" {
		query = `SELECT id,state,delay_ms,after_run,not_before,before_pid,after_pid,error_code FROM awb_restarts ORDER BY created_at DESC LIMIT 1`
		args = nil
	}
	if s.DB.QueryRowContext(ctx, query, args...).Scan(&r.ID, &r.State, &r.DelayMS, &r.AfterRun, &stored, &r.BeforePID, &r.AfterPID, &r.ErrorCode) != nil {
		return r, errors.New("restart_not_found")
	}
	if stored.Valid {
		t := stored.Time
		at := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
		r.NotBefore = &at
	}
	return r, nil
}
func (s *Store) CreateRestart(ctx context.Context, delay time.Duration, run string, pid int) (Restart, error) {
	if delay < time.Second || pid < 1 {
		return Restart{}, errors.New("invalid_restart_request")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Restart{}, errors.New("restart_create_failed")
	}
	defer tx.Rollback()
	if run != "" {
		var state, delivery string
		if tx.QueryRowContext(ctx, `SELECT state,delivery_state FROM awb_runs WHERE id=? FOR UPDATE`, run).Scan(&state, &delivery) != nil || (state != "running" && state != "starting") || delivery != "pending" {
			return Restart{}, errors.New("restart_requires_running_undelivered_run")
		}
	}
	r := Restart{ID: uuid.NewString(), State: "waiting_reply", DelayMS: delay.Milliseconds(), AfterRun: run, BeforePID: pid}
	var storedBefore any
	if run == "" {
		r.State = "countdown"
		at := time.Now().UTC().Add(delay)
		r.NotBefore = &at
		storedBefore = at.Format("2006-01-02 15:04:05.000")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO awb_restarts(id,active_slot,state,delay_ms,after_run,not_before,before_pid) VALUES (?,1,?,?,?,?,?)`, r.ID, r.State, r.DelayMS, r.AfterRun, storedBefore, r.BeforePID)
	if err != nil {
		return r, errors.New("restart_already_pending_or_create_failed")
	}
	if tx.Commit() != nil {
		return r, errors.New("restart_create_failed")
	}
	return r, nil
}
func (s *Store) RestartNotice(ctx context.Context, run string) (string, error) {
	var delay int64
	err := s.DB.QueryRowContext(ctx, `SELECT delay_ms FROM awb_restarts WHERE after_run=? AND active_slot=1 AND state='waiting_reply'`, run).Scan(&delay)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("restart_notice_unavailable")
	}
	result, err := s.DB.ExecContext(ctx, `UPDATE awb_restarts SET state='waiting_delivery' WHERE after_run=? AND active_slot=1 AND state='waiting_reply'`, run)
	if err != nil {
		return "", errors.New("restart_notice_unavailable")
	}
	n, err := result.RowsAffected()
	if err != nil {
		return "", errors.New("restart_notice_unavailable")
	}
	if n != 1 {
		return "", nil
	}
	return fmt.Sprintf("服务将在本条回复成功送达后约 %s 重启；如仍有任务运行，将顺延至任务完成。", (time.Duration(delay) * time.Millisecond).String()), nil
}

// Reply delivery is the only event that starts a bound countdown.
func (s *Store) AdvanceRestart(ctx context.Context, r Restart) (Restart, error) {
	if r.State != "waiting_reply" && r.State != "waiting_delivery" {
		return r, nil
	}
	var state, delivery string
	if s.DB.QueryRowContext(ctx, `SELECT state,delivery_state FROM awb_runs WHERE id=?`, r.AfterRun).Scan(&state, &delivery) != nil {
		return r, errors.New("restart_run_unavailable")
	}
	if state == "succeeded" && delivery == "sent" {
		if r.State != "waiting_delivery" {
			_, err := s.SetRestartState(ctx, r.ID, "failed", "restart_notice_missing", 0)
			if err != nil {
				return r, err
			}
			return s.Restart(ctx, r.ID)
		}
		at := time.Now().UTC().Add(time.Duration(r.DelayMS) * time.Millisecond)
		_, err := s.DB.ExecContext(ctx, `UPDATE awb_restarts SET state='countdown',not_before=? WHERE id=? AND state='waiting_delivery'`, at.Format("2006-01-02 15:04:05.000"), r.ID)
		if err != nil {
			return r, errors.New("restart_update_failed")
		}
		return s.Restart(ctx, r.ID)
	}
	if state == "failed" || state == "cancelled" || state == "interrupted" || state == "needs_review" || delivery == "failed" || delivery == "unknown" || delivery == "cancelled" || delivery == "interrupted" || delivery == "empty_output" || delivery == "skipped_silent" {
		if _, err := s.SetRestartState(ctx, r.ID, "failed", "reply_not_delivered", 0); err != nil {
			return r, err
		}
		return s.Restart(ctx, r.ID)
	}
	return r, nil
}
func (s *Store) SetRestartState(ctx context.Context, id, state, code string, pid int) (bool, error) {
	var query string
	var args []any
	switch state {
	case "cancelled":
		query = `UPDATE awb_restarts SET state=?,error_code=?,active_slot=NULL WHERE id=? AND state IN ('waiting_reply','waiting_delivery','countdown','waiting_idle')`
		args = []any{state, code, id}
	case "succeeded", "failed":
		query = `UPDATE awb_restarts SET state=?,error_code=?,after_pid=?,active_slot=NULL WHERE id=? AND active_slot=1`
		args = []any{state, code, pid, id}
	case "waiting_idle", "executing":
		query = `UPDATE awb_restarts SET state=?,error_code=? WHERE id=? AND state IN ('countdown','waiting_idle')`
		args = []any{state, code, id}
	default:
		return false, errors.New("invalid_restart_transition")
	}
	result, err := s.DB.ExecContext(ctx, query, args...)
	if err != nil {
		return false, errors.New("restart_update_failed")
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
