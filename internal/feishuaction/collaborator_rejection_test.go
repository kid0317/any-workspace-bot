package feishuaction

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

func TestCollaboratorAlreadyExistsRemainsActionableThroughService(t *testing.T) {
	protector, err := NewResultProtector([]KeyConfig{{Version: 1, Key: bytes.Repeat([]byte{14}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	client := &rejectedReplyClient{err: fmt.Errorf("collaborator already exists: %w", domain.ErrDocumentRejected)}
	ledger := &terminalLedger{}
	service := Service{Clients: map[string]Client{"app-1": client}, Ledger: ledger, ResultLedger: ledger, Protector: protector}
	call := toolcatalog.ToolCall{SessionID: "session", RunID: "run", CallID: "call", Tool: toolcatalog.FeishuToolDocCollaboratorAdd, Arguments: []byte(`{"mode":"preview","document_url":"https://example.feishu.cn/docx/EYD9dU6nRo1qG9xVLpmcsnLunye","target":{"kind":"current_chat"},"perm":"view"}`)}
	result, err := service.Execute(context.Background(), s13Route(), call)
	if err != nil || result.Success || len(result.ContentItems) != 1 || !strings.Contains(result.ContentItems[0].Text, "collaborator already exists") || len(ledger.finalized) != 1 || ledger.finalized[0].State != storage.ActionRejected || client.attempts != 1 {
		t.Fatalf("fixed rejection became generic: result=%#v err=%v records=%d attempts=%d", result, err, len(ledger.finalized), client.attempts)
	}
}
