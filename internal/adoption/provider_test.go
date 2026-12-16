package adoption

import (
	"encoding/json"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
	"path/filepath"
	"testing"
)

func TestMigrationRejectsSameProviderWithChangedRouteOrCredential(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "old.env")
	next := filepath.Join(dir, "new.env")
	for _, path := range []string{old, next} {
		if err := os.WriteFile(path, []byte("KEY=synthetic-a\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	tool := Tool{SourceEnv: old, TargetEnv: next}
	p := domain.Profile{Endpoint: "https://example.invalid", APIProtocol: "responses", CredentialRef: "KEY"}
	for _, tc := range []struct {
		url, wire, key string
		valid          bool
	}{
		{"https://example.invalid", "responses", "KEY", true},
		{"https://other.invalid", "responses", "KEY", false},
		{"https://example.invalid", "chat", "KEY", false},
		{"https://example.invalid", "responses", "OTHER_KEY", false},
	} {
		raw, _ := json.Marshal(map[string]any{"config": map[string]any{"model_provider": "anybot", "model_providers": map[string]any{"anybot": map[string]string{"base_url": tc.url, "wire_api": tc.wire, "env_key": tc.key}}}})
		if (tool.checkProvider(raw, p) == nil) != tc.valid {
			t.Fatal("route equivalence incorrectly accepted", tc.url, tc.wire, tc.key)
		}
		if tc.valid {
			if err := os.WriteFile(next, []byte("KEY=synthetic-b\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if tool.checkProvider(raw, p) == nil {
				t.Fatal("different credential value accepted")
			}
			if err := os.WriteFile(next, []byte("KEY=synthetic-a\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
}
