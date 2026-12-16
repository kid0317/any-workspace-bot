package storage

import (
	"context"
	"github.com/DATA-DOG/go-sqlmock"
	"testing"
)

func TestHistoryCursorConflictRollsBackRunStarted(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectBegin()
	m.ExpectExec("UPDATE awb_runs SET state='running'").WithArgs("run").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectQuery("SELECT app_id,channel_id,group_history_json FROM awb_runs").WithArgs("run").WillReturnRows(sqlmock.NewRows([]string{"app", "channel", "history"}).AddRow("app", "channel", `{"After":1,"Through":5}`))
	m.ExpectExec("UPDATE chat_groups SET history_started_seq").WithArgs(uint64(5), "channel", "app", uint64(1)).WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectRollback()
	if s.StartRun(context.Background(), "run") == nil {
		t.Fatal("stale boundary started a Run")
	}
	if e := m.ExpectationsWereMet(); e != nil {
		t.Fatal(e)
	}
}
