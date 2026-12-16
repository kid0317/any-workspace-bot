package toolcatalog_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

func TestS13DynamicToolsPreserveS05CatalogAndAddStrictDocumentLifecycleTools(t *testing.T) {
	tools := toolcatalog.S13FeishuDynamicTools()
	if got, want := len(tools), 28; got != want {
		t.Fatalf("tool count=%d want=%d", got, want)
	}
	if got, want := toolcatalog.S13ToolCatalogVersion, "s13-feishu-doc-v3"; got != want {
		t.Fatalf("catalog version=%q want=%q", got, want)
	}

	seen := make(map[string]toolcatalog.DynamicTool, len(tools))
	feishuCount, scheduleCount := 0, 0
	for _, tool := range tools {
		qualified := tool.Namespace + "." + tool.Name
		if _, duplicate := seen[qualified]; duplicate {
			t.Fatalf("duplicate tool %s", qualified)
		}
		seen[qualified] = tool
		switch tool.Namespace {
		case "feishu":
			feishuCount++
		case "schedule":
			scheduleCount++
		default:
			t.Fatalf("unexpected namespace %q", tool.Namespace)
		}
	}
	if feishuCount != 28 || scheduleCount != 0 {
		t.Fatalf("namespace counts feishu=%d schedule=%d", feishuCount, scheduleCount)
	}

	for _, old := range toolcatalog.FeishuDynamicTools() {
		qualified := old.Namespace + "." + old.Name
		got, ok := seen[qualified]
		if !ok {
			t.Fatalf("missing S05 tool %s", qualified)
		}
		if !reflect.DeepEqual(got, old) {
			t.Fatalf("S05 tool changed for %s\nold=%#v\nnew=%#v", qualified, old, got)
		}
	}

	for _, name := range s13NewToolNames() {
		tool, ok := seen["feishu."+name]
		if !ok {
			t.Fatalf("missing feishu.%s", name)
		}
		for _, phrase := range []string{"Use when", "Do not use", "Prerequisites", "Returns"} {
			if !strings.Contains(tool.Description, phrase) {
				t.Fatalf("feishu.%s description missing %q: %s", name, phrase, tool.Description)
			}
		}
		var schema any
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatalf("feishu.%s schema is invalid JSON: %v", name, err)
		}
		assertStrictSchemaObjects(t, "feishu."+name, schema)
		raw := string(tool.InputSchema)
		for _, forbidden := range []string{`"parameters"`, `"options"`, `"app_id":{`, `"access_token"`, `"app_secret"`} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("feishu.%s schema contains forbidden free/route field %s: %s", name, forbidden, raw)
			}
		}
	}
}

func TestS13RiskyAndContinuationSchemasAreDiscriminated(t *testing.T) {
	tools := make(map[string]toolcatalog.DynamicTool)
	for _, tool := range toolcatalog.S13FeishuDynamicTools() {
		tools[tool.Namespace+"."+tool.Name] = tool
	}
	for _, name := range []string{
		"feishu.doc_blocks_delete",
		"feishu.doc_collaborator_add",
		"feishu.doc_collaborator_update",
		"feishu.doc_collaborator_remove",
		"feishu.doc_public_access_set",
	} {
		raw := string(tools[name].InputSchema)
		for _, required := range []string{`"oneOf"`, `"const":"preview"`, `"const":"apply"`, `"confirmation_token"`} {
			if !strings.Contains(raw, required) {
				t.Fatalf("%s schema missing %s: %s", name, required, raw)
			}
		}
	}

	for _, name := range []string{"feishu.doc_blocks_list", "feishu.doc_collaborators_list"} {
		raw := string(tools[name].InputSchema)
		if !strings.Contains(raw, `"oneOf"`) || !strings.Contains(raw, `"page_token"`) {
			t.Fatalf("%s must discriminate first and continuation pages: %s", name, raw)
		}
	}

	if raw := string(tools["feishu.doc_export_get"].InputSchema); !strings.Contains(raw, `"required":["export_ticket"]`) {
		t.Fatalf("export_get does not directly continue export_start: %s", raw)
	}
	if raw := string(tools["feishu.doc_media_insert"].InputSchema); !strings.Contains(raw, `"const":"image"`) || !strings.Contains(raw, `"const":"file"`) || !strings.Contains(raw, `"file_path"`) {
		t.Fatalf("media_insert schema is not kind-discriminated: %s", raw)
	}
	var mediaReplace struct {
		OneOf []struct {
			Properties struct {
				Kind struct {
					Const string `json:"const"`
				} `json:"kind"`
			} `json:"properties"`
		} `json:"oneOf"`
	}
	if err := json.Unmarshal(tools["feishu.doc_media_replace"].InputSchema, &mediaReplace); err != nil {
		t.Fatal(err)
	}
	if len(mediaReplace.OneOf) != 2 || mediaReplace.OneOf[0].Properties.Kind.Const == mediaReplace.OneOf[1].Properties.Kind.Const {
		t.Fatalf("media_replace must have exactly one image and one file branch: %#v", mediaReplace.OneOf)
	}
}

func TestS13TextStyleSchemaUsesFeishuSemanticEnums(t *testing.T) {
	var raw string
	for _, tool := range toolcatalog.S13FeishuDynamicTools() {
		if tool.Namespace+"."+tool.Name == "feishu.doc_block_text_style_update" {
			raw = string(tool.InputSchema)
			break
		}
	}
	for _, want := range []string{
		`"code_language":{"enum":["plain_text"`,
		`"go"`,
		`"python"`,
		`"typescript"`,
		`"background_color":{"enum":["light_gray"`,
		`"dark_purple"`,
		`"indentation_level":{"enum":["none","one_level"]}`,
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("AI-fillable style schema missing %s: %s", want, raw)
		}
	}
	for _, forbidden := range []string{`"background_color":{"type":"integer"`, `"indentation_level":{"type":"integer"`} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("style schema still exposes opaque numeric enum %s: %s", forbidden, raw)
		}
	}
}

func s13NewToolNames() []string {
	return []string{
		"doc_info_get",
		"doc_blocks_list",
		"doc_block_get",
		"doc_content_insert",
		"doc_block_text_replace",
		"doc_block_text_style_update",
		"doc_table_update",
		"doc_grid_update",
		"doc_task_update",
		"doc_blocks_delete",
		"doc_media_insert",
		"doc_media_replace",
		"doc_comments_list",
		"doc_comment_create",
		"doc_comment_reply",
		"doc_comment_resolve",
		"doc_permissions_get",
		"doc_collaborators_list",
		"doc_collaborator_add",
		"doc_collaborator_update",
		"doc_collaborator_remove",
		"doc_public_access_set",
		"doc_export_start",
		"doc_export_get",
	}
}

func assertStrictSchemaObjects(t *testing.T, path string, value any) {
	t.Helper()
	switch typed := value.(type) {
	case map[string]any:
		if objectType, _ := typed["type"].(string); objectType == "object" {
			if additional, exists := typed["additionalProperties"]; !exists || additional != false {
				t.Fatalf("%s object schema must set additionalProperties=false: %#v", path, typed)
			}
		}
		for key, child := range typed {
			assertStrictSchemaObjects(t, path+"."+key, child)
		}
	case []any:
		for index, child := range typed {
			assertStrictSchemaObjects(t, path+"["+string(rune(index+'0'))+"]", child)
		}
	}
}
