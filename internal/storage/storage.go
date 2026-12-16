// Package storage owns standalone application databases and explicit offline adoptions.
package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/migrations"
)

type Store struct {
	MigrationID             string
	AdoptionNeedsActivation bool
	DB                      *sql.DB
	database                config.Database
	AttachmentProtector     AttachmentCipher
	AttachmentRetention     time.Duration
	HistorySecrets          func() []string
}

const appColumns = "id, name, feishu_app_id, feishu_app_secret, workspace_dir, workspace_mode, model, reasoning_effort, group_message_trigger_mode, enabled"

var ErrImportConflict = errors.New("application import conflicts with an existing configuration")

func openDatabase(ctx context.Context, c config.Database) (*sql.DB, error) {
	driver := mysql.NewConfig()
	driver.User = c.User
	driver.Passwd = c.Password
	driver.Net = "tcp"
	driver.Addr = net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	driver.DBName = c.Name
	driver.ParseTime = true
	driver.Loc = time.Local
	driver.Params = map[string]string{"charset": "utf8mb4"}
	driver.Timeout = 5 * time.Second
	driver.ReadTimeout = 5 * time.Second
	driver.WriteTimeout = 5 * time.Second
	db, err := sql.Open("mysql", driver.FormatDSN())
	if err != nil {
		return nil, fmt.Errorf("database connection initialization failed")
	}
	db.SetMaxOpenConns(c.MaxOpenConns)
	db.SetMaxIdleConns(c.MaxIdleConns)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("database connection unavailable")
	}
	return db, nil
}
func Open(ctx context.Context, c config.Database) (*Store, error) {
	if config.IsSystemDatabase(c.Name) || c.Name == "" {
		return nil, fmt.Errorf("invalid application database target")
	}
	db, err := openDatabase(ctx, c)
	if err != nil {
		return nil, err
	}
	s := &Store{DB: db, database: c}
	if err = s.checkScope(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func OpenForMigration(ctx context.Context, c config.Database, expectedDatabase string) (*Store, error) {
	if c.Name == "" || c.Name != expectedDatabase {
		return nil, errors.New("migration_database_mismatch")
	}
	db, err := openDatabase(ctx, c)
	if err != nil {
		return nil, err
	}
	return &Store{DB: db, database: c}, nil
}
func (s *Store) Close() error {
	if s.DB.Close() != nil {
		return fmt.Errorf("database close failed")
	}
	return nil
}
func (s *Store) Ping(ctx context.Context) error {
	if s.DB.PingContext(ctx) != nil {
		return fmt.Errorf("database unavailable")
	}
	return nil
}

func (s *Store) checkScope(ctx context.Context) error {
	if config.IsSystemDatabase(s.database.Name) || s.database.Name == "" {
		return fmt.Errorf("invalid application database target")
	}
	var actual string
	if err := s.DB.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&actual); err != nil || actual != s.database.Name {
		return fmt.Errorf("connected database does not match development scope")
	}
	if s.database.AdoptionManifest != "" {
		return nil
	} // R22 performs its own frozen-schema and phase checks.
	return s.checkStandaloneSchema(ctx)
}

func (s *Store) checkStandaloneSchema(ctx context.Context) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE()`)
	if err != nil {
		return fmt.Errorf("database schema inventory failed")
	}
	tables := map[string]bool{}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return fmt.Errorf("database schema inventory failed")
		}
		tables[name] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fmt.Errorf("database schema inventory failed")
	}
	if len(tables) == 0 {
		return nil
	}
	if tables["schema_migrations"] {
		return fmt.Errorf("legacy_database_requires_offline_adoption")
	}
	if !tables["anybot_schema_migrations"] {
		return fmt.Errorf("database_not_empty_or_owned_by_anybot")
	}
	rows, err = s.DB.QueryContext(ctx, `SELECT version,checksum FROM anybot_schema_migrations`)
	if err != nil {
		return fmt.Errorf("database_migration_ledger_invalid")
	}
	defer rows.Close()
	known := map[string]string{}
	ownedTables := map[string]bool{"anybot_schema_migrations": true}
	// Migrations use unquoted CREATE TABLE names at the start of a line.
	// Derive ownership from that embedded source, not a permissive awb_ prefix.
	createTable := regexp.MustCompile(`(?im)^CREATE TABLE (?:IF NOT EXISTS )?([a-z_][a-z0-9_]*)`)
	for _, m := range migrationFiles() {
		known[m.Name] = m.Checksum
		for _, match := range createTable.FindAllStringSubmatch(m.SQL, -1) {
			ownedTables[match[1]] = true
		}
	}
	count := 0
	for rows.Next() {
		var name, sum string
		if err = rows.Scan(&name, &sum); err != nil || known[name] == "" || known[name] != sum {
			return fmt.Errorf("database_migration_ledger_invalid")
		}
		count++
	}
	if rows.Err() != nil || count == 0 {
		return fmt.Errorf("database_migration_ledger_invalid")
	}
	for name := range tables {
		if !ownedTables[name] {
			return fmt.Errorf("database_contains_foreign_tables")
		}
	}
	return nil
}

type migration struct{ Name, Checksum, SQL string }

func migrationFiles() []migration {
	entries, _ := migrations.Files.ReadDir(".")
	var result []migration
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		body, err := migrations.Files.ReadFile(entry.Name())
		if err != nil {
			continue
		}
		result = append(result, migration{Name: entry.Name(), Checksum: fmt.Sprintf("%x", sha256.Sum256(body)), SQL: string(body)})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}
func (s *Store) Migrate(ctx context.Context) error {
	if err := s.checkScope(ctx); err != nil {
		return err
	}
	// Migrations are run serially by the local administrator. A concurrent
	// invocation may fail on a unique key and can be retried; no server lock is needed.
	_, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS anybot_schema_migrations (version VARCHAR(128) PRIMARY KEY, checksum CHAR(64) NOT NULL, applied_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3)) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return fmt.Errorf("migration metadata initialization failed")
	}
	for _, v := range migrationFiles() {
		var checksum string
		e := s.DB.QueryRowContext(ctx, "SELECT checksum FROM anybot_schema_migrations WHERE version = ?", v.Name).Scan(&checksum)
		if e == nil {
			if checksum != v.Checksum {
				return fmt.Errorf("migration checksum mismatch")
			}
			continue
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return fmt.Errorf("migration metadata read failed")
		}
		// MySQL DDL commits implicitly. The checksum is recorded only after the DDL
		// succeeds; an interrupted first apply can safely repeat this idempotent DDL.
		for _, statement := range strings.Split(v.SQL, ";") {
			if strings.TrimSpace(statement) == "" {
				continue
			}
			if _, e = s.DB.ExecContext(ctx, strings.TrimSpace(statement)); e != nil {
				var duplicate *mysql.MySQLError
				if s.database.AdoptionManifest != "" && errors.As(e, &duplicate) && (duplicate.Number == 1050 || duplicate.Number == 1060 || duplicate.Number == 1061) {
					continue
				}
				return fmt.Errorf("migration application failed")
			}
		}
		if _, e = s.DB.ExecContext(ctx, "INSERT INTO anybot_schema_migrations (version, checksum) VALUES (?, ?)", v.Name, v.Checksum); e != nil {
			return fmt.Errorf("migration checksum recording failed")
		}
	}
	return nil
}
func (s *Store) VerifySchema(ctx context.Context) error {
	if err := s.checkScope(ctx); err != nil {
		return err
	}
	for _, v := range migrationFiles() {
		var checksum string
		if s.DB.QueryRowContext(ctx, "SELECT checksum FROM anybot_schema_migrations WHERE version = ?", v.Name).Scan(&checksum) != nil {
			return fmt.Errorf("development schema migration missing")
		}
		if checksum != v.Checksum {
			return fmt.Errorf("migration checksum mismatch")
		}
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT "+appColumns+" FROM apps LIMIT 0")
	if err != nil {
		return fmt.Errorf("application schema unavailable")
	}
	if rows.Close() != nil {
		return fmt.Errorf("application schema verification close failed")
	}
	chatQueries := []string{
		"SELECT id,app_id,chat_type,chat_id,active_session_id FROM chat_groups LIMIT 0",
		"SELECT id,trace_id,chat_group_id,user_content,assistant_content,status FROM messages LIMIT 0",
		"SELECT app_id,feishu_message_id,message_id,kind,command_kind,state,reason,run_id,effect_state,reply_state FROM awb_receipts LIMIT 0",
		"SELECT id,app_id,channel_id,workspace_dir,profile_json,engine,native_id,state FROM awb_sessions LIMIT 0",
		"SELECT id,session_id,channel_id,app_id,state,profile_json,input_message_ids,final_text,delivery_state,started_at,completed_at FROM awb_runs LIMIT 0",
		"SELECT run_id,kind,segment,state,feishu_message_id,error_code FROM awb_delivery_slots LIMIT 0",
		"SELECT id,message_id,resource_ref_enc,workspace_dir,local_relpath,state,expires_at FROM awb_attachments LIMIT 0",
		"SELECT input_parts_json FROM messages LIMIT 0",
		"SELECT id,app_id,chat_group_id,creator_open_id,kind,cron_expression,timezone,payload_text,silent,enabled,version,next_run_at FROM scheduled_tasks LIMIT 0",
		"SELECT id,task_id,scheduled_for,task_version,kind,silent,state,claim_token,error_code FROM scheduled_task_runs LIMIT 0",
		"SELECT task_id,task_version,profile_json,workspace_dir,catalog,os_identity FROM awb_task_bindings LIMIT 0",
		"SELECT scheduled_run_id,product_run_id,task_id,task_version,claim_token,state,error_code FROM awb_schedule_links LIMIT 0",
		"SELECT history_started_seq FROM chat_groups LIMIT 0",
		"SELECT ingest_seq FROM messages LIMIT 0",
		"SELECT group_history_json FROM awb_runs LIMIT 0",
		"SELECT app_id,profile_alias,archived,version,applied_version,pending_json,pending_secret FROM awb_app_config LIMIT 0",
		"SELECT id,state,not_before,after_run,before_pid FROM awb_restarts LIMIT 0",
	}
	for _, query := range chatQueries {
		rows, err := s.DB.QueryContext(ctx, query)
		if err != nil {
			return fmt.Errorf("chat schema unavailable")
		}
		if rows.Close() != nil {
			return fmt.Errorf("chat schema verification close failed")
		}
	}
	return nil
}
func scanApp(rows interface{ Scan(...any) error }) (domain.App, error) {
	var a domain.App
	err := rows.Scan(&a.ID, &a.Name, &a.FeishuAppID, &a.FeishuAppSecret, &a.WorkspaceDir, &a.WorkspaceMode, &a.Model, &a.ReasoningEffort, &a.GroupMessageTriggerMode, &a.Enabled)
	return a, err
}
func (s *Store) ListApps(ctx context.Context) ([]domain.App, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT "+appColumns+" FROM apps ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("application configuration query failed")
	}
	defer rows.Close()
	apps := []domain.App{}
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, fmt.Errorf("application configuration read failed")
		}
		if err := domain.ValidateApp(a); err != nil {
			return nil, err
		}
		apps = append(apps, a)
	}
	if rows.Err() != nil {
		return nil, fmt.Errorf("application configuration iteration failed")
	}
	return apps, nil
}

type ImportResult struct {
	Created bool       `json:"created"`
	App     domain.App `json:"app"`
}
type IdentityOverride struct{ ID, Name, FeishuAppID, FeishuAppSecret string }

func (s *Store) ImportApp(ctx context.Context, a domain.App) (ImportResult, error) {
	if err := domain.ValidateApp(a); err != nil {
		return ImportResult{}, err
	}
	if err := s.checkScope(ctx); err != nil {
		return ImportResult{}, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return ImportResult{}, fmt.Errorf("application import transaction unavailable")
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT "+appColumns+" FROM apps WHERE id = ? OR name = ? OR feishu_app_id = ?", a.ID, a.Name, a.FeishuAppID)
	if err != nil {
		return ImportResult{}, fmt.Errorf("application import conflict check failed")
	}
	count := 0
	exact := false
	for rows.Next() {
		existing, e := scanApp(rows)
		if e != nil {
			rows.Close()
			return ImportResult{}, fmt.Errorf("application import conflict read failed")
		}
		count++
		exact = existing == a
	}
	rowErr := rows.Err()
	closeErr := rows.Close()
	if rowErr != nil || closeErr != nil {
		return ImportResult{}, fmt.Errorf("application import conflict iteration failed")
	}
	if count > 1 || (count == 1 && !exact) {
		return ImportResult{}, ErrImportConflict
	}
	if count == 0 {
		_, err = tx.ExecContext(ctx, "INSERT INTO apps ("+appColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", a.ID, a.Name, a.FeishuAppID, a.FeishuAppSecret, a.WorkspaceDir, a.WorkspaceMode, a.Model, a.ReasoningEffort, a.GroupMessageTriggerMode, a.Enabled)
		if err != nil {
			return ImportResult{}, fmt.Errorf("application import insert failed")
		}
	}
	if tx.Commit() != nil {
		return ImportResult{}, fmt.Errorf("application import commit failed")
	}
	return ImportResult{Created: count == 0, App: a}, nil
}
func readLegacyApp(ctx context.Context, db *sql.DB, name string) (domain.App, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return domain.App{}, fmt.Errorf("source read-only transaction unavailable")
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT "+appColumns+" FROM apps WHERE name = ? LIMIT 2", name)
	if err != nil {
		return domain.App{}, fmt.Errorf("source application query failed")
	}
	defer rows.Close()
	var a domain.App
	count := 0
	for rows.Next() {
		a, err = scanApp(rows)
		if err != nil {
			return domain.App{}, fmt.Errorf("source application read failed")
		}
		count++
	}
	if rows.Err() != nil || count != 1 {
		return domain.App{}, fmt.Errorf("source application must match exactly one record")
	}
	return a, nil
}
func (s *Store) ImportLegacy(ctx context.Context, source config.Database, name string, override *IdentityOverride) (ImportResult, error) {
	// Conservatively reject equal schema names even across host aliases; no
	// target connection or source connection is made before this guard.
	if source.Name == s.database.Name || source.Name == config.DevelopmentDatabase {
		return ImportResult{}, fmt.Errorf("source and target database must be distinct")
	}
	if name == "" {
		return ImportResult{}, fmt.Errorf("source application name required")
	}
	if override != nil && (override.ID == "" || override.Name == "" || override.FeishuAppID == "" || override.FeishuAppSecret == "") {
		return ImportResult{}, fmt.Errorf("test application identity override must be complete")
	}
	db, err := openDatabase(ctx, source)
	if err != nil {
		return ImportResult{}, fmt.Errorf("source database unavailable")
	}
	defer db.Close()
	return s.importFromSource(ctx, db, name, override)
}

func (s *Store) importFromSource(ctx context.Context, db *sql.DB, name string, override *IdentityOverride) (ImportResult, error) {
	a, err := readLegacyApp(ctx, db, name)
	if err != nil {
		return ImportResult{}, err
	}
	if override != nil {
		a.ID = override.ID
		a.Name = override.Name
		a.FeishuAppID = override.FeishuAppID
		a.FeishuAppSecret = override.FeishuAppSecret
	}
	return s.ImportApp(ctx, a)
}
