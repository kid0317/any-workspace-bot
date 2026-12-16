package application

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

type fakeStore struct {
	apps      []domain.App
	schemaErr error
	pingBad   atomic.Bool
	closed    atomic.Int32
}

func (f *fakeStore) VerifySchema(context.Context) error { return f.schemaErr }
func (f *fakeStore) Ping(context.Context) error {
	if f.pingBad.Load() {
		return errors.New("fixture-secret-must-not-escape")
	}
	return nil
}
func (f *fakeStore) ListApps(context.Context) ([]domain.App, error) { return f.apps, nil }
func (f *fakeStore) Close() error                                   { f.closed.Add(1); return nil }

type fakeReceiver struct {
	mu          sync.Mutex
	state       domain.ReceiverStatus
	fail        bool
	closeBlock  bool
	closeCalled atomic.Int32
}

func (f *fakeReceiver) Connect(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("fixture-secret-must-not-escape")
	}
	f.state.State = "connected"
	f.state.ConnectedAt = time.Now()
	return nil
}
func (f *fakeReceiver) Snapshot() domain.ReceiverStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}
func (f *fakeReceiver) Close(ctx context.Context) error {
	f.closeCalled.Add(1)
	if f.closeBlock {
		<-ctx.Done()
		return ctx.Err()
	}
	f.mu.Lock()
	f.state.State = "stopped"
	f.mu.Unlock()
	return nil
}
func fixtureApp(t *testing.T, name string) domain.App {
	t.Helper()
	return domain.App{ID: name, Name: name, FeishuAppID: "cli_fixture", FeishuAppSecret: "fixture-secret-must-not-escape", WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Model: "fixture", ReasoningEffort: "high", GroupMessageTriggerMode: "all", Enabled: true}
}
func mustService(t *testing.T, settings Settings, deps Dependencies) *Service {
	t.Helper()
	s, err := New(settings, deps)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDefaultModeDoesNotConstructReceiver(t *testing.T) {
	store := &fakeStore{apps: []domain.App{fixtureApp(t, "child")}}
	var calls atomic.Int32
	s := mustService(t, Settings{Version: "test-build"}, Dependencies{Store: store, NewReceiver: func(domain.App) (Receiver, error) { calls.Add(1); return nil, errors.New("must not run") }})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background())
	v := s.Snapshot(context.Background())
	if !v.Ready || v.Mode != "db-only" || v.Scope != "database_only" || v.FeishuReady || v.ExpectedApps != 1 || calls.Load() != 0 || v.EngineExecutionEnabled || !v.ObserveOnly {
		t.Fatalf("invalid scope: %+v calls=%d", v, calls.Load())
	}
	if v.PID != os.Getpid() || v.Version != "test-build" {
		t.Fatalf("missing instance identity: %+v", v)
	}
}

func TestObserveWithoutAppsIsAdministrationReady(t *testing.T) {
	s := mustService(t, Settings{Mode: "observe"}, Dependencies{Store: &fakeStore{}})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	v := s.Snapshot(context.Background())
	if !v.Ready || v.FeishuReady || v.BusinessProcessingEnabled || v.Scope != "admin_idle" {
		t.Fatal("invalid administration scope", v)
	}
}

func TestReadinessRevokesOnDisconnectAndDatabaseFailure(t *testing.T) {
	store := &fakeStore{apps: []domain.App{fixtureApp(t, "child")}}
	receiver := &fakeReceiver{}
	s := mustService(t, Settings{Mode: "observe"}, Dependencies{Store: store, NewReceiver: func(a domain.App) (Receiver, error) { receiver.state.AppName = a.Name; return receiver, nil }})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background())
	if v := s.Snapshot(context.Background()); !v.Ready || !v.FeishuReady || v.ConnectedReceivers != 1 {
		t.Fatalf("not actually ready: %+v", v)
	}
	receiver.mu.Lock()
	receiver.state.State = "reconnecting"
	receiver.mu.Unlock()
	if s.Snapshot(context.Background()).Ready {
		t.Fatal("stale receiver remains ready")
	}
	receiver.mu.Lock()
	receiver.state.State = "connected"
	receiver.mu.Unlock()
	store.pingBad.Store(true)
	if v := s.Snapshot(context.Background()); v.Ready || v.DBReady {
		t.Fatalf("database failure hidden: %+v", v)
	}
}

func TestStartupFailureCleansEarlierReceiverAndStore(t *testing.T) {
	store := &fakeStore{apps: []domain.App{fixtureApp(t, "first"), fixtureApp(t, "second")}}
	first := &fakeReceiver{}
	second := &fakeReceiver{fail: true}
	calls := 0
	s := mustService(t, Settings{Mode: "observe"}, Dependencies{Store: store, NewReceiver: func(domain.App) (Receiver, error) {
		calls++
		if calls == 1 {
			return first, nil
		}
		return second, nil
	}})
	if err := s.Start(context.Background()); err == nil {
		t.Fatal("expected startup failure")
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if first.closeCalled.Load() != 1 || second.closeCalled.Load() != 1 || store.closed.Load() != 1 {
		t.Fatalf("incomplete cleanup: first=%d second=%d store=%d", first.closeCalled.Load(), second.closeCalled.Load(), store.closed.Load())
	}
}

func TestStopDeadlineAndLateReadyDoNotResurrectService(t *testing.T) {
	receiver := &fakeReceiver{closeBlock: true}
	store := &fakeStore{apps: []domain.App{fixtureApp(t, "child")}}
	s := mustService(t, Settings{Mode: "observe", ShutdownTimeout: 20 * time.Millisecond}, Dependencies{Store: store, NewReceiver: func(domain.App) (Receiver, error) { return receiver, nil }})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	err := s.Stop(context.Background())
	if err == nil || time.Since(started) > time.Second {
		t.Fatalf("cleanup failure hidden or unbounded: %v", err)
	}
	receiver.mu.Lock()
	receiver.state.State = "connected"
	receiver.mu.Unlock()
	if v := s.Snapshot(context.Background()); v.Ready || v.FeishuReady {
		t.Fatalf("late callback restored ready: %+v", v)
	}
	_ = s.Stop(context.Background())
	if receiver.closeCalled.Load() != 1 || store.closed.Load() != 1 {
		t.Fatal("stop is not idempotent")
	}
}

func TestHTTPReadinessUsesStatusAndDoesNotLeakErrors(t *testing.T) {
	store := &fakeStore{schemaErr: errors.New("fixture-secret-must-not-escape")}
	s := mustService(t, Settings{}, Dependencies{Store: store})
	if err := s.Start(context.Background()); err == nil {
		t.Fatal("schema error ignored")
	}
	r := httptest.NewRecorder()
	s.Handler().ServeHTTP(r, httptest.NewRequest("GET", "/readyz", nil))
	if r.Code != 503 {
		t.Fatalf("unready HTTP status=%d", r.Code)
	}
	if containsSecret(r.Body.String()) {
		t.Fatal("secret in readiness error")
	}
	h := httptest.NewRecorder()
	s.Handler().ServeHTTP(h, httptest.NewRequest("GET", "/healthz", nil))
	if h.Code != 200 {
		t.Fatal("liveness confused with readiness")
	}
}

func containsSecret(s string) bool {
	return len(s) > 0 && contains(s, "fixture-secret-must-not-escape")
}
func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestLoggingFailureRevokesReadiness(t *testing.T) {
	store := &fakeStore{}
	var healthy atomic.Bool
	healthy.Store(true)
	s := mustService(t, Settings{}, Dependencies{Store: store, LoggingHealthy: healthy.Load})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background())
	healthy.Store(false)
	if s.Snapshot(context.Background()).Ready {
		t.Fatal("logging failure hidden")
	}
}

func TestObserveWindowStartsAfterReady(t *testing.T) {
	receiver := &fakeReceiver{}
	store := &fakeStore{apps: []domain.App{fixtureApp(t, "child")}}
	s := mustService(t, Settings{Mode: "observe", ObserveFor: 25 * time.Millisecond}, Dependencies{Store: store, NewReceiver: func(domain.App) (Receiver, error) { return receiver, nil }})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Stop(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	started := time.Now()
	if err := s.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) < 15*time.Millisecond {
		t.Fatal("window expired before actual ready")
	}
}
