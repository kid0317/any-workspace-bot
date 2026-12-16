package enginegateway

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"gopkg.in/yaml.v3"
)

// AssetInstructions exposes instruction/skill files, never another engine's
// settings or login secrets. Original files stay in place. Foreign runtimes
// can read a skill on demand even when their native discovery paths differ.
func AssetInstructions(workspace string, p domain.Profile) (string, error) {
	nativeCodex := p.Engine == "codex" && p.AuthMode == "local_login"
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	var out strings.Builder
	rules := []string{filepath.Join(home, ".codex", "AGENTS.md")}
	if nativeCodex {
		rules = nil
	} // original CODEX_HOME already loads these
	if p.Engine == "claude" {
		rules = append(rules, filepath.Join(home, ".claude", "CLAUDE.md"), filepath.Join(workspace, "AGENTS.md"))
	} else if p.Engine == "antigravity" {
		rules = append(rules, filepath.Join(home, ".gemini", "GEMINI.md"), filepath.Join(workspace, "AGENTS.md"), filepath.Join(workspace, "GEMINI.md"))
		if _, err := os.Stat(filepath.Join(workspace, "AGENTS.md")); os.IsNotExist(err) {
			rules = append(rules, filepath.Join(workspace, "CLAUDE.md"))
		}
	}
	for _, path := range rules {
		body, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&out, "\nInstructions from %q:\n%s\n", path, body)
	}
	roots := []string{filepath.Join(workspace, ".claude", "skills"), filepath.Join(workspace, ".agents", "skills")}
	if p.SkillsPath != "" {
		roots = append(roots, p.SkillsPath)
	}
	if p.Engine == "claude" {
		roots = append(roots, filepath.Join(home, ".claude", "skills"))
	}
	roots = append(roots, filepath.Join(home, ".agents", "skills"), filepath.Join(home, ".codex", "skills"), filepath.Join(home, ".codex", "skills", ".system"), filepath.Join(home, ".claude", "skills"))
	out.WriteString("\nAvailable skill files. A bare name selects the first matching entry: project first, then current runtime's native global source, then shared sources. Conflicts have source-qualified labels; an explicitly requested source wins. When a task matches a description, read that SKILL.md before following it. Resolve relative resources against its original directory. Do not read all skill bodies in advance. This index supplements native discovery.\n")
	seen := map[string]bool{}
	type entry struct{ name, description, path string }
	var entries []entry
	counts := map[string]int{}
	for _, root := range roots {
		paths, err := filepath.Glob(filepath.Join(root, "*", "SKILL.md"))
		if err != nil {
			return "", err
		}
		for _, path := range paths {
			real, err := filepath.EvalSymlinks(path)
			if err != nil {
				return "", err
			}
			if seen[real] {
				continue
			}
			seen[real] = true
			body, err := os.ReadFile(real)
			if err != nil {
				return "", err
			}
			name := filepath.Base(filepath.Dir(path))
			contentKey := fmt.Sprintf("%s:%x", name, sha256.Sum256(body))
			if seen[contentKey] {
				continue
			}
			seen[contentKey] = true
			var meta struct {
				Description string `yaml:"description"`
			}
			parts := strings.SplitN(string(body), "---", 3)
			if len(parts) == 3 && strings.TrimSpace(parts[0]) == "" {
				_ = yaml.Unmarshal([]byte(parts[1]), &meta)
			}
			desc := strings.Join(strings.Fields(meta.Description), " ")
			if len([]rune(desc)) > 240 {
				desc = string([]rune(desc)[:240]) + "…"
			}
			entries = append(entries, entry{name, desc, real})
			counts[name]++
		}
	}
	for _, e := range entries {
		// Keep the original native Codex discovery authoritative; supplement only
		// Claude-only sources, including its explicitly qualified conflict body.
		if nativeCodex && !strings.HasPrefix(e.path, filepath.Join(home, ".claude", "skills")+string(filepath.Separator)) {
			continue
		}
		label := e.name
		if counts[e.name] > 1 {
			source := filepath.Dir(filepath.Dir(e.path))
			if rel, err := filepath.Rel(home, source); err == nil && !strings.HasPrefix(rel, "..") {
				source = rel
			}
			label = source + ":" + e.name
		}
		fmt.Fprintf(&out, "- %s: %s (%q)\n", label, e.description, e.path)
	}
	if nativeCodex {
		out.WriteString("Native Codex's existing skills retain precedence for bare names. The supplementary Claude sources above require an explicit source when a native name already exists.\n")
	}
	return out.String(), nil
}
