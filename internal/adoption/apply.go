package adoption

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os/user"
)

func (t Tool) Apply(ctx context.Context, m Manifest) (Manifest, error) {
	if m.Phase != "backed_up" && m.Phase != "applied" {
		return m, errors.New("migration_validated_backup_required")
	}
	if err := t.stopped(ctx, m); err != nil {
		return m, err
	}
	if err := verifyBackup(m); err != nil {
		return m, err
	}
	digest, err := config.FileDigest(m.TargetConfig)
	if err != nil || digest != m.ConfigDigest {
		return m, errors.New("migration_target_config_changed")
	}
	if err = VerifyTables(ctx, t.Store.DB, m, false); err != nil {
		return m, err
	}
	var activeColumn int
	if err = t.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='chat_groups' AND column_name='active_session_id'`).Scan(&activeColumn); err != nil {
		return m, err
	}
	if activeColumn == 0 {
		if _, err = t.Store.DB.ExecContext(ctx, `ALTER TABLE chat_groups ADD COLUMN active_session_id CHAR(36) NULL`); err != nil {
			return m, errors.New("migration_binding_column_failed")
		}
	}
	if err = t.Store.Migrate(ctx); err != nil {
		return m, err
	}
	apps, err := t.Store.ListApps(ctx)
	if err != nil {
		return m, err
	}
	tx, err := t.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return m, err
	}
	defer tx.Rollback()
	if err = legacySequence(ctx, tx); err != nil {
		return m, err
	}
	byApp := map[string]domain.App{}
	for _, app := range apps {
		byApp[app.ID] = app
		alias := t.Config.AppProfiles[app.Name]
		if alias == "" {
			return m, errors.New("migration_app_unmapped")
		}
		if _, err = tx.ExecContext(ctx, `INSERT IGNORE INTO awb_app_config (app_id,profile_alias) VALUES (?,?)`, app.ID, alias); err != nil {
			return m, err
		}
		var existing string
		if err = tx.QueryRowContext(ctx, `SELECT profile_alias FROM awb_app_config WHERE app_id=?`, app.ID).Scan(&existing); err != nil || existing != alias {
			return m, errors.New("migration_app_alias_conflict")
		}
	}
	for _, c := range m.Channels {
		if c.NativeID != "" && !c.Valid {
			return m, errors.New("migration_valid_native_session_unproven")
		}
		if c.Valid {
			profile, _ := json.Marshal(c.Profile)
			if _, err = tx.ExecContext(ctx, `INSERT IGNORE INTO awb_sessions (id,app_id,channel_id,workspace_dir,profile_json,engine,native_id,state,state_store_ref) VALUES (?,?,?,?,?,'codex',?,'active',?)`, c.SessionID, c.AppID, c.ID, c.Workspace, profile, c.NativeID, c.StateDirectory); err != nil {
				return m, err
			}
			var app, channel, native, workspace, state string
			var saved []byte
			if err = tx.QueryRowContext(ctx, `SELECT app_id,channel_id,native_id,workspace_dir,state_store_ref,profile_json FROM awb_sessions WHERE id=?`, c.SessionID).Scan(&app, &channel, &native, &workspace, &state, &saved); err != nil {
				return m, err
			}
			var p domain.Profile
			if json.Unmarshal(saved, &p) != nil || p != c.Profile || app != c.AppID || channel != c.ID || native != c.NativeID || workspace != c.Workspace || state != c.StateDirectory {
				return m, errors.New("migration_session_mapping_conflict")
			}
			var override any
			if c.ChatType == "group" {
				override, _ = json.Marshal(domain.ChannelAgentProfile{Alias: c.Alias, Effort: &c.Profile.ReasoningEffort, ToolCatalog: &c.Catalog})
			}
			result, err := tx.ExecContext(ctx, `UPDATE chat_groups SET active_session_id=?,agent_profile_json=?,profile_version=1,updated_at=? WHERE id=? AND app_id=? AND codex_thread_id=? AND (active_session_id IS NULL OR active_session_id=?)`, c.SessionID, override, c.UpdatedAt, c.ID, c.AppID, c.NativeID, c.SessionID)
			if err != nil {
				return m, err
			}
			n, _ := result.RowsAffected()
			if n == 0 {
				var id string
				if tx.QueryRowContext(ctx, `SELECT active_session_id FROM chat_groups WHERE id=?`, c.ID).Scan(&id) != nil || id != c.SessionID {
					return m, errors.New("migration_native_binding_conflict")
				}
			}
		}
		// Migrate008 initializes its cursor; restore legacy timestamps and map
		// the last actually-started Agent input, retaining later quiet messages.
		if _, err = tx.ExecContext(ctx, `UPDATE chat_groups SET history_started_seq=COALESCE((SELECT MAX(ingest_seq) FROM messages WHERE chat_group_id=? AND agent_turn_started_at IS NOT NULL),0),updated_at=? WHERE id=?`, c.ID, c.UpdatedAt, c.ID); err != nil {
			return m, err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT IGNORE INTO awb_receipts (app_id,feishu_message_id,message_id,received_at,feishu_created_at,kind,decision,state,reason,effect_state,reply_state,reply_message_id) SELECT c.app_id,m.feishu_user_message_id,m.id,m.created_at,m.created_at,'legacy','migrated',m.status,'legacy_import','legacy',CASE WHEN COALESCE(m.feishu_bot_message_id,'')<>'' THEN 'sent' ELSE 'unknown' END,COALESCE(m.feishu_bot_message_id,'') FROM messages m JOIN chat_groups c ON c.id=m.chat_group_id`); err != nil {
		return m, errors.New("migration_legacy_receipts_failed")
	}
	if err = t.bindTasks(ctx, tx, byApp); err != nil {
		return m, err
	}
	if err = mapAttachments(ctx, tx); err != nil {
		return m, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT IGNORE INTO awb_adoptions (migration_id,database_name,baseline_digest,config_digest,phase) VALUES (?,?,?,?,'applied')`, m.MigrationID, m.Database, m.BaselineDigest, m.ConfigDigest); err != nil {
		return m, err
	}
	var baseline, frozen string
	if err = tx.QueryRowContext(ctx, `SELECT baseline_digest,config_digest FROM awb_adoptions WHERE migration_id=?`, m.MigrationID).Scan(&baseline, &frozen); err != nil || baseline != m.BaselineDigest || frozen != m.ConfigDigest {
		return m, errors.New("migration_generation_conflict")
	}
	if err = tx.Commit(); err != nil {
		return m, err
	}
	if err = VerifyTables(ctx, t.Store.DB, m, false); err != nil {
		return m, err
	}
	m.Phase = "applied"
	return m, Save(t.ManifestPath, m)
}

func legacySequence(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM messages ORDER BY COALESCE(feishu_message_create_time_ms,UNIX_TIMESTAMP(received_at)*1000),received_at,id`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(ids) == 0 {
		return nil
	}
	var max uint64
	if err = tx.QueryRowContext(ctx, `SELECT MAX(ingest_seq) FROM messages`).Scan(&max); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE messages SET ingest_seq=ingest_seq+?`, max); err != nil {
		return err
	}
	for i, id := range ids {
		if _, err = tx.ExecContext(ctx, `UPDATE messages SET ingest_seq=? WHERE id=?`, i+1, id); err != nil {
			return err
		}
	}
	return nil
}

func (t Tool) bindTasks(ctx context.Context, tx *sql.Tx, apps map[string]domain.App) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,app_id,version,payload_text,creator_open_id FROM scheduled_tasks ORDER BY id`)
	if err != nil {
		return err
	}
	type task struct {
		id, app string
		version uint64
	}
	var tasks []task
	for rows.Next() {
		var v task
		var payload, owner sql.NullString
		if err = rows.Scan(&v.id, &v.app, &v.version, &payload, &owner); err != nil {
			rows.Close()
			return err
		}
		if !payload.Valid || !owner.Valid {
			rows.Close()
			return errors.New("legacy_schedule_plaintext_startup_migration_required")
		}
		tasks = append(tasks, v)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	current, err := user.Current()
	if err != nil {
		return err
	}
	for _, v := range tasks {
		app, ok := apps[v.app]
		if !ok {
			return errors.New("legacy_task_app_missing")
		}
		p, err := t.Config.ProfileByAlias(t.Config.AppProfiles[app.Name])
		if err != nil {
			return err
		}
		profile, _ := json.Marshal(p)
		if _, err = tx.ExecContext(ctx, `INSERT IGNORE INTO awb_task_bindings (task_id,task_version,profile_json,workspace_dir,catalog,os_identity) VALUES (?,?,?,?,?,?)`, v.id, v.version, profile, app.WorkspaceDir, p.ToolCatalog, current.Username); err != nil {
			return err
		}
		var saved []byte
		var workspace, catalog, identity string
		if err = tx.QueryRowContext(ctx, `SELECT profile_json,workspace_dir,catalog,os_identity FROM awb_task_bindings WHERE task_id=? AND task_version=?`, v.id, v.version).Scan(&saved, &workspace, &catalog, &identity); err != nil {
			return err
		}
		var got domain.Profile
		if json.Unmarshal(saved, &got) != nil || got != p || workspace != app.WorkspaceDir || catalog != p.ToolCatalog || identity != current.Username {
			return errors.New("migration_task_snapshot_conflict")
		}
	}
	return nil
}
