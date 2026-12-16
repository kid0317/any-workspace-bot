package storage

import (
	"context"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
	"testing"
	"time"
)

func TestS08MySQLHistoryRangeAdvancesOnlyOnStart(t *testing.T) {
	if os.Getenv("ANYBOT_MYSQL_INTEGRATION") != "1" {
		t.Skip("explicit development DB opt-in")
	}
	cfg, err := config.Load(os.Getenv("ANYBOT_INTEGRATION_CONFIG"), os.Getenv("ANYBOT_INTEGRATION_ENV_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	a := domain.App{ID: chatID(), Name: "s08-" + chatID(), FeishuAppID: "cli_" + chatID(), FeishuAppSecret: "synthetic", WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Model: "fixture", ReasoningEffort: "high", GroupMessageTriggerMode: "mention_only"}
	if _, err = s.ImportApp(ctx, a); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, q := range []string{"DELETE FROM awb_runs WHERE app_id=?", "DELETE FROM awb_sessions WHERE app_id=?", "DELETE a FROM awb_attachments a JOIN awb_receipts r ON r.message_id=a.message_id WHERE r.app_id=?", "DELETE FROM awb_receipts WHERE app_id=?", "DELETE m FROM messages m JOIN chat_groups c ON c.id=m.chat_group_id WHERE c.app_id=?", "DELETE FROM chat_groups WHERE app_id=?", "DELETE FROM apps WHERE id=?"} {
			if _, e := s.DB.ExecContext(context.Background(), q, a.ID); e != nil {
				t.Error(e)
			}
		}
	}()
	ingest := func(id, chat, text string) domain.Input {
		t.Helper()
		in, dup, e := s.Ingest(ctx, domain.Input{AppID: a.ID, MessageID: id, ChatType: "group", ChatID: chat, SenderID: "human", Text: text, Kind: "text"})
		if e != nil || dup {
			t.Fatal(e)
		}
		return in
	}
	one := ingest("one", "g", "first")
	_ = ingest("other", "another", "must not leak")
	two := ingest("two", "g", "second")
	trigger := ingest("trigger", "g", "current once")
	h, e := s.FreezeGroupHistory(ctx, trigger)
	if e != nil || h.Total != 2 || len(h.Inputs) != 2 || h.Inputs[0].ID != one.ID || h.Inputs[1].ID != two.ID {
		t.Fatalf("range=%+v err=%v", h, e)
	}
	profile := domain.Profile{ID: "fixture", Engine: "mock"}
	session := domain.Session{ID: chatID(), AppID: a.ID, ChannelID: one.ChannelID, WorkspaceDir: a.WorkspaceDir, Engine: "mock", NativeID: "fixture", State: "active", Profile: profile}
	if err = s.CreateSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	makeRun := func(in domain.Input, h *domain.GroupHistory) domain.Run {
		t.Helper()
		r := domain.Run{ID: chatID(), SessionID: session.ID, AppID: a.ID, ChannelID: one.ChannelID, Profile: profile, MessageIDs: []string{in.ID}, GroupHistory: h}
		if e := s.SetInputState(ctx, r.MessageIDs, "queued", ""); e != nil {
			t.Fatal(e)
		}
		if e := s.CreateRun(ctx, r); e != nil {
			t.Fatal(e)
		}
		return r
	}
	failed := makeRun(trigger, h)
	if err = s.FinishRun(ctx, failed.ID, "failed", "", "engine_start_failed"); err != nil {
		t.Fatal(err)
	}
	retry := ingest("retry", "g", "retry")
	h, e = s.FreezeGroupHistory(ctx, retry)
	if e != nil || h.Total != 3 || h.After != 0 {
		t.Fatal("unstarted run consumed range", h, e)
	}
	good := makeRun(retry, h)
	if e = s.StartRun(ctx, good.ID); e != nil {
		t.Fatal(e)
	}
	if e = s.StartRun(ctx, good.ID); e != nil {
		t.Fatal("duplicate start", e)
	}
	if err = s.FinishRun(ctx, good.ID, "succeeded", "ok", ""); err != nil {
		t.Fatal(err)
	}
	_ = ingest("new-info", "g", "third")
	next := ingest("next-trigger", "g", "next")
	h, e = s.FreezeGroupHistory(ctx, next)
	if e != nil || h.Total != 1 || h.After != retry.Seq || h.Inputs[0].MessageID != "new-info" {
		t.Fatal("range repeated/late leaked", h, e)
	}
	if e = s.ArchiveSession(ctx, one.ChannelID, session.ID); e != nil {
		t.Fatal(e)
	}
	h2, e := s.FreezeGroupHistory(ctx, next)
	if e != nil || h2.After != h.After {
		t.Fatal("new cleared history", e)
	}
	// Switching the same mode must not swallow pending discussion.
	if e = s.SetGroupMode(ctx, a.ID, "mention_only"); e != nil {
		t.Fatal(e)
	}
	h2, e = s.FreezeGroupHistory(ctx, next)
	if e != nil || h2.After != h.After {
		t.Fatal("same-mode update cleared cursor", e)
	}
	if e = s.SetGroupMode(ctx, a.ID, "all"); e != nil {
		t.Fatal(e)
	}
	if e = s.SetGroupMode(ctx, a.ID, "mention_only"); e != nil {
		t.Fatal(e)
	}
	last := ingest("fresh-activation", "g", "fresh")
	h2, e = s.FreezeGroupHistory(ctx, last)
	if e != nil || h2.Total != 0 {
		t.Fatal("mode switch replayed all", e)
	}
	// Deferred media survives restart maintenance and is retained when consumed
	// through history rather than through the Run's direct receipt list.
	s.AttachmentProtector = fixtureProtector{}
	file, dup, e := s.Ingest(ctx, domain.Input{AppID: a.ID, MessageID: "om_s08_file", ChatType: "group", ChatID: "g", SenderID: "human", Kind: "file", Passive: true, WorkspaceDir: a.WorkspaceDir, Parts: []domain.InputPart{{Type: "attachment", AttachmentID: "0"}}, Attachments: []domain.Attachment{{ID: "0", Kind: "file", OriginalName: "fixture.txt", ResourceKey: "synthetic", ResourceType: "file"}}})
	if e != nil || dup || len(file.Attachments) != 1 || file.Attachments[0].State != "deferred" {
		t.Fatal("quiet media staging", e)
	}
	interrupted, e := s.InterruptedAttachments(ctx)
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range interrupted {
		if v.ID == file.Attachments[0].ID {
			t.Fatal("restart interrupted deferred media")
		}
	}
	a1 := file.Attachments[0]
	a1.State = "downloading"
	if e = s.UpdateAttachment(ctx, a1); e != nil {
		t.Fatal(e)
	}
	a1.State = "ready"
	if e = s.UpdateAttachment(ctx, a1); e != nil {
		t.Fatal(e)
	}
	if _, e = s.DB.ExecContext(ctx, `UPDATE awb_attachments SET expires_at=DATE_SUB(CURRENT_TIMESTAMP(3),INTERVAL 1 SECOND) WHERE id=?`, a1.ID); e != nil {
		t.Fatal(e)
	}
	session.ID = chatID()
	session.NativeID = "new-fixture"
	if e = s.CreateSession(ctx, session); e != nil {
		t.Fatal(e)
	}
	task := ingest("media-trigger", "g", "read saved material")
	media, e := s.FreezeGroupHistory(ctx, task)
	if e != nil {
		t.Fatal(e)
	}
	r := makeRun(task, media)
	if e = s.StartRun(ctx, r.ID); e != nil {
		t.Fatal(e)
	}
	if e = s.FinishRun(ctx, r.ID, "succeeded", "ok", ""); e != nil {
		t.Fatal(e)
	}
	contains := func() bool {
		t.Helper()
		list, e := s.ExpiredAttachments(ctx)
		if e != nil {
			t.Fatal(e)
		}
		for _, v := range list {
			if v.ID == a1.ID {
				return true
			}
		}
		return false
	}
	if contains() {
		t.Fatal("history file expired while session active")
	}
	if e = s.ArchiveSession(ctx, one.ChannelID, session.ID); e != nil {
		t.Fatal(e)
	}
	if !contains() {
		t.Fatal("history file retained after archive")
	}
	for i := 0; i < 21; i++ {
		ingest(fmt.Sprintf("bounded-%d", i), "g", "bounded text")
	}
	bounded := ingest("bounded-trigger", "g", "current")
	h3, e := s.FreezeGroupHistory(ctx, bounded)
	if e != nil || h3.Total != 21 || h3.OmittedMessages != 1 || len(h3.Inputs) != 20 || h3.Inputs[0].MessageID != "bounded-1" || h3.Inputs[19].MessageID != "bounded-20" {
		t.Fatal("bounded range lost order or truncation", h3, e)
	}
}
