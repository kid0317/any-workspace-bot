package storage

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRestartDeadlineIsUTCRegardlessOfDriverLocalTimezone(t *testing.T) {
	s, m := mockStore(t)
	// MySQL DATETIME is a UTC wall clock here. The driver may attach the
	// CLI's CST while the independent systemd helper runs in another timezone.
	stored := time.Date(2026, 12, 15, 1, 0, 0, 0, time.FixedZone("CST", 8*3600))
	m.ExpectQuery("SELECT id,state,delay_ms").WithArgs("ticket").WillReturnRows(sqlmock.NewRows([]string{"id", "state", "delay", "run", "before", "pid", "after", "error"}).AddRow("ticket", "countdown", 60000, "", stored, 1, 0, ""))
	r, err := s.Restart(context.Background(), "ticket")
	if err != nil || r.NotBefore == nil || r.NotBefore.Location() != time.UTC || r.NotBefore.Hour() != 1 {
		t.Fatal(r, err)
	}
	if err = m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
