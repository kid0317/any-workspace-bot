package feishu

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

var ErrIgnored = errors.New("feishu_message_ignored")
var ErrInvalidMessage = errors.New("feishu_message_invalid")

// Normalize never derives a chat ID from the sender. Only the configured Bot's
// exact platform mention key is stripped; ordinary @ text and other people stay.
func Normalize(app domain.App, botOpenID string, event *larkim.P2MessageReceiveV1) (domain.Input, error) {
	if event == nil || event.EventV2Base == nil || event.EventV2Base.Header == nil ||
		event.EventV2Base.Header.AppID != app.FeishuAppID || event.EventV2Base.Header.EventID == "" ||
		event.Event == nil || event.Event.Message == nil || event.Event.Sender == nil || event.Event.Sender.SenderId == nil {
		return domain.Input{}, ErrIgnored
	}
	m, s := event.Event.Message, event.Event.Sender
	chatType := value(m.ChatType)
	if (chatType != "p2p" && chatType != "group") || value(m.ChatId) == "" || value(m.MessageId) == "" ||
		value(s.SenderId.OpenId) == "" {
		return domain.Input{}, ErrIgnored
	}
	if value(s.SenderType) != "user" {
		mentioned := false
		for _, mention := range m.Mentions {
			if mention != nil && mention.Id != nil && value(mention.Id.OpenId) == botOpenID && botOpenID != "" {
				mentioned = true
			}
		}
		kind := value(s.SenderType)
		// Mention-only groups may retain peer bot messages as passive history
		// and archive their files. They never start an Agent or reply without
		// a mention, so ordinary bot-to-bot response loops remain excluded.
		if (kind != "app" && kind != "bot") || chatType != "group" || value(s.SenderId.OpenId) == botOpenID || (!mentioned && app.GroupMessageTriggerMode != "mention_only") {
			return domain.Input{}, ErrIgnored
		}
	}
	now := time.Now().UTC()
	in := domain.Input{AppID: app.ID, ChatType: chatType, ChatID: value(m.ChatId), MessageID: value(m.MessageId),
		EventID: event.EventV2Base.Header.EventID, SenderID: value(s.SenderId.OpenId), ReceivedAt: now, CreatedAt: now, Kind: "unsupported"}
	for _, mention := range m.Mentions {
		if botOpenID != "" && mention != nil && mention.Id != nil && value(mention.Id.OpenId) == botOpenID {
			in.Mentioned = true
		}
	}
	if millis, err := strconv.ParseInt(value(m.CreateTime), 10, 64); err == nil && millis > 0 {
		in.CreatedAt = time.UnixMilli(millis).UTC()
	}
	if value(m.MessageType) != "text" {
		mentions := map[string]string{}
		for _, mention := range m.Mentions {
			if mention != nil && mention.Id != nil {
				mentions[value(mention.Key)] = value(mention.Id.OpenId)
			}
		}
		in = attachmentInput(in, value(m.MessageType), value(m.Content), botOpenID, mentions)
		return withParent(in, value(m.ParentId)), nil
	}
	var content struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(value(m.Content)), &content) != nil {
		return domain.Input{}, ErrInvalidMessage
	}
	text := content.Text
	for _, mention := range m.Mentions {
		if botOpenID != "" && mention != nil && mention.Id != nil && value(mention.Id.OpenId) == botOpenID && value(mention.Key) != "" {
			// @_user_1 must not also remove the prefix of @_user_10.
			key := regexp.MustCompile(regexp.QuoteMeta(value(mention.Key)) + `\b`)
			text = key.ReplaceAllString(text, "")
		}
	}
	in.Text, in.Kind = strings.TrimSpace(text), "text"
	if in.Text == "" {
		return domain.Input{}, ErrIgnored
	}
	return withParent(in, value(m.ParentId)), nil
}

func withParent(in domain.Input, parent string) domain.Input {
	if parent == "" || in.Kind == "unsupported" {
		return in
	}
	if len(in.Parts) == 0 {
		in.Parts = []domain.InputPart{{Type: "text", Text: in.Text}}
	}
	in.Parts = append([]domain.InputPart{{Type: "reference", MessageID: parent}}, in.Parts...)
	return in
}

func value(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
