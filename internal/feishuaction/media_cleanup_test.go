package feishuaction

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

func TestMediaFileClosesWhenExternalStartIsRejected(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("this fd lifecycle regression uses Linux procfs")
	}
	path := filepath.Join(t.TempDir(), "media.png")
	if err := os.WriteFile(path, []byte("fixture-media"), 0o600); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"document_url": "https://example.feishu.cn/docx/EYD9dU6nRo1qG9xVLpmcsnLunye", "file_path": path, "kind": "image"})
	client := &fakeS13Client{}
	service := Service{}
	openedFD := ""
	start := func() (toolcatalog.ToolResult, bool) {
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			fdPath := filepath.Join("/proc/self/fd", entry.Name())
			if target, err := os.Readlink(fdPath); err == nil && target == path {
				openedFD = fdPath
				break
			}
		}
		if openedFD == "" {
			t.Fatal("media fd was not opened before start gate")
		}
		return toolFailure("start rejected"), false
	}
	result, _, _, err := service.executeS13DocumentAction(context.Background(), s13Route(), toolcatalog.ToolCall{Tool: toolcatalog.FeishuToolDocMediaInsert, Arguments: args}, client, start, true)
	if err != nil || result.Success || len(client.requests) != 0 {
		t.Fatal(result, err, len(client.requests))
	}
	if _, err := os.Readlink(openedFD); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected start leaked opened media fd: %v", err)
	}
}
