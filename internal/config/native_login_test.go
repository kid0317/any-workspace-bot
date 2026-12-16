package config

import (
	"encoding/json"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"strings"
	"testing"
)

func nativeFixture(engine string) domain.Profile {
	return domain.Profile{Engine: engine, Provider: map[string]string{"codex": "openai", "claude": "anthropic", "antigravity": "google"}[engine], Model: "native-model", APIProtocol: map[string]string{"codex": "responses", "claude": "messages", "antigravity": "acp"}[engine], ConnectionMode: "native_login", AuthMode: "local_login", AuthStateDir: "/existing/native-account", CredentialVersion: "login-v1", RuntimeVersion: "fixture", RuntimeExecutable: "/pinned/runtime", RuntimeSHA256: strings.Repeat("a", 64), StateRoot: "/private/bot-state", PermissionPolicy: "workspace-basic-v1", MemoryPolicy: "session-only-v1", PythonExecutable: "/pinned/python", RunnerPath: "/pinned/runner", SDKVersion: "fixture", AgentBehavior: "autonomous", ToolCatalog: "feishu28-v1"}
}

func TestNativeLoginProfilesDoNotRequireThirdPartyKeys(t *testing.T) {
	for _, engine := range []string{"codex", "claude", "antigravity"} {
		t.Run(engine, func(t *testing.T) {
			p := nativeFixture(engine)
			if engine == "antigravity" {
				p.SDKVersion = ""
			}
			c := Config{EngineProfiles: map[string]domain.Profile{"native": p}, AppProfiles: map[string]string{"app": "native"}}
			got, err := c.ProfileFor("app")
			if err != nil {
				t.Fatalf("native route rejected: %v", err)
			}
			if got.Provider != p.Provider || got.AuthStateDir != p.AuthStateDir || got.CredentialRef != "" {
				t.Fatal("native identity changed")
			}
			for _, alter := range []func(*domain.Profile){func(p *domain.Profile) { p.Provider = "glm" }, func(p *domain.Profile) { p.AuthStateDir = "relative" }, func(p *domain.Profile) { p.CredentialRef = "UNEXPECTED_KEY" }, func(p *domain.Profile) { p.Endpoint = "https://third-party.invalid" }, func(p *domain.Profile) { p.Model = "" }} {
				bad := p
				alter(&bad)
				c.EngineProfiles["native"] = bad
				if _, err = c.ProfileFor("app"); err == nil {
					t.Fatalf("mixed authentication accepted: %+v", bad)
				}
			}
		})
	}
}

func TestEmptyNativeFieldsDoNotChangeOldProfileSerialization(t *testing.T) {
	old := `{"Engine":"codex","RuntimeVersion":"0.166.0","Provider":"glm","Model":"glm-5.3","Endpoint":"https://example.invalid"}`
	var p domain.Profile
	if json.Unmarshal([]byte(old), &p) != nil {
		t.Fatal("old snapshot rejected")
	}
	raw, _ := json.Marshal(p)
	if strings.Contains(string(raw), "AuthMode") || strings.Contains(string(raw), "AuthStateDir") {
		t.Fatal("empty native fields changed legacy fingerprint")
	}
}
