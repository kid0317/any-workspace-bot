package config

import (
	"encoding/json"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"gopkg.in/yaml.v3"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestFullExecutionEffortAndSnapshotCompatibility(t *testing.T) {
	p := nativeFixture("codex")
	c := Config{EngineProfiles: map[string]domain.Profile{"main": p}}
	before, err := c.ProfileByAlias("main")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(p)
	if strings.Contains(string(raw), "ReasoningEffort") {
		t.Fatal("empty field changed existing snapshot")
	}
	p.PermissionPolicy = "local-full-v1"
	p.ReasoningEffort = "high"
	c.EngineProfiles["main"] = p
	full, err := c.ProfileByAlias("main")
	if err != nil {
		t.Fatal(err)
	}
	if full.ID == before.ID || full.ReasoningEffort != "high" {
		t.Fatal("effective effort missing from version")
	}
	p.ReasoningEffort = "invented"
	c.EngineProfiles["main"] = p
	if _, err = c.ProfileByAlias("main"); err == nil {
		t.Fatal("invalid effort accepted")
	}
	p = nativeFixture("claude")
	p.ReasoningEffort = "max"
	c.EngineProfiles["main"] = p
	if _, err = c.ProfileByAlias("main"); err != nil {
		t.Fatal(err)
	}
	p.ReasoningEffort = "minimal"
	c.EngineProfiles["main"] = p
	if _, err = c.ProfileByAlias("main"); err == nil {
		t.Fatal("Claude cannot express minimal effort")
	}
}

func TestNativeGoogleEffortUsesAdvertisedLevels(t *testing.T) {
	p := nativeFixture("antigravity")
	for _, level := range []string{"", "low", "medium", "high", "xhigh"} {
		p.ReasoningEffort = level
		if err := validateEffort(p); err != nil {
			t.Fatalf("advertised %q rejected: %v", level, err)
		}
	}
	for _, level := range []string{"none", "max"} {
		p.ReasoningEffort = level
		if validateEffort(p) == nil {
			t.Fatalf("unadvertised %q accepted into a live group configuration", level)
		}
	}
}

func TestDefinitionEffortPreservesOtherConfigAndRejectsUnsupportedRoute(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "fixture")
	native := nativeFixture("codex")
	section, err := yaml.Marshal(map[string]any{"engine_profiles": map[string]domain.Profile{"main": native}})
	if err != nil {
		t.Fatal(err)
	}
	path, env := fixture(t, "", validYAML+string(section))
	set := func(effort string) (domain.Profile, error) {
		spec, _ := json.Marshal(map[string]string{"reasoning_effort": effort})
		raw, c, e := PrepareDefinition(path, env, DefinitionChange{Kind: "profile", Operation: "update", Name: "main", Spec: string(spec)})
		if e != nil {
			return domain.Profile{}, e
		}
		if e = SaveDefinitions(path, raw); e != nil {
			return domain.Profile{}, e
		}
		return c.ProfileByAlias("main")
	}
	before, err := Load(path, env)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := set("high")
	if err != nil || changed.ReasoningEffort != "high" {
		t.Fatal(changed, err)
	}
	loaded, err := Load(path, env)
	if err != nil || loaded.Database != before.Database || !reflect.DeepEqual(loaded.Timeouts, before.Timeouts) {
		t.Fatal("unrelated config changed", err)
	}
	saved, _ := os.ReadFile(path)
	if _, err = set("invented"); err == nil {
		t.Fatal("bad setting written")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(saved) {
		t.Fatal("invalid setting changed config")
	}
	reset, err := set("")
	if err != nil {
		t.Fatal(err)
	}
	original, _ := before.ProfileByAlias("main")
	if reset.ID != original.ID {
		t.Fatal("reset changed original profile identity")
	}
}
