package application

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

type shutdownTrace struct {
	sync.Mutex
	steps []string
}

func (s *shutdownTrace) add(step string) { s.Lock(); defer s.Unlock(); s.steps = append(s.steps, step) }

type orderedStore struct {
	fakeStore
	trace        *shutdownTrace
	closedSignal chan struct{}
}

func (s *orderedStore) Close() error {
	s.trace.add("store")
	close(s.closedSignal)
	return s.fakeStore.Close()
}

type orderedReceiver struct {
	fakeReceiver
	name    string
	trace   *shutdownTrace
	entered chan struct{}
	release chan struct{}
}

func (r *orderedReceiver) Close(ctx context.Context) error {
	if r.entered != nil {
		close(r.entered)
		select {
		case <-r.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r.trace.add(r.name)
	return r.fakeReceiver.Close(ctx)
}

func TestSequentialStopUsesReverseOrderBeforeClosingStore(t *testing.T) {
	trace := &shutdownTrace{}
	store := &orderedStore{fakeStore: fakeStore{apps: []domain.App{fixtureApp(t, "first"), fixtureApp(t, "second")}}, trace: trace, closedSignal: make(chan struct{})}
	first := &orderedReceiver{name: "first", trace: trace}
	second := &orderedReceiver{name: "second", trace: trace, entered: make(chan struct{}), release: make(chan struct{})}
	calls := 0
	s := mustService(t, Settings{Mode: "observe"}, Dependencies{Store: store, NewReceiver: func(domain.App) (Receiver, error) {
		calls++
		if calls == 1 {
			return first, nil
		}
		return second, nil
	}})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- s.Stop(ctx) }()
	<-second.entered
	select {
	case <-store.closedSignal:
		close(second.release)
		t.Fatal("store closed before receivers finished")
	case <-time.After(10 * time.Millisecond):
	}
	if s.Snapshot(ctx).Ready {
		t.Fatal("stopping service remained ready")
	}
	close(second.release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(trace.steps, []string{"second", "first", "store"}) {
		t.Fatal(trace.steps)
	}
	if err := s.Stop(ctx); err != nil || store.closed.Load() != 1 {
		t.Fatal("repeated Stop was not idempotent", err)
	}
}

func TestPartialStartFailureLeavesCleanupToOwnersSingleStop(t *testing.T) {
	store := &fakeStore{apps: []domain.App{fixtureApp(t, "first"), fixtureApp(t, "second")}}
	first, second := &fakeReceiver{}, &fakeReceiver{fail: true}
	calls := 0
	s := mustService(t, Settings{Mode: "observe"}, Dependencies{Store: store, NewReceiver: func(domain.App) (Receiver, error) {
		calls++
		if calls == 1 {
			return first, nil
		}
		return second, nil
	}})
	if err := s.Start(context.Background()); !errors.Is(err, ErrStartupFailed) {
		t.Fatal(err)
	}
	if store.closed.Load() != 0 || first.closeCalled.Load() != 0 || second.closeCalled.Load() != 0 {
		t.Fatal("Start launched its own shutdown protocol")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if store.closed.Load() != 1 || first.closeCalled.Load() != 1 || second.closeCalled.Load() != 1 {
		t.Fatal("partial-start resources leaked")
	}
}

type cancelListStore struct {
	fakeStore
	entered chan struct{}
}

func (s *cancelListStore) ListApps(ctx context.Context) ([]domain.App, error) {
	close(s.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestStartupSignalOnlyCancelsThenOwnerStops(t *testing.T) {
	store := &cancelListStore{entered: make(chan struct{})}
	s := mustService(t, Settings{Mode: "observe"}, Dependencies{Store: store, NewReceiver: func(domain.App) (Receiver, error) { t.Fatal("receiver created after cancellation"); return nil, nil }})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-store.entered; cancel() }()
	if err := s.Start(ctx); !errors.Is(err, ErrStartupFailed) {
		t.Fatal(err)
	}
	if store.closed.Load() != 0 {
		t.Fatal("Start performed hidden cleanup")
	}
	stop, stopCancel := context.WithTimeout(context.Background(), time.Second)
	defer stopCancel()
	if err := s.Stop(stop); err != nil || store.closed.Load() != 1 {
		t.Fatal("owner cleanup failed", err)
	}
}
