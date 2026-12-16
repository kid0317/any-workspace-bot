package feishuaction

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type cachedReplay struct{ result storage.CompletedAction }

func (c cachedReplay) GetCompletedAction(context.Context, string, string, string, string) (storage.CompletedAction, bool, error) {
	return c.result, true, nil
}

func TestSameCallReplaysEncryptedResultAndRejectsDifferentArguments(t *testing.T) {
	protector, err := NewResultProtector([]KeyConfig{{Version: 1, Key: bytes.Repeat([]byte{7}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	call := toolcatalog.ToolCall{SessionID: "session", RunID: "run", CallID: "call", Tool: toolcatalog.FeishuToolMessageSendCurrentChannel, Arguments: []byte(`{"text":"original"}`)}
	sealed, version, err := protector.Seal("app", call.SessionID, call.RunID, call.CallID, call.Tool, []byte(`{"outcome":"sent","message_id":"original-message"}`))
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeClient{}
	ledger := &terminalLedger{}
	service := Service{Clients: map[string]Client{"app": client}, Ledger: ledger, Protector: protector, ReplayLedger: cachedReplay{result: storage.CompletedAction{Tool: call.Tool, ArgumentsDigest: fmt.Sprintf("%x", sha256.Sum256(call.Arguments)), ResultEnc: sealed, ResultKeyVersion: version, State: storage.ActionSucceeded}}}
	route := Route{AppID: "app", Reply: domain.ReplyTarget{ID: "chat", Type: "chat_id"}}
	result, err := service.Execute(context.Background(), route, call)
	if err != nil || !result.Success || len(result.ContentItems) != 1 || result.ContentItems[0].Text != `{"outcome":"sent","message_id":"original-message"}` {
		t.Fatal(result, err)
	}
	call.Arguments = []byte(`{"text":"different"}`)
	result, err = service.Execute(context.Background(), route, call)
	if err != nil || result.Success || client.calls != 0 || ledger.claimed != 0 {
		t.Fatal(result, err, client.calls, ledger.claimed)
	}
}

func TestInterruptedActionWithoutResultIsNotExecutedAgain(t *testing.T) {
	protector, err := NewResultProtector([]KeyConfig{{Version: 1, Key: bytes.Repeat([]byte{7}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	call := toolcatalog.ToolCall{SessionID: "session", RunID: "run", CallID: "call", Tool: toolcatalog.FeishuToolMessageSendCurrentChannel, Arguments: []byte(`{"text":"original"}`)}
	client := &fakeClient{}
	ledger := &terminalLedger{}
	service := Service{Clients: map[string]Client{"app": client}, Ledger: ledger, Protector: protector, ReplayLedger: cachedReplay{result: storage.CompletedAction{Tool: call.Tool, ArgumentsDigest: fmt.Sprintf("%x", sha256.Sum256(call.Arguments)), State: storage.ActionUnknown}}}
	result, err := service.Execute(context.Background(), Route{AppID: "app", Reply: domain.ReplyTarget{ID: "chat", Type: "chat_id"}}, call)
	if err != nil || result.Success || client.calls != 0 || ledger.claimed != 0 {
		t.Fatal(result, err, client.calls, ledger.claimed)
	}
}
