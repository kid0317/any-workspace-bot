package feishuaction

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type pendingExportClient struct {
	fakeS13Client
	gets int
}

func (c *pendingExportClient) ExecuteDocumentAction(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	if request.Tool != toolcatalog.FeishuToolDocExportGet {
		return c.fakeS13Client.ExecuteDocumentAction(ctx, request)
	}
	c.requests = append(c.requests, request)
	c.gets++
	if c.gets == 1 {
		return []byte(`{"export_ticket":"internal-ticket","status":"pending","next_action":{"tool":"feishu.doc_export_get","arguments":{"export_ticket":"internal-ticket"}}}`), nil
	}
	return []byte(`{"export_ticket":"internal-ticket","status":"completed","file":{"path":"/tmp/fixture-export.pdf"}}`), nil
}

func TestExportPendingNextActionRetainsOpaqueTicketAcrossRuns(t *testing.T) {
	protector, err := NewResultProtector([]KeyConfig{{Version: 1, Key: bytes.Repeat([]byte{14}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	client := &pendingExportClient{}
	service := Service{Clients: map[string]Client{"app-1": client}, Protector: protector}
	run := func(runID, tool string, args json.RawMessage) string {
		t.Helper()
		result, err := service.Execute(context.Background(), s13Route(), toolcatalog.ToolCall{SessionID: "session", RunID: runID, CallID: runID, Tool: tool, Arguments: args})
		if err != nil || !result.Success || len(result.ContentItems) != 1 {
			t.Fatal(result, err)
		}
		return result.ContentItems[0].Text
	}
	var start struct {
		ExportTicket string `json:"export_ticket"`
	}
	if err = json.Unmarshal([]byte(run("run-1", toolcatalog.FeishuToolDocExportStart, []byte(`{"document_url":"https://example.feishu.cn/docx/EYD9dU6nRo1qG9xVLpmcsnLunye","format":"pdf"}`))), &start); err != nil || start.ExportTicket == "" {
		t.Fatal(start, err)
	}
	getArgs, _ := json.Marshal(map[string]string{"export_ticket": start.ExportTicket})
	pendingText := run("run-2", toolcatalog.FeishuToolDocExportGet, getArgs)
	var pending struct {
		ExportTicket string `json:"export_ticket"`
		NextAction   struct {
			Arguments json.RawMessage `json:"arguments"`
		} `json:"next_action"`
	}
	if err = json.Unmarshal([]byte(pendingText), &pending); err != nil || pending.ExportTicket != start.ExportTicket || strings.Contains(pendingText, "internal-ticket") {
		t.Fatalf("pending exposed or replaced the opaque ticket: %s err=%v", pendingText, err)
	}
	completedText := run("run-3", toolcatalog.FeishuToolDocExportGet, pending.NextAction.Arguments)
	var completedMap map[string]any
	if err = json.Unmarshal([]byte(completedText), &completedMap); err != nil {
		t.Fatal(err)
	}
	if completedMap["export_ticket"] != start.ExportTicket || completedMap["status"] != "completed" || strings.Contains(completedText, "internal-ticket") || client.gets != 2 || len(client.requests) != 3 {
		t.Fatalf("continuation failed: %s requests=%d gets=%d", completedText, len(client.requests), client.gets)
	}
}
