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
