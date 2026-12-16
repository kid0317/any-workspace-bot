package channelconfig

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"gopkg.in/yaml.v3"
)

func TestCatalogCRUDProtectsReferencesAndDoesNotActivatePending(t *testing.T) {
	s, r := testService(t)
	dir := t.TempDir()
	s.path = filepath.Join(dir, "config.yaml")
	s.env = filepath.Join(dir, "env")
	c := fixture()
	c.Database = config.Database{Host: "127.0.0.1", Name: config.DevelopmentDatabase, User: "fixture", PasswordEnv: "TEST_PASSWORD"}
	raw, _ := yaml.Marshal(c)
	_ = os.WriteFile(s.path, raw, 0640)
	_ = os.WriteFile(s.env, []byte("TEST_PASSWORD=fixture\n"), 0600)
	var e error
	s.cfg, e = config.Load(s.path, s.env)
	if e != nil {
		t.Fatal(e)
	}
	pending := r.apps[0].AppSettings
	pending.ProfileAlias = "other"
	pending.App.Model = "deepseek-v4.1-flash-1017"
	r.apps[0].Pending = &pending
	ctx := context.Background()
	edit := func(ch config.DefinitionChange) {
		t.Helper()
		if _, e := s.EditDefinition(ctx, ch); e != nil {
			t.Fatal(e)
		}
	}
	edit(config.DefinitionChange{Kind: "profile", Operation: "create", Name: "temporary", From: "main"})
	if r.apps[0].ProfileAlias != "main" || r.apps[0].Pending == nil {
		t.Fatal("CRUD activated unrelated pending")
	}
	r.groups["one"] = domain.ChannelProfile{AppID: "app", ChannelID: "one", Override: &domain.ChannelAgentProfile{Alias: "temporary"}}
	saved, _ := os.ReadFile(s.path)
	for _, ch := range []config.DefinitionChange{
		{Kind: "profile", Operation: "delete", Name: "temporary"},
		{Kind: "profile", Operation: "delete", Name: "other"},
		{Kind: "profile", Operation: "update", Name: "temporary", Spec: "reasoning_effort: broken\n"},
	} {
		if _, e = s.EditDefinition(ctx, ch); e == nil {
			t.Fatal("reference or invalid edit accepted")
		}
		current, _ := os.ReadFile(s.path)
		if string(saved) != string(current) {
			t.Fatal("failed edit wrote source")
		}
	}
	old, _ := s.ResolveApp(ctx, r.apps[0].App, domain.Input{ChatType: "group", ChannelID: "one"})
	edit(config.DefinitionChange{Kind: "profile", Operation: "update", Name: "temporary", Spec: "reasoning_effort: low\n"})
	now, _ := s.ResolveApp(ctx, r.apps[0].App, domain.Input{ChatType: "group", ChannelID: "one"})
	if now.Profile.ReasoningEffort != "low" || old.Profile.ReasoningEffort != "high" || now.Profile.ID == old.Profile.ID {
		t.Fatal("hot update mutated old snapshot")
	}
	if info, _ := os.Stat(s.path); info.Mode().Perm() != 0640 {
		t.Fatal("file mode changed")
	}
	r.groups["one"] = domain.ChannelProfile{AppID: "app", ChannelID: "one"}
	edit(config.DefinitionChange{Kind: "profile", Operation: "delete", Name: "temporary"})
	// A disabled unbound App can still have a pending route that needs validation.
	r.apps[0].App.Name = "unmapped"
	r.apps[0].App.Enabled = false
	r.apps[0].ProfileAlias = ""
	pending = r.apps[0].AppSettings
	pending.ProfileAlias = "missing"
	r.apps[0].Pending = &pending
	if _, e = s.EditDefinition(ctx, config.DefinitionChange{Kind: "profile", Operation: "create", Name: "another", From: "main"}); e == nil {
		t.Fatal("disabled App pending reference skipped")
	}
}

func TestProviderReferenceSelectionAndModelDeleteProtection(t *testing.T) {
	c := fixture()
	p := c.EngineProfiles["main"]
	c.ProviderConnections = map[string]config.ProviderConnection{"connection": {Provider: p.Provider, Endpoint: p.Endpoint, APIProtocol: p.APIProtocol, ConnectionMode: p.ConnectionMode, CredentialRef: p.CredentialRef, CredentialVersion: p.CredentialVersion}}
	p.ProviderRef = "connection"
	p.Provider = ""
	p.Endpoint = ""
	p.APIProtocol = ""
	p.ConnectionMode = ""
	p.CredentialRef = ""
	p.CredentialVersion = ""
	c.EngineProfiles["main"] = p
	alias, e := Select(c, Selection{Engine: "codex", Provider: "glm", Model: "glm-5.3"})
	if e != nil || alias != "main" {
		t.Fatal("raw Provider used for reference selection", alias, e)
	}
	c.ModelCatalog = map[string]config.ModelSpec{"glm/glm-5.3": {Inputs: []string{"text"}}, "deepseek/deepseek-v4.1-flash-1017": {Inputs: []string{"text"}}}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	env := filepath.Join(dir, "env")
	c.Database = config.Database{Host: "127.0.0.1", Name: config.DevelopmentDatabase, User: "fixture", PasswordEnv: "TEST_PASSWORD"}
	raw, _ := yaml.Marshal(c)
	_ = os.WriteFile(path, raw, 0600)
	_ = os.WriteFile(env, []byte("TEST_PASSWORD=fixture\n"), 0600)
	for _, ch := range []config.DefinitionChange{{Kind: "provider", Operation: "delete", Name: "connection"}, {Kind: "model", Operation: "delete", Name: "glm/glm-5.3"}} {
		if _, _, e = config.PrepareDefinition(path, env, ch); e == nil || !strings.Contains(e.Error(), "referenced") {
			t.Fatal("reference delete accepted", e)
		}
	}
}
