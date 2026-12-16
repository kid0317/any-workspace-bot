// Package output renders engine-neutral replies; delivery ownership stays with
// the channel worker.
package output

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

var ErrUnknown = errors.New("feishu_delivery_unknown")

type Client interface {
	SendText(context.Context, string, string) (string, error)
	CreateCard(context.Context, string, string) (string, error)
	PatchCard(context.Context, string, string) error
}

// Segments consumes only lexed control markers, preserving code and escapes.
// With controls the prefix remains a preamble, as in the original contract.
func Segments(text string) []string {
	var parts []string
	at := -1
	for _, t := range controls(text) {
		if t.text != "[[SEND]]" {
			continue
		}
		if at >= 0 {
			parts = append(parts, text[at:t.at])
		}
		at = t.end
	}
	if at >= 0 {
		parts = append(parts, text[at:])
	} else {
		parts = []string{text}
	}
	var result []string
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			result = append(result, part)
		}
	}
	return result
}

func Clean(text string) string { return strings.Join(Segments(text), "\n\n") }

func RenderCard(progress, final, state string) string {
	return RenderTaskCard(progress, final, state, true)
}

func RenderTaskCard(progress, final, state string, simulated bool) string {
	title := "任务"
	if simulated {
		title = "模拟任务"
	}
	label, color := "处理中", "blue"
	switch state {
	case "succeeded":
		label, color = "完成", "green"
	case "failed":
		label, color = "失败", "red"
	case "cancelled", "interrupted":
		label, color = "已取消", "grey"
	case "unknown", "needs_review", "stopping":
		label, color = "待核对", "yellow"
	}
	card := map[string]any{
		"config": map[string]any{"wide_screen_mode": true, "update_multi": true},
		"header": map[string]any{"template": color, "title": map[string]string{"tag": "plain_text", "content": title + " · " + label}},
		"elements": []any{
			map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": "**进展**\n" + ProgressPreview(progress)}},
			map[string]string{"tag": "hr"},
			map[string]any{"tag": "div", "text": map[string]string{"tag": "lark_md", "content": "**最终正文**\n" + CardText(final)}},
		},
	}
	raw, _ := json.Marshal(card) // Every value above has a fixed JSON-safe type.
	return string(raw)
}
