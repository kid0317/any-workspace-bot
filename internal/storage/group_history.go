package storage

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

// FreezeGroupHistory is called by the channel owner at the trigger's FIFO
// position. Ingest's channel lock orders allocation/commit of ingest_seq.
func (s *Store) FreezeGroupHistory(ctx context.Context, trigger domain.Input) (*domain.GroupHistory, error) {
	h := &domain.GroupHistory{Through: trigger.Seq, MessageIDs: []string{}}
	if err := s.DB.QueryRowContext(ctx, `SELECT history_started_seq FROM chat_groups WHERE id=? AND app_id=? AND chat_type='group'`, trigger.ChannelID, trigger.AppID).Scan(&h.After); err != nil {
		return nil, errors.New("group_history_cursor_unavailable")
	}
	if h.Through <= h.After {
		return nil, errors.New("group_history_boundary_invalid")
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages m JOIN awb_receipts r ON r.message_id=m.id WHERE m.chat_group_id=? AND r.app_id=? AND m.ingest_seq>? AND m.ingest_seq<?`, trigger.ChannelID, trigger.AppID, h.After, h.Through).Scan(&h.Total); err != nil {
		return nil, errors.New("group_history_read_failed")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT r.feishu_message_id FROM messages m JOIN awb_receipts r ON r.message_id=m.id WHERE m.chat_group_id=? AND r.app_id=? AND m.ingest_seq>? AND m.ingest_seq<? ORDER BY m.ingest_seq DESC LIMIT 20`, trigger.ChannelID, trigger.AppID, h.After, h.Through)
	if err != nil {
		return nil, errors.New("group_history_read_failed")
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) != nil {
			rows.Close()
			return nil, errors.New("group_history_read_failed")
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, errors.New("group_history_read_failed")
	}
	for i := len(ids) - 1; i >= 0; i-- {
		in, e := s.input(ctx, trigger.AppID, ids[i])
		if e != nil {
			return nil, e
		}
		// Runtime credentials are removed at the same historical-data boundary used
		// by S07, without dropping business text, Parts or numeric values.
		if s.HistorySecrets != nil {
			raw, _ := json.Marshal(in)
			if json.Unmarshal(enginegateway.SafeHistoryJSON(raw, s.HistorySecrets()...), &in) != nil {
				return nil, errors.New("group_history_invalid")
			}
		}
		h.Inputs = append(h.Inputs, in)
		h.MessageIDs = append(h.MessageIDs, in.ID)
	}
	h.OmittedMessages = h.Total - len(h.Inputs)
	return h, nil
}

// SetGroupMode is a stopped-service administrator operation. It deliberately
// resets only when enabling mention_only, never on an idempotent reapply.
func (s *Store) SetGroupMode(ctx context.Context, app, mode string) error {
	if app == "" || (mode != "all" && mode != "mention_only") {
		return errors.New("invalid_group_mode")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("group_mode_write_failed")
	}
	defer tx.Rollback()
	var old string
	if err = tx.QueryRowContext(ctx, `SELECT group_message_trigger_mode FROM apps WHERE id=? FOR UPDATE`, app).Scan(&old); err != nil {
		return errors.New("group_mode_app_not_found")
	}
	if old != mode {
		if _, err = tx.ExecContext(ctx, `UPDATE apps SET group_message_trigger_mode=? WHERE id=?`, mode, app); err != nil {
			return errors.New("group_mode_write_failed")
		}
		if mode == "mention_only" {
			if _, err = tx.ExecContext(ctx, `UPDATE chat_groups c SET history_started_seq=COALESCE((SELECT MAX(m.ingest_seq) FROM messages m WHERE m.chat_group_id=c.id),0) WHERE c.app_id=? AND c.chat_type='group'`, app); err != nil {
				return errors.New("group_mode_write_failed")
			}
		}
	}
	if tx.Commit() != nil {
		return errors.New("group_mode_commit_failed")
	}
	return nil
}
