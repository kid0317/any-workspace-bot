package output

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestVoicePartsPreserveMixedOrderAndLegacyText(t *testing.T) {
	parts, voice, err := ReplyParts("文字一[[VOICE]]Hello, apple.[[/VOICE]]文字二[[VOICE]]你好吗？[[/VOICE]]")
	want := []ReplyPart{{"text", "文字一"}, {"voice", "Hello, apple."}, {"text", "文字二"}, {"voice", "你好吗？"}}
	if err != nil || !voice || !reflect.DeepEqual(parts, want) {
		t.Fatal(parts, voice, err)
	}
	for _, s := range []string{"普通文字", "前言[[SEND]]一[[SEND]]二", ""} {
		p, v, e := ReplyParts(s)
		var texts []string
		for _, part := range p {
			texts = append(texts, part.Text)
		}
		if e != nil || v || !reflect.DeepEqual(texts, Segments(s)) {
			t.Fatal(p, v, e)
		}
	}
}
func TestVoiceExamplesDoNotSpeakAndInvalidFormatsFail(t *testing.T) {
	for _, s := range []string{"示例 `[[VOICE]]test[[/VOICE]]`", "```text\n[[VOICE]]test[[/VOICE]]\n```"} {
		_, v, e := ReplyParts(s)
		if e != nil || v {
			t.Fatal("code example executed", s)
		}
	}
	for _, s := range []string{"[[VOICE]]未闭合", "孤立[[/VOICE]]", "[[VOICE]]一[[VOICE]]二[[/VOICE]]", "[[SEND]]一[[VOICE]]二[[/VOICE]]"} {
		_, v, e := ReplyParts(s)
		if !v || !errors.Is(e, ErrVoiceFormat) {
			t.Fatal("invalid voice accepted", s, v, e)
		}
	}
}
func TestLongVoiceSplitsWithoutDroppingWordsAndHidesTranscriptOnCard(t *testing.T) {
	text := strings.Repeat("The little fox sleeps under the tree. ", 40)
	p, v, e := ReplyParts("[[VOICE]]" + text + "[[/VOICE]]")
	if e != nil || !v || len(p) < 2 {
		t.Fatal(p, v, e)
	}
	var combined strings.Builder
	for _, part := range p {
		if len([]rune(part.Text)) > 450 {
			t.Fatal("oversized TTS request")
		}
		combined.WriteString(part.Text)
	}
	normalize := func(s string) string { return strings.Join(strings.Fields(s), "") }
	if normalize(combined.String()) != normalize(text) {
		t.Fatal("speech words lost")
	}
	card := RenderTaskCard("progress", "[[VOICE]]PRIVATE_SPOKEN_BODY[[/VOICE]]", "succeeded", false)
	if strings.Contains(card, "PRIVATE_SPOKEN_BODY") || strings.Contains(card, "[[VOICE]]") {
		t.Fatal("transcript duplicated on card")
	}
}
