package config

import "testing"

func TestChatModeIsExplicitAndDoesNotUseObserveWindow(t *testing.T) {
	t.Setenv("ANYBOT_TEST_PASSWORD", "fixture")
	p, e := fixture(t, "", validYAML+"runtime:\n  mode: chat\n")
	c, err := Load(p, e)
	if err != nil || c.Runtime.Mode != "chat" {
		t.Fatalf("chat mode missing: %v", err)
	}
	p, e = fixture(t, "", validYAML+"runtime:\n  mode: chat\n  observe_for: 1s\n")
	if _, err := Load(p, e); err == nil {
		t.Fatal("chat must not accept observation exit timer")
	}
}
