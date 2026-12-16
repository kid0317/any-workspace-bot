package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type memoryRepo struct {
	nativeBindings     map[string]string
	activeSessions     map[string]*domain.Session
	controls           map[string]string
	mu                 sync.Mutex
	inputs             map[string]domain.Input
	states             map[string]string
	runs               map[string]domain.Run
	slots              map[string]domain.Delivery
	queueError         error
	finishScriptError  error
	putDeliveryError   error
	claimDeliveryError error
	cancelledSchedules []string
	scriptResults      map[string]domain.ScriptResult
	queuedSchedules    []string
}

func newMemoryRepo() *memoryRepo {
	return &memoryRepo{inputs: map[string]domain.Input{}, states: map[string]string{}, runs: map[string]domain.Run{}, slots: map[string]domain.Delivery{}, scriptResults: map[string]domain.ScriptResult{}}
}
func (r *memoryRepo) FreezeGroupHistory(_ context.Context, in domain.Input) (*domain.GroupHistory, error) {
	return &domain.GroupHistory{Through: in.Seq}, nil
}
func (r *memoryRepo) ActiveSession(_ context.Context, channel string) (*domain.Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeSessions[channel], nil
}
func (r *memoryRepo) Ingest(_ context.Context, in domain.Input) (domain.Input, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := in.AppID + ":" + in.MessageID
	if old, ok := r.inputs[k]; ok {
		return old, true, nil
	}
	in.ID = in.MessageID
	in.ChannelID = in.AppID + ":" + in.ChatType + ":" + in.ChatID
	r.inputs[k] = in
	r.states[in.ID] = "received"
	if in.Passive {
		r.states[in.ID] = "not_triggered"
	}
	return in, false, nil
}
func (r *memoryRepo) SetInputState(_ context.Context, ids []string, state, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if state == "queued" && r.queueError != nil {
		return r.queueError
	}
	for _, id := range ids {
		r.states[id] = state
	}
	return nil
}
func (r *memoryRepo) FinishCommand(_ context.Context, id string, v domain.CommandResult) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v.EffectState != "" {
		r.states[id] = v.EffectState
	}
	return nil
}
func (r *memoryRepo) CreateRun(_ context.Context, v domain.Run) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs[v.ID] = v
	return nil
}
func (r *memoryRepo) QueueScheduledClaim(_ context.Context, scheduledRunID, claimToken string) error {
	if scheduledRunID == "" || claimToken == "" {
		return errors.New("invalid scheduled claim")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queuedSchedules = append(r.queuedSchedules, scheduledRunID)
	return nil
}
func (r *memoryRepo) CreateScheduledRun(_ context.Context, v domain.Run, scheduledRunID, claimToken string) error {
	if scheduledRunID == "" || claimToken == "" || len(v.MessageIDs) != 0 {
		return errors.New("invalid scheduled run")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs[v.ID] = v
	return nil
}
func (r *memoryRepo) FinishScheduledClaim(_ context.Context, scheduledRunID, claimToken, state, reason string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancelledSchedules = append(r.cancelledSchedules, scheduledRunID+":"+state+":"+reason)
	return nil
}
func (r *memoryRepo) StartRun(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := r.runs[id]
	v.State = "running"
	v.StartedAt = time.Now()
	r.runs[id] = v
	for _, mid := range v.MessageIDs {
		r.states[mid] = "running"
	}
	return nil
}
func (r *memoryRepo) FinishRun(_ context.Context, id, state, final, code string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := r.runs[id]
	v.State = state
	v.FinalText = final
	v.ErrorCode = code
	v.CompletedAt = time.Now()
	r.runs[id] = v
	for _, mid := range v.MessageIDs {
		r.states[mid] = state
	}
	return nil
}

func (r *memoryRepo) FinishScriptRun(ctx context.Context, id, state, final, code string, result domain.ScriptResult) error {
	if r.finishScriptError != nil {
		return r.finishScriptError
	}
	if err := r.FinishRun(ctx, id, state, final, code); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scriptResults[id] = result
	return nil
}
func (r *memoryRepo) SetRunDelivery(_ context.Context, id, state string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := r.runs[id]
	v.DeliveryState = state
	r.runs[id] = v
	return nil
}
func slotKey(id, kind string, n int) string { return fmt.Sprintf("%s/%s/%d", id, kind, n) }
func (r *memoryRepo) PutDelivery(_ context.Context, v domain.Delivery) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.putDeliveryError != nil {
		return r.putDeliveryError
	}
	r.slots[slotKey(v.RunID, v.Kind, v.Segment)] = v
	return nil
}
func (r *memoryRepo) ClaimDelivery(_ context.Context, id, kind string, n int) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.claimDeliveryError != nil {
		return false, r.claimDeliveryError
	}
	k := slotKey(id, kind, n)
	v := r.slots[k]
	if v.State != "pending" {
		return false, nil
	}
	v.State = "in_flight"
	r.slots[k] = v
	return true, nil
}
func (r *memoryRepo) RecentRun(_ context.Context, channel string) (*domain.Run, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var last *domain.Run
	for _, v := range r.runs {
		if v.ChannelID == channel && (last == nil || v.StartedAt.After(last.StartedAt)) {
			v := v
			last = &v
		}
	}
	return last, nil
}
func (r *memoryRepo) RecoverInterrupted(context.Context) error { return nil }
func (r *memoryRepo) state(id string) string                   { r.mu.Lock(); defer r.mu.Unlock(); return r.states[id] }
func (r *memoryRepo) doneRuns() []domain.Run {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []domain.Run
	for _, v := range r.runs {
		if v.DeliveryState != "" {
			out = append(out, v)
		}
	}
	return out
}

type fakeConversation struct {
	mu          sync.Mutex
	resets      int
	resetError  error
	finishError error
	detached    []domain.App
	finished    []string
}

func (c *fakeConversation) NewDetached(_ context.Context, a domain.App, ch string) (domain.Session, error) {
	c.mu.Lock()
	c.detached = append(c.detached, a)
	c.mu.Unlock()
	return domain.Session{ID: "detached:" + ch, AppID: a.ID, ChannelID: ch, WorkspaceDir: a.WorkspaceDir, NativeID: "mock:detached:" + ch, Engine: a.Profile.Engine, State: "active", Profile: a.Profile}, nil
}
func (c *fakeConversation) FinishDetached(_ context.Context, s domain.Session) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finished = append(c.finished, s.ID)
	return c.finishError
}

func (c *fakeConversation) Ensure(_ context.Context, a domain.App, ch string) (domain.Session, *domain.Turn, error) {
	profile := a.Profile
	if profile.Engine == "" {
		profile = domain.Profile{ID: "mock-v1", Engine: "mock"}
	}
	return domain.Session{ID: "session:" + ch, AppID: a.ID, ChannelID: ch, WorkspaceDir: a.WorkspaceDir, NativeID: "mock:session:" + ch, Engine: profile.Engine, State: "active", Profile: profile}, nil, nil
}
func (c *fakeConversation) Reset(context.Context, string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.resetError != nil {
		return c.resetError
	}
	c.resets++
	return nil
}

type fakeClient struct {
	mu          sync.Mutex
	texts       []string
	cards       []string
	patches     []string
	blockText   chan struct{}
	textEntered chan struct{}
	failText    error
}

func (c *fakeClient) SendText(ctx context.Context, chat, text string) (string, error) {
	c.mu.Lock()
	c.texts = append(c.texts, chat+":"+text)
	n := len(c.texts)
	block := c.blockText
	entered := c.textEntered
	fail := c.failText
	c.mu.Unlock()
	if strings.HasPrefix(text, "segment-one") && block != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-block:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if strings.HasPrefix(text, "segment-") && fail != nil {
		return "", fail
	}
	return fmt.Sprintf("text-%d", n), nil
}
func (c *fakeClient) CreateCard(_ context.Context, chat, card string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cards = append(c.cards, card)
	return "card", nil
}
func (c *fakeClient) PatchCard(_ context.Context, id, card string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.patches = append(c.patches, card)
	return nil
}
func (c *fakeClient) contains(s string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Contains(strings.Join(c.texts, "\n"), s)
}

type fakeEngine struct {
	enginegateway.Engine
	mu            sync.Mutex
	batches       [][]domain.Input
	tools         []enginegateway.ToolBroker
	gate          chan struct{}
	started       chan struct{}
	final         string
	terminalState string
	doneFirst     bool
	ignoreCancel  bool
	sessions      []domain.Session
}
type fakeHandle struct {
	ref    enginegateway.RunRef
	events chan enginegateway.Event
	done   chan struct{}
	cancel context.CancelFunc
	term   enginegateway.Terminal
}

func (h *fakeHandle) Ref() enginegateway.RunRef          { return h.ref }
func (h *fakeHandle) Events() <-chan enginegateway.Event { return h.events }
func (h *fakeHandle) WaitTerminal(ctx context.Context) (enginegateway.Terminal, error) {
	select {
	case <-h.done:
		return h.term, nil
	case <-ctx.Done():
		return enginegateway.Terminal{}, ctx.Err()
	}
}
func (e *fakeEngine) Run(ctx context.Context, s domain.Session, in enginegateway.RunInput) (enginegateway.RunHandle, error) {
	e.mu.Lock()
	e.sessions = append(e.sessions, s)
	e.batches = append(e.batches, in.Messages)
	e.tools = append(e.tools, in.Tools)
	gate := e.gate
	isFirst := len(e.batches) == 1
	final := e.final
	doneFirst := e.doneFirst
	ignoreCancel := e.ignoreCancel
	e.mu.Unlock()
	rctx, cancel := context.WithCancel(ctx)
	h := &fakeHandle{ref: enginegateway.RunRef{RunID: in.RunID, SessionID: s.ID, AppID: s.AppID, ChannelID: s.ChannelID, Engine: "mock"}, events: make(chan enginegateway.Event, 4), done: make(chan struct{}), cancel: cancel}
	go func() {
		defer close(h.events)
		h.events <- enginegateway.Event{Ref: h.ref, Seq: 1, Type: "run_started"}
		if isFirst && e.started != nil {
			close(e.started)
		}
		state := e.terminalState
		if state == "" {
			state = "succeeded"
		}
		if gate != nil && isFirst {
			if ignoreCancel {
				<-gate
			} else {
				select {
				case <-gate:
				case <-rctx.Done():
					state = "cancelled"
				}
			}
		} else {
			select {
			case <-time.After(5 * time.Millisecond):
			case <-rctx.Done():
				state = "cancelled"
			}
		}
		if final == "" {
			var texts []string
			for _, m := range in.Messages {
				texts = append(texts, m.Text)
			}
			final = strings.Join(texts, "|")
		}
		h.term = enginegateway.Terminal{State: state}
		if doneFirst {
			close(h.done)
			time.Sleep(5 * time.Millisecond)
		}
		if state == "succeeded" {
			h.events <- enginegateway.Event{Ref: h.ref, Seq: 2, Type: "final", Text: final}
		}
		term := h.term
		h.events <- enginegateway.Event{Ref: h.ref, Seq: 3, Type: "terminal", Terminal: &term}
		if !doneFirst {
			close(h.done)
		}
	}()
	return h, nil
}

type fakeScriptRunner struct {
	mu           sync.Mutex
	runs         []domain.ScheduledInvocation
	started      chan struct{}
	output       string
	gate         chan struct{}
	ignoreCancel bool
}

func (r *fakeScriptRunner) Run(ctx context.Context, invocation domain.ScheduledInvocation) (domain.ScriptResult, error) {
	r.mu.Lock()
	r.runs = append(r.runs, invocation)
	started := r.started
	output := r.output
	gate := r.gate
	ignoreCancel := r.ignoreCancel
	r.mu.Unlock()
	if started != nil {
		close(started)
	}
	if ignoreCancel {
		<-gate
		return domain.ScriptResult{Output: output, OutputBytes: int64(len(output))}, nil
	}
	select {
	case <-time.After(5 * time.Millisecond):
		return domain.ScriptResult{Output: output, OutputBytes: int64(len(output))}, nil
	case <-ctx.Done():
		return domain.ScriptResult{}, ctx.Err()
	}
}
func (e *fakeEngine) Interrupt(_ context.Context, h enginegateway.RunHandle) error {
	h.(*fakeHandle).cancel()
	return nil
}
func (e *fakeEngine) count() int { e.mu.Lock(); defer e.mu.Unlock(); return len(e.batches) }

func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		if f() {
			return
		}
		select {
		case <-deadline:
			t.Fatal("condition not reached")
		case <-time.After(2 * time.Millisecond):
		}
	}
}
func setup(t *testing.T, e *fakeEngine, client *fakeClient, opts Options) (*Manager, *memoryRepo, domain.App, *fakeConversation) {
	t.Helper()
	r := newMemoryRepo()
	c := &fakeConversation{}
	a := domain.App{ID: "app", Enabled: true, WorkspaceDir: t.TempDir(), WorkspaceMode: "companion", GroupMessageTriggerMode: "all"}
	m := New(r, c, e, func(domain.App) output.Client { return client }, opts, nil)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := m.Stop(ctx); err != nil {
			t.Errorf("stop: %v", err)
		}
	})
	return m, r, a, c
}
func input(id, text, sender, chat string) domain.Input {
	return domain.Input{MessageID: id, EventID: "event:" + id, ChatType: "p2p", ChatID: chat, SenderID: sender, Text: text, Kind: "text"}
}
func accept(t *testing.T, m *Manager, a domain.App, in domain.Input) {
	t.Helper()
	if err := m.Accept(context.Background(), a, in); err != nil {
		t.Fatal(err)
	}
}

func TestFIFOAndAdjacentSameSenderBatch(t *testing.T) {
	e := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{})}
	m, r, a, _ := setup(t, e, &fakeClient{}, Options{})
	accept(t, m, a, input("one", "first", "A", "chat"))
	<-e.started
	accept(t, m, a, input("two", "second", "A", "chat"))
	accept(t, m, a, input("three", "third", "A", "chat"))
	accept(t, m, a, input("four", "fourth", "B", "chat"))
	close(e.gate)
	waitFor(t, func() bool { return len(r.doneRuns()) == 3 })
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.batches) != 3 || len(e.batches[1]) != 2 || e.batches[1][0].MessageID != "two" || e.batches[2][0].MessageID != "four" {
		t.Fatalf("batches: %#v", e.batches)
	}
}

func TestScheduledPromptUsesSnapshotDetachedSessionAndStaticDelivery(t *testing.T) {
	e := &fakeEngine{final: "scheduled result"}
	client := &fakeClient{}
	m, r, a, conversations := setup(t, e, client, Options{})
	a.Profile = domain.Profile{ID: "current", Engine: "codex", Provider: "glm", ToolCatalog: toolcatalog.FullVersion}
	snapshot := domain.Profile{ID: "snapshot", Engine: "claude", Provider: "deepseek", ToolCatalog: toolcatalog.FullVersion}
	invocation := domain.ScheduledInvocation{ID: "scheduled-1", TaskID: "task-1", ClaimToken: "claim-1", Kind: "prompt", Payload: "independent prompt", AppID: a.ID, ChannelID: "app:p2p:chat", ChatID: "chat", ChatType: "p2p", OwnerOpenID: "owner", WorkspaceDir: a.WorkspaceDir, Profile: snapshot}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(r.doneRuns()) == 1 })
	e.mu.Lock()
	if len(e.sessions) != 1 || e.sessions[0].Profile != snapshot || len(e.batches) != 1 || len(e.batches[0]) != 1 || e.batches[0][0].ID != invocation.ID || e.batches[0][0].Text != invocation.Payload {
		e.mu.Unlock()
		t.Fatalf("snapshot was not executed: sessions=%#v batches=%#v", e.sessions, e.batches)
	}
	e.mu.Unlock()
	conversations.mu.Lock()
	if len(conversations.detached) != 1 || conversations.detached[0].Profile != snapshot || len(conversations.finished) != 1 || conversations.resets != 0 {
		conversations.mu.Unlock()
		t.Fatalf("detached lifecycle=%#v finished=%#v", conversations.detached, conversations.finished)
	}
	conversations.mu.Unlock()
	if !client.contains("scheduled result") || len(r.doneRuns()[0].MessageIDs) != 0 {
		t.Fatal("scheduled prompt was not statically delivered without fake messages")
	}
	r.mu.Lock()
	queued := append([]string(nil), r.queuedSchedules...)
	r.mu.Unlock()
	if len(queued) != 1 || queued[0] != invocation.ID {
		t.Fatalf("scheduled claim was published before queued persistence: %v", queued)
	}
}

func TestScheduledPromptArchiveFailurePersistsNeedsReview(t *testing.T) {
	e := &fakeEngine{final: "scheduled result"}
	m, r, a, conversations := setup(t, e, &fakeClient{}, Options{})
	conversations.finishError = errors.New("archive unavailable")
	snapshot := domain.Profile{ID: "snapshot", Engine: "claude", Provider: "deepseek"}
	invocation := domain.ScheduledInvocation{ID: "scheduled-close", TaskID: "task-close", ClaimToken: "claim-close", Kind: "prompt", Payload: "independent prompt", Silent: true, AppID: a.ID, ChannelID: "app:p2p:chat", ChatID: "chat", ChatType: "p2p", OwnerOpenID: "owner", WorkspaceDir: a.WorkspaceDir, Profile: snapshot}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(r.doneRuns()) == 1 })
	run := r.doneRuns()[0]
	if run.State != "needs_review" || run.ErrorCode != "detached_session_close_unconfirmed" {
		t.Fatalf("run=%+v", run)
	}
}

func TestScheduledPromptFailureUsesScheduleDeliveryKind(t *testing.T) {
	e := &fakeEngine{terminalState: "failed"}
	m, r, a, _ := setup(t, e, &fakeClient{}, Options{})
	invocation := domain.ScheduledInvocation{ID: "scheduled-failure", TaskID: "task-failure", ClaimToken: "claim-failure", Kind: "prompt", Payload: "independent prompt", AppID: a.ID, ChannelID: "app:p2p:chat", ChatID: "chat", ChatType: "p2p", OwnerOpenID: "owner", WorkspaceDir: a.WorkspaceDir, Profile: domain.Profile{ID: "snapshot", Engine: "claude"}}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(r.doneRuns()) == 1 })
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, slot := range r.slots {
		if slot.Kind == "schedule" && slot.State == "sent" {
			return
		}
	}
	t.Fatalf("scheduled failure slots=%#v", r.slots)
}

func TestScheduledScriptSkipsEngineAndSilentSuppressesDelivery(t *testing.T) {
	e := &fakeEngine{}
	client := &fakeClient{}
	runner := &fakeScriptRunner{output: "script result"}
	m, r, a, _ := setup(t, e, client, Options{Scripts: runner})
	invocation := domain.ScheduledInvocation{ID: "scheduled-script", TaskID: "task-script", ClaimToken: "claim-script", Kind: "script", Payload: "pwd", Silent: true, AppID: a.ID, ChannelID: "app:p2p:chat", ChatID: "chat", ChatType: "p2p", OwnerOpenID: "owner", WorkspaceDir: a.WorkspaceDir, OSIdentity: "bot"}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(r.doneRuns()) == 1 })
	if e.count() != 0 || client.contains("script result") || r.doneRuns()[0].DeliveryState != "skipped_silent" {
		t.Fatalf("script execution/delivery wrong: engine=%d run=%#v", e.count(), r.doneRuns()[0])
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, result := range r.scriptResults {
		if r.runs[id].State == "succeeded" && result.OutputBytes == int64(len("script result")) {
			return
		}
	}
	t.Fatal("script metadata was not persisted")
}

type scriptStopLog struct {
	slog.Handler
	timedOut chan struct{}
}

func (h *scriptStopLog) Handle(_ context.Context, r slog.Record) error {
	if r.Message == "script_stop_unconfirmed" {
		select {
		case h.timedOut <- struct{}{}:
		default:
		}
	}
	return nil
}

func TestScheduledScriptUnconfirmedStopWaitsForExitThenReleasesChannel(t *testing.T) {
	e := &fakeEngine{}
	client := &fakeClient{}
	runner := &fakeScriptRunner{started: make(chan struct{}), gate: make(chan struct{}), ignoreCancel: true}
	m, r, a, _ := setup(t, e, client, Options{Scripts: runner, StopTimeout: 10 * time.Millisecond})
	observed := make(chan struct{}, 1)
	m.logger = slog.New(&scriptStopLog{Handler: slog.NewTextHandler(io.Discard, nil), timedOut: observed})
	a.Profile = domain.Profile{ID: "real", Engine: "codex"}
	invocation := domain.ScheduledInvocation{ID: "scheduled-script-stop", TaskID: "task-script-stop", ClaimToken: "claim-script-stop", Kind: "script", Payload: "sleep", Silent: true, AppID: a.ID, ChannelID: "app:p2p:chat", ChatID: "chat", ChatType: "p2p", OwnerOpenID: "owner", WorkspaceDir: a.WorkspaceDir, OSIdentity: "bot", Profile: a.Profile}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	<-runner.started
	accept(t, m, a, input("cancel-script", "/cancel", "owner", "chat"))
	select {
	case <-observed:
	case <-time.After(time.Second):
		close(runner.gate)
		t.Fatal("script stop deadline was not observed")
	}
	if m.Snapshot().Running != 1 {
		close(runner.gate)
		t.Fatal("script owner released before its actual exit")
	}
	close(runner.gate)
	waitFor(t, func() bool { return len(r.doneRuns()) == 1 && m.Snapshot().Stopping == 0 })
	if r.doneRuns()[0].State != "needs_review" {
		t.Fatal("unknown script result was erased")
	}
}

func TestScheduledScriptTerminalPersistenceFailureDoesNotLockChannel(t *testing.T) {
	e := &fakeEngine{}
	m, r, a, _ := setup(t, e, &fakeClient{}, Options{Scripts: &fakeScriptRunner{output: "done"}})
	a.Profile = domain.Profile{ID: "real", Engine: "codex"}
	r.finishScriptError = errors.New("database unavailable")
	invocation := domain.ScheduledInvocation{ID: "scheduled-script-persist", TaskID: "task-script-persist", ClaimToken: "claim-script-persist", Kind: "script", Payload: "pwd", Silent: true, AppID: a.ID, ChannelID: "app:p2p:chat", ChatID: "chat", ChatType: "p2p", OwnerOpenID: "owner", WorkspaceDir: a.WorkspaceDir, OSIdentity: "bot", Profile: a.Profile}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		r.mu.Lock()
		created := len(r.runs) == 1
		r.mu.Unlock()
		return created && m.Snapshot().Running == 0
	})
	if m.Snapshot().Stopping != 0 {
		t.Fatal("terminal persistence failure locked channel")
	}
	accept(t, m, a, input("after-script-error", "next message", "owner", "chat"))
	waitFor(t, func() bool { return len(r.doneRuns()) == 1 })
}

func TestScheduledScriptDeliveryPersistenceFailureIsVisible(t *testing.T) {
	e := &fakeEngine{}
	m, r, a, _ := setup(t, e, &fakeClient{}, Options{Scripts: &fakeScriptRunner{output: "done"}})
	r.putDeliveryError = errors.New("delivery unavailable")
	invocation := domain.ScheduledInvocation{ID: "scheduled-script-delivery", TaskID: "task-script-delivery", ClaimToken: "claim-script-delivery", Kind: "script", Payload: "pwd", AppID: a.ID, ChannelID: "app:p2p:chat", ChatID: "chat", ChatType: "p2p", OwnerOpenID: "owner", WorkspaceDir: a.WorkspaceDir, OSIdentity: "bot"}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		runs := r.doneRuns()
		return len(runs) == 1 && runs[0].DeliveryState == "failed"
	})
}

func TestScheduledScriptRunDeadlineIsNotReportedAsUserCancel(t *testing.T) {
	e := &fakeEngine{}
	m, r, a, _ := setup(t, e, &fakeClient{}, Options{Scripts: &fakeScriptRunner{}, RunTimeout: time.Millisecond})
	invocation := domain.ScheduledInvocation{ID: "scheduled-script-timeout", TaskID: "task-script-timeout", ClaimToken: "claim-script-timeout", Kind: "script", Payload: "sleep", Silent: true, AppID: a.ID, ChannelID: "app:p2p:chat", ChatID: "chat", ChatType: "p2p", OwnerOpenID: "owner", WorkspaceDir: a.WorkspaceDir, OSIdentity: "bot"}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(r.doneRuns()) == 1 })
	run := r.doneRuns()[0]
	if run.State != "failed" || run.ErrorCode != "script_timeout" {
		t.Fatalf("run=%+v", run)
	}
}

func TestScheduledPromptKeepsChannelFIFOAndIsNotBatched(t *testing.T) {
	e := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{}), final: "done"}
	m, r, a, _ := setup(t, e, &fakeClient{}, Options{})
	accept(t, m, a, input("before", "interactive before", "owner", "chat"))
	<-e.started
	snapshot := domain.Profile{ID: "snapshot", Engine: "claude", Provider: "deepseek"}
	invocation := domain.ScheduledInvocation{ID: "scheduled-middle", TaskID: "task-middle", ClaimToken: "claim-middle", Kind: "prompt", Payload: "scheduled middle", Silent: true, AppID: a.ID, ChannelID: "app:p2p:chat", ChatID: "chat", ChatType: "p2p", OwnerOpenID: "owner", WorkspaceDir: a.WorkspaceDir, Profile: snapshot}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	accept(t, m, a, input("after", "interactive after", "owner", "chat"))
	close(e.gate)
	waitFor(t, func() bool { return len(r.doneRuns()) == 3 })
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.batches) != 3 || len(e.batches[1]) != 1 || e.batches[1][0].Scheduled == nil || e.batches[1][0].Text != "scheduled middle" || e.batches[2][0].MessageID != "after" {
		t.Fatalf("FIFO batches=%#v", e.batches)
	}
}

func TestScheduledFirstDoesNotReplaceCurrentInteractiveRoute(t *testing.T) {
	e := &fakeEngine{final: "done"}
	m, r, a, _ := setup(t, e, &fakeClient{}, Options{})
	currentWorkspace := a.WorkspaceDir
	a.Profile = domain.Profile{ID: "current", Engine: "codex", Provider: "glm"}
	snapshotWorkspace := t.TempDir()
	snapshot := domain.Profile{ID: "snapshot", Engine: "claude", Provider: "deepseek"}
	invocation := domain.ScheduledInvocation{ID: "scheduled-first", TaskID: "task-first", ClaimToken: "claim-first", Kind: "prompt", Payload: "scheduled first", Silent: true, AppID: a.ID, ChannelID: "app:p2p:chat", ChatID: "chat", ChatType: "p2p", OwnerOpenID: "owner", WorkspaceDir: snapshotWorkspace, Profile: snapshot}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(r.doneRuns()) == 1 })
	accept(t, m, a, input("interactive-after-schedule", "interactive current", "owner", "chat"))
	waitFor(t, func() bool { return len(r.doneRuns()) == 2 })
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.sessions) != 2 || e.sessions[0].Profile != snapshot || e.sessions[0].WorkspaceDir != snapshotWorkspace || e.sessions[1].Profile != a.Profile || e.sessions[1].WorkspaceDir != currentWorkspace {
		t.Fatalf("scheduled route polluted interactive route: %#v", e.sessions)
	}
}

func TestChannelControlCancelsQueuedScheduleClaim(t *testing.T) {
	e := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{})}
	client := &fakeClient{}
	m, r, a, _ := setup(t, e, client, Options{})
	accept(t, m, a, input("before", "interactive before", "owner", "chat"))
	<-e.started
	invocation := domain.ScheduledInvocation{ID: "scheduled-waiting", TaskID: "task-waiting", ClaimToken: "claim-waiting", Kind: "prompt", Payload: "scheduled waiting", Silent: true, AppID: a.ID, ChannelID: "app:p2p:chat", ChatID: "chat", ChatType: "p2p", OwnerOpenID: "owner", WorkspaceDir: a.WorkspaceDir, Profile: domain.Profile{ID: "snapshot", Engine: "claude"}}
	if err := m.AcceptScheduled(context.Background(), a, invocation); err != nil {
		t.Fatal(err)
	}
	accept(t, m, a, input("cancel-schedule", "/cancel", "owner", "chat"))
	waitFor(t, func() bool { return client.contains("已停止") })
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.cancelledSchedules) != 1 || !strings.Contains(r.cancelledSchedules[0], "scheduled-waiting:cancelled:cancelled_by_channel_control") {
		t.Fatalf("cancelled schedules=%v", r.cancelledSchedules)
	}
}

func TestCancelClearsQueueAndNewResetsAfterStop(t *testing.T) {
	e := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{})}
	client := &fakeClient{}
	m, r, a, c := setup(t, e, client, Options{})
	accept(t, m, a, input("one", "first", "A", "chat"))
	<-e.started
	accept(t, m, a, input("two", "later", "A", "chat"))
	accept(t, m, a, input("cancel", "/stop", "A", "chat"))
	waitFor(t, func() bool { return client.contains("已停止") })
	if r.state("two") != "cancelled" || e.count() != 1 {
		t.Fatalf("queue not cancelled: %s, runs %d", r.state("two"), e.count())
	}
	accept(t, m, a, input("new", "/new", "A", "chat"))
	waitFor(t, func() bool { return client.contains("新会话") })
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.resets != 1 {
		t.Fatal("new did not reset")
	}
}

func TestCommandsDedupGoalDeferredAndStatusDoesNotQueue(t *testing.T) {
	e := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{})}
	client := &fakeClient{}
	m, _, a, _ := setup(t, e, client, Options{})
	accept(t, m, a, input("help", "/help", "A", "chat"))
	accept(t, m, a, input("help", "/help", "A", "chat"))
	accept(t, m, a, input("goal", "/goal 目标", "A", "chat"))
	if e.count() != 0 || !client.contains("不在本期功能范围") {
		t.Fatal("goal must not execute")
	}
	accept(t, m, a, input("one", "first", "A", "chat"))
	<-e.started
	accept(t, m, a, input("status", "/status", "A", "chat"))
	if !client.contains("Mock") || !client.contains("未知") {
		t.Fatal("status must describe actual mock and unknown usage")
	}
	close(e.gate)
	if m.Snapshot().Duplicate != 1 {
		t.Fatal("duplicate count")
	}
}

func TestCrossChannelParallelAndCapacityRejection(t *testing.T) {
	e := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{})}
	m, r, a, _ := setup(t, e, &fakeClient{}, Options{QueueLimit: 1})
	accept(t, m, a, input("one", "first", "A", "chat"))
	<-e.started
	accept(t, m, a, input("two", "queued", "A", "chat"))
	accept(t, m, a, input("three", "full", "A", "chat"))
	accept(t, m, a, input("other", "parallel", "A", "elsewhere"))
	waitFor(t, func() bool { return r.state("other") == "succeeded" })
	if r.state("three") != "rejected" {
		t.Fatalf("full state %s", r.state("three"))
	}
	close(e.gate)
}

func TestCompletionNotificationDoesNotDropFinal(t *testing.T) {
	e := &fakeEngine{doneFirst: true, final: "final-kept"}
	m, r, a, _ := setup(t, e, &fakeClient{}, Options{})
	accept(t, m, a, input("one", "input", "A", "chat"))
	waitFor(t, func() bool { return len(r.doneRuns()) == 1 })
	if got := r.doneRuns()[0].FinalText; got != "final-kept" {
		t.Fatalf("lost final %q", got)
	}
}

func TestCancelWhileSendingStopsRemainingSegmentsWithoutChangingRunSuccess(t *testing.T) {
	e := &fakeEngine{final: "[[SEND]]segment-one[[SEND]]segment-two"}
	client := &fakeClient{blockText: make(chan struct{}), textEntered: make(chan struct{}, 1)}
	m, r, a, _ := setup(t, e, client, Options{})
	accept(t, m, a, input("one", "input", "A", "chat"))
	<-client.textEntered
	accept(t, m, a, input("cancel", "/cancel", "A", "chat"))
	waitFor(t, func() bool { return client.contains("已停止") })
	if client.contains("segment-two") {
		t.Fatal("unsent segment was sent after cancel")
	}
	runs := r.doneRuns()
	if len(runs) != 1 || runs[0].State != "succeeded" {
		t.Fatalf("execution was rewritten: %#v", runs)
	}
}

func TestWorkCardUsesSameMessageAndUnknownDeliveryDoesNotRerun(t *testing.T) {
	e := &fakeEngine{final: "[[SEND]]segment-one[[SEND]]segment-two"}
	client := &fakeClient{failText: output.ErrUnknown}
	m, r, a, _ := setup(t, e, client, Options{})
	accept(t, m, a, input("one", "input", "A", "chat"))
	waitFor(t, func() bool { return len(r.doneRuns()) == 1 })
	if r.doneRuns()[0].DeliveryState != "unknown" || e.count() != 1 || client.contains("segment-two") {
		t.Fatal("unknown delivery retried or changed execution")
	}
	r.mu.Lock()
	for _, v := range r.runs {
		if v.ChannelID == "app:p2p:chat" {
			first := r.slots[slotKey(v.ID, "companion", 0)]
			second := r.slots[slotKey(v.ID, "companion", 1)]
			if first.State != "unknown" || second.State != "cancelled" {
				r.mu.Unlock()
				t.Fatalf("segment states: %#v %#v", first, second)
			}
		}
	}
	r.mu.Unlock()
	a.WorkspaceMode = "work"
	accept(t, m, a, input("work", "card-input", "A", "work-chat"))
	waitFor(t, func() bool { return len(r.doneRuns()) == 2 })
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.cards) != 1 || len(client.patches) == 0 || !strings.Contains(client.patches[len(client.patches)-1], "segment-two") {
		t.Fatal("work card not finalized")
	}
}

func TestStopDrainsCurrentAndCancelsWaiting(t *testing.T) {
	e := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{})}
	m, r, a, _ := setup(t, e, &fakeClient{}, Options{})
	accept(t, m, a, input("one", "first", "A", "chat"))
	<-e.started
	accept(t, m, a, input("two", "queued", "A", "chat"))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := m.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if r.state("two") != "cancelled" || m.Snapshot().Running != 0 {
		t.Fatal("shutdown did not drain")
	}
}

func TestUnconfirmedStopKeepsBarrierUntilActualExit(t *testing.T) {
	e := &fakeEngine{gate: make(chan struct{}), started: make(chan struct{}), ignoreCancel: true}
	client := &fakeClient{}
	m, r, a, _ := setup(t, e, client, Options{StopTimeout: 10 * time.Millisecond})
	accept(t, m, a, input("one", "first", "A", "chat"))
	<-e.started
	accept(t, m, a, input("cancel", "/cancel", "A", "chat"))
	waitFor(t, func() bool { return client.contains("停止处理中") })
	accept(t, m, a, input("later", "must reject", "A", "chat"))
	if r.state("later") != "rejected" || m.Snapshot().Running != 1 {
		t.Fatal("unconfirmed stop released owner")
	}
	close(e.gate)
	waitFor(t, func() bool { return client.contains("已停止") })
}

func TestNewFailurePreservesBindingAndReportsFailure(t *testing.T) {
	e := &fakeEngine{}
	client := &fakeClient{}
	m, _, a, c := setup(t, e, client, Options{})
	c.resetError = errors.New("reset failed")
	accept(t, m, a, input("new", "/new", "A", "chat"))
	waitFor(t, func() bool { return client.contains("失败") })
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.resets != 0 {
		t.Fatal("reset failure counted successful")
	}
}

func TestQueuedPersistenceFailureIsVisibleAndNeverPublished(t *testing.T) {
	for _, text := range []string{"ordinary input", "/cancel"} {
		t.Run(text, func(t *testing.T) {
			e := &fakeEngine{}
			client := &fakeClient{}
			m, r, a, _ := setup(t, e, client, Options{})
			r.queueError = errors.New("queue state unavailable")
			in := input("not-queued", text, "A", "chat")
			if err := m.Accept(context.Background(), a, in); err == nil {
				t.Fatal("persistence error lost")
			}
			if !client.contains("未排队") || !client.contains("新消息重发") {
				t.Fatal("admission failure was invisible to user")
			}
			if e.count() != 0 || m.Snapshot().Accepted != 0 || m.Snapshot().Queued != 0 || r.state(in.MessageID) != "failed" {
				t.Fatal("failed admission was published")
			}
			// SDK delivery retry is deduplicated; only a new user message is a retry.
			if err := m.Accept(context.Background(), a, in); err != nil {
				t.Fatal(err)
			}
			client.mu.Lock()
			n := len(client.texts)
			client.mu.Unlock()
			if n != 1 || m.Snapshot().Duplicate != 1 {
				t.Fatal("duplicate failure replayed")
			}
		})
	}
}
