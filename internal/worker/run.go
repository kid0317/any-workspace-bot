package worker

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/output"
)

type sendCompletion struct {
	operation, id, card string
	stage               string
	segment             int
	err                 error
}

func runID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("random identity unavailable")
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (w *channelWorker) process(batch []domain.Input) bool {
	m := w.m
	ctx, cancelRun := context.WithTimeout(m.ctx, m.options.RunTimeout)
	defer cancelRun()
	scheduled := batch[0].Scheduled
	if scheduled != nil && scheduled.Kind == "script" {
		return w.processScript(ctx, cancelRun, *scheduled)
	}
	app := w.app
	if scheduled == nil && m.options.ResolveApp != nil {
		resolved, err := m.options.ResolveApp(ctx, app, batch[0])
		if err != nil {
			w.failBeforeRun(batch, "profile_unavailable")
			return false
		}
		app = resolved
	}
	if scheduled != nil {
		app.WorkspaceDir = scheduled.WorkspaceDir
		app.Profile = scheduled.Profile
	}
	runDeadline := ctx.Done()
	ids := make([]string, 0, len(batch))
	if scheduled == nil {
		for _, in := range batch {
			ids = append(ids, in.ID)
		}
	}
	if len(batch[0].Attachments) > 0 || batch[0].HasReferences() || batch[0].MentionHistory {
		prepared, shutdown, ok := w.prepareInput(ctx, cancelRun, app, batch[0])
		if !ok {
			return shutdown
		}
		batch[0] = prepared
	}
	w.mu.Lock()
	stopping := w.barrier
	w.mu.Unlock()
	if stopping || ctx.Err() != nil {
		if scheduled != nil {
			write, done := m.writeContext()
			_ = m.repo.FinishScheduledClaim(write, scheduled.ID, scheduled.ClaimToken, "cancelled", "cancelled_by_channel_control")
			done()
			return false
		}
		for _, in := range batch {
			m.reject(app, in, "cancelled", "control_cancelled", "任务已取消，未提交模型。")
		}
		return false
	}
	var session domain.Session
	var previous *domain.Turn
	var err error
	if scheduled != nil {
		session, err = m.conversations.NewDetached(ctx, app, w.id)
	} else {
		session, previous, err = m.conversations.Ensure(ctx, app, w.id)
	}
	if err != nil {
		if scheduled != nil {
			write, done := m.writeContext()
			_ = m.repo.FinishScheduledClaim(write, scheduled.ID, scheduled.ClaimToken, "failed", "session_unavailable")
			done()
			return false
		}
		w.failBeforeRun(batch, "session_unavailable")
		return false
	}
	run := domain.Run{ID: runID(), SessionID: session.ID, ChannelID: w.id, AppID: app.ID, Profile: session.Profile, MessageIDs: ids, State: "queued", Kind: "interactive"}
	run.GroupHistory = batch[0].GroupHistory
	if scheduled != nil {
		run.ScheduledRunID, run.ClaimToken, run.Kind, run.Silent = scheduled.ID, scheduled.ClaimToken, "schedule_prompt", scheduled.Silent
		err = m.repo.CreateScheduledRun(ctx, run, scheduled.ID, scheduled.ClaimToken)
	} else {
		err = m.repo.CreateRun(ctx, run)
	}
	if err != nil {
		if scheduled != nil {
			_ = m.conversations.FinishDetached(ctx, session)
			write, done := m.writeContext()
			_ = m.repo.FinishScheduledClaim(write, scheduled.ID, scheduled.ClaimToken, "failed", "run_persist_failed")
			done()
			return false
		}
		w.failBeforeRun(batch, "run_persist_failed")
		return false
	}
	input := enginegateway.RunInput{RunID: run.ID, Messages: batch, PreviousTurn: previous}
	journal, closeJournal := m.journal(run.ID)
	defer closeJournal()
	journal("run", run)
	if m.options.HostInstructions != nil {
		input.HostInstructions = m.options.HostInstructions(app, batch[0])
	}
	if realApp(app) {
		input.Prepared = func(execution domain.NativeExecution) error {
			w.mu.Lock()
			stopping := w.barrier
			w.mu.Unlock()
			if stopping {
				return context.Canceled
			}
			write, done := m.writeContext()
			defer done()
			return m.repo.PrepareNativeRun(write, run.ID, execution)
		}
	}
	var runTools RunTools
	var startErr error
	if m.options.ToolFactory != nil {
		runTools, startErr = m.options.ToolFactory(ctx, app, session, run, batch)
		input.Tools = runTools
	}
	var handle enginegateway.RunHandle
	if startErr == nil {
		handle, startErr = m.engine.Run(ctx, session, input)
	}
	var events <-chan enginegateway.Event
	var completed <-chan error
	terminal := enginegateway.Terminal{}
	exited, eventsEnded, terminalSeen, finalSeen := false, false, false, false
	detachedClosed := false
	final, progress, protocolError := "", "", ""
	var publicProgress output.PublicProgress
	previewItem := ""
	if startErr != nil {
		terminal = enginegateway.Terminal{State: "failed", ErrorCode: "engine_start_failed"}
		if errors.Is(startErr, context.Canceled) {
			terminal.State = "cancelled"
			terminal.ErrorCode = "cancelled_before_native_start"
		}
		var failure *enginegateway.StartFailure
		if errors.As(startErr, &failure) {
			terminal.State = "needs_review"
			terminal.ErrorCode = failure.Code
			terminal.Execution = failure.Execution
		}
		exited = true
		eventsEnded = true
		terminalSeen = true
	} else {
		events = handle.Events()
		done := make(chan error, 1)
		completed = done
		go func() { _, err := handle.WaitTerminal(context.Background()); done <- err }()
	}
	var sendDone <-chan sendCompletion
	var sendCancel context.CancelFunc
	var stopTimer *time.Timer
	var stopDeadline <-chan time.Time
	stopCh := w.stop
	shutdown, cancelRequested, persisted := false, false, false
	cardID, lastCard, outputFailure := "", "", ""
	cardAttempted, outputComplete, segmentsPrepared := false, false, false
	var segments []output.ReplyPart
	partsReply, bodyPhase, voiceFailed := false, false, false
	cardRejected := false
	cardFailure := ""
	var parsedReply []output.ReplyPart
	nextSegment := 0
	var segmentPause <-chan time.Time
	notice := false
	ticker := time.NewTicker(m.options.UpdateInterval)
	defer ticker.Stop()
	lastPatch := time.Time{}
	lastSeq := uint64(0)
	stopRequested := func() {
		cancelRequested = true
		if realApp(app) {
			write, done := m.writeContext()
			if m.repo.SetChannelControl(write, w.id, run.ID, "stopping") != nil {
				w.controlError = true
			}
			done()
		}
		cancelRun()
		if handle != nil {
			interrupt, cancel := context.WithTimeout(context.Background(), m.options.StopTimeout)
			_ = m.engine.Interrupt(interrupt, handle)
			cancel()
		}
		if sendCancel != nil {
			sendCancel()
		}
		if stopTimer == nil {
			stopTimer = time.NewTimer(m.options.StopTimeout)
			stopDeadline = stopTimer.C
		}
	}
	defer func() {
		if stopTimer != nil {
			stopTimer.Stop()
		}
		if sendCancel != nil {
			sendCancel()
		}
	}()
	setDelivery := func(state string) {
		write, done := m.writeContext()
		defer done()
		if m.repo.SetRunDelivery(write, run.ID, state) != nil {
			m.logger.Error("delivery_summary_failed", "run_id", run.ID)
		}
		if state == "failed" || state == "unknown" {
			m.deliveryFailed.Add(1)
		}
	}
	put := func(slot domain.Delivery) bool {
		write, done := m.writeContext()
		defer done()
		if m.repo.PutDelivery(write, slot) != nil {
			outputFailure = "failed"
			return false
		}
		return true
	}
	kindFor := func(operation string) string {
		if operation == "voice" || operation == "reply_text" || operation == "text_fallback" || operation == "post" || operation == "reply_fallback" {
			return operation
		}
		if operation != "text" {
			return "work"
		}
		if scheduled != nil {
			return "schedule"
		}
		if notice {
			return "notice"
		}
		return "companion"
	}
	operationFor := func(part output.ReplyPart) string {
		if part.Kind == "voice" || part.Kind == "text_fallback" || part.Kind == "post" || part.Kind == "reply_fallback" {
			return part.Kind
		}
		if !partsReply {
			return "text"
		}
		return "reply_text"
	}
	startSend := func(operation, body string, segment int) bool {
		kind := kindFor(operation)
		if operation != "patch" {
			if operation == "create" && !put(domain.Delivery{RunID: run.ID, Kind: kind, Segment: segment, State: "pending"}) {
				return false
			}
			write, done := m.writeContext()
			claimed, e := m.repo.ClaimDelivery(write, run.ID, kind, segment)
			done()
			if e != nil || !claimed {
				outputFailure = "failed"
				return false
			}
		}
		budget := m.options.SendTimeout
		if operation == "voice" {
			budget = m.options.VoiceTimeout
		}
		sendCtx, cancel := context.WithTimeout(m.ctx, budget)
		sendCancel = cancel
		result := make(chan sendCompletion, 1)
		sendDone = result
		go func() {
			v := sendCompletion{operation: operation, segment: segment, card: body}
			switch operation {
			case "create":
				v.id, v.err = w.client.CreateCard(sendCtx, w.chatID, body)
			case "patch":
				v.id = cardID
				v.err = w.client.PatchCard(sendCtx, cardID, body)
			case "text", "reply_text", "text_fallback", "reply_fallback":
				v.id, v.err = w.client.SendText(sendCtx, w.chatID, body)
			case "post":
				if sender, ok := w.client.(output.RichSender); ok {
					v.id, v.err = sender.SendPost(sendCtx, w.chatID, body)
				} else {
					v.err = errors.New("rich_sender_unavailable")
				}
			case "voice":
				v.stage = "synthesis"
				sender, ok := w.client.(output.AudioSender)
				if m.options.Speech == nil || !ok {
					v.err = errors.New("speech_not_configured")
					break
				}
				audio, err := m.options.Speech.Synthesize(sendCtx, body)
				if err != nil {
					v.err = err
					break
				}
				m.logger.Info("speech_synthesized", "run_id", run.ID, "segment", segment, "provider", audio.Provider, "voice", audio.Voice, "text_sha256", audio.TextHash, "audio_sha256", audio.Hash, "duration_ms", audio.DurationMS)
				v.stage = "delivery"
				var key string
				v.id, key, v.err = sender.SendAudio(sendCtx, w.chatID, audio)
				if v.err != nil && key == "" {
					v.stage = "upload"
				}
				m.logger.Info("speech_upload_result", "run_id", run.ID, "segment", segment, "file_key", key, "message_id", v.id)
			}
			result <- v
		}()
		return true
	}
	for {
		// A completion notification can arrive before buffered final/terminal
		// events. Both the event stream and actual execution must finish first.
		if exited && eventsEnded && !persisted {
			if runTools != nil {
				drain, cancel := context.WithTimeout(context.Background(), m.options.StopTimeout)
				if err := runTools.Close(drain); err != nil {
					terminal.State = "needs_review"
					terminal.ErrorCode = "tool_cleanup_unconfirmed"
					terminalSeen = true
				}
				cancel()
			}
			if !terminalSeen {
				terminal = enginegateway.Terminal{State: "failed", ErrorCode: "engine_protocol_failed"}
			}
			if terminal.State == "succeeded" && !finalSeen {
				protocolError = "missing_final"
			}
			if protocolError != "" {
				terminal.Execution.ProtocolError = protocolError
				if terminal.State == "needs_review" || terminal.Execution.CleanupState == "unconfirmed" {
					terminal.State = "needs_review"
					if terminal.ErrorCode == "" {
						terminal.ErrorCode = protocolError
					}
				} else {
					terminal.State = "failed"
					terminal.ErrorCode = protocolError
				}
			}
			if terminal.State == "succeeded" && realApp(app) && session.NativeID == "" {
				terminal.State = "needs_review"
				terminal.ErrorCode = "native_session_not_persisted"
			}
			if terminal.State != "succeeded" && terminal.State != "cancelled" && terminal.State != "failed" && terminal.State != "interrupted" && terminal.State != "needs_review" {
				terminal.State = "failed"
				terminal.ErrorCode = "invalid_terminal"
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && terminal.State != "needs_review" && terminal.Execution.NativeState != "unknown" {
				terminal.State = "failed"
				terminal.ErrorCode = "run_timeout"
				final = "任务已达到配置的执行时限，已停止。"
			}
			var err error
			if scheduled != nil && !detachedClosed {
				closeCtx, closeCancel := m.writeContext()
				if closeErr := m.conversations.FinishDetached(closeCtx, session); closeErr != nil {
					terminal.State = "needs_review"
					terminal.ErrorCode = "detached_session_close_unconfirmed"
				}
				closeCancel()
				detachedClosed = true
			}
			if terminal.State == "succeeded" && m.options.RestartNotice != nil {
				noticeCtx, stopNotice := m.writeContext()
				notice, noticeErr := m.options.RestartNotice(noticeCtx, run.ID)
				stopNotice()
				if noticeErr != nil {
					m.logger.Error("restart_notice_unavailable", "run_id", run.ID)
				} else if notice != "" {
					final += "\n\n" + notice
				}
			}
			run.State, run.FinalText, run.ErrorCode, run.Usage, run.Execution = terminal.State, final, terminal.ErrorCode, terminal.Usage, terminal.Execution
			if terminal.State == "succeeded" && !(scheduled != nil && scheduled.Silent) {
				var formatErr error
				parsedReply, partsReply, formatErr = output.PrepareReply(final)
				if app.WorkspaceMode == "companion" {
					parsedReply, partsReply, formatErr = output.PrepareCompanion(final)
				}
				if formatErr != nil {
					voiceFailed = true
					parsedReply = output.PlainParts(output.FormatFallback(final), "reply_fallback")
				}
				if len(parsedReply) == 0 {
					// Keep the immutable Run final empty; deliver an explicit notice.
					final = "任务已完成，但模型未返回正文。可补充要求后重试。"
					parsedReply = []output.ReplyPart{{Kind: "text", Text: final}}
					partsReply = true
				}
			}
			write, done := m.writeContext()
			if realApp(app) {
				err = m.repo.FinishRunResult(write, run)
			} else {
				err = m.repo.FinishRun(write, run.ID, terminal.State, final, terminal.ErrorCode)
			}
			if terminal.State == "needs_review" {
				w.blocked.Store(true)
				_ = m.repo.SetChannelControl(write, w.id, run.ID, "needs_review")
				w.mu.Lock()
				w.barrier = true
				w.mu.Unlock()
			}
			done()
			if err != nil {
				outputFailure = "failed"
				terminal.State = "failed"
				terminal.ErrorCode = "run_terminal_persist_failed"
				if realApp(app) {
					terminal.State = "needs_review"
					w.blocked.Store(true)
					w.mu.Lock()
					w.barrier = true
					w.mu.Unlock()
					write, done := m.writeContext()
					_ = m.repo.SetChannelControl(write, w.id, run.ID, "needs_review")
					done()
				}
			}
			run.State, run.ErrorCode = terminal.State, terminal.ErrorCode
			journal("terminal", run)
			persisted = true
			m.logger.Info("run_terminal", "event", "run_terminal", "run_id", run.ID, "app_id", app.ID, "channel_id", w.id, "state", terminal.State, "error_code", terminal.ErrorCode)
		}
		if app.WorkspaceMode == "work" && scheduled == nil && !bodyPhase {
			state := "running"
			if persisted {
				state = terminal.State
			}
			desired := output.RenderTaskCard(progress, final, state, !realApp(app))
			if !cardAttempted {
				cardAttempted = true
				if !startSend("create", desired, 0) {
					outputComplete = true
				}
			}
			if outputFailure != "" && sendDone == nil {
				outputComplete = true
			}
			if cardID != "" && sendDone == nil && outputFailure == "" {
				if desired != lastCard && (persisted || time.Since(lastPatch) >= m.options.UpdateInterval) {
					lastPatch = time.Now()
					_ = startSend("patch", desired, 0)
				} else if persisted && desired == lastCard {
					outputComplete = true
				}
			}
			if persisted && (partsReply || cardRejected) && outputComplete && sendDone == nil {
				bodyPhase = true
				cardFailure = outputFailure
				outputFailure = ""
				outputComplete = false
				if cardRejected {
					cardFailure = ""
					if terminal.State == "succeeded" {
						if partsReply {
							parsedReply = append(output.PlainParts("进度卡片不可用，正文在下方消息中。", "reply_fallback"), parsedReply...)
						} else {
							parsedReply = output.PlainParts("卡片不可用，以下以文字返回：\n"+output.Clean(final), "reply_fallback")
						}
					}
					partsReply = true
				}
			}
		} else if persisted && scheduled != nil && scheduled.Silent {
			outputComplete = true
			setDelivery("skipped_silent")
			return shutdown
		} else if persisted {
			if !segmentsPrepared {
				segmentsPrepared = true
				if terminal.State == "succeeded" && !cancelRequested {
					segments = parsedReply
				} else if len(w.pending) == 0 && !shutdown {
					notice = true
					if terminal.State == "cancelled" {
						segments = []output.ReplyPart{{Kind: "text", Text: "任务已取消。"}}
					} else {
						segments = []output.ReplyPart{{Kind: "text", Text: "任务执行失败，请重试。"}}
					}
				}
				for i := range segments {
					kind := kindFor(operationFor(segments[i]))
					if !put(domain.Delivery{RunID: run.ID, Kind: kind, Segment: i, State: "pending"}) {
						break
					}
				}
			}
			if (cancelRequested && !notice || outputFailure != "") && sendDone == nil {
				for i := nextSegment; i < len(segments); i++ {
					kind := kindFor(operationFor(segments[i]))
					put(domain.Delivery{RunID: run.ID, Kind: kind, Segment: i, State: "cancelled"})
				}
				outputComplete = true
			}
			if outputFailure != "" && sendDone == nil {
				outputComplete = true
			}
			if !outputComplete && sendDone == nil {
				if nextSegment >= len(segments) {
					outputComplete = true
				} else if segmentPause != nil {
				} else if !startSend(operationFor(segments[nextSegment]), segments[nextSegment].Text, nextSegment) {
					outputComplete = true
				}
			}
		}
		if persisted && outputComplete && sendDone == nil {
			state := "sent"
			if outputFailure != "" {
				state = outputFailure
			} else if cardFailure != "" {
				state = cardFailure
			} else if cancelRequested && (partsReply || app.WorkspaceMode != "work" || scheduled != nil) {
				state = "cancelled"
			} else if (partsReply || app.WorkspaceMode != "work" || scheduled != nil) && len(segments) == 0 {
				state = "empty_output"
			}
			if voiceFailed && state == "sent" {
				state = "failed"
			}
			setDelivery(state)
			return shutdown
		}
		select {
		case in := <-w.controls:
			w.beginControl(in)
			stopRequested()
		case <-stopCh:
			shutdown = true
			stopCh = nil
			w.discardQueued()
			stopRequested()
		case <-runDeadline:
			// Disable this select case after cancellation; still wait for the
			// engine's independent completion acknowledgement.
			runDeadline = nil
			if !cancelRequested {
				w.mu.Lock()
				w.barrier = true
				w.mu.Unlock()
				stopRequested()
			}
		case <-stopDeadline:
			stopDeadline = nil
			if realApp(app) {
				write, done := m.writeContext()
				_ = m.repo.SetChannelControl(write, w.id, run.ID, "needs_review")
				done()
			}
			for _, c := range w.pending {
				m.reply(app, c.input, "停止处理中／待核对，暂不能执行下一项。", "")
			}
		case <-ticker.C:
		case <-segmentPause:
			segmentPause = nil
		case waitErr := <-completed:
			completed = nil
			if waitErr == nil {
				exited = true
			} else {
				protocolError = "engine_stop_unconfirmed"
				w.mu.Lock()
				w.barrier = true
				w.mu.Unlock()
				stopRequested()
			}
		case event, ok := <-events:
			if !ok {
				events = nil
				eventsEnded = true
				continue
			}
			if terminalSeen {
				continue
			}
			if event.Ref.RunID != run.ID || event.Ref.SessionID != session.ID || event.Ref.AppID != app.ID || event.Ref.ChannelID != w.id || event.Ref.PoolID != handle.Ref().PoolID || event.Ref.ProcessGeneration != handle.Ref().ProcessGeneration || event.Seq <= lastSeq {
				protocolError = "engine_event_identity"
				stopRequested()
				continue
			}
			lastSeq = event.Seq
			journal("event", event)
			switch event.Type {
			case "session_ready":
				if event.NativeID == "" || (session.NativeID != "" && session.NativeID != event.NativeID) || event.StateStoreRef != session.StateStoreRef {
					protocolError = "native_session_mismatch"
					stopRequested()
					continue
				}
				session.NativeID = event.NativeID
				session.State = "active"
				write, done := m.writeContext()
				err := m.repo.BindNativeSession(write, session)
				done()
				if err != nil {
					session.NativeID = ""
					protocolError = "native_session_persist_failed"
					stopRequested()
				}
			case "run_started":
				write, done := m.writeContext()
				err := m.repo.StartRun(write, run.ID)
				done()
				if err != nil {
					protocolError = "run_started_persist_failed"
					stopRequested()
				}
				if realApp(app) {
					write, done := m.writeContext()
					err := m.repo.SetRunExecution(write, run.ID, domain.NativeExecution{NativeID: session.NativeID, PoolID: handle.Ref().PoolID, ProcessGeneration: handle.Ref().ProcessGeneration, PID: handle.Ref().PID, NativeState: "running"})
					done()
					if err != nil {
						protocolError = "native_execution_persist_failed"
						stopRequested()
					}
				}
			case "delta":
				final += event.Text
			case "message":
				if event.Phase == "commentary" {
					if previewItem == event.ItemID {
						final = ""
					}
					publicProgress.Message(event.ItemID, event.Text)
					progress = publicProgress.Text()
				} else {
					final = event.Text
					previewItem = event.ItemID
				}
			case "progress":
				publicProgress.Append(event.Text)
				progress = publicProgress.Text()
			case "final":
				final = event.Text
				finalSeen = true
			case "terminal":
				if event.Terminal == nil {
					protocolError = "missing_terminal_payload"
				} else {
					terminal = *event.Terminal
					terminalSeen = true
				}
			}
		case sent := <-sendDone:
			sendDone = nil
			if sendCancel != nil {
				sendCancel()
				sendCancel = nil
			}
			state := "sent"
			code := ""
			if sent.err == nil && sent.operation != "patch" && sent.id == "" {
				sent.err = output.ErrUnknown
			}
			if sent.err != nil {
				state = deliveryOutcome(sent.err)
				if sent.stage == "synthesis" || sent.stage == "upload" {
					state = "failed"
					if cancelRequested || ctx.Err() != nil {
						state = "cancelled"
					}
				}
				code = "delivery_" + state
				if state != "cancelled" {
					outputFailure = state
				}
				if (sent.operation == "create" || sent.operation == "patch") && state == "failed" && !cancelRequested && ctx.Err() == nil {
					cardRejected = true
				}
			}
			kind := kindFor(sent.operation)
			if sent.operation == "patch" {
				// The card still exists even when refreshing it is uncertain.
				if sent.err != nil {
					code = "work_patch_" + state
				}
				put(domain.Delivery{RunID: run.ID, Kind: kind, Segment: 0, State: "sent", MessageID: cardID, ErrorCode: code})
			} else {
				put(domain.Delivery{RunID: run.ID, Kind: kind, Segment: sent.segment, State: state, MessageID: sent.id, ErrorCode: code})
			}
			if sent.operation == "post" && sent.err != nil && state != "unknown" && !cancelRequested && ctx.Err() == nil {
				outputFailure = ""
				segments[sent.segment].Kind = "reply_fallback"
				put(domain.Delivery{RunID: run.ID, Kind: "reply_fallback", Segment: sent.segment, State: "pending"})
			} else if sent.operation == "voice" && sent.err != nil && state != "unknown" && !cancelRequested && ctx.Err() == nil {
				voiceFailed = true
				outputFailure = ""
				segments[sent.segment] = output.ReplyPart{Kind: "text_fallback", Text: "语音生成或发送失败，本段以文字返回；后续内容未发送。\n" + segments[sent.segment].Text}
				put(domain.Delivery{RunID: run.ID, Kind: "text_fallback", Segment: sent.segment, State: "pending"})
			} else if sent.operation == "text" || sent.operation == "voice" || sent.operation == "reply_text" || sent.operation == "text_fallback" || sent.operation == "post" || sent.operation == "reply_fallback" {
				nextSegment++
				if app.WorkspaceMode == "companion" && m.options.SegmentDelay > 0 {
					segmentPause = time.After(m.options.SegmentDelay)
				}
				if sent.operation == "text_fallback" && sent.err == nil {
					voiceFailed = true
					outputFailure = "failed"
				}
			}
			if sent.err == nil {
				switch sent.operation {
				case "create":
					cardID = sent.id
					lastCard = sent.card
				case "patch":
					lastCard = sent.card
				}
			}
			m.logger.Info("delivery_result", "event", "delivery_result", "run_id", run.ID, "app_id", app.ID, "channel_id", w.id, "kind", kind, "segment", sent.segment, "state", state)
		}
	}
}

func (w *channelWorker) failBeforeRun(batch []domain.Input, code string) {
	ids := make([]string, len(batch))
	for i, in := range batch {
		ids[i] = in.ID
	}
	write, done := w.m.writeContext()
	err := w.m.repo.SetInputState(write, ids, "failed", code)
	done()
	if err != nil {
		w.m.logger.Error("input_failure_persist_failed", "channel_id", w.id)
	}
	w.m.reply(w.app, batch[0], "会话或任务启动失败，请重试；原会话已保留。", "")
}
