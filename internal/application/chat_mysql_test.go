package application_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/conversation"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/feishuaction"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"github.com/kid0317/any-workspace-bot/internal/schedule"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
	"github.com/kid0317/any-workspace-bot/internal/worker"
)

type mysqlScriptRunner struct{ executor schedule.ScriptExecutor }

func (r mysqlScriptRunner) Run(ctx context.Context, invocation domain.ScheduledInvocation) (domain.ScriptResult, error) {
	return r.executor.Execute(ctx, invocation.WorkspaceDir, invocation.OSIdentity, invocation.Payload)
}

type recordedAPI struct {
	mu    sync.Mutex
	texts []string
	cards map[string]string
}

func (a *recordedAPI) SendText(_ context.Context, _, text string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.texts = append(a.texts, text)
	return fmt.Sprint("text-", len(a.texts)), nil
}
func (a *recordedAPI) CreateCard(_ context.Context, _, body string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := fmt.Sprint("card-", len(a.cards)+1)
	a.cards[id] = body
	return id, nil
}
func (a *recordedAPI) PatchCard(_ context.Context, id, body string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cards[id] = body
	return nil
}

// This joins the real Repository, conversation, Gateway, Mock and Worker.
// Transport is fake here; actual SDK HTTP/WS and real API smoke are separate.
func TestS02MySQLProductFlow(t *testing.T) {
	if os.Getenv("ANYBOT_MYSQL_INTEGRATION") != "1" {
		t.Skip("explicit MySQL opt-in required")
	}
	cfg, err := config.Load(os.Getenv("ANYBOT_INTEGRATION_CONFIG"), os.Getenv("ANYBOT_INTEGRATION_ENV_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := storage.Open(ctx, cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.VerifySchema(ctx); err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprint("s02-flow-", time.Now().UnixNano())
	app := domain.App{ID: id, Name: id, FeishuAppID: "cli_" + id, FeishuAppSecret: "synthetic", WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Model: "unused", ReasoningEffort: "high", GroupMessageTriggerMode: "all"}
	if _, err = db.ImportApp(ctx, app); err != nil {
		t.Fatal(err)
	}
	defer func() {
		c, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		for _, q := range []string{
			"DELETE d FROM awb_delivery_slots d JOIN awb_runs r ON r.id=d.run_id WHERE r.app_id=?",
			"DELETE l FROM awb_schedule_links l JOIN scheduled_tasks t ON t.id=l.task_id WHERE t.app_id=?",
			"DELETE b FROM awb_task_bindings b JOIN scheduled_tasks t ON t.id=b.task_id WHERE t.app_id=?",
			"DELETE r FROM scheduled_task_runs r JOIN scheduled_tasks t ON t.id=r.task_id WHERE t.app_id=?",
			"DELETE FROM scheduled_tasks WHERE app_id=?",
			"DELETE FROM awb_tool_actions WHERE app_id=?",
			"DELETE FROM awb_runs WHERE app_id=?", "DELETE FROM awb_sessions WHERE app_id=?", "DELETE FROM awb_receipts WHERE app_id=?",
			"DELETE m FROM messages m JOIN chat_groups c ON c.id=m.chat_group_id WHERE c.app_id=?",
			"DELETE FROM chat_groups WHERE app_id=?", "DELETE FROM apps WHERE id=?",
		} {
			if _, e := db.DB.ExecContext(c, q, id); e != nil {
				t.Error("synthetic cleanup failed", e)
			}
		}
	}()
	// Only the runtime snapshot is enabled; this synthetic App is never exposed
	// to a running server's ListApps receiver construction.
	app.Enabled = true
	api := &recordedAPI{cards: map[string]string{}}
	newManager := func() *worker.Manager {
		g := enginegateway.New(enginegateway.NewMock(time.Millisecond))
		return worker.New(db, conversation.New(db, g), g, func(domain.App) output.Client { return api }, worker.Options{Scripts: mysqlScriptRunner{executor: schedule.ScriptExecutor{Timeout: 2 * time.Second, OutputRoot: t.TempDir()}}}, nil)
	}
	m := newManager()
	defer func() { _ = m.Stop(context.Background()) }()
	accept := func(msg, text string) {
		t.Helper()
		if e := m.Accept(ctx, app, domain.Input{AppID: id, ChatID: "synthetic-chat", ChatType: "p2p", MessageID: msg, SenderID: "sender-not-chat", Kind: "text", Text: text}); e != nil {
			t.Fatal(e)
		}
	}
	channel := func() string {
		t.Helper()
		var key string
		if e := db.DB.QueryRowContext(ctx, "SELECT id FROM chat_groups WHERE app_id=? AND chat_id='synthetic-chat'", id).Scan(&key); e != nil {
			t.Fatal(e)
		}
		return key
	}
	waitRun := func(marker string) *domain.Run {
		t.Helper()
		for ctx.Err() == nil {
			r, e := db.RecentRun(ctx, channel())
			if e != nil {
				t.Fatal(e)
			}
			if r != nil && r.State == "succeeded" && strings.Contains(r.FinalText, marker) && r.DeliveryState == "sent" {
				return r
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("product flow did not finish", ctx.Err())
		return nil
	}
	accept("first", "marker-A")
	first := waitRun("marker-A")
	binding, err := db.ActiveSession(ctx, channel())
	if err != nil || binding == nil {
		t.Fatal("no active session", err)
	}
	if err = m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	m = newManager()
	accept("second", "marker-B")
	second := waitRun("marker-B")
	if second.SessionID != first.SessionID || !strings.Contains(second.FinalText, "marker-A") {
		t.Fatal("persisted context was not resumed")
	}
	accept("new-command", "/new")
	for ctx.Err() == nil {
		b, e := db.ActiveSession(ctx, channel())
		if e != nil {
			t.Fatal(e)
		}
		if b == nil && m.Snapshot().Stopping == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	accept("third", "marker-C")
	third := waitRun("marker-C")
	if third.SessionID == binding.ID || !strings.Contains(third.FinalText, "上一轮：无") {
		t.Fatal("new conversation retained old context")
	}
	accept("goal-todo", "/goal")
	var count int
	if err = db.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM awb_runs WHERE app_id=?", id).Scan(&count); err != nil || count != 3 {
		t.Fatal("Goal TODO unexpectedly created a Run", count, err)
	}
	app.WorkspaceMode = "companion"
	if err = m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	m = newManager()
	accept("fourth", "marker-D")
	fourth := waitRun("marker-D")
	var slots int
	if err = db.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM awb_delivery_slots WHERE run_id=? AND kind='companion' AND state='sent'", fourth.ID).Scan(&slots); err != nil || slots != 2 {
		t.Fatal("companion segments missing", slots, err)
	}
	if err = m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	// A real short shell task joins MySQL claim -> Worker -> ScriptExecutor ->
	// terminal persistence. Only delivery is fake; this never opens a Receiver.
	identity, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	repository := schedule.Repository{DB: db.DB}
	binding, err = db.ActiveSession(ctx, channel())
	if err != nil || binding == nil {
		t.Fatal("interactive binding unavailable", err)
	}
	protector, err := feishuaction.NewResultProtector([]feishuaction.KeyConfig{{Version: 1, Key: []byte(strings.Repeat("k", 32))}})
	if err != nil {
		t.Fatal(err)
	}
	service := schedule.Service{Repository: repository, Protector: protector, ScriptsEnabled: true}
	created, err := service.Execute(ctx, schedule.ToolRoute{Owner: schedule.Owner{AppID: id, ChatGroupID: channel(), OpenID: "sender-not-chat"}, ChannelKey: channel(), SessionID: binding.ID, RunID: fourth.ID, Binding: schedule.Binding{Profile: binding.Profile, WorkspaceDir: app.WorkspaceDir, Catalog: binding.Profile.ToolCatalog, OSIdentity: identity.Username}}, toolcatalog.ToolCall{CallID: "script-create", Tool: toolcatalog.ScheduleToolCreate, Arguments: json.RawMessage(`{"kind":"script","cron_expression":"* * * * *","timezone":"UTC","command":"printf script-proof; printf stderr-proof >&2","silent":true}`)})
	if err != nil || !created.Success || len(created.ContentItems) == 0 {
		t.Fatalf("script create=%+v err=%v", created, err)
	}
	var task schedule.Task
	if err = json.Unmarshal([]byte(created.ContentItems[0].Text), &task); err != nil {
		t.Fatal(err)
	}
	// This opt-in fixture is an isolated database. Enable its synthetic row only
	// for the real repository's claim check; there is no live service watching it.
	if _, err = db.DB.ExecContext(ctx, "UPDATE apps SET enabled=TRUE WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	claim, err := repository.ClaimDue(ctx, schedule.DueClaim{TaskID: task.ID, ObservedVersion: task.Version, ObservedSlot: task.NextRunAt, Now: task.NextRunAt.Add(time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	m = newManager()
	if err = m.AcceptScheduled(ctx, app, domain.ScheduledInvocation{ID: claim.ID, TaskID: claim.TaskID, ClaimToken: claim.ClaimToken, Kind: "script", Payload: claim.Payload, Silent: true, ScheduledFor: claim.ScheduledFor, AppID: id, ChannelID: channel(), ChatID: "synthetic-chat", ChatType: "p2p", OwnerOpenID: "sender-not-chat", WorkspaceDir: app.WorkspaceDir, OSIdentity: identity.Username, Profile: claim.Binding.Profile}); err != nil {
		t.Fatal(err)
	}
	var scriptRun *domain.Run
	for ctx.Err() == nil {
		// Observe completion independently so a broken public RecentRun read
		// does not interrupt the real script before its terminal is persisted.
		var state, delivery string
		if err = db.DB.QueryRowContext(ctx, `SELECT r.state,r.delivery_state FROM awb_runs r JOIN awb_schedule_links l ON l.product_run_id=r.id WHERE l.scheduled_run_id=?`, claim.ID).Scan(&state, &delivery); err == nil && state == "succeeded" && delivery == "skipped_silent" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatal("script terminal not persisted", ctx.Err())
	}
	t.Log("real script executed; MySQL terminal succeeded with skipped_silent delivery")
	var persistedSession, persistedOutput string
	if err = db.DB.QueryRowContext(ctx, `SELECT COALESCE(r.session_id,''),r.final_text FROM awb_runs r JOIN awb_schedule_links l ON l.product_run_id=r.id WHERE l.scheduled_run_id=?`, claim.ID).Scan(&persistedSession, &persistedOutput); err != nil {
		t.Fatal(err)
	}
	if persistedSession != "" || !strings.Contains(persistedOutput, "script-proof") || !strings.Contains(persistedOutput, "stderr-proof") {
		t.Fatal("script did not preserve its real output or unexpectedly created a native session")
	}
	afterExecution, err := db.ActiveSession(ctx, channel())
	if err != nil || afterExecution == nil || afterExecution.ID != binding.ID {
		t.Fatal("script changed interactive binding", err)
	}
	t.Log("script stdout/stderr persisted, no native session created, interactive binding unchanged")
	scriptRun, err = db.RecentRun(ctx, channel())
	if err != nil {
		t.Fatal("completed Script must remain readable by /status RecentRun:", err)
	}
	if scriptRun == nil || scriptRun.ID == fourth.ID || scriptRun.SessionID != "" || !strings.Contains(scriptRun.FinalText, "script-proof") || !strings.Contains(scriptRun.FinalText, "stderr-proof") {
		t.Fatalf("real scheduled script incomplete: %+v", scriptRun)
	}
	afterScript, err := db.ActiveSession(ctx, channel())
	if err != nil || afterScript == nil || afterScript.ID != binding.ID {
		t.Fatal("script replaced interactive session", err)
	}
	if err = m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}
