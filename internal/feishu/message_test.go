package feishu

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func messageFixture(t *testing.T, chatType string) *larkim.P2MessageReceiveV1 {
	t.Helper()
	var e larkim.P2MessageReceiveV1
	raw := `{"schema":"2.0","header":{"event_id":"ev_fixture","event_type":"im.message.receive_v1","app_id":"fake-id"},"event":{"sender":{"sender_id":{"open_id":"ou_sender"},"sender_type":"user"},"message":{"message_id":"om_user","chat_id":"oc_chat","chat_type":"` + chatType + `","message_type":"text","create_time":"1797140000000","content":"{\"text\":\"你好\"}"}}}`
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	return &e
}

func TestNormalizeTypedMessageIdentityAndMentions(t *testing.T) {
	for _, chatType := range []string{"p2p", "group"} {
		e := messageFixture(t, chatType)
		in, err := Normalize(testApp(), "ou_current_bot", e)
		if err != nil {
			t.Fatal(err)
		}
		if in.AppID != testApp().ID || in.MessageID != "om_user" || in.EventID != "ev_fixture" || in.ChatID != "oc_chat" || in.ChatType != chatType || in.SenderID != "ou_sender" || in.Text != "你好" || in.Kind != "text" {
			t.Fatalf("input=%+v", in)
		}
		if !in.CreatedAt.Equal(time.UnixMilli(1797140000000)) || in.ReceivedAt.IsZero() {
			t.Fatal("missing timestamps")
		}
	}
	e := messageFixture(t, "group")
	content := `{"text":"@_user_1 /status @_user_2"}`
	e.Event.Message.Content = &content
	current, other, key1, key2 := "ou_current_bot", "ou_other", "@_user_1", "@_user_2"
	e.Event.Message.Mentions = []*larkim.MentionEvent{
		{Key: &key1, Id: &larkim.UserId{OpenId: &current}},
		{Key: &key2, Id: &larkim.UserId{OpenId: &other}},
	}
	in, err := Normalize(testApp(), current, e)
	if err != nil || in.Text != "/status @_user_2" || !in.Mentioned {
		t.Fatalf("mention normalization=%q err=%v", in.Text, err)
	}
	in, err = Normalize(testApp(), "", e)
	if err != nil || in.Text != "@_user_1 /status @_user_2" || in.Mentioned {
		t.Fatal("guessed bot identity")
	}
}

func TestNormalizeIgnoresWrongIdentityAndBots(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*larkim.P2MessageReceiveV1)
	}{
		{"app", func(e *larkim.P2MessageReceiveV1) { e.EventV2Base.Header.AppID = "different-app" }},
		{"chat", func(e *larkim.P2MessageReceiveV1) { e.Event.Message.ChatId = nil }},
		{"sender", func(e *larkim.P2MessageReceiveV1) { e.Event.Sender.SenderId = nil }},
		{"event", func(e *larkim.P2MessageReceiveV1) { e.EventV2Base.Header.EventID = "" }},
		{"message", func(e *larkim.P2MessageReceiveV1) { e.Event.Message.MessageId = nil }},
		{"bot", func(e *larkim.P2MessageReceiveV1) { v := "bot"; e.Event.Sender.SenderType = &v }},
		{"chat-type", func(e *larkim.P2MessageReceiveV1) { v := "topic_group"; e.Event.Message.ChatType = &v }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := messageFixture(t, "p2p")
			tc.mutate(e)
			if _, err := Normalize(testApp(), "", e); !errors.Is(err, ErrIgnored) {
				t.Fatalf("expected ignored: %v", err)
			}
		})
	}
	if _, err := Normalize(domain.App{}, "", nil); !errors.Is(err, ErrIgnored) {
		t.Fatal(err)
	}
}

func TestBotGroupInputRequiresMentionAndRejectsSelf(t *testing.T) {
	self, peer, group, key, kind := "ou_self", "ou_driver", "oc_probe", "@_user_1", "app"
	fixture := func() *larkim.P2MessageReceiveV1 {
		e := messageFixture(t, "group")
		e.Event.Message.ChatId = &group
		e.Event.Sender.SenderId.OpenId = &peer
		e.Event.Sender.SenderType = &kind
		content := `{"text":"@_user_1 /status"}`
		e.Event.Message.Content = &content
		e.Event.Message.Mentions = []*larkim.MentionEvent{{Key: &key, Id: &larkim.UserId{OpenId: &self}}}
		return e
	}
	if in, err := Normalize(testApp(), self, fixture()); err != nil || in.Text != "/status" || in.SenderID != peer {
		t.Fatalf("mentioned peer bot rejected: %+v %v", in, err)
	}
	other := "ou_other_bot"
	e := fixture()
	e.Event.Sender.SenderId.OpenId = &other
	if _, err := Normalize(testApp(), self, e); err != nil {
		t.Fatal("other legitimate bot unnecessarily restricted", err)
	}
	e = fixture()
	e.Event.Message.Mentions = nil
	if _, err := Normalize(testApp(), self, e); !errors.Is(err, ErrIgnored) {
		t.Fatal("unmentioned bot admitted")
	}
	passiveApp := testApp()
	passiveApp.GroupMessageTriggerMode = "mention_only"
	if in, err := Normalize(passiveApp, self, e); err != nil || in.Mentioned {
		t.Fatal("passive peer bot history rejected", err)
	}
	e = fixture()
	e.Event.Sender.SenderId.OpenId = &self
	if _, err := Normalize(testApp(), self, e); !errors.Is(err, ErrIgnored) {
		t.Fatal("self bot admitted")
	}
	e = fixture()
	p2p := "p2p"
	e.Event.Message.ChatType = &p2p
	if _, err := Normalize(testApp(), self, e); !errors.Is(err, ErrIgnored) {
		t.Fatal("bot p2p admitted")
	}
}

func TestNormalizeUnsupportedRetainsIdentityWithoutStartingEmptyText(t *testing.T) {
	e := messageFixture(t, "p2p")
	v := "image"
	e.Event.Message.MessageType = &v
	in, err := Normalize(testApp(), "", e)
	if err != nil || in.Kind != "unsupported" || in.Text != "" || in.MessageID != "om_user" {
		t.Fatalf("unsupported=%+v err=%v", in, err)
	}
	e = messageFixture(t, "p2p")
	v = `{"text":`
	e.Event.Message.Content = &v
	if _, err = Normalize(testApp(), "", e); err == nil {
		t.Fatal("malformed text accepted")
	}
}

func TestNormalizeMentionKeyDoesNotStripAnotherMentionPrefix(t *testing.T) {
	e := messageFixture(t, "group")
	content := `{"text":"@_user_1 /help @_user_10"}`
	e.Event.Message.Content = &content
	bot, key := "ou_current_bot", "@_user_1"
	e.Event.Message.Mentions = []*larkim.MentionEvent{{Key: &key, Id: &larkim.UserId{OpenId: &bot}}}
	in, err := Normalize(testApp(), bot, e)
	if err != nil || in.Text != "/help @_user_10" {
		t.Fatalf("mention prefix changed another token: %q, %v", in.Text, err)
	}
}
