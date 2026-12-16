// Package schedule owns owner-scoped scheduled tasks and their local executor.
package schedule

import (
	"errors"
	"strings"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

const (
	TaskPrompt TaskKind = "prompt"
	TaskScript TaskKind = "script"

	SkipMissed      = "skipped_missed"
	SkipAppDisabled = "skipped_app_disabled"
)

var (
	ErrTaskNotFound    = errors.New("schedule_task_not_found")
	ErrVersionConflict = errors.New("schedule_version_conflict")
	ErrClaimConflict   = errors.New("schedule_claim_conflict")
)

type TaskKind string

type Owner struct{ AppID, ChatGroupID, OpenID string }

func (o Owner) Validate() error {
	if strings.TrimSpace(o.AppID) == "" || strings.TrimSpace(o.ChatGroupID) == "" || strings.TrimSpace(o.OpenID) == "" {
		return errors.New("schedule_owner_invalid")
	}
	return nil
}

type Binding struct {
	Profile      domain.Profile `json:"profile"`
	WorkspaceDir string         `json:"workspace_dir"`
	Catalog      string         `json:"catalog"`
	OSIdentity   string         `json:"os_identity"`
}

func (b Binding) Validate() error {
	if strings.TrimSpace(b.WorkspaceDir) == "" || strings.TrimSpace(b.OSIdentity) == "" {
		return errors.New("schedule_binding_invalid")
	}
	return nil
}
