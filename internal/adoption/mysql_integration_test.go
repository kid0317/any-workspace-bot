package adoption

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/kid0317/any-workspace-bot/internal/channelconfig"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/history"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"gopkg.in/yaml.v3"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This is a real, separate MySQL with the full old 001-011 schema. The native
// executable is a protocol fixture; real native/Feishu acceptance is separate.
func TestOfflineAdoptionFullLegacySchemaBackupApplyTwiceAndRestore(t *testing.T) {
	if os.Getenv("ANYBOT_ADOPTION_MYSQL_INTEGRATION") != "1" {
		t.Skip("explicit isolated MySQL opt-in required")
	}
	secretFile := os.Getenv("ANYBOT_ADOPTION_MYSQL_ENV")
	env, err := config.ReadEnvFile(secretFile)
	if err != nil {
		t.Fatal(err)
	}
	driver := mysql.NewConfig()
	driver.User = "root"
	driver.Passwd = env["MYSQL_ROOT_PASSWORD"]
	driver.Net = "tcp"
	driver.Addr = "127.0.0.1:18316"
	driver.ParseTime = true
	driver.Loc = time.Local
	driver.MultiStatements = true
	admin, err := sql.Open("mysql", driver.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err = admin.PingContext(ctx); err != nil {
		t.Fatal("isolated MySQL unavailable", err)
	}
	name := fmt.Sprintf("anybot_s16_fixture_%d", time.Now().UnixNano())
	if _, err = admin.ExecContext(ctx, "CREATE DATABASE "+identifier(name)+" CHARACTER SET utf8mb4"); err != nil {
		t.Fatal(err)
	}
	defer admin.ExecContext(context.Background(), "DROP DATABASE "+identifier(name))
	driver.DBName = name
	db, err := sql.Open("mysql", driver.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	oldRoot := filepath.Join(root, "legacy")
	native := filepath.Join(oldRoot, "state")
	if err = os.MkdirAll(native, 0700); err != nil {
		t.Fatal(err)
	}
	migrations, err := filepath.Glob("testdata/legacy-migrations/*.sql")
	if err != nil || len(migrations) != 11 {
		t.Fatal("old source schema unavailable")
	}
	if _, err = db.ExecContext(ctx, `CREATE TABLE schema_migrations (version VARCHAR(255) PRIMARY KEY, checksum CHAR(64),applied_at DATETIME(3) DEFAULT CURRENT_TIMESTAMP(3))`); err != nil {
		t.Fatal(err)
	}
	for _, path := range migrations {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(ctx, string(raw)); err != nil {
			t.Fatalf("old schema %s: %v", filepath.Base(path), err)
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(raw))
		if _, err = db.ExecContext(ctx, `INSERT INTO schema_migrations (version,checksum) VALUES (?,?)`, filepath.Base(path), sum); err != nil {
			t.Fatal(err)
		}
		if err = copyFile(path, filepath.Join(oldRoot, "migrations", filepath.Base(path))); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	runtimePath := filepath.Join(oldRoot, "runtime", "codex")
	script := `#!/usr/bin/python3
import json,sys
if '--version' in sys.argv: print('codex-cli 0.166.0');sys.exit()
for line in sys.stdin:
 r=json.loads(line); p=r.get('params',{}); result={}
 if r.get('method') in ('thread/resume','thread/start'): result={'thread':{'id':p.get('threadId','must-not-use-new')},'model':p['model'],'modelProvider':p.get('modelProvider','anybot'),'cwd':p['cwd']}
 if r.get('method')=='config/read': result={'config':{'model_provider':'anybot','model_providers':{'anybot':{'base_url':'https://example.invalid','env_key':'FIXTURE_API_KEY','wire_api':'responses'}}}}
 if 'id' in r: print(json.dumps({'id':r['id'],'result':result}),flush=True)
`
	write(runtimePath, script, 0700)
	write(filepath.Join(native, "transcript.jsonl"), "original runtime bytes\n", 0600)
	write(filepath.Join(native, "auth.json"), "synthetic original login state\n", 0600)
	write(filepath.Join(oldRoot, "bot_controller.sh"), "#!/bin/sh\nexit 0\n", 0700)
	write(filepath.Join(oldRoot, "runtime", "codex_workspace_bot"), "#!/bin/sh\nexit 0\n", 0700)
	apps := []string{uuid.NewString(), uuid.NewString()}
	channels := []string{uuid.NewString(), uuid.NewString()}
	messages := []string{uuid.NewString(), uuid.NewString()}
	for i := range apps {
		workspace := filepath.Join(oldRoot, fmt.Sprintf("workspace-%d", i))
		if err = os.MkdirAll(workspace, 0700); err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(ctx, `INSERT INTO apps (id,name,feishu_app_id,feishu_app_secret,workspace_dir,workspace_mode,model,reasoning_effort,enabled) VALUES (?,?,?,'synthetic',?,'work','glm-5.3','high',?)`, apps[i], fmt.Sprintf("legacy-%d", i), fmt.Sprintf("cli_fixture_%d", i), workspace, i == 0); err != nil {
			t.Fatal(err)
		}
		catalog := "s13-feishu-doc-v3"
		chatType := "group"
		if i == 0 {
			catalog = "s05-feishu-v2"
			chatType = "p2p"
		}
		if _, err = db.ExecContext(ctx, `INSERT INTO chat_groups (id,app_id,chat_type,chat_id,codex_thread_id,codex_tool_catalog_version) VALUES (?,?,?,?,?,?)`, channels[i], apps[i], chatType, fmt.Sprintf("chat-%d", i), fmt.Sprintf("old-native-%d", i), catalog); err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(ctx, `INSERT INTO messages (id,trace_id,chat_group_id,feishu_event_id,feishu_user_message_id,sender_open_id,user_content,assistant_content,status,agent_turn_started_at) VALUES (?,?,?,?,?,'ou_fixture','original question','original answer','completed',CURRENT_TIMESTAMP(3))`, messages[i], fmt.Sprintf("%032d", i+1), channels[i], fmt.Sprintf("old-event-%d", i), fmt.Sprintf("old-message-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO messages (id,trace_id,chat_group_id,feishu_event_id,feishu_user_message_id,sender_open_id,user_content,status) VALUES (?,?,?,'quiet-event','quiet-message','ou_fixture','quiet context','ignored')`, uuid.NewString(), fmt.Sprintf("%032d", 3), channels[1]); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `UPDATE messages SET received_at='2026-12-15 01:00:00' WHERE feishu_user_message_id<>'quiet-message'`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `UPDATE messages SET received_at='2026-12-15 01:00:01' WHERE feishu_user_message_id='quiet-message'`); err != nil {
		t.Fatal(err)
	}
	task := uuid.NewString()
	if _, err = db.ExecContext(ctx, `INSERT INTO scheduled_tasks (id,app_id,chat_group_id,creator_open_id_hmac,creator_open_id,kind,cron_expression,timezone,payload_text,silent,enabled,version,next_run_at) VALUES (?,?,?,?,?,'script','0 * * * *','Asia/Shanghai','printf fixture',TRUE,TRUE,7,DATE_ADD(CURRENT_TIMESTAMP(3),INTERVAL 1 HOUR))`, task, apps[0], channels[0], strings.Repeat("a", 64), "ou_fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO attachments (id,message_id,chat_group_id,kind,source_resource_ref_enc,source_ref_key_version,source_message_id,state,relative_path) VALUES (?,?,?,'file',X'010203',3,'old-message-0','ready','original-file.txt')`, uuid.NewString(), messages[0], channels[0]); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(oldRoot, "workspace-0", "original-file.txt"), "original attachment bytes\n", 0600)
	if _, err = db.ExecContext(ctx, `INSERT INTO feishu_action_calls (id,app_id,channel_key,chat_group_id,thread_id,turn_id,call_id,tool,arguments_digest,state,result_enc,result_key_version) VALUES (?,?,?,?,'old-native-0','old-turn','old-call','feishu.doc_create_and_announce',?,'succeeded',X'040506',3)`, uuid.NewString(), apps[0], channels[0], channels[0], strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(root, "env")
	rootPassword := env["MYSQL_ROOT_PASSWORD"]
	write(envPath, "MYSQL_ROOT_PASSWORD="+rootPassword+"\nFIXTURE_API_KEY=synthetic\nCODEX_HOME="+native+"\n", 0600)
	sourcePath := filepath.Join(oldRoot, "config.yaml")
	write(sourcePath, fmt.Sprintf("database:\n  host: 127.0.0.1\n  port: 18316\n  name: %s\n  user: root\n  password_env: MYSQL_ROOT_PASSWORD\ncodex:\n  command: %s\nfeishu_actions:\n  enabled: true\nschedule:\n  enabled: true\n", name, runtimePath), 0600)
	p := domain.Profile{Engine: "codex", Provider: "glm", Model: "glm-5.3", RuntimeExecutable: runtimePath, RuntimeVersion: "0.166.0", RuntimeSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(script))), Endpoint: "https://example.invalid", APIProtocol: "responses", ConnectionMode: "fc_responses", CredentialRef: "FIXTURE_API_KEY", CredentialVersion: "fixture-v1", StateRoot: native, NativeStateDir: native, PermissionPolicy: "local-full-v1", MemoryPolicy: "session-only-v1", ReasoningEffort: "high", ToolCatalog: "s13-feishu-doc-v3"}
	cfg := config.Config{Server: config.Server{Listen: "127.0.0.1:18084"}, Database: config.Database{Host: "127.0.0.1", Port: 18316, Name: name, User: "root", PasswordEnv: "MYSQL_ROOT_PASSWORD"}, Logging: config.Logging{Directory: filepath.Join(root, "logs")}, Runtime: config.Runtime{Mode: "chat"}, EngineProfiles: map[string]domain.Profile{"base": p}, ModelCatalog: map[string]config.ModelSpec{"glm/glm-5.3": {Inputs: []string{"text"}, FileAccess: "local_tools"}}}
	body, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	basePath := filepath.Join(root, "base.yaml")
	write(basePath, string(body), 0600)
	cfg, err = config.LoadForMigration(basePath, envPath)
	if err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(root, "adoption", "manifest.json")
	cfg.Database.AdoptionManifest = manifest
	store, err := storage.OpenForMigration(ctx, cfg.Database, name)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tool := Tool{Store: store, Config: cfg, SourceRoot: oldRoot, SourceConfig: sourcePath, SourceEnv: envPath, TargetConfig: basePath, TargetEnv: envPath, ManifestPath: manifest}
	tool, err = tool.PrepareTarget(ctx, "base")
	if err != nil {
		t.Fatal("prepare", err)
	}
	if _, err = db.ExecContext(ctx, `UPDATE scheduled_tasks SET payload_text=NULL WHERE id=?`, task); err != nil {
		t.Fatal(err)
	}
	unconverted := tool
	unconverted.ManifestPath = filepath.Join(root, "unconverted", "manifest.json")
	if _, err = unconverted.Check(ctx, nil, nil); err == nil || !strings.Contains(err.Error(), "plaintext_conversion_required") {
		t.Fatal("unconverted source was frozen", err)
	}
	if _, err = db.ExecContext(ctx, `UPDATE scheduled_tasks SET payload_text='printf fixture' WHERE id=?`, task); err != nil {
		t.Fatal(err)
	}
	m, err := tool.Check(ctx, []string{filepath.Join(oldRoot, "workspace-0")}, nil)
	if err != nil {
		t.Fatal("check", err)
	}
	if len(m.Channels) != 2 || !m.Channels[0].Valid || !m.Channels[1].Valid {
		t.Fatal("valid set not frozen")
	}
	m, err = tool.Backup(ctx, m)
	if err != nil {
		t.Fatal("backup", err)
	}
	for i := 0; i < 2; i++ {
		m, err = tool.Apply(ctx, m)
		if err != nil {
			t.Fatal("apply", i, err)
		}
	}
	if err = store.ValidateAdoption(ctx, m.TargetConfig, false); err == nil {
		t.Fatal("unverified startup allowed")
	}
	if err = ValidateBindings(ctx, store, tool.Config); err != nil {
		t.Fatal("original startup bindings rejected", err)
	}
	if _, err = db.ExecContext(ctx, `UPDATE awb_app_config SET pending_json=JSON_OBJECT('app',JSON_OBJECT(),'profile_alias','changed')`); err != nil {
		t.Fatal(err)
	}
	if err = ValidateBindings(ctx, store, tool.Config); err == nil {
		t.Fatal("pending change bypassed initial frozen binding")
	}
	if _, err = db.ExecContext(ctx, `UPDATE awb_app_config SET pending_json=NULL`); err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct{ apply, restore string }{
		{`UPDATE apps SET workspace_dir=CONCAT(workspace_dir,'-changed')`, `UPDATE apps SET workspace_dir=REPLACE(workspace_dir,'-changed','')`},
		{`UPDATE awb_app_config SET profile_alias=CONCAT(profile_alias,'-changed')`, `UPDATE awb_app_config SET profile_alias=REPLACE(profile_alias,'-changed','')`},
		{`UPDATE awb_sessions SET native_id=CONCAT(native_id,'-changed')`, `UPDATE awb_sessions SET native_id=REPLACE(native_id,'-changed','')`},
	} {
		if _, err = db.ExecContext(ctx, change.apply); err != nil {
			t.Fatal(err)
		}
		if err = ValidateBindings(ctx, store, tool.Config); err == nil {
			t.Fatal("changed initial binding accepted")
		}
		if _, err = db.ExecContext(ctx, change.restore); err != nil {
			t.Fatal(err)
		}
	}
	if err = tool.ResumeAll(ctx, m); err != nil {
		t.Fatal("protocol fixture resume", err)
	}
	if _, err = tool.Verify(ctx, m); err == nil {
		t.Fatal("protocol fixture counted as real Feishu acceptance")
	}
	if err = tool.checkMappingsAndDedup(ctx, m); err != nil {
		t.Fatal("mapping/dedup", err)
	}
	files, err := store.InputAttachments(ctx, messages[0], apps[0])
	if err != nil || len(files) != 1 || files[0].State != "ready" || files[0].SHA256 == "" {
		t.Fatal("saved legacy file unavailable", err)
	}
	expired, err := store.ExpiredAttachments(ctx)
	if err != nil || len(expired) != 0 {
		t.Fatal("legacy-owned file scheduled for new cleanup", err)
	}
	arguments, _ := json.Marshal(map[string]string{"record_ref": "message:" + messages[0]})
	projected, err := (history.Service{DB: store.DB, LegacySources: true}).Query(ctx, "record_get", arguments)
	if err != nil || !strings.Contains(string(projected), `"source":"legacy"`) || !strings.Contains(string(projected), `"source_ref_key_version":3`) {
		t.Fatal("legacy query projection missing", err)
	}
	appViews, err := store.ListApps(ctx)
	if err != nil {
		t.Fatal(err)
	}
	service := channelconfig.New(tool.Config, tool.TargetConfig, envPath, store, nil)
	for _, a := range appViews {
		if a.ID == apps[0] {
			resolved, err := service.ResolveApp(ctx, a, domain.Input{ChatType: "p2p", ChannelID: channels[0]})
			if err != nil || resolved.Profile.ToolCatalog != "s05-feishu-v2" {
				t.Fatal("original p2p catalog replaced", err)
			}
		}
	}
	var cursor uint64
	var quietSeq uint64
	if err = db.QueryRowContext(ctx, `SELECT history_started_seq FROM chat_groups WHERE id=?`, channels[1]).Scan(&cursor); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, `SELECT ingest_seq FROM messages WHERE feishu_user_message_id='quiet-message'`).Scan(&quietSeq); err != nil || cursor >= quietSeq {
		t.Fatal("quiet tail consumed during migration", err)
	}
	write(filepath.Join(native, "transcript.jsonl"), "new bytes after migration\n", 0600)
	write(filepath.Join(native, "auth.json"), "synthetic refreshed login state\n", 0600)
	m, err = tool.Restore(ctx, m)
	if err != nil {
		t.Fatal("restore", err)
	}
	original, err := os.ReadFile(filepath.Join(native, "transcript.jsonl"))
	if err != nil || string(original) != "original runtime bytes\n" {
		t.Fatal("native backup not restored", err)
	}
	login, err := os.ReadFile(filepath.Join(native, "auth.json"))
	if err != nil || string(login) != "synthetic original login state\n" {
		t.Fatal("original runtime login backup not restored", err)
	}
	if err = VerifyTables(ctx, db, m, false); err != nil {
		t.Fatal("original rows changed", err)
	}
	if err = checkLegacySchema(ctx, db, oldRoot); err != nil {
		t.Fatal("legacy schema not restored", err)
	}
}
