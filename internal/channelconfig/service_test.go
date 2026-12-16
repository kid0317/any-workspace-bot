package channelconfig

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"gopkg.in/yaml.v3"
)

type repository struct {
	apps    []storage.AppView
	groups  map[string]domain.ChannelProfile
	session *domain.Session
}

func (r *repository) AppView(_ context.Context, id string) (storage.AppView, error) {
	for _, v := range r.apps {
		if id == v.App.ID || id == v.App.Name {
			return v, nil
		}
	}
	return storage.AppView{}, errors.New("app_not_found")
}
func (r *repository) AppViews(context.Context) ([]storage.AppView, error) { return r.apps, nil }
func (r *repository) AppProfileAlias(ctx context.Context, id string) (string, error) {
	v, e := r.AppView(ctx, id)
	return v.ProfileAlias, e
}
func (r *repository) ApplyProfileChanges(context.Context, []storage.AppView) error {
	for i := range r.apps {
		if r.apps[i].Pending != nil {
			r.apps[i].AppSettings = *r.apps[i].Pending
			r.apps[i].Pending = nil
		}
	}
	return nil
}
func (r *repository) ChannelProfile(_ context.Context, app, ch string) (domain.ChannelProfile, error) {
	v, ok := r.groups[ch]
	if !ok || v.AppID != app {
		return v, errors.New("group_channel_not_found")
	}
	return v, nil
}
func (r *repository) ChannelProfiles(context.Context) ([]domain.ChannelProfile, error) {
	var all []domain.ChannelProfile
	for _, v := range r.groups {
		if v.Override != nil {
			all = append(all, v)
		}
	}
	return all, nil
}
func (r *repository) SetChannelProfile(_ context.Context, old domain.ChannelProfile, p *domain.ChannelAgentProfile) error {
	if r.groups[old.ChannelID].Version != old.Version {
		return errors.New("group_profile_changed_retry")
	}
	old.Override = p
	old.Version++
	r.groups[old.ChannelID] = old
	return nil
}
func (r *repository) ActiveSession(context.Context, string) (*domain.Session, error) {
	return r.session, nil
}
func testService(t *testing.T) (*Service, *repository) {
	t.Helper()
	r := &repository{apps: []storage.AppView{{AppSettings: storage.AppSettings{App: domain.App{ID: "app", Name: "child", Enabled: true}, ProfileAlias: "main"}}}, groups: map[string]domain.ChannelProfile{"one": {AppID: "app", ChannelID: "one"}, "two": {AppID: "app", ChannelID: "two"}}}
	return New(fixture(), "", "", r, nil), r
}
func TestGroupSetIsolationInheritanceAndSessionSnapshot(t *testing.T) {
	s, r := testService(t)
	ctx := context.Background()
	initial, e := s.Show(ctx, "app", "one")
	if e != nil || initial.Source != "app" {
		t.Fatal(initial, e)
	}
	p, _ := s.cfg.ProfileByAlias("main")
	r.session = &domain.Session{Profile: p, NativeID: "old-native"}
	empty := ""
	v, e := s.Set(ctx, "app", "one", Selection{Alias: "other", Effort: &empty}, false)
	if e != nil || v.Source != "group" || v.Effective.Provider != "deepseek" || v.Effective.Effort != "" || v.Session.Provider != "glm" {
		t.Fatal(v, e)
	}
	second, _ := s.Show(ctx, "app", "two")
	if second.Source != "app" || second.Effective.Provider != "glm" {
		t.Fatal(second)
	}
	r.apps[0].ProfileAlias = "other"
	low := "low"
	if _, e = s.Set(ctx, "app", "two", Selection{Effort: &low}, false); e != nil {
		t.Fatal(e)
	}
	r.apps[0].ProfileAlias = "main"
	second, _ = s.Show(ctx, "app", "two")
	if second.Alias != "other" {
		t.Fatal("effort-only lost independent baseline")
	}
	before := r.groups["one"]
	bad := "wrong"
	if _, e = s.Set(ctx, "app", "one", Selection{Effort: &bad}, false); e == nil || r.groups["one"].Version != before.Version {
		t.Fatal("invalid change wrote state")
	}
	if _, e = s.Show(ctx, "wrong-app", "one"); e == nil {
		t.Fatal("cross-app accepted")
	}
	if _, e = s.Set(ctx, "app", "p2p", Selection{Alias: "main"}, false); e == nil {
		t.Fatal("non-group accepted")
	}
	v, e = s.Set(ctx, "app", "one", Selection{}, true)
	if e != nil || v.Source != "app" || v.Override != nil || v.Effective.Provider != "glm" || v.NativeID != "old-native" {
		t.Fatal(v, e)
	}
}
func TestReloadValidatesBeforePublishingAndPreservesOldSnapshot(t *testing.T) {
	s, r := testService(t)
	ctx := context.Background()
	dir := t.TempDir()
	s.path = filepath.Join(dir, "config.yaml")
	s.env = filepath.Join(dir, "env")
	c := fixture()
	c.Database = config.Database{Host: "127.0.0.1", Name: config.DevelopmentDatabase, User: "fixture", PasswordEnv: "TEST_PASSWORD"}
	c.Logging.Directory = filepath.Join(dir, "logs")
	raw, _ := yaml.Marshal(c)
	if e := os.WriteFile(s.path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	_ = os.WriteFile(s.env, []byte("TEST_PASSWORD=fixture\n"), 0600)
	loaded, e := config.Load(s.path, s.env)
	if e != nil {
		t.Fatal(e)
	}
	s.cfg = loaded
	old, _ := s.ResolveApp(ctx, r.apps[0].App, domain.Input{ChatType: "group", ChannelID: "one"})
	changed := strings.ReplaceAll(string(raw), "reasoning_effort: high", "reasoning_effort: low")
	_ = os.WriteFile(s.path, []byte(changed), 0600)
	if e = s.Reload(ctx); e != nil {
		t.Fatal(e)
	}
	current, _ := s.ResolveApp(ctx, r.apps[0].App, domain.Input{ChatType: "group", ChannelID: "one"})
	if current.Profile.ReasoningEffort != "low" || old.Profile.ReasoningEffort != "high" || current.Profile.ID == old.Profile.ID {
		t.Fatal("reload failed or mutated snapshot")
	}
	_ = os.WriteFile(s.path, []byte(strings.ReplaceAll(changed, "reasoning_effort: low", "reasoning_effort: invalid")), 0600)
	if e = s.Reload(ctx); e == nil {
		t.Fatal("invalid reload accepted")
	}
	still, _ := s.ResolveApp(ctx, r.apps[0].App, domain.Input{})
	if still.Profile != current.Profile {
		t.Fatal("invalid reload published")
	}
	_ = os.WriteFile(s.path, []byte(changed), 0600)
	pending := r.apps[0].AppSettings
	pending.ProfileAlias = "other"
	pending.App.Model = "deepseek-v4.1-flash-1017" // Existing App CLI derives this when selecting an alias.
	r.apps[0].Pending = &pending
	if e = s.Reload(ctx); e != nil {
		t.Fatal(e)
	}
	switched, _ := s.ResolveApp(ctx, r.apps[0].App, domain.Input{})
	if switched.Profile.Provider != "deepseek" {
		t.Fatal("App pending not activated")
	}
	pending = r.apps[0].AppSettings
	pending.App.WorkspaceDir = "/changed"
	r.apps[0].Pending = &pending
	if e = s.Reload(ctx); e == nil || r.apps[0].Pending == nil {
		t.Fatal("non-profile pending applied")
	}
}
