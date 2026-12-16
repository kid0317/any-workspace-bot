package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/google/uuid"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

type AppSettings struct {
	App          domain.App `json:"app"`
	ProfileAlias string     `json:"profile_alias"`
	Archived     bool       `json:"archived"`
}
type AppView struct {
	AppSettings
	Version         uint64       `json:"version"`
	AppliedVersion  uint64       `json:"applied_version"`
	Pending         *AppSettings `json:"pending,omitempty"`
	RestartRequired bool         `json:"restart_required"`
}

type appReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readAppView(ctx context.Context, q appReader, identity string, lock bool) (AppView, string, error) {
	suffix := ""
	if lock {
		suffix = " FOR UPDATE"
	}
	a, err := scanApp(q.QueryRowContext(ctx, "SELECT "+appColumns+" FROM apps WHERE id=? OR name=?"+suffix, identity, identity))
	if err != nil {
		return AppView{}, "", errors.New("app_not_found")
	}
	v := AppView{AppSettings: AppSettings{App: a}}
	var pending []byte
	var secret sql.NullString
	err = q.QueryRowContext(ctx, `SELECT profile_alias,archived,version,applied_version,pending_json,pending_secret FROM awb_app_config WHERE app_id=?`+suffix, a.ID).Scan(&v.ProfileAlias, &v.Archived, &v.Version, &v.AppliedVersion, &pending, &secret)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return v, "", errors.New("app_config_read_failed")
	}
	if len(pending) > 0 {
		v.Pending = &AppSettings{}
		if json.Unmarshal(pending, v.Pending) != nil {
			return v, "", errors.New("app_config_invalid")
		}
		v.RestartRequired = true
	}
	return v, secret.String, nil
}
func (s *Store) AppView(ctx context.Context, id string) (AppView, error) {
	v, _, err := readAppView(ctx, s.DB, id, false)
	return v, err
}
func (s *Store) AppViews(ctx context.Context) ([]AppView, error) {
	apps, err := s.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	views := make([]AppView, 0, len(apps))
	for _, a := range apps {
		v, e := s.AppView(ctx, a.ID)
		if e != nil {
			return nil, e
		}
		views = append(views, v)
	}
	return views, nil
}

// CreateManagedApp reserves both identities immediately. Receivers activate only on startup.
func (s *Store) CreateManagedApp(ctx context.Context, want AppSettings) (AppView, error) {
	if want.App.ID == "" {
		want.App.ID = uuid.NewString()
	}
	if err := domain.ValidateApp(want.App); err != nil {
		return AppView{}, err
	}
	raw, _ := json.Marshal(want)
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return AppView{}, errors.New("app_create_failed")
	}
	defer tx.Rollback()
	a := want.App
	if err = checkAppName(ctx, tx, a.ID, a.Name); err != nil {
		return AppView{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO apps (id,name,feishu_app_id,feishu_app_secret,workspace_dir,workspace_mode,model,reasoning_effort,group_message_trigger_mode,enabled) VALUES (?,?,?,?,?,?,?,?,?,FALSE)`, a.ID, a.Name, a.FeishuAppID, a.FeishuAppSecret, a.WorkspaceDir, a.WorkspaceMode, a.Model, a.ReasoningEffort, a.GroupMessageTriggerMode)
	if err != nil {
		return AppView{}, errors.New("app_identity_conflict")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO awb_app_config(app_id,version,pending_json,pending_secret) VALUES (?,1,?,?)`, a.ID, raw, a.FeishuAppSecret)
	if err != nil {
		return AppView{}, errors.New("app_create_failed")
	}
	if tx.Commit() != nil {
		return AppView{}, errors.New("app_create_failed")
	}
	return s.AppView(ctx, a.ID)
}

// ChangeApp merges only the administrator's explicitly supplied fields under the row lock.
func (s *Store) ChangeApp(ctx context.Context, id string, change func(*AppSettings) error) (AppView, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return AppView{}, errors.New("app_update_failed")
	}
	defer tx.Rollback()
	v, secret, err := readAppView(ctx, tx, id, true)
	if err != nil {
		return v, err
	}
	want := v.AppSettings
	if v.Pending != nil {
		want = *v.Pending
		want.App.FeishuAppSecret = secret
	}
	old, _ := json.Marshal(want)
	oldSecret := want.App.FeishuAppSecret
	if err = change(&want); err != nil {
		return v, err
	}
	if want.App.ID != v.App.ID || want.App.FeishuAppID != v.App.FeishuAppID {
		return v, errors.New("app_platform_identity_immutable")
	}
	if want.Archived {
		want.App.Enabled = false
	}
	if err = domain.ValidateApp(want.App); err != nil {
		return v, err
	}
	raw, _ := json.Marshal(want)
	if string(old) == string(raw) && oldSecret == want.App.FeishuAppSecret {
		return v, nil
	}
	// Fail conflicting names at save time, including other pending renames.
	if err = checkAppName(ctx, tx, v.App.ID, want.App.Name); err != nil {
		return v, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO awb_app_config(app_id,version,pending_json,pending_secret) VALUES (?,1,?,?) ON DUPLICATE KEY UPDATE version=version+1,pending_json=VALUES(pending_json),pending_secret=VALUES(pending_secret)`, v.App.ID, raw, want.App.FeishuAppSecret)
	if err != nil {
		return v, errors.New("app_update_failed")
	}
	if tx.Commit() != nil {
		return v, errors.New("app_update_failed")
	}
	return s.AppView(ctx, v.App.ID)
}

func checkAppName(ctx context.Context, q appReader, id, name string) error {
	var count int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM apps a LEFT JOIN awb_app_config c ON c.app_id=a.id WHERE a.id<>? AND (a.name=? OR JSON_UNQUOTE(JSON_EXTRACT(c.pending_json,'$.app.name'))=?)`, id, name, name).Scan(&count)
	if err != nil || count > 0 {
		return errors.New("app_name_conflict")
	}
	return nil
}

// ApplyAppChanges runs before any Receiver or scheduler is started.
func (s *Store) ApplyAppChanges(ctx context.Context, validate func(*AppSettings) error) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT app_id FROM awb_app_config WHERE pending_json IS NOT NULL ORDER BY app_id`)
	if err != nil {
		return errors.New("app_activation_read_failed")
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return errors.New("app_activation_read_failed")
	}
	for _, id := range ids {
		if err = s.applyAppChange(ctx, id, validate); err != nil {
			return err
		}
	}
	return nil
}
func (s *Store) applyAppChange(ctx context.Context, id string, validate func(*AppSettings) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("app_activation_failed")
	}
	defer tx.Rollback()
	v, secret, err := readAppView(ctx, tx, id, true)
	if err != nil {
		return err
	}
	if v.Pending == nil {
		return nil
	}
	want := *v.Pending
	want.App.FeishuAppSecret = secret
	if err = validate(&want); err != nil {
		return fmt.Errorf("app_activation_invalid: %s", v.App.Name)
	}
	a := want.App
	// conversation.Ensure already switches an affected channel lazily on its
	// next input. Do not rewrite inactive channels or immutable task snapshots.
	if a.GroupMessageTriggerMode == "mention_only" && v.App.GroupMessageTriggerMode != "mention_only" {
		_, err = tx.ExecContext(ctx, `UPDATE chat_groups c SET history_started_seq=COALESCE((SELECT MAX(m.ingest_seq) FROM messages m WHERE m.chat_group_id=c.id),0) WHERE c.app_id=? AND c.chat_type='group'`, a.ID)
		if err != nil {
			return errors.New("app_cursor_reset_failed")
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE apps SET name=?,feishu_app_secret=?,workspace_dir=?,workspace_mode=?,model=?,reasoning_effort=?,group_message_trigger_mode=?,enabled=? WHERE id=?`, a.Name, a.FeishuAppSecret, a.WorkspaceDir, a.WorkspaceMode, a.Model, a.ReasoningEffort, a.GroupMessageTriggerMode, a.Enabled && !want.Archived, a.ID)
	if err != nil {
		return errors.New("app_activation_failed")
	}
	_, err = tx.ExecContext(ctx, `UPDATE awb_app_config SET profile_alias=?,archived=?,applied_version=version,pending_json=NULL,pending_secret=NULL WHERE app_id=?`, want.ProfileAlias, want.Archived, a.ID)
	if err != nil || tx.Commit() != nil {
		return errors.New("app_activation_failed")
	}
	return nil
}

func (s *Store) AppProfileAlias(ctx context.Context, id string) (string, error) {
	var alias string
	err := s.DB.QueryRowContext(ctx, `SELECT profile_alias FROM awb_app_config WHERE app_id=?`, id).Scan(&alias)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("app_profile_read_failed")
	}
	return alias, nil
}

// ProfileOnly deliberately excludes Receiver/workspace/lifecycle changes.
func ProfileOnly(active, pending AppSettings) bool {
	active.ProfileAlias = pending.ProfileAlias
	// The existing administrator CLI derives these legacy columns from the
	// selected alias/default. They are Agent settings, not Receiver changes.
	active.App.Model = pending.App.Model
	active.App.ReasoningEffort = pending.App.ReasoningEffort
	active.App.Profile = domain.Profile{}
	pending.App.Profile = domain.Profile{}
	active.App.RuntimeError = ""
	pending.App.RuntimeError = ""
	// Pending JSON omits the unchanged secret; compare it under the DB lock below.
	active.App.FeishuAppSecret = ""
	pending.App.FeishuAppSecret = ""
	return reflect.DeepEqual(active, pending)
}

// ApplyProfileChanges is the small hot path. Validate all rows before committing
// any; no Receiver is restarted and no Session or task snapshot is rewritten.
func (s *Store) ApplyProfileChanges(ctx context.Context, views []AppView) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, v := range views {
		if v.Pending == nil {
			continue
		}
		current, secret, err := readAppView(ctx, tx, v.App.ID, true)
		if err != nil {
			return err
		}
		if current.Pending == nil {
			continue
		}
		if !ProfileOnly(current.AppSettings, *current.Pending) || secret != current.App.FeishuAppSecret || current.Version != v.Version {
			return errors.New("reload_pending_app_requires_restart_or_retry")
		}
		if _, e = tx.ExecContext(ctx, `UPDATE apps SET model=?,reasoning_effort=? WHERE id=?`, current.Pending.App.Model, current.Pending.App.ReasoningEffort, current.App.ID); e != nil {
			return errors.New("app_profile_activation_failed")
		}
		if _, e = tx.ExecContext(ctx, `UPDATE awb_app_config SET profile_alias=?,applied_version=version,pending_json=NULL,pending_secret=NULL WHERE app_id=?`, current.Pending.ProfileAlias, current.App.ID); e != nil {
			return errors.New("app_profile_activation_failed")
		}
	}
	return tx.Commit()
}
