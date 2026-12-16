package output

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Budgets include the outer content string encoding and a conservative chat ID.
// The same content serializers are used by the actual Feishu API client.
const MessageBudget = 16 * 1024
const InlineBudget = 6 * 1024

type RichSender interface {
	SendPost(context.Context, string, string) (string, error)
}

func TextContent(text string) string {
	b, _ := json.Marshal(map[string]string{"text": text})
	return string(b)
}
func PostContent(text string) string {
	b, _ := json.Marshal(map[string]any{"zh_cn": map[string]any{"content": [][]map[string]string{{{"tag": "md", "text": text}}}}})
	return string(b)
}
func RequestSize(kind, content string) int {
	b, _ := json.Marshal(map[string]string{"receive_id": strings.Repeat("x", 128), "msg_type": kind, "content": content})
	return len(b)
}
func WireSize(kind, text string) int {
	if kind == "post" {
		return RequestSize("post", PostContent(text))
	}
	return RequestSize("text", TextContent(text))
}

var markdownLine = regexp.MustCompile("(?m)^ {0,3}(#{1,6} |[-*+] |[0-9]+[.)] |> |```|~~~|\\|)")
var markdownLink = regexp.MustCompile(`\[[^\]\n]+\]\([^\)\n]+\)`)

func RichText(text string) bool {
	return markdownLine.MatchString(text) || markdownLink.MatchString(text) || strings.Contains(text, "**") || strings.Contains(text, "__") || strings.Contains(text, "`")
}
func SeparateText(text string) bool { return RichText(text) || WireSize("text", text) > InlineBudget }

// PrepareReply preserves logical SEND/VOICE boundaries, then applies transport
// formatting and length rules. The bool means a work card is status-only.
func PrepareReply(text string) ([]ReplyPart, bool, error) {
	logical, voice, err := ReplyParts(text)
	if err != nil {
		return nil, voice, err
	}
	// Plain final text has no control preamble/margin to consume. In particular,
	// retain its trailing newline; the immutable final and delivered text agree.
	if !voice && !hasSend(text) && strings.TrimSpace(text) != "" {
		logical = []ReplyPart{{Kind: "text", Text: text}}
	}
	separate := voice || SeparateText(Clean(text))
	var parts []ReplyPart
	for _, p := range logical {
		if p.Kind == "voice" {
			parts = append(parts, p)
			continue
		}
		separate = separate || SeparateText(p.Text)
		parts = append(parts, formatText(p.Text)...)
	}
	return parts, separate, nil
}

// Natural short companion replies keep the legacy conversational pacing.
// Rich text and long bodies retain the lossless transport formatter.
func PrepareCompanion(text string) ([]ReplyPart, bool, error) {
	parts, separate, err := PrepareReply(text)
	if err != nil || hasSend(text) || len(controls(text)) > 0 || RichText(text) || WireSize("text", text) > InlineBudget {
		return parts, separate, err
	}
	paragraphs := strings.Split(strings.TrimSpace(text), "\n\n")
	if len(paragraphs) == 1 && utf8.RuneCountInString(text) > 80 {
		paragraphs = nil
		at := 0
		for i, r := range text {
			if strings.ContainsRune("。！？!?", r) {
				end := i + utf8.RuneLen(r)
				paragraphs = append(paragraphs, text[at:end])
				at = end
			}
		}
		if at < len(text) {
			paragraphs = append(paragraphs, text[at:])
		}
	}
	if len(paragraphs) < 2 || len(paragraphs) > 3 {
		return parts, separate, nil
	}
	var result []ReplyPart
	for _, p := range paragraphs {
		if p = strings.TrimSpace(p); p != "" {
			result = append(result, ReplyPart{Kind: "text", Text: p})
		}
	}
	return result, separate, nil
}

func PlainParts(text, kind string) []ReplyPart {
	var parts []ReplyPart
	for text != "" {
		n := prefixSize(text, "text", "", "", MessageBudget)
		parts = append(parts, ReplyPart{Kind: kind, Text: text[:n]})
		text = text[n:]
	}
	return parts
}

func prefixSize(text, kind, prefix, suffix string, limit int) int {
	offsets := []int{0}
	for i := range text {
		if i > 0 {
			offsets = append(offsets, i)
		}
	}
	offsets = append(offsets, len(text))
	low, high := 0, len(offsets)-1
	for low < high {
		mid := (low + high + 1) / 2
		if WireSize(kind, prefix+text[:offsets[mid]]+suffix) <= limit {
			low = mid
		} else {
			high = mid - 1
		}
	}
	n := offsets[low]
	if n == len(text) {
		return n
	}
	// Prefer a paragraph/line, then a word boundary; consume the boundary so
	// concatenating ordinary chunks reproduces every character exactly.
	if at := strings.LastIndex(text[:n], "\n"); at >= n/2 {
		return at + 1
	}
	last := 0
	for i, r := range text[:n] {
		if unicode.IsSpace(r) && i >= n/2 {
			last = i + len(string(r))
		}
	}
	if last > 0 {
		return last
	}
	return n
}

type textBlock struct {
	text, open, close string
	plain             bool
}

func fence(line string) (byte, int) {
	s := strings.TrimLeft(line, " ")
	if len(line)-len(s) > 3 || len(s) < 3 {
		return 0, 0
	}
	c := s[0]
	if c != '`' && c != '~' {
		return 0, 0
	}
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	if n < 3 {
		return 0, 0
	}
	return c, n
}
func textBlocks(text string) []textBlock {
	lines := strings.SplitAfter(text, "\n")
	var blocks []textBlock
	var paragraph strings.Builder
	flush := func() {
		if paragraph.Len() > 0 {
			blocks = append(blocks, textBlock{text: paragraph.String()})
			paragraph.Reset()
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		c, n := fence(line)
		if c != 0 {
			end := -1
			for j := i + 1; j < len(lines); j++ {
				cc, nn := fence(lines[j])
				s := strings.TrimSpace(lines[j])
				if cc == c && nn >= n && strings.Trim(s, string(c)) == "" {
					end = j
					break
				}
			}
			if end >= 0 {
				flush()
				blocks = append(blocks, textBlock{text: strings.Join(lines[i:end+1], ""), open: line, close: lines[end]})
				i = end
				continue
			}
			flush()
			blocks = append(blocks, textBlock{text: strings.Join(lines[i:], ""), plain: true})
			break
		}
		paragraph.WriteString(line)
		if strings.TrimSpace(line) == "" {
			flush()
		}
	}
	flush()
	return blocks
}

func formatText(text string) []ReplyPart {
	if text == "" {
		return nil
	}
	kind := "text"
	if RichText(text) {
		kind = "post"
	}
	var parts []ReplyPart
	current := ""
	flush := func() {
		if current != "" {
			parts = append(parts, ReplyPart{Kind: kind, Text: current})
			current = ""
		}
	}
	for _, block := range textBlocks(text) {
		if block.plain {
			flush()
			parts = append(parts, PlainParts(block.text, "text")...)
			continue
		}
		if WireSize(kind, current+block.text) <= MessageBudget {
			current += block.text
			continue
		}
		flush()
		if WireSize(kind, block.text) <= MessageBudget {
			current = block.text
			continue
		}
		if block.open != "" {
			parts = append(parts, splitCode(block)...)
			continue
		}
		remaining := block.text
		for remaining != "" {
			n := prefixSize(remaining, kind, "", "", MessageBudget)
			parts = append(parts, ReplyPart{Kind: kind, Text: remaining[:n]})
			remaining = remaining[n:]
		}
	}
	flush()
	return parts
}

func splitCode(block textBlock) []ReplyPart {
	body := strings.TrimSuffix(strings.TrimPrefix(block.text, block.open), block.close)
	lines := strings.SplitAfter(body, "\n")
	for _, line := range lines {
		if WireSize("post", block.open+line+block.close) > MessageBudget {
			return PlainParts(block.text, "text")
		}
	}
	var parts []ReplyPart
	current := ""
	for _, line := range lines {
		if WireSize("post", block.open+current+line+block.close) > MessageBudget {
			parts = append(parts, ReplyPart{Kind: "post", Text: block.open + current + block.close})
			current = ""
		}
		current += line
	}
	if current != "" {
		parts = append(parts, ReplyPart{Kind: "post", Text: block.open + current + block.close})
	}
	return parts
}

func ProgressPreview(text string) string {
	const budget = 2048
	if WireSize("text", text) <= budget {
		return text
	}
	prefix := "（最近进展节选；完整过程见运行历史。）\n"
	runes := []rune(text)
	low, high := 0, len(runes)
	for low < high {
		middle := (low + high) / 2
		if WireSize("text", prefix+string(runes[middle:])) > budget {
			low = middle + 1
		} else {
			high = middle
		}
	}
	return prefix + string(runes[low:])
}
