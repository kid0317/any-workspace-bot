// Package enginegateway is the product's engine boundary. S02 registers only
// the built-in mock; no native SDK or provider is loaded here.
package enginegateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

type Capabilities struct {
	Resume, Interrupt, Progress, Usage bool
	Files, NativeImages                bool
}

type Usage = domain.Usage

type RunInput struct {
	HostInstructions string
	Tools            ToolBroker
	Prepared         func(domain.NativeExecution) error
	RunID            string
	Messages         []domain.Input
	PreviousTurn     *domain.Turn
}

type RunRef struct {
	RunID, SessionID, AppID, ChannelID, Engine, PoolID, ProcessGeneration string
	PID                                                                   int
}

type Terminal struct {
	State, ErrorCode string
	Usage            *Usage
	Execution        domain.NativeExecution
}

type Event struct {
	Ref            RunRef
	Seq            uint64
	Type, Text     string
	ItemID, Phase  string
	Terminal       *Terminal
	NativeID       string
	StateStoreRef  string
	Usage          *Usage
	NativeMetadata json.RawMessage
}

type RunHandle interface {
	Ref() RunRef
	Events() <-chan Event
	WaitTerminal(context.Context) (Terminal, error)
}

type Engine interface {
	Ready(context.Context, domain.Profile) (Capabilities, error)
	Open(context.Context, domain.Session) (domain.Session, error)
	Resume(context.Context, domain.Session) (domain.Session, error)
	Run(context.Context, domain.Session, RunInput) (RunHandle, error)
	Interrupt(context.Context, RunHandle) error
	CloseSession(context.Context, domain.Session) error
}

type Gateway struct{ engines map[string]Engine }

// RuntimeInstructions supplies host routing facts without changing project rules.
func RuntimeInstructions(p domain.Profile) string {
	return fmt.Sprintf("Current execution identity, supplied by the host: Engine=%s; Provider=%s; Model=%s. These are the actual runtime values. Project documents may contain historical model defaults; do not report those as the current model. Agent software and model identity are separate. When asked which model is running, use the host Model value. Do not inspect process environment or credentials to determine model identity. Do not add this metadata to unrelated answers.\nGlobal skill: feishu-reply at %s. 用户要求语音、朗读、英语口语、以后都语音、文字语音混排，或分段／分成两条／多条独立消息时，必须先用read/view_file读取这份SKILL.md，再按其格式生成一次最终正文；不要用多次原生assistant回答冒充分条发送。Native Skill loading is also allowed if listed. The host handles TTS and message splitting; do not seek credentials or run TTS yourself.", p.Engine, p.Provider, p.Model, ReplySkillPath())
}

func New(mock Engine) *Gateway {
	engines := make(map[string]Engine)
	if mock != nil {
		engines["mock"] = mock
	}
	return &Gateway{engines: engines}
}

func (g *Gateway) Register(kind string, engine Engine) error {
	if kind == "" || engine == nil {
		return errors.New("engine_registration_invalid")
	}
	if _, exists := g.engines[kind]; exists {
		return errors.New("engine_already_registered")
	}
	g.engines[kind] = engine
	return nil
}

func MockProfile() domain.Profile {
	return domain.Profile{ID: "mock-v1", Engine: "mock", RuntimeVersion: "builtin-v1", Provider: "none", Model: "deterministic"}
}

func (g *Gateway) adapter(profile domain.Profile) (Engine, error) {
	engine, ok := g.engines[profile.Engine]
	if !ok {
		return nil, errors.New("engine_not_registered")
	}
	if profile.Engine == "mock" && profile != MockProfile() {
		return nil, errors.New("engine_profile_mismatch")
	}
	return engine, nil
}

func (g *Gateway) Ready(ctx context.Context, profile domain.Profile) (Capabilities, error) {
	engine, err := g.adapter(profile)
	if err != nil {
		return Capabilities{}, err
	}
	return engine.Ready(ctx, profile)
}

// CanonicalWorkspace validates only a directory, never its project contents.
func CanonicalWorkspace(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("workspace_invalid")
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", errors.New("workspace_unavailable")
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		return "", errors.New("workspace_unavailable")
	}
	directory, err := os.Open(canonical)
	if err != nil {
		return "", errors.New("workspace_unavailable")
	}
	if directory.Close() != nil {
		return "", errors.New("workspace_unavailable")
	}
	return canonical, nil
}

func (g *Gateway) session(ctx context.Context, s domain.Session, native bool) (domain.Session, Engine, error) {
	if err := ctx.Err(); err != nil {
		return s, nil, err
	}
	engine, err := g.adapter(s.Profile)
	if err != nil {
		return s, nil, err
	}
	if strings.TrimSpace(s.ID) == "" || strings.TrimSpace(s.AppID) == "" || strings.TrimSpace(s.ChannelID) == "" || s.Engine != s.Profile.Engine || (native && s.NativeID == "") {
		return s, nil, errors.New("session_identity_invalid")
	}
	s.WorkspaceDir, err = CanonicalWorkspace(s.WorkspaceDir)
	if err != nil {
		return s, nil, err
	}
	return s, engine, nil
}

func (g *Gateway) Open(ctx context.Context, s domain.Session) (domain.Session, error) {
	checked, engine, err := g.session(ctx, s, false)
	if err != nil {
		return domain.Session{}, err
	}
	return engine.Open(ctx, checked)
}

func (g *Gateway) Resume(ctx context.Context, s domain.Session) (domain.Session, error) {
	checked, engine, err := g.session(ctx, s, true)
	if err != nil {
		return domain.Session{}, err
	}
	return engine.Resume(ctx, checked)
}

func (g *Gateway) Run(ctx context.Context, s domain.Session, input RunInput) (RunHandle, error) {
	checked, engine, err := g.session(ctx, s, s.State != "opening")
	if err != nil {
		return nil, err
	}
	if input.RunID == "" || len(input.Messages) == 0 {
		return nil, errors.New("run_input_invalid")
	}
	for _, message := range input.Messages {
		if message.ID == "" || message.AppID != checked.AppID || message.ChannelID != checked.ChannelID {
			return nil, errors.New("run_input_identity_mismatch")
		}
		if len(message.Attachments) > 0 && len(message.Content) == 0 {
			return nil, errors.New("input_not_prepared")
		}
		for _, part := range message.Content {
			if part.Type != "text" && part.Type != "image" {
				return nil, errors.New("input_part_invalid")
			}
			if part.Type == "image" {
				if !checked.Profile.SupportsImages() {
					return nil, errors.New("unsupported_image_input")
				}
				path, err := filepath.EvalSymlinks(part.Path)
				if err != nil || !strings.HasPrefix(path, checked.WorkspaceDir+string(filepath.Separator)) {
					return nil, errors.New("input_image_path_invalid")
				}
			}
		}
	}
	return engine.Run(ctx, checked, input)
}

func (g *Gateway) Interrupt(ctx context.Context, handle RunHandle) error {
	if handle == nil {
		return errors.New("run_handle_invalid")
	}
	engine, ok := g.engines[handle.Ref().Engine]
	if !ok {
		return errors.New("engine_not_registered")
	}
	return engine.Interrupt(ctx, handle)
}

func (g *Gateway) CloseSession(ctx context.Context, s domain.Session) error {
	// Closing does not access Workspace files and remains possible after a
	// directory is removed, so /new can release a now unusable binding.
	engine, err := g.adapter(s.Profile)
	if err != nil {
		return err
	}
	if s.ID == "" || s.AppID == "" || s.ChannelID == "" || s.Engine != s.Profile.Engine {
		return errors.New("session_identity_invalid")
	}
	return engine.CloseSession(ctx, s)
}
