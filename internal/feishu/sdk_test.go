package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

func TestSDKLoopbackProtocolAndSilentLogs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSDKLocalMockHelper$", "-test.timeout=8s")
	command.Env = append(os.Environ(), "ANYBOT_TEST_SDK_LOCAL_HELPER=1")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("loopback SDK helper failed: %v\n%s", err, output)
	}
	for _, secret := range []string{"PRIVATE_APP_SECRET", "SDK_TICKET_SECRET", "SDK_PRIVATE_BODY", "SDK_VERIFICATION_SECRET", "ws://", "wss://"} {
		if strings.Contains(string(output), secret) {
			t.Fatalf("SDK log leaked %q", secret)
		}
	}
	initializations, complete := 0, false
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		switch {
		case strings.HasSuffix(line, "[Info] [event-dispatch is ready]"):
			initializations++
		case line == "SDK_LOCAL_MOCK_OK":
			complete = true
		case line == "PASS":
		case regexp.MustCompile(`^coverage: [0-9.]+% of statements$`).MatchString(line):
		default:
			t.Fatalf("unexpected SDK/helper stdout: %q", line)
		}
	}
	if initializations != 1 || !complete {
		t.Fatalf("missing fixed constructor boundary or protocol proof: %q", output)
	}
}

type recordingSDK struct {
	sdkClient
	returned chan struct{}
}

func (r *recordingSDK) Start(ctx context.Context) error {
	defer close(r.returned)
	return r.sdkClient.Start(ctx)
}

// This helper isolates the SDK's stdout without changing global stdout in the
// service. The real v3.14.0 client must join; broken legacy behavior is modeled
// separately by fakeSDK. All network addresses are httptest loopback addresses.
func TestSDKLocalMockHelper(t *testing.T) {
	if os.Getenv("ANYBOT_TEST_SDK_LOCAL_HELPER") != "1" {
		t.Skip("subprocess helper")
	}
	acks := make(chan int, 2)
	var endpoint string
	upgrader := websocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/callback/ws/endpoint" {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"URL": endpoint,
				"ClientConfig": map[string]int{"ReconnectCount": 0, "ReconnectNonce": 0, "PingInterval": 1}}})
			return
		}
		if r.URL.Path != "/ws" {
			w.WriteHeader(404)
			return
		}
		connection, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer connection.Close()
		for index, eventType := range []string{"im.message.receive_v1", "unknown.event.fixture"} {
			payload, _ := json.Marshal(map[string]any{"schema": "2.0", "header": map[string]any{
				"event_id": fmt.Sprint(index), "event_type": eventType, "app_id": "fake-id", "token": "SDK_VERIFICATION_SECRET"},
				"event": map[string]any{"message": map[string]any{"content": "SDK_PRIVATE_BODY"}}})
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
	endpoint = "ws" + strings.TrimPrefix(server.URL, "http") + "/ws?ticket=SDK_TICKET_SECRET&service_id=1&device_id=1"
	var adapter *sdkAdapter
	returned := make(chan struct{})
	observer, err := NewObserver(testApp(), Options{ConnectTimeout: 2 * time.Second,
		factory: func(app domain.App, p Options, c sdkCallbacks) (sdkClient, error) {
			client, err := newSDKClient(app, p, c, larkws.WithDomain(server.URL))
			if err == nil {
				adapter = client.(*sdkAdapter)
			}
			return &recordingSDK{sdkClient: client, returned: returned}, err
		}}, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal("constructor failed")
	}
	// Even a caller accidentally passing sensitive data to Dispatcher logging
	// cannot bypass the no-op SDK logger installed by the adapter.
	logger := adapter.dispatcher.Logger()
	logger.Debug(context.Background(), "SDK_PRIVATE_BODY")
	logger.Info(context.Background(), "ws:///?ticket=SDK_TICKET_SECRET")
	logger.Warn(context.Background(), "SDK_VERIFICATION_SECRET")
	logger.Error(context.Background(), "PRIVATE_APP_SECRET")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err = observer.Connect(ctx); err != nil {
		t.Fatal("loopback connection failed")
	}
	seen := map[int]bool{}
	for n := 0; n < 2; n++ {
		select {
		case code := <-acks:
			seen[code] = true
		case <-ctx.Done():
			t.Fatal("SDK ACK missing")
		}
	}
	if !seen[200] || !seen[500] || observer.Snapshot().ObservedEvents != 1 {
		t.Fatal("typed count/unknown ACK boundary violated")
	}
	stop, stopCancel := context.WithTimeout(context.Background(), time.Second)
	defer stopCancel()
	if observer.Close(stop) != nil || observer.Snapshot().State != "stopped" {
		t.Fatal("bounded close failed")
	}
	select {
	case <-returned:
	case <-stop.Done():
		t.Fatal("real SDK Start did not join")
	}
	fmt.Println("SDK_LOCAL_MOCK_OK")
}
