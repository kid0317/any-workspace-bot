package adoption

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/kid0317/any-workspace-bot/internal/adapters/codex"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/feishu"
	"strings"
	"time"
)

func (m Manifest) Allows(in domain.Input) bool {
	for _, c := range m.Cases {
		if in.AppID == c.AppID && in.ChatID == c.ChatID && in.SenderID == c.SenderID && in.Text == c.Input {
			return true
		}
	}
	return false
}
func (m Manifest) AllowsApp(id string) bool {
	for _, c := range m.Cases {
		if c.AppID == id {
			return true
		}
	}
	return false
}

func (t Tool) ResumeAll(ctx context.Context, m Manifest) error {
	a := codex.New(func(p domain.Profile) (string, error) { return config.ResolveEnvValue(t.TargetEnv, p.CredentialRef) })
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		a.Close(closeCtx)
	}()
	for _, c := range m.Channels {
		if !c.Valid {
			if c.NativeID != "" {
				return errors.New("frozen_native_validity_missing")
			}
			continue
		}
		s := domain.Session{ID: c.SessionID, AppID: c.AppID, ChannelID: c.ID, WorkspaceDir: c.Workspace, Engine: "codex", Profile: c.Profile, NativeID: c.NativeID, State: "active", StateStoreRef: c.StateDirectory}
		probe, cancel := context.WithTimeout(ctx, 30*time.Second)
		got, err := a.Resume(probe, s)
		cancel()
		if err != nil || got.NativeID != c.NativeID || got.StateStoreRef != c.StateDirectory {
			return errors.New("frozen_native_resume_failed_no_replacement_allowed")
		}
	}
	closeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if a.Close(closeCtx) != nil {
		return errors.New("migration_verification_process_cleanup_unconfirmed")
	}
	return nil
}

func (t Tool) Verify(ctx context.Context, m Manifest) (Manifest, error) {
	if m.Phase != "applied" {
		return m, errors.New("migration_applied_phase_required")
	}
	if err := t.stopped(ctx, m); err != nil {
		return m, err
	}
	if err := VerifyTables(ctx, t.Store.DB, m, true); err != nil {
		return m, err
	}
	if err := t.ResumeAll(ctx, m); err != nil {
		return m, err
	}
	if len(m.Cases) == 0 {
		return m, errors.New("real_feishu_continuation_evidence_required")
	}
	apps, err := t.Store.ListApps(ctx)
	if err != nil {
		return m, err
	}
	byID := map[string]domain.App{}
	for _, a := range apps {
		byID[a.ID] = a
	}
	for _, c := range m.Cases {
		if c.Expected == "" || c.NativeID == "" {
			return m, errors.New("verification_case_identity_required")
		}
		var run, session, final, native, delivery string
		err = t.Store.DB.QueryRowContext(ctx, `SELECT r.id,r.session_id,r.final_text,JSON_UNQUOTE(JSON_EXTRACT(r.native_execution_json,'$.NativeID')),r.delivery_state FROM awb_runs r JOIN awb_receipts x ON x.run_id=r.id JOIN messages m ON m.id=x.message_id JOIN chat_groups g ON g.id=m.chat_group_id WHERE r.migration_id=? AND r.app_id=? AND g.chat_id=? AND m.sender_open_id=? AND m.user_content=? AND r.state='succeeded' ORDER BY r.created_at DESC LIMIT 1`, m.MigrationID, c.AppID, c.ChatID, c.SenderID, c.Input).Scan(&run, &session, &final, &native, &delivery)
		if err != nil || native != c.NativeID || delivery != "sent" || !strings.Contains(final, c.Expected) {
			return m, errors.New("real_native_continuation_not_proven")
		}
		matched := false
		for _, old := range m.Channels {
			if old.Valid && old.AppID == c.AppID && old.NativeID == native && old.SessionID == session {
				matched = true
			}
		}
		if !matched {
			return m, errors.New("replacement_session_cannot_count_as_continuation")
		}
		rows, err := t.Store.DB.QueryContext(ctx, `SELECT DISTINCT feishu_message_id FROM awb_delivery_slots WHERE run_id=? AND state='sent' AND feishu_message_id<>''`, run)
		if err != nil {
			return m, err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return m, err
			}
			ids = append(ids, id)
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return m, err
		}
		rows.Close()
		readback := ""
		api := feishu.NewAPI(byID[c.AppID])
		for _, id := range ids {
			message, err := api.ReadMessage(ctx, id)
			if err != nil {
				return m, errors.New("migration_reply_readback_failed")
			}
			readback += message.Content
		}
		if !strings.Contains(readback, c.Expected) {
			return m, errors.New("migration_reply_readback_mismatch")
		}
	}
	if err = t.checkMappingsAndDedup(ctx, m); err != nil {
		return m, err
	}
	generation := uuid.NewString()
	result, err := t.Store.DB.ExecContext(ctx, `UPDATE awb_adoptions SET phase='verified',verified_generation=? WHERE migration_id=? AND phase='applied' AND baseline_digest=? AND config_digest=?`, generation, m.MigrationID, m.BaselineDigest, m.ConfigDigest)
	if err != nil {
		return m, err
	}
	n, _ := result.RowsAffected()
	if n != 1 {
		return m, errors.New("migration_verify_generation_conflict")
	}
	m.Phase = "verified"
	m.VerificationGeneration = generation
	return m, Save(t.ManifestPath, m)
}

func (t Tool) checkMappingsAndDedup(ctx context.Context, m Manifest) error {
	for _, c := range m.Channels {
		if c.Valid {
			var active, native, state string
			var raw []byte
			if err := t.Store.DB.QueryRowContext(ctx, `SELECT g.active_session_id,s.native_id,s.state_store_ref,s.profile_json FROM chat_groups g JOIN awb_sessions s ON s.id=g.active_session_id WHERE g.id=? AND g.app_id=?`, c.ID, c.AppID).Scan(&active, &native, &state, &raw); err != nil {
				return err
			}
			var profile domain.Profile
			if active != c.SessionID || native != c.NativeID || state != c.StateDirectory || json.Unmarshal(raw, &profile) != nil || profile != c.Profile {
				return errors.New("frozen_native_mapping_changed")
			}
		}
		var old domain.Input
		err := t.Store.DB.QueryRowContext(ctx, `SELECT feishu_user_message_id,COALESCE(sender_open_id,'') FROM messages WHERE chat_group_id=? AND id NOT IN (SELECT message_id FROM awb_receipts WHERE migration_id=?) ORDER BY created_at,id LIMIT 1`, c.ID, m.MigrationID).Scan(&old.MessageID, &old.SenderID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return errors.New("legacy_event_dedup_read_failed")
		}
		old.AppID, old.ChatID, old.ChatType = c.AppID, c.ChatID, c.ChatType
		_, duplicate, err := t.Store.Ingest(ctx, old)
		if err != nil || !duplicate {
			return errors.New("legacy_event_dedup_failed")
		}
	}
	return nil
}
