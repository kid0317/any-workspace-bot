// Package channelconfig resolves group overrides against a live, validated
// Agent catalog. Session, Run and schedule snapshots remain immutable.
package channelconfig

import (
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"sort"
)

type Selection struct {
	Alias       string  `json:"profile,omitempty"`
	Engine      string  `json:"engine,omitempty"`
	Provider    string  `json:"provider,omitempty"`
	Model       string  `json:"model,omitempty"`
	Effort      *string `json:"effort,omitempty"`
	ToolCatalog *string `json:"tool_catalog,omitempty"`
}

func Select(c config.Config, s Selection) (string, error) {
	if s.Alias != "" {
		p, e := c.ProfileByAlias(s.Alias)
		if e != nil {
			return "", e
		}
		if s.Engine != "" && s.Engine != p.Engine || s.Provider != "" && s.Provider != p.Provider {
			return "", errors.New("profile_selection_conflict")
		}
		return s.Alias, nil
	}
	var candidates []string
	for alias := range c.EngineProfiles {
		p, e := c.ProfileByAlias(alias)
		if e != nil {
			return "", e
		}
		if (s.Engine == "" || s.Engine == p.Engine) && (s.Provider == "" || s.Provider == p.Provider) && (s.Model == "" || s.Model == p.Model) {
			candidates = append(candidates, alias)
		}
	}
	sort.Strings(candidates)
	if len(candidates) != 1 {
		return "", errors.New("profile_selection_not_unique_use_options_or_explicit_profile")
	}
	return candidates[0], nil
}
func Resolve(c config.Config, o domain.ChannelAgentProfile) (domain.Profile, error) {
	if o.Model == nil && o.Effort == nil && o.ToolCatalog == nil {
		return c.ProfileByAlias(o.Alias)
	}
	p, ok := c.EngineProfiles[o.Alias]
	if !ok {
		return domain.Profile{}, errors.New("profile_not_declared")
	}
	if o.Model != nil {
		p.Model = *o.Model
	}
	if o.Effort != nil {
		p.ReasoningEffort = *o.Effort
	}
	if o.ToolCatalog != nil {
		p.ToolCatalog = *o.ToolCatalog
	}
	// Copy before editing: published configuration maps are never mutated.
	profiles := make(map[string]domain.Profile, len(c.EngineProfiles))
	for k, v := range c.EngineProfiles {
		profiles[k] = v
	}
	profiles[o.Alias] = p
	c.EngineProfiles = profiles
	return c.ProfileByAlias(o.Alias)
}
