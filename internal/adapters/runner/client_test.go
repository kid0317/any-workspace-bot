package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func blockedClient(t *testing.T) *Client {
	t.Helper()
	c, err := Start([]string{"python3", "-c", "import time;time.sleep(60)"}, os.Environ(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if !c.Close(ctx) {
			t.Error("fixture cleanup unconfirmed")
		}
	})
	return c
}

func TestCallContextBoundsPipeBackpressure(t *testing.T) {
	for _, mode := range []string{"deadline", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			c := blockedClient(t)
			ctx, cancel := context.WithCancel(context.Background())
			if mode == "deadline" {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
			} else {
				time.AfterFunc(100*time.Millisecond, cancel)
			}
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := c.Call(ctx, "large", map[string]string{"data": strings.Repeat("x", 512*1024)})
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("stalled pipe succeeded")
				}
			case <-time.After(time.Second):
				t.Fatal("RPC context did not interrupt blocked pipe write")
			}
			if !c.Alive() {
				t.Fatal("timeout killed the shared process")
			}
			short, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer stop()
			_, err := c.Call(short, "after-partial-frame", map[string]string{})
			if err == nil || err.Error() != "runner_write_unconfirmed" {
				t.Fatalf("damaged stream accepted another frame: %v", err)
			}
		})
	}
}

func TestCallDeadlineWhileWriterIsOccupied(t *testing.T) {
	c := blockedClient(t)
	c.writer <- struct{}{}
	defer func() { <-c.writer }()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.Call(ctx, "waiting", nil); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("occupied writer accepted a request")
		}
	case <-time.After(time.Second):
		t.Fatal("writer lock ignored caller deadline")
	}
}

func TestCancelledCallDoesNotSubmitRequest(t *testing.T) {
	root := t.TempDir()
	script := filepath.Join(root, "echo.py")
	if err := os.WriteFile(script, []byte("import sys,json,pathlib\nfor line in sys.stdin:\n r=json.loads(line)\n with open('methods','a') as f:f.write(r['method']+'\\n')\n print(json.dumps({'id':r['id'],'result':{}}),flush=True)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Start([]string{"python3", script}, os.Environ(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		c.Close(ctx)
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = c.Call(ctx, "must-not-send", nil); err == nil {
		t.Fatal("cancelled call succeeded")
	}
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err = c.Call(ctx, "ok", nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "methods"))
	if err != nil || string(raw) != "ok\n" {
		t.Fatalf("cancelled request was submitted: %q %v", raw, err)
	}
}

func TestClientCorrelatesRepliesAndClosesOwnedProcess(t *testing.T) {
	script := filepath.Join(t.TempDir(), "fixture.py")
	err := os.WriteFile(script, []byte("import sys,json\nfor line in sys.stdin:\n r=json.loads(line)\n print(json.dumps({'id':r['id'],'result':{'echo':r['method']}}),flush=True)\n"), 0600)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Start([]string{"python3", script}, os.Environ(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, name := range []string{"configure", "interrupt"} {
		raw, err := c.Call(ctx, name, map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		var v struct{ Echo string }
		if json.Unmarshal(raw, &v) != nil || v.Echo != name {
			t.Fatal("reply correlation failed")
		}
	}
	if !c.Close(ctx) {
		t.Fatal("own process did not exit")
	}
}

func TestLargeFrameThenNextRPCOnSameProcess(t *testing.T) {
	script := filepath.Join(t.TempDir(), "echo.py")
	if err := os.WriteFile(script, []byte("import sys,json\nfor line in sys.stdin:\n r=json.loads(line)\n print(json.dumps({'id':r['id'],'result':r['params']}),flush=True)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Start([]string{"python3", script}, os.Environ(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if !c.Close(ctx) {
			t.Error("cleanup unconfirmed")
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, payload := range []string{strings.Repeat("x", 8*1024*1024+1024), "next-response"} {
		raw, err := c.Call(ctx, "echo", map[string]string{"payload": payload})
		if err != nil {
			t.Fatal(err)
		}
		var got struct{ Payload string }
		if json.Unmarshal(raw, &got) != nil || got.Payload != payload {
			t.Fatal("large frame or following RPC damaged")
		}
	}
}

func TestClientDoesNotInheritUnrelatedProviderCredentials(t *testing.T) {
	env := Environment([]string{"PATH=/usr/bin", "HOME=/tmp/home", "UNRELATED_PROVIDER_KEY=secret", "ANTHROPIC_API_KEY=wrong"}, map[string]string{"ANYBOT_PROVIDER_KEY": "own"})
	if len(env) != 3 {
		t.Fatalf("unexpected environment names, count=%d", len(env))
	}
}
