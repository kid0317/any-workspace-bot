// Package history projects the existing local execution ledger for read-only queries.
package history

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/feishuaction"
	"github.com/kid0317/any-workspace-bot/internal/runlog"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

const chunkBytes = 24 * 1024

type ResultReader interface {
	Open(app, session, run, call, tool string, ciphertext []byte, version int) ([]byte, error)
}

type Service struct {
	LegacySources   bool
	RunLogDirectory string
	DB              *sql.DB
	Protector       ResultReader
	Secrets         func() []string
}

type request struct {
	AppID      string `json:"app_id,omitempty"`
	ChannelID  string `json:"channel_id,omitempty"`
	SenderID   string `json:"sender_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	State      string `json:"state,omitempty"`
	Since      string `json:"since,omitempty"`
	Until      string `json:"until,omitempty"`
	Query      string `json:"query,omitempty"`
	RecordKind string `json:"record_kind,omitempty"`
	RecordRef  string `json:"record_ref,omitempty"`
	PageSize   int    `json:"page_size,omitempty"`
	Cursor     string `json:"cursor,omitempty"`
}

type cursor struct {
	Signature string `json:"signature"`
	Time      string `json:"time,omitempty"`
	ID        string `json:"id,omitempty"`
	Offset    int    `json:"offset,omitempty"`
	Hash      string `json:"hash,omitempty"`
}

func safeError(code string) error { return errors.New(code) }
func digest(raw []byte) string    { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }
func encodeCursor(c cursor) string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}
func (s Service) safe(raw json.RawMessage) json.RawMessage {
	var secrets []string
	if s.Secrets != nil {
		secrets = s.Secrets()
	}
	return enginegateway.SafeHistoryJSON(raw, secrets...)
}

func parse(operation string, raw json.RawMessage) (request, cursor, string, error) {
	var r request
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil || d.Decode(new(any)) != io.EOF {
		return r, cursor{}, "", safeError("invalid_arguments")
	}
	if r.PageSize == 0 {
		r.PageSize = 20
	}
	if r.PageSize < 1 || r.PageSize > 100 || len(r.Query) > 4096 || len(r.AppID) > 128 || len(r.ChannelID) > 128 || len(r.SenderID) > 256 || len(r.RunID) > 128 || len(r.SessionID) > 128 || len(r.State) > 64 {
		return r, cursor{}, "", safeError("invalid_arguments")
	}
	var since, until time.Time
	var err error
	if r.Since != "" {
		since, err = time.Parse(time.RFC3339Nano, r.Since)
		if err != nil {
			return r, cursor{}, "", safeError("invalid_arguments")
		}
	}
	if r.Until != "" {
		until, err = time.Parse(time.RFC3339Nano, r.Until)
		if err != nil || (!since.IsZero() && !until.After(since)) {
			return r, cursor{}, "", safeError("invalid_arguments")
		}
	}
	if operation != "targets_list" && operation != "messages_list" && operation != "record_get" {
		return r, cursor{}, "", safeError("invalid_operation")
	}
	if r.RecordKind != "" && r.RecordKind != "message" && r.RecordKind != "schedule_run" {
		return r, cursor{}, "", safeError("invalid_arguments")
	}
	if operation == "record_get" {
		kind, id, ok := strings.Cut(r.RecordRef, ":")
		if !ok || (kind != "message" && kind != "run" && kind != "schedule_run") || id == "" || len(id) > 128 || strings.Contains(id, ":") || strings.IndexFunc(id, unicode.IsSpace) >= 0 {
			return r, cursor{}, "", safeError("invalid_record_ref")
		}
	}
	identity := r
	identity.Cursor = ""
	identity.PageSize = 0
	if identity.RecordKind == "message" {
		identity.RecordKind = ""
	}
	encoded, _ := json.Marshal(identity)
	signature := digest(append([]byte(operation+":"), encoded...))
	var c cursor
	if r.Cursor != "" {
		b, e := base64.RawURLEncoding.DecodeString(r.Cursor)
		if len(r.Cursor) > 4096 || e != nil || json.Unmarshal(b, &c) != nil || c.Signature != signature {
			return r, cursor{}, "", safeError("invalid_cursor")
		}
		if operation == "record_get" {
			if c.Offset < 0 || len(c.Hash) != 64 {
				return r, cursor{}, "", safeError("invalid_cursor")
			}
		} else if _, e = time.Parse(time.RFC3339Nano, c.Time); e != nil || c.ID == "" || len(c.ID) > 256 {
			return r, cursor{}, "", safeError("invalid_cursor")
		}
	}
	return r, c, signature, nil
}

// Query is shared by the administrator CLI and the bound tool executor. It is read-only.
func (s Service) Query(ctx context.Context, operation string, raw json.RawMessage) (json.RawMessage, error) {
	r, c, signature, err := parse(operation, raw)
	if err != nil {
		return nil, err
	}
	if s.DB == nil {
		return nil, safeError("history_unavailable")
	}
	if operation == "record_get" {
		record, err := s.record(ctx, r.RecordRef)
		if err != nil {
			return nil, err
		}
		body, _ := json.Marshal(record)
		body = s.safe(body)
		hash := digest(body)
		if c.Hash != "" && c.Hash != hash {
			return nil, safeError("record_changed")
		}
		if c.Offset > len(body) || (c.Offset < len(body) && !utf8.RuneStart(body[c.Offset])) {
			return nil, safeError("invalid_cursor")
		}
		if len(body) <= chunkBytes && r.Cursor == "" {
			return json.Marshal(map[string]any{"record_ref": r.RecordRef, "record": json.RawMessage(body)})
		}
		end := c.Offset + chunkBytes
		if end > len(body) {
			end = len(body)
		}
		for end > c.Offset && end < len(body) && !utf8.RuneStart(body[end]) {
			end--
		}
		out := map[string]any{"record_ref": r.RecordRef, "format": "json_chunk", "content_sha256": hash, "total_bytes": len(body), "content_chunk": string(body[c.Offset:end])}
		if end < len(body) {
			r.Cursor = encodeCursor(cursor{Signature: signature, Offset: end, Hash: hash})
			out["next_cursor"] = r.Cursor
			out["next_action"] = nextAction(operation, r)
		}
		return json.Marshal(out)
	}
	var records []map[string]any
	if operation == "targets_list" {
		records, err = s.targets(ctx, r, c)
	} else {
		records, err = s.messages(ctx, r, c)
	}
	if err != nil {
		return nil, err
	}
	out := map[string]any{"items": records}
	if len(records) > r.PageSize {
		records = records[:r.PageSize]
		out["items"] = records
		last := records[len(records)-1]
		id := str(last["id"])
		if operation == "targets_list" {
			id = str(last["cursor_id"])
		}
		r.Cursor = encodeCursor(cursor{Signature: signature, Time: str(last["created_at"]), ID: id})
		out["next_cursor"] = r.Cursor
		out["next_action"] = nextAction(operation, r)
	}
	body, _ := json.Marshal(out)
	return s.safe(body), nil
}

func nextAction(operation string, r request) map[string]any {
	return map[string]any{"tool": "history." + operation, "arguments": r}
}
func str(v any) string { s, _ := v.(string); return s }

func (s Service) rows(ctx context.Context, query string, args ...any) ([]map[string]any, error) {
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, safeError("history_unavailable")
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, safeError("history_unavailable")
	}
	out := make([]map[string]any, 0)
	for rows.Next() {
		values := make([]any, len(columns))
		ptr := make([]any, len(columns))
		for i := range values {
			ptr[i] = &values[i]
		}
		if rows.Scan(ptr...) != nil {
			return nil, safeError("history_unavailable")
		}
		record := map[string]any{}
		for i, name := range columns {
			v := values[i]
			if t, ok := v.(time.Time); ok {
				v = t.UTC().Format(time.RFC3339Nano)
			}
			if b, ok := v.([]byte); ok && name != "result_enc" {
				v = string(b)
			}
			if (strings.HasSuffix(name, "_json") || name == "input_message_ids") && v != nil {
				var decoded any
				decoder := json.NewDecoder(strings.NewReader(str(v)))
				decoder.UseNumber()
				if decoder.Decode(&decoded) == nil {
					v = decoded
				}
			}
			record[name] = v
		}
		out = append(out, record)
	}
	if rows.Err() != nil {
		return nil, safeError("history_unavailable")
	}
	return out, nil
}

func pageWhere(r request, c cursor, app, channel, sender, created, id, text1, text2, run, session, state string) (string, []any) {
	parts := []string{"1=1"}
	args := []any{}
	for _, f := range []struct{ column, value string }{{app, r.AppID}, {channel, r.ChannelID}, {sender, r.SenderID}, {run, r.RunID}, {session, r.SessionID}, {state, r.State}} {
		if f.value != "" {
			parts = append(parts, f.column+"=?")
			args = append(args, f.value)
		}
	}
	if r.Since != "" {
		t, _ := time.Parse(time.RFC3339Nano, r.Since)
		parts = append(parts, created+">=?")
		args = append(args, t)
	}
	if r.Until != "" {
		t, _ := time.Parse(time.RFC3339Nano, r.Until)
		parts = append(parts, created+"<?")
		args = append(args, t)
	}
	if r.Query != "" {
		parts = append(parts, "(LOCATE(?,"+text1+")>0 OR LOCATE(?,"+text2+")>0)")
		args = append(args, r.Query, r.Query)
	}
	if c.ID != "" {
		t, _ := time.Parse(time.RFC3339Nano, c.Time)
		parts = append(parts, "("+created+">? OR ("+created+"=? AND "+id+">?))")
		args = append(args, t, t, c.ID)
	}
	args = append(args, r.PageSize+1)
	return " WHERE " + strings.Join(parts, " AND ") + " ORDER BY " + created + "," + id + " LIMIT ?", args
}

func (s Service) targets(ctx context.Context, r request, c cursor) ([]map[string]any, error) {
	// An App without a channel is still discoverable. This stable composite key
	// is only a page position, never an invented message/run reference.
	created := "COALESCE(c.created_at,a.created_at)"
	id := "CONCAT(a.id,':',COALESCE(c.id,''))"
	where, args := pageWhere(r, c, "a.id", "c.id", "''", created, id, "a.name", "a.name", "''", "''", "''")
	return s.rows(ctx, "SELECT "+created+" AS created_at,"+id+" AS cursor_id,a.id AS app_id,a.name AS app_name,a.enabled,c.id AS channel_id,c.chat_type,c.chat_id FROM apps a LEFT JOIN chat_groups c ON c.app_id=a.id"+where, args...)
}

func (s Service) messages(ctx context.Context, r request, c cursor) ([]map[string]any, error) {
	var records []map[string]any
	var err error
	if r.RecordKind == "schedule_run" {
		where, args := pageWhere(r, c, "t.app_id", "t.chat_group_id", "t.creator_open_id", "sr.created_at", "sr.id", "COALESCE(sr.payload_text,'')", "COALESCE(x.final_text,'')", "l.product_run_id", "x.session_id", "COALESCE(l.state,sr.state)")
		records, err = s.rows(ctx, "SELECT sr.id,sr.created_at,t.app_id,t.chat_group_id AS channel_id,sr.task_id,sr.kind,sr.silent,sr.scheduled_for,COALESCE(l.state,sr.state) AS state,COALESCE(l.error_code,sr.error_code) AS error_code,l.product_run_id,LEFT(sr.payload_text,2048) AS payload,CHAR_LENGTH(sr.payload_text)>2048 AS payload_truncated,CASE WHEN l.scheduled_run_id IS NULL THEN 'legacy' ELSE 'current' END AS source FROM scheduled_task_runs sr JOIN scheduled_tasks t ON t.id=sr.task_id LEFT JOIN awb_schedule_links l ON l.scheduled_run_id=sr.id LEFT JOIN awb_runs x ON x.id=l.product_run_id"+where, args...)
		for _, item := range records {
			item["record_ref"] = "schedule_run:" + str(item["id"])
			if item["source"] == "legacy" {
				item["missing_fields"] = []string{"product_run_association"}
			}
			if id := str(item["product_run_id"]); id != "" {
				item["run_ref"] = "run:" + id
			}
		}
	} else {
		where, args := pageWhere(r, c, "c.app_id", "c.id", "m.sender_open_id", "m.created_at", "m.id", "m.user_content", "COALESCE(m.assistant_content,'')", "r.run_id", "x.session_id", "m.status")
		records, err = s.rows(ctx, "SELECT m.id,m.created_at,c.app_id,c.id AS channel_id,c.chat_type,m.sender_open_id,LEFT(m.user_content,2048) AS user_content,CHAR_LENGTH(m.user_content)>2048 AS user_content_truncated,LEFT(m.assistant_content,2048) AS assistant_content,CHAR_LENGTH(m.assistant_content)>2048 AS assistant_content_truncated,m.status,m.error_code,r.run_id,r.kind AS input_kind,r.command_kind,CASE WHEN r.message_id IS NULL OR r.reason='legacy_import' THEN 'legacy' ELSE 'current' END AS source FROM messages m JOIN chat_groups c ON c.id=m.chat_group_id LEFT JOIN awb_receipts r ON r.message_id=m.id LEFT JOIN awb_runs x ON x.id=r.run_id"+where, args...)
		for _, item := range records {
			item["record_ref"] = "message:" + str(item["id"])
			if id := str(item["run_id"]); id != "" {
				item["run_ref"] = "run:" + id
				item["answer_ref"] = "run:" + id
			} else {
				item["answer_ref"] = item["record_ref"]
			}
			if item["source"] == "legacy" {
				item["missing_fields"] = []string{"run_association", "session_association"}
			}
		}
	}
	return records, err
}

func (s Service) one(ctx context.Context, query string, args ...any) (map[string]any, error) {
	rows, err := s.rows(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, safeError("not_found")
	}
	return rows[0], nil
}

const messageDetail = "SELECT m.id,m.created_at,c.app_id,c.id AS channel_id,c.chat_type,m.feishu_event_id,m.feishu_user_message_id,m.feishu_bot_message_id,m.sender_open_id,m.user_content,m.assistant_content,m.input_parts_json,m.status,m.error_code,m.completed_at,r.run_id,r.kind AS input_kind,r.command_kind,r.effect_state,r.reply_state,r.reply_message_id,CASE WHEN r.message_id IS NULL OR r.reason='legacy_import' THEN 'legacy' ELSE 'current' END AS source FROM messages m JOIN chat_groups c ON c.id=m.chat_group_id LEFT JOIN awb_receipts r ON r.message_id=m.id WHERE m.id=?"
const attachmentSelect = "SELECT id,message_id,ordinal,kind,original_name,mime_type,size_bytes,sha256,local_relpath,state,error_code,expires_at FROM awb_attachments"
const scheduleDetail = "SELECT sr.id,sr.created_at,t.app_id,t.chat_group_id AS channel_id,sr.task_id,sr.task_version,sr.kind,sr.silent,sr.scheduled_for,sr.payload_text,sr.exit_code,sr.output_bytes,sr.output_truncated,sr.started_at,sr.completed_at,COALESCE(l.state,sr.state) AS state,COALESCE(l.error_code,sr.error_code) AS error_code,l.product_run_id,b.profile_json,CASE WHEN l.scheduled_run_id IS NULL THEN 'legacy' ELSE 'current' END AS source FROM scheduled_task_runs sr JOIN scheduled_tasks t ON t.id=sr.task_id LEFT JOIN awb_schedule_links l ON l.scheduled_run_id=sr.id LEFT JOIN awb_task_bindings b ON b.task_id=sr.task_id AND b.task_version=sr.task_version WHERE sr.id=?"

func publicProfile(record map[string]any) {
	if p, ok := record["profile_json"].(map[string]any); ok {
		profile := map[string]any{}
		for _, key := range []string{"ID", "Engine", "Provider", "Model", "RuntimeVersion", "ToolCatalog"} {
			if v, ok := p[key]; ok {
				profile[key] = v
			}
		}
		record["profile"] = profile
	}
	delete(record, "profile_json")
}

func (s Service) record(ctx context.Context, ref string) (map[string]any, error) {
	kind, id, _ := strings.Cut(ref, ":")
	var record map[string]any
	var err error
	switch kind {
	case "message":
		record, err = s.one(ctx, messageDetail, id)
		if err != nil {
			return nil, err
		}
		record["attachments"], err = s.rows(ctx, attachmentSelect+" WHERE message_id=? ORDER BY ordinal,id", id)
		if run := str(record["run_id"]); run != "" {
			record["run_ref"] = "run:" + run
			record["answer_ref"] = "run:" + run
		} else {
			record["answer_ref"] = ref
		}
		if record["source"] == "legacy" {
			record["missing_fields"] = []string{"run_association", "session_association"}
			if s.LegacySources {
				record["legacy_attachments"], err = s.rows(ctx, `SELECT id,message_id,kind,original_name_safe,observed_mime,byte_size,sha256,relative_path,state,error_code,source_ref_key_version FROM attachments WHERE message_id=? ORDER BY created_at,id`, id)
				if err != nil {
					return nil, err
				}
				record["legacy_usage"], err = s.rows(ctx, `SELECT u.thread_id,u.turn_id,u.input_tokens,u.output_tokens,u.cached_input_tokens,u.reasoning_output_tokens,u.total_tokens FROM turn_usage_ledger u JOIN messages m ON m.trace_id=u.trace_id WHERE m.id=? ORDER BY u.turn_id`, id)
				if err != nil {
					return nil, err
				}
				record["legacy_tools"], err = s.rows(ctx, `SELECT f.id,f.thread_id,f.turn_id,f.call_id,f.tool,f.state,f.error_code,f.result_key_version,f.object_id_digest FROM feishu_action_calls f JOIN turn_usage_ledger u ON u.thread_id=f.thread_id AND u.turn_id=f.turn_id JOIN messages m ON m.trace_id=u.trace_id WHERE m.id=? ORDER BY f.created_at,f.id`, id)
				if err != nil {
					return nil, err
				}
				record["legacy_result_status"] = "original_encrypted_results_and_key_versions_retained"
			}
		}
	case "schedule_run":
		record, err = s.one(ctx, scheduleDetail, id)
		if err != nil {
			return nil, err
		}
		publicProfile(record)
		missing := []string{}
		if record["source"] == "legacy" {
			missing = append(missing, "product_run_association")
		}
		if _, ok := record["profile"]; !ok {
			missing = append(missing, "profile_snapshot")
		}
		if run := str(record["product_run_id"]); run != "" {
			record["run_ref"] = "run:" + run
		}
		if record["payload_text"] == nil {
			missing = append(missing, "payload_text")
		}
		if len(missing) > 0 {
			record["missing_fields"] = missing
		}
	case "run":
		record, err = s.one(ctx, "SELECT r.id,r.created_at,r.app_id,r.channel_id,r.session_id,r.state,r.error_code,r.profile_json,r.input_message_ids,r.group_history_json,r.final_text,r.usage_json,r.native_execution_json,r.delivery_state,r.started_at,r.completed_at,s.native_id,s.state AS session_state FROM awb_runs r LEFT JOIN awb_sessions s ON s.id=r.session_id WHERE r.id=?", id)
		if err != nil {
			return nil, err
		}
		record["source"] = "current"
		publicProfile(record)
		record["inputs"], err = s.rows(ctx, "SELECT m.id,m.created_at,m.user_content,m.status FROM messages m JOIN awb_receipts r ON r.message_id=m.id WHERE r.run_id=? ORDER BY m.created_at,m.id", id)
		if err != nil {
			return nil, err
		}
		record["tools"], err = s.actions(ctx, id)
		if err != nil {
			return nil, err
		}
		record["deliveries"], err = s.rows(ctx, "SELECT kind,segment,state,feishu_message_id,error_code FROM awb_delivery_slots WHERE run_id=? ORDER BY CASE WHEN kind='work' THEN -1 ELSE segment END,CASE WHEN kind IN ('text_fallback','reply_fallback') THEN 1 ELSE 0 END,kind", id)
		if err != nil {
			return nil, err
		}
		record["schedule_runs"], err = s.rows(ctx, "SELECT l.scheduled_run_id,l.task_id,l.task_version,l.state,l.error_code,sr.kind,sr.silent,sr.scheduled_for,sr.exit_code,sr.output_bytes,sr.output_truncated FROM awb_schedule_links l JOIN scheduled_task_runs sr ON sr.id=l.scheduled_run_id WHERE l.product_run_id=? ORDER BY l.created_at,l.scheduled_run_id", id)
		if err != nil {
			return nil, err
		}
		record["attachments"], err = s.rows(ctx, attachmentSelect+" WHERE message_id IN (SELECT message_id FROM awb_receipts WHERE run_id=?) ORDER BY message_id,ordinal,id", id)
		if err == nil && str(record["session_id"]) != "" {
			record["session_usage"], err = storage.ReadSessionUsage(ctx, s.DB, str(record["session_id"]), s.LegacySources)
		}
		if err == nil && s.RunLogDirectory != "" {
			entries, readErr := runlog.Read(s.RunLogDirectory, id)
			if readErr != nil {
				record["local_trajectory_status"] = "unavailable"
			} else {
				record["local_trajectory_path"] = runlog.Path(s.RunLogDirectory, id)
				record["local_trajectory"] = entries
			}
		}
	default:
		return nil, safeError("invalid_record_ref")
	}
	if err != nil {
		return nil, err
	}
	record["record_ref"] = ref
	record["record_kind"] = kind
	return record, nil
}

func (s Service) actions(ctx context.Context, run string) ([]map[string]any, error) {
	rows, err := s.rows(ctx, "SELECT id,app_id,session_id,run_id,call_id,tool,arguments_digest,arguments_json,state,result_enc,result_key_version,error_code,created_at,completed_at FROM awb_tool_actions WHERE run_id=? ORDER BY created_at,id", run)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		ciphertext, _ := r["result_enc"].([]byte)
		delete(r, "result_enc")
		version := 0
		switch v := r["result_key_version"].(type) {
		case int64:
			version = int(v)
		case int:
			version = v
		}
		delete(r, "result_key_version")
		if r["arguments_json"] == nil {
			r["arguments_status"] = "unavailable_legacy_digest_only"
		}
		r["result_status"] = "unavailable"
		if strings.HasPrefix(str(r["tool"]), "history.") {
			r["result_status"] = "not_retained_read_only_query"
		} else if len(ciphertext) > 0 {
			r["result_status"] = "unreadable"
			if s.Protector != nil {
				body, e := s.Protector.Open(str(r["app_id"]), str(r["session_id"]), str(r["run_id"]), str(r["call_id"]), str(r["tool"]), ciphertext, version)
				if e == nil {
					var result any
					decoder := json.NewDecoder(bytes.NewReader(body))
					decoder.UseNumber()
					if decoder.Decode(&result) != nil {
						result = string(body)
					}
					r["result"] = result
					r["result_status"] = "available"
				}
			}
		}
	}
	return rows, nil
}

// Execute adds only the query audit to the existing action ledger. The returned
// historical body is deliberately not copied into another encrypted result.
func (s Service) Execute(ctx context.Context, route feishuaction.Route, call toolcatalog.ToolCall) (toolcatalog.ToolResult, error) {
	operation := strings.TrimPrefix(call.Tool, "history.")
	if route.AppID == "" || route.ChatGroupID == "" || call.SessionID == "" || call.RunID == "" || call.CallID == "" || s.DB == nil {
		return toolcatalog.ToolResult{}, safeError("history_route_invalid")
	}
	args := s.safe(call.Arguments)
	_, err := s.DB.ExecContext(ctx, "INSERT INTO awb_tool_actions (id,app_id,channel_key,chat_group_id,session_id,run_id,call_id,tool,arguments_digest,arguments_json,state) VALUES (?,?,?,?,?,?,?,?,?,?,'claimed')", uuid.NewString(), route.AppID, route.ChannelKey, route.ChatGroupID, call.SessionID, call.RunID, call.CallID, "history."+operation, digest(call.Arguments), []byte(args))
	if err != nil {
		return toolcatalog.ToolResult{}, safeError("history_audit_failed")
	}
	body, queryErr := s.Query(ctx, operation, call.Arguments)
	state := "succeeded"
	if queryErr != nil {
		state = "rejected"
		body, _ = json.Marshal(map[string]string{"error_code": queryErr.Error()})
	}
	var value map[string]any
	_ = json.Unmarshal(body, &value)
	refs := []string{}
	if ref := str(value["record_ref"]); ref != "" {
		refs = append(refs, ref)
	}
	if items, ok := value["items"].([]any); ok {
		for _, item := range items {
			if m, ok := item.(map[string]any); ok {
				if ref := str(m["record_ref"]); ref != "" {
					refs = append(refs, ref)
				}
			}
		}
	}
	audit, _ := json.Marshal(map[string]any{"query": json.RawMessage(args), "source_refs": refs})
	write, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	_, err = s.DB.ExecContext(write, "UPDATE awb_tool_actions SET state=?,arguments_json=?,completed_at=CURRENT_TIMESTAMP(3) WHERE app_id=? AND session_id=? AND run_id=? AND call_id=? AND state='claimed'", state, []byte(audit), route.AppID, call.SessionID, call.RunID, call.CallID)
	if err != nil {
		return toolcatalog.ToolResult{}, safeError("history_audit_failed")
	}
	return toolcatalog.ToolResult{Success: queryErr == nil, ContentItems: []toolcatalog.ToolContentItem{{Type: "text", Text: string(body)}}}, nil
}
