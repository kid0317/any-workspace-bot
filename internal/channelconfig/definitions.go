package channelconfig

import (
	"context"
	"errors"
	"github.com/kid0317/any-workspace-bot/internal/config"
)

// EditDefinition shares reload's lock and validation. Old snapshots and App
// pending remain unchanged; only future batches see the published catalog.
func (s *Service) EditDefinition(ctx context.Context, ch config.DefinitionChange) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch.Operation == "delete" && ch.Kind == "profile" {
		apps, e := s.repo.AppViews(ctx)
		if e != nil {
			return nil, e
		}
		for _, a := range apps {
			alias := a.ProfileAlias
			if alias == "" {
				alias = s.cfg.AppProfiles[a.App.Name]
			}
			if alias == ch.Name || (a.Pending != nil && a.Pending.ProfileAlias == ch.Name) {
				return nil, errors.New("profile_referenced_by_app")
			}
		}
		groups, e := s.repo.ChannelProfiles(ctx)
		if e != nil {
			return nil, e
		}
		for _, g := range groups {
			if g.Override != nil && g.Override.Alias == ch.Name {
				return nil, errors.New("profile_referenced_by_group")
			}
		}
	}
	raw, candidate, e := config.PrepareDefinition(s.path, s.env, ch)
	if e != nil {
		return nil, e
	}
	if _, e = s.validateCandidate(ctx, candidate); e != nil {
		return nil, e
	}
	if e = config.SaveDefinitions(s.path, raw); e != nil {
		return nil, e
	}
	s.cfg = candidate
	result := map[string]any{"kind": ch.Kind, "name": ch.Name, "operation": ch.Operation, "saved": true, "reloaded": true, "restart_required": false, "activation": "next_batch_existing_runs_and_tasks_keep_snapshots"}
	if ch.Kind == "profile" && ch.Operation != "delete" {
		p, _ := candidate.ProfileByAlias(ch.Name)
		result["alias"], result["id"], result["reasoning_effort"] = ch.Name, p.ID, p.ReasoningEffort
	}
	return result, nil
}
