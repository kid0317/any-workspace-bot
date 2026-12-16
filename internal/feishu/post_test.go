package feishu

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/output"
)

func TestPostUsesNativeMarkdownAndBoundChat(t *testing.T) {
	sent := 0
	body := "# 标题\n\n- **bold**\n\n```go\nfmt.Println(\"🙂\")\n```"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"POST_FIXTURE_TOKEN","expire":7200}`))
			return
		}
		if r.URL.Path != "/open-apis/im/v1/messages" {
			t.Error("unexpected request", r.URL.Path)
			return
		}
		sent++
		var request map[string]string
		wire, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(wire, &request)
		if len(wire) > output.WireSize("post", body) {
			t.Error("planner underestimated actual SDK JSON body", len(wire))
		}
		var content struct {
			ZH struct {
				Content [][]struct{ Tag, Text string }
			} `json:"zh_cn"`
		}
		if err := json.Unmarshal([]byte(request["content"]), &content); err != nil {
			t.Error(err)
		}
		if request["msg_type"] != "post" || request["receive_id"] != "bound-chat" || len(content.ZH.Content) != 1 || content.ZH.Content[0][0].Tag != "md" || content.ZH.Content[0][0].Text != body {
			t.Error(request, content)
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"message_id":"om_post_fixture"}}`))
	}))
	defer server.Close()
	api := newAPI(domain.App{ID: "post-test", FeishuAppID: "cli_post_fixture", FeishuAppSecret: "synthetic"}, server.URL, server.Client())
	id, err := api.SendPost(context.Background(), "bound-chat", body)
	if err != nil || id != "om_post_fixture" || sent != 1 {
		t.Fatal(id, err, sent)
	}
}
