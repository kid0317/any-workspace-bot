package toolcatalog_test

import (
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
	"testing"
)

func TestCatalogViewsAndNativeNames(t *testing.T) {
	for _, view := range []string{"", "none"} {
		tools, err := toolcatalog.Resolve(view)
		if err != nil || len(tools) != 0 {
			t.Fatal(view, len(tools), err)
		}
	}
	tools, err := toolcatalog.Resolve(toolcatalog.Version)
	if err != nil || len(tools) != 28 {
		t.Fatal(len(tools), err)
	}
	views := map[string]int{
		toolcatalog.ScheduleVersion: 3,
		toolcatalog.FullVersion:     31,
	}
	for view, count := range views {
		resolved, resolveErr := toolcatalog.Resolve(view)
		if resolveErr != nil || len(resolved) != count {
			t.Fatalf("view %s count=%d err=%v", view, len(resolved), resolveErr)
		}
		tools = append(tools, resolved...)
	}
	for _, tool := range tools {
		want := tool.Namespace + "." + tool.Name
		for _, name := range []string{tool.Name, want} {
			got, ok := toolcatalog.Canonical(name)
			if !ok || got != want {
				t.Fatal(name, got, ok)
			}
		}
	}
	if _, err = toolcatalog.Resolve("schedule31"); err == nil {
		t.Fatal("unknown catalog accepted")
	}
}
