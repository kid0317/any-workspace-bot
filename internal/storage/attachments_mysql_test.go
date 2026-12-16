package storage_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/attachment"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/feishuaction"
	"github.com/kid0317/any-workspace-bot/internal/storage"
)

// Maintenance is filtered to this test's own rows, never another App's files.
type ownAttachments struct {
	store *storage.Store
	id    string
}

func (o ownAttachments) ExpiredAttachments(ctx context.Context) ([]domain.Attachment, error) {
	rows, e := o.store.ExpiredAttachments(ctx)
	var own []domain.Attachment
	for _, a := range rows {
		if a.ID == o.id {
			own = append(own, a)
		}
	}
	return own, e
}
func (o ownAttachments) ExpireAttachment(ctx context.Context, id string) error {
	if id != o.id {
		return fmt.Errorf("fixture scope mismatch")
	}
	return o.store.ExpireAttachment(ctx, id)
}

func TestS05MySQLAttachmentTransactionEncryptionAndActiveRetention(t *testing.T) {
	if os.Getenv("ANYBOT_MYSQL_INTEGRATION") != "1" {
		t.Skip("explicit development MySQL opt-in required")
	}
	cfg, err := config.Load(os.Getenv("ANYBOT_INTEGRATION_CONFIG"), os.Getenv("ANYBOT_INTEGRATION_ENV_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store, err := storage.Open(ctx, cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.VerifySchema(ctx); err != nil {
		t.Fatal(err)
	}
	protector, err := feishuaction.NewResultProtector([]feishuaction.KeyConfig{{Version: 1, Key: bytes.Repeat([]byte{0xa5}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	store.AttachmentProtector = protector
	id := fmt.Sprintf("s05-%d", time.Now().UnixNano())
	root := t.TempDir()
	app := domain.App{ID: id, Name: id, FeishuAppID: "cli_" + id, FeishuAppSecret: "synthetic", WorkspaceDir: root, WorkspaceMode: "work", Model: "fixture", ReasoningEffort: "high", GroupMessageTriggerMode: "all"}
	if _, err = store.ImportApp(ctx, app); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, query := range []string{"DELETE d FROM awb_delivery_slots d JOIN awb_runs r ON r.id=d.run_id WHERE r.app_id=?", "DELETE FROM awb_runs WHERE app_id=?", "DELETE FROM awb_sessions WHERE app_id=?", "DELETE a FROM awb_attachments a JOIN messages m ON m.id=a.message_id JOIN chat_groups c ON c.id=m.chat_group_id WHERE c.app_id=?", "DELETE FROM awb_receipts WHERE app_id=?", "DELETE m FROM messages m JOIN chat_groups c ON c.id=m.chat_group_id WHERE c.app_id=?", "DELETE FROM chat_groups WHERE app_id=?", "DELETE FROM apps WHERE id=?"} {
			if _, e := store.DB.ExecContext(context.Background(), query, id); e != nil {
				t.Error("fixture cleanup failed", e)
			}
		}
	}()
	source := domain.Input{AppID: id, MessageID: "om_fixture", ChatType: "group", ChatID: "fixture-group", SenderID: "fixture-user", Kind: "file", WorkspaceDir: root, Parts: []domain.InputPart{{Type: "text", Text: "first"}, {Type: "attachment", AttachmentID: "0"}, {Type: "text", Text: "last"}}, Attachments: []domain.Attachment{{ID: "0", Kind: "file", OriginalName: "材料.txt", ResourceType: "file", ResourceKey: "fixture-private-resource"}}}
	in, duplicate, err := store.Ingest(ctx, source)
	if err != nil || duplicate {
		t.Fatal("ingest", err)
	}
	again, duplicate, err := store.Ingest(ctx, source)
	if err != nil || !duplicate || again.ID != in.ID || len(again.Attachments) != 1 || again.Parts[1].AttachmentID != again.Attachments[0].ID || again.Attachments[0].ResourceKey != "fixture-private-resource" {
		t.Fatal("receipt/parts/metadata duplicate contract", err)
	}
	a := again.Attachments[0]
	var encrypted []byte
	if store.DB.QueryRowContext(ctx, "SELECT resource_ref_enc FROM awb_attachments WHERE id=?", a.ID).Scan(&encrypted) != nil || bytes.Contains(encrypted, []byte("fixture-private-resource")) {
		t.Fatal("resource key stored in clear")
	}
	a.State, a.LocalRelpath = "downloading", filepath.Join("tmp_file/anybot-input", id, "om_fixture", a.ID)
	if err = store.UpdateAttachment(ctx, a); err != nil {
		t.Fatal(err)
	}
	a.LocalRelpath += ".txt"
	a.State, a.MIME, a.SHA256, a.SizeBytes = "ready", "text/plain", "fixture-hash", 7
	path := filepath.Join(root, a.LocalRelpath)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = store.UpdateAttachment(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.ExecContext(ctx, "UPDATE awb_attachments SET expires_at='2000-01-01' WHERE id=?", a.ID); err != nil {
		t.Fatal(err)
	}
	session := domain.Session{ID: "session-" + id, AppID: id, ChannelID: in.ChannelID, WorkspaceDir: root, Profile: enginegateway.MockProfile(), Engine: "mock", NativeID: "mock-native", State: "active"}
	if err = store.CreateSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	if err = store.SetInputState(ctx, []string{in.ID}, "queued", ""); err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: "run-" + id, SessionID: session.ID, ChannelID: in.ChannelID, AppID: id, Profile: session.Profile, MessageIDs: []string{in.ID}}
	if err = store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err = store.FinishRun(ctx, run.ID, "succeeded", "fixture", ""); err != nil {
		t.Fatal(err)
	}
	own := ownAttachments{store: store, id: a.ID}
	expired, err := own.ExpiredAttachments(ctx)
	if err != nil || len(expired) != 0 {
		t.Fatal("active session attachment would expire", err)
	}
	newRoot := t.TempDir()
	if _, err = store.DB.ExecContext(ctx, "UPDATE apps SET workspace_dir=? WHERE id=? AND name=?", newRoot, id, id); err != nil {
		t.Fatal(err)
	}
	if err = store.ArchiveSession(ctx, in.ChannelID, session.ID); err != nil {
		t.Fatal(err)
	}
	expired, err = own.ExpiredAttachments(ctx)
	if err != nil || len(expired) != 1 || expired[0].WorkspaceDir != root {
		t.Fatal("recorded workspace or archive expiry invalid", err)
	}
	if err = attachment.Cleanup(ctx, own); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("expired bytes remain")
	}
	var state, workspace string
	if store.DB.QueryRowContext(ctx, "SELECT state,workspace_dir FROM awb_attachments WHERE id=?", a.ID).Scan(&state, &workspace) != nil || state != "expired" || workspace != root {
		t.Fatal("expiry dropped metadata or rewrote root")
	}
}
