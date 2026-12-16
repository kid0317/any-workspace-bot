package runtimebridge

import (
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

func TestLoopbackLaunchPreservesArgsEnvironmentAndLargeStdio(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, listener, "python3") }()
	payload := strings.Repeat("x", 8*1024*1024+1024) + "\nnext\n"
	var out bytes.Buffer
	err = Relay(ctx, listener.Addr().String(), Launch{Args: []string{"-u", "-c", "import os,sys; assert os.environ['ANYBOT_PROVIDER_KEY']=='fixture'; sys.stdout.write(sys.stdin.read())"}, Env: map[string]string{"ANYBOT_PROVIDER_KEY": "fixture"}, Dir: t.TempDir()}, strings.NewReader(payload), &out)
	if err != nil || out.String() != payload {
		t.Fatal("remote stdio corrupted", err, out.Len())
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("bridge did not stop")
	}
}

func TestUnavailableBridgeFails(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if Relay(ctx, "127.0.0.1:0", Launch{}, strings.NewReader(""), &bytes.Buffer{}) == nil {
		t.Fatal("missing bridge accepted")
	}
}
