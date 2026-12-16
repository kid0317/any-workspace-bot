package enginegateway

import (
	"os"
	"path/filepath"
)

func ReplySkillPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".agents", "skills", "feishu-reply", "SKILL.md")
}
