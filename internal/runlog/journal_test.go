package runlog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestJournalKeepsNativePublicAndTerminalOrderWithoutSecrets(t *testing.T) {
	root := t.TempDir()
	w, err := Open(root, "run-1", []string{"private-api-key"})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"native", "public", "terminal"} {
		if err = w.Append(kind, map[string]any{"text": "body private-api-key", "n": json.Number("9007199254740993")}); err != nil {
			t.Fatal(err)
		}
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := Read(root, "run-1")
	if err != nil || len(entries) != 3 {
		t.Fatal(entries, err)
	}
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), "private-api-key") || !strings.Contains(string(raw), "9007199254740993") || !strings.Contains(string(entries[2]), `"kind":"terminal"`) {
		t.Fatal(string(raw))
	}
}
