package enginegateway

import (
	"bytes"
	"encoding/json"
	"strings"
)

// SafeHistoryJSON projects business payloads without runtime credentials.
// The original bytes remain the source of the action's idempotency digest.
func SafeHistoryJSON(raw json.RawMessage, secrets ...string) json.RawMessage {
	filtered := NewSecretFilter(secrets...).Raw(raw)
	decoder := json.NewDecoder(bytes.NewReader(filtered))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return json.RawMessage(`{"unavailable":"invalid_json"}`)
	}
	var clean func(any) any
	clean = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			for key, item := range x {
				switch strings.ToLower(key) {
				case "authorization", "cookie", "access_token", "refresh_token", "api_key", "secret", "password", "capability", "preview_token", "approval_token", "token":
					x[key] = "[REDACTED]"
				default:
					x[key] = clean(item)
				}
			}
		case []any:
			for i, item := range x {
				x[i] = clean(item)
			}
		}
		return v
	}
	out, err := json.Marshal(clean(value))
	if err != nil {
		return json.RawMessage(`{"unavailable":"invalid_json"}`)
	}
	return out
}
