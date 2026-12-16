package feishu

import (
	"strings"
	"testing"
)

func TestPostCaptionFilesAndContentV2KeepAllMaterials(t *testing.T) {
	for _, content := range []string{
		`{"title":"资料","content":[[{"tag":"text","text":"一起读取"}]],"files":[{"file_key":"file_a","file_name":"a.csv"},{"key":"file_b","name":"b.json"}]}`,
		`{"zh_cn":{"title":"资料","content":[],"content_v2":[[{"tag":"text","text":"一起读取"}]],"files":[{"file_key":"file_a","file_name":"a.csv"},{"key":"file_b","name":"b.json"}]}}`,
		`{"zh_cn":{"title":"资料","content":[[{"tag":"text","text":"一起读取"}]]},"files":[{"file_key":"file_a","file_name":"a.csv"},{"key":"file_b","name":"b.json"}]}`,
	} {
		e := messageFixture(t, "p2p")
		kind := "post"
		e.Event.Message.MessageType, e.Event.Message.Content = &kind, &content
		in, err := Normalize(testApp(), "ou_bot", e)
		if err != nil || in.Kind != "post" || len(in.Attachments) != 2 || !strings.Contains(in.Text, "一起读取") {
			t.Fatalf("caption or attachment lost: %+v %v", in, err)
		}
		if in.Attachments[0].ResourceKey != "file_a" || in.Attachments[1].OriginalName != "b.json" || in.Parts[len(in.Parts)-2].Type != "attachment" || in.Parts[len(in.Parts)-1].AttachmentID != "1" {
			t.Fatal("file order or identity changed")
		}
	}
}

func TestPostInlineAndTopLevelFilesDeduplicateWithoutLosingBody(t *testing.T) {
	content := `{"content":[[{"tag":"text","text":"前"},{"tag":"file","file_key":"file_a","file_name":"a.txt"},{"tag":"text","text":"后"}]],"files":[{"file_key":"file_a","file_name":"a.txt"},{"file_key":"file_b","file_name":"b.txt"}]}`
	e := messageFixture(t, "p2p")
	kind := "post"
	e.Event.Message.MessageType, e.Event.Message.Content = &kind, &content
	in, err := Normalize(testApp(), "ou_bot", e)
	if err != nil || in.Kind != "post" || len(in.Attachments) != 2 || len(in.Parts) != 4 || in.Parts[1].Type != "attachment" || in.Parts[2].Text != "后\n" {
		t.Fatalf("inline/top-level file handling: %+v %v", in, err)
	}
	content = `{"content":[],"files":[{"file_key":"file_a","is_folder":true}]}`
	in, _ = Normalize(testApp(), "ou_bot", e)
	if in.Kind != "unsupported" || len(in.Attachments) != 0 {
		t.Fatal("folder silently treated as a normal file")
	}
}

func TestCommonRichTextNodesRemainAgentContent(t *testing.T) {
	e := messageFixture(t, "p2p")
	kind, content := "post", `{"content":[[{"tag":"a","text":"参考","href":"https://example.invalid/info"}],[{"tag":"code_block","language":"GO","text":"/new\nprintln(42)"}],[{"tag":"emotion","emoji_type":"SMILE"}],[{"tag":"hr"}],[{"tag":"md","text":"**说明**"}]]}`
	e.Event.Message.MessageType, e.Event.Message.Content = &kind, &content
	in, err := Normalize(testApp(), "ou_bot", e)
	if err != nil || in.Kind != "post" || !strings.Contains(in.Text, "https://example.invalid/info") || !strings.Contains(in.Text, "println(42)") || !strings.Contains(in.Text, "SMILE") || !strings.Contains(in.Text, "**说明**") || in.Command != "" {
		t.Fatalf("rich text lost or turned into command: %+v %v", in, err)
	}
}

func TestAttachmentInputsPreserveOrderAndStandaloneFile(t *testing.T) {
	event := messageFixture(t, "p2p")
	kind, content := "post", `{"title":"材料","content":[[{"tag":"text","text":"前文"}],[{"tag":"img","image_key":"img_fake_1"}],[{"tag":"text","text":"后文"}],[{"tag":"img","image_key":"img_fake_2"}]]}`
	event.Event.Message.MessageType = &kind
	event.Event.Message.Content = &content
	in, err := Normalize(testApp(), "ou_bot", event)
	if err != nil || in.Kind != "post" || len(in.Attachments) != 2 || len(in.Parts) != 5 {
		t.Fatalf("ordered post not parsed: %+v %v", in, err)
	}
	if in.Parts[2].Type != "attachment" || in.Parts[3].Text != "后文\n" || in.Attachments[1].ResourceKey != "img_fake_2" {
		t.Fatal("post order changed")
	}
	kind, content = "file", `{"file_key":"file_fake","file_name":"数据.txt","file_size":25}`
	in, err = Normalize(testApp(), "ou_bot", event)
	if err != nil || in.Kind != "file" || len(in.Attachments) != 1 || in.Attachments[0].OriginalName != "数据.txt" || in.Text != "" {
		t.Fatalf("file-only lost: %+v %v", in, err)
	}
}

func TestUnknownPostNodeIsNotSilentlyDropped(t *testing.T) {
	event := messageFixture(t, "p2p")
	kind, content := "post", `{"content":[[{"tag":"text","text":"先不要执行"},{"tag":"media","file_key":"fake_video"}]]}`
	event.Event.Message.MessageType = &kind
	event.Event.Message.Content = &content
	in, err := Normalize(testApp(), "ou_bot", event)
	if err != nil || in.Kind != "unsupported" || in.ErrorCode != "unsupported_video_input" || len(in.Attachments) != 0 {
		t.Fatalf("unsupported mixed post executed: %+v %v", in, err)
	}
}
