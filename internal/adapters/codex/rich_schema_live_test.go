package codex

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

type richSchemaBroker struct {
	mu    sync.Mutex
	calls []enginegateway.ToolCall
}

func (b *richSchemaBroker) Catalog() []enginegateway.ToolSpec { return toolcatalog.All() }
func (b *richSchemaBroker) Call(_ context.Context, c enginegateway.ToolCall) (enginegateway.ToolResult, error) {
	b.mu.Lock()
	b.calls = append(b.calls, c)
	b.mu.Unlock()
	// Observe raw native JSON; do not coerce or feed a retry loop.
	return enginegateway.ToolResult{Success: true, Text: `{"fixture_observed":true}`}, nil
}

func TestPinnedNativeRichSchemaTypesLive(t *testing.T) {
	if os.Getenv("ANYBOT_CODEX_RICH_LIVE") != "1" {
		t.Skip("explicit pinned native rich-schema check only")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(root, ".private/story-s03/model.env")
	cfg, err := config.Load(filepath.Join(root, ".private/story-s03/config.yaml"), env)
	if err != nil {
		t.Fatal("private config unavailable")
	}
	alias := os.Getenv("ANYBOT_CODEX_RICH_PROFILE")
	if alias == "" {
		alias = "codex-glm"
	}
	if alias != "codex-glm" && alias != "codex-deepseek" {
		t.Fatal("unsupported rich-test profile")
	}
	cfg.AppProfiles = map[string]string{"rich": alias}
	p, err := cfg.ProfileFor("rich")
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(root, ".private/story-s04", fmt.Sprintf("codex-rich-native-%d", time.Now().UnixNano()))
	workspace := filepath.Join(private, "workspace")
	if err = os.MkdirAll(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(workspace, "fixture.png")
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err = png.Encode(f, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	p.ToolCatalog = toolcatalog.Version
	p.StateRoot = filepath.Join(private, "state")
	p.ID = "s04-rich-native"
	key, err := config.ResolveEnvValue(env, p.CredentialRef)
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
	s, err := a.Open(ctx, domain.Session{ID: "rich", AppID: "rich", ChannelID: "rich", Engine: "codex", Profile: p, WorkspaceDir: workspace})
	if err != nil {
		t.Fatal(err)
	}
	const document = "https://example.feishu.cn/docx/FixtureDocumentToken"
	prompt := fmt.Sprintf(`This is an authorized host transport fixture; no real Feishu API is used. The host has supplied document revision 3, page token "fixture-page-2", root block ID "FixtureDocumentToken", and the existing PNG path %q. Use the registered Feishu tools exactly once each, without other tools or retries:
1. doc_blocks_list(document_url=%q, page_token="fixture-page-2", at_revision_id=3, page_size=50).
2. doc_media_insert(document_url=%q, expected_revision_id=3, placement={"where":"end","parent_block_id":"FixtureDocumentToken"}, kind="image", file_path=%q, scale=1).
Send numbers as JSON numbers and placement as a JSON object, not strings. Each host fixture returns fixture_observed=true; then answer done.`, file, document, document, file)
	b := &richSchemaBroker{}
	h, err := a.Run(ctx, s, enginegateway.RunInput{RunID: "s04-rich-run", Tools: b, Messages: []domain.Input{{Text: prompt}}})
	if err != nil {
		t.Fatal(err)
	}
	var events []enginegateway.Event
	for e := range h.Events() {
		events = append(events, e)
	}
	terminal, waitErr := h.WaitTerminal(ctx)
	b.mu.Lock()
	calls := append([]enginegateway.ToolCall(nil), b.calls...)
	b.mu.Unlock()
	checks := map[string]bool{"native_succeeded": waitErr == nil && terminal.State == "succeeded"}
	types := map[string]map[string]string{}
	for _, call := range calls {
		var args map[string]any
		if json.Unmarshal(call.Arguments, &args) != nil {
			continue
		}
		fieldTypes := map[string]string{}
		for name, value := range args {
			fieldTypes[name] = fmt.Sprintf("%T", value)
		}
		types[call.CanonicalName] = fieldTypes
		switch call.CanonicalName {
		case toolcatalog.FeishuToolDocBlocksList:
			_, rev := args["at_revision_id"].(float64)
			_, size := args["page_size"].(float64)
			checks["blocks_numeric"] = rev && size
		case toolcatalog.FeishuToolDocMediaInsert:
			_, rev := args["expected_revision_id"].(float64)
			_, scale := args["scale"].(float64)
			_, placement := args["placement"].(map[string]any)
			checks["media_numeric"] = rev && scale
			checks["media_object"] = placement
		}
	}
	wire, _ := toolcatalog.CodexSpecs(p.ToolCatalog)
	wireRaw, _ := json.Marshal(wire)
	evidence, _ := json.MarshalIndent(map[string]any{"phase": os.Getenv("ANYBOT_CODEX_RICH_PHASE"), "profile": p, "native_id": s.NativeID, "terminal": terminal, "calls": calls, "argument_types": types, "checks": checks, "events": events, "wire_catalog": wire, "wire_catalog_sha256": fmt.Sprintf("%x", sha256.Sum256(wireRaw))}, "", "  ")
	if err = os.WriteFile(filepath.Join(private, "evidence.json"), evidence, 0600); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || !checks["native_succeeded"] || !checks["blocks_numeric"] || !checks["media_numeric"] || !checks["media_object"] {
		t.Fatalf("rich-schema native types failed: calls=%d checks=%v types=%v", len(calls), checks, types)
	}
}
