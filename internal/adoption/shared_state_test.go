package adoption

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func TestLegacyAliasesShareOnlyEquivalentRoutes(t *testing.T) {
	p := domain.Profile{Engine: "codex", Model: "original", AuthStateDir: "/auth", NativeStateDir: "/state", ToolCatalog: "s06-schedule-v4"}
	if legacyAlias(p) != legacyAlias(p) {
		t.Fatal("equivalent routes differ")
	}
	q := p
	q.ReasoningEffort = "high"
	if legacyAlias(p) == legacyAlias(q) {
		t.Fatal("different effort pooled")
	}
	q = p
	q.AuthStateDir = "/other"
	if legacyAlias(p) == legacyAlias(q) {
		t.Fatal("different auth pooled")
	}
}

func TestSharedNativeFilesRequireEveryOriginalTranscriptAndAuth(t *testing.T) {
	root := t.TempDir()
	write := func(name string) string {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	thread := write("rollout-original-thread.jsonl")
	auth, cfg := write("auth.json"), write("config.toml")
	m := Manifest{Channels: []Channel{{NativeID: "original-thread", StateDirectory: root, Valid: true}}}
	if err := validateSharedNativeFiles(m, []string{auth, cfg}); err == nil {
		t.Fatal("missing original transcript accepted")
	}
	if err := validateSharedNativeFiles(m, []string{thread, cfg}); err == nil {
		t.Fatal("missing auth accepted")
	}
	if err := validateSharedNativeFiles(m, []string{thread, auth, cfg}); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedNativeFiles(m, []string{root, thread, auth, cfg}); err == nil {
		t.Fatal("directory accepted as bounded file")
	}
}
