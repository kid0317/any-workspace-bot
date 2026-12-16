package storage

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

// Migration application stays with the operator; this test touches only its own
// synthetic rows and never invokes global startup recovery on a live service.
func TestS04MySQLActionClaimReplayAndScope(t *testing.T) {
	if os.Getenv("ANYBOT_MYSQL_INTEGRATION") != "1" {
		t.Skip("explicit development database opt-in required")
	}
	cfg, err := config.Load(os.Getenv("ANYBOT_INTEGRATION_CONFIG"), os.Getenv("ANYBOT_INTEGRATION_ENV_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := Open(ctx, cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.VerifySchema(ctx); err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("s04-actions-%d", time.Now().UnixNano())
	app := domain.App{ID: id, Name: id, FeishuAppID: "cli_" + id, FeishuAppSecret: "synthetic", WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Model: "unused", ReasoningEffort: "high", GroupMessageTriggerMode: "all"}
	if _, err = s.ImportApp(ctx, app); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, q := range []string{"DELETE FROM awb_tool_actions WHERE app_id=?", "DELETE FROM awb_receipts WHERE app_id=?", "DELETE m FROM messages m JOIN chat_groups c ON c.id=m.chat_group_id WHERE c.app_id=?", "DELETE FROM chat_groups WHERE app_id=?", "DELETE FROM apps WHERE id=?"} {
			if _, e := s.DB.ExecContext(context.Background(), q, id); e != nil {
				t.Error("fixture cleanup failed")
			}
		}
	}()
	in, _, err := s.Ingest(ctx, domain.Input{AppID: id, ChatType: "group", ChatID: "fixture-chat", SenderID: "fixture-sender", MessageID: "fixture-message", Text: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	call := ActionCall{ID: chatID(), AppID: id, ChannelKey: "group:fixture-chat", ChatGroupID: in.ChannelID, SessionID: chatID(), RunID: chatID(), CallID: "call", Tool: "feishu.doc_read", ArgumentsDigest: fmt.Sprintf("%064d", 1)}
	claim, err := s.ClaimAction(ctx, call)
	if err != nil || claim != ActionClaimed {
		t.Fatal(claim, err)
	}
	claim, err = s.ClaimAction(ctx, call)
	if err != nil || claim != ActionConflict {
		t.Fatal(claim, err)
	}
	for _, want := range []bool{true, false} {
		got, err := s.StartAction(ctx, id, call.SessionID, call.RunID, call.CallID)
		if err != nil || got != want {
			t.Fatal(got, want, err)
		}
	}
	result := ActionResult{AppID: id, SessionID: call.SessionID, RunID: call.RunID, CallID: call.CallID, ResultEnc: []byte("encrypted-fixture"), ResultKeyVersion: 1, State: ActionSucceeded}
	if err = s.CompleteAction(ctx, result); err != nil {
		t.Fatal(err)
	}
	if err = s.CompleteAction(ctx, result); err == nil {
		t.Fatal("second completion overwrote terminal")
	}
	replay, found, err := s.GetCompletedAction(ctx, id, call.SessionID, call.RunID, call.CallID)
	if err != nil || !found || replay.Tool != call.Tool || replay.ArgumentsDigest != call.ArgumentsDigest || string(replay.ResultEnc) != "encrypted-fixture" {
		t.Fatal(replay, found, err)
	}
	_, found, err = s.GetCompletedAction(ctx, "different-app", call.SessionID, call.RunID, call.CallID)
	if err != nil || found {
		t.Fatal(found, err)
	}
}
