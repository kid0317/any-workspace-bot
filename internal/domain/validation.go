package domain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateApp checks a configuration snapshot without changing enablement or
// normalizing identities. It only stats the workspace; it reads no contents.
func ValidateApp(app App) error {
	for _, field := range []string{app.ID, app.Name, app.FeishuAppID, app.FeishuAppSecret, app.Model, app.ReasoningEffort} {
		if strings.TrimSpace(field) == "" || strings.ContainsAny(field, "\r\n\x00") {
			return fmt.Errorf("application required field invalid")
		}
	}
	if len(app.ID) > 36 || len(app.Name) > 128 || len(app.FeishuAppID) > 64 || len(app.FeishuAppSecret) > 256 || len(app.Model) > 128 || len(app.ReasoningEffort) > 32 || len(app.WorkspaceDir) > 1024 {
		return fmt.Errorf("application field exceeds storage limit")
	}
	if app.WorkspaceMode != "work" && app.WorkspaceMode != "companion" {
		return fmt.Errorf("application workspace mode invalid")
	}
	if app.GroupMessageTriggerMode != "all" && app.GroupMessageTriggerMode != "mention_only" {
		return fmt.Errorf("application group trigger mode invalid")
	}
	if !filepath.IsAbs(app.WorkspaceDir) {
		return fmt.Errorf("application workspace must be absolute")
	}
	info, err := os.Stat(app.WorkspaceDir)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("application workspace directory unavailable")
	}
	return nil
}
