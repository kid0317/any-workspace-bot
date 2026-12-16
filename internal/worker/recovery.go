package worker

import (
	"context"
	"errors"
)

// RecoverChannel follows an explicit operator acknowledgement. The DB method
// compares the exact blocked run; old execution/delivery records stay intact.
func (m *Manager) RecoverChannel(ctx context.Context, app, channel, expectedRun string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.maintenance {
		return ErrRestarting
	}
	w := m.workers[channel]
	if w != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.active || len(w.queue) > 0 || len(w.controls) > 0 {
			return errors.New("channel_recovery_busy")
		}
	}
	r, ok := m.repo.(interface {
		RecoverChannel(context.Context, string, string, string) error
	})
	if !ok {
		return errors.New("channel_recovery_unavailable")
	}
	if err := r.RecoverChannel(ctx, app, channel, expectedRun); err != nil {
		return err
	}
	if w != nil {
		w.blocked.Store(false)
		w.barrier = false
	}
	m.logger.Info("channel_recovered", "app_id", app, "channel_id", channel, "expected_run_id", expectedRun, "stopped_confirmed", true, "effects_reviewed", true)
	return nil
}
