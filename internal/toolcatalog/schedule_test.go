package toolcatalog_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
)

func TestScheduleCatalogHasThreeStrictOwnerlessTools(t *testing.T) {
	definitions := toolcatalog.ScheduleDynamicTools()
	if len(definitions) != 3 {
		t.Fatalf("schedule tool count=%d", len(definitions))
	}
	want := map[string]bool{
		"schedule.list_own": false,
		"schedule.create":   false,
		"schedule.update":   false,
	}
	for _, definition := range definitions {
		name := definition.Namespace + "." + definition.Name
		if _, ok := want[name]; !ok {
			t.Fatalf("unexpected schedule tool %s", name)
		}
		want[name] = true
		var schema map[string]any
		if err := json.Unmarshal(definition.InputSchema, &schema); err != nil {
			t.Fatalf("invalid schema for %s: %v", name, err)
		}
		if schema["type"] == "object" && schema["additionalProperties"] != false {
			t.Fatalf("non-strict schema for %s", name)
		}
		raw := string(definition.InputSchema)
		for _, forbidden := range []string{`"app_id"`, `"chat_group_id"`, `"owner_open_id"`, `"cwd"`, `"credential"`} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("route or secret field %s leaked into %s", forbidden, name)
			}
		}
	}
	for name, seen := range want {
		if !seen {
			t.Fatalf("missing %s", name)
		}
	}
}

func TestScheduleCreateAndUpdateSchemasDiscriminatePayloadAndSnapshotRefresh(t *testing.T) {
	definitions := map[string]toolcatalog.DynamicTool{}
	for _, definition := range toolcatalog.ScheduleDynamicTools() {
		definitions[definition.Namespace+"."+definition.Name] = definition
	}
	create := string(definitions["schedule.create"].InputSchema)
	for _, fragment := range []string{`"const":"prompt"`, `"const":"script"`, `"prompt"`, `"command"`, `"cron_expression"`, `"timezone"`, `"silent"`} {
		if !strings.Contains(create, fragment) {
			t.Fatalf("create schema missing %s: %s", fragment, create)
		}
	}
	update := string(definitions["schedule.update"].InputSchema)
	for _, fragment := range []string{`"task_id"`, `"expected_version"`, `"enabled"`, `"refresh_snapshot"`} {
		if !strings.Contains(update, fragment) {
			t.Fatalf("update schema missing %s: %s", fragment, update)
		}
	}
}
