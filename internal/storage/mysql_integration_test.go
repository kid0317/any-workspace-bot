package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

// Opt-in only. Run against the explicit isolated development schema, never the
// source DB. All rows written here use a synthetic random identity and are removed.
func TestMySQLDevelopmentMigrationAndAppImport(t *testing.T) {
	if os.Getenv("ANYBOT_MYSQL_INTEGRATION") != "1" {
		t.Skip("set ANYBOT_MYSQL_INTEGRATION=1 and explicit ANYBOT_INTEGRATION_CONFIG/ENV_FILE")
	}
	path, env := os.Getenv("ANYBOT_INTEGRATION_CONFIG"), os.Getenv("ANYBOT_INTEGRATION_ENV_FILE")
	if path == "" || env == "" {
		t.Fatal("explicit integration configuration and env file required")
	}
	cfg, err := config.Load(path, env)
	if err != nil {
		t.Fatal("integration configuration invalid")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.VerifySchema(ctx); err != nil {
		t.Fatal(err)
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal("random identity unavailable")
	}
	id := hex.EncodeToString(random[:])
	a := domain.App{ID: id, Name: "s01-test-" + id, FeishuAppID: "cli_test_" + id, FeishuAppSecret: "synthetic-not-real", WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Model: "fixture", ReasoningEffort: "high", GroupMessageTriggerMode: "all", Enabled: false}
	defer func() {
		cleanupCtx, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if _, err := s.DB.ExecContext(cleanupCtx, "DELETE FROM apps WHERE id = ? AND name = ?", a.ID, a.Name); err != nil {
			t.Error("synthetic App cleanup failed")
		}
	}()
	first, err := s.ImportApp(ctx, a)
	if err != nil || !first.Created {
		t.Fatal("first fixture import failed")
	}
	repeat, err := s.ImportApp(ctx, a)
	if err != nil || repeat.Created {
		t.Fatal("repeat import not idempotent")
	}
	changed := a
	changed.Enabled = true
	if _, err := s.ImportApp(ctx, changed); err != ErrImportConflict {
		t.Fatal("changed import was not rejected")
	}
	var actual bool
	if s.DB.QueryRowContext(ctx, "SELECT enabled FROM apps WHERE id = ?", a.ID).Scan(&actual) != nil || actual {
		t.Fatal("disabled state not retained")
	}
}
