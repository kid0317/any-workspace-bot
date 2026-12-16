package worker

import (
	"strings"
	"testing"
)

func TestClassifyCommand(t *testing.T) {
	for _, tc := range []struct{ text, kind string }{
		{"普通文本", "text"}, {" /HeLp ", "help"}, {"/status", "status"},
		{"/STOP", "cancel"}, {"/cancel", "cancel"}, {"/new", "new"},
		{"/goal 目标", "goal"}, {"/help x", "invalid"}, {"/goal", "goal"},
		{"/goal " + strings.Repeat("中", 4001), "goal"}, {"/newer", "invalid"},
		{"／help", "text"}, {"正文 /new", "text"},
	} {
		t.Run(tc.text[:min(len(tc.text), 40)], func(t *testing.T) {
			if got := ClassifyCommand(tc.text); got != tc.kind {
				t.Fatalf("got %q, want %q", got, tc.kind)
			}
		})
	}
}
