package adoption

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
	"path/filepath"
)

func mapAttachments(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT a.id,a.message_id,a.kind,COALESCE(a.original_name_safe,''),COALESCE(a.observed_mime,''),COALESCE(a.byte_size,0),COALESCE(a.sha256,''),a.relative_path,apps.workspace_dir,m.user_content,COALESCE(a.retention_deadline,a.created_at) FROM attachments a JOIN messages m ON m.id=a.message_id JOIN chat_groups c ON c.id=a.chat_group_id JOIN apps ON apps.id=c.app_id WHERE a.state='ready' ORDER BY a.message_id,a.created_at,a.id`)
	if err != nil {
		return err
	}
	type saved struct {
		a    domain.Attachment
		text string
	}
	var items []saved
	for rows.Next() {
		var v saved
		var path, workspace string
		if err = rows.Scan(&v.a.ID, &v.a.MessageID, &v.a.Kind, &v.a.OriginalName, &v.a.MIME, &v.a.SizeBytes, &v.a.SHA256, &path, &workspace, &v.text, &v.a.ExpiresAt); err != nil {
			rows.Close()
			return err
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(workspace, path)
		}
		canonical, e := filepath.EvalSymlinks(path)
		if e != nil {
			rows.Close()
			return errors.New("legacy_saved_file_unavailable")
		}
		info, e := os.Stat(canonical)
		if e != nil || !info.Mode().IsRegular() {
			rows.Close()
			return errors.New("legacy_saved_file_unavailable")
		}
		digest, e := config.FileDigest(canonical)
		if e != nil || (v.a.SHA256 != "" && v.a.SHA256 != digest) {
			rows.Close()
			return errors.New("legacy_saved_file_changed")
		}
		v.a.WorkspaceDir, v.a.LocalRelpath, v.a.SHA256, v.a.SizeBytes = filepath.Dir(canonical), filepath.Base(canonical), digest, info.Size()
		items = append(items, v)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	parts := map[string][]domain.InputPart{}
	for _, v := range items {
		if _, ok := parts[v.a.MessageID]; !ok {
			parts[v.a.MessageID] = []domain.InputPart{{Type: "text", Text: v.text}}
		}
		ordinal := len(parts[v.a.MessageID]) - 1
		if _, err = tx.ExecContext(ctx, `INSERT IGNORE INTO awb_attachments (id,message_id,ordinal,kind,original_name,mime_type,size_bytes,sha256,resource_ref_enc,resource_key_version,workspace_dir,local_relpath,state,expires_at) VALUES (?,?,?,?,?,?,?,?,X'',0,?,?,'ready',?)`, v.a.ID, v.a.MessageID, ordinal, v.a.Kind, v.a.OriginalName, v.a.MIME, v.a.SizeBytes, v.a.SHA256, v.a.WorkspaceDir, v.a.LocalRelpath, v.a.ExpiresAt); err != nil {
			return err
		}
		parts[v.a.MessageID] = append(parts[v.a.MessageID], domain.InputPart{Type: "attachment", AttachmentID: v.a.ID})
	}
	for message, p := range parts {
		raw, _ := json.Marshal(p)
		if _, err = tx.ExecContext(ctx, `UPDATE messages SET input_parts_json=? WHERE id=?`, raw, message); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE awb_receipts SET kind='post' WHERE message_id=? AND reason='legacy_import'`, message); err != nil {
			return err
		}
	}
	return nil
}
