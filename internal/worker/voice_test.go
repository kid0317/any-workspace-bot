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

type voiceSynth struct {
	mu      sync.Mutex
	texts   []string
	err     error
	entered chan struct{}
}

func (s *voiceSynth) Synthesize(ctx context.Context, text string) (output.Audio, error) {
	s.mu.Lock()
	s.texts = append(s.texts, text)
	s.mu.Unlock()
	if s.entered != nil {
		close(s.entered)
		<-ctx.Done()
		return output.Audio{}, ctx.Err()
	}
	return output.Audio{Data: []byte("OggSfixture"), DurationMS: 1234, Provider: "fixture", Voice: "fixture"}, s.err
}

type voiceClient struct {
	fakeClient
	muVoice   sync.Mutex
	audios    []string
	audioErr  error
	uploading chan struct{}
}

func (c *voiceClient) SendAudio(ctx context.Context, chat string, a output.Audio) (string, string, error) {
	if c.uploading != nil {
		close(c.uploading)
		<-ctx.Done()
		return "", "", ctx.Err()
	}
	c.muVoice.Lock()
	defer c.muVoice.Unlock()
	c.audios = append(c.audios, chat)
	if c.audioErr != nil {
		return "", "uploaded-fixture", c.audioErr
	}
	return "om_audio", "uploaded-fixture", nil
}

func TestStopDuringAudioUploadIsCancelledWithoutFallbackOrReplay(t *testing.T) {
	s := &voiceSynth{}
	c := &voiceClient{uploading: make(chan struct{})}
	m, r, a := voiceSetup(t, "companion", "[[VOICE]]Apple.[[/VOICE]][[VOICE]]Banana.[[/VOICE]]", s, c)
	accept(t, m, a, input("upload", "test", "u", "g"))
	<-c.uploading
	accept(t, m, a, input("stop-upload", "/stop", "u", "g"))
	run := voiceFinished(t, m, r)
	if run.State != "succeeded" || run.DeliveryState != "cancelled" || len(c.audios) != 0 || len(s.texts) != 1 {
		t.Fatal(run, c.audios, s.texts)
	}
}
func voiceSetup(t *testing.T, mode, final string, synth *voiceSynth, client *voiceClient) (*Manager, *memoryRepo, domain.App) {
	t.Helper()
	repo := newMemoryRepo()
	m := New(repo, &fakeConversation{}, &fakeEngine{final: final}, func(domain.App) output.Client { return client }, Options{Speech: synth, VoiceTimeout: time.Second}, nil)
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	return m, repo, domain.App{ID: "voice-app", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: mode, GroupMessageTriggerMode: "all"}
}
func voiceFinished(t *testing.T, m *Manager, r *memoryRepo) domain.Run {
	t.Helper()
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		runs := r.doneRuns()
		if len(runs) == 1 && m.Snapshot().Running == 0 {
			return runs[0]
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("voice delivery unfinished")
	return domain.Run{}
}

func TestVoiceReplyWorksInWorkAndCompanionWithoutTranscriptDuplication(t *testing.T) {
	for _, mode := range []string{"work", "companion"} {
		t.Run(mode, func(t *testing.T) {
			s := &voiceSynth{}
			c := &voiceClient{}
			m, r, a := voiceSetup(t, mode, "说明[[VOICE]]Apple.[[/VOICE]]结束", s, c)
			accept(t, m, a, input("voice", "test", "u", "g"))
			run := voiceFinished(t, m, r)
			if run.State != "succeeded" || run.DeliveryState != "sent" || len(c.audios) != 1 || len(s.texts) != 1 || s.texts[0] != "Apple." {
				t.Fatal(run, c.audios, s.texts)
			}
			c.mu.Lock()
			texts := strings.Join(c.texts, " ")
			cards := strings.Join(c.cards, " ") + strings.Join(c.patches, " ")
			c.mu.Unlock()
			if !strings.Contains(texts, "说明") || !strings.Contains(texts, "结束") || strings.Contains(texts, "Apple.") || strings.Contains(cards, "Apple.") {
				t.Fatal("wrong visible output", texts, cards)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			voice := 0
			for _, slot := range r.slots {
				if slot.Kind == "voice" && slot.State == "sent" {
					voice++
				}
			}
			if voice != 1 {
				t.Fatal("typed audio ledger missing", r.slots)
			}
		})
	}
}
func TestSpeechFailureFallsBackButUnknownSendNeverReplays(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(map[bool]string{false: "tts_failure", true: "unknown_send"}[unknown], func(t *testing.T) {
			s := &voiceSynth{}
			c := &voiceClient{}
			if unknown {
				c.audioErr = output.ErrUnknown
			} else {
				s.err = errors.New("provider rejected")
			}
			m, r, a := voiceSetup(t, "work", "[[VOICE]]Apple.[[/VOICE]]", s, c)
			accept(t, m, a, input("voice", "test", "u", "g"))
			run := voiceFinished(t, m, r)
			c.mu.Lock()
			texts := strings.Join(c.texts, " ")
			c.mu.Unlock()
			if run.State != "succeeded" {
				t.Fatal("delivery changed native result", run)
			}
			if unknown {
				if run.DeliveryState != "unknown" || len(c.audios) != 1 || texts != "" {
					t.Fatal("unknown replayed", run, texts)
				}
			} else {
				if run.DeliveryState != "failed" || !strings.Contains(texts, "Apple.") || !strings.Contains(texts, "语音") {
					t.Fatal(run, texts)
				}
			}
		})
	}
}
func TestStopCancelsSynthesisAndDoesNotSendRemainingVoice(t *testing.T) {
	s := &voiceSynth{entered: make(chan struct{})}
	c := &voiceClient{}
	m, r, a := voiceSetup(t, "companion", "[[VOICE]]one[[/VOICE]][[VOICE]]two[[/VOICE]]", s, c)
	accept(t, m, a, input("voice", "test", "u", "g"))
	<-s.entered
	accept(t, m, a, input("stop", "/stop", "u", "g"))
	run := voiceFinished(t, m, r)
	if run.State != "succeeded" || run.DeliveryState != "cancelled" || len(c.audios) != 0 || len(s.texts) != 1 {
		t.Fatal(run, c.audios, s.texts)
	}
}

func TestEmptyVoiceDoesNotCallTTS(t *testing.T) {
	s := &voiceSynth{}
	c := &voiceClient{}
	m, r, a := voiceSetup(t, "work", "[[VOICE]]  [[/VOICE]]", s, c)
	accept(t, m, a, input("empty", "test", "u", "g"))
	run := voiceFinished(t, m, r)
	if run.DeliveryState != "sent" || len(s.texts) != 0 || len(c.audios) != 0 || !strings.Contains(strings.Join(c.texts, ""), "未返回正文") {
		t.Fatal(run, s.texts)
	}
}

func TestSilentPromptDoesNotSynthesizeTaggedFinal(t *testing.T) {
	s := &voiceSynth{}
	c := &voiceClient{}
	m, r, a := voiceSetup(t, "work", "[[VOICE]]silent[[/VOICE]]", s, c)
	invocation := domain.ScheduledInvocation{ID: "voice-silent", TaskID: "task", ClaimToken: "claim", Kind: "prompt", Payload: "test", Silent: true, AppID: a.ID, ChannelID: "voice-app:p2p:g", ChatID: "g", ChatType: "p2p", OwnerOpenID: "u", WorkspaceDir: a.WorkspaceDir, Profile: domain.Profile{ID: "mock-v1", Engine: "mock"}}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	run := voiceFinished(t, m, r)
	if run.DeliveryState != "skipped_silent" || len(s.texts) != 0 || len(c.audios) != 0 {
		t.Fatal(run, s.texts)
	}
}
