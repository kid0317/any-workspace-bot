package output

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPrepareReplyPreservesOldProtocolAndUsesNativeMarkdown(t *testing.T) {
	for _, tc := range []struct {
		body     string
		separate bool
		kinds    string
	}{
		{"short plain", false, "text"},
		{"# Heading\n\n- **bold** and [link](https://example.com)", true, "post"},
		{"control[[SEND]]first[[SEND]]second", false, "text,text"},
		{"# Intro\n[[VOICE]]Apple.[[/VOICE]]end", true, "post,voice,text"},
	} {
		parts, separate, err := PrepareReply(tc.body)
		if err != nil || separate != tc.separate {
			t.Fatal(tc.body, separate, err)
		}
		var kinds []string
		for _, part := range parts {
			kinds = append(kinds, part.Kind)
		}
		if strings.Join(kinds, ",") != tc.kinds {
			t.Fatal(parts)
		}
	}
	if _, _, err := PrepareReply("[[VOICE]]bad[[SEND]]mix[[/VOICE]]"); err == nil {
		t.Fatal("VOICE/SEND format error lost")
	}
}

func TestLongUnicodeAndEscapedReplyIsCompleteAndWithinWireBudget(t *testing.T) {
	for _, body := range []string{
		strings.Repeat("中文🙂 says \"hello\" <tag> \\path\n", 1500),
		"# Report\n\n" + strings.Repeat("Paragraph 中文🙂 [link](https://example.com).\n\n", 1000),
	} {
		parts, separate, err := PrepareReply(body)
		if err != nil || !separate || len(parts) < 2 {
			t.Fatal(len(parts), separate, err)
		}
		var joined strings.Builder
		for _, p := range parts {
			if !utf8.ValidString(p.Text) || WireSize(p.Kind, p.Text) > MessageBudget {
				t.Fatal("invalid or oversized wire message", WireSize(p.Kind, p.Text))
			}
			joined.WriteString(p.Text)
		}
		if joined.String() != body {
			t.Fatal("split changed original characters")
		}
	}
}

func TestCodeBlocksStayWholeOrContinueWithLanguageAndAllLines(t *testing.T) {
	small := "```go\nfmt.Println(\"small\")\n```\n"
	body := "# Intro\n\n" + strings.Repeat("context line\n", 170) + "\n" + small
	parts, _, err := PrepareReply(body)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, p := range parts {
		if strings.Contains(p.Text, small) {
			seen = true
		}
	}
	if !seen {
		t.Fatal("small code block unnecessarily split")
	}
	var code strings.Builder
	for i := 0; i < 900; i++ {
		fmt.Fprintf(&code, "fmt.Println(\"line_%04d 中文🙂\")\n", i)
	}
	original := "```go\n" + code.String() + "```\n"
	parts, _, err = PrepareReply(original)
	if err != nil || len(parts) < 2 {
		t.Fatal(len(parts), err)
	}
	var got strings.Builder
	for _, p := range parts {
		if p.Kind != "post" || !strings.HasPrefix(p.Text, "```go\n") || !strings.HasSuffix(p.Text, "```\n") || WireSize(p.Kind, p.Text) > MessageBudget {
			t.Fatal("unbalanced code continuation", p.Kind)
		}
		got.WriteString(strings.TrimSuffix(strings.TrimPrefix(p.Text, "```go\n"), "```\n"))
	}
	if got.String() != code.String() {
		t.Fatal("code lines lost or changed")
	}
	giant := "```text\n" + strings.Repeat("x", 50000) + "\n```\n"
	parts, _, err = PrepareReply(giant)
	if err != nil {
		t.Fatal(err)
	}
	got.Reset()
	for _, p := range parts {
		if p.Kind != "text" {
			t.Fatal("giant single line needs readable source fallback")
		}
		got.WriteString(p.Text)
	}
	if got.String() != giant {
		t.Fatal("giant source was truncated")
	}
}

func TestRichFinalCardDoesNotDuplicateBodyAndProgressIsBounded(t *testing.T) {
	progress := strings.Repeat("progress < > \" ", 10000)
	card := RenderTaskCard(progress, "# UNIQUE_BODY\n\n- result", "succeeded", false)
	if strings.Contains(card, "UNIQUE_BODY") || !strings.Contains(card, "独立消息") || RequestSize("interactive", card) > MessageBudget {
		t.Fatal("card unbounded or duplicates final")
	}
	if !strings.Contains(card, "节选") {
		t.Fatal("preview truncation hidden")
	}
}

func TestMultipleShortSendPartsUseCombinedWorkCardBudget(t *testing.T) {
	body := "control[[SEND]]" + strings.Repeat("a", 3500) + "[[SEND]]" + strings.Repeat("b", 3500)
	parts, separate, err := PrepareReply(body)
	if err != nil || !separate || len(parts) != 2 {
		t.Fatal("status-only card without independent body", separate, len(parts), err)
	}
}

func TestUnclosedCodeRegionFallsBackToCompleteReadableText(t *testing.T) {
	body := "# Report\n\n```go\n" + strings.Repeat("println(\"未闭合🙂\")\n", 1500)
	parts, _, err := PrepareReply(body)
	if err != nil {
		t.Fatal(err)
	}
	joined := ""
	inCode := false
	for _, part := range parts {
		if strings.Contains(part.Text, "```go") {
			inCode = true
		}
		if inCode && part.Kind != "text" {
			t.Fatal("unclosed code was sent as malformed Markdown")
		}
		joined += part.Text
	}
	if !inCode || joined != body {
		t.Fatal("unclosed source changed")
	}
}
