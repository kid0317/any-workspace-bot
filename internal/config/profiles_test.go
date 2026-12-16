package config

import (
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"strings"
	"testing"
)

func TestProfileVersionAndFixedRoute(t *testing.T) {
	p := domain.Profile{Engine: "codex", RuntimeVersion: "0.166.0", RuntimeExecutable: "/pinned/codex", RuntimeSHA256: strings.Repeat("a", 64), Provider: "glm", Model: "glm-5.3", Endpoint: "https://example.invalid", APIProtocol: "responses", ConnectionMode: "fc_responses", CredentialRef: "MODEL_KEY", CredentialVersion: "v1", StateRoot: "/private/state", PermissionPolicy: "workspace-basic-v1", MemoryPolicy: "session-only-v1"}
	c := Config{EngineProfiles: map[string]domain.Profile{"main": p}, AppProfiles: map[string]string{"child": "main"}}
	first, err := c.ProfileFor("child")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(first.ID, "main@") || first.Engine != "codex" || first.Model != p.Model {
		t.Fatalf("unexpected route: %+v", first)
	}
	changed := p
	changed.Endpoint = "https://other.invalid"
	c.EngineProfiles["main"] = changed
	second, err := c.ProfileFor("child")
	if err != nil || second.ID == first.ID {
		t.Fatal("effective config change must create a new version")
	}
	if _, err = c.ProfileFor("unbound"); err == nil {
		t.Fatal("missing binding must not fallback")
	}
	c.AppProfiles["child"] = "missing"
	if _, err = c.ProfileFor("child"); err == nil {
		t.Fatal("unknown profile must not fallback")
	}
}

func TestProfileRejectsProviderAndProtocolMismatch(t *testing.T) {
	c := Config{EngineProfiles: map[string]domain.Profile{"wrong": {Engine: "claude", Provider: "glm", Model: "deepseek-v4.1-flash-1017"}}, AppProfiles: map[string]string{"child": "wrong"}}
	if _, err := c.ProfileFor("child"); err == nil {
		t.Fatal("invalid configured route was accepted")
	}
}
