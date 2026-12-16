package domain

import "testing"

func TestValidateAppPreservesDisabledAndRejectsInvalidValues(t *testing.T) {
	a := App{ID: "id", Name: "child-fixture", FeishuAppID: "cli_fixture", FeishuAppSecret: "secret", WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Model: "model", ReasoningEffort: "high", GroupMessageTriggerMode: "all", Enabled: false}
	if err := ValidateApp(a); err != nil {
		t.Fatal(err)
	}
	if a.Enabled {
		t.Fatal("validation changed disabled state")
	}
	for _, mutate := range []func(*App){func(a *App) { a.WorkspaceMode = "invalid" }, func(a *App) { a.GroupMessageTriggerMode = "invalid" }, func(a *App) { a.WorkspaceDir = "relative" }, func(a *App) { a.WorkspaceDir = "/no/such/anybot-workspace" }, func(a *App) { a.FeishuAppSecret = "" }} {
		b := a
		mutate(&b)
		if ValidateApp(b) == nil {
			t.Fatal("invalid app accepted")
		}
	}
}
