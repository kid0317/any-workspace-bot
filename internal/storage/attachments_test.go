package storage

import (
	"context"
	"database/sql"
	"errors"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"testing"
)

type fixtureProtector struct{}

func (fixtureProtector) Seal(_, _, _, _, _ string, _ []byte) ([]byte, int, error) {
	return []byte("ciphertext"), 1, nil
}
func (fixtureProtector) Open(_, _, _, _, _ string, _ []byte, _ int) ([]byte, error) {
	return []byte(`{"key":"synthetic","type":"file"}`), nil
}

func TestAttachmentMetadataFailureRollsBackReceiptAndParts(t *testing.T) {
	s, m := mockStore(t)
	s.AttachmentProtector = fixtureProtector{}
	m.ExpectQuery("SELECT m.id").WillReturnError(sql.ErrNoRows)
	m.ExpectBegin()
	m.ExpectExec("INSERT INTO chat_groups").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectQuery("SELECT id FROM chat_groups").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("channel"))
	m.ExpectExec("INSERT INTO awb_receipts").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("INSERT INTO messages").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectQuery("SELECT ingest_seq FROM messages").WillReturnRows(sqlmock.NewRows([]string{"seq"}).AddRow(1))
	m.ExpectExec("UPDATE messages SET input_parts_json").WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("INSERT INTO awb_attachments").WillReturnError(errors.New("fixture_metadata_failure"))
	m.ExpectRollback()
	_, _, err := s.Ingest(context.Background(), domain.Input{AppID: "app", MessageID: "om_file", ChatID: "chat", ChatType: "group", Kind: "file", WorkspaceDir: t.TempDir(), Parts: []domain.InputPart{{Type: "attachment", AttachmentID: "0"}}, Attachments: []domain.Attachment{{ID: "0", ResourceKey: "never-store-me", ResourceType: "file", Kind: "file"}}})
	if err == nil {
		t.Fatal("partial metadata ingest accepted")
	}
	if err = m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
