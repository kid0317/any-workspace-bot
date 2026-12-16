package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

// ProfileFor resolves one fixed startup snapshot; no provider fallback exists.
// Empty maps preserve the already-delivered S02 mock configuration format.
func (c Config) ProfileFor(app string) (domain.Profile, error) {
	if len(c.EngineProfiles) == 0 && len(c.AppProfiles) == 0 {
		return domain.Profile{ID: "mock-v1", Engine: "mock", RuntimeVersion: "builtin-v1", Provider: "none", Model: "deterministic"}, nil
	}
	alias, ok := c.AppProfiles[app]
	if !ok {
		return domain.Profile{}, errors.New("app_profile_missing")
	}
	return c.ProfileByAlias(alias)
}

// ProfileByAlias validates a configured route without changing existing snapshots.
func (c Config) ProfileByAlias(alias string) (domain.Profile, error) {
	if alias == "mock" {
		return domain.Profile{ID: "mock-v1", Engine: "mock", RuntimeVersion: "builtin-v1", Provider: "none", Model: "deterministic"}, nil
	}
	p, ok := c.EngineProfiles[alias]
	if !ok {
		return p, errors.New("profile_not_declared")
	}
	p, err := c.resolveProvider(p)
	if err != nil {
		return p, err
	}
	if p.ToolCatalog == "none" {
		p.ToolCatalog = ""
	}
	catalog, err := toolcatalog.Resolve(p.ToolCatalog)
	if err != nil {
		return p, err
	}
	protocol := map[string]string{"codex": "responses", "claude": "messages", "antigravity": "chat"}[p.Engine]
	_, hashErr := hex.DecodeString(p.RuntimeSHA256)
	if protocol == "" || p.RuntimeVersion == "" || !filepath.IsAbs(p.RuntimeExecutable) || !filepath.IsAbs(p.StateRoot) || len(p.RuntimeSHA256) != 64 || hashErr != nil || p.CredentialVersion == "" || (p.PermissionPolicy != "workspace-basic-v1" && p.PermissionPolicy != "local-full-v1") || p.MemoryPolicy != "session-only-v1" {
		return p, errors.New("profile_configuration_invalid")
	}
	if err := validateEffort(p); err != nil {
		return p, err
	}
	if p.RuntimeAddress != "" {
		if _, _, err := net.SplitHostPort(p.RuntimeAddress); err != nil || p.Engine != "codex" {
			return p, errors.New("remote_runtime_address_invalid")
		}
	}
	if p.NativeStateDir != "" && (p.Engine != "codex" || !filepath.IsAbs(p.NativeStateDir)) {
		return p, errors.New("native_state_directory_invalid")
	}
	if p.NativeProviderName != "" && (p.Engine != "codex" || !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(p.NativeProviderName) || (p.AuthMode == "local_login" && p.NativeProviderName != "openai")) {
		return p, errors.New("native_provider_name_invalid")
	}
	native := p.AuthMode == "local_login"
	if native {
		if p.Engine == "antigravity" {
			protocol = "acp"
		}
		providers := map[string]string{"codex": "openai", "claude": "anthropic", "antigravity": "google"}
		if p.Provider != providers[p.Engine] || p.ConnectionMode != "native_login" || p.APIProtocol != protocol || !filepath.IsAbs(p.AuthStateDir) || p.Endpoint != "" || p.CredentialRef != "" || strings.TrimSpace(p.Model) == "" || strings.TrimSpace(p.Model) != p.Model {
			return p, errors.New("native_profile_configuration_invalid")
		}
	} else {
		u, parseErr := url.Parse(p.Endpoint)
		if (p.AuthMode != "" && p.AuthMode != "api_key") || p.AuthStateDir != "" || p.APIProtocol != protocol || parseErr != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !environmentName.MatchString(p.CredentialRef) {
			return p, errors.New("profile_configuration_invalid")
		}
		if len(c.ModelCatalog) == 0 && (p.Provider != "glm" || p.Model != "glm-5.3") && (p.Provider != "deepseek" || p.Model != "deepseek-v4.1-flash-1017") {
			return p, errors.New("provider_model_mismatch")
		}
		if len(c.ModelCatalog) > 0 && (p.Provider == "" || strings.TrimSpace(p.Provider) != p.Provider || p.Model == "" || strings.TrimSpace(p.Model) != p.Model) {
			return p, errors.New("provider_model_mismatch")
		}
		modes := map[string]string{"codex": "fc_responses", "claude": "fc_messages", "antigravity": "local_openai_fc_tool_choice_auto"}
		if p.ConnectionMode != modes[p.Engine] {
			return p, errors.New("connection_mode_mismatch")
		}
	}
	if p.Engine != "codex" && (!filepath.IsAbs(p.PythonExecutable) || !filepath.IsAbs(p.RunnerPath) || (!(native && p.Engine == "antigravity") && p.SDKVersion == "")) {
		return p, errors.New("runner_configuration_invalid")
	}
	if p.Engine == "antigravity" && p.AgentBehavior != "autonomous" {
		return p, errors.New("agent_behavior_invalid")
	}
	if strings.TrimSpace(alias) != alias || strings.ContainsAny(alias, "/@\\") {
		return p, errors.New("profile_alias_invalid")
	}
	p.InputPolicy, err = c.inputPolicy(p)
	if err != nil {
		return p, err
	}
	p.ID = ""
	raw, _ := json.Marshal(p)
	if len(catalog) > 0 {
		definitions, _ := json.Marshal(catalog)
		raw = append(raw, definitions...)
		if p.Engine == "codex" {
			wire, err := toolcatalog.CodexSpecs(p.ToolCatalog)
			if err != nil {
				return p, err
			}
			visible, _ := json.Marshal(wire)
			raw = append(raw, visible...)
		}
	}
	digest := sha256.Sum256(raw)
	p.ID = alias + "@" + hex.EncodeToString(digest[:])
	return p, nil
}
