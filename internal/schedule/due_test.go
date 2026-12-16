package schedule

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func TestClaimDueBindsOneSlotAndAdvancesPastNowAtomically(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 14, 1, 1, 30, 0, time.UTC)
	slot := time.Date(2026, 12, 14, 1, 1, 0, 0, time.UTC)
	profile, _ := json.Marshal(domain.Profile{ID: "profile", Engine: "claude"})
	columns := []string{"id", "app_id", "chat_group_id", "creator_open_id", "kind", "cron_expression", "timezone", "payload_text", "version", "silent", "enabled", "next_run_at", "app_enabled", "profile_json", "workspace_dir", "catalog", "os_identity"}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT t.id.*FOR UPDATE").WithArgs("task").WillReturnRows(sqlmock.NewRows(columns).AddRow("task", "app", "channel", "owner", "prompt", "* * * * *", "UTC", "prompt", 3, false, true, slot, true, profile, "/workspace", "schedule3-v1", "bot"))
	mock.ExpectExec("INSERT INTO scheduled_task_runs").WithArgs(anyArgs(8)...).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO awb_schedule_links").WithArgs(anyArgs(4)...).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE scheduled_tasks SET next_run_at=.*updated_at=updated_at").WithArgs(time.Date(2026, 12, 14, 1, 2, 0, 0, time.UTC), slot, "task", uint64(3), slot).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	run, err := (Repository{DB: db}).ClaimDue(context.Background(), DueClaim{TaskID: "task", ObservedVersion: 3, ObservedSlot: slot, Now: now})
	if err != nil || run.TaskID != "task" || run.TaskVersion != 3 || run.Binding.Profile.ID != "profile" || !run.ScheduledFor.Equal(slot) {
		t.Fatalf("run=%+v err=%v", run, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverSeparatesNeverStartedFromPossiblyStarted(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE scheduled_task_runs sr JOIN awb_schedule_links").WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec("UPDATE awb_schedule_links SET state=CASE").WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()
	if err := (Repository{DB: db}).Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
