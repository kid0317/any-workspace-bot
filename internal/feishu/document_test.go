package feishu

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

func TestDocumentPartialPreservesURLWhenAnnouncementUnknown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"FIXTURE_TOKEN","expire":7200}`))
		case r.URL.Path == "/open-apis/docx/v1/documents" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"code":0,"data":{"document":{"document_id":"created-partial"}}}`))
		case strings.HasSuffix(r.URL.Path, "/convert"):
			_, _ = w.Write([]byte(`{"code":400,"msg":"fixture conversion failure"}`))
		case strings.HasSuffix(r.URL.Path, "/members/auth"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"auth_result":true}}`))
		case strings.HasSuffix(r.URL.Path, "/metas/batch_query"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"metas":[{"doc_token":"created-partial","doc_type":"docx","url":"https://tenant.example.feishu.cn/docx/created-partial"}]}}`))
		case r.URL.Path == "/open-apis/im/v1/messages":
			_, _ = w.Write([]byte(`invalid-json-fixture`))
		default:
			_, _ = w.Write([]byte(`{"code":0}`))
		}
	}))
	defer server.Close()
	api := newAPI(domain.App{FeishuAppID: "partial-" + server.URL, FeishuAppSecret: "fixture"}, server.URL, server.Client())
	outcome, err := api.CreateDocumentAndAnnounce(context.Background(), domain.ReplyTarget{Type: "chat_id", ID: "oc_fixture"}, "ou_fixture", "Fixture", []byte("# Fixture"))
	if err != nil || outcome.URL != "https://tenant.example.feishu.cn/docx/created-partial" || outcome.DocumentID != "created-partial" || outcome.URLResolutionOutcome != "resolved" || outcome.ContentWritten || outcome.AnnouncementOutcome != "unknown" {
		t.Fatalf("outcome=%+v err=%v", outcome, err)
	}
}

func TestCreateDocumentCanonicalURLKeepsCreatedIDOnLookupFailure(t *testing.T) {
	canonical := "https://tenant.example.feishu.cn/docx/created-document"
	for _, tc := range []struct {
		name, meta string
		resolved   bool
	}{
		{"resolved", `{"code":0,"data":{"metas":[{"doc_token":"other-document","url":"https://other.example.feishu.cn/docx/other-document"},{"doc_token":"created-document","doc_type":"docx","url":"` + canonical + `"}]}}`, true},
		{"denied", `{"code":1063002,"msg":"fixture metadata denied"}`, false},
		{"insecure", `{"code":0,"data":{"metas":[{"doc_token":"created-document","doc_type":"docx","url":"http://tenant.example.feishu.cn/docx/created-document"}]}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			creates, transfers, announcements, lookups := 0, 0, 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.Contains(r.URL.Path, "tenant_access_token"):
					_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"FIXTURE_TOKEN","expire":7200}`))
				case r.URL.Path == "/open-apis/docx/v1/documents":
					creates++
					_, _ = w.Write([]byte(`{"code":0,"data":{"document":{"document_id":"created-document"}}}`))
				case strings.HasSuffix(r.URL.Path, "/convert"):
					_, _ = w.Write([]byte(`{"code":0,"data":{"first_level_block_ids":["converted-block"],"blocks":[{"block_id":"converted-block","block_type":2}]}}`))
				case strings.HasSuffix(r.URL.Path, "/descendant"):
					_, _ = w.Write([]byte(`{"code":0}`))
				case strings.HasSuffix(r.URL.Path, "/members/auth"):
					_, _ = w.Write([]byte(`{"code":0,"data":{"auth_result":true}}`))
				case strings.HasSuffix(r.URL.Path, "/members/transfer_owner"):
					transfers++
					_, _ = w.Write([]byte(`{"code":0}`))
				case strings.HasSuffix(r.URL.Path, "/metas/batch_query"):
					lookups++
					var raw map[string]any
					_ = json.NewDecoder(r.Body).Decode(&raw)
					docs, _ := raw["request_docs"].([]any)
					if raw["with_url"] != true || len(docs) != 1 {
						t.Errorf("metadata request=%v", raw)
					} else if doc, ok := docs[0].(map[string]any); !ok || doc["doc_token"] != "created-document" || doc["doc_type"] != "docx" {
						t.Errorf("metadata target=%v", raw)
					}
					_, _ = w.Write([]byte(tc.meta))
				case r.URL.Path == "/open-apis/im/v1/messages":
					announcements++
					var body map[string]string
					_ = json.NewDecoder(r.Body).Decode(&body)
					var text map[string]string
					_ = json.Unmarshal([]byte(body["content"]), &text)
					if text["text"] != canonical {
						t.Errorf("announcement did not use canonical URL")
					}
					_, _ = w.Write([]byte(`{"code":0,"data":{"message_id":"om_fixture"}}`))
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			api := newAPI(domain.App{FeishuAppID: tc.name + server.URL, FeishuAppSecret: "fixture"}, server.URL, server.Client())
			outcome, err := api.CreateDocumentAndAnnounce(context.Background(), domain.ReplyTarget{ID: "oc_fixture", Type: "chat_id"}, "ou_fixture", "Fixture", []byte("# Fixture"))
			if err != nil || outcome.DocumentID != "created-document" || !outcome.ContentWritten || !outcome.OwnerTransferred || !outcome.AppEditRetained || !outcome.AppShareRetained || creates != 1 || transfers != 1 || lookups != 1 {
				t.Fatalf("outcome=%+v create=%d transfer=%d lookup=%d err=%v", outcome, creates, transfers, lookups, err)
			}
			if tc.resolved {
				if outcome.URL != canonical || outcome.URLResolutionOutcome != "resolved" || announcements != 1 || outcome.AnnouncementOutcome != "sent" {
					t.Fatalf("resolved=%+v announcements=%d", outcome, announcements)
				}
			} else if outcome.URL != "" || outcome.URLResolutionOutcome != "failed" || outcome.AnnouncementOutcome != "url_unavailable" || announcements != 0 {
				t.Fatalf("partial=%+v announcements=%d", outcome, announcements)
			}
		})
	}
}

func TestDocumentMediaShardRequestsKeepFileDescriptorAndPartOrder(t *testing.T) {
	var parts []string
	finished := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"FIXTURE_TOKEN","expire":7200}`))
		case strings.HasSuffix(r.URL.Path, "/upload_prepare"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["parent_node"] != "inner-file-block" || body["parent_type"] != "docx_file" || body["size"] != float64(6) {
				t.Errorf("prepare=%v", body)
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"upload_id":"fixture-upload","block_size":4,"block_num":2}}`))
		case strings.HasSuffix(r.URL.Path, "/upload_part"):
			if err := r.ParseMultipartForm(1024); err != nil {
				t.Error(err)
				return
			}
			defer r.MultipartForm.RemoveAll()
			file, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			defer file.Close()
			body, _ := io.ReadAll(file)
			if r.FormValue("upload_id") != "fixture-upload" || r.FormValue("seq") != fmt.Sprint(len(parts)) || r.FormValue("size") != fmt.Sprint(len(body)) {
				t.Errorf("part fields=%v", r.MultipartForm.Value)
			}
			parts = append(parts, string(body))
			_, _ = w.Write([]byte(`{"code":0}`))
		case strings.HasSuffix(r.URL.Path, "/upload_finish"):
			finished = true
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["upload_id"] != "fixture-upload" || body["block_num"] != float64(2) {
				t.Errorf("finish=%v", body)
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"file_token":"fixture-sharded-token"}}`))
		default:
			t.Errorf("unexpected path=%s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	api := newAPI(domain.App{FeishuAppID: "shards-" + server.URL, FeishuAppSecret: "fixture"}, server.URL, server.Client())
	path := filepath.Join(t.TempDir(), "source.bin")
	if err := os.WriteFile(path, []byte("abcdef"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	} // Upload must keep using this already-opened fd.
	token, stage, err := api.s13UploadMediaShards(context.Background(), domain.DocumentActionRequest{File: file, FileSize: 6, FileName: "source.bin"}, "file", "inner-file-block")
	if err != nil || token != "fixture-sharded-token" || stage != "upload_finish" || !finished || strings.Join(parts, "|") != "abcd|ef" {
		t.Fatalf("token=%s stage=%s parts=%v finish=%v err=%v", token, stage, parts, finished, err)
	}
}

func TestDocumentExportPendingAndDownloadUseSameTaskAndWorkspace(t *testing.T) {
	gets, starts := 0, 0
	contents := []byte("%PDF-1.4\nfixture\n")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"FIXTURE_TOKEN","expire":7200}`))
		case strings.HasSuffix(r.URL.Path, "/export_tasks") && r.Method == http.MethodPost:
			starts++
			_, _ = w.Write([]byte(`{"code":0,"data":{"ticket":"fixture-export-task"}}`))
		case strings.HasSuffix(r.URL.Path, "/export_tasks/fixture-export-task"):
			if r.URL.Query().Get("token") != "document-export" {
				t.Errorf("query=%s", r.URL.RawQuery)
			}
			gets++
			status := 1
			if gets > 1 {
				status = 0
			}
			_, _ = fmt.Fprintf(w, `{"code":0,"data":{"result":{"job_status":%d,"file_token":"fixture-export-file"}}}`, status)
		case strings.HasSuffix(r.URL.Path, "/export_tasks/file/fixture-export-file/download"):
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(contents)
		default:
			t.Errorf("unexpected path=%s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	api := newAPI(domain.App{FeishuAppID: "export-" + server.URL, FeishuAppSecret: "fixture"}, server.URL, server.Client())
	workspace := t.TempDir()
	started, err := api.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocExportStart, DocumentID: "document-export", WorkspaceDir: workspace, Arguments: json.RawMessage(`{"format":"pdf","file_name":"report.pdf"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var first struct {
		Ticket string `json:"export_ticket"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(started, &first); err != nil || first.Ticket == "" || first.Status != "pending" {
		t.Fatalf("start=%s err=%v", started, err)
	}
	args, _ := json.Marshal(map[string]string{"export_ticket": first.Ticket})
	request := domain.DocumentActionRequest{Tool: toolcatalog.FeishuToolDocExportGet, WorkspaceDir: workspace, Arguments: args}
	pending, err := api.ExecuteDocumentAction(context.Background(), request)
	if err != nil || !strings.Contains(string(pending), `"status":"pending"`) {
		t.Fatalf("pending=%s err=%v", pending, err)
	}
	completed, err := api.ExecuteDocumentAction(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	var final struct {
		Status string `json:"status"`
		File   struct {
			Path string `json:"path"`
			Size int    `json:"size"`
			Hash string `json:"sha256"`
		} `json:"file"`
	}
	if err := json.Unmarshal(completed, &final); err != nil {
		t.Fatal(err)
	}
	got, readErr := os.ReadFile(final.File.Path)
	if starts != 1 || gets != 2 || final.Status != "completed" || final.File.Path != filepath.Join(workspace, "tmp_file", "report.pdf") || final.File.Size != len(contents) || final.File.Hash != fmt.Sprintf("%x", sha256.Sum256(contents)) || readErr != nil || string(got) != string(contents) {
		t.Fatalf("start=%d get=%d final=%+v readErr=%v bytes=%q", starts, gets, final, readErr, got)
	}
}

func TestDocumentPostCreateContextKeepsRunCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stage, done := documentPostCreateContext(ctx, time.Second)
	defer done()
	if !errors.Is(stage.Err(), context.Canceled) {
		t.Fatalf("stage cancellation=%v", stage.Err())
	}
}

func TestToolUploadsUseBoundChatAndExistingUnknownClassification(t *testing.T) {
	for _, tc := range []struct {
		name    string
		data    []byte
		kind    string
		unknown bool
	}{
		{"file", []byte("fixture file"), "file", false},
		{"image", []byte("\x89PNG\r\n\x1a\npayload"), "image", false},
		{"unknown", []byte("fixture file"), "file", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sends := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.Contains(r.URL.Path, "tenant_access_token"):
					_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"FIXTURE_TOKEN","expire":7200}`))
				case r.URL.Path == "/open-apis/im/v1/files":
					_, _ = w.Write([]byte(`{"code":0,"data":{"file_key":"file_fixture"}}`))
				case r.URL.Path == "/open-apis/im/v1/images":
					_, _ = w.Write([]byte(`{"code":0,"data":{"image_key":"img_fixture"}}`))
				case r.URL.Path == "/open-apis/im/v1/messages":
					sends++
					var body map[string]string
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if r.URL.Query().Get("receive_id_type") != "chat_id" || body["receive_id"] != "oc_fixture" || body["msg_type"] != tc.kind {
						t.Errorf("query=%s body=%v", r.URL.RawQuery, body)
					}
					if tc.unknown {
						_, _ = w.Write([]byte(`invalid-json-fixture`))
						return
					}
					_, _ = w.Write([]byte(`{"code":0,"data":{"message_id":"om_fixture"}}`))
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			api := newAPI(domain.App{FeishuAppID: tc.name + server.URL, FeishuAppSecret: "fixture"}, server.URL, server.Client())
			path := filepath.Join(t.TempDir(), "payload")
			if err := os.WriteFile(path, tc.data, 0600); err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			key, id, err := api.UploadAndSend(context.Background(), domain.ReplyTarget{Type: "chat_id", ID: "oc_fixture"}, file, "payload")
			if sends != 1 || key == "" {
				t.Fatalf("sends=%d key=%q err=%v", sends, key, err)
			}
			if tc.unknown {
				if !errors.Is(err, output.ErrUnknown) || id != "" {
					t.Fatalf("unknown id=%s err=%v", id, err)
				}
			} else if err != nil || id != "om_fixture" {
				t.Fatalf("id=%s err=%v", id, err)
			}
		})
	}
}
