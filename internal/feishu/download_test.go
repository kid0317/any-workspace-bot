package feishu

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestResourceDownloadUsesMessageEndpointAndBoundsSDKBuffer(t *testing.T) {
	var gotType, auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"code":0,"tenant_access_token":"fixture-download-token","expire":7200}`)
			return
		}
		if r.URL.Path != "/open-apis/im/v1/messages/om_source/resources/file_synthetic" {
			t.Errorf("wrong resource endpoint %s", r.URL.Path)
		}
		gotType, auth = r.URL.Query().Get("type"), r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "original bytes")
	}))
	defer server.Close()
	api := newAPI(testApp(), server.URL, server.Client())
	body, mime, err := api.Download(context.Background(), "om_source", "file_synthetic", "file", 100)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	data, _ := io.ReadAll(body)
	if string(data) != "original bytes" || mime != "text/plain" || gotType != "file" || auth != "Bearer fixture-download-token" {
		t.Fatal("download contract mismatch")
	}
	if body, _, err = api.Download(context.Background(), "om_source", "file_synthetic", "file", 3); err == nil {
		body.Close()
		t.Fatal("SDK read unbounded body")
	}
}

func TestDownloadCancellationAndPermissionFailure(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			io.WriteString(w, `{"code":0,"tenant_access_token":"fixture-cancel-token","expire":7200}`)
			return
		}
		if strings.Contains(r.URL.Path, "denied") {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"code":230006,"msg":"fixture permission denied"}`)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "partial")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	defer server.Close()
	api := newAPI(testApp(), server.URL, server.Client())
	if body, _, err := api.Download(context.Background(), "om_denied", "file_denied", "file", 100); err == nil {
		body.Close()
		t.Fatal("permission failure accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		body, _, err := api.Download(ctx, "om_stream", "file_stream", "file", 100)
		if body != nil {
			body.Close()
		}
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("resource request did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("cancel lost: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("download ignored cancellation")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("HTTP request remained active")
	}
}
