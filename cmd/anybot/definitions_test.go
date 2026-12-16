package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/channelconfig"
)

func TestDefinitionCLIUsesOneAuthenticatedServicePathAndDoesNotWriteOnFailure(t *testing.T) {
	var received []channelconfig.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("operation") != "definition" || r.Header.Get("Authorization") == "" {
			t.Error("missing control identity")
		}
		var req channelconfig.Request
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("bad body")
		}
		received = append(received, req)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"profile_referenced_by_group"}`))
	}))
	defer server.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	env := filepath.Join(dir, "env")
	raw := "server:\n  listen: " + strings.TrimPrefix(server.URL, "http://") + "\ndatabase:\n  host: 127.0.0.1\n  name: any_workspace_bot_dev\n  user: fixture\n  password_env: CLI_TEST_PASSWORD\n"
	_ = os.WriteFile(path, []byte(raw), 0600)
	_ = os.WriteFile(env, []byte("CLI_TEST_PASSWORD=fixture\n"), 0600)
	spec := filepath.Join(dir, "provider.json")
	_ = os.WriteFile(spec, []byte(`{"credential_version":"v2"}`), 0600)
	for _, args := range [][]string{{"profile", "set", "--name", "main", "--effort", "low"}, {"provider", "update", "--name", "provider", "--file", spec}, {"model", "delete", "--name", "provider/model"}} {
		var out bytes.Buffer
		e := runAdmin(args, path, env, &out)
		if e == nil || e.Error() != "profile_referenced_by_group" {
			t.Fatal(e)
		}
		now, _ := os.ReadFile(path)
		if string(now) != raw {
			t.Fatal("CLI wrote before server validation")
		}
	}
	if len(received) != 3 || received[0].Definition.Operation != "update" || received[0].Definition.Spec != `{"reasoning_effort":"low"}` {
		t.Fatal("legacy effort path not merged")
	}
	reader, writer, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	_, _ = writer.Write([]byte(`{"credential_version":"stdin-v2"}`))
	_ = writer.Close()
	originalStdin := os.Stdin
	os.Stdin = reader
	var stdinOut bytes.Buffer
	e = runAdmin([]string{"provider", "create", "--name", "stdin", "--file", "-"}, path, env, &stdinOut)
	os.Stdin = originalStdin
	_ = reader.Close()
	if e == nil || len(received) != 4 || received[3].Definition.Spec != `{"credential_version":"stdin-v2"}` {
		t.Fatal("stdin spec not passed literally")
	}
	for _, args := range [][]string{{"provider", "create", "--name", "x", "--api-key", "literal"}, {"profile", "update", "--name", "x", "--from", "other"}} {
		var out bytes.Buffer
		if runAdmin(args, path, env, &out) == nil {
			t.Fatal("invalid flags accepted")
		}
	}
}
