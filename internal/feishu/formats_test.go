package feishu

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReferencePostRetainsTextWhenMediaCannotBeExpanded(t *testing.T) {
	text := MessageSnapshot("post", `{"key":"business_key","content":[[{"tag":"text","text":"请比较这段文字"}],[{"tag":"media","file_key":"file_private","image_key":"img_private"}]],"files":[{"key":"file_other_private"}]}`)
	if !strings.Contains(text, "请比较这段文字") || !strings.Contains(text, "business_key") || !strings.Contains(text, "未展开") || strings.Contains(text, "_private") {
		t.Fatal("reference text lost or resource key exposed")
	}
}

func TestReadMessagesPreservesForwardRootAndChildren(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"FIXTURE_TOKEN","expire":7200}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"message_id":"om_root","msg_type":"merge_forward","body":{"content":"{}"}},{"message_id":"om_child","msg_type":"text","body":{"content":"{\"text\":\"actual child text\"}"}}]}}`))
	}))
	defer server.Close()
	app := testApp()
	app.FeishuAppID = "forward-fixture-" + server.URL
	api := newAPI(app, server.URL, server.Client())
	items, err := api.ReadMessages(context.Background(), "om_root")
	if err != nil || len(items) != 2 || items[1].ID != "om_child" || !strings.Contains(MessageSnapshot(items[1].Type, items[1].Content), "actual child text") {
		t.Fatalf("forward GET lost children: %+v %v", items, err)
	}
}

func TestStructuredMessagesPreserveDataWithoutClaimingActionsOrResources(t *testing.T) {
	for _, tc := range []struct{ kind, raw, want string }{
		{"share_chat", `{"chat_id":"oc_fake"}`, "oc_fake"},
		{"share_user", `{"user_id":"ou_fake"}`, "ou_fake"},
		{"location", `{"name":"示例地点","latitude":"1.2","longitude":"3.4"}`, "示例地点"},
		{"interactive", `{"title":"报告","elements":[[{"tag":"text","text":"结果42"}],[{"tag":"img","image_key":"img_private"}]]}`, "结果42"},
		{"todo", `{"task_id":"task_fake","summary":"待办"}`, "待办"},
		{"vote", `{"topic":"选项","options":["A","B"]}`, "选项"},
		{"share_calendar_event", `{"summary":"约会","start_time":"123"}`, "约会"},
		{"sticker", `{"file_key":"file_private"}`, "不提供可下载"},
		{"folder", `{"file_key":"file_private","file_name":"资料"}`, "未展开"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			e := messageFixture(t, "p2p")
			e.Event.Message.MessageType, e.Event.Message.Content = &tc.kind, &tc.raw
			in, err := Normalize(testApp(), "ou_bot", e)
			if err != nil || in.Kind == "unsupported" || !strings.Contains(in.Text, tc.want) || len(in.Attachments) != 0 || strings.Contains(in.Text, "_private") {
				t.Fatalf("structured snapshot incorrect: %+v %v", in, err)
			}
		})
	}
}

func TestReplyCarriesReferenceWithoutNetworkAtNormalization(t *testing.T) {
	e := messageFixture(t, "p2p")
	parent := "om_parent"
	e.Event.Message.ParentId = &parent
	in, err := Normalize(testApp(), "ou_bot", e)
	if err != nil || !in.HasReferences() || in.Parts[0].MessageID != parent || in.Text != "你好" {
		t.Fatalf("quoted parent context lost: %+v %v", in, err)
	}
}

func TestMarkdownImageExtractionSkipsCodeExamplesAndKeepsOrder(t *testing.T) {
	e := messageFixture(t, "p2p")
	kind, content := "post", "{\"content_v2\":[[{\"tag\":\"md\",\"text\":\"before ![a](img_real_1) middle `![sample](img_code)` after ![b](img_real_2)\"}]]}"
	e.Event.Message.MessageType, e.Event.Message.Content = &kind, &content
	in, err := Normalize(testApp(), "ou_bot", e)
	if err != nil || in.Kind != "post" || len(in.Attachments) != 2 || len(in.Parts) != 5 || in.Attachments[1].ResourceKey != "img_real_2" || !strings.Contains(in.Parts[2].Text, "img_code") {
		t.Fatalf("Markdown resources/order: %+v %v", in, err)
	}
	content = `{"content":[[{"tag":"text","text":"旧正文"}]],"content_v2":[[{"tag":"md","text":"**原始格式**"}]]}`
	in, _ = Normalize(testApp(), "ou_bot", e)
	if in.Text != "**原始格式**" {
		t.Fatal("content_v2 formatting lost or legacy body duplicated")
	}
}
