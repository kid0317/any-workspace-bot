// Package worker owns product scheduling, independently of the Agent engine.
package worker

import (
	"context"
	"errors"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/attachment"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/output"
)

var ErrClosed = errors.New("worker_closed")
var ErrInvalidInput = errors.New("invalid_input_identity")

type Repository interface {
	Ingest(context.Context, domain.Input) (domain.Input, bool, error)
	FreezeGroupHistory(context.Context, domain.Input) (*domain.GroupHistory, error)
	SetInputState(context.Context, []string, string, string) error
	FinishCommand(context.Context, string, domain.CommandResult) error
	CreateRun(context.Context, domain.Run) error
	QueueScheduledClaim(context.Context, string, string) error
	CreateScheduledRun(context.Context, domain.Run, string, string) error
	FinishScheduledClaim(context.Context, string, string, string, string) error
	StartRun(context.Context, string) error
	FinishRun(context.Context, string, string, string, string) error
	FinishScriptRun(context.Context, string, string, string, string, domain.ScriptResult) error
	FinishRunResult(context.Context, domain.Run) error
	BindNativeSession(context.Context, domain.Session) error
	SetRunExecution(context.Context, string, domain.NativeExecution) error
	PrepareNativeRun(context.Context, string, domain.NativeExecution) error
	ChannelControl(context.Context, string) (string, error)
	SetChannelControl(context.Context, string, string, string) error
	SetRunDelivery(context.Context, string, string) error
	PutDelivery(context.Context, domain.Delivery) error
	ClaimDelivery(context.Context, string, string, int) (bool, error)
	RecentRun(context.Context, string) (*domain.Run, error)
	ActiveSession(context.Context, string) (*domain.Session, error)
}

type Conversations interface {
	Ensure(context.Context, domain.App, string) (domain.Session, *domain.Turn, error)
	NewDetached(context.Context, domain.App, string) (domain.Session, error)
	FinishDetached(context.Context, domain.Session) error
	Reset(context.Context, string) error
}

type Options struct {
	RunLogDirectory                                                   string
	Secrets                                                           func() []string
	ResolveApp                                                        func(context.Context, domain.App, domain.Input) (domain.App, error)
	HostInstructions                                                  func(domain.App, domain.Input) string
	Speech                                                            output.Synthesizer
	VoiceTimeout                                                      time.Duration
	SegmentDelay                                                      time.Duration
	RestartNotice                                                     func(context.Context, string) (string, error)
	Inputs                                                            InputPreparer
	ToolFactory                                                       func(context.Context, domain.App, domain.Session, domain.Run, []domain.Input) (RunTools, error)
	Scripts                                                           ScriptRunner
	MaxWorkers, QueueLimit                                            int
	RunTimeout, IdleTimeout, UpdateInterval, SendTimeout, StopTimeout time.Duration
}

type ScriptRunner interface {
	Run(context.Context, domain.ScheduledInvocation) (domain.ScriptResult, error)
}

type InputPreparer interface {
	Prepare(context.Context, domain.App, domain.Input) (domain.Input, error)
	Discard(context.Context, []domain.Input, string) error
}

type RunTools interface {
	enginegateway.ToolBroker
	Close(context.Context) error
}

type Stats struct {
	P2P            uint64 `json:"p2p"`
	Group          uint64 `json:"group"`
	Accepted       uint64 `json:"accepted"`
	Duplicate      uint64 `json:"duplicate"`
	Rejected       uint64 `json:"rejected"`
	DeliveryFailed uint64 `json:"delivery_failed"`
	ActiveWorkers  int    `json:"active_workers"`
	Running        int    `json:"running"`
	Queued         int    `json:"queued"`
	Stopping       int    `json:"stopping"`
}

type Manager struct {
	maintenance                                               bool
	accepting                                                 int
	repo                                                      Repository
	conversations                                             Conversations
	engine                                                    enginegateway.Engine
	clients                                                   func(domain.App) output.Client
	options                                                   Options
	logger                                                    *slog.Logger
	ctx                                                       context.Context
	cancel                                                    context.CancelFunc
	mu                                                        sync.Mutex
	closed                                                    bool
	workers                                                   map[string]*channelWorker
	p2p, group, accepted, duplicate, rejected, deliveryFailed atomic.Uint64
}

type control struct {
	input     domain.Input
	wasActive bool
}

type channelWorker struct {
	m               *Manager
	app             domain.App
	id, chatID      string
	client          output.Client
	mu              sync.Mutex
	queue           []domain.Input
	barrier, active bool
	startedAt       time.Time
	wake            chan struct{}
	controls        chan domain.Input
	stop, done      chan struct{}
	pending         []control // owner only
	controlError    bool
	blocked         atomic.Bool
}

func New(repo Repository, conversations Conversations, engine enginegateway.Engine, clients func(domain.App) output.Client, options Options, logger *slog.Logger) *Manager {
	if options.MaxWorkers <= 0 {
		options.MaxWorkers = 20
	}
	if options.QueueLimit <= 0 {
		options.QueueLimit = 64
	}
	if options.RunTimeout <= 0 {
		options.RunTimeout = domain.DefaultLongTaskTimeout
	}
	if options.IdleTimeout <= 0 {
		options.IdleTimeout = 30 * time.Minute
	}
	if options.UpdateInterval <= 0 {
		options.UpdateInterval = time.Second
	}
	if options.SendTimeout <= 0 {
		options.SendTimeout = 10 * time.Second
	}
	if options.VoiceTimeout <= 0 {
		options.VoiceTimeout = 90 * time.Second
	}
	if options.StopTimeout <= 0 {
		options.StopTimeout = 10 * time.Second
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{repo: repo, conversations: conversations, engine: engine, clients: clients, options: options, logger: logger, ctx: ctx, cancel: cancel, workers: map[string]*channelWorker{}}
}

func (m *Manager) Accept(ctx context.Context, app domain.App, in domain.Input) error {
	if !app.Enabled || app.ID == "" || (in.AppID != "" && in.AppID != app.ID) || in.ChatID == "" || in.SenderID == "" || in.MessageID == "" || (in.ChatType != "p2p" && in.ChatType != "group") {
		return ErrInvalidInput
	}
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}
	in.AppID = app.ID
	if !m.beginAdmission() {
		return ErrRestarting
	}
	defer m.endAdmission()
	if in.Kind == "" {
		in.Kind = "text"
	}
	in.Passive = in.ChatType == "group" && app.GroupMessageTriggerMode == "mention_only" && !in.Mentioned
	in.MentionHistory = in.ChatType == "group" && app.GroupMessageTriggerMode == "mention_only" && in.Mentioned
	kind := "unsupported"
	if in.Kind == "text" && !in.Passive {
		kind = ClassifyCommand(in.Text)
		if kind != "text" {
			in.Command = kind
		}
	}
	if in.Kind == "file" || in.Kind == "image" || in.Kind == "post" {
		kind = "input"
	}
	in.WorkspaceDir = app.WorkspaceDir
	workspaceError := ""
	if len(in.Attachments) > 0 {
		if canonical, err := enginegateway.CanonicalWorkspace(app.WorkspaceDir); err == nil {
			in.WorkspaceDir = canonical
		} else {
			workspaceError = "workspace_unavailable"
		}
	}
	if in.ChatType == "p2p" {
		m.p2p.Add(1)
	} else {
		m.group.Add(1)
	}
	in, duplicate, err := m.repo.Ingest(ctx, in)
	if err != nil {
		return err
	}
	if duplicate {
		m.duplicate.Add(1)
		m.log("deduplicated", in, "")
		return nil
	}
	m.log("received", in, "")
	if in.Passive {
		m.log("not_triggered", in, "mention_required")
		if archive, ok := m.options.Inputs.(interface {
			Archive(context.Context, domain.App, domain.Input) error
		}); ok && len(in.Attachments) > 0 {
			archiveCtx, cancel := context.WithTimeout(m.ctx, m.options.SendTimeout)
			if err := archive.Archive(archiveCtx, app, in); err != nil {
				m.log("quiet_attachment_failed", in, "attachment_archive_failed")
			}
			cancel()
		}
		return nil
	}
	var profileErr error
	if m.options.ResolveApp != nil {
		app, profileErr = m.options.ResolveApp(ctx, app, in)
	}
	if profileErr != nil && kind != "help" && kind != "status" && kind != "cancel" && kind != "new" {
		m.reject(app, in, "failed", "profile_unavailable", "当前群配置不可用，请检查 Profile；没有切换到其他模型。")
		return nil
	}
	for _, a := range in.Attachments {
		if err := attachment.Admission(app.Profile, a); err != nil {
			m.reject(app, in, "unsupported", err.Error(), attachment.ErrorText(err.Error()))
			return nil
		}
	}
	if workspaceError != "" {
		if m.options.Inputs != nil && m.options.Inputs.Discard(ctx, []domain.Input{in}, workspaceError) != nil {
			m.log("attachment_discard_failed", in, workspaceError)
		}
		m.reject(app, in, "failed", workspaceError, attachment.ErrorText(workspaceError))
		return nil
	}
	switch kind {
	case "help":
		intro := "当前为 Mock 模拟对话。"
		if realApp(app) {
			intro = "当前为真实 Agent 基础对话预览。"
		}
		m.reply(app, in, intro+"命令：/help、/status、/cancel（/stop）、/new。/goal 不在本期功能范围。", "succeeded")
		return nil
	case "status":
		m.reply(app, in, m.status(ctx, app, in), "succeeded")
		return nil
	case "goal":
		m.reject(app, in, "unsupported", "goal_deferred", "/goal 不在本期功能范围，请使用普通文本对话；不会启动额外的持续目标控制器。")
		return nil
	case "invalid":
		m.reject(app, in, "invalid", "invalid_command", "命令或参数无效，请发送 /help 查看用法。")
		return nil
	case "unsupported":
		code, text := "unsupported_message_type", "尚不支持这类消息；请发送文本、文件或支持的图片。"
		if in.ErrorCode != "" {
			code = in.ErrorCode
			text = attachment.ErrorText(code)
		}
		m.reject(app, in, "unsupported", code, text)
		return nil
	}
	if kind == "text" && strings.TrimSpace(in.Text) == "" {
		m.reject(app, in, "invalid", "empty_text", "请发送非空文本。")
		return nil
	}
	if realApp(app) {
		state, err := m.repo.ChannelControl(ctx, in.ChannelID)
		if err != nil {
			return err
		}
		if state != "open" {
			m.reject(app, in, "rejected", "channel_stopping", "会话停止处理中／待核对，请先查看 /status，暂不能执行下一项。")
			return nil
		}
	}
	w, reason := m.lockWorker(app, in)
	if w == nil {
		m.reject(app, in, "rejected", reason, "当前无法受理，请稍后重发。")
		return nil
	}
	if kind == "cancel" || kind == "new" {
		if len(w.controls) >= cap(w.controls) {
			w.mu.Unlock()
			m.reject(app, in, "rejected", "control_queue_full", "控制处理中，请稍后重试。")
			return nil
		}
		if err := m.repo.SetInputState(ctx, []string{in.ID}, "queued", ""); err != nil {
			w.mu.Unlock()
			m.reject(app, in, "failed", "queue_state_persist_failed", "本条消息未排队，请用新消息重发。")
			return err
		}
		w.barrier = true
		w.controls <- in
		w.mu.Unlock()
		m.accepted.Add(1)
		return nil
	}
	if w.barrier {
		w.mu.Unlock()
		m.reject(app, in, "rejected", "channel_stopping", "会话正在停止或重置，请稍后重发。")
		return nil
	}
	if len(w.queue) >= m.options.QueueLimit {
		w.mu.Unlock()
		m.reject(app, in, "rejected", "queue_full", "等待队列已满，请稍后重发。")
		return nil
	}
	// Commit the state before making the input visible to its consumer.
	if err := m.repo.SetInputState(ctx, []string{in.ID}, "queued", ""); err != nil {
		w.mu.Unlock()
		m.reject(app, in, "failed", "queue_state_persist_failed", "本条消息未排队，请用新消息重发。")
		return err
	}
	w.queue = append(w.queue, in)
	select {
	case w.wake <- struct{}{}:
	default:
	}
	w.mu.Unlock()
	m.accepted.Add(1)
	m.log("queued", in, "")
	return nil
}

func (m *Manager) AcceptScheduled(ctx context.Context, app domain.App, invocation domain.ScheduledInvocation) error {
	if !app.Enabled || app.ID == "" || invocation.ID == "" || invocation.TaskID == "" || invocation.ClaimToken == "" || invocation.AppID != app.ID || invocation.ChannelID == "" || invocation.ChatID == "" || (invocation.ChatType != "p2p" && invocation.ChatType != "group") || invocation.OwnerOpenID == "" || (invocation.Kind != "prompt" && invocation.Kind != "script") || strings.TrimSpace(invocation.Payload) == "" {
		return ErrInvalidInput
	}
	workspace, err := enginegateway.CanonicalWorkspace(invocation.WorkspaceDir)
	if err != nil || workspace != invocation.WorkspaceDir {
		return ErrInvalidInput
	}
	if (invocation.Kind == "prompt" && (invocation.Profile.Engine == "" || invocation.Profile.ID == "")) || (invocation.Kind == "script" && strings.TrimSpace(invocation.OSIdentity) == "") {
		return ErrInvalidInput
	}
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return ErrClosed
	}
	copy := invocation
	if !m.beginAdmission() {
		return ErrRestarting
	}
	defer m.endAdmission()
	// The schedule run ID gives the in-memory engine input a stable product
	// identity without fabricating a platform message or persisting it as one.
	in := domain.Input{ID: invocation.ID, AppID: app.ID, ChannelID: invocation.ChannelID, ChatType: invocation.ChatType, ChatID: invocation.ChatID, SenderID: invocation.OwnerOpenID, Text: invocation.Payload, Kind: "scheduled_" + invocation.Kind, WorkspaceDir: workspace, Scheduled: &copy, CreatedAt: invocation.ScheduledFor, ReceivedAt: time.Now().UTC()}
	w, reason := m.lockWorker(app, in)
	if w == nil {
		return fmt.Errorf("scheduled_%s", reason)
	}
	if w.barrier || len(w.queue) >= m.options.QueueLimit {
		w.mu.Unlock()
		return errors.New("scheduled_queue_unavailable")
	}
	if err := m.repo.QueueScheduledClaim(ctx, invocation.ID, invocation.ClaimToken); err != nil {
		w.mu.Unlock()
		return err
	}
	w.queue = append(w.queue, in)
	select {
	case w.wake <- struct{}{}:
	default:
	}
	w.mu.Unlock()
	m.accepted.Add(1)
	m.log("scheduled_queued", in, "")
	return nil
}

// Lock order is manager then channel. Idle retirement uses the same order so
// an accepted request cannot be appended to a worker that has already exited.
func (m *Manager) lockWorker(app domain.App, in domain.Input) (*channelWorker, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, "service_stopping"
	}
	w := m.workers[in.ChannelID]
	if w == nil {
		if len(m.workers) >= m.options.MaxWorkers {
			return nil, "worker_capacity"
		}
		w = &channelWorker{m: m, app: app, id: in.ChannelID, chatID: in.ChatID, client: m.clients(app), wake: make(chan struct{}, 1), controls: make(chan domain.Input, 64), stop: make(chan struct{}), done: make(chan struct{})}
		m.workers[in.ChannelID] = w
		go w.loop()
	}
	w.mu.Lock()
	return w, ""
}

func (m *Manager) Snapshot() Stats {
	s := Stats{P2P: m.p2p.Load(), Group: m.group.Load(), Accepted: m.accepted.Load(), Duplicate: m.duplicate.Load(), Rejected: m.rejected.Load(), DeliveryFailed: m.deliveryFailed.Load()}
	m.mu.Lock()
	defer m.mu.Unlock()
	s.ActiveWorkers = len(m.workers)
	for _, w := range m.workers {
		w.mu.Lock()
		s.Queued += len(w.queue)
		if w.active {
			s.Running++
		}
		if w.barrier {
			s.Stopping++
		}
		w.mu.Unlock()
	}
	return s
}

func (m *Manager) Stop(ctx context.Context) error {
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		for _, w := range m.workers {
			w.mu.Lock()
			w.barrier = true
			w.mu.Unlock()
			close(w.stop)
		}
	}
	workers := make([]*channelWorker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}
	m.mu.Unlock()
	for _, w := range workers {
		select {
		case <-w.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	m.cancel()
	return nil
}

func realApp(app domain.App) bool { return app.Profile.Engine != "" && app.Profile.Engine != "mock" }

func (m *Manager) status(ctx context.Context, app domain.App, in domain.Input) string {
	state := "空闲"
	queued := 0
	elapsed := time.Duration(0)
	m.mu.Lock()
	w := m.workers[in.ChannelID]
	if w != nil {
		w.mu.Lock()
		queued = len(w.queue)
		if w.active {
			state = "执行中"
			elapsed = time.Since(w.startedAt).Round(time.Second)
		}
		if w.barrier {
			state = "停止处理中／待核对"
		}
		w.mu.Unlock()
	}
	m.mu.Unlock()
	text := fmt.Sprintf("当前 Mock 模拟引擎；状态：%s；等待：%d；耗时：%s。token/费用未知。重启前未完成的请求请重新发送，不会自动补跑。", state, queued, elapsed)
	if realApp(app) {
		if control, e := m.repo.ChannelControl(ctx, in.ChannelID); e != nil || control != "open" {
			state = "停止处理中／待核对"
		}
		text = fmt.Sprintf("真实会话；状态：%s；等待：%d；耗时：%s。费用未知。未完成任务不会自动补跑。", state, queued, elapsed)
		text += " 本机执行：完全权限（终端／外目录／联网）。"
		if app.Profile.ReasoningEffort != "" {
			text += " 思考强度：" + app.Profile.ReasoningEffort + "。"
		}
		text += fmt.Sprintf(" 当前有效配置：%s；引擎：%s；供应商：%s；模型：%s。", app.Profile.ID, app.Profile.Engine, app.Profile.Provider, app.Profile.Model)
		kinds := []string{"文字"}
		if app.Profile.SupportsFiles() {
			kinds = append(kinds, "文件")
		}
		if app.Profile.SupportsImages() {
			kinds = append(kinds, "图片（原生）")
		} else {
			kinds = append(kinds, "图片（保存为文件交Agent处理）")
		}
		text += " 当前可接收：" + strings.Join(kinds, "、") + "；语音／视频原生消息暂不接收，普通媒体文件按文件处理。"
		binding, e := m.repo.ActiveSession(ctx, in.ChannelID)
		if e != nil {
			text += " 当前会话读取失败。"
		} else if binding == nil {
			text += " 当前尚无会话绑定。"
		} else {
			if binding.Profile != app.Profile {
				text += fmt.Sprintf(" 旧绑定（引擎：%s；模型：%s），下一轮将按当前配置新建会话。", binding.Profile.Engine, binding.Profile.Model)
			}
			native := binding.NativeID
			if native == "" {
				native = "待首轮返回"
			}
			text += fmt.Sprintf(" 会话状态：%s；原生会话：%s。", binding.State, native)
			if reader, ok := m.repo.(interface {
				SessionUsage(context.Context, string) (domain.SessionUsage, error)
			}); ok {
				if usage, err := reader.SessionUsage(ctx, binding.ID); err == nil {
					counter := func(n *int64) string {
						if n == nil {
							return "未知"
						}
						return fmt.Sprint(*n)
					}
					text += fmt.Sprintf(" 会话累计输入token：%s；输出token：%s；完整Usage：%d/%d条记录（不完整项不估算）。", counter(usage.InputTokens), counter(usage.OutputTokens), usage.CompleteRuns, usage.Runs)
				} else {
					text += " 会话累计Usage读取失败。"
				}
			}
		}
	}
	last, err := m.repo.RecentRun(ctx, in.ChannelID)
	if err != nil {
		return text + " 历史状态读取失败。"
	}
	if last != nil {
		text += fmt.Sprintf(" 最近执行：%s；投递：%s。", last.State, last.DeliveryState)
		if last.Usage != nil && last.Usage.InputTokens != nil && last.Usage.OutputTokens != nil {
			text += fmt.Sprintf(" 输入token：%d；输出token：%d。", *last.Usage.InputTokens, *last.Usage.OutputTokens)
		}
	}
	return text + fmt.Sprintf(" 群触发模式：%s。", app.GroupMessageTriggerMode)
}

func (m *Manager) reply(app domain.App, in domain.Input, text, effect string) {
	ctx, cancel := context.WithTimeout(m.ctx, m.options.SendTimeout)
	defer cancel()
	id, err := m.clients(app).SendText(ctx, in.ChatID, text)
	result := domain.CommandResult{EffectState: effect, ReplyState: "sent", ReplyMessageID: id}
	if err != nil {
		result.ReplyState = deliveryOutcome(err)
		result.ErrorCode = "command_reply_" + result.ReplyState
		m.deliveryFailed.Add(1)
	}
	write, done := m.writeContext()
	defer done()
	if m.repo.FinishCommand(write, in.ID, result) != nil {
		m.log("command_persist_failed", in, "")
	}
	m.log("command_reply", in, result.ErrorCode)
}
func (m *Manager) reject(app domain.App, in domain.Input, state, reason, text string) {
	m.rejected.Add(1)
	ctx, cancel := m.writeContext()
	err := m.repo.SetInputState(ctx, []string{in.ID}, state, reason)
	cancel()
	if err != nil {
		m.log("rejection_persist_failed", in, reason)
	}
	m.reply(app, in, text, "")
	m.log("rejected", in, reason)
}
func (m *Manager) writeContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), m.options.SendTimeout)
}
func (m *Manager) log(event string, in domain.Input, code string) {
	m.logger.Info("worker_event", "event", event, "app_id", in.AppID, "channel_id", in.ChannelID, "message_id", in.MessageID, "error_code", code)
}

func (w *channelWorker) loop() {
	defer close(w.done)
	timer := time.NewTimer(w.m.options.IdleTimeout)
	defer timer.Stop()
	for {
		select {
		case in := <-w.controls:
			w.beginControl(in)
			w.finishControls()
			continue
		case <-w.stop:
			w.discardQueued()
			return
		default:
		}
		if batch := w.nextBatch(); len(batch) > 0 {
			shutdown := w.process(batch)
			w.mu.Lock()
			w.active = false
			w.startedAt = time.Time{}
			w.mu.Unlock()
			w.finishControls()
			if shutdown {
				return
			}
			continue
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(w.m.options.IdleTimeout)
		select {
		case in := <-w.controls:
			w.beginControl(in)
			w.finishControls()
		case <-w.wake:
		case <-w.stop:
			w.discardQueued()
			return
		case <-timer.C:
			w.m.mu.Lock()
			w.mu.Lock()
			idle := len(w.queue) == 0 && !w.active && len(w.controls) == 0 && !w.barrier
			if idle {
				delete(w.m.workers, w.id)
			}
			w.mu.Unlock()
			w.m.mu.Unlock()
			if idle {
				return
			}
		}
	}
}
func (w *channelWorker) nextBatch() []domain.Input {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.barrier || len(w.queue) == 0 {
		return nil
	}
	n := 1
	plain := func(in domain.Input) bool {
		return in.Scheduled == nil && !in.MentionHistory && (in.Kind == "text" || in.Kind == "") && len(in.Attachments) == 0 && !in.HasReferences()
	}
	for plain(w.queue[0]) && n < len(w.queue) && plain(w.queue[n]) && w.queue[n].SenderID == w.queue[0].SenderID {
		n++
	}
	batch := append([]domain.Input(nil), w.queue[:n]...)
	w.queue = w.queue[n:]
	w.active = true
	w.startedAt = time.Now()
	return batch
}
func (w *channelWorker) discardQueued() {
	w.mu.Lock()
	waiting := w.queue
	w.queue = nil
	w.mu.Unlock()
	if len(waiting) == 0 {
		return
	}
	ctx, cancel := w.m.writeContext()
	defer cancel()
	ids := make([]string, 0, len(waiting))
	for _, v := range waiting {
		if v.Scheduled != nil {
			if w.m.repo.FinishScheduledClaim(ctx, v.Scheduled.ID, v.Scheduled.ClaimToken, "cancelled", "cancelled_by_channel_control") != nil {
				w.controlError = true
			}
			continue
		}
		ids = append(ids, v.ID)
	}
	if len(ids) > 0 && w.m.repo.SetInputState(ctx, ids, "cancelled", "control_cancelled") != nil {
		w.controlError = true
	}
	if w.m.options.Inputs != nil && w.m.options.Inputs.Discard(ctx, waiting, "control_cancelled") != nil {
		w.controlError = true
	}
}
func (w *channelWorker) beginControl(in domain.Input) {
	w.mu.Lock()
	w.barrier = true
	wasActive := w.active
	w.mu.Unlock()
	w.discardQueued()
	w.pending = append(w.pending, control{input: in, wasActive: wasActive})
}
func (w *channelWorker) finishControls() {
	for len(w.pending) > 0 {
		c := w.pending[0]
		w.pending = w.pending[1:]
		if w.blocked.Load() {
			w.m.reply(w.app, c.input, "执行或停止结果待核对，保留原会话及屏障，暂不能执行下一项。", "failed")
			continue
		}
		text := "当前无任务，等待队列已清空。"
		effect := "succeeded"
		if c.wasActive {
			text = "当前任务已停止，等待队列已清空。"
		}
		if c.input.Command == "new" {
			ctx, cancel := w.m.writeContext()
			err := w.m.conversations.Reset(ctx, w.id)
			cancel()
			if err != nil {
				effect = "failed"
				text = "新会话重置失败，保留原会话，请重试。"
			} else {
				text = "已开始新会话；下一条消息将创建新的上下文。"
			}
		}
		if w.controlError {
			effect = "failed"
			text = "任务已停止，但排队状态保存失败，请重试。"
		}
		w.m.reply(w.app, c.input, text, effect)
	}
	w.mu.Lock()
	if len(w.controls) == 0 && !w.blocked.Load() {
		if realApp(w.app) {
			ctx, cancel := w.m.writeContext()
			err := w.m.repo.SetChannelControl(ctx, w.id, "", "open")
			cancel()
			if err != nil {
				w.blocked.Store(true)
				w.mu.Unlock()
				return
			}
		}
		w.barrier = false
		w.controlError = false
	}
	w.mu.Unlock()
}

func deliveryOutcome(err error) string {
	if errors.Is(err, output.ErrUnknown) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "unknown"
	}
	return "failed"
}
