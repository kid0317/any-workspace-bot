package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

// The native SDK decodes actual WS frames and invokes our registered handler.
// No production Feishu account or remote network is involved.
func TestSDKBusinessMessagesLoopback(t *testing.T) {
	inputs := make(chan domain.Input, 4)
	acks := make(chan int, 4)
	var endpoint string
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/callback/ws/endpoint" {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"URL": endpoint,
				"ClientConfig": map[string]int{"ReconnectCount": 0, "ReconnectNonce": 0, "PingInterval": 1}}})
			return
		}
		connection, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer connection.Close()
		for index, tc := range []struct{ chatType, messageType, senderType string }{
			{"group", "text", "user"}, {"p2p", "text", "user"}, {"p2p", "image", "user"}, {"p2p", "text", "bot"},
		} {
			payload, _ := json.Marshal(map[string]any{"schema": "2.0", "header": map[string]any{
				"event_id": fmt.Sprintf("ev_%d", index), "event_type": "im.message.receive_v1", "app_id": "fake-id"},
				"event": map[string]any{"sender": map[string]any{"sender_id": map[string]string{"open_id": "ou_sender"}, "sender_type": tc.senderType},
					"message": map[string]any{"message_id": fmt.Sprintf("om_%d", index), "chat_id": "oc_" + tc.chatType, "chat_type": tc.chatType, "message_type": tc.messageType, "content": `{"text":"typed loopback"}`, "create_time": "1797140000000"}}})
			frame := larkws.Frame{Method: int32(larkws.FrameTypeData), Headers: []larkws.Header{
				{Key: larkws.HeaderType, Value: "event"}, {Key: larkws.HeaderMessageID, Value: fmt.Sprint(index)},
				{Key: larkws.HeaderSum, Value: "1"}, {Key: larkws.HeaderSeq, Value: "0"}}, Payload: payload}
			encoded, _ := frame.Marshal()
			if connection.WriteMessage(websocket.BinaryMessage, encoded) != nil {
				return
			}
		}
		for {
			_, raw, err := connection.ReadMessage()
			if err != nil {
				return
			}
			var frame larkws.Frame
			if frame.Unmarshal(raw) != nil || frame.Method != int32(larkws.FrameTypeData) {
				continue
			}
			var response larkws.Response
			if json.Unmarshal(frame.Payload, &response) != nil {
				return
			}
			acks <- response.StatusCode
		}
	}))
	defer server.Close()
	endpoint = "ws" + strings.TrimPrefix(server.URL, "http") + "/ws?ticket=LOCAL_FIXTURE&service_id=1&device_id=1"
	options := Options{ConnectTimeout: 2 * time.Second, OnMessage: func(_ context.Context, in domain.Input) error { inputs <- in; return nil },
		factory: func(app domain.App, p Options, c sdkCallbacks) (sdkClient, error) {
			return newSDKClient(app, p, c, larkws.WithDomain(server.URL))
		}}
	observer, err := NewObserver(testApp(), options, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	defer func() {
		stop, done := context.WithTimeout(context.Background(), time.Second)
		defer done()
		if observer.Close(stop) != nil {
			t.Error("close failed")
		}
	}()
	if err := observer.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	seen := map[string]domain.Input{}
	for i := 0; i < 3; i++ {
		select {
		case in := <-inputs:
			seen[in.MessageID] = in
		case <-ctx.Done():
			t.Fatal("typed callback missing")
		}
	}
	for i := 0; i < 4; i++ {
		select {
		case code := <-acks:
			if code != 200 {
				t.Fatalf("ACK=%d", code)
			}
		case <-ctx.Done():
			t.Fatal("SDK ACK missing")
		}
	}
	if seen["om_0"].ChatType != "group" || seen["om_0"].ChatID != "oc_group" || seen["om_1"].ChatType != "p2p" || seen["om_1"].ChatID == seen["om_1"].SenderID || seen["om_2"].Kind != "unsupported" {
		t.Fatal("typed normalization failed")
	}
	if len(inputs) != 0 || observer.Snapshot().ObservedEvents != 4 {
		t.Fatal("bot input was dispatched or observed count lost")
	}
}
