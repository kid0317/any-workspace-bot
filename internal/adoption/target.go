package adoption

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"gopkg.in/yaml.v3"
	"os"
	"path/filepath"
)

// PrepareTarget expands one explicitly supplied equivalent runtime template to
// every old App. Operators do not recreate Apps or their IDs one by one.
func (t Tool) PrepareTarget(ctx context.Context, baseAlias string) (Tool, error) {
	base, err := t.Config.ProfileByAlias(baseAlias)
	if err != nil || base.Engine != "codex" {
		return t, errors.New("equivalent_codex_base_profile_required")
	}
	raw, err := os.ReadFile(t.SourceConfig)
	if err != nil {
		return t, err
	}
	var source struct {
		FeishuActions struct {
			Enabled bool `yaml:"enabled"`
		} `yaml:"feishu_actions"`
		Schedule struct {
			Enabled bool `yaml:"enabled"`
		} `yaml:"schedule"`
	}
	if yaml.Unmarshal(raw, &source) != nil {
		return t, errors.New("source_configuration_invalid")
	}
	catalog := ""
	if source.FeishuActions.Enabled && source.Schedule.Enabled {
		catalog = "s13-feishu-doc-v3"
	} else if source.FeishuActions.Enabled {
		catalog = "s13-feishu-doc-v3-feishu-only"
	} else if source.Schedule.Enabled {
		catalog = "s06-schedule-v4"
	}
	apps, err := t.Store.ListApps(ctx)
	if err != nil {
		return t, err
	}
	if t.Config.AppProfiles == nil {
		t.Config.AppProfiles = map[string]string{}
	}
	if t.Config.ModelCatalog == nil {
		t.Config.ModelCatalog = map[string]config.ModelSpec{}
	}
	for _, app := range apps {
		p := base
		p.Model = app.Model
		p.ReasoningEffort = app.ReasoningEffort
		p.ToolCatalog = catalog
		alias := legacyAlias(p)
		t.Config.EngineProfiles[alias] = p
		t.Config.AppProfiles[app.Name] = alias
		key := p.Provider + "/" + p.Model
		if _, ok := t.Config.ModelCatalog[key]; !ok {
			t.Config.ModelCatalog[key] = config.ModelSpec{Inputs: []string{"text"}, FileAccess: "local_tools"}
		}
	}
	t.Config.Database.AdoptionManifest = t.ManifestPath
	generated := filepath.Join(filepath.Dir(t.ManifestPath), "target.generated.yaml")
	if err = os.MkdirAll(filepath.Dir(generated), 0700); err != nil {
		return t, err
	}
	if _, err = os.Stat(generated); !os.IsNotExist(err) {
		return t, errors.New("generated_target_already_exists")
	}
	body, err := yaml.Marshal(t.Config)
	if err != nil {
		return t, err
	}
	if err = os.WriteFile(generated, body, 0600); err != nil {
		return t, err
	}
	t.TargetConfig = generated
	t.Config, err = config.LoadForMigration(generated, t.TargetEnv)
	return t, err
}

// Identical routes share an App Server pool; App/channel ownership remains in
// the session binding. Do not change ProfileByAlias's existing ID contract.
func legacyAlias(p domain.Profile) string {
	raw, _ := json.Marshal(p)
	return fmt.Sprintf("legacy-%x", sha256.Sum256(raw))
}
