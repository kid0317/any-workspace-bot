package output

import (
	"context"
	"errors"
	"strings"
	"unicode"
)

const VoiceOpen = "[[VOICE]]"
const VoiceClose = "[[/VOICE]]"

var ErrVoiceFormat = errors.New("voice_format_invalid")

type ReplyPart struct{ Kind, Text string }
type Audio struct {
	Data                            []byte
	DurationMS                      int
	Provider, Voice, TextHash, Hash string
}
type Synthesizer interface {
	Synthesize(context.Context, string) (Audio, error)
}
type AudioSender interface {
	SendAudio(context.Context, string, Audio) (string, string, error)
}

type controlToken struct {
	at, end int
	text    string
}

func controls(s string) []controlToken {
	var tokens []controlToken
	var fence byte
	fenceSize, inline := 0, 0
	for i := 0; i < len(s); {
		ch := s[i]
		if ch == '`' || ch == '~' {
			n := 1
			for i+n < len(s) && s[i+n] == ch {
				n++
			}
			if n >= 3 && inline == 0 {
				if fence == 0 {
					fence = ch
					fenceSize = n
				} else if fence == ch && n >= fenceSize {
					fence = 0
				}
				i += n
				continue
			}
			if fence == 0 && ch == '`' {
				if inline == 0 {
					inline = n
				} else if inline == n {
					inline = 0
				}
				i += n
				continue
			}
		}
		if fence == 0 && inline == 0 {
			if escaped(s, i) {
				i++
				continue
			}
			if end := sendControlEnd(s, i); end > i {
				tokens = append(tokens, controlToken{at: i, end: end, text: "[[SEND]]"})
				i = end
				continue
			}
			matched := false
			for _, token := range []string{VoiceOpen, VoiceClose} {
				if strings.HasPrefix(s[i:], token) {
					tokens = append(tokens, controlToken{at: i, end: i + len(token), text: token})
					i += len(token)
					matched = true
					break
				}
			}
			if matched {
				continue
			}
		}
		i++
	}
	return tokens
}

// ReplyParts parses final answers only. Plain text retains the S02 contract.
func ReplyParts(s string) ([]ReplyPart, bool, error) {
	tokens := controls(s)
	voice := false
	for _, t := range tokens {
		if t.text != "[[SEND]]" {
			voice = true
		}
	}
	if !voice {
		var out []ReplyPart
		for _, p := range Segments(s) {
			out = append(out, ReplyPart{"text", p})
		}
		return out, false, nil
	}
	for _, t := range tokens {
		if t.text == "[[SEND]]" {
			return nil, true, ErrVoiceFormat
		}
	}
	var out []ReplyPart
	at := 0
	appendText := func(text string) {
		if text = strings.TrimSpace(text); text != "" {
			out = append(out, ReplyPart{"text", text})
		}
	}
	for i := 0; i < len(tokens); i += 2 {
		if i+1 >= len(tokens) || tokens[i].text != VoiceOpen || tokens[i+1].text != VoiceClose {
			return nil, true, ErrVoiceFormat
		}
		appendText(s[at:tokens[i].at])
		start := tokens[i].end
		for _, part := range splitSpeech(s[start:tokens[i+1].at]) {
			out = append(out, ReplyPart{"voice", part})
		}
		at = tokens[i+1].end
	}
	appendText(s[at:])
	return out, true, nil
}

func splitSpeech(s string) []string {
	runes := []rune(strings.TrimSpace(s))
	var parts []string
	for len(runes) > 450 {
		cut := 450
		for i := 449; i >= 225; i-- {
			if unicode.IsSpace(runes[i]) || strings.ContainsRune("。！？.!?；;", runes[i]) {
				cut = i + 1
				break
			}
		}
		if part := strings.TrimSpace(string(runes[:cut])); part != "" {
			parts = append(parts, part)
		}
		runes = runes[cut:]
	}
	if part := strings.TrimSpace(string(runes)); part != "" {
		parts = append(parts, part)
	}
	return parts
}

func FormatFallback(s string) string {
	var text strings.Builder
	at := 0
	for _, token := range controls(s) {
		text.WriteString(s[at:token.at])
		at = token.end
	}
	text.WriteString(s[at:])
	return "语音格式有误，以下以文字返回：\n" + strings.TrimSpace(text.String())
}

func CardText(s string) string {
	for _, t := range controls(s) {
		if t.text != "[[SEND]]" {
			return "回复包含语音片段，内容在独立消息中。"
		}
	}
	if SeparateText(Clean(s)) {
		return "完整正文见独立消息。"
	}
	return Clean(s)
}
