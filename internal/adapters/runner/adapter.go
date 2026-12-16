package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/mcpbridge"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type execution struct {
	client *Client
	handle *enginegateway.Handle
}
type Adapter struct {
	NativeRequestTimeout time.Duration
	ModelRequestTimeout  time.Duration
	known                func() []string
	kind                 string
	secret               func(domain.Profile) (string, error)
	mu                   sync.Mutex
	ready                map[string]bool
	runs                 map[string]*execution
	tools                *mcpbridge.Server
}

// SetToolServer injects the product's existing local HTTP MCP endpoint.
func (a *Adapter) SetToolServer(server *mcpbridge.Server) {
	a.mu.Lock()
	a.tools = server
	a.mu.Unlock()
}

func NewAdapter(kind string, secret func(domain.Profile) (string, error), known ...func() []string) *Adapter {
	a := &Adapter{kind: kind, secret: secret, ready: map[string]bool{}, runs: map[string]*execution{}}
	if len(known) > 0 {
		a.known = known[0]
	}
	return a
}
func (a *Adapter) Ready(ctx context.Context, p domain.Profile) (enginegateway.Capabilities, error) {
	caps := enginegateway.Capabilities{Resume: true, Interrupt: true, Progress: true, Usage: true, Files: p.SupportsFiles(), NativeImages: p.SupportsImages()}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ready[p.ID] {
		return caps, nil
	}
	if p.Engine != a.kind {
		return caps, errors.New("engine_profile_mismatch")
	}
	if err := VerifyRuntime(p); err != nil {
		return caps, err
	}
	name := map[string]string{"claude": "claude-agent-sdk", "antigravity": "google-antigravity"}[a.kind]
	if name == "" {
		return caps, errors.New("engine_not_registered")
	}
	if p.AuthMode == "local_login" {
		if info, err := os.Stat(p.AuthStateDir); err != nil || !info.IsDir() {
			return caps, errors.New("native_auth_environment_missing")
		}
	}
	probe, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, p.PythonExecutable, "-c", "import importlib.metadata;print(importlib.metadata.version("+fmt.Sprintf("%q", name)+"))")
	expected := p.SDKVersion
	if p.AuthMode == "local_login" && a.kind == "antigravity" {
		cmd = exec.CommandContext(probe, p.RuntimeExecutable, "--version")
		expected = p.RuntimeVersion
	}
	cmd.Env = Environment(os.Environ(), nil)
	raw, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(raw)) != expected {
		return caps, errors.New("sdk_version_mismatch")
	}
	if info, err := os.Stat(p.RunnerPath); err != nil || info.IsDir() {
		return caps, errors.New("runner_unavailable")
	}
	a.ready[p.ID] = true
	return caps, nil
}
func (a *Adapter) Open(ctx context.Context, s domain.Session) (domain.Session, error) {
	if _, err := a.Ready(ctx, s.Profile); err != nil {
		return s, err
	}
	if err := os.MkdirAll(s.StateStoreRef, 0700); err != nil {
		return s, errors.New("state_directory_unavailable")
	}
	s.NativeID = ""
	s.State = "opening"
	if err := saveBinding(s); err != nil {
		return s, err
	}
	return s, nil
}
func saveBinding(s domain.Session) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return errors.New("session_binding_invalid")
	}
	tmp := filepath.Join(s.StateStoreRef, ".binding.tmp")
	if err = os.WriteFile(tmp, raw, 0600); err != nil {
		return errors.New("session_binding_write_failed")
	}
	if os.Rename(tmp, filepath.Join(s.StateStoreRef, "binding.json")) != nil {
		return errors.New("session_binding_write_failed")
	}
	return nil
}
func (a *Adapter) Resume(ctx context.Context, s domain.Session) (domain.Session, error) {
	if _, err := a.Ready(ctx, s.Profile); err != nil {
		return s, err
	}
	raw, err := os.ReadFile(filepath.Join(s.StateStoreRef, "binding.json"))
	var saved domain.Session
	if err != nil || json.Unmarshal(raw, &saved) != nil || saved.ID != s.ID || saved.AppID != s.AppID || saved.ChannelID != s.ChannelID || saved.Profile != s.Profile || saved.WorkspaceDir != s.WorkspaceDir || saved.NativeID != s.NativeID || s.NativeID == "" {
		return s, errors.New("session_resume_failed")
	}
	return s, nil
}
func (a *Adapter) CloseSession(_ context.Context, s domain.Session) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runs[s.ID] != nil {
		return errors.New("session_still_running")
	}
	return nil
}
func (a *Adapter) Interrupt(_ context.Context, h enginegateway.RunHandle) error {
	native, ok := h.(*enginegateway.Handle)
	if !ok || h.Ref().Engine != a.kind {
		return errors.New("run_handle_mismatch")
	}
	native.RequestStop()
	return nil
}
func (a *Adapter) Close(ctx context.Context) error {
	a.mu.Lock()
	runs := make([]*execution, 0, len(a.runs))
	for _, r := range a.runs {
		runs = append(runs, r)
	}
	a.mu.Unlock()
	for _, r := range runs {
		if r.handle == nil {
			return errors.New("runner_initialization_pending")
		}
		r.handle.RequestStop()
		if _, err := r.handle.WaitTerminal(ctx); err != nil {
			return errors.New("runner_cleanup_unconfirmed")
		}
	}
	return nil
}
func (a *Adapter) Run(ctx context.Context, s domain.Session, input enginegateway.RunInput) (enginegateway.RunHandle, error) {
	if s.Profile.ToolCatalog != "" && input.Tools == nil {
		return nil, errors.New("tool_broker_missing")
	}
	if _, err := a.Ready(ctx, s.Profile); err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.runs[s.ID] != nil {
		a.mu.Unlock()
		return nil, errors.New("session_busy")
	}
	a.runs[s.ID] = &execution{}
	a.mu.Unlock()
	failed := true
	defer func() {
		if failed {
			a.mu.Lock()
			delete(a.runs, s.ID)
			a.mu.Unlock()
		}
	}()
	key := ""
	if s.Profile.AuthMode != "local_login" {
		var err error
		key, err = a.secret(s.Profile)
		if err != nil || key == "" {
			return nil, errors.New("provider_credential_missing")
		}
	}
	environment := map[string]string{"ANYBOT_PROVIDER_KEY": key}
	if s.Profile.AuthMode == "local_login" {
		for _, name := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
			if value, ok := os.LookupEnv(name); ok {
				environment[name] = value
			}
		}
	}
	client, err := Start([]string{s.Profile.PythonExecutable, s.Profile.RunnerPath}, Environment(os.Environ(), environment), s.WorkspaceDir)
	if err != nil {
		return nil, err
	}
	generation := fmt.Sprintf("%d-%d", client.PID(), time.Now().UnixNano())
	failedStart := func(code string) error {
		cleanup, stop := context.WithTimeout(context.Background(), 4*time.Second)
		clean := client.Close(cleanup)
		stop()
		if !clean {
			return &enginegateway.StartFailure{Code: "runner_cleanup_unconfirmed", Execution: domain.NativeExecution{PoolID: s.Profile.ID, ProcessGeneration: generation, PID: client.PID(), NativeState: "unknown", CleanupState: "unconfirmed"}}
		}
		return errors.New(code)
	}
	config := map[string]any{"profile_id": s.Profile.ID, "model": s.Profile.Model, "base_url": s.Profile.Endpoint, "cwd": s.WorkspaceDir, "state_dir": s.StateStoreRef, "runtime_executable": s.Profile.RuntimeExecutable, "runtime_sha256": s.Profile.RuntimeSHA256, "runtime_version": s.Profile.RuntimeVersion, "sdk_version": s.Profile.SDKVersion, "process_generation": generation, "skills_path": s.Profile.SkillsPath}
	if s.Profile.AuthMode != "" {
		config["auth_mode"] = s.Profile.AuthMode
	}
	if s.Profile.AuthStateDir != "" {
		config["auth_state_dir"] = s.Profile.AuthStateDir
	}
	budget := a.ModelRequestTimeout
	if budget <= 0 {
		budget = domain.DefaultLongTaskTimeout
	}
	config["model_request_timeout_ms"] = budget.Milliseconds()
	config["system_prompt_append"] = enginegateway.RuntimeInstructions(s.Profile) + "\n" + input.HostInstructions
	if s.Profile.ReasoningEffort != "" {
		config["reasoning_effort"] = s.Profile.ReasoningEffort
	}
	config["reply_skill_path"] = enginegateway.ReplySkillPath()
	assets, err := enginegateway.AssetInstructions(s.WorkspaceDir, s.Profile)
	if err != nil {
		return nil, failedStart("workspace_assets_unavailable")
	}
	config["system_prompt_append"] = assets + "\n" + enginegateway.RuntimeInstructions(s.Profile) + "\n" + input.HostInstructions
	budgetControl := a.NativeRequestTimeout
	if budgetControl <= 0 {
		budgetControl = 30 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, budgetControl)
	raw, err := client.Call(callCtx, "configure", config)
	cancel()
	var ack struct {
		Protocol                                     int `json:"protocol_version"`
		Profile, Model, CWD, State, Generation, Hash string
	}
	var actual map[string]any
	_ = json.Unmarshal(raw, &actual)
	_ = json.Unmarshal(raw, &ack)
	if err != nil || ack.Protocol != 1 || actual["profile_id"] != s.Profile.ID || actual["model"] != s.Profile.Model || actual["cwd"] != s.WorkspaceDir || actual["state_dir"] != s.StateStoreRef || actual["process_generation"] != generation || actual["runtime_sha256"] != s.Profile.RuntimeSHA256 {
		code := "runner_configuration_mismatch"
		if err != nil {
			code = err.Error()
		}
		return nil, failedStart(code)
	}
	h := enginegateway.NewHandle(enginegateway.RunRef{RunID: input.RunID, SessionID: s.ID, AppID: s.AppID, ChannelID: s.ChannelID, Engine: a.kind, PoolID: s.Profile.ID, ProcessGeneration: generation, PID: client.PID()})
	if input.Prepared != nil {
		if err := input.Prepared(domain.NativeExecution{NativeID: s.NativeID, PoolID: s.Profile.ID, ProcessGeneration: generation, PID: client.PID(), NativeState: "starting"}); err != nil {
			cleanupErr := failedStart("native_prepare_failed")
			if _, unconfirmed := cleanupErr.(*enginegateway.StartFailure); unconfirmed {
				return nil, cleanupErr
			}
			return nil, err
		}
	}
	var lease *mcpbridge.Lease
	if input.Tools != nil && len(input.Tools.Catalog()) > 0 {
		a.mu.Lock()
		server := a.tools
		a.mu.Unlock()
		if server == nil {
			return nil, failedStart("tool_server_unavailable")
		}
		broker := input.Tools
		if a.kind == "antigravity" {
			broker = antigravityToolBroker(broker)
		}
		lease, err = server.Register(ctx, input.RunID, generation, broker)
		if err != nil {
			return nil, failedStart("tool_registration_failed")
		}
	}
	a.mu.Lock()
	a.runs[s.ID] = &execution{client: client, handle: h}
	a.mu.Unlock()
	failed = false
	keys := []string{key}
	if a.known != nil {
		keys = append(keys, a.known()...)
	}
	if lease != nil {
		keys = append(keys, lease.Params()["capability"].(string))
	}
	go a.execute(ctx, client, h, s, input, keys, lease)
	return h, nil
}
func (a *Adapter) execute(ctx context.Context, c *Client, h *enginegateway.Handle, s domain.Session, input enginegateway.RunInput, keys []string, lease *mcpbridge.Lease) {
	filter := enginegateway.NewSecretFilter(keys...)
	call := func(ctx context.Context, method string, params any) (json.RawMessage, error) {
		raw, _ := json.Marshal(params)
		h.Emit(enginegateway.Event{Type: "native_evidence", Text: "request:" + method, NativeMetadata: filter.Raw(raw)})
		response, err := c.Call(ctx, method, params)
		if len(response) > 0 {
			h.Emit(enginegateway.Event{Type: "native_evidence", Text: "response:" + method, NativeMetadata: filter.Raw(response)})
		}
		return response, err
	}
	result := enginegateway.Terminal{State: "failed", ErrorCode: "native_terminal_missing", Execution: domain.NativeExecution{NativeID: s.NativeID, PoolID: s.Profile.ID, ProcessGeneration: h.Ref().ProcessGeneration, PID: c.PID(), NativeState: "unknown"}}
	final := ""
	var usage *domain.Usage
	finish := func() {
		if lease != nil {
			lease.Revoke()
		}
		closeCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		// SDK close is a best effort; the host separately verifies its own process tree.
		_, _ = call(closeCtx, "close", map[string]any{})
		clean := c.Close(closeCtx)
		cancel()
		if clean {
			result.Execution.CleanupState = "owned_processes_exited"
		} else {
			result.State = "needs_review"
			result.ErrorCode = "runner_cleanup_unconfirmed"
			result.Execution.CleanupState = "unconfirmed"
		}
		result.Usage = usage
		a.mu.Lock()
		delete(a.runs, s.ID)
		a.mu.Unlock()
		if result.State == "succeeded" {
			if tail := filter.Flush(); tail != "" {
				h.Emit(enginegateway.Event{Type: "delta", Text: tail})
			}
			h.Emit(enginegateway.Event{Type: "final", Text: filter.Text(final)})
		}
		h.Finish(result)
	}
	defer finish()
	params := map[string]any{"run_id": input.RunID, "prompt": ""}
	var parts []map[string]string
	for _, part := range domain.MessageContent(input.Messages) {
		parts = append(parts, map[string]string{"type": part.Type, "text": part.Text, "path": part.Path, "mime": part.MIME})
	}
	params["content"] = parts
	if lease != nil {
		params["tools"] = lease.Params()
	}
	if s.NativeID != "" {
		params["resume_session_id"] = s.NativeID
	}
	callCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	_, err := call(callCtx, "run", params)
	cancel()
	if err != nil {
		result.State = "interrupted"
		result.ErrorCode = "native_start_unconfirmed"
		return
	}
	stopC, ctxC := h.StopRequested(), ctx.Done()
	var deadline <-chan time.Time
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	started := false
	preview := ""
	publicItem := 0
	for {
		select {
		case <-ctxC:
			h.RequestStop()
			ctxC = nil
		case <-stopC:
			stopC = nil
			if lease != nil {
				lease.Revoke()
			}
			c.RecordChildren()
			interruptCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = call(interruptCtx, "interrupt", map[string]any{"run_id": input.RunID})
			stop()
			timer = time.NewTimer(30 * time.Second)
			deadline = timer.C
		case <-deadline:
			result.State = "interrupted"
			result.ErrorCode = "native_stop_unconfirmed"
			return
		case frame, ok := <-c.Events():
			if !ok {
				result.State = "interrupted"
				result.ErrorCode = "native_process_exited"
				return
			}
			if len(frame.ID) > 0 {
				_ = c.Send(Frame{ID: frame.ID, Error: json.RawMessage(`{"code":"callback_not_enabled"}`)})
				continue
			}
			if frame.RunID != input.RunID || frame.Generation != h.Ref().ProcessGeneration {
				continue
			}
			frameRaw, _ := json.Marshal(frame)
			h.Emit(enginegateway.Event{Type: "native_evidence", Text: "incoming:" + frame.Event, NativeMetadata: filter.Raw(frameRaw)})
			var data map[string]any
			if json.Unmarshal(frame.Data, &data) != nil {
				result.ErrorCode = "native_event_invalid"
				return
			}
			sessionStartsRun := frame.Event == "native.session" && !(a.kind == "antigravity" && s.Profile.AuthMode == "local_login")
			if !started && (sessionStartsRun || frame.Event == "text.delta" || frame.Event == "native.tool") {
				c.RecordChildren()
				h.Emit(enginegateway.Event{Type: "run_started"})
				started = true
			}
			switch frame.Event {
			case "native.session":
				id, _ := data["session_id"].(string)
				if id == "" || (s.NativeID != "" && s.NativeID != id) {
					result.ErrorCode = "native_session_mismatch"
					return
				}
				s.NativeID = id
				s.State = "active"
				if err := saveBinding(s); err != nil {
					result.State = "needs_review"
					result.ErrorCode = "session_binding_write_failed"
					return
				}
				result.Execution.NativeID = id
				h.Emit(enginegateway.Event{Type: "session_ready", NativeID: id, StateStoreRef: s.StateStoreRef})
			case "text.delta":
				delta, _ := data["delta"].(string)
				if delta = filter.Delta(delta); delta != "" {
					preview += delta
					h.Emit(enginegateway.Event{Type: "delta", Text: delta})
				}
			case "native.tool":
				if preview != "" && data["stage"] == "start" {
					publicItem++
					h.Emit(enginegateway.Event{Type: "message", ItemID: fmt.Sprint("pre-tool-", publicItem), Phase: "commentary", Text: preview})
					h.Emit(enginegateway.Event{Type: "message", Phase: "", Text: ""})
					preview = ""
				}
				c.RecordChildren()
				h.Emit(enginegateway.Event{Type: "progress", Text: "正在执行工具"})
			case "permission.denied":
				h.Emit(enginegateway.Event{Type: "progress", Text: "部分操作未获当前策略许可"})
			case "usage":
				usage = NativeUsage(a.kind, data)
				h.Emit(enginegateway.Event{Type: "usage", Usage: usage})
			case "run.terminal":
				status, _ := data["status"].(string)
				native, _ := data["native_terminal"].(bool)
				id, _ := data["session_id"].(string)
				result.Execution.NativeState = status
				if id == "" || id != s.NativeID {
					result.ErrorCode = "native_session_mismatch"
					return
				}
				if !native {
					result.State = "interrupted"
					result.ErrorCode = "native_terminal_unconfirmed"
					return
				}
				result.State = map[string]string{"completed": "succeeded", "succeeded": "succeeded", "failed": "failed", "interrupted": "cancelled"}[status]
				if result.State == "" {
					result.State = "failed"
					result.ErrorCode = "native_terminal_invalid"
				}
				if code, ok := data["error_code"].(string); ok && code != "" {
					result.ErrorCode = code
				} else {
					result.ErrorCode = ""
				}
				final, _ = data["final_text"].(string)
				return
			}
		}
	}
}
func NativeUsage(kind string, data map[string]any) *domain.Usage {
	field := "tokens"
	names := []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"}
	if kind == "antigravity" {
		field = "raw"
		names = []string{"prompt_token_count", "candidates_token_count", "cached_content_token_count", "thoughts_token_count"}
	}
	tokens, ok := data[field].(map[string]any)
	if !ok {
		return nil
	}
	read := func(name string) *int64 {
		value, ok := tokens[name].(float64)
		if !ok || value < 0 || value != float64(int64(value)) {
			return nil
		}
		n := int64(value)
		return &n
	}
	u := &domain.Usage{InputTokens: read(names[0]), OutputTokens: read(names[1]), CacheReadTokens: read(names[2]), Source: kind + "_native"}
	u.Raw, _ = json.Marshal(tokens)
	if kind == "claude" {
		u.CacheWriteTokens = read(names[3])
	}
	if u.InputTokens == nil || u.OutputTokens == nil {
		return nil
	}
	return u
}
