package output

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func escaped(s string, at int) bool {
	n := 0
	for at > 0 && s[at-1] == '\\' {
		n++
		at--
	}
	return n%2 == 1
}

var brackets = strings.NewReplacer("［", "[", "］", "]", "【", "[", "】", "]", "〔", "[", "〕", "]")

func normalizedControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '\u200b' || r == '\u200c' || r == '\u200d' || r == '\ufeff' {
			return -1
		}
		return unicode.ToUpper(r)
	}, brackets.Replace(s))
}

// Double brackets work inline; legacy single brackets occupy a control line.
// Both are examined only outside code and escapes by controls.
func sendControlEnd(s string, at int) int {
	if at == 0 || s[at-1] == '\n' {
		n := strings.IndexByte(s[at:], '\n')
		if n < 0 {
			n = len(s) - at
		}
		line := strings.TrimSpace(s[at : at+n])
		for {
			if strings.HasPrefix(line, ">") {
				line = strings.TrimSpace(line[1:])
				continue
			}
			if len(line) >= 2 && strings.ContainsRune("-*+", rune(line[0])) && (line[1] == ' ' || line[1] == '\t') {
				line = strings.TrimSpace(line[2:])
				continue
			}
			break
		}
		if normalizedControl(line) == "[SEND]" {
			if at+n < len(s) {
				return at + n + 1
			}
			return at + n
		}
	}
	r, _ := utf8.DecodeRuneInString(s[at:])
	if !strings.ContainsRune("[［【〔", r) {
		return 0
	}
	for end := at; end < len(s) && end-at < 80; {
		_, n := utf8.DecodeRuneInString(s[end:])
		end += n
		if normalizedControl(s[at:end]) == "[[SEND]]" {
			return end
		}
	}
	return 0
}

func hasSend(s string) bool {
	for _, t := range controls(s) {
		if t.text == "[[SEND]]" {
			return true
		}
	}
	return false
}
