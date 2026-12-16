package feishuaction

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type rejectedReplyClient struct {
	fakeS13Client
	err      error
	attempts int
}

func TestKnownDocumentAPIRejectionIsDefiniteRatherThanUnknown(t *testing.T) {
	err := fmt.Errorf("create collaborator code=1069005: %w", domain.ErrDocumentRejected)
	if state := actionExternalFailureState(err); state != storage.ActionRejected {
		t.Fatalf("authoritative API rejection classified as %s", state)
	}
}

func (c *rejectedReplyClient) ExecuteDocumentAction(context.Context, domain.DocumentActionRequest) (json.RawMessage, error) {
	c.attempts++
	return nil, c.err
}

func TestCommentReplyUnsupportedSectionIsActionableAndRejected(t *testing.T) {
	for _, tc := range []struct {
		name, message, wantText string
		wantState               storage.ActionState
	}{
		{"unsupported-section", "this comment does not accept additional replies; whole-document comments created by doc_comment_create have this Feishu limitation, so create a new whole-document comment instead", "comment_section_unsupported: this comment does not support replies; use doc_comment_create to add a new whole-document comment instead", storage.ActionRejected},
		{"unknown-network", "network failed private-opaque-detail", "document action failed: external Feishu request did not complete", storage.ActionUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			protector, err := NewResultProtector([]KeyConfig{{Version: 1, Key: bytes.Repeat([]byte{14}, 32)}})
			if err != nil {
				t.Fatal(err)
			}
			client := &rejectedReplyClient{err: errors.New(tc.message)}
			ledger := &terminalLedger{}
			service := Service{Clients: map[string]Client{"app-1": client}, Ledger: ledger, ResultLedger: ledger, Protector: protector}
			call := toolcatalog.ToolCall{SessionID: "session", RunID: "run", CallID: "call", Tool: toolcatalog.FeishuToolDocCommentReply, Arguments: []byte(`{"document_url":"https://example.feishu.cn/docx/EYD9dU6nRo1qG9xVLpmcsnLunye","comment_id":"comment","content":"reply"}`)}
			result, err := service.Execute(context.Background(), s13Route(), call)
			var state storage.ActionState
			if len(ledger.finalized) == 1 {
				state = ledger.finalized[0].State
			}
			if err != nil || result.Success || len(result.ContentItems) != 1 || result.ContentItems[0].Text != tc.wantText || len(ledger.finalized) != 1 || state != tc.wantState || client.attempts != 1 {
				t.Fatalf("result=%#v err=%v state=%s records=%d attempts=%d", result, err, state, len(ledger.finalized), client.attempts)
			}
			if strings.Contains(result.ContentItems[0].Text, "private-opaque-detail") {
				t.Fatal("opaque API details exposed")
			}
		})
	}
}
