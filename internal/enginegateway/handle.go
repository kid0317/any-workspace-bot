package enginegateway

import (
	"context"
	"sync"
)

// Handle is the common product event stream; adapters own native stop/cleanup.
type Handle struct {
	ref        RunRef
	events     chan Event
	done, stop chan struct{}
	mu         sync.Mutex
	seq        uint64
	finished   bool
	terminal   Terminal
	stopOnce   sync.Once
}

func NewHandle(ref RunRef) *Handle {
	return &Handle{ref: ref, events: make(chan Event, 256), done: make(chan struct{}), stop: make(chan struct{})}
}
func (h *Handle) Ref() RunRef                    { return h.ref }
func (h *Handle) Events() <-chan Event           { return h.events }
func (h *Handle) StopRequested() <-chan struct{} { return h.stop }
func (h *Handle) RequestStop()                   { h.stopOnce.Do(func() { close(h.stop) }) }
func (h *Handle) Emit(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.finished {
		return
	}
	h.seq++
	e.Ref = h.ref
	e.Seq = h.seq
	h.events <- e
}
func (h *Handle) Finish(t Terminal) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.finished {
		return
	}
	h.finished = true
	h.terminal = t
	h.seq++
	h.events <- Event{Ref: h.ref, Seq: h.seq, Type: "terminal", Terminal: &t}
	close(h.events)
	close(h.done)
}
func (h *Handle) WaitTerminal(ctx context.Context) (Terminal, error) {
	select {
	case <-h.done:
		return h.terminal, nil
	case <-ctx.Done():
		return Terminal{}, ctx.Err()
	}
}
