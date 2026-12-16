package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

var ErrStartupFailed = errors.New("startup_failed")
var ErrCleanupFailed = errors.New("cleanup_failed")

type Store interface {
	Ping(context.Context) error
	VerifySchema(context.Context) error
	ListApps(context.Context) ([]domain.App, error)
	Close() error
}
type Receiver interface {
	Connect(context.Context) error
	Snapshot() domain.ReceiverStatus
	Close(context.Context) error
}
type Settings struct {
	ExecutionMode               string
	Timeouts                    map[string]string
	Mode                        string
	ObserveFor, ShutdownTimeout time.Duration
	Version, BuiltAt            string
	PID                         int
}
type Dependencies struct {
	AllowApp       func(domain.App) bool
	CurrentApp     func(context.Context, domain.App) domain.App
	ConfigureApp   func(context.Context, domain.App) (domain.App, error)
	Store          Store
	NewReceiver    func(domain.App) (Receiver, error)
	Logger         *slog.Logger
	LoggingHealthy func() bool
	PrepareChat    func(context.Context, []domain.App) error
	StopChat       func(context.Context) error
	ChatStats      func() any
}
type Status struct {
	ExecutionMode              string                  `json:"execution_mode,omitempty"`
	Timeouts                   map[string]string       `json:"timeouts,omitempty"`
	Profiles                   []ProfileStatus         `json:"profiles,omitempty"`
	PID                        int                     `json:"pid"`
	Version                    string                  `json:"version"`
	BuiltAt                    string                  `json:"built_at"`
	StartedAt                  time.Time               `json:"started_at"`
	Mode                       string                  `json:"mode"`
	Scope                      string                  `json:"scope"`
	DBReady                    bool                    `json:"db_ready"`
	SchemaReady                bool                    `json:"schema_ready"`
	LoggingReady               bool                    `json:"logging_ready"`
	ExpectedApps               int                     `json:"expected_apps"`
	ConnectedReceivers         int                     `json:"connected_receivers"`
	Receivers                  []domain.ReceiverStatus `json:"receivers"`
	FeishuReady                bool                    `json:"feishu_ready"`
	ObserveOnly                bool                    `json:"observe_only"`
	EngineExecutionEnabled     bool                    `json:"engine_execution_enabled"`
	BusinessProcessingEnabled  bool                    `json:"business_processing_enabled"`
	RealEngineExecutionEnabled bool                    `json:"real_engine_execution_enabled"`
	EngineKind                 string                  `json:"engine_kind,omitempty"`
	ChatStats                  any                     `json:"chat_stats,omitempty"`
	Ready                      bool                    `json:"ready"`
	Stopping                   bool                    `json:"stopping"`
}

type ProfileStatus struct {
	InputKinds     []string `json:"input_kinds"`
	AppName        string   `json:"app_name"`
	ID             string   `json:"profile_id"`
	Engine         string   `json:"engine"`
	Provider       string   `json:"provider"`
	Model          string   `json:"model"`
	RuntimeVersion string   `json:"runtime_version"`
	Ready          bool     `json:"ready"`
	ErrorCode      string   `json:"error_code,omitempty"`
}

// Lifecycle calls have one owner: cmd/server executes Start -> Wait -> Stop.
// The mutex protects status reads by HTTP while startup or cleanup progresses.
type Service struct {
	settings                                       Settings
	deps                                           Dependencies
	startedAt                                      time.Time
	mu                                             sync.RWMutex
	startAttempted, started, stopping, schemaReady bool
	apps                                           []domain.App
	receivers                                      []Receiver
	readyAt                                        time.Time
	stopErr                                        error
}

func New(settings Settings, deps Dependencies) (*Service, error) {
	if deps.Store == nil {
		return nil, errors.New("store_required")
	}
	if settings.Mode == "" {
		settings.Mode = "db-only"
	}
	if settings.Mode != "db-only" && settings.Mode != "observe" && settings.Mode != "chat" {
		return nil, errors.New("invalid_runtime_mode")
	}
	if settings.ObserveFor < 0 || (settings.Mode != "observe" && settings.ObserveFor != 0) {
		return nil, errors.New("invalid_observation_window")
	}
	if settings.ShutdownTimeout <= 0 || settings.ShutdownTimeout > 90*time.Second {
		settings.ShutdownTimeout = 10 * time.Second
	}
	if settings.PID == 0 {
		settings.PID = os.Getpid()
	}
	if settings.Version == "" {
		settings.Version = "dev"
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if deps.LoggingHealthy == nil {
		deps.LoggingHealthy = func() bool { return true }
	}
	return &Service{settings: settings, deps: deps, startedAt: time.Now().UTC()}, nil
}

func (s *Service) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.startAttempted || s.stopping {
		s.mu.Unlock()
		return errors.New("service_already_started_or_stopping")
	}
	s.startAttempted = true
	s.mu.Unlock()
	if s.deps.Store.Ping(ctx) != nil {
		return s.startupFailure("database_ping")
	}
	if s.deps.Store.VerifySchema(ctx) != nil {
		return s.startupFailure("schema_verify")
	}
	s.mu.Lock()
	s.schemaReady = true
	s.mu.Unlock()
	apps, err := s.deps.Store.ListApps(ctx)
	if err != nil {
		return s.startupFailure("list_apps")
	}
	if ctx.Err() != nil {
		return s.startupFailure("startup_cancelled")
	}
	enabled := make([]domain.App, 0, len(apps))
	for _, app := range apps {
		if !app.Enabled || (s.deps.AllowApp != nil && !s.deps.AllowApp(app)) {
			continue
		}
		if domain.ValidateApp(app) != nil {
			return s.startupFailure("app_configuration")
		}
		if s.settings.Mode == "chat" && s.deps.ConfigureApp != nil {
			app, err = s.deps.ConfigureApp(ctx, app)
			if err != nil {
				return s.startupFailure("app_profile_configuration")
			}
		}
		enabled = append(enabled, app)
	}
	s.mu.Lock()
	s.apps = enabled
	s.mu.Unlock()
	if s.settings.Mode == "chat" {
		if s.deps.PrepareChat == nil || s.deps.StopChat == nil {
			return s.startupFailure("chat_dependencies_required")
		}
		if err := s.deps.PrepareChat(ctx, enabled); err != nil {
			return s.startupFailure("chat_preparation")
		}
	}
	if s.settings.Mode == "observe" || s.settings.Mode == "chat" {
		if len(enabled) > 0 && s.deps.NewReceiver == nil {
			return s.startupFailure("receiver_factory_required")
		}
		for _, app := range enabled {
			if ctx.Err() != nil {
				return s.startupFailure("startup_cancelled")
			}
			receiver, err := s.deps.NewReceiver(app)
			if err != nil || receiver == nil {
				return s.startupFailure("receiver_factory")
			}
			s.mu.Lock()
			s.receivers = append(s.receivers, receiver)
			s.mu.Unlock()
			if ctx.Err() != nil {
				return s.startupFailure("startup_cancelled")
			}
			if receiver.Connect(ctx) != nil {
				return s.startupFailure("receiver_connect")
			}
		}
	}
	if ctx.Err() != nil {
		return s.startupFailure("startup_cancelled")
	}
	s.mu.Lock()
	s.started = true
	s.readyAt = time.Now()
	s.mu.Unlock()
	real := false
	for _, app := range enabled {
		if app.Profile.Engine != "" && app.Profile.Engine != "mock" && app.RuntimeError == "" {
			real = true
		}
	}
	s.deps.Logger.Info("runtime_ready", "event", "runtime_ready", "mode", s.settings.Mode, "version", s.settings.Version, "engine_execution_enabled", s.settings.Mode == "chat", "real_engine_execution_enabled", real)
	return nil
}

// On failure the owner still calls Stop once, using the same exit budget as
// HTTP shutdown. Even a receiver whose Connect failed remains owned here.
func (s *Service) startupFailure(stage string) error {
	s.deps.Logger.Error("startup_failed", "event", "startup_failed", "stage", stage)
	return fmt.Errorf("%w: %s", ErrStartupFailed, stage)
}

func (s *Service) Snapshot(ctx context.Context) Status {
	s.mu.RLock()
	started, stopping, schema := s.started, s.stopping, s.schemaReady
	apps := append([]domain.App(nil), s.apps...)
	receivers := append([]Receiver(nil), s.receivers...)
	s.mu.RUnlock()
	status := Status{Timeouts: s.settings.Timeouts, PID: s.settings.PID, Version: s.settings.Version, BuiltAt: s.settings.BuiltAt, StartedAt: s.startedAt,
		Mode: s.settings.Mode, ExecutionMode: s.settings.ExecutionMode, Scope: "database_only", SchemaReady: schema, ExpectedApps: len(apps), ObserveOnly: true,
		Stopping: stopping, Receivers: make([]domain.ReceiverStatus, 0, len(apps)), LoggingReady: s.deps.LoggingHealthy()}
	if !stopping {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		status.DBReady = s.deps.Store.Ping(probe) == nil
		cancel()
	}
	if s.settings.Mode == "chat" {
		status.Scope = "feishu_mock_chat"
		status.ObserveOnly = false
		status.BusinessProcessingEnabled = started && !stopping
		status.EngineExecutionEnabled = true
		status.EngineKind = "mock"
		kind := ""
		for _, app := range apps {
			if s.deps.CurrentApp != nil {
				app = s.deps.CurrentApp(ctx, app)
			}
			p := app.Profile
			if p.Engine == "" {
				p = domain.Profile{ID: "mock-v1", Engine: "mock", Provider: "none", Model: "deterministic"}
			}
			if kind == "" {
				kind = p.Engine
			} else if kind != p.Engine {
				kind = "mixed"
			}
			status.Profiles = append(status.Profiles, ProfileStatus{AppName: app.Name, ID: p.ID, Engine: p.Engine, Provider: p.Provider, Model: p.Model, RuntimeVersion: p.RuntimeVersion, Ready: app.RuntimeError == "", ErrorCode: app.RuntimeError, InputKinds: p.InputKinds()})
			if p.Engine != "mock" && app.RuntimeError == "" {
				status.RealEngineExecutionEnabled = started && !stopping
			}
		}
		if kind != "" {
			status.EngineKind = kind
		}
		if status.RealEngineExecutionEnabled {
			status.Scope = "feishu_agent_chat"
		}
		if s.deps.ChatStats != nil {
			status.ChatStats = s.deps.ChatStats()
		}
	}
	if s.settings.Mode == "observe" || s.settings.Mode == "chat" {
		if s.settings.Mode == "observe" {
			status.Scope = "feishu_observe"
		}
		for _, receiver := range receivers {
			r := receiver.Snapshot()
			if stopping {
				r.State = "stopping"
			} else if r.State == "connected" {
				status.ConnectedReceivers++
			}
			status.Receivers = append(status.Receivers, r)
		}
		status.FeishuReady = started && !stopping && len(apps) > 0 && len(receivers) == len(apps) && status.ConnectedReceivers == len(apps)
	} else {
		for _, app := range apps {
			status.Receivers = append(status.Receivers, domain.ReceiverStatus{AppName: app.Name, State: "not_started"})
		}
	}
	if len(apps) == 0 && s.settings.Mode != "db-only" {
		status.Scope = "admin_idle"
		status.EngineKind = "none"
		status.BusinessProcessingEnabled = false
		status.EngineExecutionEnabled = false
	}
	status.Ready = started && !stopping && status.DBReady && schema && status.LoggingReady && (s.settings.Mode == "db-only" || len(apps) == 0 || status.FeishuReady)
	if s.settings.Mode == "chat" {
		for _, p := range status.Profiles {
			if !p.Ready {
				status.Ready = false
			}
		}
	}
	// Do not publish stale ready after a slow health probe overlapped Stop.
	s.mu.RLock()
	if s.stopping {
		status.Stopping = true
		status.Ready = false
		status.FeishuReady = false
	}
	s.mu.RUnlock()
	return status
}

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "pid": s.settings.PID, "version": s.settings.Version})
	})
	writeStatus := func(w http.ResponseWriter, r *http.Request) {
		status := s.Snapshot(r.Context())
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/readyz" && !status.Ready {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(status)
	}
	mux.HandleFunc("GET /status", writeStatus)
	mux.HandleFunc("GET /readyz", writeStatus)
	return mux
}

func (s *Service) Wait(ctx context.Context) error {
	s.mu.RLock()
	readyAt, started := s.readyAt, s.started
	s.mu.RUnlock()
	if !started {
		return ErrStartupFailed
	}
	if s.settings.Mode == "observe" && s.settings.ObserveFor > 0 {
		timer := time.NewTimer(time.Until(readyAt.Add(s.settings.ObserveFor)))
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	} else {
		<-ctx.Done()
	}
	return nil
}

// Stop is sequential and idempotent. Dependencies honor the shared context;
// a stuck dependency that ignores it is ultimately handled by the service unit.
func (s *Service) Stop(ctx context.Context) error {
	s.mu.Lock()
	if s.stopping {
		err := s.stopErr
		s.mu.Unlock()
		return err
	}
	s.stopping = true
	s.started = false
	receivers := append([]Receiver(nil), s.receivers...)
	s.mu.Unlock()
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.settings.ShutdownTimeout)
		defer cancel()
	}
	var err error
	for i := len(receivers) - 1; i >= 0; i-- {
		if receivers[i].Close(ctx) != nil {
			err = ErrCleanupFailed
		}
	}
	if s.settings.Mode == "chat" && s.deps.StopChat != nil {
		if s.deps.StopChat(ctx) != nil {
			err = ErrCleanupFailed
		}
	}
	if s.deps.Store.Close() != nil || ctx.Err() != nil {
		err = ErrCleanupFailed
	}
	if err != nil {
		s.deps.Logger.Error("cleanup_failed", "event", "cleanup_failed")
	}
	s.mu.Lock()
	s.stopErr = err
	s.mu.Unlock()
	return err
}
