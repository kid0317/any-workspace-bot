package history

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/DATA-DOG/go-sqlmock"
)

func testService(t *testing.T) (Service, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return Service{DB: db}, mock
}

func TestQueryRejectsInvalidInputBeforeDatabase(t *testing.T) {
	s, mock := testService(t)
	for _, tc := range []struct{ operation, arguments string }{
		{"targets_list", `{"password":"secret"}`},
		{"messages_list", `{"page_size":101}`},
		{"messages_list", `{"since":"yesterday"}`},
		{"messages_list", `{"since":"2026-12-14T00:00:00Z","until":"2026-12-13T00:00:00Z"}`},
		{"messages_list", `{"cursor":"bad"}`},
		{"messages_list", `{"record_kind":"sql"}`},
		{"record_get", `{"record_ref":"apps:secret"}`},
		{"record_get", `{"record_ref":"message:"}`},
		{"record_get", `{"record_ref":"message:bad id"}`},
		{"record_get", `{"record_ref":"message:m"} {}`},
		{"unknown", `{}`},
	} {
		if _, err := s.Query(context.Background(), tc.operation, json.RawMessage(tc.arguments)); err == nil {
			t.Fatalf("accepted %s %s", tc.operation, tc.arguments)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMessageFiltersAreBoundAndCursorCannotChangeFilters(t *testing.T) {
	s, mock := testService(t)
	created := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT .* FROM messages m`).WithArgs("a", "c", "sender", created, created.Add(time.Hour), "%_' OR 1=1 --", "%_' OR 1=1 --", 2).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "run_id", "source"}).AddRow("m1", created, "r", "current").AddRow("m2", created, "r", "current"))
	raw, err := s.Query(context.Background(), "messages_list", json.RawMessage(`{"app_id":"a","channel_id":"c","sender_id":"sender","since":"2026-12-14T00:00:00Z","until":"2026-12-14T01:00:00Z","query":"%_' OR 1=1 --","page_size":1}`))
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Items []map[string]any `json:"items"`
		Next  string           `json:"next_cursor"`
	}
	if json.Unmarshal(raw, &page) != nil || len(page.Items) != 1 || page.Next == "" {
		t.Fatalf("page=%s", raw)
	}
	if page.Items[0]["record_ref"] != "message:m1" || page.Items[0]["answer_ref"] != "run:r" {
		t.Fatalf("references=%+v", page.Items[0])
	}
	changed, _ := json.Marshal(map[string]any{"app_id": "different", "cursor": page.Next})
	if _, err = s.Query(context.Background(), "messages_list", changed); err == nil || err.Error() != "invalid_cursor" {
		t.Fatalf("changed filter err=%v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMessageSecondPageUsesStableTieBreaker(t *testing.T) {
	s, mock := testService(t)
	created := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	for page := 0; page < 2; page++ {
		q := mock.ExpectQuery(`SELECT .* FROM messages m`)
		if page == 0 {
			q.WithArgs(2).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "source"}).AddRow("a", created, "legacy").AddRow("b", created, "legacy"))
		} else {
			q.WithArgs(created, created, "a", 2).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "source"}).AddRow("b", created, "legacy"))
		}
	}
	raw, err := s.Query(context.Background(), "messages_list", json.RawMessage(`{"page_size":1}`))
	if err != nil {
		t.Fatal(err)
	}
	var first map[string]any
	json.Unmarshal(raw, &first)
	args, _ := json.Marshal(map[string]any{"page_size": 1, "cursor": first["next_cursor"]})
	raw, err = s.Query(context.Background(), "messages_list", args)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"record_ref":"message:b"`) {
		t.Fatalf("second=%s", raw)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestScheduleSlotWithoutProductRunRemainsDiscoverable(t *testing.T) {
	s, mock := testService(t)
	mock.ExpectQuery(`SELECT .* FROM scheduled_task_runs sr`).WithArgs(21).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "source", "state", "product_run_id"}).AddRow("slot", time.Now(), "current", "skipped_missed", nil))
	raw, err := s.Query(context.Background(), "messages_list", json.RawMessage(`{"record_kind":"schedule_run"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"record_ref":"schedule_run:slot"`) || strings.Contains(string(raw), `"run_ref":"run:`) {
		t.Fatalf("slot=%s", raw)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func expectMessage(mock sqlmock.Sqlmock, body string) {
	mock.ExpectQuery(`SELECT .* FROM messages m`).WithArgs("m").WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "source", "user_content", "run_id"}).AddRow("m", time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC), "current", body, nil))
	mock.ExpectQuery(`SELECT .* FROM awb_attachments`).WithArgs("m").WillReturnRows(sqlmock.NewRows([]string{"id"}))
}

func TestDetailChunksPreserveChineseAndRejectChangedContent(t *testing.T) {
	s, mock := testService(t)
	body := strings.Repeat("中文🙂", 5000)
	var joined strings.Builder
	cursor := ""
	for i := 0; i < 10; i++ {
		expectMessage(mock, body)
		args, _ := json.Marshal(map[string]any{"record_ref": "message:m", "cursor": cursor})
		raw, err := s.Query(context.Background(), "record_get", args)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Chunk string `json:"content_chunk"`
			Next  string `json:"next_cursor"`
		}
		json.Unmarshal(raw, &page)
		if !utf8.ValidString(page.Chunk) || len(page.Chunk) > 24*1024 {
			t.Fatal("unsafe chunk")
		}
		joined.WriteString(page.Chunk)
		cursor = page.Next
		if cursor == "" {
			break
		}
	}
	var reconstructed map[string]any
	if err := json.Unmarshal([]byte(joined.String()), &reconstructed); err != nil || reconstructed["user_content"] != body {
		t.Fatalf("reconstruction error=%v", err)
	}
	expectMessage(mock, body)
	raw, err := s.Query(context.Background(), "record_get", json.RawMessage(`{"record_ref":"message:m"}`))
	if err != nil {
		t.Fatal(err)
	}
	var page map[string]any
	json.Unmarshal(raw, &page)
	expectMessage(mock, body+"changed")
	args, _ := json.Marshal(map[string]any{"record_ref": "message:m", "cursor": page["next_cursor"]})
	if _, err = s.Query(context.Background(), "record_get", args); err == nil || err.Error() != "record_changed" {
		t.Fatalf("changed content err=%v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDatabaseErrorDoesNotExposeSQLOrCredentials(t *testing.T) {
	s, mock := testService(t)
	mock.ExpectQuery(`SELECT .* FROM messages m`).WillReturnError(errors.New("password=DO_NOT_LEAK SELECT private_table"))
	_, err := s.Query(context.Background(), "messages_list", json.RawMessage(`{}`))
	if err == nil || err.Error() != "history_unavailable" {
		t.Fatalf("unsafe error=%v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRecordReferenceWhitespaceRejectedAsArgumentError(t *testing.T) {
	s, _ := testService(t)
	_, err := s.Query(context.Background(), "record_get", json.RawMessage(`{"record_ref":"message:bad id"}`))
	if err == nil || err.Error() != "invalid_record_ref" {
		t.Fatalf("expected argument rejection before SQL, got %v", err)
	}
}

func TestMessageRunSessionAndStateFiltersAreBound(t *testing.T) {
	s, mock := testService(t)
	mock.ExpectQuery(`SELECT .* LEFT JOIN awb_runs x ON x.id=r.run_id WHERE 1=1 AND r.run_id=\? AND x.session_id=\? AND m.status=\?`).WithArgs("run", "session", "succeeded", 21).WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "run_id", "source"}).AddRow("m", time.Now(), "run", "current"))
	raw, err := s.Query(context.Background(), "messages_list", json.RawMessage(`{"run_id":"run","session_id":"session","state":"succeeded"}`))
	if err != nil || !strings.Contains(string(raw), `"record_ref":"message:m"`) {
		t.Fatalf("filtered result=%s error=%v", raw, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
