package channelconfig

import (
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"strings"
	"testing"
)

func fixture() config.Config {
	p := domain.Profile{Engine: "codex", RuntimeVersion: "0.166.0", RuntimeExecutable: "/pinned/codex", RuntimeSHA256: strings.Repeat("a", 64), Provider: "glm", Model: "glm-5.3", Endpoint: "https://example.invalid", APIProtocol: "responses", ConnectionMode: "fc_responses", CredentialRef: "MODEL_KEY", CredentialVersion: "v1", StateRoot: "/private/state", PermissionPolicy: "local-full-v1", MemoryPolicy: "session-only-v1", ReasoningEffort: "high"}
	q := p
	q.Provider = "deepseek"
	q.Model = "deepseek-v4.1-flash-1017"
	return config.Config{EngineProfiles: map[string]domain.Profile{"main": p, "other": q}, AppProfiles: map[string]string{"child": "main"}}
}
func TestResolvePinsGroupAndRejectsInvalidWithoutFallback(t *testing.T) {
	c := fixture()
	effort := "low"
	base := domain.ChannelAgentProfile{Alias: "main", Effort: &effort}
	p, err := Resolve(c, base)
	if err != nil || p.ReasoningEffort != "low" {
		t.Fatal(p, err)
	}
	c.AppProfiles["child"] = "other"
	again, _ := Resolve(c, base)
	if again != p {
		t.Fatal("group followed App")
	}
	if c.EngineProfiles["main"].ReasoningEffort != "high" {
		t.Fatal("mutated published map")
	}
	bad := "wrong"
	base.Effort = &bad
	if _, err = Resolve(c, base); err == nil {
		t.Fatal("invalid effort accepted")
	}
	base.Alias = "missing"
	if _, err = Resolve(c, base); err == nil {
		t.Fatal("implicit fallback")
	}
}
func TestSelectionRequiresUniqueConfiguredRoute(t *testing.T) {
	c := fixture()
	if _, err := Select(c, Selection{Engine: "codex"}); err == nil {
		t.Fatal("ambiguous route guessed")
	}
	a, err := Select(c, Selection{Engine: "codex", Provider: "deepseek", Model: "deepseek-v4.1-flash-1017"})
	if err != nil || a != "other" {
		t.Fatal(a, err)
	}
	if _, err = Select(c, Selection{Provider: "unknown"}); err == nil {
		t.Fatal("unknown route guessed")
	}
}
