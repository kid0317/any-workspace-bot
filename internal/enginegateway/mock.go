package enginegateway

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

type Mock struct{ delay time.Duration }

func NewMock(delay time.Duration) *Mock {
	if delay <= 0 {
		delay = 3 * time.Second
	}
	return &Mock{delay: delay}
}

func (m *Mock) Ready(ctx context.Context, _ domain.Profile) (Capabilities, error) {
	if err := ctx.Err(); err != nil {
		return Capabilities{}, err
	}
	return Capabilities{Resume: true, Interrupt: true, Progress: true}, nil
}

func (m *Mock) Open(ctx context.Context, s domain.Session) (domain.Session, error) {
	if err := ctx.Err(); err != nil {
		return domain.Session{}, err
	}
	s.NativeID = "mock:" + s.ID
	return s, nil
}

func (m *Mock) Resume(ctx context.Context, s domain.Session) (domain.Session, error) {
	if err := ctx.Err(); err != nil {
		return domain.Session{}, err
	}
	if s.NativeID != "mock:"+s.ID {
		return domain.Session{}, errors.New("mock_session_identity_mismatch")
	}
	return s, nil
}

type mockRun struct {
	owner    *Mock
	ref      RunRef
	events   chan Event
	done     chan struct{}
	cancel   context.CancelFunc
	terminal Terminal
}

func (h *mockRun) Ref() RunRef          { return h.ref }
func (h *mockRun) Events() <-chan Event { return h.events }
func (h *mockRun) WaitTerminal(ctx context.Context) (Terminal, error) {
	select {
	case <-h.done:
		return h.terminal, nil
	default:
	}
	select {
	case <-h.done:
		return h.terminal, nil
	case <-ctx.Done():
		return Terminal{}, ctx.Err()
	}
}

func (m *Mock) Run(ctx context.Context, s domain.Session, input RunInput) (RunHandle, error) {
	if _, err := m.Resume(ctx, s); err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	handle := &mockRun{owner: m, ref: RunRef{RunID: input.RunID, SessionID: s.ID, AppID: s.AppID, ChannelID: s.ChannelID, Engine: "mock"}, events: make(chan Event, 4), done: make(chan struct{}), cancel: cancel}
	// Build the tiny response synchronously so the goroutine owns no mutable
	// input slice/history after Run returns.
	texts := make([]string, len(input.Messages))
	for i, message := range input.Messages {
		texts[i] = message.Text
	}
	previous := "无"
	if input.PreviousTurn != nil {
		previous = input.PreviousTurn.User
	}
	final := "[[SEND]]【模拟回复】本轮：" + strings.Join(texts, "\n") + "[[SEND]]上一轮：" + previous
	go func() {
		defer cancel()
		defer close(handle.done)
		defer close(handle.events)
		var seq uint64
		emit := func(kind, text string, terminal *Terminal) {
			seq++
			handle.events <- Event{Ref: handle.ref, Seq: seq, Type: kind, Text: text, Terminal: terminal}
		}
		emit("run_started", "", nil)
		emit("progress", "模拟处理中", nil)
		timer := time.NewTimer(m.delay)
		defer timer.Stop()
		select {
		case <-runCtx.Done():
		case <-timer.C:
		}
		handle.terminal = Terminal{State: "succeeded"}
		if runCtx.Err() != nil {
			handle.terminal = Terminal{State: "cancelled", ErrorCode: "run_cancelled"}
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				handle.terminal = Terminal{State: "failed", ErrorCode: "run_timeout"}
			}
		} else {
			emit("final", final, nil)
		}
		emit("terminal", "", &handle.terminal)
	}()
	return handle, nil
}

func (m *Mock) Interrupt(ctx context.Context, handle RunHandle) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	run, ok := handle.(*mockRun)
	if !ok || run.owner != m {
		return errors.New("run_handle_identity_mismatch")
	}
	run.cancel()
	return nil
}

func (m *Mock) CloseSession(ctx context.Context, _ domain.Session) error { return ctx.Err() }
