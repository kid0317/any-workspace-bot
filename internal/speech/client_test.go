package speech

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

func TestBaiduAudioTranscodesToOpusAndMeasuresRealDuration(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg required")
	}
	wave, err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=0.25", "-f", "wav", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("missing bound credential")
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["text"] != "Apple. 苹果。" || body["voice"] != "5003" {
			t.Error(body)
		}
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(wave)
	}))
	defer server.Close()
	c := Client{Key: "fixture-key", Voice: "5003", Endpoint: server.URL, TempRoot: t.TempDir()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	audio, err := c.Synthesize(ctx, "Apple. 苹果。")
	if err != nil || audio.DurationMS < 200 || audio.DurationMS > 400 || len(audio.Data) == 0 || audio.Hash == "" || audio.TextHash == "" {
		t.Fatal(audio.DurationMS, err)
	}
	if string(audio.Data[:4]) != "OggS" {
		t.Fatal("not Opus in Ogg")
	}
}
func TestHTTP200JSONErrorIsNotAudioAndNeverRetried(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":100021,"message":"fixture-key must never leak"}`))
	}))
	defer s.Close()
	c := Client{Key: "fixture-key", Voice: "5003", Endpoint: s.URL, TempRoot: t.TempDir()}
	_, err := c.Synthesize(context.Background(), "hello")
	if err == nil || calls.Load() != 1 || err.Error() != "speech_provider_rejected" {
		t.Fatal(err, calls.Load())
	}
}
func TestCancellationStopsSpeechRequest(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-release }))
	defer s.Close()
	defer close(release)
	c := Client{Key: "fixture", Voice: "5003", Endpoint: s.URL, TempRoot: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := c.Synthesize(ctx, "hello"); done <- err }()
	<-entered
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancel ignored")
		}
	case <-time.After(time.Second):
		t.Fatal("speech request not stopped")
	}
}
