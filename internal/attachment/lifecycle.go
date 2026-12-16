package attachment

import (
	"context"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
	"path/filepath"
	"strings"
)

type RecoveryLedger interface {
	InterruptedAttachments(context.Context) ([]domain.Attachment, error)
	UpdateAttachment(context.Context, domain.Attachment) error
}
type CleanupLedger interface {
	ExpiredAttachments(context.Context) ([]domain.Attachment, error)
	ExpireAttachment(context.Context, string) error
}

func recordedPath(a domain.Attachment) (string, error) {
	if a.LocalRelpath == "" {
		return "", nil
	}
	rel := filepath.Clean(a.LocalRelpath)
	if !filepath.IsAbs(a.WorkspaceDir) || !strings.HasPrefix(rel, "tmp_file/anybot-input/") || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return "", errors.New("attachment_path_invalid")
	}
	path := filepath.Join(a.WorkspaceDir, rel)
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if os.IsNotExist(err) {
		return path, nil
	}
	if err != nil || !strings.HasPrefix(parent, a.WorkspaceDir+string(filepath.Separator)) {
		return "", errors.New("attachment_path_invalid")
	}
	return path, nil
}
func remove(path string) error {
	if path == "" {
		return nil
	}
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// Recovery is startup-only: no queue or model execution is replayed.
func Recover(ctx context.Context, repo RecoveryLedger) error {
	for {
		rows, err := repo.InterruptedAttachments(ctx)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, a := range rows {
			path, err := recordedPath(a)
			if err != nil {
				return err
			}
			if path != "" {
				if err = remove(path + ".part"); err != nil {
					return errors.New("attachment_partial_cleanup_failed")
				}
			}
			a.State, a.ErrorCode = "failed", "attachment_interrupted"
			if err = repo.UpdateAttachment(ctx, a); err != nil {
				return err
			}
		}
	}
}
func Cleanup(ctx context.Context, repo CleanupLedger) error {
	rows, err := repo.ExpiredAttachments(ctx)
	if err != nil {
		return err
	}
	for _, a := range rows {
		path, err := recordedPath(a)
		if err != nil {
			return err
		}
		if err = remove(path); err != nil {
			return errors.New("attachment_expiry_cleanup_failed")
		}
		if err = repo.ExpireAttachment(ctx, a.ID); err != nil {
			return err
		}
	}
	return nil
}
