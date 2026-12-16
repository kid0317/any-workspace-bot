package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

func TestToolCatalogPreservesZeroToolProfileIdentity(t *testing.T) {
	p := domain.Profile{Engine: "codex", RuntimeVersion: "0.166.0", RuntimeExecutable: "/pinned/codex", RuntimeSHA256: strings.Repeat("a", 64), Provider: "glm", Model: "glm-5.3", Endpoint: "https://example.invalid", APIProtocol: "responses", ConnectionMode: "fc_responses", CredentialRef: "MODEL_KEY", CredentialVersion: "v1", StateRoot: "/private/state", PermissionPolicy: "workspace-basic-v1", MemoryPolicy: "session-only-v1"}
	c := Config{EngineProfiles: map[string]domain.Profile{"main": p}, AppProfiles: map[string]string{"child": "main"}}
	base, err := c.ProfileFor("child")
	if err != nil {
		t.Fatal(err)
	}
	// Fixed S03 JSON digest: adding an omitted empty field must not version it.
	const oldID = "main@77d9f6d96568121783fd0a74f53b9e16d9c06247eaa52849b0e2dcab22270558"
	if base.ID != oldID {
		t.Fatalf("zero-tool profile changed: %s", base.ID)
	}
	p.ToolCatalog = "none"
	c.EngineProfiles["main"] = p
	none, err := c.ProfileFor("child")
	if err != nil || none.ID != base.ID || none.ToolCatalog != "" {
		t.Fatalf("none must normalize before snapshot: %v %s", err, none.ID)
	}
	p.ToolCatalog = "feishu28-v1"
	c.EngineProfiles["main"] = p
	full, err := c.ProfileFor("child")
	if err != nil || full.ID == base.ID || full.ToolCatalog != p.ToolCatalog {
		t.Fatalf("tool catalog must version profile: %v", err)
	}
	// Codex persists the supplied tool definitions in its native Thread. A wire
	// schema repair must not accidentally resume the old, incorrectly typed one.
	oldRaw, _ := json.Marshal(p)
	canonical, _ := json.Marshal(toolcatalog.All())
	oldDigest := sha256.Sum256(append(oldRaw, canonical...))
	if full.ID == "main@"+hex.EncodeToString(oldDigest[:]) {
		t.Fatal("Codex profile ignores its actual wire tool schema")
	}
	p.ToolCatalog = "unimplemented"
	c.EngineProfiles["main"] = p
	if _, err := c.ProfileFor("child"); err == nil {
		t.Fatal("unknown catalog accepted")
	}
}
