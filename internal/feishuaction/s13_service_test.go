package feishuaction

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type fakeS13Client struct {
	fakeClient
	requests []domain.DocumentActionRequest
}

func (f *fakeS13Client) ExecuteDocumentAction(_ context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	f.requests = append(f.requests, request)
	if request.Tool == toolcatalog.FeishuToolDocExportStart {
		return json.RawMessage(`{"export_ticket":"internal-ticket","status":"pending","next_action":{"tool":"feishu.doc_export_get","arguments":{"export_ticket":"internal-ticket"}}}`), nil
	}
	if request.Tool == toolcatalog.FeishuToolDocExportGet {
		return json.RawMessage(`{"status":"completed"}`), nil
	}
	if request.Preview {
		return json.RawMessage(`{"before":{"access_mode":"closed"},"after":{"access_mode":"anyone_editable"}}`), nil
	}
	if request.File != nil {
		payload, _ := os.ReadFile(request.File.Name())
		return json.RawMessage(`{"stage":"read_back","bytes":` + string(mustJSON(payload)) + `}`), nil
	}
	return json.RawMessage(`{"document_id":"` + request.DocumentID + `","applied":` + boolJSON(request.Apply) + `}`), nil
}

func TestS13ServiceRoutesDocumentReadThroughExistingClientAndRoute(t *testing.T) {
	client := &fakeS13Client{}
	service := Service{Clients: map[string]Client{"app-1": client}}
	result, err := service.Execute(context.Background(), s13Route(), toolcatalog.ToolCall{SessionID: "thread-1", RunID: "turn-1", CallID: "call-1", Tool: toolcatalog.FeishuToolDocInfoGet, Arguments: json.RawMessage(`{"document_url":"https://example.feishu.cn/docx/EYD9dU6nRo1qG9xVLpmcsnLunye"}`)})
	if err != nil || !result.Success || len(client.requests) != 1 {
		t.Fatalf("result=%#v err=%v requests=%#v", result, err, client.requests)
	}
	request := client.requests[0]
	if request.Tool != toolcatalog.FeishuToolDocInfoGet || request.DocumentID != "EYD9dU6nRo1qG9xVLpmcsnLunye" || request.ActorOpenID != "ou-sender" || request.ChannelKey != "p2p:ou-sender:app-1" || request.Preview || request.Apply {
		t.Fatalf("request=%#v", request)
	}
}

func TestS13MediaInsertReusesS05OrdinaryFileHandle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "picture.png")
	if err := os.WriteFile(path, []byte("image-payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := &fakeS13Client{}
	service := Service{Clients: map[string]Client{"app-1": client}, MaxFileBytes: 30_000_000}
	arguments, _ := json.Marshal(map[string]any{"document_url": "https://example.feishu.cn/docx/EYD9dU6nRo1qG9xVLpmcsnLunye", "expected_revision_id": 3, "placement": map[string]any{"where": "end", "parent_block_id": "root"}, "kind": "image", "file_path": path})
	result, err := service.Execute(context.Background(), s13Route(), toolcatalog.ToolCall{SessionID: "thread-1", RunID: "turn-1", CallID: "call-media", Tool: toolcatalog.FeishuToolDocMediaInsert, Arguments: arguments})
	if err != nil || !result.Success || len(client.requests) != 1 {
		t.Fatalf("result=%#v err=%v requests=%#v", result, err, client.requests)
	}
	request := client.requests[0]
	if request.File == nil || request.FileName != "picture.png" || request.FileSize != int64(len("image-payload")) {
		t.Fatalf("request file=%v name=%q size=%d", request.File, request.FileName, request.FileSize)
	}
}

func TestS13PublicAccessRequiresSameTurnPreviewToken(t *testing.T) {
	protector, err := NewResultProtector([]KeyConfig{{Version: 1, Key: bytes.Repeat([]byte{13}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeS13Client{}
	service := Service{Clients: map[string]Client{"app-1": client}, Protector: protector}
	previewArgs := json.RawMessage(`{"mode":"preview","document_url":"https://example.feishu.cn/docx/EYD9dU6nRo1qG9xVLpmcsnLunye","access_mode":"anyone_editable"}`)
	preview, err := service.Execute(context.Background(), s13Route(), toolcatalog.ToolCall{SessionID: "thread-1", RunID: "turn-1", CallID: "preview-1", Tool: toolcatalog.FeishuToolDocPublicAccessSet, Arguments: previewArgs})
	if err != nil || !preview.Success || len(client.requests) != 1 || !client.requests[0].Preview {
		t.Fatalf("preview=%#v err=%v requests=%#v", preview, err, client.requests)
	}
	var envelope struct {
		ConfirmationToken string `json:"confirmation_token"`
	}
	if err := json.Unmarshal([]byte(preview.ContentItems[0].Text), &envelope); err != nil || envelope.ConfirmationToken == "" {
		t.Fatalf("preview payload=%q err=%v", preview.ContentItems[0].Text, err)
	}
	applyArgs, _ := json.Marshal(map[string]string{"mode": "apply", "confirmation_token": envelope.ConfirmationToken})
	apply, err := service.Execute(context.Background(), s13Route(), toolcatalog.ToolCall{SessionID: "thread-1", RunID: "turn-1", CallID: "apply-1", Tool: toolcatalog.FeishuToolDocPublicAccessSet, Arguments: applyArgs})
	if err != nil || !apply.Success || len(client.requests) != 2 || !client.requests[1].Apply || len(client.requests[1].ExpectedBefore) == 0 {
		t.Fatalf("apply=%#v err=%v requests=%#v", apply, err, client.requests)
	}
	stolen, err := service.Execute(context.Background(), s13Route(), toolcatalog.ToolCall{SessionID: "thread-1", RunID: "turn-2", CallID: "apply-2", Tool: toolcatalog.FeishuToolDocPublicAccessSet, Arguments: applyArgs})
	if err != nil || stolen.Success || len(client.requests) != 2 {
		t.Fatalf("stolen=%#v err=%v requests=%#v", stolen, err, client.requests)
	}
}

func TestS13ExportTicketIsOpaqueRouteBoundAndContinuesAcrossTurns(t *testing.T) {
	protector, err := NewResultProtector([]KeyConfig{{Version: 1, Key: bytes.Repeat([]byte{14}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	client := &fakeS13Client{}
	service := Service{Clients: map[string]Client{"app-1": client}, Protector: protector}
	start, err := service.Execute(context.Background(), s13Route(), toolcatalog.ToolCall{SessionID: "thread-1", RunID: "turn-1", CallID: "export-start", Tool: toolcatalog.FeishuToolDocExportStart, Arguments: json.RawMessage(`{"document_url":"https://example.feishu.cn/docx/EYD9dU6nRo1qG9xVLpmcsnLunye","format":"pdf"}`)})
	if err != nil || !start.Success || len(client.requests) != 1 {
		t.Fatalf("start=%#v err=%v requests=%#v", start, err, client.requests)
	}
	var startResult struct {
		ExportTicket string `json:"export_ticket"`
		NextAction   struct {
			Arguments struct {
				ExportTicket string `json:"export_ticket"`
			} `json:"arguments"`
		} `json:"next_action"`
	}
	if err := json.Unmarshal([]byte(start.ContentItems[0].Text), &startResult); err != nil || startResult.ExportTicket == "" || startResult.ExportTicket == "internal-ticket" || startResult.NextAction.Arguments.ExportTicket != startResult.ExportTicket {
		t.Fatalf("start payload=%q decoded=%#v err=%v", start.ContentItems[0].Text, startResult, err)
	}
	getArgs, _ := json.Marshal(map[string]string{"export_ticket": startResult.ExportTicket})
	get, err := service.Execute(context.Background(), s13Route(), toolcatalog.ToolCall{SessionID: "thread-1", RunID: "turn-2", CallID: "export-get", Tool: toolcatalog.FeishuToolDocExportGet, Arguments: getArgs})
	if err != nil || !get.Success || len(client.requests) != 2 || !bytes.Contains(client.requests[1].Arguments, []byte("internal-ticket")) {
		t.Fatalf("get=%#v err=%v requests=%#v", get, err, client.requests)
	}
	stolen, err := service.Execute(context.Background(), s13Route(), toolcatalog.ToolCall{SessionID: "thread-2", RunID: "turn-2", CallID: "export-stolen", Tool: toolcatalog.FeishuToolDocExportGet, Arguments: getArgs})
	if err != nil || stolen.Success || len(client.requests) != 2 {
		t.Fatalf("stolen=%#v err=%v requests=%#v", stolen, err, client.requests)
	}
}

func s13Route() Route {
	return Route{AppID: "app-1", ChannelKey: "p2p:ou-sender:app-1", ChatGroupID: "group-1", OwnerOpenID: "ou-sender", Reply: domain.ReplyTarget{ID: "ou-sender", Type: "open_id"}}
}

func mustJSON(value any) []byte {
	encoded, _ := json.Marshal(value)
	return encoded
}

func boolJSON(value bool) string {
	if value {
		return "true"
	}
	return "false"
}
