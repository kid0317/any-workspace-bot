package worker

import (
	"strings"
)

// ClassifyCommand preserves the existing Bot's exact-token grammar. Goal is
// recognized only to explain its deferred status; it never starts an S02 Run.
func ClassifyCommand(text string) string {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return "text"
	}
	fields := strings.Fields(trimmed)
	token := strings.ToLower(fields[0])
	argument := strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0]))
	switch token {
	case "/help", "/status", "/new", "/cancel", "/stop":
		if argument != "" {
			return "invalid"
		}
		if token == "/stop" {
			return "cancel"
		}
		return token[1:]
	case "/goal":
		return "goal"
	}
	return "invalid"
}
