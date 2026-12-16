package logging

import (
	"encoding/json"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
)

type redactionState struct {
	mu      sync.RWMutex
	secrets []string
}

func (s *redactionState) add(values ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, value := range values {
		if value == "" {
			continue
		}
		found := false
		for _, old := range s.secrets {
			if old == value {
				found = true
				break
			}
		}
		if !found {
			s.secrets = append(s.secrets, value)
		}
	}
	sort.Slice(s.secrets, func(i, j int) bool { return len(s.secrets[i]) > len(s.secrets[j]) })
}

func sensitiveKey(key string) bool {
	key = strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(key))
	for _, name := range []string{"secret", "token", "password", "passwd", "apikey", "accesskey", "authorization", "credential", "cookie", "dsn", "payload", "body", "raw", "headers"} {
		if strings.Contains(key, name) {
			return true
		}
	}
	return false
}

// Log simple metadata. Callers use error_code strings, not arbitrary objects or
// SDK payloads. Standard slog handles grouping; no custom attribute replay.
func safeAttr(groups []string, attr slog.Attr) slog.Attr {
	if sensitiveKey(attr.Key) {
		return slog.Attr{}
	}
	for _, group := range groups {
		if sensitiveKey(group) {
			return slog.Attr{}
		}
	}
	if attr.Key == slog.LevelKey {
		if level, ok := attr.Value.Any().(slog.Level); ok {
			return slog.String(attr.Key, level.String())
		}
	}
	if attr.Value.Kind() == slog.KindAny {
		return slog.String(attr.Key, "[unsupported]")
	}
	return attr
}

// Only scans JSON string tokens emitted by our standard JSONHandler. Filtering
// here also covers attributes serialized by With before AddSecrets was called.
var jsonStrings = regexp.MustCompile(`"(\\.|[^"\\])*"`)

func (s *redactionState) redactJSON(line []byte) []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.secrets) == 0 {
		return line
	}
	return jsonStrings.ReplaceAllFunc(line, func(token []byte) []byte {
		var value string
		if json.Unmarshal(token, &value) != nil {
			return token
		}
		for _, secret := range s.secrets {
			value = strings.ReplaceAll(value, secret, "[REDACTED]")
		}
		encoded, _ := json.Marshal(value)
		return encoded
	})
}
