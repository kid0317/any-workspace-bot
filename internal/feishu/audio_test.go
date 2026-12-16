package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/output"
)

func TestAudioUsesSameAppOpusDurationAndNativeMessageType(t *testing.T) {
	uploads, sends := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"AUDIO_TEST_TOKEN","expire":7200}`))
		case "/open-apis/im/v1/files":
			uploads++
			if err := r.ParseMultipartForm(1024); err != nil {
				t.Error(err)
			}
			if r.FormValue("file_type") != "opus" || r.FormValue("duration") != "1234" {
				t.Error("missing actual audio shape", r.Form)
			}
			f, _, e := r.FormFile("file")
			if e != nil {
				t.Error(e)
			} else {
				b, _ := io.ReadAll(f)
				f.Close()
				if string(b) != "OggSfixture" {
					t.Error("wrong upload")
				}
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"file_key":"fixture_audio_key"}}`))
		case "/open-apis/im/v1/messages":
			sends++
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b["msg_type"] != "audio" || b["receive_id"] != "bound-chat" || b["content"] != `{"file_key":"fixture_audio_key"}` {
				t.Error(b)
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"message_id":"om_audio"}}`))
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer server.Close()
	api := newAPI(domain.App{ID: "audio-test", FeishuAppID: "cli_audio_fixture", FeishuAppSecret: "fixture"}, server.URL, server.Client())
	id, key, err := api.SendAudio(context.Background(), "bound-chat", output.Audio{Data: []byte("OggSfixture"), DurationMS: 1234})
	if err != nil || id != "om_audio" || key != "fixture_audio_key" || uploads != 1 || sends != 1 {
		t.Fatal(id, key, err, uploads, sends)
	}
}

func TestAudioUploadCancellationDoesNotSendMessage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	uploading := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"CANCEL_AUDIO_TEST","expire":7200}`))
		case "/open-apis/im/v1/files":
			close(uploading)
			<-release
		default:
			t.Error("message must not be sent", r.URL.Path)
		}
	}))
	defer server.Close()
	defer close(release)
	api := newAPI(domain.App{ID: "audio-cancel", FeishuAppID: "cli_cancel_fixture", FeishuAppSecret: "fixture"}, server.URL, server.Client())
	go func() { <-uploading; cancel() }()
	id, key, err := api.SendAudio(ctx, "bound-chat", output.Audio{Data: []byte("OggSfixture"), DurationMS: 1234})
	if !errors.Is(err, context.Canceled) || id != "" || key != "" {
		t.Fatal(id, key, err)
	}
}
