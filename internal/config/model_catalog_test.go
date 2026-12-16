package config

import (
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"testing"
)

func TestCatalogResolvesEffectiveRouteWithoutChangingUnrelatedProfiles(t *testing.T) {
	p := nativeFixture("codex")
	p.Model = "native-model"
	c := Config{EngineProfiles: map[string]domain.Profile{"native": p}, AppProfiles: map[string]string{"app": "native"}}
	old, err := c.ProfileFor("app")
	if err != nil {
		t.Fatal(err)
	}
	c.ModelCatalog = map[string]ModelSpec{"openai/native-model": {Inputs: []string{"text", "image"}, FileAccess: "local_tools", ImageRoutes: map[string]ImageRoute{"codex/native_login": {RuntimeVersion: p.RuntimeVersion, SDKVersion: p.SDKVersion, Status: "verified"}}}}
	ready, err := c.ProfileFor("app")
	if err != nil || !ready.SupportsFiles() || !ready.SupportsImages() || ready.ID == old.ID {
		t.Fatalf("catalog not resolved: %+v %v", ready, err)
	}
	c.ModelCatalog["other/unused"] = ModelSpec{Inputs: []string{"text"}}
	again, err := c.ProfileFor("app")
	if err != nil || again != ready {
		t.Fatal("unrelated model changed profile")
	}
	s := c.ModelCatalog["openai/native-model"]
	route := s.ImageRoutes["codex/native_login"]
	route.Status = "preview"
	s.ImageRoutes["codex/native_login"] = route
	unverified, err := c.ProfileFor("app")
	if err != nil || unverified.SupportsImages() {
		t.Fatal("unverified route enabled images")
	}
	if old.SupportsFiles() || old.SupportsImages() {
		t.Fatal("legacy text-only snapshot silently upgraded")
	}
}

func TestExplicitCatalogCanSelectAnAdditionalModelWithExistingProtocol(t *testing.T) {
	p := nativeFixture("codex")
	p.AuthMode, p.AuthStateDir = "", ""
	p.Provider, p.Model = "example", "explicit-model"
	p.APIProtocol, p.ConnectionMode = "responses", "fc_responses"
	p.Endpoint = "https://provider.invalid"
	p.CredentialRef = "EXAMPLE_KEY"
	c := Config{EngineProfiles: map[string]domain.Profile{"example": p}, AppProfiles: map[string]string{"app": "example"}}
	if _, err := c.ProfileFor("app"); err == nil {
		t.Fatal("legacy whitelist silently broadened")
	}
	c.ModelCatalog = map[string]ModelSpec{"example/explicit-model": {Inputs: []string{"text"}, FileAccess: "local_tools"}}
	configured, err := c.ProfileFor("app")
	if err != nil || !configured.SupportsFiles() || configured.SupportsImages() {
		t.Fatal("central catalog did not select explicit model", err)
	}
	p.APIProtocol = "messages"
	c.EngineProfiles["example"] = p
	if _, err = c.ProfileFor("app"); err == nil {
		t.Fatal("catalog bypassed engine/protocol validation")
	}
}
