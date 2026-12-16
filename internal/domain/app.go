// Package domain defines product values without SDK or storage dependencies.
package domain

import "time"

type App struct {
	RuntimeError            string  `json:"runtime_error,omitempty"`
	ID                      string  `json:"id"`
	Name                    string  `json:"name"`
	FeishuAppID             string  `json:"feishu_app_id"`
	FeishuAppSecret         string  `json:"-"`
	WorkspaceDir            string  `json:"workspace_dir"`
	WorkspaceMode           string  `json:"workspace_mode"`
	Model                   string  `json:"model"`
	ReasoningEffort         string  `json:"reasoning_effort"`
	GroupMessageTriggerMode string  `json:"group_message_trigger_mode"`
	Enabled                 bool    `json:"enabled"`
	Profile                 Profile `json:"profile,omitempty"`
}

type ReceiverStatus struct {
	AppName        string    `json:"app_name"`
	State          string    `json:"state"`
	ConnectedAt    time.Time `json:"connected_at,omitempty"`
	ObservedEvents uint64    `json:"observed_events"`
	ErrorCode      string    `json:"error_code,omitempty"`
}
