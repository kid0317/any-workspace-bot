package codex

import "github.com/kid0317/any-workspace-bot/internal/domain"

func nativeInput(messages []domain.Input) []map[string]any {
	var result []map[string]any
	for _, part := range domain.MessageContent(messages) {
		if part.Type == "image" {
			result = append(result, map[string]any{"type": "localImage", "path": part.Path})
		} else {
			result = append(result, map[string]any{"type": "text", "text": part.Text, "text_elements": []any{}})
		}
	}
	return result
}
