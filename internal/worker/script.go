package worker

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func (w *channelWorker) processScript(ctx context.Context, cancelRun context.CancelFunc, invocation domain.ScheduledInvocation) bool {
	m := w.m
	app := w.app
	app.WorkspaceDir = invocation.WorkspaceDir
	app.Profile = invocation.Profile
	run := domain.Run{ID: runID(), ChannelID: w.id, AppID: app.ID, Profile: invocation.Profile, State: "queued", ScheduledRunID: invocation.ID, ClaimToken: invocation.ClaimToken, Kind: "schedule_script", Silent: invocation.Silent, MessageIDs: []string{}}
	if m.options.Scripts == nil {
		write, done := m.writeContext()
		_ = m.repo.FinishScheduledClaim(write, invocation.ID, invocation.ClaimToken, "failed", "scripts_disabled")
		done()
		return false
	}
	if err := m.repo.CreateScheduledRun(ctx, run, invocation.ID, invocation.ClaimToken); err != nil {
		write, done := m.writeContext()
		_ = m.repo.FinishScheduledClaim(write, invocation.ID, invocation.ClaimToken, "failed", "run_persist_failed")
		done()
		return false
	}
	if err := m.repo.StartRun(ctx, run.ID); err != nil {
		write, done := m.writeContext()
		_ = m.repo.FinishRun(write, run.ID, "failed", "", "run_started_persist_failed")
		done()
		return false
	}
	type completion struct {
		result domain.ScriptResult
		err    error
	}
	journal, closeJournal := m.journal(run.ID)
	defer closeJournal()
	journal("run", run)
	done := make(chan completion, 1)
	go func() {
		result, err := m.options.Scripts.Run(ctx, invocation)
		done <- completion{result: result, err: err}
	}()
	shutdown, cancelRequested, timedOut, stopUnconfirmed := false, false, false, false
	runDeadline := ctx.Done()
	stopCh := w.stop
	var stopTimer *time.Timer
	var stopDeadline <-chan time.Time
	var completed completion
	finished := false
	for !finished {
		select {
		case completed = <-done:
			finished = true
		case in := <-w.controls:
			w.beginControl(in)
			cancelRequested = true
			cancelRun()
			if stopTimer == nil {
				stopTimer = time.NewTimer(m.options.StopTimeout)
				stopDeadline = stopTimer.C
			}
		case <-stopCh:
			shutdown = true
			stopCh = nil
			w.discardQueued()
			cancelRequested = true
			cancelRun()
			if stopTimer == nil {
				stopTimer = time.NewTimer(m.options.StopTimeout)
				stopDeadline = stopTimer.C
			}
		case <-runDeadline:
			runDeadline = nil
			if !cancelRequested && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				timedOut = true
			}
			cancelRequested = true
			cancelRun()
			if stopTimer == nil {
				stopTimer = time.NewTimer(m.options.StopTimeout)
				stopDeadline = stopTimer.C
			}
		case <-stopDeadline:
			stopDeadline = nil
			stopUnconfirmed = true
			w.stopUnconfirmed = true
			m.logger.Warn("script_stop_unconfirmed", "run_id", run.ID)
			// A slow executor still owns this worker. Keep waiting for its
			// actual exit instead of installing a permanent manual recovery gate.
		}
	}
	if stopTimer != nil {
		stopTimer.Stop()
	}
	state, code := "succeeded", ""
	if timedOut || (!cancelRequested && errors.Is(completed.err, context.DeadlineExceeded)) {
		state, code = "failed", "script_timeout"
	} else if cancelRequested || errors.Is(completed.err, context.Canceled) || errors.Is(completed.err, context.DeadlineExceeded) {
		state, code = "cancelled", "cancelled_by_channel_control"
	} else if completed.err != nil || completed.result.ExitCode != 0 {
		state, code = "failed", "script_failed"
	}
	if stopUnconfirmed {
		state, code = "needs_review", "script_stop_unconfirmed"
	}
	write, finish := m.writeContext()
	journal("script_result", completed.result)
	journal("terminal", map[string]any{"state": state, "error_code": code})
	err := m.repo.FinishScriptRun(write, run.ID, state, completed.result.Output, code, completed.result)
	finish()
	if err != nil {
		w.stopUnconfirmed = true
		m.logger.Error("script_terminal_persist_failed", "run_id", run.ID)
		return shutdown
	}
	if invocation.Silent {
		write, finish = m.writeContext()
		_ = m.repo.SetRunDelivery(write, run.ID, "skipped_silent")
		finish()
		return shutdown
	}
	body := strings.TrimSpace(completed.result.Output)
	if state != "succeeded" {
		body = "计划脚本执行失败，请查看运行状态。"
	} else if body == "" {
		body = "计划脚本执行成功，无文本输出。"
	}
	w.deliverScheduledText(app, run.ID, body)
	return shutdown
}

func (w *channelWorker) deliverScheduledText(app domain.App, runID, body string) {
	m := w.m
	markFailed := func() {
		write, done := m.writeContext()
		_ = m.repo.SetRunDelivery(write, runID, "failed")
		done()
		m.deliveryFailed.Add(1)
	}
	write, done := m.writeContext()
	if m.repo.PutDelivery(write, domain.Delivery{RunID: runID, Kind: "schedule", Segment: 0, State: "pending"}) != nil {
		done()
		markFailed()
		return
	}
	claimed, err := m.repo.ClaimDelivery(write, runID, "schedule", 0)
	done()
	if err != nil || !claimed {
		markFailed()
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, m.options.SendTimeout)
	messageID, sendErr := w.client.SendText(ctx, w.chatID, body)
	cancel()
	state, code := "sent", ""
	if sendErr != nil {
		state = deliveryOutcome(sendErr)
		code = "delivery_" + state
		m.deliveryFailed.Add(1)
	}
	write, done = m.writeContext()
	_ = m.repo.PutDelivery(write, domain.Delivery{RunID: runID, Kind: "schedule", Segment: 0, State: state, MessageID: messageID, ErrorCode: code})
	_ = m.repo.SetRunDelivery(write, runID, state)
	done()
}
