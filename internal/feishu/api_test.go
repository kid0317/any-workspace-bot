package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/output"
)

type apiCall struct {
	Method, Path, Query, Authorization string
	Body                               map[string]string
}

func TestExplicitRateLimitRetriesButRejectedOrUnknownDoesNot(t *testing.T) {
	for _, code := range []int{99991400, 230020, 12345} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(r.URL.Path, "tenant_access_token") {
					_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"fixture","expire":7200}`))
					return
				}
				if requests.Add(1) == 1 {
					_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "msg": "rejected"})
					return
				}
				_, _ = w.Write([]byte(`{"code":0,"data":{"message_id":"om_done"}}`))
			}))
			defer server.Close()
			app := testApp()
			app.FeishuAppID = "rate-" + server.URL
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			id, err := newAPI(app, server.URL, server.Client()).SendText(ctx, "oc_fixture", "one")
			if code == 12345 {
				if err == nil || requests.Load() != 1 {
					t.Fatal("non-limit rejection replayed")
				}
			} else if err != nil || id != "om_done" || requests.Load() != 2 {
				t.Fatal("explicit limit not retried", id, err, requests.Load())
			}
		})
	}
}

func TestAPIRealSDKMessageMethodsAndReadback(t *testing.T) {
	calls := make(chan apiCall, 8)
	var mu sync.Mutex
	card := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"FIXTURE_TOKEN","expire":7200}`))
			return
		}
		call := apiCall{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Authorization: r.Header.Get("Authorization")}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&call.Body)
		}
		calls <- call
		switch {
		case r.URL.Path == "/open-apis/bot/v3/info":
			_, _ = w.Write([]byte(`{"code":0,"bot":{"open_id":"ou_current_bot"}}`))
		case r.URL.Path == "/open-apis/im/v1/messages" && r.Method == http.MethodPost:
			id := "om_text"
			if call.Body["msg_type"] == "interactive" {
				id = "om_card"
				mu.Lock()
				card = call.Body["content"]
				mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]string{"message_id": id}})
		case r.URL.Path == "/open-apis/im/v1/messages/om_card" && r.Method == http.MethodPatch:
			mu.Lock()
			card = call.Body["content"]
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0}`))
		case r.URL.Path == "/open-apis/im/v1/messages/om_card" && r.Method == http.MethodGet:
			mu.Lock()
			body := card
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": []any{map[string]any{"message_id": "om_card", "chat_id": "oc_chat", "msg_type": "interactive", "body": map[string]string{"content": body}}}}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	a := testApp()
	a.FeishuAppID = "api-protocol-" + server.URL
	api := newAPI(a, server.URL, server.Client())
	ctx := context.Background()
	bot, err := api.BotOpenID(ctx)
	if err != nil || bot != "ou_current_bot" {
		t.Fatalf("bot=%q err=%v", bot, err)
	}
	if id, err := api.SendText(ctx, "oc_chat", "第一行\n\"第二行\""); err != nil || id != "om_text" {
		t.Fatalf("text=%q err=%v", id, err)
	}
	initial := output.RenderCard("模拟处理中", "", "running")
	if id, err := api.CreateCard(ctx, "oc_chat", initial); err != nil || id != "om_card" {
		t.Fatalf("card=%q err=%v", id, err)
	}
	final := output.RenderCard("处理结束", "最终正文", "succeeded")
	if err := api.PatchCard(ctx, "om_card", final); err != nil {
		t.Fatal(err)
	}
	message, err := api.ReadMessage(ctx, "om_card")
	if err != nil || message.ID != "om_card" || message.ChatID != "oc_chat" || message.Type != "interactive" || message.Content != final {
		t.Fatalf("readback=%+v err=%v", message, err)
	}
	for index := 0; index < 5; index++ {
		call := <-calls
		if call.Authorization != "Bearer FIXTURE_TOKEN" {
			t.Fatal("tenant authorization missing")
		}
		switch index {
		case 0:
			if call.Method != "GET" || call.Path != "/open-apis/bot/v3/info" {
				t.Fatal(call)
			}
		case 1:
			var text struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal([]byte(call.Body["content"]), &text)
			if call.Method != "POST" || call.Query != "receive_id_type=chat_id" || call.Body["receive_id"] != "oc_chat" || call.Body["msg_type"] != "text" || text.Text != "第一行\n\"第二行\"" {
				t.Fatal(call)
			}
		case 2:
			if call.Method != "POST" || call.Body["msg_type"] != "interactive" || call.Body["content"] != initial {
				t.Fatal(call)
			}
		case 3:
			if call.Method != "PATCH" || call.Body["content"] != final {
				t.Fatal(call)
			}
		case 4:
			if call.Method != "GET" {
				t.Fatal(call)
			}
		}
	}
}

func TestAPIRejectAndUnknownDoNotRetryMessage(t *testing.T) {
	for _, tc := range []struct {
		name    string
		unknown bool
	}{{"platform-reject", false}, {"connection-lost", true}, {"missing-id", true}} {
		t.Run(tc.name, func(t *testing.T) {
			var writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
					_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"FIXTURE_TOKEN","expire":7200}`))
					return
				}
				writes.Add(1)
				switch tc.name {
				case "platform-reject":
					_, _ = w.Write([]byte(`{"code":230002,"msg":"PRIVATE_FIXTURE_RESPONSE"}`))
				case "connection-lost":
					conn, _, _ := w.(http.Hijacker).Hijack()
					_ = conn.Close()
				case "missing-id":
					_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
				}
			}))
			defer server.Close()
			a := testApp()
			a.FeishuAppID = "api-outcome-" + server.URL
			api := newAPI(a, server.URL, server.Client())
			_, err := api.SendText(context.Background(), "oc_chat", "fixture")
			if err == nil || errors.Is(err, output.ErrUnknown) != tc.unknown || strings.Contains(err.Error(), "PRIVATE") {
				t.Fatalf("error=%v", err)
			}
			if writes.Load() != 1 {
				t.Fatalf("message retried %d times", writes.Load())
			}
		})
	}
}
