package worker

import (
	"context"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/attachment"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"strings"
	"time"
)

func (w *channelWorker) prepareInput(ctx context.Context, cancel context.CancelFunc, app domain.App, in domain.Input) (domain.Input, bool, bool) {
	m := w.m
	type result struct {
		in  domain.Input
		err error
	}
	done := make(chan result, 1)
	go func() { prepared, err := w.prepareMessage(ctx, app, in); done <- result{prepared, err} }()
	stopC, deadline := w.stop, ctx.Done()
	shutdown := false
	unconfirmed := false
	var timer *time.Timer
	var timeout <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	requestStop := func() {
		w.mu.Lock()
		w.barrier = true
		w.mu.Unlock()
		cancel()
		deadline = nil
		if timer == nil {
			timer = time.NewTimer(m.options.StopTimeout)
			timeout = timer.C
		}
	}
	for {
		select {
		case command := <-w.controls:
			w.beginControl(command)
			requestStop()
		case <-stopC:
			shutdown = true
			stopC = nil
			w.discardQueued()
			requestStop()
		case <-deadline:
			requestStop()
		case <-timeout:
			timeout = nil
			unconfirmed = true
			w.stopUnconfirmed = true
			m.reject(w.app, in, "failed", "attachment_stop_unconfirmed", "附件处理仍在停止中，结束后会继续处理后续消息。")
			// Retain actual ownership until the preparer exits, then release
			// the temporary stop coordination without a persistent channel lock.
		case prepared := <-done:
			if unconfirmed {
				return in, shutdown, false
			}
			w.mu.Lock()
			stopping := w.barrier
			w.mu.Unlock()
			if prepared.err == nil && !stopping && ctx.Err() == nil {
				return prepared.in, shutdown, true
			}
			state, code := "failed", "attachment_cancelled"
			if prepared.err != nil {
				code = prepared.err.Error()
			}
			if strings.HasPrefix(code, "unsupported_") {
				state = "unsupported"
			}
			if stopping || errors.Is(prepared.err, context.Canceled) {
				state, code = "cancelled", "control_cancelled"
			}
			if errors.Is(prepared.err, context.DeadlineExceeded) {
				code = "attachment_timeout"
			}
			m.reject(w.app, in, state, code, attachment.ErrorText(code))
			return in, shutdown, false
		}
	}
}
