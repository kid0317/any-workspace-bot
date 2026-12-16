package codex

import (
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"testing"
)

func TestNativeImageInputPreservesTextImageText(t *testing.T) {
	input := nativeInput([]domain.Input{{Content: []domain.Content{{Type: "text", Text: "before"}, {Type: "image", Path: "/workspace/picture.png"}, {Type: "text", Text: "after"}}}})
	if len(input) != 3 || input[0]["text"] != "before" || input[1]["type"] != "localImage" || input[1]["path"] != "/workspace/picture.png" || input[2]["text"] != "after" {
		t.Fatalf("image was flattened to text: %+v", input)
	}
}
