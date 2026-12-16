package feishu

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

type safeBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}
func (b *safeBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.buffer.String() }

type fakeSDK struct {
	callbacks         sdkCallbacks
	started, exited   chan struct{}
	mu                sync.Mutex
	joins             int
	joinContext       context.Context
	startErr, joinErr error
}

func (f *fakeSDK) Start(ctx context.Context) error {
	close(f.started)
	defer close(f.exited)
	if f.startErr != nil {
		return f.startErr
	}
	<-ctx.Done()
	return ctx.Err()
}
func (f *fakeSDK) CloseAndWait(ctx context.Context) error {
	f.mu.Lock()
	f.joins++
	f.joinContext = ctx
	f.mu.Unlock()
	if f.joinErr != nil {
		return f.joinErr
	}
	select {
	case <-f.exited:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func testApp() domain.App {
	return domain.App{ID: "fixture", Name: "test-observer", FeishuAppID: "fake-id", FeishuAppSecret: "PRIVATE_APP_SECRET", Enabled: true}
}
func fixture(t *testing.T, timeout time.Duration, auto bool) (*Observer, *fakeSDK, *safeBuffer) {
	t.Helper()
	f := &fakeSDK{started: make(chan struct{}), exited: make(chan struct{})}
	var output safeBuffer
	o, err := NewObserver(testApp(), Options{ConnectTimeout: timeout, AutoReconnect: auto, factory: func(_ domain.App, _ Options, c sdkCallbacks) (sdkClient, error) { f.callbacks = c; return f, nil }}, slog.New(slog.NewJSONHandler(&output, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = o.Close(ctx)
	})
	return o, f, &output
}
func connectAsync(o *Observer, ctx context.Context) <-chan error {
	done := make(chan error, 1)
	go func() { done <- o.Connect(ctx) }()
	return done
}
func get(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(time.Second):
		t.Fatal("operation stuck")
		return nil
	}
}
func ready(t *testing.T, o *Observer, f *fakeSDK) {
	t.Helper()
	done := connectAsync(o, context.Background())
	<-f.started
	f.callbacks.ready()
	if err := get(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestBootstrapIsNotReadyAndDeadlineCancelsSDK(t *testing.T) {
	o, f, _ := fixture(t, 20*time.Millisecond, false)
	done := connectAsync(o, context.Background())
	<-f.started
	if o.Snapshot().State == "connected" {
		t.Fatal("bootstrap declared ready")
	}
	if err := get(t, done); !errors.Is(err, ErrConnectTimeout) {
		t.Fatal(err)
	}
	select {
	case <-f.exited:
	case <-time.After(time.Second):
		t.Fatal("SDK did not honor cancellation")
	}
	f.callbacks.ready()
	if o.Snapshot().State == "connected" {
		t.Fatal("late ready after deadline")
	}
}
func TestReadyDisconnectAndReconnectControlState(t *testing.T) {
	o, f, _ := fixture(t, time.Second, true)
	ready(t, o, f)
	if o.Snapshot().ConnectedAt.IsZero() {
		t.Fatal("no native ready timestamp")
	}
	f.callbacks.disconnected()
	if o.Snapshot().State != "disconnected" {
		t.Fatal(o.Snapshot())
	}
	f.callbacks.reconnecting()
	f.callbacks.onError(errors.New("PRIVATE_APP_SECRET transient"))
	f.callbacks.reconnected()
	if o.Snapshot().State != "connected" {
		t.Fatal(o.Snapshot())
	}
}
func TestSignalCancelsSDKButOnlyOwnerCloses(t *testing.T) {
	o, f, _ := fixture(t, time.Second, false)
	ctx, cancel := context.WithCancel(context.Background())
	done := connectAsync(o, ctx)
	<-f.started
	f.callbacks.ready()
	if err := get(t, done); err != nil {
		t.Fatal(err)
	}
	cancel()
	<-f.exited
	time.Sleep(10 * time.Millisecond)
	f.mu.Lock()
	joins := f.joins
	f.mu.Unlock()
	if joins != 0 {
		t.Fatal("context watcher launched a second cleanup protocol")
	}
	f.callbacks.ready()
	if o.Snapshot().State == "connected" {
		t.Fatal("cancelled connection revived")
	}
}
func TestCloseUsesOwnersWholeBudgetAndIsSequentiallyIdempotent(t *testing.T) {
	o, f, _ := fixture(t, time.Second, false)
	ready(t, o, f)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := o.Close(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	received := f.joinContext
	f.mu.Unlock()
	want, _ := ctx.Deadline()
	got, _ := received.Deadline()
	if !want.Equal(got) {
		t.Fatal("observer invented another shutdown budget", want, got)
	}
	f.callbacks.ready()
	f.callbacks.reconnected()
	f.callbacks.observed()
	if o.Snapshot().State != "stopped" || o.Snapshot().ObservedEvents != 0 {
		t.Fatal(o.Snapshot())
	}
	if err := o.Close(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.joins != 1 {
		t.Fatal("repeated Close joined twice")
	}
}
func TestCallbackDoesNotCloseAndMessagesOnlyCount(t *testing.T) {
	o, f, _ := fixture(t, time.Second, true)
	ready(t, o, f)
	f.mu.Lock()
	f.callbacks.disconnected()
	f.mu.Unlock()
	var group sync.WaitGroup
	for i := 0; i < 4; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for n := 0; n < 25; n++ {
				f.callbacks.observed()
				_ = o.Snapshot()
			}
		}()
	}
	group.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.joins != 0 || o.Snapshot().ObservedEvents != 100 {
		t.Fatal("callback had a cleanup/business side effect")
	}
}
func TestErrorsAreSafeAndCleanupFailureVisible(t *testing.T) {
	o, f, output := fixture(t, time.Second, false)
	f.startErr = errors.New("PRIVATE_APP_SECRET wss://private.invalid/?token=body")
	if err := o.Connect(context.Background()); !errors.Is(err, ErrConnectFailed) {
		t.Fatal(err)
	}
	f.joinErr = errors.New("PRIVATE_APP_SECRET cleanup")
	if err := o.Close(context.Background()); !errors.Is(err, ErrCleanupFailed) {
		t.Fatal(err)
	}
	if o.Snapshot().ErrorCode != "cleanup_failed" || strings.Contains(output.String(), "PRIVATE_") || strings.Contains(output.String(), "private.invalid") {
		t.Fatal("raw error leaked or cleanup failure hidden")
	}
}
