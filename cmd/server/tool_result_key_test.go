package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToolKeyPreparedWithoutEnabledApps(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		valid       bool
	}{
		{"valid", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 32))), true},
		{"missing", "", false}, {"malformed", "bad!", false},
		{"wrong_length", base64.StdEncoding.EncodeToString([]byte("short")), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "env")
			if err := os.WriteFile(path, []byte("ANYBOT_TOOL_RESULT_KEY="+tc.value+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			p, err := loadToolResultProtector(path)
			if tc.valid && (err != nil || p == nil) {
				t.Fatalf("valid key unavailable: %v", err)
			}
			if !tc.valid && (err == nil || p != nil) {
				t.Fatal("invalid key accepted")
			}
		})
	}
}
