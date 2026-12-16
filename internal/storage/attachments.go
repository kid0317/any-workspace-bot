package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"path/filepath"
	"time"
)

// The S04 keyring is supplied by composition; storage never imports tool business.
type AttachmentCipher interface {
	Seal(string, string, string, string, string, []byte) ([]byte, int, error)
	Open(string, string, string, string, string, []byte, int) ([]byte, error)
}

func (s *Store) stageAttachments(ctx context.Context, tx *sql.Tx, in *domain.Input) error {
	if len(in.Parts) == 0 && len(in.Attachments) == 0 {
		return nil
	}
	replacements := map[string]string{}
	for i := range in.Attachments {
		a := &in.Attachments[i]
		replacements[a.ID] = chatID()
		a.ID = replacements[a.ID]
		a.MessageID = in.ID
		a.Ordinal = i
		a.WorkspaceDir = in.WorkspaceDir
		a.State = "staged"
		if in.Passive {
			a.State = "deferred"
		}
	}
	for i := range in.Parts {
		if in.Parts[i].Type == "attachment" {
			id, ok := replacements[in.Parts[i].AttachmentID]
			if !ok {
				return errors.New("attachment_reference_invalid")
			}
			in.Parts[i].AttachmentID = id
		}
	}
	parts, err := json.Marshal(in.Parts)
	if err != nil {
		return errors.New("attachment_parts_invalid")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE messages SET input_parts_json=? WHERE id=?`, parts, in.ID); err != nil {
		return errors.New("attachment_parts_write_failed")
	}
	retention := s.AttachmentRetention
	if retention <= 0 {
		retention = 7 * 24 * time.Hour
	}
	for i := range in.Attachments {
		a := &in.Attachments[i]
		if s.AttachmentProtector == nil || !filepath.IsAbs(a.WorkspaceDir) || a.ResourceKey == "" || (a.ResourceType != "image" && a.ResourceType != "file") {
			return errors.New("attachment_metadata_invalid")
		}
		plain, _ := json.Marshal(map[string]string{"key": a.ResourceKey, "type": a.ResourceType})
		encrypted, version, e := s.AttachmentProtector.Seal(in.AppID, in.ID, a.ID, "resource", "attachment.v1", plain)
		if e != nil {
			return errors.New("attachment_encrypt_failed")
		}
		a.ExpiresAt = time.Now().UTC().Add(retention)
		_, e = tx.ExecContext(ctx, `INSERT INTO awb_attachments (id,message_id,ordinal,kind,original_name,size_bytes,resource_ref_enc,resource_key_version,workspace_dir,expires_at,state) VALUES (?,?,?,?,?,?,?,?,?,?,?)`, a.ID, in.ID, i, a.Kind, a.OriginalName, a.SizeBytes, encrypted, version, a.WorkspaceDir, a.ExpiresAt, a.State)
		if e != nil {
			return errors.New("attachment_metadata_write_failed")
		}
	}
	return nil
}

func (s *Store) loadInputParts(ctx context.Context, in *domain.Input) error {
	var parts []byte
	if s.DB.QueryRowContext(ctx, `SELECT input_parts_json FROM messages WHERE id=?`, in.ID).Scan(&parts) != nil {
		return errors.New("attachment_parts_read_failed")
	}
	if len(parts) > 0 && json.Unmarshal(parts, &in.Parts) != nil {
		return errors.New("attachment_parts_invalid")
	}
	if in.Kind != "file" && in.Kind != "image" && in.Kind != "post" {
		return nil
	}
	attachments, err := s.InputAttachments(ctx, in.ID, in.AppID)
	in.Attachments = attachments
	if len(attachments) > 0 {
		in.WorkspaceDir = attachments[0].WorkspaceDir
	}
	return err
}

func (s *Store) InputAttachments(ctx context.Context, message, app string) ([]domain.Attachment, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT a.id,a.message_id,a.ordinal,a.kind,a.original_name,a.mime_type,a.size_bytes,a.sha256,a.resource_ref_enc,a.resource_key_version,a.workspace_dir,a.local_relpath,a.state,a.error_code,a.expires_at FROM awb_attachments a JOIN awb_receipts r ON r.message_id=a.message_id WHERE a.message_id=? AND r.app_id=? ORDER BY a.ordinal`, message, app)
	if err != nil {
		return nil, errors.New("attachment_read_failed")
	}
	defer rows.Close()
	var result []domain.Attachment
	for rows.Next() {
		var a domain.Attachment
		var encrypted []byte
		var version int
		if rows.Scan(&a.ID, &a.MessageID, &a.Ordinal, &a.Kind, &a.OriginalName, &a.MIME, &a.SizeBytes, &a.SHA256, &encrypted, &version, &a.WorkspaceDir, &a.LocalRelpath, &a.State, &a.ErrorCode, &a.ExpiresAt) != nil {
			return nil, errors.New("attachment_read_failed")
		}
		if a.State == "ready" && version == 0 && len(encrypted) == 0 {
			// Offline adoption retains an already-saved local file, not a new
			// encrypted Feishu download reference. Original key versions remain
			// untouched in the legacy table and private backup.
			a.ResourceType = "file"
			if a.Kind == "image" {
				a.ResourceType = "image"
			}
			result = append(result, a)
			continue
		}
		if s.AttachmentProtector == nil {
			return nil, errors.New("attachment_key_unavailable")
		}
		plain, e := s.AttachmentProtector.Open(app, message, a.ID, "resource", "attachment.v1", encrypted, version)
		if e != nil {
			return nil, errors.New("attachment_decrypt_failed")
		}
		var ref struct {
			Key  string `json:"key"`
			Type string `json:"type"`
		}
		if json.Unmarshal(plain, &ref) != nil || ref.Key == "" {
			return nil, errors.New("attachment_reference_invalid")
		}
		a.ResourceKey, a.ResourceType = ref.Key, ref.Type
		result = append(result, a)
	}
	if rows.Err() != nil {
		return nil, errors.New("attachment_read_failed")
	}
	return result, nil
}

func (s *Store) UpdateAttachment(ctx context.Context, a domain.Attachment) error {
	if a.State != "downloading" && a.State != "ready" && a.State != "failed" && a.State != "cancelled" {
		return errors.New("attachment_state_invalid")
	}
	r, err := s.DB.ExecContext(ctx, `UPDATE awb_attachments SET state=?,kind=?,mime_type=?,size_bytes=?,sha256=?,local_relpath=?,error_code=? WHERE id=? AND message_id=? AND state IN ('staged','deferred','downloading','failed','cancelled')`, a.State, a.Kind, a.MIME, a.SizeBytes, a.SHA256, a.LocalRelpath, a.ErrorCode, a.ID, a.MessageID)
	if err != nil {
		return errors.New("attachment_state_failed")
	}
	n, err := r.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("attachment_state_conflict")
	}
	return nil
}

// Only recorded paths are returned. Cleanup never walks the user's workspace.
func (s *Store) InterruptedAttachments(ctx context.Context) ([]domain.Attachment, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,message_id,kind,mime_type,size_bytes,sha256,workspace_dir,local_relpath FROM awb_attachments WHERE state IN ('staged','downloading') LIMIT 200`)
	if err != nil {
		return nil, errors.New("attachment_recovery_read_failed")
	}
	defer rows.Close()
	var result []domain.Attachment
	for rows.Next() {
		var a domain.Attachment
		if rows.Scan(&a.ID, &a.MessageID, &a.Kind, &a.MIME, &a.SizeBytes, &a.SHA256, &a.WorkspaceDir, &a.LocalRelpath) != nil {
			return nil, errors.New("attachment_recovery_read_failed")
		}
		result = append(result, a)
	}
	return result, rows.Err()
}

func (s *Store) ExpiredAttachments(ctx context.Context) ([]domain.Attachment, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT a.id,a.message_id,a.workspace_dir,a.local_relpath FROM awb_attachments a WHERE a.state='ready' AND a.resource_key_version>0 AND a.expires_at<=CURRENT_TIMESTAMP(3) AND NOT EXISTS (SELECT 1 FROM awb_runs r JOIN awb_sessions s ON s.id=r.session_id WHERE (JSON_CONTAINS(r.input_message_ids,JSON_QUOTE(a.message_id)) OR JSON_CONTAINS(r.group_history_json,JSON_QUOTE(a.message_id),'$.MessageIDs')) AND (r.state IN ('queued','starting','running') OR s.state<>'archived')) ORDER BY a.expires_at LIMIT 100`)
	if err != nil {
		return nil, errors.New("attachment_cleanup_read_failed")
	}
	defer rows.Close()
	var result []domain.Attachment
	for rows.Next() {
		var a domain.Attachment
		if rows.Scan(&a.ID, &a.MessageID, &a.WorkspaceDir, &a.LocalRelpath) != nil {
			return nil, errors.New("attachment_cleanup_read_failed")
		}
		result = append(result, a)
	}
	return result, rows.Err()
}
func (s *Store) ExpireAttachment(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE awb_attachments SET state='expired' WHERE id=? AND state='ready'`, id)
	if err != nil {
		return errors.New("attachment_expire_failed")
	}
	return nil
}
