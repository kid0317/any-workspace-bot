package application_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/conversation"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"github.com/kid0317/any-workspace-bot/internal/worker"
)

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
		return worker.New(db, conversation.New(db, g), g, func(domain.App) output.Client { return api }, worker.Options{}, nil)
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
}
