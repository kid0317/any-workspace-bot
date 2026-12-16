package toolcatalog

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestHistoryCatalogIsExplicitAndPreservesBaseCatalog(t *testing.T) {
	for _, tc := range []struct {
		base, extended string
		count          int
	}{
		{"", "history3-v1", 3},
		{Version, "feishu28-history3-v1", 31},
		{ScheduleVersion, "schedule3-history3-v1", 6},
		{FullVersion, "feishu28-schedule3-history3-v1", 34},
	} {
		base, err := Resolve(tc.base)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range base {
			if spec.Namespace == "history" {
				t.Fatal("history silently added to old catalog")
			}
		}
		extended, err := Resolve(tc.extended)
		if err != nil || len(extended) != tc.count {
			t.Fatalf("%s: count=%d err=%v", tc.extended, len(extended), err)
		}
		if !reflect.DeepEqual(base, extended[:len(base)]) && len(base) > 0 {
			t.Fatal("base definitions changed")
		}
		for _, spec := range extended[len(base):] {
			if spec.Namespace != "history" {
				t.Fatal("wrong namespace")
			}
			for _, name := range []string{spec.Name, "history." + spec.Name} {
				canonical, ok := Canonical(name)
				if !ok || canonical != "history."+spec.Name {
					t.Fatal(name, canonical, ok)
				}
			}
			var schema map[string]any
			if json.Unmarshal(spec.InputSchema, &schema) != nil || schema["type"] != "object" || schema["additionalProperties"] != false {
				t.Fatal("history schema is not closed object")
			}
		}
		wire, err := CodexSpecs(tc.extended)
		if err != nil || len(wire) != len(extended) {
			t.Fatal("native catalog failed", err)
		}
	}
	for _, bad := range []string{"feishu28-v1-history", "arbitrary-history3-v1"} {
		if _, err := Resolve(bad); err == nil {
			t.Fatal("accepted arbitrary catalog", bad)
		}
	}
}

func TestHistoryRecordSchemaAcceptsSourceReferencesAndRequiresRef(t *testing.T) {
	for _, tool := range HistoryDynamicTools() {
		var schema map[string]any
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		props := schema["properties"].(map[string]any)
		if !strings.Contains(tool.Description, "historical data") {
			t.Fatal("history data boundary absent", tool.Name)
		}
		if tool.Name == "record_get" {
			required := schema["required"].([]any)
			if !reflect.DeepEqual(required, []any{"record_ref"}) {
				t.Fatal(required)
			}
			if props["record_ref"].(map[string]any)["pattern"] != "^(message|run|schedule_run):\\S+$" {
				t.Fatal("source refs not explicit")
			}
		}
		if tool.Name == "messages_list" {
			if props["record_kind"] == nil {
				t.Fatal("silent/skipped slots undiscoverable")
			}
			for field, limit := range map[string]float64{"session_id": 128, "run_id": 128, "state": 64} {
				p, ok := props[field].(map[string]any)
				if !ok || p["type"] != "string" || p["maxLength"] != limit {
					t.Fatal("filter schema missing or unbounded", field)
				}
			}
		}
	}
}
