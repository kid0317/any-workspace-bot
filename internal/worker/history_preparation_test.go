package worker

import (
	"context"
	"errors"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type historyRepo struct {
	*memoryRepo
	history *domain.GroupHistory
}

type imagePreparer struct{ path string }

func (p imagePreparer) Prepare(_ context.Context, _ domain.App, in domain.Input) (domain.Input, error) {
	in.Content = []domain.Content{{Type: "image", Path: p.path, MIME: "image/png", AttachmentID: in.MessageID}}
	return in, nil
}
func (imagePreparer) Discard(context.Context, []domain.Input, string) error { return nil }

func TestHistoryAndCurrentImagesShareOneNativeFrameBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "image.png")
	f, e := os.Create(path)
	if e != nil {
		t.Fatal(e)
	}
	if e = f.Truncate(3 * 1024 * 1024); e != nil {
		t.Fatal(e)
	}
	f.Close()
	h := &domain.GroupHistory{Through: 4, Total: 1, Inputs: []domain.Input{{ID: "history", MessageID: "old-image", Parts: []domain.InputPart{{Type: "attachment", AttachmentID: "a"}}, Attachments: []domain.Attachment{{ID: "a", State: "deferred"}}}}}
	w := &channelWorker{app: domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}, m: &Manager{repo: &historyRepo{memoryRepo: newMemoryRepo(), history: h}, options: Options{Inputs: imagePreparer{path}}}}
	out, e := w.prepareMessage(context.Background(), w.app, domain.Input{MentionHistory: true, MessageID: "new-image", Attachments: []domain.Attachment{{ID: "b"}}})
	if e != nil {
		t.Fatal(e)
	}
	files := 0
	for _, p := range out.Content {
		if p.Type == "image" {
			t.Fatal("combined frame exceeded native budget")
		}
		if strings.Contains(p.Text, path) {
			files++
		}
	}
	if files != 2 {
		t.Fatal("fallback dropped saved files", files)
	}
}

func (r *historyRepo) FreezeGroupHistory(context.Context, domain.Input) (*domain.GroupHistory, error) {
	return r.history, nil
}

type recordingInput struct {
	seen []domain.Input
	err  error
}

func (p *recordingInput) Prepare(_ context.Context, _ domain.App, in domain.Input) (domain.Input, error) {
	p.seen = append(p.seen, in)
	if p.err != nil {
		return in, p.err
	}
	in.Content = domain.MessageContent([]domain.Input{in})
	return in, nil
}

func TestUnsupportedHistoryResourceKeepsSupportedFileAndTemporaryFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			h := &domain.GroupHistory{Through: 4, Total: 1, Inputs: []domain.Input{{ID: "source", MessageID: "old", Parts: []domain.InputPart{{Type: "text", Text: "original caption"}, {Type: "attachment", AttachmentID: "audio"}, {Type: "attachment", AttachmentID: "document"}}, Attachments: []domain.Attachment{{ID: "audio", Kind: "file", OriginalName: "voice.mp3", State: "deferred"}, {ID: "document", Kind: "file", OriginalName: "notes.txt", State: "deferred"}}}}}
			p := &recordingInput{}
			if fail {
				p.err = errors.New("attachment_download_failed")
			}
			w := &channelWorker{app: domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}, m: &Manager{repo: &historyRepo{memoryRepo: newMemoryRepo(), history: h}, options: Options{Inputs: p}}}
			out, e := w.prepareMessage(context.Background(), w.app, domain.Input{MentionHistory: true, Text: "CURRENT"})
			if fail {
				if e == nil {
					t.Fatal("temporary download error consumed history")
				}
				return
			}
			if e != nil || len(p.seen) != 1 || len(p.seen[0].Attachments) != 2 || p.seen[0].Attachments[0].ID != "audio" || p.seen[0].Attachments[1].ID != "document" {
				t.Fatal("unsupported resource dropped valid file", e)
			}
			body := domain.MessageContent([]domain.Input{out})[0].Text
			if !strings.Contains(body, "original caption") || strings.Contains(body, "unsupported_audio_input") || !strings.Contains(body, "CURRENT") || out.GroupHistory.OmittedAttachments != 0 {
				t.Fatal("lost omission/current input")
			}
		})
	}
}
func (p *recordingInput) Discard(context.Context, []domain.Input, string) error { return nil }

func TestHistoryPreparationKeepsSourceOrderAndCurrentQuestionOnce(t *testing.T) {
	h := &domain.GroupHistory{After: 1, Through: 4, Total: 2, MessageIDs: []string{"m2", "m3"}, Inputs: []domain.Input{
		{ID: "m2", MessageID: "om2", SenderID: "person-one", Text: "old discussion", Kind: "text"},
		{ID: "m3", MessageID: "om3", SenderID: "person-two", Parts: []domain.InputPart{{Type: "text", Text: "caption"}, {Type: "attachment", AttachmentID: "a"}}, Attachments: []domain.Attachment{{ID: "a", State: "deferred"}}},
	}}
	p := &recordingInput{}
	m := &Manager{repo: &historyRepo{memoryRepo: newMemoryRepo(), history: h}, options: Options{Inputs: p}}
	w := &channelWorker{app: domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}, m: m}
	out, err := w.prepareMessage(context.Background(), w.app, domain.Input{MentionHistory: true, Text: "CURRENT_UNIQUE", MessageID: "om4"})
	if err != nil {
		t.Fatal(err)
	}
	body := domain.MessageContent([]domain.Input{out})[0].Text
	if strings.Count(body, "CURRENT_UNIQUE") != 1 || !strings.Contains(body, "old discussion") || !strings.Contains(body, "person-one") || strings.Index(body, "old discussion") > strings.Index(body, "caption") {
		t.Fatal("lost history order/source/current", body)
	}
	if len(p.seen) != 1 || p.seen[0].MessageID != "om3" {
		t.Fatal("used current message for historic download")
	}
}

func TestHistoryBoundsMarkOmittedResourcesAndText(t *testing.T) {
	h := &domain.GroupHistory{After: 1, Through: 8, Total: 21, OmittedMessages: 1, Inputs: []domain.Input{{ID: "old", Text: strings.Repeat("中", 32001), Parts: []domain.InputPart{{Type: "text", Text: strings.Repeat("中", 32001)}}}}}
	for i := 0; i < 5; i++ {
		id := string(rune('a' + i))
		h.Inputs[0].Parts = append(h.Inputs[0].Parts, domain.InputPart{Type: "attachment", AttachmentID: id})
		h.Inputs[0].Attachments = append(h.Inputs[0].Attachments, domain.Attachment{ID: id, State: "deferred"})
	}
	p := &recordingInput{}
	w := &channelWorker{app: domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}, m: &Manager{repo: &historyRepo{memoryRepo: newMemoryRepo(), history: h}, options: Options{Inputs: p}}}
	out, err := w.prepareMessage(context.Background(), w.app, domain.Input{MentionHistory: true, Text: "current"})
	if err != nil {
		t.Fatal(err)
	}
	if out.GroupHistory.OmittedText != 1 || out.GroupHistory.OmittedAttachments != 1 || len(p.seen[0].Attachments) != 4 {
		t.Fatal("budget not bounded", out.GroupHistory)
	}
	body := domain.MessageContent([]domain.Input{out})[0].Text
	if !strings.Contains(body, "truncated") || !strings.Contains(body, "history.record_get") {
		t.Fatal("silent truncation")
	}
}
