package feishu

import (
	"context"
	"errors"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

// silentLogger discards every SDK log argument, including errors and frames.
// Application lifecycle records are emitted separately from fixed safe codes.
type silentLogger struct{}

func (silentLogger) Debug(context.Context, ...interface{}) {}
func (silentLogger) Info(context.Context, ...interface{})  {}
func (silentLogger) Warn(context.Context, ...interface{})  {}
func (silentLogger) Error(context.Context, ...interface{}) {}

type sdkAdapter struct {
	client     *larkws.Client
	dispatcher *dispatcher.EventDispatcher
}

func (s *sdkAdapter) Start(ctx context.Context) error { return s.client.Start(ctx) }
func (s *sdkAdapter) CloseAndWait(ctx context.Context) error {
	// v3.14.0 returns the native run's final error after joining. A canceled
	// native run is expected on shutdown; only an expired waiting budget means
	// reclamation is unconfirmed at this boundary. Never expose raw SDK errors.
	_ = s.client.CloseAndWait(ctx)
	if ctx.Err() != nil {
		return ErrCleanupFailed
	}
	return nil
}

func newSDKClient(app domain.App, options Options, callbacks sdkCallbacks, extra ...larkws.ClientOption) (sdkClient, error) {
	// v3.14.0 emits one fixed, credential-free constructor line before its
	// public InitConfig hook. We do not redirect global stdout or patch the SDK.
	events := dispatcher.NewEventDispatcher("", "")
	events.InitConfig(larkevent.WithLogger(silentLogger{}), larkevent.WithLogLevel(larkcore.LogLevelError))
	events.OnP2MessageReceiveV1(func(ctx context.Context, event *larkim.P2MessageReceiveV1) error {
		callbacks.observed()
		if options.OnMessage == nil {
			return nil // Observe mode does not inspect, persist or reply to messages.
		}
		input, err := Normalize(app, options.BotOpenID, event)
		if err != nil {
			if callbacks.invalid != nil && !errors.Is(err, ErrIgnored) {
				callbacks.invalid()
			}
			return nil
		}
		if value(event.Event.Sender.SenderType) != "user" && callbacks.botInput != nil {
			callbacks.botInput(input)
		}
		return options.OnMessage(ctx, input)
	})
	optionsSDK := []larkws.ClientOption{
		larkws.WithEventHandler(events), larkws.WithLogger(silentLogger{}),
		larkws.WithLogLevel(larkcore.LogLevelError), larkws.WithAutoReconnect(options.AutoReconnect),
		larkws.WithOnReady(callbacks.ready), larkws.WithOnReconnected(callbacks.reconnected),
		larkws.WithOnReconnecting(callbacks.reconnecting), larkws.WithOnDisconnected(callbacks.disconnected),
		larkws.WithOnError(callbacks.onError),
	}
	optionsSDK = append(optionsSDK, extra...)
	client := larkws.NewClient(app.FeishuAppID, app.FeishuAppSecret, optionsSDK...)
	return &sdkAdapter{client: client, dispatcher: events}, nil
}
