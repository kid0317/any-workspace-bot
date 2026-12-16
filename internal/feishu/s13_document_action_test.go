package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
	larkdocx "github.com/larksuite/oapi-sdk-go/v3/service/docx/v1"
)

var _ domain.DocumentActionClient = (*API)(nil)

type s13HTTPClient struct {
	requests      []*http.Request
	bodies        [][]byte
	publicPatched bool
	denyShare     bool
	replyDisabled bool
}

func (c *s13HTTPClient) Do(request *http.Request) (*http.Response, error) {
	c.requests = append(c.requests, request)
	if request.Body != nil {
		body, _ := io.ReadAll(request.Body)
		c.bodies = append(c.bodies, body)
		request.Body = io.NopCloser(bytes.NewReader(body))
	} else {
		c.bodies = append(c.bodies, nil)
	}
	body := `{"code":0,"msg":"success"}`
	switch {
	case strings.Contains(request.URL.Path, "tenant_access_token"):
		body = `{"code":0,"msg":"ok","tenant_access_token":"tenant-token","expire":7200}`
	case strings.HasSuffix(request.URL.Path, "/metas/batch_query"):
		body = `{"code":0,"data":{"metas":[{"doc_token":"docxToken123","doc_type":"docx","url":"https://tenant.example.feishu.cn/docx/docxToken123"}]}}`
	case request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/docx/v1/documents/docxToken123"):
		body = `{"code":0,"msg":"success","data":{"document":{"document_id":"docxToken123","revision_id":7,"title":"S13 canary"}}}`
	case request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/docx/v1/documents/docxToken123/blocks"):
		body = `{"code":0,"msg":"success","data":{"items":[{"block_id":"block-1","parent_id":"docxToken123","block_type":2,"text":{"elements":[]}}],"has_more":true,"page_token":"next-page"}}`
	case request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/members/auth"):
		body = `{"code":0,"msg":"success","data":{"auth_result":` + strconv.FormatBool(!c.denyShare) + `}}`
	case request.Method == http.MethodPost && strings.HasSuffix(request.URL.Path, "/drive/v1/files/docxToken123/comments"):
		body = `{"code":0,"msg":"success","data":{"comment_id":"comment-1"}}`
	case request.Method == http.MethodPost && strings.HasSuffix(request.URL.Path, "/drive/v1/files/docxToken123/comments/comment-1/replies"):
		if c.replyDisabled {
			body = `{"code":1069302,"msg":"parameter error"}`
		} else {
			body = `{"code":0,"msg":"success","data":{"reply_id":"reply-1"}}`
		}
	case request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/drive/v1/files/docxToken123/comments/comment-1"):
		body = `{"code":0,"msg":"success","data":{"comment_id":"comment-1","is_solved":false,"reply_list":{"replies":[{"reply_id":"reply-1"}]}}}`
	case request.Method == http.MethodPatch && strings.HasSuffix(request.URL.Path, "/docx/v1/documents/docxToken123/blocks/block-1"):
		body = `{"code":0,"msg":"success","data":{"block":{"block_id":"block-1","parent_id":"docxToken123","block_type":2,"text":{"elements":[{"text_run":{"content":"updated"}}]}},"document_revision_id":8}}`
	case request.Method == http.MethodPost && strings.HasSuffix(request.URL.Path, "/docx/v1/documents/docxToken123/blocks/docxToken123/children"):
		body = `{"code":0,"msg":"success","data":{"children":[{"block_id":"image-block-1","parent_id":"docxToken123","block_type":27,"image":{}}],"document_revision_id":8}}`
	case request.Method == http.MethodPost && strings.HasSuffix(request.URL.Path, "/drive/v1/medias/upload_all"):
		body = `{"code":0,"msg":"success","data":{"file_token":"media-token-1"}}`
	case request.Method == http.MethodPatch && strings.HasSuffix(request.URL.Path, "/docx/v1/documents/docxToken123/blocks/image-block-1"):
		body = `{"code":0,"msg":"success","data":{"block":{"block_id":"image-block-1","parent_id":"docxToken123","block_type":27,"image":{"token":"media-token-1"}},"document_revision_id":9}}`
	case request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/docx/v1/documents/docxToken123/blocks/image-block-1"):
		body = `{"code":0,"msg":"success","data":{"block":{"block_id":"image-block-1","parent_id":"docxToken123","block_type":27,"image":{"token":"media-token-1"}}}}`
	case request.Method == http.MethodPatch && strings.HasSuffix(request.URL.Path, "/drive/v1/permissions/docxToken123/public"):
		c.publicPatched = true
		body = `{"code":0,"msg":"success","data":{"permission_public":{"external_access":true,"link_share_entity":"anyone_editable"}}}`
	case request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/drive/v1/permissions/docxToken123/public"):
		mode := "closed"
		external := false
		if c.publicPatched {
			mode, external = "anyone_editable", true
		}
		body = `{"code":0,"msg":"success","data":{"permission_public":{"external_access":` + strconv.FormatBool(external) + `,"link_share_entity":"` + mode + `"}}}`
	}
	header := make(http.Header)
	header.Set("Content-Type", "application/json")
	return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
}

func TestS13MediaInsertCreatesUploadsPatchesAndReadsBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pixel.png")
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	if err := os.WriteFile(path, png, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	httpClient := &s13HTTPClient{}
	sender := newAPI(domain.App{FeishuAppID: uuid.NewString(), FeishuAppSecret: "fixture"}, "https://open.feishu.cn", httpClient)
	arguments := json.RawMessage(`{"document_url":"https://example.feishu.cn/docx/docxToken123","expected_revision_id":7,"placement":{"where":"end","parent_block_id":"docxToken123"},"kind":"image","file_path":"/tmp/pixel.png","caption":"pixel","align":"center","scale":0.5}`)
	result, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocMediaInsert, DocumentID: "docxToken123", Arguments: arguments, File: file, FileName: "pixel.png", FileSize: int64(len(png))})
	if err != nil || !strings.Contains(string(result), `"stage":"read_back"`) || !strings.Contains(string(result), `"media_block_id":"image-block-1"`) || !strings.Contains(string(result), `"media_token":"media-token-1"`) || !strings.Contains(string(result), `"revision_id":9`) {
		t.Fatalf("result=%s err=%v", result, err)
	}
	wantPaths := []string{"/children", "/upload_all", "/blocks/image-block-1", "/blocks/image-block-1"}
	for _, suffix := range wantPaths {
		found := false
		for _, request := range httpClient.requests {
			if strings.HasSuffix(request.URL.Path, suffix) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing request suffix %q in %#v", suffix, httpClient.requests)
		}
	}
	patchBody := ""
	for index, request := range httpClient.requests {
		if request.Method == http.MethodPatch && strings.HasSuffix(request.URL.Path, "/blocks/image-block-1") {
			patchBody = string(httpClient.bodies[index])
			break
		}
	}
	for _, want := range []string{`"align":2`, `"caption":{"content":"pixel"}`, `"scale":0.5`} {
		if !strings.Contains(patchBody, want) {
			t.Fatalf("image replacement body missing %s: %s", want, patchBody)
		}
	}
}

func TestS13EmptyFileBlockDefersDisplayMetadataUntilUpload(t *testing.T) {
	block := s13EmptyMediaBlock("file", "report.pdf", "preview")
	if block.File == nil || block.File.Name != nil || block.File.ViewType != nil || block.File.Token != nil {
		t.Fatalf("file block=%#v", block.File)
	}
}

func TestS13CreatedFileBlockUsesInnerFileIDFromViewWrapper(t *testing.T) {
	outer := larkdocx.NewBlockBuilder().BlockId("view-block").BlockType(33).Children([]string{"file-block"}).Build()
	blockID, err := s13CreatedMediaBlockID("file", outer)
	if err != nil || blockID != "file-block" {
		t.Fatalf("blockID=%q err=%v", blockID, err)
	}
	image := larkdocx.NewBlockBuilder().BlockId("image-block").BlockType(27).Build()
	blockID, err = s13CreatedMediaBlockID("image", image)
	if err != nil || blockID != "image-block" {
		t.Fatalf("blockID=%q err=%v", blockID, err)
	}
}

func TestS13DeletedBlocksReadBackRequiresEveryIDAbsent(t *testing.T) {
	parent := larkdocx.NewBlockBuilder().Children([]string{"keep", "removed-b"}).Build()
	if s13DeletedBlocksAbsent(parent, map[string]struct{}{"removed-a": {}, "removed-b": {}}) {
		t.Fatal("read-back accepted a block that is still present")
	}
	parent = larkdocx.NewBlockBuilder().Children([]string{"keep"}).Build()
	if !s13DeletedBlocksAbsent(parent, map[string]struct{}{"removed-a": {}, "removed-b": {}}) {
		t.Fatal("read-back rejected fully removed blocks")
	}
}

func TestS13TextReplaceRequiresAndReturnsExactRevision(t *testing.T) {
	httpClient := &s13HTTPClient{}
	sender := newAPI(domain.App{FeishuAppID: uuid.NewString(), FeishuAppSecret: "fixture"}, "https://open.feishu.cn", httpClient)
	arguments := json.RawMessage(`{"document_url":"https://example.feishu.cn/docx/docxToken123","block_id":"block-1","expected_revision_id":7,"text":"updated"}`)
	result, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocBlockTextReplace, DocumentID: "docxToken123", Arguments: arguments})
	if err != nil || !strings.Contains(string(result), `"revision_id":8`) || !strings.Contains(string(result), `"content":"updated"`) {
		t.Fatalf("result=%s err=%v", result, err)
	}
	foundPatch := false
	for _, request := range httpClient.requests {
		if request.Method == http.MethodPatch && strings.HasSuffix(request.URL.Path, "/blocks/block-1") && request.URL.Query().Get("document_revision_id") == "7" {
			foundPatch = true
		}
	}
	if !foundPatch {
		t.Fatalf("revision-pinned patch not found: %#v", httpClient.requests)
	}
}

func TestS13PublicAccessPreviewDoesNotWriteAndApplyReadsBack(t *testing.T) {
	httpClient := &s13HTTPClient{}
	sender := newAPI(domain.App{FeishuAppID: uuid.NewString(), FeishuAppSecret: "fixture"}, "https://open.feishu.cn", httpClient)
	arguments := json.RawMessage(`{"mode":"preview","document_url":"https://example.feishu.cn/docx/docxToken123","access_mode":"anyone_editable"}`)
	preview, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocPublicAccessSet, DocumentID: "docxToken123", Arguments: arguments, Preview: true})
	if err != nil || httpClient.publicPatched || !strings.Contains(string(preview), `"before"`) || !strings.Contains(string(preview), `"anyone_editable"`) {
		t.Fatalf("preview=%s patched=%t err=%v", preview, httpClient.publicPatched, err)
	}
	apply, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocPublicAccessSet, DocumentID: "docxToken123", Arguments: arguments, ExpectedBefore: preview, Apply: true})
	if err != nil || !httpClient.publicPatched || !strings.Contains(string(apply), `"link_share_entity":"anyone_editable"`) || !strings.Contains(string(apply), `"read_back":true`) {
		t.Fatalf("apply=%s patched=%t err=%v", apply, httpClient.publicPatched, err)
	}
}

func TestS13PublicAccessRejectsBeforePreviewWhenAppCannotShare(t *testing.T) {
	httpClient := &s13HTTPClient{denyShare: true}
	sender := newAPI(domain.App{FeishuAppID: uuid.NewString(), FeishuAppSecret: "fixture"}, "https://open.feishu.cn", httpClient)
	arguments := json.RawMessage(`{"mode":"preview","document_url":"https://example.feishu.cn/docx/docxToken123","access_mode":"anyone_editable"}`)
	_, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocPublicAccessSet, DocumentID: "docxToken123", Arguments: arguments, Preview: true})
	if err == nil || !strings.Contains(err.Error(), "share permission") || httpClient.publicPatched {
		t.Fatalf("err=%v patched=%t", err, httpClient.publicPatched)
	}
	var businessRequests []*http.Request
	for _, request := range httpClient.requests {
		if !strings.Contains(request.URL.Path, "tenant_access_token") {
			businessRequests = append(businessRequests, request)
		}
	}
	if len(businessRequests) != 1 || !strings.HasSuffix(businessRequests[0].URL.Path, "/members/auth") {
		t.Fatalf("requests=%#v", httpClient.requests)
	}
}

func TestS13PublicAccessApplyRejectsChangedPreviewState(t *testing.T) {
	httpClient := &s13HTTPClient{}
	sender := newAPI(domain.App{FeishuAppID: uuid.NewString(), FeishuAppSecret: "fixture"}, "https://open.feishu.cn", httpClient)
	arguments := json.RawMessage(`{"document_url":"https://example.feishu.cn/docx/docxToken123","access_mode":"anyone_editable"}`)
	expected := json.RawMessage(`{"before":{"external_access":true,"link_share_entity":"anyone_readable"}}`)
	_, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocPublicAccessSet, DocumentID: "docxToken123", Arguments: arguments, ExpectedBefore: expected, Apply: true})
	if err == nil || !strings.Contains(err.Error(), "changed since preview") || httpClient.publicPatched {
		t.Fatalf("err=%v patched=%t", err, httpClient.publicPatched)
	}
}

func TestS13BlockDeleteApplyRejectsChangedPreviewState(t *testing.T) {
	httpClient := &s13HTTPClient{}
	sender := newAPI(domain.App{FeishuAppID: uuid.NewString(), FeishuAppSecret: "fixture"}, "https://open.feishu.cn", httpClient)
	arguments := json.RawMessage(`{"document_url":"https://example.feishu.cn/docx/docxToken123","block_ids":["block-1"],"expected_revision_id":7}`)
	expected := json.RawMessage(`{"before":{"revision_id":7,"block_ids":["different-block"]}}`)
	_, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocBlocksDelete, DocumentID: "docxToken123", Arguments: arguments, ExpectedBefore: expected, Apply: true})
	if err == nil || !strings.Contains(err.Error(), "changed since preview") {
		t.Fatalf("err=%v", err)
	}
	for _, request := range httpClient.requests {
		if request.Method == http.MethodDelete {
			t.Fatalf("delete was sent after preview mismatch: %#v", httpClient.requests)
		}
	}
}

func TestS13CommentCreateAndReplyReadBackCreatedIDs(t *testing.T) {
	httpClient := &s13HTTPClient{}
	sender := newAPI(domain.App{FeishuAppID: uuid.NewString(), FeishuAppSecret: "fixture"}, "https://open.feishu.cn", httpClient)
	created, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocCommentCreate, DocumentID: "docxToken123", Arguments: json.RawMessage(`{"document_url":"https://example.feishu.cn/docx/docxToken123","content":"review"}`)})
	if err != nil || !strings.Contains(string(created), `"comment_id":"comment-1"`) || !strings.Contains(string(created), `"read_back":true`) {
		t.Fatalf("created=%s err=%v", created, err)
	}
	replied, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocCommentReply, DocumentID: "docxToken123", Arguments: json.RawMessage(`{"document_url":"https://example.feishu.cn/docx/docxToken123","comment_id":"comment-1","content":"done"}`)})
	if err != nil || !strings.Contains(string(replied), `"reply_id":"reply-1"`) || !strings.Contains(string(replied), `"read_back":true`) {
		t.Fatalf("replied=%s err=%v", replied, err)
	}
	getCount := 0
	for _, request := range httpClient.requests {
		if request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/comments/comment-1") {
			getCount++
		}
	}
	if getCount != 2 {
		t.Fatalf("comment read-back count=%d requests=%#v", getCount, httpClient.requests)
	}
}

func TestS13CommentReplyExplainsWholeDocumentReplyLimitation(t *testing.T) {
	httpClient := &s13HTTPClient{replyDisabled: true}
	sender := newAPI(domain.App{FeishuAppID: uuid.NewString(), FeishuAppSecret: "fixture"}, "https://open.feishu.cn", httpClient)
	result, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocCommentReply, DocumentID: "docxToken123", Arguments: json.RawMessage(`{"document_url":"https://example.feishu.cn/docx/docxToken123","comment_id":"comment-1","content":"done"}`)})
	if err == nil || result != nil || !strings.Contains(err.Error(), "does not accept additional replies") || !strings.Contains(err.Error(), "doc_comment_create") {
		t.Fatalf("result=%s err=%v", result, err)
	}
}

func TestS13AdapterDeclaresEveryCatalogTool(t *testing.T) {
	want := map[string]bool{}
	for _, tool := range toolcatalog.S13FeishuDynamicTools()[4:] {
		want["feishu."+tool.Name] = true
	}
	for _, tool := range s13SupportedDocumentTools() {
		delete(want, tool)
	}
	if len(want) != 0 {
		t.Fatalf("adapter missing catalog tools: %v", want)
	}
}

func TestS13ClientTokenIsStableAndWithinFeishuLimit(t *testing.T) {
	first := s13ClientToken("s13-insert-0-", []byte(`{"document":"one"}`))
	second := s13ClientToken("s13-insert-0-", []byte(`{"document":"one"}`))
	different := s13ClientToken("s13-insert-0-", []byte(`{"document":"two"}`))
	parsed, err := uuid.Parse(first)
	if first != second || first == different || len(first) > 64 || err != nil || parsed.Version() != 4 {
		t.Fatalf("first=%q second=%q different=%q", first, second, different)
	}
}

func TestS13StructuredUpdatesDecodeSnakeCaseAndSemanticStyleValues(t *testing.T) {
	tests := []struct {
		name      string
		tool      string
		arguments s13StructuredUpdateArguments
		assert    func(*testing.T, any)
	}{
		{
			name:      "style",
			tool:      toolcatalog.FeishuToolDocBlockStyleUpdate,
			arguments: s13StructuredUpdateArguments{Style: json.RawMessage(`{"code_language":"go","background_color":"light_blue","indentation_level":"one_level"}`)},
			assert: func(t *testing.T, value any) {
				update := value.(*larkdocx.UpdateBlockRequest)
				if update.UpdateTextStyle == nil || update.UpdateTextStyle.Style == nil || update.UpdateTextStyle.Style.Language == nil || *update.UpdateTextStyle.Style.Language != 22 || update.UpdateTextStyle.Style.BackgroundColor == nil || *update.UpdateTextStyle.Style.BackgroundColor != "LightBlueBackground" || update.UpdateTextStyle.Style.IndentationLevel == nil || *update.UpdateTextStyle.Style.IndentationLevel != "OneLevelIndent" {
					t.Fatalf("style update=%#v", update.UpdateTextStyle)
				}
			},
		},
		{
			name:      "table",
			tool:      toolcatalog.FeishuToolDocTableUpdate,
			arguments: s13StructuredUpdateArguments{Change: json.RawMessage(`{"operation":"update_properties","column_width":240,"column_index":3,"header_row":true,"header_column":true}`)},
			assert: func(t *testing.T, value any) {
				update := value.(*larkdocx.UpdateBlockRequest)
				property := update.UpdateTableProperty
				if property == nil || property.ColumnWidth == nil || *property.ColumnWidth != 240 || property.ColumnIndex == nil || *property.ColumnIndex != 3 || property.HeaderRow == nil || !*property.HeaderRow || property.HeaderColumn == nil || !*property.HeaderColumn {
					t.Fatalf("table property=%#v", property)
				}
			},
		},
		{
			name:      "grid",
			tool:      toolcatalog.FeishuToolDocGridUpdate,
			arguments: s13StructuredUpdateArguments{Change: json.RawMessage(`{"operation":"insert_column","position":"after","after_column":4}`)},
			assert: func(t *testing.T, value any) {
				update := value.(*larkdocx.UpdateBlockRequest)
				insert := update.InsertGridColumn
				if insert == nil || insert.ColumnIndex == nil || *insert.ColumnIndex != 5 {
					t.Fatalf("grid insert=%#v", insert)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			update, err := s13BuildStructuredUpdate(test.tool, test.arguments)
			if err != nil {
				t.Fatal(err)
			}
			test.assert(t, update)
		})
	}
}

func TestS13TablePropertyUpdateOnlySendsRequestedFields(t *testing.T) {
	update, err := s13BuildStructuredUpdate(toolcatalog.FeishuToolDocTableUpdate, s13StructuredUpdateArguments{Change: json.RawMessage(`{"operation":"update_properties","header_row":false}`)})
	if err != nil {
		t.Fatal(err)
	}
	property := update.UpdateTableProperty
	if property == nil || property.HeaderRow == nil || *property.HeaderRow || property.ColumnWidth != nil || property.ColumnIndex != nil || property.HeaderColumn != nil {
		t.Fatalf("table property must preserve omitted fields: %#v", property)
	}
}

func TestS13ExportTicketRejectsUnsafeInternalFields(t *testing.T) {
	for _, ticket := range []s13ExportTicket{
		{DocumentID: "doc", Ticket: "ticket", FileName: "../escape.pdf", Format: "pdf"},
		{DocumentID: "doc", Ticket: "ticket", FileName: "result.pdf", Format: "exe"},
	} {
		if _, err := s13DecodeExportTicket(s13EncodeExportTicket(ticket)); err == nil {
			t.Fatalf("unsafe ticket accepted: %#v", ticket)
		}
	}
}

func TestS13AdapterDispatchesEveryDeclaredTool(t *testing.T) {
	unsupported := []string{
		toolcatalog.FeishuToolDocContentInsert,
		toolcatalog.FeishuToolDocBlockStyleUpdate,
		toolcatalog.FeishuToolDocTableUpdate,
		toolcatalog.FeishuToolDocGridUpdate,
		toolcatalog.FeishuToolDocTaskUpdate,
		toolcatalog.FeishuToolDocBlocksDelete,
		toolcatalog.FeishuToolDocCommentsList,
		toolcatalog.FeishuToolDocCommentCreate,
		toolcatalog.FeishuToolDocCommentReply,
		toolcatalog.FeishuToolDocCommentResolve,
		toolcatalog.FeishuToolDocPermissionsGet,
		toolcatalog.FeishuToolDocCollaboratorsList,
		toolcatalog.FeishuToolDocCollaboratorAdd,
		toolcatalog.FeishuToolDocCollaboratorUpdate,
		toolcatalog.FeishuToolDocCollaboratorRemove,
		toolcatalog.FeishuToolDocExportStart,
		toolcatalog.FeishuToolDocExportGet,
	}
	sender := newAPI(domain.App{FeishuAppID: uuid.NewString(), FeishuAppSecret: "fixture"}, "https://open.feishu.cn", &s13HTTPClient{})
	for _, tool := range unsupported {
		t.Run(tool, func(t *testing.T) {
			_, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: tool, DocumentID: "docxToken123", Arguments: json.RawMessage(`{}`)})
			if err == nil || strings.Contains(err.Error(), "not implemented") {
				t.Fatalf("dispatch error=%v", err)
			}
		})
	}
}

func TestS13BlockListPinsRevisionAndReturnsExactContinuation(t *testing.T) {
	httpClient := &s13HTTPClient{}
	sender := newAPI(domain.App{FeishuAppID: uuid.NewString(), FeishuAppSecret: "fixture"}, "https://open.feishu.cn", httpClient)
	arguments := json.RawMessage(`{"document_url":"https://example.feishu.cn/docx/docxToken123","page_size":1}`)
	result, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocBlocksList, DocumentID: "docxToken123", Arguments: arguments})
	if err != nil {
		t.Fatal(err)
	}
	var output struct {
		RevisionID int `json:"revision_id"`
		Blocks     []struct {
			BlockID string `json:"block_id"`
		} `json:"blocks"`
		NextAction struct {
			Tool      string         `json:"tool"`
			Arguments map[string]any `json:"arguments"`
		} `json:"next_action"`
	}
	if err := json.Unmarshal(result, &output); err != nil || output.RevisionID != 7 || len(output.Blocks) != 1 || output.Blocks[0].BlockID != "block-1" || output.NextAction.Tool != toolcatalog.FeishuToolDocBlocksList || output.NextAction.Arguments["page_token"] != "next-page" || output.NextAction.Arguments["at_revision_id"] != float64(7) {
		t.Fatalf("result=%s output=%#v err=%v", result, output, err)
	}
	foundPinned := false
	for _, request := range httpClient.requests {
		if strings.HasSuffix(request.URL.Path, "/blocks") && request.URL.Query().Get("document_revision_id") == "7" {
			foundPinned = true
		}
	}
	if !foundPinned {
		t.Fatalf("block list did not pin revision: %#v", httpClient.requests)
	}
}

func TestS13DocumentInfoUsesDocxGetAndReturnsRevision(t *testing.T) {
	httpClient := &s13HTTPClient{}
	sender := newAPI(domain.App{FeishuAppID: uuid.NewString(), FeishuAppSecret: "fixture"}, "https://open.feishu.cn", httpClient)
	result, err := sender.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocInfoGet, DocumentID: "docxToken123", Arguments: json.RawMessage(`{"document_url":"https://example.feishu.cn/docx/docxToken123"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var output struct {
		CanonicalURL         string `json:"canonical_url"`
		URLResolutionOutcome string `json:"url_resolution_outcome"`
		Document             struct {
			DocumentID string `json:"document_id"`
			RevisionID int    `json:"revision_id"`
			Title      string `json:"title"`
		} `json:"document"`
	}
	if err := json.Unmarshal(result, &output); err != nil || output.Document.DocumentID != "docxToken123" || output.Document.RevisionID != 7 || output.Document.Title != "S13 canary" || output.CanonicalURL != "https://tenant.example.feishu.cn/docx/docxToken123" || output.URLResolutionOutcome != "resolved" {
		t.Fatalf("result=%s output=%#v err=%v", result, output, err)
	}
	apiCalls := 0
	for _, request := range httpClient.requests {
		if strings.Contains(request.URL.Path, "/docx/v1/documents/") {
			apiCalls++
		}
	}
	if apiCalls != 1 {
		t.Fatalf("api calls=%d requests=%d", apiCalls, len(httpClient.requests))
	}
}

func TestMalformedMediaAndBlockRevisionAreRejectedBeforeAPICalls(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "fixture-*.png")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.Write([]byte("\x89PNG\r\n\x1a\nfixture")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool string
		args json.RawMessage
		hint string
	}{
		{toolcatalog.FeishuToolDocMediaInsert, json.RawMessage(`{"document_url":"https://tenant.example.feishu.cn/docx/docxToken123","expected_revision_id":"3","placement":"{\"where\":\"end\",\"parent_block_id\":\"docxToken123\"}","kind":"image","scale":"1"}`), "expected_revision_id must be a JSON integer"},
		{toolcatalog.FeishuToolDocBlocksList, json.RawMessage(`{"document_url":"https://tenant.example.feishu.cn/docx/docxToken123","at_revision_id":"3","page_token":"fixture-next"}`), "at_revision_id"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(500) }))
			defer server.Close()
			api := newAPI(domain.App{FeishuAppID: tc.tool + server.URL, FeishuAppSecret: "fixture"}, server.URL, server.Client())
			_, err := api.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: tc.tool, DocumentID: "docxToken123", Arguments: tc.args, File: file, FileName: "fixture.png", FileSize: 15})
			if !errors.Is(err, domain.ErrDocumentRejected) || !strings.Contains(err.Error(), tc.hint) || strings.Contains(err.Error(), "cannot unmarshal") || calls != 0 {
				t.Fatalf("err=%v calls=%d", err, calls)
			}
		})
	}
}
