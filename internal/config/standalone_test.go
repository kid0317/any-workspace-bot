package config

import (
	"strings"
	"testing"
)

func TestStandaloneDatabaseNamesAndExplicitAdoption(t *testing.T) {
	for _, name := range []string{"any_workspace_bot", "personal_bot_42"} {
		p, e := fixture(t, "ANYBOT_TEST_PASSWORD=fixture\n", strings.Replace(validYAML, DevelopmentDatabase, name, 1))
		if _, err := Load(p, e); err != nil {
			t.Fatalf("new standalone database %s: %v", name, err)
		}
	}
	for _, name := range []string{"mysql", "sys", "information_schema", "performance_schema"} {
		p, e := fixture(t, "ANYBOT_TEST_PASSWORD=fixture\n", strings.Replace(validYAML, DevelopmentDatabase, name, 1))
		if _, err := Load(p, e); err == nil {
			t.Fatalf("system database %s accepted", name)
		}
	}
	p, e := fixture(t, "ANYBOT_TEST_PASSWORD=fixture\n", strings.Replace(validYAML, "database:\n", "database:\n  adoption_manifest: missing.json\n", 1))
	// An explicitly supplied adoption manifest is never treated as fresh install.
	if _, err := Load(p, e); err == nil {
		t.Fatal("missing explicit adoption manifest ignored")
	}
}
