package channelconfig

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"sync"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/storage"
)

type Repository interface {
	AppView(context.Context, string) (storage.AppView, error)
	AppViews(context.Context) ([]storage.AppView, error)
	AppProfileAlias(context.Context, string) (string, error)
	ApplyProfileChanges(context.Context, []storage.AppView) error
	ChannelProfile(context.Context, string, string) (domain.ChannelProfile, error)
	ChannelProfiles(context.Context) ([]domain.ChannelProfile, error)
	SetChannelProfile(context.Context, domain.ChannelProfile, *domain.ChannelAgentProfile) error
	ActiveSession(context.Context, string) (*domain.Session, error)
}
type Service struct {
	mu        sync.RWMutex
	cfg       config.Config
	path, env string
	repo      Repository
	ready     func(context.Context, domain.Profile) error
}

func New(c config.Config, path, env string, r Repository, ready func(context.Context, domain.Profile) error) *Service {
	return &Service{cfg: c, path: path, env: env, repo: r, ready: ready}
}
func (s *Service) alias(ctx context.Context, c config.Config, a domain.App) (string, error) {
	alias, e := s.repo.AppProfileAlias(ctx, a.ID)
	if e != nil {
		return "", e
	}
	if alias == "" {
		alias = c.AppProfiles[a.Name]
	}
	if alias == "" && len(c.EngineProfiles) == 0 {
		alias = "mock"
	}
	return alias, nil
}
func (s *Service) resolve(ctx context.Context, c config.Config, a domain.App, in domain.Input) (domain.App, string, string, uint64, error) {
	alias, e := s.alias(ctx, c, a)
	if e != nil {
		return a, "", "", 0, e
	}
	source, version := "app", uint64(0)
	override := &domain.ChannelAgentProfile{Alias: alias}
	if in.ChatType == "group" && in.ChannelID != "" {
		v, err := s.repo.ChannelProfile(ctx, a.ID, in.ChannelID)
		if err != nil {
			return a, "", "", 0, err
		}
		version = v.Version
		if v.Override != nil {
			override = v.Override
			source = "group"
		}
	}
	a.Profile, e = Resolve(c, *override)
	if e == nil && in.ChatType != "group" && in.ChannelID != "" && c.Database.AdoptionManifest != "" {
		bound, readErr := s.repo.ActiveSession(ctx, in.ChannelID)
		if readErr != nil {
			return a, "", "", 0, readErr
		}
		if bound != nil && bound.Engine == "codex" && bound.WorkspaceDir == a.WorkspaceDir {
			catalog := bound.Profile.ToolCatalog
			legacy := catalog == "s05-feishu-v2" || catalog == "s06-schedule-v4" || catalog == "s13-feishu-doc-v3" || catalog == "s13-feishu-doc-v3-feishu-only"
			if legacy {
				if candidate, err := Resolve(c, domain.ChannelAgentProfile{Alias: alias, ToolCatalog: &catalog}); err == nil && candidate == bound.Profile {
					a.Profile = candidate
					source = "migration_binding"
				}
			}
		}
	}
	a.RuntimeError = ""
	return a, override.Alias, source, version, e
}
func (s *Service) ResolveApp(ctx context.Context, a domain.App, in domain.Input) (domain.App, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, _, _, _, e := s.resolve(ctx, s.cfg, a, in)
	return a, e
}

type ProfileView struct {
	ID          string `json:"id"`
	Engine      string `json:"engine"`
	Provider    string `json:"provider"`
	Model       string `json:"model"`
	Effort      string `json:"effort"`
	ToolCatalog string `json:"tool_catalog"`
}

func view(p domain.Profile) ProfileView {
	return ProfileView{p.ID, p.Engine, p.Provider, p.Model, p.ReasoningEffort, p.ToolCatalog}
}

type View struct {
	domain.ChannelProfile
	Source    string       `json:"source"`
	Alias     string       `json:"alias"`
	Effective ProfileView  `json:"effective"`
	Session   *ProfileView `json:"existing_session,omitempty"`
	NativeID  string       `json:"existing_native_id,omitempty"`
}

func (s *Service) show(ctx context.Context, a domain.App, channel string) (View, error) {
	cp, e := s.repo.ChannelProfile(ctx, a.ID, channel)
	if e != nil {
		return View{}, e
	}
	effective, alias, source, _, e := s.resolve(ctx, s.cfg, a, domain.Input{ChatType: "group", ChannelID: channel})
	if e != nil {
		return View{}, e
	}
	v := View{ChannelProfile: cp, Alias: alias, Source: source, Effective: view(effective.Profile)}
	session, e := s.repo.ActiveSession(ctx, channel)
	if e != nil {
		return View{}, e
	}
	if session != nil {
		p := view(session.Profile)
		v.Session = &p
		v.NativeID = session.NativeID
	}
	return v, nil
}
func (s *Service) Show(ctx context.Context, app, channel string) (View, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, e := s.repo.AppView(ctx, app)
	if e != nil {
		return View{}, e
	}
	return s.show(ctx, a.App, channel)
}
func (s *Service) Set(ctx context.Context, app, channel string, sel Selection, inherit bool) (View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, e := s.repo.AppView(ctx, app)
	if e != nil {
		return View{}, e
	}
	old, e := s.repo.ChannelProfile(ctx, a.App.ID, channel)
	if e != nil {
		return View{}, e
	}
	var want *domain.ChannelAgentProfile
	if !inherit {
		if sel.Alias == "" && sel.Engine == "" && sel.Provider == "" && sel.Model == "" && sel.Effort == nil && sel.ToolCatalog == nil {
			return View{}, errors.New("group_profile_change_empty")
		}
		want = &domain.ChannelAgentProfile{}
		if old.Override != nil {
			*want = *old.Override
		} else {
			want.Alias, e = s.alias(ctx, s.cfg, a.App)
			if e != nil {
				return View{}, e
			}
		}
		if sel.Alias != "" || sel.Engine != "" || sel.Provider != "" || sel.Model != "" {
			alias, err := Select(s.cfg, sel)
			if err != nil {
				return View{}, err
			}
			want = &domain.ChannelAgentProfile{Alias: alias}
			if sel.Alias != "" && sel.Model != "" {
				want.Model = &sel.Model
			}
		}
		if sel.Effort != nil {
			want.Effort = sel.Effort
		}
		if sel.ToolCatalog != nil {
			want.ToolCatalog = sel.ToolCatalog
		}
		p, err := Resolve(s.cfg, *want)
		if err != nil {
			return View{}, err
		}
		if s.ready != nil {
			if err = s.ready(ctx, p); err != nil {
				return View{}, err
			}
		}
	} else {
		alias, err := s.alias(ctx, s.cfg, a.App)
		if err != nil {
			return View{}, err
		}
		if _, err = s.cfg.ProfileByAlias(alias); err != nil {
			return View{}, err
		}
	}
	if e = s.repo.SetChannelProfile(ctx, old, want); e != nil {
		return View{}, e
	}
	return s.show(ctx, a.App, channel)
}

type Option struct {
	Alias string `json:"alias"`
	ProfileView
	Efforts []string `json:"efforts"`
}

func (s *Service) Options() []Option {
	s.mu.RLock()
	defer s.mu.RUnlock()
	names := make([]string, 0, len(s.cfg.EngineProfiles))
	for k := range s.cfg.EngineProfiles {
		names = append(names, k)
	}
	sort.Strings(names)
	result := make([]Option, 0, len(names))
	for _, alias := range names {
		p, e := s.cfg.ProfileByAlias(alias)
		if e != nil {
			continue
		}
		o := Option{Alias: alias, ProfileView: view(p), Efforts: []string{""}}
		for _, effort := range []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"} {
			if _, err := Resolve(s.cfg, domain.ChannelAgentProfile{Alias: alias, Effort: &effort}); err == nil {
				o.Efforts = append(o.Efforts, effort)
			}
		}
		result = append(result, o)
	}
	return result
}
func cold(c config.Config) config.Config {
	c.EngineProfiles = nil
	c.AppProfiles = nil
	c.ModelCatalog = nil
	c.ProviderConnections = nil
	return c
}
func (s *Service) Reload(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate, e := config.Load(s.path, s.env)
	if e != nil {
		return errors.New("reload_config_invalid")
	}
	apps, e := s.validateCandidate(ctx, candidate)
	if e != nil {
		return e
	}
	if e = s.repo.ApplyProfileChanges(ctx, apps); e != nil {
		return e
	}
	s.cfg = candidate
	return nil
}

// validateCandidate is shared with CRUD, but never activates App pending.
func (s *Service) validateCandidate(ctx context.Context, candidate config.Config) ([]storage.AppView, error) {
	if !reflect.DeepEqual(cold(s.cfg), cold(candidate)) {
		return nil, errors.New("reload_requires_restart_for_non_agent_changes")
	}
	if e := candidate.ValidateDefinitions(); e != nil {
		return nil, e
	}
	apps, e := s.repo.AppViews(ctx)
	if e != nil {
		return nil, e
	}
	for _, a := range apps {
		if a.Pending != nil {
			if !storage.ProfileOnly(a.AppSettings, *a.Pending) {
				return nil, errors.New("reload_pending_app_requires_restart")
			}
			p, err := candidate.ProfileByAlias(a.Pending.ProfileAlias)
			if err != nil {
				return nil, err
			}
			if a.Pending.App.Enabled && s.ready != nil {
				if err = s.ready(ctx, p); err != nil {
					return nil, err
				}
			}
		}
		alias := a.ProfileAlias
		if alias == "" {
			alias = candidate.AppProfiles[a.App.Name]
		}
		if alias == "" && len(candidate.EngineProfiles) == 0 {
			alias = "mock"
		}
		// Disabled Apps may deliberately have no daily route.
		if alias == "" && !a.App.Enabled {
			continue
		}
		p, err := candidate.ProfileByAlias(alias)
		if err != nil {
			return nil, err
		}
		if a.App.Enabled && s.ready != nil {
			if err = s.ready(ctx, p); err != nil {
				return nil, err
			}
		}
	}
	groups, e := s.repo.ChannelProfiles(ctx)
	if e != nil {
		return nil, e
	}
	for _, g := range groups {
		if g.Override != nil {
			p, err := Resolve(candidate, *g.Override)
			if err != nil {
				return nil, err
			}
			if s.ready != nil {
				if err = s.ready(ctx, p); err != nil {
					return nil, err
				}
			}
		}
	}
	return apps, nil
}
