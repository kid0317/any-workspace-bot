// Package feishu adapts the SDK connection and typed platform messages.
package feishu

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

type Options struct {
	ConnectTimeout time.Duration
	AutoReconnect  bool
	BotOpenID      string
	OnMessage      func(context.Context, domain.Input) error
	factory        sdkFactory
}
type sdkCallbacks struct {
	ready, reconnected, reconnecting, disconnected func()
	onError                                        func(error)
	observed                                       func()
	invalid                                        func()
	botInput                                       func(domain.Input)
}
type sdkClient interface {
	Start(context.Context) error
	CloseAndWait(context.Context) error
}
type sdkFactory func(domain.App, Options, sdkCallbacks) (sdkClient, error)

var (
	ErrInvalidConfig   = errors.New("receiver_invalid_config")
	ErrConnectTimeout  = errors.New("receiver_connect_timeout")
	ErrConnectCanceled = errors.New("receiver_connect_cancelled")
	ErrConnectFailed   = errors.New("receiver_connect_failed")
	ErrClosed          = errors.New("receiver_closed")
	ErrAlreadyStarted  = errors.New("receiver_already_started")
	ErrCleanupFailed   = errors.New("receiver_cleanup_failed")
)

// Connect and Close are called sequentially by the application owner. Only SDK
// callbacks and status readers are concurrent, so one mutex and notification
// channel suffice; the fixed SDK owns worker joining.
type Observer struct {
	mu              sync.Mutex
	options         Options
	logger          *slog.Logger
	client          sdkClient
	status          domain.ReceiverStatus
	started, closed bool
	runCtx          context.Context
	cancel          context.CancelFunc
	changed         chan struct{}
	closeErr        error
}

func NewObserver(app domain.App, options Options, logger *slog.Logger) (*Observer, error) {
	if !app.Enabled || strings.TrimSpace(app.ID) == "" || strings.TrimSpace(app.Name) == "" || strings.TrimSpace(app.FeishuAppID) == "" || strings.TrimSpace(app.FeishuAppSecret) == "" || options.ConnectTimeout < 0 {
		return nil, ErrInvalidConfig
	}
	if options.ConnectTimeout == 0 {
		options.ConnectTimeout = 20 * time.Second
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	o := &Observer{options: options, logger: logger, status: domain.ReceiverStatus{AppName: app.Name, State: "idle"}, changed: make(chan struct{}, 1)}
	factory := options.factory
	if factory == nil {
		factory = func(a domain.App, p Options, c sdkCallbacks) (sdkClient, error) { return newSDKClient(a, p, c) }
	}
	client, err := factory(app, options, sdkCallbacks{
		ready: func() { o.connected(false) }, reconnected: func() { o.connected(true) },
		reconnecting: func() { o.transition("reconnecting", "") }, disconnected: func() { o.transition("disconnected", "") },
		onError: func(error) { o.transition("failed", "sdk_error") }, observed: o.observe,
		invalid: func() {
			o.logger.Warn("feishu_message_ignored", "event", "message_invalid", "error_code", "message_invalid")
		},
		botInput: func(in domain.Input) {
			o.logger.Info("bot_group_input", "event", "bot_group_input", "app_id", app.ID, "chat_id", in.ChatID, "message_id", in.MessageID, "sender_open_id", in.SenderID)
		},
	})
	if err != nil || client == nil {
		return nil, ErrConnectFailed
	}
	o.client = client
	return o, nil
}
func (o *Observer) notifyLocked() {
	select {
	case o.changed <- struct{}{}:
	default:
	}
}
func (o *Observer) connected(reconnected bool) {
	o.mu.Lock()
	if !o.started || o.closed || o.runCtx.Err() != nil || (!reconnected && o.status.State != "connecting") || (reconnected && !o.options.AutoReconnect) {
		o.mu.Unlock()
		return
	}
	o.status.State = "connected"
	o.status.ErrorCode = ""
	o.status.ConnectedAt = time.Now().UTC()
	o.notifyLocked()
	o.mu.Unlock()
	o.logger.Info("feishu_observer_state", "event", "receiver_connected", "state", "connected")
}
func (o *Observer) transition(state, code string) {
	o.mu.Lock()
	if !o.started || o.closed {
		o.mu.Unlock()
		return
	}
	o.status.State = state
	o.status.ErrorCode = code
	o.notifyLocked()
	o.mu.Unlock()
	o.logger.Info("feishu_observer_state", "event", "receiver_state", "state", state, "error_code", code)
}
func (o *Observer) observe() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.started && !o.closed && o.runCtx.Err() == nil {
		o.status.ObservedEvents++
	}
}

// ctx is the connection lifetime, not just the initial readiness timeout.
func (o *Observer) Connect(ctx context.Context) error {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return ErrClosed
	}
	if o.started {
		o.mu.Unlock()
		return ErrAlreadyStarted
	}
	o.started = true
	o.status.State = "connecting"
	o.runCtx, o.cancel = context.WithCancel(ctx)
	runCtx := o.runCtx
	o.mu.Unlock()
	go func() {
		_ = o.client.Start(runCtx)
		if runCtx.Err() != nil {
			o.transition("disconnected", "")
		} else {
			o.transition("failed", "sdk_start_failed")
		}
	}()
	wait, cancel := context.WithTimeout(ctx, o.options.ConnectTimeout)
	defer cancel()
	for {
		state := o.Snapshot().State
		if state == "connected" {
			return nil
		}
		if state == "failed" {
			return o.connectionFailed("sdk_error", ErrConnectFailed)
		}
		select {
		case <-o.changed:
		case <-wait.Done():
			if ctx.Err() != nil {
				return o.connectionFailed("connect_cancelled", ErrConnectCanceled)
			}
			return o.connectionFailed("connect_timeout", ErrConnectTimeout)
		}
	}
}
func (o *Observer) connectionFailed(code string, err error) error {
	o.cancel()
	o.transition("failed", code)
	return err
}
func (o *Observer) Snapshot() domain.ReceiverStatus {
	o.mu.Lock()
	defer o.mu.Unlock()
	status := o.status
	if status.State == "connected" && o.runCtx.Err() != nil {
		status.State = "disconnected"
	}
	return status
}

// The caller provides one shutdown budget for all resources. The fixed SDK
// honors it; no legacy fallback or extra cleanup goroutines are maintained.
func (o *Observer) Close(ctx context.Context) error {
	o.mu.Lock()
	if o.closed {
		err := o.closeErr
		o.mu.Unlock()
		return err
	}
	o.closed = true
	o.status.State = "stopping"
	cancel := o.cancel
	o.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	err := o.client.CloseAndWait(ctx)
	o.mu.Lock()
	defer o.mu.Unlock()
	if err != nil {
		o.closeErr = ErrCleanupFailed
		o.status.State = "failed"
		o.status.ErrorCode = "cleanup_failed"
	} else {
		o.status.State = "stopped"
	}
	return o.closeErr
}
