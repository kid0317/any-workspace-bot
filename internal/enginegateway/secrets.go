package enginegateway

import (
	"encoding/json"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"sort"
	"strings"
)

// SecretFilter filters explicit known values, including split model deltas.
// It is owned by one adapter run and does not reflect over arbitrary objects.
type SecretFilter struct {
	keys []string
	tail string
}

func NewSecretFilter(values ...string) *SecretFilter {
	f := &SecretFilter{}
	seen := map[string]bool{}
	for _, key := range values {
		if key != "" && !seen[key] {
			f.keys = append(f.keys, key)
			seen[key] = true
		}
	}
	sort.Slice(f.keys, func(i, j int) bool { return len(f.keys[i]) > len(f.keys[j]) })
	return f
}
func (f *SecretFilter) Text(value string) string {
	for _, key := range f.keys {
		value = strings.ReplaceAll(value, key, "[REDACTED]")
	}
	return value
}
func (f *SecretFilter) Raw(raw json.RawMessage) json.RawMessage {
	value := string(raw)
	for _, key := range f.keys {
		encoded, _ := json.Marshal(key)
		value = strings.ReplaceAll(value, string(encoded[1:len(encoded)-1]), "[REDACTED]")
	}
	if !json.Valid([]byte(value)) {
		return json.RawMessage(`{"redacted":true}`)
	}
	return json.RawMessage(value)
}
func (f *SecretFilter) Delta(value string) string {
	value = f.Text(f.tail + value)
	hold := 0
	for _, key := range f.keys {
		n := len(key) - 1
		if n > len(value) {
			n = len(value)
		}
		for i := n; i > hold; i-- {
			if strings.HasSuffix(value, key[:i]) {
				hold = i
				break
			}
		}
	}
	f.tail = value[len(value)-hold:]
	return value[:len(value)-hold]
}
func (f *SecretFilter) Flush() string {
	if f.tail == "" {
		return ""
	}
	f.tail = ""
	return "[REDACTED]"
}

// StartFailure retains ownership when a launch/configuration cannot be cleaned.
type StartFailure struct {
	Execution domain.NativeExecution
	Code      string
}

func (e *StartFailure) Error() string { return e.Code }
