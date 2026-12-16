package feishuaction

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

func TestCreatedDocumentIDSurvivesCanonicalURLResolutionFailure(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "report.md"), []byte("# Report\n"), 0600); err != nil {
		t.Fatal(err)
	}
	client := &fakeClient{docOutcome: domain.DocumentOutcome{DocumentID: "created-doc", URLResolutionOutcome: "failed", ContentWritten: true, AnnouncementOutcome: "url_unavailable", OwnerTransferred: true, OwnerTransferOutcome: "transferred", AppEditRetained: true, AppShareRetained: true, PermissionCheckOutcome: "read_back"}}
	service := Service{Clients: map[string]Client{"app-1": client}}
	result, err := service.Execute(context.Background(), Route{AppID: "app-1", OwnerOpenID: "ou-sender", WorkspaceDir: workspace, Reply: domain.ReplyTarget{ID: "oc-current", Type: "chat_id"}}, toolcatalog.ToolCall{Tool: toolcatalog.FeishuToolDocCreateAndAnnounce, Arguments: []byte(`{"markdown_ref":"report.md"}`)})
	if err != nil || !result.Success || len(result.ContentItems) != 1 {
		t.Fatal(result, err)
	}
	var payload map[string]any
	if err = json.Unmarshal([]byte(result.ContentItems[0].Text), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["document_id"] != "created-doc" || payload["url"] != "" || payload["url_resolution_outcome"] != "failed" || payload["outcome"] != "partial" || payload["announcement_outcome"] != "url_unavailable" || payload["content_written"] != true || payload["owner_transferred"] != true || client.docs != 1 {
		t.Fatalf("created document was lost, misreported, or recreated: payload=%#v create_calls=%d", payload, client.docs)
	}
}
