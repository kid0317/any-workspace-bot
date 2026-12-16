package output

import (
	"reflect"
	"strings"
	"testing"
)

func TestLiteralSendSurvivesActualReplyPreparation(t *testing.T) {
	for _, body := range []string{
		"前言\n```text\n[[SEND]]\n```\n后记\n",
		"前言\n~~~~text\n[[ send ]]\n~~~~\n后记",
		"示例：\\[[SEND]]只应作为文字",
		"示例 `[[SEND]]` 保留",
		"示例 \\[[VOICE]]不朗读\\[[/VOICE]]",
	} {
		t.Run(body, func(t *testing.T) {
			parts, _, err := PrepareReply(body)
			var got strings.Builder
			for _, p := range parts {
				if p.Kind == "voice" {
					t.Fatal("literal text became speech")
				}
				got.WriteString(p.Text)
			}
			if err != nil || got.String() != body {
				t.Fatalf("got=%q err=%v want=%q", got.String(), err, body)
			}
		})
	}
}

func TestTolerantSendControlsKeepLiteralProse(t *testing.T) {
	for _, body := range []string{
		"[SEND]\n第一条\n[SEND]\n第二条",
		"［［ send ］］第一条［［SEND］］第二条",
		"> [ send ]\n第一条\n- [SEND]\n第二条",
	} {
		parts, _, err := PrepareReply(body)
		var got []string
		for _, p := range parts {
			got = append(got, p.Text)
		}
		if err != nil || !reflect.DeepEqual(got, []string{"第一条", "第二条"}) {
			t.Fatalf("%q -> %q err=%v", body, got, err)
		}
	}
	if got := Clean("行内 [SEND] 不是指令"); got != "行内 [SEND] 不是指令" {
		t.Fatal(got)
	}
}

func TestCompanionNaturalParagraphsPreserveRichWorkAndCode(t *testing.T) {
	parts, _, err := PrepareCompanion("第一段内容。\n\n第二段内容。")
	if err != nil || len(parts) != 2 || parts[0].Text != "第一段内容。" || parts[1].Text != "第二段内容。" {
		t.Fatal(parts, err)
	}
	for _, body := range []string{"# 标题\n\n正文", "```text\n第一段\n\n第二段\n```"} {
		parts, _, err = PrepareCompanion(body)
		if err != nil || len(parts) != 1 || parts[0].Text != body {
			t.Fatal("rich content unnecessarily split", parts, err)
		}
	}
	parts, _, _ = PrepareReply("第一段内容。\n\n第二段内容。")
	if len(parts) != 1 {
		t.Fatal("work reply changed into companion")
	}
}

func TestMalformedVoiceFallbackKeepsLiteralCodeAndEscapedMarkers(t *testing.T) {
	body := "示例 `[[VOICE]]` 和 \\[[SEND]]\n```text\n[[SEND]]\n```\n[[VOICE]]未闭合"
	got := FormatFallback(body)
	if !strings.Contains(got, "`[[VOICE]]`") || !strings.Contains(got, "\\[[SEND]]") || !strings.Contains(got, "```text\n[[SEND]]\n```") || !strings.HasSuffix(got, "未闭合") {
		t.Fatal("fallback damaged literal content", got)
	}
}
