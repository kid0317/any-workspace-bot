package attachment

import (
	"context"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
	"path/filepath"
	"testing"
)

type lifecycleRepo struct {
	pending, expired []domain.Attachment
	updated          []domain.Attachment
	expiredID        string
}

func (r *lifecycleRepo) InterruptedAttachments(context.Context) ([]domain.Attachment, error) {
	rows := r.pending
	r.pending = nil
	return rows, nil
}
func (r *lifecycleRepo) UpdateAttachment(_ context.Context, a domain.Attachment) error {
	r.updated = append(r.updated, a)
	return nil
}
func (r *lifecycleRepo) ExpiredAttachments(context.Context) ([]domain.Attachment, error) {
	return r.expired, nil
}
func (r *lifecycleRepo) ExpireAttachment(_ context.Context, id string) error {
	r.expiredID = id
	return nil
}

func TestRecoveryAndExpiryUseRecordedWorkspaceAndKeepMetadata(t *testing.T) {
	oldRoot, newRoot := t.TempDir(), t.TempDir()
	rel := "tmp_file/anybot-input/app/om_file/attachment"
	for _, root := range []string{oldRoot, newRoot} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, rel)+".part", []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := domain.Attachment{ID: "attachment", MessageID: "message", WorkspaceDir: oldRoot, LocalRelpath: rel, Kind: "file"}
	repo := &lifecycleRepo{pending: []domain.Attachment{a}}
	if err := Recover(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(oldRoot, rel) + ".part"); !os.IsNotExist(err) {
		t.Fatal("original partial was not removed")
	}
	if _, err := os.Stat(filepath.Join(newRoot, rel) + ".part"); err != nil {
		t.Fatal("new workspace was incorrectly changed")
	}
	if len(repo.updated) != 1 || repo.updated[0].State != "failed" || repo.updated[0].ErrorCode != "attachment_interrupted" {
		t.Fatal("recovery replayed or dropped metadata")
	}
	a.LocalRelpath = rel + ".txt"
	if err := os.WriteFile(filepath.Join(oldRoot, a.LocalRelpath), []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	repo.expired = []domain.Attachment{a}
	if err := Cleanup(context.Background(), repo); err != nil || repo.expiredID != a.ID {
		t.Fatal("expiry failed", err)
	}
	if _, err := os.Stat(filepath.Join(oldRoot, a.LocalRelpath)); !os.IsNotExist(err) {
		t.Fatal("expired bytes remain")
	}
}
