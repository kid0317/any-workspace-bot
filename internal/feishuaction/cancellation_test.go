package feishuaction

import (
	"bytes"
	"context"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type cancellationLedger struct{ terminalLedger }

func (l *cancellationLedger) CompleteAction(ctx context.Context, result storage.ActionResult) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.finalized = append(l.finalized, result)
	return nil
}

type cancelAfterWriteClient struct {
	fakeClient
	cancel context.CancelFunc
}

func (c *cancelAfterWriteClient) SendCurrentText(context.Context, domain.ReplyTarget, string) (string, error) {
	c.cancel()
	return "message-created", nil
}

func TestCancellationAfterExternalWriteStillRecordsKnownResult(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	protector, err := NewResultProtector([]KeyConfig{{Version: 1, Key: bytes.Repeat([]byte{1}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	ledger := &cancellationLedger{}
	service := Service{Clients: map[string]Client{"app": &cancelAfterWriteClient{cancel: cancel}}, Ledger: ledger, ResultLedger: ledger, Protector: protector}
	result, err := service.Execute(ctx, Route{AppID: "app", Reply: domain.ReplyTarget{ID: "chat", Type: "chat_id"}}, toolcatalog.ToolCall{SessionID: "session", RunID: "run", CallID: "call", Tool: toolcatalog.FeishuToolMessageSendCurrentChannel, Arguments: []byte(`{"text":"payload"}`)})
	if err != nil || !result.Success || len(ledger.finalized) != 1 || ledger.finalized[0].State != storage.ActionSucceeded {
		t.Fatalf("known write result was lost after cancel: result=%#v err=%v records=%#v", result, err, ledger.finalized)
	}
}
