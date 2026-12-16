package enginegateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func TestForeignRuntimeReadsRulesAndBothConflictingSkills(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	write := func(path, body string) {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".codex", "AGENTS.md"), "global-original-rule")
	write(filepath.Join(workspace, "AGENTS.md"), "project-original-rule")
	one := filepath.Join(home, ".codex", "skills", "same", "SKILL.md")
	two := filepath.Join(home, ".claude", "skills", "same", "SKILL.md")
	write(one, "---\nname: same\ndescription: Original Codex skill\n---\nsource-one")
	write(two, "---\nname: same\ndescription: Existing Claude skill\n---\nsource-two")
	text, err := AssetInstructions(workspace, domain.Profile{Engine: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"global-original-rule", "project-original-rule", one, two, "Original Codex skill", "Existing Claude skill"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s", want)
		}
	}
	write(filepath.Join(home, ".claude", "settings.json"), `{"env":{"ANTHROPIC_API_KEY":"secret-never-read"}}`)
	text, err = AssetInstructions(workspace, domain.Profile{Engine: "antigravity"})
	if err != nil || strings.Contains(text, "secret-never-read") {
		t.Fatal("settings leaked", err)
	}
}
