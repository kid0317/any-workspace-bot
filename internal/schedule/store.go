package schedule

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os/user"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

func decodeStrict(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("schedule_parameters_trailing_data")
	}
	return nil
}

type Task struct {
	ID             string    `json:"task_id"`
	Kind           TaskKind  `json:"kind"`
	CronExpression string    `json:"cron_expression"`
	Timezone       string    `json:"timezone"`
	Payload        string    `json:"payload"`
	Silent         bool      `json:"silent"`
	Enabled        bool      `json:"enabled"`
	Version        uint64    `json:"version"`
	NextRunAt      time.Time `json:"next_run_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type TaskPage struct {
	Tasks []Task
	Next  *taskCursor
}

type taskCursor struct {
	UpdatedAt time.Time `json:"updated_at"`
	TaskID    string    `json:"task_id"`
}

func encodeCursor(cursor taskCursor) (string, error) {
	if cursor.UpdatedAt.IsZero() || cursor.TaskID == "" {
		return "", errors.New("schedule_cursor_invalid")
	}
	raw, err := json.Marshal(cursor)
	if err != nil {
		return "", errors.New("schedule_cursor_invalid")
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func decodeCursor(encoded string) (taskCursor, error) {
	var cursor taskCursor
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.UpdatedAt.IsZero() || cursor.TaskID == "" {
		return taskCursor{}, errors.New("schedule_cursor_invalid")
	}
	cursor.UpdatedAt = cursor.UpdatedAt.UTC()
	return cursor, nil
}

type CreateRequest struct {
	Owner                             Owner
	Kind                              TaskKind
	CronExpression, Timezone, Payload string
	Silent                            bool
	Binding                           Binding
}

type UpdateRequest struct {
	Owner                             Owner
	TaskID                            string
	ExpectedVersion                   uint64
	CronExpression, Timezone, Payload *string
	Silent, Enabled                   *bool
	RefreshSnapshot                   bool
	Binding                           Binding
}

type ToolRoute struct {
	Owner                        Owner
	ChannelKey, SessionID, RunID string
	Binding                      Binding
}

type ResultProtector interface {
	Seal(appID, sessionID, runID, callID, tool string, plaintext []byte) ([]byte, int, error)
	Open(appID, sessionID, runID, callID, tool string, ciphertext []byte, version int) ([]byte, error)
}

type Repository struct {
	DB                                   *sql.DB
	Now                                  func() time.Time
	MaxEnabledPerOwner, MaxEnabledPerApp int
}

func (r Repository) checkCapacity(ctx context.Context, tx *sql.Tx, owner Owner) error {
	maxOwner, maxApp := r.MaxEnabledPerOwner, r.MaxEnabledPerApp
	if maxOwner <= 0 {
		maxOwner = 100
	}
	if maxApp <= 0 {
		maxApp = 1000
	}
	var appCount, ownerCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(creator_open_id=?),0) FROM scheduled_tasks WHERE app_id=? AND enabled=TRUE`, owner.OpenID, owner.AppID).Scan(&appCount, &ownerCount); err != nil {
		return errors.New("schedule_capacity_read_failed")
	}
	if appCount >= maxApp || ownerCount >= maxOwner {
		return errors.New("schedule_enabled_task_limit")
	}
	return nil
}

func nowUTC(now func() time.Time) time.Time {
	if now != nil {
		return now().UTC()
	}
	return time.Now().UTC()
}

func ownerDigest(owner Owner) string {
	sum := sha256.Sum256([]byte(owner.AppID + "\x00" + owner.ChatGroupID + "\x00" + owner.OpenID))
	return hex.EncodeToString(sum[:])
}

func normalizeBinding(binding Binding) (Binding, error) {
	if binding.OSIdentity == "" {
		if current, err := user.Current(); err == nil {
			binding.OSIdentity = current.Username
		}
	}
	if err := binding.Validate(); err != nil {
		return Binding{}, err
	}
	return binding, nil
}

func (r Repository) createTaskTx(ctx context.Context, tx *sql.Tx, request CreateRequest) (Task, error) {
	if err := request.Owner.Validate(); err != nil {
		return Task{}, err
	}
	if request.Kind != TaskPrompt && request.Kind != TaskScript || strings.TrimSpace(request.Payload) == "" {
		return Task{}, errors.New("schedule_task_invalid")
	}
	if err := r.checkCapacity(ctx, tx, request.Owner); err != nil {
		return Task{}, err
	}
	cron, err := ParseCron(request.CronExpression, request.Timezone)
	if err != nil {
		return Task{}, err
	}
	binding, err := normalizeBinding(request.Binding)
	if err != nil {
		return Task{}, err
	}
	profile, err := json.Marshal(binding.Profile)
	if err != nil {
		return Task{}, errors.New("schedule_profile_invalid")
	}
	now := nowUTC(r.Now)
	next := cron.Next(now)
	id := uuid.NewString()
	_, err = tx.ExecContext(ctx, `INSERT INTO scheduled_tasks (id,app_id,chat_group_id,creator_open_id_hmac,creator_open_id,kind,cron_expression,timezone,payload_text,silent,enabled,version,next_run_at,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,TRUE,1,?,?,?)`, id, request.Owner.AppID, request.Owner.ChatGroupID, ownerDigest(request.Owner), request.Owner.OpenID, string(request.Kind), strings.TrimSpace(request.CronExpression), cron.Timezone(), request.Payload, request.Silent, next, now, now)
	if err != nil {
		return Task{}, errors.New("schedule_task_create_failed")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO awb_task_bindings (task_id,task_version,profile_json,workspace_dir,catalog,os_identity) VALUES (?,1,?,?,?,?)`, id, profile, binding.WorkspaceDir, binding.Catalog, binding.OSIdentity)
	if err != nil {
		return Task{}, errors.New("schedule_binding_create_failed")
	}
	return Task{ID: id, Kind: request.Kind, CronExpression: strings.TrimSpace(request.CronExpression), Timezone: cron.Timezone(), Payload: request.Payload, Silent: request.Silent, Enabled: true, Version: 1, NextRunAt: next, UpdatedAt: now}, nil
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func listOwnedPageQuery(ctx context.Context, q queryer, owner Owner, after *taskCursor, limit int) (TaskPage, error) {
	if owner.Validate() != nil || limit < 1 || limit > 100 {
		return TaskPage{}, errors.New("schedule_list_invalid")
	}
	query := `SELECT id,kind,cron_expression,timezone,payload_text,silent,enabled,version,next_run_at,updated_at FROM scheduled_tasks WHERE app_id=? AND chat_group_id=? AND creator_open_id=?`
	args := []any{owner.AppID, owner.ChatGroupID, owner.OpenID}
	if after != nil {
		if after.UpdatedAt.IsZero() || after.TaskID == "" {
			return TaskPage{}, errors.New("schedule_cursor_invalid")
		}
		query += ` AND (updated_at < ? OR (updated_at = ? AND id < ?))`
		args = append(args, after.UpdatedAt.UTC(), after.UpdatedAt.UTC(), after.TaskID)
	}
	query += ` ORDER BY updated_at DESC,id DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return TaskPage{}, errors.New("schedule_list_failed")
	}
	defer rows.Close()
	var tasks []Task
	for rows.Next() {
		var task Task
		var kind string
		var next sql.NullTime
		if rows.Scan(&task.ID, &kind, &task.CronExpression, &task.Timezone, &task.Payload, &task.Silent, &task.Enabled, &task.Version, &next, &task.UpdatedAt) != nil {
			return TaskPage{}, errors.New("schedule_list_failed")
		}
		task.Kind = TaskKind(kind)
		if next.Valid {
			task.NextRunAt = next.Time.UTC()
		}
		task.UpdatedAt = task.UpdatedAt.UTC()
		tasks = append(tasks, task)
	}
	if rows.Err() != nil {
		return TaskPage{}, errors.New("schedule_list_failed")
	}
	page := TaskPage{Tasks: tasks}
	if len(page.Tasks) > limit {
		page.Tasks = page.Tasks[:limit]
		last := page.Tasks[len(page.Tasks)-1]
		page.Next = &taskCursor{UpdatedAt: last.UpdatedAt.UTC(), TaskID: last.ID}
	}
	return page, nil
}

func (r Repository) updateTaskTx(ctx context.Context, tx *sql.Tx, request UpdateRequest) (Task, error) {
	if request.Owner.Validate() != nil || request.TaskID == "" || request.ExpectedVersion == 0 {
		return Task{}, errors.New("schedule_update_invalid")
	}
	if request.CronExpression == nil && request.Timezone == nil && request.Payload == nil && request.Silent == nil && request.Enabled == nil && !request.RefreshSnapshot {
		return Task{}, errors.New("schedule_update_empty")
	}
	var task Task
	var kind string
	var next sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT id,kind,cron_expression,timezone,payload_text,silent,enabled,version,next_run_at,updated_at FROM scheduled_tasks WHERE id=? AND app_id=? AND chat_group_id=? AND creator_open_id=? FOR UPDATE`, request.TaskID, request.Owner.AppID, request.Owner.ChatGroupID, request.Owner.OpenID).Scan(&task.ID, &kind, &task.CronExpression, &task.Timezone, &task.Payload, &task.Silent, &task.Enabled, &task.Version, &next, &task.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrTaskNotFound
	}
	if err != nil {
		return Task{}, errors.New("schedule_update_read_failed")
	}
	if task.Version != request.ExpectedVersion {
		return Task{}, ErrVersionConflict
	}
	task.Kind = TaskKind(kind)
	if next.Valid {
		task.NextRunAt = next.Time.UTC()
	}
	task.UpdatedAt = task.UpdatedAt.UTC()
	if request.CronExpression != nil {
		task.CronExpression = strings.TrimSpace(*request.CronExpression)
	}
	if request.Timezone != nil {
		task.Timezone = *request.Timezone
	}
	if request.Payload != nil {
		task.Payload = *request.Payload
	}
	if request.Silent != nil {
		task.Silent = *request.Silent
	}
	oldEnabled := task.Enabled
	if request.Enabled != nil {
		task.Enabled = *request.Enabled
	}
	if task.Enabled && !oldEnabled {
		if err := r.checkCapacity(ctx, tx, request.Owner); err != nil {
			return Task{}, err
		}
	}
	if strings.TrimSpace(task.Payload) == "" {
		return Task{}, errors.New("schedule_task_invalid")
	}
	cron, err := ParseCron(task.CronExpression, task.Timezone)
	if err != nil {
		return Task{}, err
	}
	task.Timezone = cron.Timezone()
	now := nowUTC(r.Now)
	cronChanged := request.CronExpression != nil || request.Timezone != nil
	if task.Enabled && (cronChanged || !oldEnabled || task.NextRunAt.IsZero()) {
		task.NextRunAt = cron.Next(now)
	} else if !task.Enabled {
		task.NextRunAt = time.Time{}
	}
	oldVersion := task.Version
	task.Version++
	var nextValue any
	if !task.NextRunAt.IsZero() {
		nextValue = task.NextRunAt
	}
	result, err := tx.ExecContext(ctx, `UPDATE scheduled_tasks SET cron_expression=?,timezone=?,payload_text=?,silent=?,enabled=?,version=?,next_run_at=?,updated_at=? WHERE id=? AND version=?`, task.CronExpression, task.Timezone, task.Payload, task.Silent, task.Enabled, task.Version, nextValue, now, task.ID, oldVersion)
	if err != nil {
		return Task{}, errors.New("schedule_update_failed")
	}
	changed, _ := result.RowsAffected()
	if changed != 1 {
		return Task{}, ErrVersionConflict
	}
	var profile []byte
	var workspace, catalog, identity string
	if request.RefreshSnapshot {
		binding, e := normalizeBinding(request.Binding)
		if e != nil {
			return Task{}, e
		}
		profile, e = json.Marshal(binding.Profile)
		if e != nil {
			return Task{}, errors.New("schedule_profile_invalid")
		}
		workspace, catalog, identity = binding.WorkspaceDir, binding.Catalog, binding.OSIdentity
	} else {
		err = tx.QueryRowContext(ctx, `SELECT profile_json,workspace_dir,catalog,os_identity FROM awb_task_bindings WHERE task_id=? AND task_version=?`, task.ID, oldVersion).Scan(&profile, &workspace, &catalog, &identity)
		if err != nil {
			return Task{}, errors.New("schedule_binding_read_failed")
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO awb_task_bindings (task_id,task_version,profile_json,workspace_dir,catalog,os_identity) VALUES (?,?,?,?,?,?)`, task.ID, task.Version, profile, workspace, catalog, identity)
	if err != nil {
		return Task{}, errors.New("schedule_binding_create_failed")
	}
	task.UpdatedAt = now
	return task, nil
}

type Service struct {
	Repository     Repository
	Protector      ResultProtector
	ScriptsEnabled bool
	Secrets        func() []string
}

func (s Service) Execute(ctx context.Context, route ToolRoute, call toolcatalog.ToolCall) (toolcatalog.ToolResult, error) {
	if s.Repository.DB == nil || s.Protector == nil || route.Owner.Validate() != nil || route.SessionID == "" || route.RunID == "" || call.CallID == "" || !json.Valid(call.Arguments) {
		return failure("schedule route is invalid"), nil
	}
	tool := call.Tool
	if !strings.HasPrefix(tool, "schedule.") {
		tool = "schedule." + tool
	}
	if tool != "schedule.create" && tool != "schedule.list_own" && tool != "schedule.update" {
		return failure("schedule tool is invalid"), nil
	}
	digest := sha256.Sum256(call.Arguments)
	argsDigest := hex.EncodeToString(digest[:])
	tx, err := s.Repository.DB.BeginTx(ctx, nil)
	if err != nil {
		return failure("schedule action could not start"), nil
	}
	defer tx.Rollback()
	var secrets []string
	if s.Secrets != nil {
		secrets = s.Secrets()
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO awb_tool_actions (id,app_id,channel_key,chat_group_id,session_id,run_id,call_id,tool,arguments_digest,arguments_json,state) VALUES (?,?,?,?,?,?,?,?,?,?,'claimed')`, uuid.NewString(), route.Owner.AppID, route.ChannelKey, route.Owner.ChatGroupID, route.SessionID, route.RunID, call.CallID, tool, argsDigest, []byte(enginegateway.SafeHistoryJSON(call.Arguments, secrets...)))
	if err != nil {
		var duplicate *mysql.MySQLError
		if !errors.As(err, &duplicate) || duplicate.Number != 1062 {
			return failure("schedule action could not be recorded"), nil
		}
		var storedTool, storedDigest, state string
		var enc []byte
		var version int
		e := tx.QueryRowContext(ctx, `SELECT tool,arguments_digest,state,result_enc,COALESCE(result_key_version,0) FROM awb_tool_actions WHERE app_id=? AND session_id=? AND run_id=? AND call_id=? FOR UPDATE`, route.Owner.AppID, route.SessionID, route.RunID, call.CallID).Scan(&storedTool, &storedDigest, &state, &enc, &version)
		if e != nil || storedTool != tool || storedDigest != argsDigest || (state != "succeeded" && state != "rejected") || len(enc) == 0 {
			return failure("schedule action conflicts or is unfinished"), nil
		}
		plain, e := s.Protector.Open(route.Owner.AppID, route.SessionID, route.RunID, call.CallID, tool, enc, version)
		if e != nil {
			return failure("schedule result could not be read"), nil
		}
		_ = tx.Commit()
		if state == "rejected" {
			return failure(string(plain)), nil
		}
		return success(string(plain)), nil
	}
	if _, err = tx.ExecContext(ctx, `SAVEPOINT schedule_action_mutation`); err != nil {
		return failure("schedule action could not start"), nil
	}
	var payload []byte
	switch tool {
	case "schedule.create":
		payload, err = s.createTool(ctx, tx, route, call.Arguments)
	case "schedule.list_own":
		payload, err = s.listTool(ctx, tx, route, call.Arguments)
	case "schedule.update":
		payload, err = s.updateTool(ctx, tx, route, call.Arguments)
	}
	if err != nil {
		if _, rollbackErr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT schedule_action_mutation`); rollbackErr != nil {
			return failure("schedule action could not roll back"), nil
		}
		plain := []byte(err.Error())
		enc, version, sealErr := s.Protector.Seal(route.Owner.AppID, route.SessionID, route.RunID, call.CallID, tool, plain)
		if sealErr != nil {
			return failure("schedule result could not be secured"), nil
		}
		result, completeErr := tx.ExecContext(ctx, `UPDATE awb_tool_actions SET state='rejected',result_enc=?,result_key_version=?,completed_at=CURRENT_TIMESTAMP(3) WHERE app_id=? AND session_id=? AND run_id=? AND call_id=? AND state='claimed'`, enc, version, route.Owner.AppID, route.SessionID, route.RunID, call.CallID)
		if completeErr != nil {
			return failure("schedule action could not complete"), nil
		}
		n, _ := result.RowsAffected()
		if n != 1 || tx.Commit() != nil {
			return failure("schedule action could not commit"), nil
		}
		return failure(string(plain)), nil
	}
	enc, version, err := s.Protector.Seal(route.Owner.AppID, route.SessionID, route.RunID, call.CallID, tool, payload)
	if err != nil {
		return failure("schedule result could not be secured"), nil
	}
	result, err := tx.ExecContext(ctx, `UPDATE awb_tool_actions SET state='succeeded',result_enc=?,result_key_version=?,completed_at=CURRENT_TIMESTAMP(3) WHERE app_id=? AND session_id=? AND run_id=? AND call_id=? AND state='claimed'`, enc, version, route.Owner.AppID, route.SessionID, route.RunID, call.CallID)
	if err != nil {
		return failure("schedule action could not complete"), nil
	}
	n, _ := result.RowsAffected()
	if n != 1 {
		return failure("schedule action could not complete"), nil
	}
	if tx.Commit() != nil {
		return failure("schedule action could not commit"), nil
	}
	return success(string(payload)), nil
}

func (s Service) createTool(ctx context.Context, tx *sql.Tx, route ToolRoute, raw []byte) ([]byte, error) {
	var args struct {
		Kind     TaskKind `json:"kind"`
		Cron     string   `json:"cron_expression"`
		Timezone string   `json:"timezone"`
		Prompt   string   `json:"prompt"`
		Command  string   `json:"command"`
		Silent   bool     `json:"silent"`
	}
	if decodeStrict(raw, &args) != nil {
		return nil, errors.New("schedule create parameters are invalid")
	}
	var payload string
	if args.Kind == TaskPrompt {
		payload = args.Prompt
	} else if args.Kind == TaskScript {
		if !s.ScriptsEnabled {
			return nil, errors.New("scheduled scripts are disabled")
		}
		payload = args.Command
	} else {
		return nil, errors.New("schedule kind is invalid")
	}
	task, err := s.Repository.createTaskTx(ctx, tx, CreateRequest{Owner: route.Owner, Kind: args.Kind, CronExpression: args.Cron, Timezone: args.Timezone, Payload: payload, Silent: args.Silent, Binding: route.Binding})
	if err != nil {
		return nil, err
	}
	return json.Marshal(task)
}
func (s Service) listTool(ctx context.Context, tx *sql.Tx, route ToolRoute, raw []byte) ([]byte, error) {
	var args struct {
		PageSize int    `json:"page_size"`
		Cursor   string `json:"cursor"`
	}
	if decodeStrict(raw, &args) != nil {
		return nil, errors.New("schedule list parameters are invalid")
	}
	if args.PageSize <= 0 {
		args.PageSize = 50
	}
	var after *taskCursor
	if args.Cursor != "" {
		decoded, err := decodeCursor(args.Cursor)
		if err != nil {
			return nil, err
		}
		after = &decoded
	}
	page, err := listOwnedPageQuery(ctx, tx, route.Owner, after, args.PageSize)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"tasks": page.Tasks}
	if page.Next != nil {
		cursor, err := encodeCursor(*page.Next)
		if err != nil {
			return nil, err
		}
		result["next_cursor"] = cursor
	}
	return json.Marshal(result)
}
func (s Service) updateTool(ctx context.Context, tx *sql.Tx, route ToolRoute, raw []byte) ([]byte, error) {
	var args struct {
		TaskID   string  `json:"task_id"`
		Expected uint64  `json:"expected_version"`
		Cron     *string `json:"cron_expression"`
		Timezone *string `json:"timezone"`
		Payload  *string `json:"payload"`
		Silent   *bool   `json:"silent"`
		Enabled  *bool   `json:"enabled"`
		Refresh  bool    `json:"refresh_snapshot"`
	}
	if decodeStrict(raw, &args) != nil {
		return nil, errors.New("schedule update parameters are invalid")
	}
	task, err := s.Repository.updateTaskTx(ctx, tx, UpdateRequest{Owner: route.Owner, TaskID: args.TaskID, ExpectedVersion: args.Expected, CronExpression: args.Cron, Timezone: args.Timezone, Payload: args.Payload, Silent: args.Silent, Enabled: args.Enabled, RefreshSnapshot: args.Refresh, Binding: route.Binding})
	if err != nil {
		return nil, err
	}
	return json.Marshal(task)
}
func success(text string) toolcatalog.ToolResult {
	return toolcatalog.ToolResult{Success: true, ContentItems: []toolcatalog.ToolContentItem{{Type: "inputText", Text: text}}}
}
func failure(text string) toolcatalog.ToolResult {
	return toolcatalog.ToolResult{Success: false, ContentItems: []toolcatalog.ToolContentItem{{Type: "inputText", Text: text}}}
}
