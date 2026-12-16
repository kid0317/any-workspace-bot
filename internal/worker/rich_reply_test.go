package worker

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/output"
)

type richClient struct {
	voiceClient
	muRich                     sync.Mutex
	emitted                    []output.ReplyPart
	postErr, cardErr, patchErr error
	postEntered                chan struct{}
}

func (c *richClient) SendPost(ctx context.Context, chat, text string) (string, error) {
	c.muRich.Lock()
	c.emitted = append(c.emitted, output.ReplyPart{Kind: "post", Text: text})
	c.muRich.Unlock()
	if c.postEntered != nil {
		close(c.postEntered)
		<-ctx.Done()
		return "", ctx.Err()
	}
	if c.postErr != nil {
		return "", c.postErr
	}
	return "post-id", nil
}
func (c *richClient) SendText(ctx context.Context, chat, text string) (string, error) {
	c.muRich.Lock()
	c.emitted = append(c.emitted, output.ReplyPart{Kind: "text", Text: text})
	c.muRich.Unlock()
	return c.fakeClient.SendText(ctx, chat, text)
}
func (c *richClient) SendAudio(ctx context.Context, chat string, a output.Audio) (string, string, error) {
	c.muRich.Lock()
	c.emitted = append(c.emitted, output.ReplyPart{Kind: "voice"})
	c.muRich.Unlock()
	return c.voiceClient.SendAudio(ctx, chat, a)
}
func (c *richClient) CreateCard(ctx context.Context, chat, body string) (string, error) {
	id, err := c.fakeClient.CreateCard(ctx, chat, body)
	if c.cardErr != nil {
		return "", c.cardErr
	}
	return id, err
}
func (c *richClient) PatchCard(ctx context.Context, id, body string) error {
	err := c.fakeClient.PatchCard(ctx, id, body)
	if c.patchErr != nil {
		return c.patchErr
	}
	return err
}
func richSetup(t *testing.T, mode, final string, c *richClient) (*Manager, *memoryRepo, domain.App) {
	t.Helper()
	repo := newMemoryRepo()
	m := New(repo, &fakeConversation{}, &fakeEngine{final: final}, func(domain.App) output.Client { return c }, Options{Speech: &voiceSynth{}, VoiceTimeout: time.Second}, nil)
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	return m, repo, domain.App{ID: "rich-app", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: mode, GroupMessageTriggerMode: "all"}
}

func TestRichReplyIsIndependentAndFinalRemainsOriginal(t *testing.T) {
	for _, mode := range []string{"work", "companion"} {
		t.Run(mode, func(t *testing.T) {
			final := "# UNIQUE_REPORT\n\n- **bold**\n\n```go\nprintln(\"🙂\")\n```"
			c := &richClient{}
			m, r, a := richSetup(t, mode, final, c)
			accept(t, m, a, input("rich", "test", "u", "g"))
			run := voiceFinished(t, m, r)
			if run.State != "succeeded" || run.DeliveryState != "sent" || run.FinalText != final || len(c.emitted) != 1 || c.emitted[0].Kind != "post" || c.emitted[0].Text != final {
				t.Fatal(run, c.emitted)
			}
			if strings.Contains(strings.Join(c.cards, " ")+strings.Join(c.patches, " "), "UNIQUE_REPORT") {
				t.Fatal("work card duplicated final")
			}
		})
	}
}
func TestKnownCardCreateAndPatchFailureDeliverTextButUnknownDoesNotReplay(t *testing.T) {
	for _, which := range []string{"create", "patch", "unknown"} {
		t.Run(which, func(t *testing.T) {
			c := &richClient{}
			switch which {
			case "create":
				c.cardErr = errors.New("feishu_create_rejected:230099")
			case "patch":
				c.patchErr = errors.New("feishu_patch_rejected:230099")
			case "unknown":
				c.cardErr = output.ErrUnknown
			}
			m, r, a := richSetup(t, "work", "COMPLETE_FINAL", c)
			accept(t, m, a, input("card", "test", "u", "g"))
			run := voiceFinished(t, m, r)
			if run.State != "succeeded" {
				t.Fatal(run)
			}
			if which == "unknown" {
				if run.DeliveryState != "unknown" || len(c.emitted) != 0 {
					t.Fatal(run, c.emitted)
				}
				return
			}
			if run.DeliveryState != "sent" || len(c.emitted) != 1 || c.emitted[0].Kind != "text" || !strings.Contains(c.emitted[0].Text, "COMPLETE_FINAL") {
				t.Fatal(run, c.emitted)
			}
			if len(c.cards) != 1 {
				t.Fatal("card creation retried")
			}
		})
	}
}
func TestPostKnownRejectionFallsBackCurrentPartAndContinuesButUnknownStops(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(map[bool]string{false: "known", true: "unknown"}[unknown], func(t *testing.T) {
			c := &richClient{postErr: errors.New("feishu_create_rejected:230099")}
			if unknown {
				c.postErr = output.ErrUnknown
			}
			m, r, a := richSetup(t, "companion", "[[SEND]]# FIRST[[SEND]]SECOND", c)
			accept(t, m, a, input("post", "test", "u", "g"))
			run := voiceFinished(t, m, r)
			if unknown {
				if run.DeliveryState != "unknown" || len(c.emitted) != 1 {
					t.Fatal(run, c.emitted)
				}
				return
			}
			if run.DeliveryState != "sent" || len(c.emitted) != 3 || c.emitted[0].Kind != "post" || c.emitted[1].Kind != "text" || c.emitted[1].Text != "# FIRST" || c.emitted[2].Text != "SECOND" {
				t.Fatal(run, c.emitted)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			states := map[string]string{}
			for _, slot := range r.slots {
				states[slot.Kind] = slot.State
			}
			if states["post"] != "failed" || states["reply_fallback"] != "sent" {
				t.Fatal(states)
			}
		})
	}
}
func TestRichTextVoiceAndLongReplyAreOrderedCompleteAndBudgeted(t *testing.T) {
	c := &richClient{}
	m, r, a := richSetup(t, "work", "# Intro\n[[VOICE]]Apple.[[/VOICE]]# End", c)
	accept(t, m, a, input("mixed", "test", "u", "g"))
	run := voiceFinished(t, m, r)
	if run.DeliveryState != "sent" || len(c.emitted) != 3 || c.emitted[0].Kind != "post" || c.emitted[1].Kind != "voice" || c.emitted[2].Kind != "post" {
		t.Fatal(run, c.emitted)
	}
	final := strings.Repeat("中文🙂 actual long reply\n", 2500)
	c = &richClient{}
	m, r, a = richSetup(t, "work", final, c)
	accept(t, m, a, input("long", "test", "u", "g"))
	run = voiceFinished(t, m, r)
	joined := ""
	for _, p := range c.emitted {
		if output.WireSize(p.Kind, p.Text) > output.MessageBudget {
			t.Fatal("over budget")
		}
		joined += p.Text
	}
	if run.DeliveryState != "sent" || run.FinalText != final || joined != final || len(c.emitted) < 2 {
		t.Fatal(run.DeliveryState, len(c.emitted), "incomplete long reply")
	}
}
func TestStopDuringPostCancelsUnsentChunksWithoutFallback(t *testing.T) {
	c := &richClient{postEntered: make(chan struct{})}
	m, r, a := richSetup(t, "companion", "[[SEND]]# FIRST[[SEND]]SECOND", c)
	accept(t, m, a, input("stop-post", "test", "u", "g"))
	select {
	case <-c.postEntered:
	case <-time.After(time.Second):
		t.Fatal("post never started")
	}
	if m.Snapshot().Running != 1 {
		t.Fatal("owner released during delivery")
	}
	accept(t, m, a, input("stop", "/stop", "u", "g"))
	run := voiceFinished(t, m, r)
	if run.State != "succeeded" || run.DeliveryState != "unknown" || len(c.emitted) == 0 || c.emitted[0].Kind != "post" {
		t.Fatal(run, c.emitted)
	}
	for _, part := range c.emitted[1:] {
		if part.Kind == "post" || part.Text == "# FIRST" || part.Text == "SECOND" {
			t.Fatal("cancelled body was replayed", c.emitted)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, slot := range r.slots {
		if slot.Segment == 1 && slot.State != "cancelled" {
			t.Fatal(slot)
		}
	}
}

func TestWorkCombinedSendBudgetNeverClaimsSentWithoutBody(t *testing.T) {
	first, second := strings.Repeat("a", 3500), strings.Repeat("b", 3500)
	c := &richClient{}
	m, r, a := richSetup(t, "work", "[[SEND]]"+first+"[[SEND]]"+second, c)
	accept(t, m, a, input("combined-send", "test", "u", "g"))
	run := voiceFinished(t, m, r)
	if run.DeliveryState != "sent" || len(c.emitted) != 2 || c.emitted[0].Text != first || c.emitted[1].Text != second {
		t.Fatal("combined body lost", run.DeliveryState, len(c.emitted))
	}
}

func TestLongVoiceFormatErrorDeliversAllFallbackTextWithoutSynthesis(t *testing.T) {
	final := "[[VOICE]]" + strings.Repeat("unclosed 中文🙂 <tag> \n", 1600)
	c := &richClient{}
	m, r, a := richSetup(t, "work", final, c)
	accept(t, m, a, input("format-long", "test", "u", "g"))
	run := voiceFinished(t, m, r)
	got := ""
	for _, part := range c.emitted {
		if part.Kind != "text" || output.WireSize(part.Kind, part.Text) > output.MessageBudget {
			t.Fatal("invalid fallback transport", part.Kind, len(part.Text))
		}
		got += part.Text
	}
	if run.State != "succeeded" || run.DeliveryState != "failed" || len(c.emitted) < 2 || len(c.audios) != 0 || got != output.FormatFallback(final) {
		t.Fatal("format fallback stopped before all text", run.DeliveryState, len(c.emitted))
	}
}
