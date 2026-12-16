// Package codex adapts official App Server threads and turns to product runs.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/adapters/runner"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type pool struct {
	initialized bool
	key         string
	client      *runner.Client
	profile     domain.Profile
	generation  string
	mu          sync.Mutex
	runs        map[string]*nativeRun
}
type Adapter struct {
	NativeRequestTimeout time.Duration
	ModelRequestTimeout  time.Duration
	known                func() []string
	mu                   sync.Mutex
	pools                map[string]*pool
	secret               func(domain.Profile) (string, error)
}

func New(secret func(domain.Profile) (string, error), known ...func() []string) *Adapter {
	a := &Adapter{pools: map[string]*pool{}, secret: secret}
	if len(known) > 0 {
		a.known = known[0]
	}
	return a
}
func (a *Adapter) Ready(ctx context.Context, p domain.Profile) (enginegateway.Capabilities, error) {
	_, err := a.ensure(ctx, p)
	return enginegateway.Capabilities{Resume: true, Interrupt: true, Progress: true, Usage: true, Files: p.SupportsFiles(), NativeImages: p.SupportsImages()}, err
}
func (a *Adapter) ensure(ctx context.Context, p domain.Profile) (*pool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if current := a.pools[p.ID]; current != nil && current.initialized && current.client.Alive() {
		return current, nil
	}
	if previous := a.pools[p.ID]; previous != nil {
		if !previous.client.Close(ctx) {
			return nil, errors.New("previous_native_cleanup_unconfirmed")
		}
	}
	if err := runner.VerifyRuntime(p); err != nil {
		return nil, err
	}
	versionCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	versionCmd := exec.CommandContext(versionCtx, p.RuntimeExecutable, "--version")
	versionCmd.Env = runner.Environment(os.Environ(), map[string]string{"ANYBOT_REMOTE_ADDR": p.RuntimeAddress})
	version, err := versionCmd.Output()
	if err != nil || strings.TrimSpace(string(version)) != "codex-cli "+p.RuntimeVersion {
		return nil, errors.New("runtime_version_mismatch")
	}
	state := p.StateDirectory()
	if os.MkdirAll(state, 0700) != nil {
		return nil, errors.New("state_directory_unavailable")
	}
	quote := func(s string) string { raw, _ := json.Marshal(s); return string(raw) }
	key := ""
	env := map[string]string{"CODEX_HOME": state}
	if p.RuntimeAddress != "" {
		env["ANYBOT_REMOTE_ADDR"] = p.RuntimeAddress
	}
	cmd := []string{p.RuntimeExecutable, "app-server", "--stdio", "-c", "model=" + quote(p.Model), "-c", "analytics.enabled=false", "-c", `web_search="live"`, "-c", "features.multi_agent=true"}
	budget := a.ModelRequestTimeout
	if budget <= 0 {
		budget = domain.DefaultLongTaskTimeout
	}
	if p.AuthMode == "local_login" {
		if info, err := os.Stat(p.AuthStateDir); err != nil || !info.IsDir() {
			return nil, errors.New("native_auth_environment_missing")
		}
		env["CODEX_HOME"] = p.AuthStateDir
		// The pinned CLI rejects overrides of reserved built-in providers.
		// Keep the existing native identity/auth path; its stream idle timeout
		// remains runtime-controlled. The product Run deadline still applies.
		cmd = append(cmd, "-c", `model_provider="openai"`)
	} else {
		var err error
		key, err = a.secret(p)
		if err != nil || key == "" {
			return nil, errors.New("provider_credential_missing")
		}
		env["ANYBOT_PROVIDER_KEY"] = key
		provider := `{name="Any Workspace Bot",base_url=` + quote(strings.TrimRight(p.Endpoint, "/")) + fmt.Sprintf(`,env_key="ANYBOT_PROVIDER_KEY",wire_api="responses",requires_openai_auth=false,request_max_retries=0,stream_max_retries=0,supports_websockets=false,stream_idle_timeout_ms=%d}`, budget.Milliseconds())
		cmd = append(cmd, "-c", "model_provider="+quote(p.CodexProviderName()), "-c", "model_providers."+p.CodexProviderName()+"="+provider)
	}
	client, err := runner.Start(cmd, runner.Environment(os.Environ(), env), state)
	if err != nil {
		return nil, err
	}
	current := &pool{key: key, client: client, profile: p, generation: fmt.Sprintf("%d-%d", client.PID(), time.Now().UnixNano()), runs: map[string]*nativeRun{}}
	a.pools[p.ID] = current
	go current.dispatch()
	initCtx, cancel := context.WithTimeout(ctx, a.requestTimeout())
	defer cancel()
	_, err = client.Call(initCtx, "initialize", map[string]any{"clientInfo": map[string]string{"name": "any-workspace-bot", "version": "s03"}, "capabilities": map[string]bool{"experimentalApi": true}})
	if err == nil {
		err = client.Send(runner.Frame{Method: "initialized", Params: json.RawMessage(`{}`)})
	}
	if err == nil && p.AuthMode == "local_login" {
		var raw json.RawMessage
		raw, err = client.Call(initCtx, "account/read", map[string]any{"refreshToken": false})
		var identity struct {
			Account *struct {
				Type string `json:"type"`
			} `json:"account"`
		}
		if err == nil && (json.Unmarshal(raw, &identity) != nil || identity.Account == nil || identity.Account.Type != "chatgpt") {
			err = errors.New("native_chatgpt_login_required")
		}
	}
	if err != nil {
		cleanup, stop := context.WithTimeout(context.Background(), 4*time.Second)
		clean := client.Close(cleanup)
		stop()
		if !clean {
			return nil, errors.New("native_initialization_cleanup_unconfirmed")
		}
		delete(a.pools, p.ID)
		return nil, err
	}
	current.initialized = true
	return current, nil
}
func (p *pool) dispatch() {
	for f := range p.client.Events() {
		if len(f.ID) > 0 && f.Method != "item/tool/call" {
			_ = p.client.Send(runner.Frame{ID: f.ID, Error: json.RawMessage(`{"code":-32001,"message":"request not permitted"}`)})
			continue
		}
		var v struct {
			ThreadID string `json:"threadId"`
		}
		if json.Unmarshal(f.Params, &v) != nil || v.ThreadID == "" {
			if len(f.ID) > 0 {
				p.toolResponse(f.ID, enginegateway.ToolResult{Text: "tool route unavailable"})
			}
			continue
		}
		p.mu.Lock()
		r := p.runs[v.ThreadID]
		if r != nil {
			select {
			case r.events <- f:
			default:
				go p.client.Close(context.Background())
			}
		}
		p.mu.Unlock()
		if r == nil && len(f.ID) > 0 {
			p.toolResponse(f.ID, enginegateway.ToolResult{Text: "tool route unavailable"})
		}
	}
	p.mu.Lock()
	for _, r := range p.runs {
		close(r.events)
	}
	p.mu.Unlock()
}
func (a *Adapter) session(ctx context.Context, s domain.Session, resume bool) (domain.Session, error) {
	tools, err := toolcatalog.CodexSpecs(s.Profile.ToolCatalog)
	if err != nil {
		return s, err
	}
	p, err := a.ensure(ctx, s.Profile)
	if err != nil {
		return s, err
	}
	provider := s.Profile.CodexProviderName()
	params := map[string]any{"cwd": s.WorkspaceDir, "model": s.Profile.Model, "modelProvider": provider, "approvalPolicy": "never", "sandbox": "danger-full-access"}
	method := "thread/start"
	if resume {
		if s.NativeID == "" {
			return s, errors.New("session_resume_failed")
		}
		method = "thread/resume"
		params["threadId"] = s.NativeID
	} else {
		params["ephemeral"] = false
		params["allowProviderModelFallback"] = false
		if tools == nil {
			tools = []enginegateway.ToolSpec{}
		}
		params["dynamicTools"] = tools
	}
	callCtx, cancel := context.WithTimeout(ctx, a.requestTimeout())
	defer cancel()
	raw, err := p.client.Call(callCtx, method, params)
	if err != nil {
		return s, errors.New("session_native_request_failed")
	}
	var v struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model    string `json:"model"`
		Provider string `json:"modelProvider"`
		CWD      string `json:"cwd"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Thread.ID == "" || v.Model != s.Profile.Model || v.Provider != provider || v.CWD != s.WorkspaceDir || (resume && v.Thread.ID != s.NativeID) {
		return s, errors.New("native_session_mismatch")
	}
	s.NativeID = v.Thread.ID
	s.State = "active"
	s.StateStoreRef = s.Profile.StateDirectory()
	return s, nil
}
func (a *Adapter) Open(ctx context.Context, s domain.Session) (domain.Session, error) {
	return a.session(ctx, s, false)
}
func (a *Adapter) Resume(ctx context.Context, s domain.Session) (domain.Session, error) {
	return a.session(ctx, s, true)
}
func (a *Adapter) CloseSession(context.Context, domain.Session) error { return nil } // no active turn; transcript is retained
func (a *Adapter) Interrupt(_ context.Context, h enginegateway.RunHandle) error {
	native, ok := h.(*enginegateway.Handle)
	if !ok || h.Ref().Engine != "codex" {
		return errors.New("run_handle_mismatch")
	}
	native.RequestStop()
	return nil
}
func (a *Adapter) Close(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	var result error
	for _, p := range a.pools {
		if !p.client.Close(ctx) {
			result = errors.New("native_cleanup_unconfirmed")
		}
	}
	return result
}

func (a *Adapter) Run(ctx context.Context, s domain.Session, input enginegateway.RunInput) (enginegateway.RunHandle, error) {
	if s.Profile.ToolCatalog != "" && s.Profile.ToolCatalog != "none" && input.Tools == nil {
		return nil, errors.New("tool_broker_missing")
	}
	p, err := a.ensure(ctx, s.Profile)
	if err != nil {
		return nil, err
	}
	toolCtx, cancelTools := context.WithCancel(ctx)
	r := &nativeRun{events: make(chan runner.Frame, 256), tools: input.Tools, toolCtx: toolCtx, cancelTools: cancelTools}
	p.mu.Lock()
	if p.runs[s.NativeID] != nil {
		p.mu.Unlock()
		cancelTools()
		return nil, errors.New("native_session_busy")
	}
	p.runs[s.NativeID] = r
	p.mu.Unlock()
	h := enginegateway.NewHandle(enginegateway.RunRef{RunID: input.RunID, SessionID: s.ID, AppID: s.AppID, ChannelID: s.ChannelID, Engine: "codex", PoolID: s.Profile.ID, ProcessGeneration: p.generation, PID: p.client.PID()})
	if input.Prepared != nil {
		err := input.Prepared(domain.NativeExecution{NativeID: s.NativeID, PoolID: s.Profile.ID, ProcessGeneration: p.generation, PID: p.client.PID(), NativeState: "starting"})
		if err != nil {
			p.mu.Lock()
			delete(p.runs, s.NativeID)
			p.mu.Unlock()
			cancelTools()
			return nil, err
		}
	}
	go func() {
		defer func() { p.mu.Lock(); delete(p.runs, s.NativeID); p.mu.Unlock() }()
		a.execute(ctx, p, r, h, s, input)
	}()
	return h, nil
}

type message struct{ Type, ID, Text, Phase string }

func isToolItem(kind string) bool {
	switch kind {
	case "commandExecution", "fileChange", "mcpToolCall", "dynamicToolCall":
		return true
	}
	return false
}

func finalMessage(items []message) string {
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Type == "agentMessage" && items[i].Phase == "final_answer" {
			return items[i].Text
		}
	}
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Type == "agentMessage" {
			return items[i].Text
		}
	}
	return ""
}
func (a *Adapter) execute(ctx context.Context, p *pool, r *nativeRun, h *enginegateway.Handle, s domain.Session, input enginegateway.RunInput) {
	keys := []string{p.key}
	if a.known != nil {
		keys = append(keys, a.known()...)
	}
	filter := enginegateway.NewSecretFilter(keys...)
	call := func(ctx context.Context, method string, params any) (json.RawMessage, error) {
		request, _ := json.Marshal(params)
		h.Emit(enginegateway.Event{Type: "native_evidence", Text: "request:" + method, NativeMetadata: filter.Raw(request)})
		raw, err := p.client.Call(ctx, method, params)
		if len(raw) > 0 {
			h.Emit(enginegateway.Event{Type: "native_evidence", Text: "response:" + method, NativeMetadata: filter.Raw(raw)})
		}
		return raw, err
	}
	execution := domain.NativeExecution{NativeID: s.NativeID, PoolID: s.Profile.ID, ProcessGeneration: p.generation, PID: p.client.PID()}
	finish := func(state, code, native string) {
		r.closeTools()
		execution.NativeState = native
		execution.CleanupState = "native_turn_stopped"
		if native == "unknown" {
			// A pool hosts other threads. An uncertain turn is not authority
			// to kill their server or claim that its commands have stopped.
			state = "needs_review"
			execution.CleanupState = "unconfirmed"
		}
		h.Finish(enginegateway.Terminal{State: state, ErrorCode: code, Execution: execution})
	}
	content := nativeInput(input.Messages)
	callCtx, cancel := context.WithTimeout(context.Background(), a.requestTimeout())
	// A resume override may leave an existing thread's old developer context in
	// place. Append this run's host facts through the native history API before
	// submitting its user input; the durable Prepared gate has already passed.
	assets, assetErr := enginegateway.AssetInstructions(s.WorkspaceDir, s.Profile)
	if assetErr != nil {
		cancel()
		finish("failed", "workspace_assets_unavailable", "not_started")
		return
	}
	_, contextErr := call(callCtx, "thread/inject_items", map[string]any{"threadId": s.NativeID, "items": []any{map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_text", "text": assets + "\n" + enginegateway.RuntimeInstructions(s.Profile) + "\n" + input.HostInstructions}}}}})
	if contextErr != nil {
		cancel()
		finish("interrupted", "native_context_update_unconfirmed", "unknown")
		return
	}
	if ctx.Err() != nil {
		h.RequestStop()
	}
	select {
	case <-h.StopRequested():
		cancel()
		r.closeTools()
		execution.NativeState = "not_started"
		execution.CleanupState = "not_started"
		h.Finish(enginegateway.Terminal{State: "cancelled", ErrorCode: "cancelled_before_native_start", Execution: execution})
		return
	default:
	}
	before, err := backgroundTerminals(callCtx, call, s.NativeID)
	if err != nil {
		cancel()
		finish("failed", "native_terminal_list_unconfirmed", "not_started")
		return
	}
	if ctx.Err() != nil {
		h.RequestStop()
	}
	select {
	case <-h.StopRequested():
		cancel()
		execution.NativeState, execution.CleanupState = "not_started", "not_started"
		r.closeTools()
		h.Finish(enginegateway.Terminal{State: "cancelled", ErrorCode: "cancelled_before_native_start", Execution: execution})
		return
	default:
	}
	params := map[string]any{"threadId": s.NativeID, "cwd": s.WorkspaceDir, "model": s.Profile.Model, "approvalPolicy": "never", "clientUserMessageId": input.RunID, "input": content}
	if s.Profile.ReasoningEffort != "" {
		params["effort"] = s.Profile.ReasoningEffort
	}
	raw, err := call(callCtx, "turn/start", params)
	cancel()
	var started struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err != nil || json.Unmarshal(raw, &started) != nil || started.Turn.ID == "" {
		finish("interrupted", "native_start_unconfirmed", "unknown")
		return
	}
	execution.NativeStepID = started.Turn.ID
	p.client.RecordChildren()
	h.Emit(enginegateway.Event{Type: "run_started"})
	stopC, ctxC := h.StopRequested(), ctx.Done()
	var timer *time.Timer
	var deadline <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	items := []message{}
	publicItems := map[string]message{}
	lastPublicItem := ""
	var usage *domain.Usage
	for {
		select {
		case <-ctxC:
			h.RequestStop()
			ctxC = nil
		case <-stopC:
			stopC = nil
			r.stopTools()
			p.client.RecordChildren()
			interruptCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = call(interruptCtx, "turn/interrupt", map[string]string{"threadId": s.NativeID, "turnId": started.Turn.ID})
			stop()
			timer = time.NewTimer(30 * time.Second)
			deadline = timer.C
		case <-deadline:
			finish("interrupted", "native_stop_unconfirmed", "unknown")
			return
		case f, ok := <-r.events:
			if !ok {
				finish("interrupted", "native_process_exited", "unknown")
				return
			}
			if len(f.ID) > 0 && f.Method == "item/tool/call" {
				frameRaw, _ := json.Marshal(f)
				h.Emit(enginegateway.Event{Type: "native_evidence", Text: "incoming:" + f.Method, NativeMetadata: filter.Raw(frameRaw)})
				r.startTool(p, f, s.NativeID, started.Turn.ID, h, filter)
				continue
			}
			var v struct {
				ThreadID string  `json:"threadId"`
				TurnID   string  `json:"turnId"`
				ItemID   string  `json:"itemId"`
				Delta    string  `json:"delta"`
				Item     message `json:"item"`
				Turn     struct {
					ID, Status string
					Items      []message
					Error      json.RawMessage
				} `json:"turn"`
				TokenUsage struct {
					Last map[string]int64 `json:"last"`
				} `json:"tokenUsage"`
			}
			if json.Unmarshal(f.Params, &v) != nil || v.ThreadID != s.NativeID || (v.TurnID != "" && v.TurnID != started.Turn.ID) {
				continue
			}
			frameRaw, _ := json.Marshal(f)
			h.Emit(enginegateway.Event{Type: "native_evidence", Text: "incoming:" + f.Method, NativeMetadata: filter.Raw(frameRaw)})
			switch f.Method {
			case "item/agentMessage/delta":
				if delta := filter.Delta(v.Delta); delta != "" {
					item := publicItems[v.ItemID]
					item.Text += delta
					publicItems[v.ItemID] = item
					lastPublicItem = v.ItemID
					h.Emit(enginegateway.Event{Type: "message", ItemID: v.ItemID, Phase: item.Phase, Text: item.Text})
				}
			case "item/started":
				if v.Item.Type == "agentMessage" {
					publicItems[v.Item.ID] = v.Item
				}
				if isToolItem(v.Item.Type) {
					if item, ok := publicItems[lastPublicItem]; ok && item.Phase == "" && item.Text != "" {
						item.Phase = "commentary"
						publicItems[lastPublicItem] = item
						h.Emit(enginegateway.Event{Type: "message", ItemID: lastPublicItem, Phase: "commentary", Text: filter.Text(item.Text)})
					}
					text := "正在执行本机工具"
					if v.Item.Type == "dynamicToolCall" {
						text = "正在调用飞书工具"
					}
					h.Emit(enginegateway.Event{Type: "progress", Text: text})
				}
			case "item/completed":
				if v.Item.Type == "agentMessage" {
					if v.Item.Phase == "" && publicItems[v.Item.ID].Phase == "commentary" {
						v.Item.Phase = "commentary"
					}
					items = append(items, v.Item)
					publicItems[v.Item.ID] = v.Item
					lastPublicItem = v.Item.ID
					h.Emit(enginegateway.Event{Type: "message", ItemID: v.Item.ID, Phase: v.Item.Phase, Text: filter.Text(v.Item.Text)})
				}
			case "thread/tokenUsage/updated":
				if v.TokenUsage.Last != nil {
					in, out := v.TokenUsage.Last["inputTokens"], v.TokenUsage.Last["outputTokens"]
					usage = &domain.Usage{InputTokens: &in, OutputTokens: &out, Source: "codex_native_turn"}
					if cached, ok := v.TokenUsage.Last["cachedInputTokens"]; ok {
						usage.CacheReadTokens = &cached
					}
					usage.Raw, _ = json.Marshal(v.TokenUsage.Last)
					h.Emit(enginegateway.Event{Type: "usage", Usage: usage})
				}
			case "turn/completed":
				if v.Turn.ID != started.Turn.ID {
					continue
				}
				items = append(items, v.Turn.Items...)
				state := map[string]string{"completed": "succeeded", "failed": "failed", "interrupted": "cancelled"}[v.Turn.Status]
				if state == "" {
					continue
				}
				r.closeTools()
				code := ""
				if len(v.Turn.Error) > 0 && string(v.Turn.Error) != "null" {
					state = "failed"
					code = "native_terminal_error"
				}
				execution.NativeState = v.Turn.Status
				execution.CleanupState = "native_turn_stopped"
				stopping := v.Turn.Status == "interrupted" || ctx.Err() != nil
				select {
				case <-h.StopRequested():
					stopping = true
				default:
				}
				if stopping {
					cleanupCtx, stop := context.WithTimeout(context.Background(), a.requestTimeout())
					err := stopRunTerminals(cleanupCtx, call, s.NativeID, before)
					stop()
					if err != nil {
						state, code, execution.CleanupState = "needs_review", "native_terminal_stop_unconfirmed", "unconfirmed"
					} else {
						execution.CleanupState = "run_terminals_stopped"
					}
				}
				if tail := filter.Flush(); tail != "" {
					h.Emit(enginegateway.Event{Type: "delta", Text: tail})
				}
				h.Emit(enginegateway.Event{Type: "final", Text: filter.Text(finalMessage(items))})
				h.Finish(enginegateway.Terminal{State: state, ErrorCode: code, Usage: usage, Execution: execution})
				return
			}
		}
	}
}
