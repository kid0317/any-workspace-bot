package config

import (
	"errors"
	"slices"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func validateEffort(p domain.Profile) error {
	if p.ReasoningEffort == "" {
		return nil
	}
	values := []string{"none", "minimal", "low", "medium", "high", "xhigh"}
	switch p.Engine {
	case "codex":
	case "claude":
		values = []string{"low", "medium", "high", "xhigh", "max"}
	case "antigravity":
		if p.AuthMode != "local_login" {
			return errors.New("reasoning_effort_unavailable_for_google_openai_sdk")
		}
		// Current native Google ACP advertises these levels. The generic CLI
		// help also lists none/max, which the available model does not accept.
		values = []string{"low", "medium", "high", "xhigh"}
	default:
		return errors.New("reasoning_effort_unsupported")
	}
	if !slices.Contains(values, p.ReasoningEffort) {
		return errors.New("reasoning_effort_invalid")
	}
	return nil
}
