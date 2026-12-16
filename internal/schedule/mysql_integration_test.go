package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

// Opt-in only. The fixture stays inside the isolated development schema and
// removes every synthetic row it creates.
func TestS06MySQLScheduleToolClaimAndTerminal(t *testing.T) {
	if os.Getenv("ANYBOT_MYSQL_INTEGRATION") != "1" {
		t.Skip("explicit development MySQL opt-in required")
	}
	configPath, envPath := os.Getenv("ANYBOT_INTEGRATION_CONFIG"), os.Getenv("ANYBOT_INTEGRATION_ENV_FILE")
	if configPath == "" || envPath == "" {
		t.Fatal("explicit integration configuration and env file required")
	}
	cfg, err := config.Load(configPath, envPath)
	if err != nil {
		t.Fatal("integration configuration invalid")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store, err := storage.Open(ctx, cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	appID, channelID := uuid.NewString(), uuid.NewString()
	appName := "s06-test-" + appID
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO apps (id,name,feishu_app_id,feishu_app_secret,workspace_dir,workspace_mode,model,reasoning_effort,group_message_trigger_mode,enabled) VALUES (?,?,?,?,?,'companion','fixture','high','all',TRUE)`, appID, appName, "cli_"+appID, "synthetic-not-real", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO chat_groups (id,app_id,chat_type,chat_id) VALUES (?,?,'p2p',?)`, channelID, appID, "chat-"+channelID); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		for _, statement := range []string{
			`DELETE FROM awb_tool_actions WHERE app_id=?`,
			`DELETE FROM awb_schedule_links WHERE task_id IN (SELECT id FROM scheduled_tasks WHERE app_id=?)`,
			`DELETE FROM scheduled_task_runs WHERE task_id IN (SELECT id FROM scheduled_tasks WHERE app_id=?)`,
			`DELETE FROM awb_task_bindings WHERE task_id IN (SELECT id FROM scheduled_tasks WHERE app_id=?)`,
			`DELETE FROM scheduled_tasks WHERE app_id=?`,
			`DELETE FROM chat_groups WHERE id=?`,
			`DELETE FROM apps WHERE id=?`,
		} {
			value := appID
			if statement == `DELETE FROM chat_groups WHERE id=?` {
				value = channelID
			}
			if _, cleanupErr := store.DB.ExecContext(cleanup, statement, value); cleanupErr != nil {
				t.Errorf("synthetic schedule cleanup failed")
			}
		}
	}()

	now := time.Date(2026, 12, 14, 5, 0, 30, 0, time.UTC)
	repository := Repository{DB: store.DB, Now: func() time.Time { return now }}
	service := Service{Repository: repository, Protector: testProtector{}}
	owner := Owner{AppID: appID, ChatGroupID: channelID, OpenID: "synthetic-owner"}
	route := ToolRoute{Owner: owner, ChannelKey: channelID, SessionID: "synthetic-session", RunID: "synthetic-run", Binding: Binding{Profile: domain.Profile{ID: "fixture", Engine: "codex"}, WorkspaceDir: t.TempDir(), Catalog: toolcatalog.ScheduleVersion, OSIdentity: "synthetic-user"}}
	create, err := service.Execute(ctx, route, toolcatalog.ToolCall{CallID: "create", Tool: toolcatalog.ScheduleToolCreate, Arguments: json.RawMessage(`{"kind":"prompt","cron_expression":"* * * * *","timezone":"UTC","prompt":"independent fixture","silent":true}`)})
	if err != nil || !create.Success {
		t.Fatalf("create=%+v err=%v", create, err)
	}
	var task Task
	if json.Unmarshal([]byte(create.ContentItems[0].Text), &task) != nil || task.ID == "" || task.Version != 1 {
		t.Fatalf("create payload=%s", create.ContentItems[0].Text)
	}
	list, err := service.Execute(ctx, route, toolcatalog.ToolCall{CallID: "list", Tool: toolcatalog.ScheduleToolListOwn, Arguments: json.RawMessage(`{"page_size":10}`)})
	if err != nil || !list.Success || !containsTaskID(list.ContentItems[0].Text, task.ID) {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	otherRoute := route
	otherRoute.Owner.OpenID = "synthetic-other-owner"
	other, err := service.Execute(ctx, otherRoute, toolcatalog.ToolCall{CallID: "list-other", Tool: toolcatalog.ScheduleToolListOwn, Arguments: json.RawMessage(`{"page_size":10}`)})
	if err != nil || !other.Success || taskCount(other.ContentItems[0].Text) != 0 {
		t.Fatalf("cross-owner list=%+v err=%v", other, err)
	}
	updatedPayload := `{"task_id":"` + task.ID + `","expected_version":1,"payload":"updated fixture"}`
	updated, err := service.Execute(ctx, route, toolcatalog.ToolCall{CallID: "update", Tool: toolcatalog.ScheduleToolUpdate, Arguments: json.RawMessage(updatedPayload)})
	if err != nil || !updated.Success || json.Unmarshal([]byte(updated.ContentItems[0].Text), &task) != nil || task.Version != 2 {
		t.Fatalf("update=%+v err=%v", updated, err)
	}
	due, err := repository.ListDue(ctx, task.NextRunAt.Add(time.Second), 10)
	if err != nil || len(due) != 1 || due[0].ID != task.ID || !due[0].NextRunAt.Equal(task.NextRunAt) {
		t.Fatalf("due=%+v err=%v", due, err)
	}
	// Two schedulers observing one version/slot must publish only one run.
	start := make(chan struct{})
	results := make(chan struct {
		run ClaimedRun
		err error
	}, 2)
	for range 2 {
		go func() {
			<-start
			run, err := repository.ClaimDue(ctx, DueClaim{TaskID: task.ID, ObservedVersion: task.Version, ObservedSlot: task.NextRunAt, Now: task.NextRunAt.Add(time.Second)})
			results <- struct {
				run ClaimedRun
				err error
			}{run, err}
		}()
	}
	close(start)
	var claimed ClaimedRun
	winners := 0
	for range 2 {
		result := <-results
		if result.err == nil {
			claimed = result.run
			winners++
		} else if !errors.Is(result.err, ErrClaimConflict) {
			t.Fatalf("concurrent claim: %v", result.err)
		}
	}
	var slots int
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM scheduled_task_runs WHERE task_id=?`, task.ID).Scan(&slots); err != nil {
		t.Fatal(err)
	}
	if winners != 1 || slots != 1 || claimed.ID == "" || claimed.Binding.Profile.ID != "fixture" {
		t.Fatalf("winners=%d slots=%d claimed=%+v", winners, slots, claimed)
	}
	if err := store.QueueScheduledClaim(ctx, claimed.ID, claimed.ClaimToken); err != nil {
		t.Fatalf("real MySQL queue publication failed: %v", err)
	}
	if err := repository.Complete(ctx, claimed.ID, claimed.ClaimToken, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
}

func containsTaskID(raw, id string) bool {
	var page struct {
		Tasks []Task `json:"tasks"`
	}
	if json.Unmarshal([]byte(raw), &page) != nil {
		return false
	}
	return len(page.Tasks) == 1 && page.Tasks[0].ID == id
}

func taskCount(raw string) int {
	var page struct {
		Tasks []Task `json:"tasks"`
	}
	if json.Unmarshal([]byte(raw), &page) != nil {
		return -1
	}
	return len(page.Tasks)
}
