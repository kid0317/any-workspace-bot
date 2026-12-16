// Package toolcatalog contains the shared Feishu catalog and neutral action data.
package toolcatalog

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
)

const (
	Version         = "feishu28-v1"
	ScheduleVersion = "schedule3-v1"
	FullVersion     = "feishu28-schedule3-v1"
)

type DynamicTool struct {
	Name        string          `json:"name"`
	Namespace   string          `json:"namespace"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

const (
	FeishuToolMessageSendCurrentChannel       = "feishu.message_send_current_channel"
	FeishuToolFileUploadAndSendCurrentChannel = "feishu.file_upload_and_send_current_channel"
	FeishuToolDocCreateAndAnnounce            = "feishu.doc_create_and_announce"
	FeishuToolDocRead                         = "feishu.doc_read"
)

// ToolCall uses local product identities, never fabricated native thread IDs.
type ToolCall struct {
	SessionID, RunID, CallID, Tool string
	Arguments                      json.RawMessage
}

type ToolContentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type ToolResult struct {
	Success      bool              `json:"success"`
	ContentItems []ToolContentItem `json:"contentItems"`
}

func All() []enginegateway.ToolSpec {
	return specs(S13FeishuDynamicTools())
}

func specs(definitions []DynamicTool) []enginegateway.ToolSpec {
	out := make([]enginegateway.ToolSpec, len(definitions))
	for i, def := range definitions {
		out[i] = enginegateway.ToolSpec{Namespace: def.Namespace, Name: def.Name, Description: def.Description, InputSchema: append(json.RawMessage(nil), def.InputSchema...)}
	}
	return out
}

func Resolve(id string) ([]enginegateway.ToolSpec, error) {
	var base string
	switch id {
	case HistoryVersion:
		base = ""
	case FeishuHistoryVersion:
		base = Version
	case ScheduleHistoryVersion:
		base = ScheduleVersion
	case FullHistoryVersion:
		base = FullVersion
	default:
		return resolveBase(id)
	}
	resolved, err := resolveBase(base)
	if err != nil {
		return nil, err
	}
	return append(resolved, specs(HistoryDynamicTools())...), nil
}

func resolveBase(id string) ([]enginegateway.ToolSpec, error) {
	switch id {
	case "", "none":
		return nil, nil
	case Version:
		return All(), nil
	case ScheduleVersion:
		return specs(ScheduleDynamicTools()), nil
	case FullVersion:
		definitions := append(S13FeishuDynamicTools(), ScheduleDynamicTools()...)
		return specs(definitions), nil
	case S13ToolCatalogVersion:
		return resolveBase(FullVersion)
	case S13FeishuOnlyToolCatalogVersion:
		return specs(S13FeishuDynamicTools()), nil
	case "s05-feishu-v2":
		return specs(FeishuDynamicTools()), nil
	case "s06-schedule-v4":
		return append(specs(FeishuDynamicTools()), specs(ScheduleDynamicTools())...), nil
	default:
		return nil, errors.New("tool_catalog_unknown")
	}
}

func Canonical(name string) (string, bool) {
	local := strings.TrimPrefix(name, "feishu.")
	for _, def := range S13FeishuDynamicTools() {
		if local == def.Name {
			return "feishu." + local, true
		}
	}
	local = strings.TrimPrefix(name, "schedule.")
	for _, def := range ScheduleDynamicTools() {
		if local == def.Name {
			return "schedule." + local, true
		}
	}
	local = strings.TrimPrefix(name, "history.")
	for _, def := range HistoryDynamicTools() {
		if local == def.Name {
			return "history." + local, true
		}
	}
	return "", false
}
