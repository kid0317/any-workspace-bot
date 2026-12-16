package storage

import (
	"context"
	"encoding/json"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"regexp"
	"testing"
)

func TestPrepareScheduledNativeRunMarksPossibleExecutionBeforeFirstEvent(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := &Store{DB: db}
	execution := domain.NativeExecution{PoolID: "pool", ProcessGeneration: "generation", NativeState: "starting"}
	raw, _ := json.Marshal(execution)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE awb_runs SET state='starting'").WithArgs(raw, "run").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE awb_receipts SET state='starting'").WithArgs("run").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("UPDATE messages m JOIN awb_receipts").WithArgs("run").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("UPDATE scheduled_task_runs sr JOIN awb_schedule_links.*l.state='running'").WithArgs("run").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := store.PrepareNativeRun(context.Background(), "run", execution); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBindNativeSessionRejectsConflictingIdentity(t *testing.T) {
	db, m, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Store{DB: db}
	m.ExpectExec(regexp.QuoteMeta(`UPDATE awb_sessions SET native_id=?,state_store_ref=?,state='active' WHERE id=? AND app_id=? AND channel_id=? AND engine=? AND state IN ('opening','active') AND (native_id='' OR native_id=?)`)).WithArgs("native", "/state", "s", "a", "c", "claude", "native").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectQuery("SELECT COUNT.*FROM awb_sessions").WithArgs("s", "a", "c", "claude", "native", "/state").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	err = s.BindNativeSession(context.Background(), domain.Session{ID: "s", AppID: "a", ChannelID: "c", Engine: "claude", NativeID: "native", StateStoreRef: "/state"})
	if err == nil {
		t.Fatal("conflicting native identity accepted")
	}
	if err = m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
