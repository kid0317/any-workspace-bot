package attachment

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

type memoryLedger struct{ saved []domain.Attachment }

func (r *memoryLedger) UpdateAttachment(_ context.Context, a domain.Attachment) error {
	r.saved = append(r.saved, a)
	return nil
}

type cancellableBody struct {
	ctx     context.Context
	started chan struct{}
	first   bool
}

func (b *cancellableBody) Read(p []byte) (int, error) {
	if !b.first {
		b.first = true
		n := copy(p, "partial bytes")
		close(b.started)
		return n, nil
	}
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}
func (b *cancellableBody) Close() error { return nil }

type cancellingSource struct{ started chan struct{} }

func (s cancellingSource) Download(ctx context.Context, _, _, _ string, _ int64) (io.ReadCloser, string, error) {
	return &cancellableBody{ctx: ctx, started: s.started}, "text/plain", nil
}

func TestCancellationRemovesWrittenPartialAndRecordsCancelled(t *testing.T) {
	root := t.TempDir()
	repo := &memoryLedger{}
	started := make(chan struct{})
	s := Service{Repo: repo, Downloaders: func(domain.App) Downloader { return cancellingSource{started} }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := s.Prepare(ctx, domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}, fixture(root, "file.txt", "file"))
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatal("cancel lost", err)
		}
	case <-time.After(time.Second):
		t.Fatal("preparation did not stop")
	}
	files, _ := filepath.Glob(filepath.Join(root, "tmp_file/anybot-input/app/om_fixture/*"))
	if len(files) != 0 {
		t.Fatal("partial remains after cancellation")
	}
	if len(repo.saved) == 0 || repo.saved[len(repo.saved)-1].State != "cancelled" {
		t.Fatal("cancel state not persisted")
	}
}

func TestDeclaredImageMIMEAndSignatureMustMatch(t *testing.T) {
	root := t.TempDir()
	src := &source{data: "\xff\xd8\xff\xe0" + strings.Repeat("x", 40), mime: "image/png"}
	s := Service{Repo: &memoryLedger{}, Downloaders: func(domain.App) Downloader { return src }}
	_, err := s.Prepare(context.Background(), domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true,"images":true}`}}, fixture(root, "picture.png", "image"))
	if err == nil || err.Error() != "attachment_mime_mismatch" {
		t.Fatal("mismatched image accepted", err)
	}
}

type source struct {
	calls int
	data  string
	mime  string
}

func (s *source) Download(_ context.Context, _, _, _ string, _ int64) (io.ReadCloser, string, error) {
	s.calls++
	return io.NopCloser(strings.NewReader(s.data)), s.mime, nil
}

func fixture(root, name, kind string) domain.Input {
	return domain.Input{ID: "message-row", AppID: "app", MessageID: "om_fixture", WorkspaceDir: root, Parts: []domain.InputPart{{Type: "text", Text: "first"}, {Type: "attachment", AttachmentID: "attachment-id"}, {Type: "text", Text: "last"}}, Attachments: []domain.Attachment{{ID: "attachment-id", MessageID: "message-row", OriginalName: name, Kind: kind, ResourceType: "file", ResourceKey: "private-key", WorkspaceDir: root, State: "staged"}}}
}

func TestPreparedHistoricalFileIsReusedWithoutAnotherDownload(t *testing.T) {
	root := t.TempDir()
	src := &source{data: "historical bytes", mime: "text/plain"}
	repo := &memoryLedger{}
	s := Service{Repo: repo, Downloaders: func(domain.App) Downloader { return src }}
	app := domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}
	in := fixture(root, "history.txt", "file")
	in.Attachments[0].State, in.Attachments[0].ErrorCode = "failed", "attachment_interrupted"
	first, err := s.Prepare(context.Background(), app, in)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Prepare(context.Background(), app, first)
	if err != nil {
		t.Fatal(err)
	}
	if src.calls != 1 || first.Attachments[0].SHA256 != second.Attachments[0].SHA256 {
		t.Fatal("ready file downloaded again")
	}
	if first.Attachments[0].ErrorCode != "" {
		t.Fatal("ready retry retained old error")
	}
}

func TestPrepareAtomicFileAndOrderedManifest(t *testing.T) {
	root := t.TempDir()
	repo := &memoryLedger{}
	download := &source{data: "hidden file content\n", mime: "text/plain"}
	s := Service{Repo: repo, Downloaders: func(domain.App) Downloader { return download }}
	in, err := s.Prepare(context.Background(), domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}, fixture(root, "../原名.txt", "file"))
	if err != nil || len(in.Content) != 3 {
		t.Fatalf("prepare: %+v %v", in, err)
	}
	a := in.Attachments[0]
	data, err := os.ReadFile(filepath.Join(root, a.LocalRelpath))
	if err != nil || string(data) != download.data || a.SHA256 == "" || a.State != "ready" {
		t.Fatal("atomic file/hash missing")
	}
	if in.Content[0].Text != "first" || in.Content[2].Text != "last" || strings.Contains(in.Content[1].Text, "private-key") {
		t.Fatal("manifest order or secret invalid")
	}
	if _, err := os.Stat(filepath.Join(root, a.LocalRelpath) + ".part"); !os.IsNotExist(err) {
		t.Fatal("partial file remained")
	}
}

func TestImagesWithoutNativeEncodingAreSavedAndPassedAsFiles(t *testing.T) {
	for _, tc := range []struct {
		name, data, mime, policy string
	}{
		{"picture.png", "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 40), "image/png", `{"version":1,"files":true}`},
		{"renamed.bin", "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 40), "application/octet-stream", `{"version":1,"files":true}`},
		{"animation.gif", "GIF89a" + strings.Repeat("x", 40), "image/gif", `{"version":1,"files":true,"images":true}`},
		{"large.png", "\x89PNG\r\n\x1a\n" + strings.Repeat("x", MaxEncodedImageBytes), "image/png", `{"version":1,"files":true,"images":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			src := &source{data: tc.data, mime: tc.mime}
			s := Service{Repo: &memoryLedger{}, Downloaders: func(domain.App) Downloader { return src }}
			in, err := s.Prepare(context.Background(), domain.App{Profile: domain.Profile{InputPolicy: tc.policy}}, fixture(root, tc.name, "file"))
			if err != nil {
				t.Fatalf("image should reach Agent as a saved file: %v", err)
			}
			a := in.Attachments[0]
			path := filepath.Join(root, a.LocalRelpath)
			data, err := os.ReadFile(path)
			if err != nil || string(data) != tc.data || a.State != "ready" || a.Kind != "image" {
				t.Fatal("original image bytes and metadata were not retained")
			}
			if len(in.Content) != 3 || in.Content[1].Type != "text" || !strings.Contains(in.Content[1].Text, path) || strings.Contains(in.Content[1].Text, "private-key") || in.Content[0].Text != "first" || in.Content[2].Text != "last" {
				t.Fatal("image file manifest/order missing")
			}
		})
	}
}

func TestVerifiedImageWithinBudgetKeepsNativeContent(t *testing.T) {
	root := t.TempDir()
	src := &source{data: "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 40), mime: "image/png"}
	s := Service{Repo: &memoryLedger{}, Downloaders: func(domain.App) Downloader { return src }}
	in, err := s.Prepare(context.Background(), domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true,"images":true}`}}, fixture(root, "picture.png", "image"))
	if err != nil || len(in.Content) != 3 || in.Content[1].Type != "image" || in.Content[1].Path != filepath.Join(root, in.Attachments[0].LocalRelpath) {
		t.Fatalf("verified native image route changed: %v %+v", err, in.Content)
	}
}

func TestMediaFilesAreSavedWithoutNativeMediaInput(t *testing.T) {
	for _, tc := range []struct {
		name, data string
	}{{"voice.mp3", "ID3 media fixture"}, {"movie.mp4", "video fixture"}, {"renamed-flac.bin", "fLaC" + strings.Repeat("x", 40)}, {"renamed-ogg.bin", "OggS\x00" + strings.Repeat("x", 40)}, {"vector.svg", `<svg xmlns="http://www.w3.org/2000/svg"><text>saved file</text></svg>`}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			repo := &memoryLedger{}
			src := &source{data: tc.data}
			s := Service{Repo: repo, Downloaders: func(domain.App) Downloader { return src }}
			app := domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}
			out, err := s.Prepare(context.Background(), app, fixture(root, tc.name, "file"))
			if err != nil || src.calls != 1 {
				t.Fatalf("admission: %v calls=%d", err, src.calls)
			}
			b, e := os.ReadFile(filepath.Join(root, out.Attachments[0].LocalRelpath))
			if e != nil || string(b) != tc.data || out.Attachments[0].SHA256 == "" || out.Content[1].Type != "text" {
				t.Fatal("file not preserved", e)
			}
			if _, e = s.Prepare(context.Background(), app, out); e != nil || src.calls != 1 {
				t.Fatal("ready media file not reusable", e)
			}
			for _, kind := range []string{"audio", "video"} {
				if Admission(app.Profile, domain.Attachment{Kind: kind}) == nil {
					t.Fatal("native media incorrectly enabled")
				}
			}
		})
	}
}

func TestImageWithoutDeclaredModelCapabilitiesStillSaved(t *testing.T) {
	root := t.TempDir()
	s := Service{Repo: &memoryLedger{}, Downloaders: func(domain.App) Downloader {
		return &source{data: "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 40), mime: "image/png"}
	}}
	out, err := s.Prepare(context.Background(), domain.App{}, fixture(root, "image.png", "image"))
	if err != nil || out.Attachments[0].State != "ready" || out.Content[1].Type != "text" {
		t.Fatal("image was gated by native capability", err)
	}
}

func TestOverLimitDoesNotPublishHalfFile(t *testing.T) {
	root := t.TempDir()
	repo := &memoryLedger{}
	src := &source{data: strings.Repeat("x", 100)}
	s := Service{Repo: repo, Downloaders: func(domain.App) Downloader { return src }, MaxResourceBytes: 10}
	_, err := s.Prepare(context.Background(), domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}, fixture(root, "a.txt", "file"))
	if err == nil || err.Error() != "attachment_too_large" {
		t.Fatal("size not bounded", err)
	}
	files, _ := filepath.Glob(filepath.Join(root, "tmp_file/anybot-input/app/om_fixture/*"))
	if len(files) != 0 {
		t.Fatal("failed resource left bytes")
	}
}

func TestMissingWorkspaceIsNotRecreatedByDownload(t *testing.T) {
	root := t.TempDir()
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	s := Service{Repo: &memoryLedger{}, Downloaders: func(domain.App) Downloader { return &source{data: "fixture"} }}
	_, err := s.Prepare(context.Background(), domain.App{Profile: domain.Profile{InputPolicy: `{"version":1,"files":true}`}}, fixture(root, "file.txt", "file"))
	if err == nil || err.Error() != "workspace_unavailable" {
		t.Fatalf("missing workspace was accepted: %v", err)
	}
	if _, err = os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("download recreated workspace")
	}
}
