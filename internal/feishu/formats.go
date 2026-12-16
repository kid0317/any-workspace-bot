package feishu

import (
	"encoding/json"
	"strings"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

// Non-media messages are data for the Agent, not instructions to click a card
// or perform the action represented by a shared event/contact.
func structuredInput(in domain.Input, kind, raw string) domain.Input {
	labels := map[string]string{
		"interactive": "飞书卡片内容快照（未执行按钮、未读取链接目标）",
		"share_chat":  "飞书群名片", "share_user": "飞书联系人名片", "location": "飞书位置",
		"share_calendar": "共享日历", "share_calendar_event": "共享日程", "general_calendar": "日程卡片",
		"todo": "飞书任务卡片", "vote": "飞书投票", "video_chat": "视频会议信息（不是视频媒体）",
		"system": "飞书系统消息", "hongbao": "红包消息信息（未执行领取或支付）",
		"sticker": "飞书表情包（平台不提供可下载原图）", "folder": "飞书文件夹信息（未展开文件夹内容）",
	}
	label, ok := labels[kind]
	if !ok {
		return in
	}
	return structuredSnapshot(in, raw, label)
}

func structuredSnapshot(in domain.Input, raw, label string) domain.Input {
	var body map[string]any
	if json.Unmarshal([]byte(raw), &body) != nil || body == nil {
		in.Kind, in.ErrorCode = "unsupported", "message_content_invalid"
		return in
	}
	// Resource handles remain host-only; an unread embedded resource is explicit.
	var project func(any, bool) any
	project = func(value any, fileEntry bool) any {
		switch v := value.(type) {
		case map[string]any:
			out := map[string]any{}
			for k, item := range v {
				if k == "key" && fileEntry {
					out["resource_note"] = "内嵌资源未展开"
					continue
				}
				switch k {
				case "file_key", "image_key", "img_key":
					out["resource_note"] = "内嵌资源未展开"
				default:
					out[k] = project(item, k == "files")
				}
			}
			return out
		case []any:
			out := make([]any, len(v))
			for i, item := range v {
				out[i] = project(item, fileEntry)
			}
			return out
		default:
			return value
		}
	}
	data, _ := json.Marshal(project(body, false))
	in.Kind = "post"
	in.Text = "[" + label + "]\n" + string(data)
	in.Parts = []domain.InputPart{{Type: "text", Text: in.Text}}
	return in
}

// MessageSnapshot preserves readable content from a fetched reference. Media
// in references is described, never presented as downloaded or understood.
func MessageSnapshot(kind, raw string) string {
	if kind == "text" {
		var body struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(raw), &body) == nil {
			return body.Text
		}
	}
	in := attachmentInput(domain.Input{Kind: "unsupported"}, kind, raw, "", nil)
	if in.Kind == "unsupported" {
		if kind == "post" {
			snapshot := structuredSnapshot(domain.Input{Kind: "unsupported"}, raw, "引用富文本内容快照，媒体未展开")
			if snapshot.Kind != "unsupported" {
				return snapshot.Text
			}
		}
		return "[引用消息类型 " + kind + "，未展开内容]"
	}
	var result strings.Builder
	result.WriteString(in.Text)
	for _, file := range in.Attachments {
		result.WriteString("\n[引用中的" + file.Kind + "附件 " + file.OriginalName + "，未下载]")
	}
	return result.String()
}
