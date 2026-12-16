package history

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/feishuaction"
	"github.com/kid0317/any-workspace-bot/internal/storage"
)

// This opt-in L2 fixture only creates disabled synthetic Apps. No external
// messages or real task execution is involved; the parent applies migrations.
func TestS07MySQLHistoryStorageAndQueries(t *testing.T) {
	if os.Getenv("ANYBOT_MYSQL_INTEGRATION") != "1" {
		t.Skip("explicit development MySQL opt-in required")
	}
	path, env := os.Getenv("ANYBOT_INTEGRATION_CONFIG"), os.Getenv("ANYBOT_INTEGRATION_ENV_FILE")
	if path == "" || env == "" {
		t.Fatal("explicit integration configuration required")
	}
	cfg, err := config.Load(path, env)
	if err != nil {
		t.Fatal("integration configuration invalid")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	store, err := storage.Open(ctx, cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.VerifySchema(ctx); err != nil {
		t.Fatal(err)
	}
	app, other, channel, otherChannel := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	session, run, scriptRun, task, skipped, completed := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	legacySlot := uuid.NewString()
	message1, message2, legacy, otherMessage := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		queries := []string{
			`DELETE FROM awb_delivery_slots WHERE run_id IN (SELECT id FROM awb_runs WHERE app_id IN (?,?))`,
			`DELETE FROM awb_tool_actions WHERE app_id IN (?,?)`,
			`DELETE FROM awb_schedule_links WHERE task_id IN (SELECT id FROM scheduled_tasks WHERE app_id IN (?,?))`,
			`DELETE FROM awb_task_bindings WHERE task_id IN (SELECT id FROM scheduled_tasks WHERE app_id IN (?,?))`,
			`DELETE FROM scheduled_task_runs WHERE task_id IN (SELECT id FROM scheduled_tasks WHERE app_id IN (?,?))`,
			`DELETE FROM scheduled_tasks WHERE app_id IN (?,?)`,
			`DELETE FROM awb_attachments WHERE message_id IN (SELECT m.id FROM messages m JOIN chat_groups c ON c.id=m.chat_group_id WHERE c.app_id IN (?,?))`,
			`DELETE FROM awb_receipts WHERE app_id IN (?,?)`,
			`DELETE FROM awb_runs WHERE app_id IN (?,?)`,
			`DELETE FROM awb_sessions WHERE app_id IN (?,?)`,
			`DELETE FROM messages WHERE chat_group_id IN (SELECT id FROM chat_groups WHERE app_id IN (?,?))`,
			`DELETE FROM chat_groups WHERE app_id IN (?,?)`,
			`DELETE FROM apps WHERE id IN (?,?)`,
		}
		for _, q := range queries {
			if _, e := store.DB.ExecContext(cleanup, q, app, other); e != nil {
				t.Error("synthetic history cleanup failed")
			}
		}
	})
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := store.DB.ExecContext(ctx, q, args...); e != nil {
			t.Fatalf("synthetic history setup failed: %v", e)
		}
	}
	for _, a := range []string{app, other} {
		exec(`INSERT INTO apps (id,name,feishu_app_id,feishu_app_secret,workspace_dir,workspace_mode,model,reasoning_effort,group_message_trigger_mode,enabled) VALUES (?,?,?,?,?,'work','fixture','high','all',FALSE)`, a, "s07-fixture-"+a, "cli_"+a, "synthetic-not-real", t.TempDir())
	}
	exec(`INSERT INTO chat_groups (id,app_id,chat_type,chat_id) VALUES (?,?,'group',?),(?,?,'group',?)`, channel, app, "chat-"+channel, otherChannel, other, "chat-"+otherChannel)
	profile := `{"ID":"history-fixture","Engine":"codex","Provider":"glm","Model":"fixture-model","CredentialRef":"DO_NOT_EXPOSE_PROFILE"}`
	exec(`INSERT INTO awb_sessions (id,app_id,channel_id,workspace_dir,profile_json,engine,native_id,state) VALUES (?,?,?,?,?,'codex','fixture-native','archived')`, session, app, channel, t.TempDir(), profile)
	created := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	for _, m := range []struct{ id, ch, input, answer string }{{message1, channel, "中文 needle %_ question one", "shared Batch answer"}, {message2, channel, "question two", "shared Batch answer"}, {legacy, channel, "legacy content", "legacy answer"}, {otherMessage, otherChannel, "other app needle", "other answer"}} {
		exec(`INSERT INTO messages (id,trace_id,chat_group_id,feishu_event_id,feishu_user_message_id,user_content,assistant_content,status,created_at) VALUES (?,?,?,?,?,?,?,'succeeded',?)`, m.id, strings.ReplaceAll(uuid.NewString(), "-", ""), m.ch, "event-"+m.id, "platform-"+m.id, m.input, m.answer, created)
	}
	exec(`INSERT INTO awb_runs (id,session_id,channel_id,app_id,state,profile_json,input_message_ids,final_text,usage_json,delivery_state) VALUES (?,?,?,?,'succeeded',?,?,?,?,'failed')`, run, session, channel, app, profile, `["`+message1+`","`+message2+`"]`, "shared Batch answer", `{"InputTokens":10,"OutputTokens":4,"Source":"fixture"}`)
	for _, m := range []string{message1, message2} {
		exec(`INSERT INTO awb_receipts (app_id,feishu_message_id,message_id,received_at,kind,state,run_id) VALUES (?,?,?,?,'text','succeeded',?)`, app, "platform-"+m, m, created, run)
	}
	exec(`INSERT INTO awb_delivery_slots (run_id,kind,segment,state,error_code) VALUES (?,'card',0,'failed','synthetic_delivery_failure')`, run)
	p, err := feishuaction.NewResultProtector([]feishuaction.KeyConfig{{Version: 1, Key: []byte(strings.Repeat("k", 32))}})
	if err != nil {
		t.Fatal(err)
	}
	sealed, version, err := p.Seal(app, session, run, "fixture-call", "feishu.message_send_current_channel", []byte(`{"message_id":"fixture-sent","preview_token":"DO_NOT_EXPOSE_TOKEN"}`))
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO awb_tool_actions (id,app_id,channel_key,chat_group_id,session_id,run_id,call_id,tool,arguments_digest,arguments_json,state,result_enc,result_key_version) VALUES (?,?,?,?,?,?,'fixture-call','feishu.message_send_current_channel',?,?,'succeeded',?,?)`, uuid.NewString(), app, channel, channel, session, run, strings.Repeat("a", 64), `{"text":"actual synthetic parameters"}`, sealed, version)
	exec(`INSERT INTO scheduled_tasks (id,app_id,chat_group_id,creator_open_id_hmac,kind,cron_expression,timezone,payload_text,silent,enabled,version) VALUES (?,?,?,?,'script','* * * * *','UTC','printf fixture',TRUE,FALSE,1)`, task, app, channel, strings.Repeat("a", 64))
	exec(`INSERT INTO awb_task_bindings (task_id,task_version,profile_json,workspace_dir,catalog,os_identity) VALUES (?,1,?,?,'none','fixture')`, task, profile, t.TempDir())
	exec(`INSERT INTO awb_runs (id,session_id,channel_id,app_id,state,profile_json,input_message_ids,final_text,delivery_state) VALUES (?,NULL,?,?,'succeeded',?,'[]','fixture script output','skipped_silent')`, scriptRun, channel, app, profile)
	exec(`INSERT INTO scheduled_task_runs (id,task_id,scheduled_for,task_version,kind,silent,payload_text,state,created_at) VALUES (?,?,?,1,'script',TRUE,'printf fixture','skipped',?),(?,?,?,1,'script',TRUE,'printf fixture','succeeded',?)`, skipped, task, created, created, completed, task, created.Add(time.Minute), created)
	exec(`INSERT INTO awb_schedule_links (scheduled_run_id,product_run_id,task_id,task_version,claim_token,state) VALUES (?,NULL,?,1,?,'skipped_missed'),(?,?,?,1,?,'succeeded')`, skipped, task, uuid.NewString(), completed, scriptRun, task, uuid.NewString())
	exec(`INSERT INTO scheduled_task_runs (id,task_id,scheduled_for,task_version,kind,silent,payload_text,state,created_at) VALUES (?,?,?,2,'script',TRUE,NULL,'skipped',?)`, legacySlot, task, created.Add(2*time.Minute), created)
	s := Service{DB: store.DB, Protector: p}
	query := func(op string, args map[string]any) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(args)
		result, e := s.Query(ctx, op, raw)
		if e != nil {
			t.Fatal(e)
		}
		var decoded map[string]any
		if json.Unmarshal(result, &decoded) != nil {
			t.Fatal("invalid query JSON")
		}
		return decoded
	}
	page := query("messages_list", map[string]any{"app_id": app, "page_size": 1})
	seen := map[string]bool{}
	for count := 0; count < 5; count++ {
		for _, v := range page["items"].([]any) {
			item := v.(map[string]any)
			id := item["id"].(string)
			if seen[id] {
				t.Fatal("duplicate pagination result")
			}
			seen[id] = true
			if item["app_id"] != app {
				t.Fatal("cross-App filter lost")
			}
			if id == message1 || id == message2 {
				if item["answer_ref"] != "run:"+run {
					t.Fatal("Batch answer ownership lost")
				}
			}
		}
		cursor, _ := page["next_cursor"].(string)
		if cursor == "" {
			break
		}
		page = query("messages_list", map[string]any{"app_id": app, "page_size": 1, "cursor": cursor})
	}
	if len(seen) != 3 {
		t.Fatalf("expected 3 fixture messages, got %d", len(seen))
	}
	filtered := query("messages_list", map[string]any{"app_id": app, "query": "needle %_"})
	if len(filtered["items"].([]any)) != 1 {
		t.Fatal("literal keyword filter incorrect")
	}
	byRunSession := query("messages_list", map[string]any{"app_id": app, "run_id": run, "session_id": session, "state": "succeeded"})
	if len(byRunSession["items"].([]any)) != 2 {
		t.Fatal("Run/Session/state filters lost current Batch records")
	}
	wrongState := query("messages_list", map[string]any{"app_id": app, "run_id": run, "state": "failed"})
	if len(wrongState["items"].([]any)) != 0 {
		t.Fatal("state filter matched different message outcome")
	}
	old := query("record_get", map[string]any{"record_ref": "message:" + legacy})["record"].(map[string]any)
	if old["source"] != "legacy" || old["run_id"] != nil {
		t.Fatal("legacy metadata fabricated")
	}
	detail := query("record_get", map[string]any{"record_ref": "run:" + run})["record"].(map[string]any)
	encoded, _ := json.Marshal(detail)
	if strings.Contains(string(encoded), "DO_NOT_EXPOSE") || !strings.Contains(string(encoded), "fixture-sent") {
		t.Fatal("action result projection incorrect")
	}
	if detail["delivery_state"] != "failed" || len(detail["inputs"].([]any)) != 2 {
		t.Fatal("execution and delivery or Batch association incorrect")
	}
	// S10 uses the existing slot key without migration. A failed audio attempt
	// must remain before its text fallback at the same ordinal in real MySQL.
	for _, d := range []domain.Delivery{
		{RunID: run, Kind: "reply_text", Segment: 1, State: "sent", MessageID: "fixture-text"},
		{RunID: run, Kind: "voice", Segment: 2, State: "pending"},
		{RunID: run, Kind: "text_fallback", Segment: 2, State: "sent", MessageID: "fixture-fallback"},
		{RunID: run, Kind: "post", Segment: 3, State: "failed", ErrorCode: "fixture_post_rejected"},
		{RunID: run, Kind: "reply_fallback", Segment: 3, State: "sent", MessageID: "fixture-post-fallback"},
	} {
		if e := store.PutDelivery(ctx, d); e != nil {
			t.Fatal(e)
		}
	}
	for i := 0; i < 2; i++ {
		claimed, e := store.ClaimDelivery(ctx, run, "voice", 2)
		if e != nil || claimed != (i == 0) {
			t.Fatal("voice CAS was not exclusive", e)
		}
	}
	if e := store.PutDelivery(ctx, domain.Delivery{RunID: run, Kind: "voice", Segment: 2, State: "failed", ErrorCode: "fixture_upload_failed"}); e != nil {
		t.Fatal(e)
	}
	detail = query("record_get", map[string]any{"record_ref": "run:" + run})["record"].(map[string]any)
	deliveries := detail["deliveries"].([]any)
	for i, kind := range []string{"card", "reply_text", "voice", "text_fallback", "post", "reply_fallback"} {
		if len(deliveries) != 6 || deliveries[i].(map[string]any)["kind"] != kind {
			t.Fatal("typed delivery chronology lost", deliveries)
		}
	}
	slots := query("messages_list", map[string]any{"app_id": app, "record_kind": "schedule_run"})["items"].([]any)
	if len(slots) != 3 {
		t.Fatal("schedule slots not discoverable")
	}
	scriptSlots := query("messages_list", map[string]any{"app_id": app, "record_kind": "schedule_run", "run_id": scriptRun, "state": "succeeded"})
	if len(scriptSlots["items"].([]any)) != 1 {
		t.Fatal("schedule Run/state filters did not select the completed script")
	}
	slot := query("record_get", map[string]any{"record_ref": "schedule_run:" + skipped})["record"].(map[string]any)
	if slot["state"] != "skipped_missed" || slot["product_run_id"] != nil {
		t.Fatal("skipped slot fabricated a Run")
	}
	if slot["source"] != "current" {
		t.Fatal("new linked skipped slot lost source")
	}
	oldSlot := query("record_get", map[string]any{"record_ref": "schedule_run:" + legacySlot})["record"].(map[string]any)
	if oldSlot["source"] != "legacy" || len(oldSlot["missing_fields"].([]any)) < 2 {
		t.Fatalf("legacy slot source or missing snapshot fabricated: %+v", oldSlot)
	}
	for _, item := range slots {
		v := item.(map[string]any)
		if v["id"] == legacySlot && v["source"] != "legacy" {
			t.Fatal("legacy slot list source fabricated")
		}
	}
	script := query("record_get", map[string]any{"record_ref": "run:" + scriptRun})["record"].(map[string]any)
	if script["session_id"] != nil || script["delivery_state"] != "skipped_silent" {
		t.Fatal("Script identity or silent delivery fabricated")
	}
}
