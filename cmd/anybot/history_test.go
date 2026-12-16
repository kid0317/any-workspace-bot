package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestHistoryFlagsUseExactQueryContract(t *testing.T) {
	op, raw, err := parseHistory("messages", []string{"--record-kind", "schedule_run", "--app-id", "app", "--channel-id", "chan", "--since", "2026-12-14T00:00:00Z", "--until", "2026-12-15T00:00:00Z", "--query", "中文_%'", "--page-size", "2", "--cursor", "opaque"})
	if err != nil || op != "messages_list" {
		t.Fatal(op, err)
	}
	var got map[string]any
	if json.Unmarshal(raw, &got) != nil {
		t.Fatal("invalid query JSON")
	}
	want := map[string]any{"record_kind": "schedule_run", "app_id": "app", "channel_id": "chan", "since": "2026-12-14T00:00:00Z", "until": "2026-12-15T00:00:00Z", "query": "中文_%'", "page_size": float64(2), "cursor": "opaque"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	op, raw, err = parseHistory("record", []string{"--ref", "schedule_run:slot", "--cursor", "page"})
	if err != nil || op != "record_get" || !strings.Contains(string(raw), "schedule_run:slot") {
		t.Fatal(op, string(raw), err)
	}
}

func TestHistorySessionRunAndStateFilters(t *testing.T) {
	op, raw, err := parseHistory("messages", []string{"--session-id", "session-1", "--run-id", "run-1", "--state", "failed"})
	if err != nil || op != "messages_list" {
		t.Fatal(op, err)
	}
	var got map[string]any
	if json.Unmarshal(raw, &got) != nil {
		t.Fatal("invalid query JSON")
	}
	want := map[string]any{"session_id": "session-1", "run_id": "run-1", "state": "failed", "page_size": float64(20)}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	for _, args := range [][]string{{"--session-id", strings.Repeat("x", 129)}, {"--run-id", strings.Repeat("x", 129)}, {"--state", strings.Repeat("x", 65)}} {
		if _, _, err := parseHistory("messages", args); err == nil {
			t.Fatal("overlong filter accepted", args[0])
		}
	}
}

func TestHistoryBadArgumentsFailBeforeDatabase(t *testing.T) {
	for _, args := range [][]string{
		{"messages", "--page-size", "0"}, {"messages", "--page-size", "101"},
		{"messages", "--since", "yesterday"}, {"messages", "--since", "2026-12-15T00:00:00Z", "--until", "2026-12-14T00:00:00Z"},
		{"messages", "--record-kind", "arbitrary"}, {"record"}, {"record", "--ref", "channel:some-id"},
		{"targets", "--ref", "message:some-id"}, {"messages", "extra"},
	} {
		var out, errs bytes.Buffer
		all := append([]string{"--config", "/missing-private-config", "history"}, args...)
		if run(all, &out, &errs) == 0 || !strings.Contains(errs.String(), "invalid history arguments") {
			t.Fatalf("%v: %s", args, errs.String())
		}
		if strings.Contains(errs.String(), "missing-private-config") {
			t.Fatal("private path exposed")
		}
	}
}

func TestHistoryHelpRequiresNeitherConfigNorDatabase(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"history", "--help"}, {"history", "messages", "--help"}} {
		var out, errs bytes.Buffer
		if run(args, &out, &errs) != 0 || !strings.Contains(out.String(), "history record") || errs.Len() != 0 {
			t.Fatal(args, out.String(), errs.String())
		}
	}
}

func TestHistoryResultKeyMayBeAbsentButNeverEchoesInvalidValue(t *testing.T) {
	t.Setenv("ANYBOT_TOOL_RESULT_KEY", "")
	path := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	protector, secrets, err := historyProtector(path)
	if err != nil || protector != nil || len(secrets) != 0 {
		t.Fatal("missing key should retain read-only history", err)
	}
	t.Setenv("ANYBOT_TOOL_RESULT_KEY", "BAD_PRIVATE_VALUE")
	_, _, err = historyProtector(path)
	if err == nil || strings.Contains(err.Error(), "BAD_PRIVATE_VALUE") {
		t.Fatal("invalid key handling", err)
	}
}
