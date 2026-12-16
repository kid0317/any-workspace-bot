package channelconfig

import (
	"fmt"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"os"
	"path/filepath"
	"strings"
)

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

// Per-Run routing facts must never live in the environment of a shared pool.
func Instructions(binary, path, env string, in domain.Input) string {
	if in.ChatType != "group" || in.AppID == "" || in.ChannelID == "" {
		return ""
	}
	home, _ := os.UserHomeDir()
	prefix := quote(binary) + " --config " + quote(path) + " --env-file " + quote(env) + " channel profile "
	scope := " --app " + quote(in.AppID) + " --channel " + quote(in.ChannelID)
	return fmt.Sprintf("\nGlobal skill anybot-channel-profile: %s. 用户询问当前群的模型/思考强度/Provider/引擎配置、可选配置、切换或恢复继承时，必须先读取该SKILL.md，并实际运行CLI；不要仅口头答应或编辑配置文件。\nHost-supplied current group scope (use exactly, never infer IDs from history):\nshow: %sshow%s\noptions: %soptions%s\nset: %sset%s [selection flags]\ninherit: %sinherit%s\nThis Run keeps its original execution identity; changed settings apply from the next batch.\n", filepath.Join(home, ".agents", "skills", "anybot-channel-profile", "SKILL.md"), prefix, scope, prefix, scope, prefix, scope, prefix, scope)
}
