package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

const inputSelect = `SELECT m.id, m.trace_id, r.app_id, c.id, c.chat_type, c.chat_id, m.feishu_event_id, r.feishu_message_id, COALESCE(m.sender_open_id,''), m.user_content, r.kind, r.command_kind, r.feishu_created_at, r.received_at, m.ingest_seq FROM awb_receipts r JOIN messages m ON m.id = r.message_id JOIN chat_groups c ON c.id = m.chat_group_id WHERE r.app_id = ? AND r.feishu_message_id = ?`

func (s *Store) ChannelRoute(ctx context.Context, channelID string) (chatType, chatID string, err error) {
	if err = s.DB.QueryRowContext(ctx, `SELECT chat_type,chat_id FROM chat_groups WHERE id=?`, channelID).Scan(&chatType, &chatID); err != nil {
		return "", "", errors.New("chat_channel_read_failed")
	}
	if (chatType != "p2p" && chatType != "group") || chatID == "" {
		return "", "", errors.New("chat_channel_invalid")
	}
	return chatType, chatID, nil
}

func chatID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("random identity unavailable")
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func (s *Store) input(ctx context.Context, app, message string) (domain.Input, error) {
	var in domain.Input
	var created, received sql.NullTime
	err := s.DB.QueryRowContext(ctx, inputSelect, app, message).Scan(&in.ID, &in.TraceID, &in.AppID, &in.ChannelID, &in.ChatType, &in.ChatID, &in.EventID, &in.MessageID, &in.SenderID, &in.Text, &in.Kind, &in.Command, &created, &received, &in.Seq)
	in.CreatedAt, in.ReceivedAt = created.Time, received.Time
	if err == nil {
		err = s.loadInputParts(ctx, &in)
	}
	return in, err
}

// Ingest commits the receipt and message before the caller can publish work.
func (s *Store) Ingest(ctx context.Context, in domain.Input) (domain.Input, bool, error) {
	old, err := s.input(ctx, in.AppID, in.MessageID)
	if err == nil {
		return old, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return in, false, errors.New("chat_receipt_read_failed")
	}
	if in.AppID == "" || in.MessageID == "" || in.ChatID == "" || (in.ChatType != "p2p" && in.ChatType != "group") {
		return in, false, errors.New("chat_input_identity_invalid")
	}
	if in.ID == "" {
		in.ID = chatID()
	}
	if in.TraceID == "" {
		in.TraceID = strings.ReplaceAll(chatID(), "-", "")
	}
	if in.EventID == "" {
		in.EventID = in.MessageID
	}
	if in.Kind == "" {
		in.Kind = "text"
	}
	if in.ReceivedAt.IsZero() {
		in.ReceivedAt = time.Now().UTC()
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = in.ReceivedAt
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return in, false, errors.New("chat_ingest_begin_failed")
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO chat_groups (id,app_id,chat_type,chat_id,last_message_at) VALUES (?,?,?,?,?) ON DUPLICATE KEY UPDATE last_message_at=VALUES(last_message_at)`, chatID(), in.AppID, in.ChatType, in.ChatID, in.ReceivedAt)
	if err == nil {
		err = tx.QueryRowContext(ctx, `SELECT id FROM chat_groups WHERE app_id=? AND chat_type=? AND chat_id=?`, in.AppID, in.ChatType, in.ChatID).Scan(&in.ChannelID)
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO awb_receipts (app_id,feishu_message_id,message_id,received_at,feishu_created_at,kind,command_kind) VALUES (?,?,?,?,?,?,?)`, in.AppID, in.MessageID, in.ID, in.ReceivedAt, in.CreatedAt, in.Kind, in.Command)
	}
	if err == nil && s.MigrationID != "" {
		_, err = tx.ExecContext(ctx, `UPDATE awb_receipts SET migration_id=? WHERE message_id=?`, s.MigrationID, in.ID)
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO messages (id,trace_id,chat_group_id,feishu_event_id,feishu_user_message_id,sender_open_id,user_content,status,created_at) VALUES (?,?,?,?,?,?,?,'received',?)`, in.ID, in.TraceID, in.ChannelID, in.EventID, in.MessageID, in.SenderID, in.Text, in.ReceivedAt)
	}
	if err == nil {
		err = tx.QueryRowContext(ctx, `SELECT ingest_seq FROM messages WHERE id=?`, in.ID).Scan(&in.Seq)
	}
	if err == nil {
		err = s.stageAttachments(ctx, tx, &in)
	}
	if err == nil && in.Passive {
		_, err = tx.ExecContext(ctx, `UPDATE awb_receipts SET state='not_triggered',decision='not_triggered',reason='mention_required' WHERE message_id=?`, in.ID)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE messages SET status='not_triggered' WHERE id=?`, in.ID)
		}
	}
	if err != nil {
		_ = tx.Rollback()
		var duplicate *mysql.MySQLError
		if errors.As(err, &duplicate) && duplicate.Number == 1062 {
			old, e := s.input(ctx, in.AppID, in.MessageID)
			if e == nil {
				return old, true, nil
			}
		}
		return in, false, errors.New("chat_ingest_failed")
	}
	if tx.Commit() != nil {
		return in, false, errors.New("chat_ingest_commit_failed")
	}
	return in, false, nil
}

func (s *Store) SetInputState(ctx context.Context, ids []string, state, reason string) error {
	if len(state) > 16 || state == "" {
		return errors.New("chat_input_state_invalid")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("chat_input_begin_failed")
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err = tx.ExecContext(ctx, `UPDATE awb_receipts SET state=?,decision=?,reason=? WHERE message_id=?`, state, state, reason, id); err != nil {
			return errors.New("chat_input_update_failed")
		}
		if _, err = tx.ExecContext(ctx, `UPDATE messages SET status=?,error_code=? WHERE id=?`, state, reason, id); err != nil {
			return errors.New("chat_message_update_failed")
		}
	}
	if tx.Commit() != nil {
		return errors.New("chat_input_commit_failed")
	}
	return nil
}

func (s *Store) FinishCommand(ctx context.Context, id string, r domain.CommandResult) error {
	state := "succeeded"
	if r.EffectState != "succeeded" {
		state = "failed"
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("chat_command_begin_failed")
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE awb_receipts SET state=IF(?='',state,?),effect_state=IF(?='',effect_state,?),reply_state=?,reply_message_id=?,reason=IF(?='',reason,?) WHERE message_id=?`, r.EffectState, state, r.EffectState, r.EffectState, r.ReplyState, r.ReplyMessageID, r.ErrorCode, r.ErrorCode, id); err != nil {
		return errors.New("chat_command_update_failed")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE messages SET status=IF(?='',status,?),error_code=IF(?='',error_code,?),feishu_bot_message_id=?,completed_at=CURRENT_TIMESTAMP(3) WHERE id=?`, r.EffectState, state, r.ErrorCode, r.ErrorCode, r.ReplyMessageID, id); err != nil {
		return errors.New("chat_command_message_failed")
	}
	if tx.Commit() != nil {
		return errors.New("chat_command_commit_failed")
	}
	return nil
}

func (s *Store) ActiveSession(ctx context.Context, channel string) (*domain.Session, error) {
	var v domain.Session
	var profile []byte
	err := s.DB.QueryRowContext(ctx, `SELECT s.id,s.app_id,s.channel_id,s.workspace_dir,s.engine,s.native_id,s.state,s.profile_json,s.state_store_ref FROM chat_groups c JOIN awb_sessions s ON s.id=c.active_session_id WHERE c.id=?`, channel).Scan(&v.ID, &v.AppID, &v.ChannelID, &v.WorkspaceDir, &v.Engine, &v.NativeID, &v.State, &profile, &v.StateStoreRef)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || json.Unmarshal(profile, &v.Profile) != nil {
		return nil, errors.New("chat_session_read_failed")
	}
	return &v, nil
}

func (s *Store) CreateSession(ctx context.Context, v domain.Session) error {
	profile, err := json.Marshal(v.Profile)
	if err != nil {
		return errors.New("chat_session_profile_invalid")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("chat_session_begin_failed")
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO awb_sessions (id,app_id,channel_id,workspace_dir,engine,native_id,state,profile_json,state_store_ref) VALUES (?,?,?,?,?,?,?,?,?)`, v.ID, v.AppID, v.ChannelID, v.WorkspaceDir, v.Engine, v.NativeID, v.State, profile, v.StateStoreRef); err != nil {
		return errors.New("chat_session_create_failed")
	}
	result, err := tx.ExecContext(ctx, `UPDATE chat_groups SET active_session_id=? WHERE id=? AND app_id=? AND active_session_id IS NULL`, v.ID, v.ChannelID, v.AppID)
	if err != nil {
		return errors.New("chat_session_bind_failed")
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("chat_session_binding_conflict")
	}
	if tx.Commit() != nil {
		return errors.New("chat_session_commit_failed")
	}
	return nil
}

func (s *Store) CreateDetachedSession(ctx context.Context, v domain.Session) error {
	profile, err := json.Marshal(v.Profile)
	if err != nil {
		return errors.New("chat_session_profile_invalid")
	}
	if _, err = s.DB.ExecContext(ctx, `INSERT INTO awb_sessions (id,app_id,channel_id,workspace_dir,engine,native_id,state,profile_json,state_store_ref) VALUES (?,?,?,?,?,?,?,?,?)`, v.ID, v.AppID, v.ChannelID, v.WorkspaceDir, v.Engine, v.NativeID, v.State, profile, v.StateStoreRef); err != nil {
		return errors.New("chat_session_create_failed")
	}
	return nil
}

func (s *Store) ArchiveDetachedSession(ctx context.Context, id string) error {
	result, err := s.DB.ExecContext(ctx, `UPDATE awb_sessions SET state='archived' WHERE id=? AND state='active'`, id)
	if err != nil {
		return errors.New("chat_archive_session_failed")
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return errors.New("chat_archive_binding_conflict")
	}
	return nil
}

func (s *Store) ArchiveSession(ctx context.Context, channel, session string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("chat_archive_begin_failed")
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE chat_groups SET active_session_id=NULL WHERE id=? AND active_session_id=?`, channel, session)
	if err != nil {
		return errors.New("chat_archive_binding_failed")
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("chat_archive_binding_conflict")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE awb_sessions SET state='archived' WHERE id=? AND channel_id=?`, session, channel); err != nil {
		return errors.New("chat_archive_session_failed")
	}
	if tx.Commit() != nil {
		return errors.New("chat_archive_commit_failed")
	}
	return nil
}

func (s *Store) PreviousTurn(ctx context.Context, session string) (*domain.Turn, error) {
	var idsJSON []byte
	var v domain.Turn
	err := s.DB.QueryRowContext(ctx, `SELECT input_message_ids, final_text FROM awb_runs WHERE session_id = ? AND state = 'succeeded' ORDER BY completed_at DESC,id DESC LIMIT 1`, session).Scan(&idsJSON, &v.Assistant)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("chat_history_read_failed")
	}
	var ids []string
	if json.Unmarshal(idsJSON, &ids) != nil {
		return nil, errors.New("chat_history_ids_invalid")
	}
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		var text string
		if s.DB.QueryRowContext(ctx, `SELECT user_content FROM messages WHERE id = ?`, id).Scan(&text) != nil {
			return nil, errors.New("chat_history_message_failed")
		}
		parts = append(parts, text)
	}
	v.User = strings.Join(parts, "\n")
	return &v, nil
}

func (s *Store) CreateRun(ctx context.Context, v domain.Run) error {
	profile, err := json.Marshal(v.Profile)
	if err != nil {
		return errors.New("chat_run_profile_invalid")
	}
	ids, err := json.Marshal(v.MessageIDs)
	if err != nil || len(v.MessageIDs) == 0 {
		return errors.New("chat_run_messages_invalid")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("chat_run_begin_failed")
	}
	defer tx.Rollback()
	var history any
	if v.GroupHistory != nil {
		history, err = json.Marshal(v.GroupHistory)
		if err != nil {
			return errors.New("group_history_invalid")
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO awb_runs (id,session_id,channel_id,app_id,state,profile_json,input_message_ids,final_text,group_history_json) VALUES (?,?,?,?,'queued',?,?,'',?)`, v.ID, v.SessionID, v.ChannelID, v.AppID, profile, ids, history); err != nil {
		return errors.New("chat_run_create_failed")
	}
	if s.MigrationID != "" {
		if _, err = tx.ExecContext(ctx, `UPDATE awb_runs SET migration_id=? WHERE id=?`, s.MigrationID, v.ID); err != nil {
			return errors.New("migration_run_tag_failed")
		}
	}
	for _, id := range v.MessageIDs {
		result, e := tx.ExecContext(ctx, `UPDATE awb_receipts SET run_id=? WHERE message_id=? AND app_id=? AND state='queued' AND run_id IS NULL`, v.ID, id, v.AppID)
		if e != nil {
			return errors.New("chat_run_receipt_failed")
		}
		n, e := result.RowsAffected()
		if e != nil || n != 1 {
			return errors.New("chat_run_receipt_conflict")
		}
	}
	if tx.Commit() != nil {
		return errors.New("chat_run_commit_failed")
	}
	return nil
}

func (s *Store) CreateScheduledRun(ctx context.Context, v domain.Run, scheduledRunID, claimToken string) error {
	if scheduledRunID == "" || claimToken == "" || len(v.MessageIDs) != 0 {
		return errors.New("chat_scheduled_run_invalid")
	}
	profile, err := json.Marshal(v.Profile)
	if err != nil {
		return errors.New("chat_run_profile_invalid")
	}
	ids := []byte(`[]`)
	var session any
	if v.SessionID != "" {
		session = v.SessionID
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("chat_run_begin_failed")
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO awb_runs (id,session_id,channel_id,app_id,state,profile_json,input_message_ids,final_text) VALUES (?,?,?,?,'queued',?,?,'')`, v.ID, session, v.ChannelID, v.AppID, profile, ids); err != nil {
		return errors.New("chat_run_create_failed")
	}
	result, err := tx.ExecContext(ctx, `UPDATE scheduled_task_runs sr JOIN awb_schedule_links l ON l.scheduled_run_id=sr.id SET l.product_run_id=? WHERE sr.id=? AND sr.claim_token=? AND sr.state='queued' AND l.state='queued' AND l.product_run_id IS NULL`, v.ID, scheduledRunID, claimToken)
	if err != nil {
		return errors.New("chat_scheduled_run_bind_failed")
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return errors.New("chat_scheduled_run_conflict")
	}
	if tx.Commit() != nil {
		return errors.New("chat_run_commit_failed")
	}
	return nil
}

func (s *Store) QueueScheduledClaim(ctx context.Context, scheduledRunID, claimToken string) error {
	if scheduledRunID == "" || claimToken == "" {
		return errors.New("chat_scheduled_queue_invalid")
	}
	result, err := s.DB.ExecContext(ctx, `UPDATE scheduled_task_runs sr JOIN awb_schedule_links l ON l.scheduled_run_id=sr.id SET sr.state='queued',l.state='queued' WHERE sr.id=? AND sr.claim_token=? AND sr.state='claimed' AND l.state='claimed' AND l.product_run_id IS NULL`, scheduledRunID, claimToken)
	if err != nil {
		return errors.New("chat_scheduled_queue_failed")
	}
	changed, err := result.RowsAffected()
	// The guarded multi-table update advances exactly one schedule row and one
	// link row. MySQL reports one affected row per changed table.
	if err != nil || changed != 2 {
		return errors.New("chat_scheduled_queue_conflict")
	}
	return nil
}

func (s *Store) FinishScheduledClaim(ctx context.Context, scheduledRunID, claimToken, state, code string) error {
	legacy := state
	if state == "interrupted" {
		legacy = "failed"
	}
	if state == "needs_review" {
		legacy = "unknown"
	}
	if legacy != "failed" && legacy != "cancelled" && legacy != "unknown" {
		return errors.New("chat_scheduled_terminal_invalid")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("chat_scheduled_finish_begin_failed")
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE scheduled_task_runs SET state=?,error_code=?,completed_at=CURRENT_TIMESTAMP(3) WHERE id=? AND claim_token=? AND state IN ('claimed','queued','running')`, legacy, code, scheduledRunID, claimToken)
	if err != nil {
		return errors.New("chat_scheduled_finish_failed")
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return errors.New("chat_scheduled_finish_conflict")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE awb_schedule_links SET state=?,error_code=? WHERE scheduled_run_id=? AND claim_token=? AND state IN ('claimed','queued','running')`, state, code, scheduledRunID, claimToken); err != nil {
		return errors.New("chat_scheduled_link_finish_failed")
	}
	if tx.Commit() != nil {
		return errors.New("chat_scheduled_finish_commit_failed")
	}
	return nil
}

func (s *Store) StartRun(ctx context.Context, id string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("chat_run_start_begin_failed")
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE awb_runs SET state='running',started_at=CURRENT_TIMESTAMP(3) WHERE id=? AND state IN ('queued','starting')`, id)
	if err != nil {
		return errors.New("chat_run_start_failed")
	}
	n, err := result.RowsAffected()
	if err != nil {
		return errors.New("chat_run_start_failed")
	}
	if n == 0 {
		return nil
	}
	var raw []byte
	var app, channel string
	if err = tx.QueryRowContext(ctx, `SELECT app_id,channel_id,group_history_json FROM awb_runs WHERE id=?`, id).Scan(&app, &channel, &raw); err != nil {
		return errors.New("group_history_read_failed")
	}
	if len(raw) > 0 {
		var h domain.GroupHistory
		if json.Unmarshal(raw, &h) != nil || h.Through <= h.After {
			return errors.New("group_history_invalid")
		}
		r, e := tx.ExecContext(ctx, `UPDATE chat_groups SET history_started_seq=? WHERE id=? AND app_id=? AND history_started_seq=?`, h.Through, channel, app, h.After)
		if e != nil {
			return errors.New("group_history_advance_failed")
		}
		n, e = r.RowsAffected()
		if e != nil || n != 1 {
			return errors.New("group_history_conflict")
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE awb_receipts SET state='running' WHERE run_id=?`, id); err != nil {
		return errors.New("chat_run_start_receipts_failed")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE messages m JOIN awb_receipts r ON r.message_id=m.id SET m.status='running' WHERE r.run_id=?`, id); err != nil {
		return errors.New("chat_run_start_messages_failed")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE scheduled_task_runs sr JOIN awb_schedule_links l ON l.scheduled_run_id=sr.id SET sr.state='running',sr.started_at=CURRENT_TIMESTAMP(3),l.state='running' WHERE l.product_run_id=? AND sr.state='queued' AND l.state='queued'`, id); err != nil {
		return errors.New("chat_scheduled_run_start_failed")
	}
	if tx.Commit() != nil {
		return errors.New("chat_run_start_commit_failed")
	}
	return nil
}

func (s *Store) FinishRun(ctx context.Context, id, state, final, code string) error {
	return s.finishRun(ctx, id, state, final, code, nil, nil, nil)
}

func (s *Store) FinishScriptRun(ctx context.Context, id, state, final, code string, result domain.ScriptResult) error {
	return s.finishRun(ctx, id, state, final, code, nil, nil, &result)
}

func (s *Store) finishRun(ctx context.Context, id, state, final, code string, usage *domain.Usage, execution *domain.NativeExecution, script *domain.ScriptResult) error {
	if state != "succeeded" && state != "failed" && state != "cancelled" && state != "interrupted" && state != "needs_review" {
		return errors.New("chat_run_terminal_invalid")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("chat_run_finish_begin_failed")
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE awb_runs SET state=?,final_text=?,error_code=?,completed_at=CURRENT_TIMESTAMP(3) WHERE id=? AND state IN ('queued','starting','running')`, state, final, code, id)
	if err != nil {
		return errors.New("chat_run_finish_failed")
	}
	n, err := result.RowsAffected()
	if err != nil {
		return errors.New("chat_run_finish_failed")
	}
	if n == 0 {
		return nil
	}
	if usage != nil || execution != nil {
		u, _ := json.Marshal(usage)
		x, _ := json.Marshal(execution)
		if _, err = tx.ExecContext(ctx, `UPDATE awb_runs SET usage_json=?,native_execution_json=? WHERE id=?`, u, x, id); err != nil {
			return errors.New("native_result_persist_failed")
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE awb_receipts SET state=?,reason=? WHERE run_id=?`, state, code, id); err != nil {
		return errors.New("chat_run_finish_receipts_failed")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE messages m JOIN awb_receipts r ON r.message_id=m.id SET m.status=?,m.assistant_content=?,m.error_code=?,m.completed_at=CURRENT_TIMESTAMP(3) WHERE r.run_id=?`, state, final, code, id); err != nil {
		return errors.New("chat_run_finish_messages_failed")
	}
	legacyScheduleState := state
	if state == "needs_review" {
		legacyScheduleState = "unknown"
	}
	if state == "interrupted" {
		legacyScheduleState = "failed"
	}
	scheduleQuery := `UPDATE scheduled_task_runs sr JOIN awb_schedule_links l ON l.scheduled_run_id=sr.id SET sr.state=?,sr.error_code=?,sr.completed_at=CURRENT_TIMESTAMP(3),l.state=?,l.error_code=? WHERE l.product_run_id=? AND sr.state IN ('queued','running') AND l.state IN ('queued','running')`
	args := []any{legacyScheduleState, code, state, code, id}
	if script != nil {
		scheduleQuery = `UPDATE scheduled_task_runs sr JOIN awb_schedule_links l ON l.scheduled_run_id=sr.id SET sr.state=?,sr.error_code=?,sr.completed_at=CURRENT_TIMESTAMP(3),sr.exit_code=?,sr.output_bytes=?,sr.output_truncated=?,l.state=?,l.error_code=? WHERE l.product_run_id=? AND sr.state IN ('queued','running') AND l.state IN ('queued','running')`
		args = []any{legacyScheduleState, code, script.ExitCode, script.OutputBytes, script.Truncated, state, code, id}
	}
	if _, err = tx.ExecContext(ctx, scheduleQuery, args...); err != nil {
		return errors.New("chat_scheduled_run_finish_failed")
	}
	if tx.Commit() != nil {
		return errors.New("chat_run_finish_commit_failed")
	}
	return nil
}

func (s *Store) SetRunDelivery(ctx context.Context, id, state string) error {
	if _, err := s.DB.ExecContext(ctx, `UPDATE awb_runs SET delivery_state=? WHERE id=?`, state, id); err != nil {
		return errors.New("chat_delivery_summary_failed")
	}
	return nil
}

func (s *Store) PutDelivery(ctx context.Context, v domain.Delivery) error {
	// Keep confirmed creates/segments immutable. A work patch records only its
	// error while retaining the already-confirmed entity/message identity.
	_, err := s.DB.ExecContext(ctx, `INSERT INTO awb_delivery_slots (run_id,kind,segment,state,feishu_message_id,error_code) VALUES (?,?,?,?,?,?) ON DUPLICATE KEY UPDATE state=IF(state IN ('sent','unknown'),state,VALUES(state)),feishu_message_id=IF(feishu_message_id='',VALUES(feishu_message_id),feishu_message_id),error_code=VALUES(error_code)`, v.RunID, v.Kind, v.Segment, v.State, v.MessageID, v.ErrorCode)
	if err != nil {
		return errors.New("chat_delivery_update_failed")
	}
	return nil
}

func (s *Store) ClaimDelivery(ctx context.Context, run, kind string, segment int) (bool, error) {
	r, err := s.DB.ExecContext(ctx, `UPDATE awb_delivery_slots SET state = 'in_flight' WHERE run_id = ? AND kind = ? AND segment = ? AND state = 'pending'`, run, kind, segment)
	if err != nil {
		return false, errors.New("chat_delivery_claim_failed")
	}
	n, err := r.RowsAffected()
	if err != nil {
		return false, errors.New("chat_delivery_claim_failed")
	}
	return n == 1, nil
}

func (s *Store) RecentRun(ctx context.Context, channel string) (*domain.Run, error) {
	var v domain.Run
	var profile, ids, usage, execution []byte
	var started, completed sql.NullTime
	var session sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT id,session_id,channel_id,app_id,state,error_code,profile_json,input_message_ids,final_text,delivery_state,started_at,completed_at,usage_json,native_execution_json FROM awb_runs WHERE channel_id=? ORDER BY created_at DESC,id DESC LIMIT 1`, channel).Scan(&v.ID, &session, &v.ChannelID, &v.AppID, &v.State, &v.ErrorCode, &profile, &ids, &v.FinalText, &v.DeliveryState, &started, &completed, &usage, &execution)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || json.Unmarshal(profile, &v.Profile) != nil || json.Unmarshal(ids, &v.MessageIDs) != nil {
		return nil, errors.New("chat_run_read_failed")
	}
	v.SessionID = session.String
	v.StartedAt, v.CompletedAt = started.Time, completed.Time
	if len(usage) > 0 && json.Unmarshal(usage, &v.Usage) != nil {
		return nil, errors.New("run_usage_read_failed")
	}
	if len(execution) > 0 && json.Unmarshal(execution, &v.Execution) != nil {
		return nil, errors.New("run_execution_read_failed")
	}
	return &v, nil
}

func (s *Store) RecoverInterrupted(ctx context.Context) error {
	if err := s.checkScope(ctx); err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("chat_recovery_begin_failed")
	}
	defer tx.Rollback()
	queries := []string{
		`UPDATE chat_groups c JOIN awb_runs r ON r.channel_id=c.id JOIN awb_schedule_links l ON l.product_run_id=r.id SET c.control_state='needs_review',c.control_run_id=r.id WHERE r.state IN ('starting','running') AND l.state='running'`,
		`UPDATE awb_runs r JOIN awb_schedule_links l ON l.product_run_id=r.id SET r.state='needs_review',r.error_code='service_restarted',r.completed_at=CURRENT_TIMESTAMP(3) WHERE r.state IN ('starting','running') AND l.state='running'`,
		`UPDATE awb_runs r JOIN awb_schedule_links l ON l.product_run_id=r.id SET r.state='interrupted',r.error_code='service_restarted',r.completed_at=CURRENT_TIMESTAMP(3) WHERE r.state='queued' AND l.state IN ('claimed','queued')`,
		`UPDATE awb_sessions s JOIN awb_runs r ON r.session_id=s.id JOIN awb_schedule_links l ON l.product_run_id=r.id SET s.state='archived' WHERE s.state='active' AND r.state IN ('needs_review','interrupted')`,
		`UPDATE chat_groups c JOIN awb_runs r ON r.channel_id=c.id JOIN awb_sessions s ON s.id=r.session_id SET c.control_state='needs_review',c.control_run_id=r.id WHERE r.state IN ('starting','running') AND s.engine<>'mock'`,
		`UPDATE awb_runs r JOIN awb_sessions s ON s.id=r.session_id SET r.state='needs_review',r.error_code='service_restarted',r.completed_at=CURRENT_TIMESTAMP(3) WHERE r.state IN ('starting','running') AND s.engine<>'mock'`,
		`UPDATE awb_receipts q JOIN awb_runs r ON r.id=q.run_id SET q.state='needs_review',q.reason='service_restarted' WHERE r.state='needs_review' AND q.state IN ('received','queued','starting','running')`,
		`UPDATE messages m JOIN awb_receipts r ON r.message_id=m.id SET m.status='needs_review',m.error_code='service_restarted',m.completed_at=CURRENT_TIMESTAMP(3) WHERE r.state='needs_review' AND m.status IN ('received','queued','starting','running')`,
		`UPDATE awb_runs r LEFT JOIN awb_schedule_links l ON l.product_run_id=r.id SET r.state='interrupted',r.error_code='service_restarted',r.completed_at=CURRENT_TIMESTAMP(3) WHERE r.state IN ('queued','running') AND l.product_run_id IS NULL`,
		`UPDATE awb_receipts SET state='interrupted',reason='service_restarted' WHERE state IN ('received','queued','running')`,
		`UPDATE messages m JOIN awb_receipts r ON r.message_id=m.id SET m.status='interrupted',m.error_code='service_restarted',m.completed_at=CURRENT_TIMESTAMP(3) WHERE r.state='interrupted' AND m.status IN ('received','queued','running')`,
		`UPDATE awb_runs r JOIN awb_delivery_slots d ON d.run_id=r.id SET r.delivery_state='unknown' WHERE d.state='in_flight'`,
		`UPDATE awb_delivery_slots SET state='unknown',error_code='service_restarted' WHERE state='in_flight'`,
		`UPDATE awb_runs SET delivery_state='interrupted' WHERE delivery_state='pending'`,
		`UPDATE awb_delivery_slots SET state='cancelled',error_code='service_restarted' WHERE state='pending'`,
	}
	for _, q := range queries {
		if _, err = tx.ExecContext(ctx, q); err != nil {
			return errors.New("chat_recovery_update_failed")
		}
	}
	if tx.Commit() != nil {
		return errors.New("chat_recovery_commit_failed")
	}
	return nil
}
