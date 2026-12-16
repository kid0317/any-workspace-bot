package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"strings"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/feishuaction"
)

func historyProtector(envPath string) (*feishuaction.ResultProtector, []string, error) {
	encoded, err := config.ResolveEnvValue(envPath, "ANYBOT_TOOL_RESULT_KEY")
	if err != nil {
		return nil, nil, errors.New("history credentials unavailable")
	}
	if encoded == "" {
		return nil, nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return nil, nil, errors.New("history result key invalid")
	}
	protector, err := feishuaction.NewResultProtector([]feishuaction.KeyConfig{{Version: 1, Key: key}})
	if err != nil {
		return nil, nil, errors.New("history result key invalid")
	}
	return protector, []string{encoded}, nil
}

// parseHistory validates local flags before config or database access. Query
// revalidates the same arguments because it also serves model tool calls.
func parseHistory(command string, args []string) (string, json.RawMessage, error) {
	bad := func() (string, json.RawMessage, error) { return "", nil, errors.New("invalid history arguments") }
	fs := flag.NewFlagSet("history "+command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	values := map[string]any{}
	var app, channel, sender, session, runID, state, since, until, query, cursor, ref, kind *string
	var pageSize *int
	switch command {
	case "targets":
		app = fs.String("app-id", "", "app ID from a local history target")
		pageSize = fs.Int("page-size", 20, "1 to 100")
		cursor = fs.String("cursor", "", "next_cursor from previous page")
	case "messages":
		app = fs.String("app-id", "", "filter app ID")
		channel = fs.String("channel-id", "", "filter channel ID")
		sender = fs.String("sender-id", "", "filter sender within its app")
		session = fs.String("session-id", "", "filter recorded session ID")
		runID = fs.String("run-id", "", "filter associated product Run ID")
		state = fs.String("state", "", "filter saved message or scheduled execution state")
		since = fs.String("since", "", "inclusive RFC3339 start")
		until = fs.String("until", "", "exclusive RFC3339 end")
		query = fs.String("query", "", "literal text substring")
		kind = fs.String("record-kind", "", "message (default) or schedule_run")
		pageSize = fs.Int("page-size", 20, "1 to 100")
		cursor = fs.String("cursor", "", "next_cursor from previous page")
	case "record":
		ref = fs.String("ref", "", "message:ID, run:ID or schedule_run:ID")
		cursor = fs.String("cursor", "", "next_cursor for this record")
	default:
		return bad()
	}
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		return bad()
	}
	if pageSize != nil {
		if *pageSize < 1 || *pageSize > 100 {
			return bad()
		}
		values["page_size"] = *pageSize
	}
	if kind != nil && *kind != "" && *kind != "message" && *kind != "schedule_run" {
		return bad()
	}
	if ref != nil {
		typeName, id, ok := strings.Cut(*ref, ":")
		if !ok || (typeName != "message" && typeName != "run" && typeName != "schedule_run") || id == "" || strings.ContainsAny(id, " \t\r\n") || len(*ref) > 256 {
			return bad()
		}
		values["record_ref"] = *ref
	}
	var start, end time.Time
	if since != nil && *since != "" {
		var err error
		start, err = time.Parse(time.RFC3339, *since)
		if err != nil {
			return bad()
		}
	}
	if until != nil && *until != "" {
		var err error
		end, err = time.Parse(time.RFC3339, *until)
		if err != nil {
			return bad()
		}
	}
	if !start.IsZero() && !end.IsZero() && !start.Before(end) {
		return bad()
	}
	for name, ptr := range map[string]*string{"app_id": app, "channel_id": channel, "sender_id": sender, "session_id": session, "run_id": runID, "state": state, "since": since, "until": until, "query": query, "cursor": cursor, "record_kind": kind} {
		if ptr != nil && *ptr != "" {
			values[name] = *ptr
		}
	}
	for _, v := range []*string{app, channel, session, runID} {
		if v != nil && len(*v) > 128 {
			return bad()
		}
	}
	if (sender != nil && len(*sender) > 255) || (state != nil && len(*state) > 64) || (query != nil && len(*query) > 4096) || (cursor != nil && len(*cursor) > 4096) {
		return bad()
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return bad()
	}
	op := map[string]string{"targets": "targets_list", "messages": "messages_list", "record": "record_get"}[command]
	return op, raw, nil
}

const historyHelp = `Read local history (global --config/--env-file flags precede subcommands):
  anybot history targets [--app-id ID] [--page-size 20] [--cursor CURSOR]
  anybot history messages [--record-kind message|schedule_run] [--app-id ID] [--channel-id ID] [--sender-id ID] [--session-id ID] [--run-id ID] [--state STATE] [--since RFC3339] [--until RFC3339] [--query TEXT] [--page-size 20] [--cursor CURSOR]
  anybot history record --ref message:ID|run:ID|schedule_run:ID [--cursor CURSOR]
Output is JSON. Copy next_cursor with unchanged filters. History queries never replay tasks.
`
