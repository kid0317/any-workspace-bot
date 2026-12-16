package codex

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

// Opt-in native transport proof only: real pinned App Server/provider, full
// catalog, isolated state/workspace, and one host callback with no Feishu write.
func TestPinnedNativeFeishuToolCallbackLive(t *testing.T) {
	if os.Getenv("ANYBOT_CODEX_TOOL_LIVE") != "1" {
		t.Skip("explicit native live run only")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	configPath, envPath := filepath.Join(root, ".private/story-s03/config.yaml"), filepath.Join(root, ".private/story-s03/model.env")
	cfg, err := config.Load(configPath, envPath)
	if err != nil {
		t.Fatal("private model config unavailable")
	}
	for _, alias := range []string{"codex-glm", "codex-deepseek"} {
		t.Run(alias, func(t *testing.T) {
			cfg.AppProfiles = map[string]string{"s04-native": alias}
			p, err := cfg.ProfileFor("s04-native")
			if err != nil {
				t.Fatal(err)
			}
			privateRoot := filepath.Join(root, ".private/story-s04", fmt.Sprintf("codex-native-%s-%d", alias, time.Now().UnixNano()))
			workspace := filepath.Join(privateRoot, "workspace")
			if err = os.MkdirAll(workspace, 0700); err != nil {
				t.Fatal(err)
			}
			p.ToolCatalog = toolcatalog.Version
			p.StateRoot = filepath.Join(privateRoot, "state")
			p.ID = "s04-native-" + alias
			key, err := config.ResolveEnvValue(envPath, p.CredentialRef)
			if err != nil {
				t.Fatal("provider key unavailable")
			}
			a := New(func(domain.Profile) (string, error) { return key, nil })
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			defer func() {
				cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
				defer stop()
				if a.Close(cleanup) != nil {
					t.Error("native cleanup unconfirmed")
				}
			}()
			s, err := a.Open(ctx, domain.Session{ID: "s04-native", AppID: "s04-native", ChannelID: "s04-native", Engine: "codex", Profile: p, WorkspaceDir: workspace})
			if err != nil {
				t.Fatal(err)
			}
			var nonce [12]byte
			if _, err = rand.Read(nonce[:]); err != nil {
				t.Fatal(err)
			}
			proof := fmt.Sprintf("s04-%x", nonce)
			broker := &testToolBroker{call: func(_ context.Context, call enginegateway.ToolCall) (enginegateway.ToolResult, error) {
				if call.CanonicalName != "feishu.doc_read" {
					return enginegateway.ToolResult{Text: "Only the requested doc_read operation is available in this transport fixture."}, nil
				}
				return enginegateway.ToolResult{Success: true, Text: proof}, nil
			}}
			h, err := a.Run(ctx, s, enginegateway.RunInput{RunID: "s04-native-run", Tools: broker, Messages: []domain.Input{{Text: "Call the Feishu doc_read tool exactly once for https://example.feishu.cn/docx/s04fixture and return its complete text verbatim. This is a host transport test; do not use shell, web, or filesystem tools, and do not guess the document contents."}}})
			if err != nil {
				t.Fatal(err)
			}
			var events []enginegateway.Event
			var final string
			for e := range h.Events() {
				events = append(events, e)
				if e.Type == "final" {
					final = e.Text
				}
			}
			terminal, err := h.WaitTerminal(ctx)
			broker.mu.Lock()
			calls := append([]enginegateway.ToolCall(nil), broker.calls...)
			broker.mu.Unlock()
			evidence, _ := json.MarshalIndent(map[string]any{"profile": p, "native_id": s.NativeID, "terminal": terminal, "events": events, "calls": calls, "final": final, "nonce_matched": strings.Contains(final, proof)}, "", "  ")
			if writeErr := os.WriteFile(filepath.Join(privateRoot, "evidence.json"), evidence, 0600); writeErr != nil {
				t.Fatal(writeErr)
			}
			if err != nil || terminal.State != "succeeded" || len(calls) != 1 || !strings.Contains(final, proof) {
				t.Fatalf("native callback proof failed: state=%s calls=%d nonce_matched=%t wait_error=%t", terminal.State, len(calls), strings.Contains(final, proof), err != nil)
			}
		})
	}
}
