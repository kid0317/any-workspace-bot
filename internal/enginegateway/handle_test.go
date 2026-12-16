package enginegateway

import (
	"context"
	"testing"
)

func TestNativeHandleHasOneTerminalAndOrderedEvents(t *testing.T) {
	h := NewHandle(RunRef{RunID: "r", Engine: "claude"})
	h.Emit(Event{Type: "final", Text: "answer"})
	h.Finish(Terminal{State: "succeeded"})
	h.Finish(Terminal{State: "cancelled"})
	n := 0
	for e := range h.Events() {
		n++
		if e.Seq != uint64(n) || e.Ref.RunID != "r" {
			t.Fatal("bad event identity/order")
		}
	}
	terminal, err := h.WaitTerminal(context.Background())
	if err != nil || terminal.State != "succeeded" || n != 2 {
		t.Fatal("duplicate terminal changed result")
	}
}
