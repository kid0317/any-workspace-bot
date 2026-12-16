package schedule

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type testProtector struct{}

func (testProtector) Seal(_, _, _, _, _ string, plaintext []byte) ([]byte, int, error) {
	return append([]byte("sealed:"), plaintext...), 1, nil
}
func (testProtector) Open(_, _, _, _, _ string, ciphertext []byte, _ int) ([]byte, error) {
	return ciphertext[len("sealed:"):], nil
}

func anyArgs(count int) []driver.Value {
	values := make([]driver.Value, count)
	for i := range values {
		values[i] = sqlmock.AnyArg()
	}
	return values
}

func TestScheduleCreateToolCommitsActionTaskAndBindingTogether(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO awb_tool_actions").WithArgs(anyArgs(10)...).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("SAVEPOINT schedule_action_mutation").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT COUNT.*FROM scheduled_tasks").WithArgs("owner", "app").WillReturnRows(sqlmock.NewRows([]string{"app_count", "owner_count"}).AddRow(0, 0))
	mock.ExpectExec("INSERT INTO scheduled_tasks").WithArgs(anyArgs(13)...).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO awb_task_bindings").WithArgs(anyArgs(5)...).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE awb_tool_actions").WithArgs(anyArgs(6)...).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	binding := Binding{Profile: domain.Profile{ID: "profile-1", Engine: "codex"}, WorkspaceDir: "/tmp/workspace", Catalog: "feishu28-schedule3-v1", OSIdentity: "bot"}
	service := Service{Repository: Repository{DB: db, Now: func() time.Time { return now }}, Protector: testProtector{}}
	result, err := service.Execute(context.Background(), ToolRoute{Owner: Owner{AppID: "app", ChatGroupID: "channel", OpenID: "owner"}, ChannelKey: "channel", SessionID: "session", RunID: "run", Binding: binding}, toolcatalog.ToolCall{CallID: "call", Tool: "schedule.create", Arguments: json.RawMessage(`{"kind":"prompt","cron_expression":"5 * * * *","prompt":"independent instruction","silent":true}`)})
	if err != nil || !result.Success {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestScheduleToolRejectsUnknownArgumentsBeforeMutation(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO awb_tool_actions").WithArgs(anyArgs(10)...).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("SAVEPOINT schedule_action_mutation").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("ROLLBACK TO SAVEPOINT schedule_action_mutation").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("UPDATE awb_tool_actions").WithArgs(anyArgs(6)...).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	service := Service{Repository: Repository{DB: db}, Protector: testProtector{}}
	result, err := service.Execute(context.Background(), ToolRoute{Owner: Owner{AppID: "app", ChatGroupID: "channel", OpenID: "owner"}, ChannelKey: "channel", SessionID: "session", RunID: "run", Binding: Binding{WorkspaceDir: "/tmp", OSIdentity: "bot"}}, toolcatalog.ToolCall{CallID: "call", Tool: "schedule.list_own", Arguments: json.RawMessage(`{"page_size":1,"owner":"other"}`)})
	if err != nil || result.Success || len(result.ContentItems) != 1 || !regexp.MustCompile("invalid").MatchString(result.ContentItems[0].Text) {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestScheduleCreateRejectsScriptWhenDisabled(t *testing.T) {
	service := Service{ScriptsEnabled: false}
	_, err := service.createTool(context.Background(), nil, ToolRoute{}, json.RawMessage(`{"kind":"script","cron_expression":"5 * * * *","command":"pwd"}`))
	if err == nil || err.Error() != "scheduled scripts are disabled" {
		t.Fatalf("err=%v", err)
	}
}

func TestUpdateRejectsStaleVersionBeforeMutation(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	columns := []string{"id", "kind", "cron_expression", "timezone", "payload_text", "silent", "enabled", "version", "next_run_at", "updated_at"}
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id,kind,cron_expression,timezone,payload_text,silent,enabled,version,next_run_at,updated_at FROM scheduled_tasks WHERE id=? AND app_id=? AND chat_group_id=? AND creator_open_id=? FOR UPDATE")).WillReturnRows(sqlmock.NewRows(columns).AddRow("task", "prompt", "5 * * * *", DefaultTimezone, "payload", false, true, 2, time.Now(), time.Now()))
	mock.ExpectRollback()
	value := false
	tx, beginErr := db.BeginTx(context.Background(), nil)
	if beginErr != nil {
		t.Fatal(beginErr)
	}
	_, err = (Repository{DB: db}).updateTaskTx(context.Background(), tx, UpdateRequest{Owner: Owner{AppID: "app", ChatGroupID: "channel", OpenID: "owner"}, TaskID: "task", ExpectedVersion: 1, Enabled: &value})
	_ = tx.Rollback()
	if err != ErrVersionConflict {
		t.Fatalf("err=%v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateCopiesPriorSnapshotUnlessRefreshIsExplicit(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	next := now.Add(time.Hour)
	columns := []string{"id", "kind", "cron_expression", "timezone", "payload_text", "silent", "enabled", "version", "next_run_at", "updated_at"}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT id,kind,cron_expression.*FOR UPDATE").WithArgs("task", "app", "channel", "owner").WillReturnRows(sqlmock.NewRows(columns).AddRow("task", "prompt", "5 * * * *", DefaultTimezone, "old", false, true, 1, next, now.Add(-time.Hour)))
	mock.ExpectExec("UPDATE scheduled_tasks SET cron_expression").WithArgs(anyArgs(10)...).WillReturnResult(sqlmock.NewResult(0, 1))
	profile := []byte(`{"ID":"snapshot","Engine":"claude"}`)
	mock.ExpectQuery("SELECT profile_json,workspace_dir,catalog,os_identity FROM awb_task_bindings").WithArgs("task", uint64(1)).WillReturnRows(sqlmock.NewRows([]string{"profile_json", "workspace_dir", "catalog", "os_identity"}).AddRow(profile, "/frozen", "schedule3-v1", "bot"))
	mock.ExpectExec("INSERT INTO awb_task_bindings").WithArgs("task", uint64(2), profile, "/frozen", "schedule3-v1", "bot").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	payload := "new"
	tx, beginErr := db.BeginTx(context.Background(), nil)
	if beginErr != nil {
		t.Fatal(beginErr)
	}
	task, err := (Repository{DB: db, Now: func() time.Time { return now }}).updateTaskTx(context.Background(), tx, UpdateRequest{Owner: Owner{AppID: "app", ChatGroupID: "channel", OpenID: "owner"}, TaskID: "task", ExpectedVersion: 1, Payload: &payload, Binding: Binding{WorkspaceDir: "/current", OSIdentity: "other"}})
	if err == nil {
		err = tx.Commit()
	}
	if err != nil || task.Version != 2 || task.Payload != "new" || !task.NextRunAt.Equal(next) {
		t.Fatalf("task=%+v err=%v", task, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestOwnedTaskCursorIsOpaqueStableAndOwnerScoped(t *testing.T) {
	now := time.Date(2026, 12, 14, 2, 3, 4, 0, time.UTC)
	encoded, err := encodeCursor(taskCursor{UpdatedAt: now, TaskID: "task-2"})
	if err != nil || encoded == "" || encoded == "task-2" {
		t.Fatalf("cursor=%q err=%v", encoded, err)
	}
	decoded, err := decodeCursor(encoded)
	if err != nil || decoded.TaskID != "task-2" || !decoded.UpdatedAt.Equal(now) {
		t.Fatalf("decoded=%+v err=%v", decoded, err)
	}
	if _, err := decodeCursor("not-a-cursor"); err == nil {
		t.Fatal("malformed cursor accepted")
	}

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	columns := []string{"id", "kind", "cron_expression", "timezone", "payload_text", "silent", "enabled", "version", "next_run_at", "updated_at"}
	mock.ExpectQuery("SELECT id,kind,cron_expression.*updated_at < \\? OR.*id < \\?").
		WithArgs("app", "channel", "owner", now, now, "task-2", 2).
		WillReturnRows(sqlmock.NewRows(columns).AddRow("task-1", "prompt", "5 * * * *", DefaultTimezone, "payload", false, true, 1, now.Add(time.Hour), now.Add(-time.Second)))
	page, err := listOwnedPageQuery(context.Background(), db, Owner{AppID: "app", ChatGroupID: "channel", OpenID: "owner"}, &decoded, 1)
	if err != nil || len(page.Tasks) != 1 || page.Tasks[0].ID != "task-1" || page.Next != nil {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestTaskToolJSONUsesUpdateReadyFieldNames(t *testing.T) {
	raw, err := json.Marshal(Task{ID: "task", Kind: TaskPrompt, Version: 3})
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil || value["task_id"] != "task" || value["version"] != float64(3) || value["kind"] != "prompt" {
		t.Fatalf("task JSON is not update-ready: %s", raw)
	}
	if _, exists := value["ID"]; exists {
		t.Fatalf("Go field name leaked: %s", raw)
	}
}
