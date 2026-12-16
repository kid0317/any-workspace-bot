package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

// SDK3.14 drive/v1/model.go maps openchat to the chat resource type for
// create/update/delete. Exercise current_chat through actual SDK HTTP encoding.
func TestCurrentChatCollaboratorMutationsEncodeChatAndReportRejection(t *testing.T) {
	for _, operation := range []struct{ tool, method, name string }{
		{toolcatalog.FeishuToolDocCollaboratorAdd, http.MethodPost, "create"},
		{toolcatalog.FeishuToolDocCollaboratorUpdate, http.MethodPut, "update"},
		{toolcatalog.FeishuToolDocCollaboratorRemove, http.MethodDelete, "delete"},
	} {
		for _, reject := range []bool{false, true} {
			t.Run(operation.name+fmt.Sprint(reject), func(t *testing.T) {
				present := operation.method != http.MethodPost
				permission := "view"
				mutations := 0
				var log bytes.Buffer
				previousLogger := slog.Default()
				slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
				defer slog.SetDefault(previousLogger)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch {
					case strings.Contains(r.URL.Path, "tenant_access_token"):
						_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"FIXTURE_TOKEN","expire":7200}`))
					case strings.HasSuffix(r.URL.Path, "/members/auth"):
						_, _ = w.Write([]byte(`{"code":0,"data":{"auth_result":true}}`))
					case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/members"):
						items := []map[string]string{}
						if present {
							items = append(items, map[string]string{"member_type": "openchat", "member_id": "oc_fixture", "perm": permission, "type": "chat"})
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": items}})
					case r.Method == operation.method:
						mutations++
						var body map[string]string
						if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
							t.Error(err)
						}
						if r.URL.Query().Get("type") != "docx" || body["type"] != "chat" || body["perm_type"] != "container" {
							t.Errorf("query=%s body=%v", r.URL.RawQuery, body)
						}
						if operation.method == http.MethodDelete {
							if r.URL.Query().Get("member_type") != "openchat" || !strings.HasSuffix(r.URL.Path, "/members/oc_fixture") {
								t.Errorf("delete path=%s query=%s", r.URL.Path, r.URL.RawQuery)
							}
						} else if body["member_type"] != "openchat" || body["member_id"] != "oc_fixture" || body["perm"] != "edit" {
							t.Errorf("mutation=%v", body)
						}
						if reject {
							_, _ = w.Write([]byte(`{"code":1063001,"msg":"PRIVATE_API_MESSAGE_MUST_NOT_ESCAPE"}`))
							return
						}
						present = operation.method != http.MethodDelete
						permission = "edit"
						_, _ = w.Write([]byte(`{"code":0}`))
					default:
						t.Errorf("unexpected request=%s %s", r.Method, r.URL.Path)
						w.WriteHeader(404)
					}
				}))
				defer server.Close()
				api := newAPI(domain.App{FeishuAppID: operation.name + server.URL, FeishuAppSecret: "fixture"}, server.URL, server.Client())
				args := json.RawMessage(`{"target":{"kind":"current_chat"},"perm":"edit"}`)
				request := domain.DocumentActionRequest{Tool: operation.tool, DocumentID: "doc_fixture", Arguments: args, Reply: domain.ReplyTarget{Type: "chat_id", ID: "oc_fixture"}, Preview: true}
				preview, err := api.ExecuteDocumentAction(context.Background(), request)
				if err != nil || mutations != 0 {
					t.Fatalf("preview mutated=%d err=%v", mutations, err)
				}
				request.Preview = false
				request.Apply = true
				request.ExpectedBefore = preview
				result, err := api.ExecuteDocumentAction(context.Background(), request)
				if reject {
					if !errors.Is(err, domain.ErrDocumentRejected) || !strings.Contains(err.Error(), "code=1063001") || strings.Contains(err.Error(), "PRIVATE_API_MESSAGE") {
						t.Fatalf("rejected err=%v", err)
					}
				} else if err != nil || !strings.Contains(string(result), `"read_back":true`) {
					t.Fatalf("result=%s err=%v", result, err)
				}
				if mutations != 1 || !strings.Contains(log.String(), `"operation":"drive.permission_member.`+operation.name+`"`) || strings.Contains(log.String(), "PRIVATE_API_MESSAGE") {
					t.Fatalf("mutations=%d safe_log=%s", mutations, log.String())
				}
				if reject && !strings.Contains(log.String(), `"code":1063001`) {
					t.Fatalf("rejected code missing from log=%s", log.String())
				}
			})
		}
	}
}

func TestCollaboratorLocalPreconditionsRejectWithoutExternalWrite(t *testing.T) {
	for _, tc := range []struct {
		tool    string
		present bool
		reason  string
	}{
		{toolcatalog.FeishuToolDocCollaboratorAdd, true, "collaborator already exists"},
		{toolcatalog.FeishuToolDocCollaboratorUpdate, false, "collaborator does not exist"},
		{toolcatalog.FeishuToolDocCollaboratorRemove, false, "collaborator does not exist"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			writes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.Contains(r.URL.Path, "tenant_access_token"):
					_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"FIXTURE_TOKEN","expire":7200}`))
				case strings.HasSuffix(r.URL.Path, "/members/auth"):
					_, _ = w.Write([]byte(`{"code":0,"data":{"auth_result":true}}`))
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/members"):
					items := []map[string]string{}
					if tc.present {
						items = append(items, map[string]string{"member_type": "openchat", "member_id": "oc_fixture", "perm": "view", "type": "chat"})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": items}})
				default:
					writes++
					t.Errorf("unexpected mutation %s %s", r.Method, r.URL.Path)
					w.WriteHeader(500)
				}
			}))
			defer server.Close()
			api := newAPI(domain.App{FeishuAppID: tc.tool + server.URL, FeishuAppSecret: "fixture"}, server.URL, server.Client())
			request := domain.DocumentActionRequest{Tool: tc.tool, DocumentID: "doc_fixture", Arguments: json.RawMessage(`{"target":{"kind":"current_chat"},"perm":"edit"}`), Reply: domain.ReplyTarget{Type: "chat_id", ID: "oc_fixture"}, Preview: true}
			preview, err := api.ExecuteDocumentAction(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			request.Preview = false
			request.Apply = true
			request.ExpectedBefore = preview
			_, err = api.ExecuteDocumentAction(context.Background(), request)
			if !errors.Is(err, domain.ErrDocumentRejected) || !strings.Contains(err.Error(), tc.reason) || writes != 0 {
				t.Fatalf("err=%v writes=%d", err, writes)
			}
		})
	}
}

func TestDocumentListContinuationsPreserveInputTenantURL(t *testing.T) {
	for _, tool := range []string{toolcatalog.FeishuToolDocCommentsList, toolcatalog.FeishuToolDocCollaboratorsList} {
		t.Run(tool, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.Contains(r.URL.Path, "tenant_access_token"):
					_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"FIXTURE_TOKEN","expire":7200}`))
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments"):
					_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"comment_id":"comment-1"}],"has_more":true,"page_token":"comment-next"}}`))
				case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/members"):
					_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"member_type":"openid","member_id":"ou_fixture_1","perm":"view","type":"user"},{"member_type":"openid","member_id":"ou_fixture_2","perm":"view","type":"user"}]}}`))
				default:
					t.Errorf("unexpected request=%s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			api := newAPI(domain.App{FeishuAppID: tool + server.URL, FeishuAppSecret: "fixture"}, server.URL, server.Client())
			tenantURL := "https://tenant.example.feishu.cn/docx/docxToken123?from=copy"
			args, _ := json.Marshal(map[string]any{"document_url": tenantURL, "page_size": 1})
			result, err := api.ExecuteDocumentAction(context.Background(), domain.DocumentActionRequest{Tool: tool, DocumentID: "docxToken123", Arguments: args})
			if err != nil {
				t.Fatal(err)
			}
			var response struct {
				NextAction struct {
					Tool      string `json:"tool"`
					Arguments struct {
						URL       string `json:"document_url"`
						PageToken string `json:"page_token"`
						PageSize  int    `json:"page_size"`
					} `json:"arguments"`
				} `json:"next_action"`
			}
			if err := json.Unmarshal(result, &response); err != nil || response.NextAction.Tool != tool || response.NextAction.Arguments.URL != tenantURL || response.NextAction.Arguments.PageToken == "" || response.NextAction.Arguments.PageSize != 1 {
				t.Fatalf("result=%s err=%v", result, err)
			}
		})
	}
}
