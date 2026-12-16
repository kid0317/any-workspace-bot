package schedule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

func (r Repository) ListDue(ctx context.Context, now time.Time, limit int) ([]DueTask, error) {
	if r.DB == nil || now.IsZero() || limit < 1 {
		return nil, errors.New("schedule_due_invalid")
	}
	if limit > 1000 {
		limit = 1000
	}
	rows, err := r.DB.QueryContext(ctx, `SELECT t.id,t.kind,t.version,t.next_run_at,a.enabled FROM scheduled_tasks t JOIN apps a ON a.id=t.app_id WHERE t.enabled=TRUE AND t.next_run_at IS NOT NULL AND t.next_run_at<=? ORDER BY t.next_run_at,t.id LIMIT ?`, now.UTC(), limit)
	if err != nil {
		return nil, errors.New("schedule_due_read_failed")
	}
	defer rows.Close()
	var due []DueTask
	for rows.Next() {
		var v DueTask
		if rows.Scan(&v.ID, &v.Kind, &v.Version, &v.NextRunAt, &v.AppEnabled) != nil {
			return nil, errors.New("schedule_due_read_failed")
		}
		v.NextRunAt = v.NextRunAt.UTC()
		due = append(due, v)
	}
	if rows.Err() != nil {
		return nil, errors.New("schedule_due_read_failed")
	}
	return due, nil
}

type lockedTask struct {
	id, app, channel, owner, kind, cron, timezone, payload string
	version                                                uint64
	silent, enabled, appEnabled                            bool
	next                                                   time.Time
	binding                                                Binding
}

func (r Repository) lockDue(ctx context.Context, tx *sql.Tx, id string) (lockedTask, error) {
	var v lockedTask
	var profile []byte
	err := tx.QueryRowContext(ctx, `SELECT t.id,t.app_id,t.chat_group_id,t.creator_open_id,t.kind,t.cron_expression,t.timezone,t.payload_text,t.version,t.silent,t.enabled,t.next_run_at,a.enabled,b.profile_json,b.workspace_dir,b.catalog,b.os_identity FROM scheduled_tasks t JOIN apps a ON a.id=t.app_id JOIN awb_task_bindings b ON b.task_id=t.id AND b.task_version=t.version WHERE t.id=? FOR UPDATE`, id).Scan(&v.id, &v.app, &v.channel, &v.owner, &v.kind, &v.cron, &v.timezone, &v.payload, &v.version, &v.silent, &v.enabled, &v.next, &v.appEnabled, &profile, &v.binding.WorkspaceDir, &v.binding.Catalog, &v.binding.OSIdentity)
	if errors.Is(err, sql.ErrNoRows) {
		return v, ErrClaimConflict
	}
	if err != nil {
		return v, errors.New("schedule_claim_read_failed")
	}
	if json.Unmarshal(profile, &v.binding.Profile) != nil {
		return v, errors.New("schedule_binding_invalid")
	}
	v.next = v.next.UTC()
	return v, nil
}

func nextAfter(v lockedTask, now time.Time) (time.Time, error) {
	cron, err := ParseCron(v.cron, v.timezone)
	if err != nil {
		return time.Time{}, err
	}
	next := cron.Next(now)
	if next.IsZero() {
		return time.Time{}, errors.New("schedule_next_invalid")
	}
	return next, nil
}

func (r Repository) ClaimDue(ctx context.Context, claim DueClaim) (ClaimedRun, error) {
	if r.DB == nil || claim.TaskID == "" || claim.ObservedVersion == 0 || claim.ObservedSlot.IsZero() {
		return ClaimedRun{}, errors.New("schedule_claim_invalid")
	}
	now := claim.Now.UTC()
	if now.IsZero() {
		now = nowUTC(r.Now)
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return ClaimedRun{}, errors.New("schedule_tx_failed")
	}
	defer tx.Rollback()
	v, err := r.lockDue(ctx, tx, claim.TaskID)
	if err != nil {
		return ClaimedRun{}, err
	}
	if !v.enabled || !v.appEnabled || v.version != claim.ObservedVersion || !v.next.Equal(claim.ObservedSlot) {
		return ClaimedRun{}, ErrClaimConflict
	}
	next, err := nextAfter(v, now)
	if err != nil {
		return ClaimedRun{}, err
	}
	runID, token := uuid.NewString(), uuid.NewString()
	_, err = tx.ExecContext(ctx, `INSERT INTO scheduled_task_runs (id,task_id,scheduled_for,task_version,kind,silent,payload_text,state,claim_token) VALUES (?,?,?,?,?,?,?,'claimed',?)`, runID, v.id, v.next, v.version, v.kind, v.silent, v.payload, token)
	if err != nil {
		return ClaimedRun{}, ErrClaimConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO awb_schedule_links (scheduled_run_id,task_id,task_version,claim_token,state) VALUES (?,?,?,?, 'claimed')`, runID, v.id, v.version, token)
	if err != nil {
		return ClaimedRun{}, errors.New("schedule_link_create_failed")
	}
	result, err := tx.ExecContext(ctx, `UPDATE scheduled_tasks SET next_run_at=?,last_run_at=?,updated_at=updated_at WHERE id=? AND version=? AND next_run_at=?`, next, v.next, v.id, v.version, v.next)
	if err != nil {
		return ClaimedRun{}, errors.New("schedule_next_update_failed")
	}
	n, _ := result.RowsAffected()
	if n != 1 {
		return ClaimedRun{}, ErrClaimConflict
	}
	if tx.Commit() != nil {
		return ClaimedRun{}, errors.New("schedule_commit_failed")
	}
	return ClaimedRun{ID: runID, TaskID: v.id, AppID: v.app, ChatGroupID: v.channel, OwnerOpenID: v.owner, ClaimToken: token, TaskVersion: v.version, Kind: TaskKind(v.kind), Silent: v.silent, ScheduledFor: v.next, Payload: v.payload, Binding: v.binding}, nil
}

func (r Repository) Skip(ctx context.Context, task DueTask, now time.Time, reason string) error {
	if reason != SkipMissed && reason != SkipAppDisabled {
		return errors.New("schedule_skip_invalid")
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("schedule_tx_failed")
	}
	defer tx.Rollback()
	v, err := r.lockDue(ctx, tx, task.ID)
	if err != nil {
		return err
	}
	if !v.enabled || v.version != task.Version || !v.next.Equal(task.NextRunAt) {
		return ErrClaimConflict
	}
	next, err := nextAfter(v, now.UTC())
	if err != nil {
		return err
	}
	id, token := uuid.NewString(), uuid.NewString()
	_, err = tx.ExecContext(ctx, `INSERT INTO scheduled_task_runs (id,task_id,scheduled_for,task_version,kind,silent,payload_text,state,claim_token,completed_at,error_code) VALUES (?,?,?,?,?,?,?,'skipped',?,CURRENT_TIMESTAMP(3),?)`, id, v.id, v.next, v.version, v.kind, v.silent, v.payload, token, reason)
	if err != nil {
		return ErrClaimConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO awb_schedule_links (scheduled_run_id,task_id,task_version,claim_token,state,error_code) VALUES (?,?,?,?,?,?)`, id, v.id, v.version, token, reason, reason)
	if err != nil {
		return errors.New("schedule_link_create_failed")
	}
	result, err := tx.ExecContext(ctx, `UPDATE scheduled_tasks SET next_run_at=?,last_run_at=?,updated_at=updated_at WHERE id=? AND version=? AND next_run_at=?`, next, v.next, v.id, v.version, v.next)
	if err != nil {
		return errors.New("schedule_next_update_failed")
	}
	n, _ := result.RowsAffected()
	if n != 1 {
		return ErrClaimConflict
	}
	if tx.Commit() != nil {
		return errors.New("schedule_commit_failed")
	}
	return nil
}

func (r Repository) Complete(ctx context.Context, scheduledRunID, claimToken, state, code string) error {
	legacy := state
	if state == "interrupted" {
		legacy = "failed"
	}
	if state == "needs_review" {
		legacy = "unknown"
	}
	if legacy != "succeeded" && legacy != "failed" && legacy != "cancelled" && legacy != "unknown" {
		return errors.New("schedule_terminal_invalid")
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("schedule_tx_failed")
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE scheduled_task_runs SET state=?,error_code=?,completed_at=CURRENT_TIMESTAMP(3) WHERE id=? AND claim_token=? AND state IN ('claimed','queued','running')`, legacy, code, scheduledRunID, claimToken)
	if err != nil {
		return errors.New("schedule_terminal_failed")
	}
	n, _ := result.RowsAffected()
	if n != 1 {
		return ErrClaimConflict
	}
	_, err = tx.ExecContext(ctx, `UPDATE awb_schedule_links SET state=?,error_code=? WHERE scheduled_run_id=? AND claim_token=? AND state IN ('claimed','queued','running')`, state, code, scheduledRunID, claimToken)
	if err != nil {
		return errors.New("schedule_link_terminal_failed")
	}
	if tx.Commit() != nil {
		return errors.New("schedule_commit_failed")
	}
	return nil
}

func (r Repository) Recover(ctx context.Context) error {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("schedule_tx_failed")
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `UPDATE scheduled_task_runs sr JOIN awb_schedule_links l ON l.scheduled_run_id=sr.id SET sr.state=CASE WHEN l.state='running' THEN 'unknown' ELSE 'failed' END,sr.error_code=CASE WHEN l.state='running' THEN 'restart_needs_review' ELSE 'restart_interrupted' END,sr.completed_at=CURRENT_TIMESTAMP(3) WHERE l.state IN ('claimed','queued','running')`)
	if err != nil {
		return errors.New("schedule_recovery_failed")
	}
	_, err = tx.ExecContext(ctx, `UPDATE awb_schedule_links SET state=CASE WHEN state='running' THEN 'needs_review' ELSE 'interrupted' END,error_code=CASE WHEN state='running' THEN 'restart_needs_review' ELSE 'restart_interrupted' END WHERE state IN ('claimed','queued','running')`)
	if err != nil {
		return errors.New("schedule_recovery_failed")
	}
	if tx.Commit() != nil {
		return errors.New("schedule_commit_failed")
	}
	return nil
}
