package worker

import (
	"context"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"testing"
)

func TestMentionOnlyQuietCommandsAndFilesDoNotAllocateWorker(t *testing.T) {
	repo := newMemoryRepo()
	app := domain.App{ID: "a", Enabled: true, WorkspaceDir: t.TempDir(), GroupMessageTriggerMode: "mention_only"}
	m := New(repo, &fakeConversation{}, enginegateway.NewMock(0), func(domain.App) output.Client { return &fakeClient{} }, Options{}, nil)
	defer m.Stop(context.Background())
	for _, kind := range []string{"text", "file", "unsupported"} {
		in := domain.Input{MessageID: kind, ChatType: "group", ChatID: "chat", SenderID: "human", Kind: kind, Text: "/new"}
		if err := m.Accept(context.Background(), app, in); err != nil {
			t.Fatal(err)
		}
		if repo.states[kind] != "not_triggered" {
			t.Fatalf("quiet %s became %s", kind, repo.states[kind])
		}
		if repo.inputs["a:"+kind].Command != "" {
			t.Fatal("quiet command classified")
		}
	}
	if len(repo.runs) != 0 || m.Snapshot().ActiveWorkers != 0 {
		t.Fatal("quiet message allocated execution")
	}
}

func TestMentionHistoryCannotBatchWithOtherTriggers(t *testing.T) {
	w := &channelWorker{queue: []domain.Input{{SenderID: "s", Kind: "text", MentionHistory: true}, {SenderID: "s", Kind: "text", MentionHistory: true}, {SenderID: "s", Kind: "text"}}}
	for range 3 {
		if len(w.nextBatch()) != 1 {
			t.Fatal("mention triggers batched")
		}
	}
}

type quietArchiver struct {
	recordingInput
	archived []domain.Input
}

func (a *quietArchiver) Archive(_ context.Context, _ domain.App, in domain.Input) error {
	a.archived = append(a.archived, in)
	return nil
}

func TestQuietAttachmentArchivesOnceWithoutRunReplyOrHistoryConsumption(t *testing.T) {
	repo, api, archive := newMemoryRepo(), &fakeClient{}, &quietArchiver{}
	app := domain.App{ID: "a", Enabled: true, WorkspaceDir: t.TempDir(), GroupMessageTriggerMode: "mention_only"}
	m := New(repo, &fakeConversation{}, enginegateway.NewMock(0), func(domain.App) output.Client { return api }, Options{Inputs: archive}, nil)
	defer m.Stop(context.Background())
	in := domain.Input{MessageID: "quiet-file", ChatType: "group", ChatID: "g", SenderID: "person", Kind: "file", Attachments: []domain.Attachment{{ID: "file", Kind: "file", OriginalName: "recording.mp3"}}}
	for range 2 {
		if err := m.Accept(context.Background(), app, in); err != nil {
			t.Fatal(err)
		}
	}
	if len(archive.archived) != 1 || len(archive.seen) != 0 || len(repo.runs) != 0 || len(api.texts) != 0 || len(api.cards) != 0 || m.Snapshot().ActiveWorkers != 0 || repo.states["quiet-file"] != "not_triggered" {
		t.Fatal("quiet archive started execution or repeated", m.Snapshot())
	}
}
