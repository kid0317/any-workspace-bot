package domain

import (
	"encoding/json"
	"path/filepath"
	"time"
)

// Input keeps platform identity distinct from the sender and the local channel.
type Input struct {
	ID, TraceID, AppID, ChannelID                  string
	ChatType, ChatID, EventID, MessageID, SenderID string
	Text, Kind, Command                            string
	ErrorCode, WorkspaceDir                        string
	Parts                                          []InputPart
	Content                                        []Content
	Attachments                                    []Attachment         `json:"-"`
	Scheduled                                      *ScheduledInvocation `json:"-"`
	Mentioned, MentionHistory, Passive             bool
	Seq                                            uint64
	GroupHistory                                   *GroupHistory `json:",omitempty"`
	CreatedAt, ReceivedAt                          time.Time
}

// GroupHistory freezes an ordered range; Inputs are preparation-only, never a
// second receipt list or replay queue. MessageIDs identify the selected records.
type GroupHistory struct {
	After, Through                                   uint64
	Total                                            int
	MessageIDs                                       []string
	OmittedMessages, OmittedText, OmittedAttachments int
	Inputs                                           []Input `json:"-"`
}

// ScheduledInvocation is an immutable claimed task snapshot passed from the
// product scheduler into the channel FIFO. It is not a fabricated platform
// receipt or message.
type ScheduledInvocation struct {
	ID, TaskID, ClaimToken, Kind, Payload           string
	AppID, ChannelID, ChatID, ChatType, OwnerOpenID string
	WorkspaceDir, OSIdentity                        string
	Profile                                         Profile
	Silent                                          bool
	ScheduledFor                                    time.Time
}

type ScriptResult struct {
	StdoutPath, StderrPath   string
	StdoutBytes, StderrBytes int64
	Output                   string
	ExitCode                 int
	OutputBytes              int64
	Truncated                bool
}

type Profile struct {
	NativeProviderName string `yaml:"native_provider_name,omitempty" json:",omitempty"`
	NativeStateDir     string `yaml:"native_state_dir,omitempty" json:",omitempty"`
	RuntimeAddress     string `yaml:"runtime_address,omitempty" json:",omitempty"`
	ProviderRef        string `yaml:"provider_ref,omitempty" json:"-"`
	ReasoningEffort    string `yaml:"reasoning_effort,omitempty" json:",omitempty"`
	InputPolicy        string `yaml:"-" json:",omitempty"`
	AuthMode           string `yaml:"auth_mode,omitempty" json:",omitempty"`
	AuthStateDir       string `yaml:"auth_state_dir,omitempty" json:",omitempty"`
	ToolCatalog        string `yaml:"tool_catalog" json:",omitempty"`
	ID                 string `yaml:"-"`
	Engine             string `yaml:"engine"`
	RuntimeVersion     string `yaml:"runtime_version"`
	Provider           string `yaml:"provider"`
	Model              string `yaml:"model"`
	RuntimeExecutable  string `yaml:"runtime_executable" json:",omitempty"`
	RuntimeSHA256      string `yaml:"runtime_sha256" json:",omitempty"`
	SDKVersion         string `yaml:"sdk_version" json:",omitempty"`
	PythonExecutable   string `yaml:"python_executable" json:",omitempty"`
	RunnerPath         string `yaml:"runner_path" json:",omitempty"`
	Endpoint           string `yaml:"endpoint" json:",omitempty"`
	APIProtocol        string `yaml:"api_protocol" json:",omitempty"`
	ConnectionMode     string `yaml:"connection_mode" json:",omitempty"`
	CredentialRef      string `yaml:"credential_ref" json:",omitempty"`
	CredentialVersion  string `yaml:"credential_version" json:",omitempty"`
	StateRoot          string `yaml:"state_root" json:",omitempty"`
	PermissionPolicy   string `yaml:"permission_policy" json:",omitempty"`
	MemoryPolicy       string `yaml:"memory_policy" json:",omitempty"`
	SkillsPath         string `yaml:"skills_path" json:",omitempty"`
	AgentBehavior      string `yaml:"agent_behavior" json:",omitempty"`
}

func (p Profile) StateDirectory() string {
	if p.NativeStateDir != "" {
		return p.NativeStateDir
	}
	return filepath.Join(p.StateRoot, p.ID)
}

func (p Profile) CodexProviderName() string {
	if p.AuthMode == "local_login" {
		return "openai"
	}
	if p.NativeProviderName != "" {
		return p.NativeProviderName
	}
	return "anybot"
}

type Session struct {
	ID, AppID, ChannelID, WorkspaceDir, Engine, NativeID, State string
	Profile                                                     Profile
	StateStoreRef                                               string
}

type Usage struct {
	Raw                                                          json.RawMessage `json:",omitempty"`
	InputTokens, OutputTokens, CacheReadTokens, CacheWriteTokens *int64
	Source                                                       string
}

type NativeExecution struct {
	ProtocolError                                     string `json:",omitempty"`
	NativeID, NativeStepID, PoolID, ProcessGeneration string
	PID                                               int
	NativeState, CleanupState                         string
}

type Turn struct{ User, Assistant string }

type Run struct {
	ID, SessionID, ChannelID, AppID, State, ErrorCode string
	ScheduledRunID, ClaimToken, Kind                  string
	Silent                                            bool
	Profile                                           Profile
	MessageIDs                                        []string
	FinalText, DeliveryState                          string
	StartedAt, CompletedAt                            time.Time
	Usage                                             *Usage
	Execution                                         NativeExecution
	GroupHistory                                      *GroupHistory `json:",omitempty"`
}

type Delivery struct {
	RunID, Kind                 string
	Segment                     int
	State, MessageID, ErrorCode string
}

type CommandResult struct {
	EffectState, ReplyState, ReplyMessageID, ErrorCode string
}
