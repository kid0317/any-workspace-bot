package enginegateway

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHistoryJSONKeepsBusinessContentAndStripsCredentials(t *testing.T) {
	in := json.RawMessage(`{"document_url":"https://example/docx/id","file_token":"business-file-id","text":"中文方案 KNOWN_SECRET","preview":{"token":"short-lived"},"nested":"{\"capability\":\"private-cap\",\"title\":\"report\"}","count":9007199254740993}`)
	got := SafeHistoryJSON(in, "KNOWN_SECRET", "private-cap")
	if !json.Valid(got) {
		t.Fatal("invalid projection")
	}
	for _, secret := range []string{"KNOWN_SECRET", "short-lived", "private-cap"} {
		if strings.Contains(string(got), secret) {
			t.Fatalf("credential not removed: %s", secret)
		}
	}
	for _, business := range []string{"business-file-id", "https://example/docx/id", "中文方案", "9007199254740993", "report"} {
		if !strings.Contains(string(got), business) {
			t.Fatalf("lost business content: %s", business)
		}
	}
}

func TestHistoryJSONPreservesFreeTextExactly(t *testing.T) {
	text := `{ "token": "business-token", "title": "方案", "n": 1 }`
	raw, _ := json.Marshal(map[string]string{"user_content": text, "assistant_content": text, "final_text": text})
	var got map[string]string
	if json.Unmarshal(SafeHistoryJSON(raw), &got) != nil {
		t.Fatal("invalid JSON")
	}
	for field, value := range got {
		if value != text {
			t.Fatalf("changed %s free text", field)
		}
	}
}

func TestHistoryJSONMalformedPayloadDoesNotLeak(t *testing.T) {
	got := SafeHistoryJSON(json.RawMessage(`{"authorization":"DO_NOT_RETURN"`))
	if !json.Valid(got) || strings.Contains(string(got), "DO_NOT_RETURN") {
		t.Fatal("invalid input leaked")
	}
}
